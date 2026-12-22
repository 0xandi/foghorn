package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

// Hub says that the page is served behind foghorn-hub (kit/hub), which has
// the login, on a Unix socket only the hub can open. The pages, and those an
// app adds, are written as if they lived at "/": Render and the redirects put
// Path in front of every address.
type Hub struct {
	Socket string // file name of the Unix socket; "" = not behind a hub
	Path   string // where the hub shows this app, e.g. "/security"
	Many   bool   // the hub has other products too: link to them
}

// HubStatus is what an app tells the hub about itself, as JSON at
// GET /hub.json.
type HubStatus struct {
	Name    string `json:"name"`    // Server.Mark, or the app's name
	About   string `json:"about"`   // one sentence
	Alerts  int    `json:"alerts"`  // alerts seen in the last 24 hours
	New     int    `json:"new"`     // everything found in the last 24 hours, alerts included
	Failing int    `json:"failing"` // sources that cannot be read
}

func (s *Server) hubStatus(w http.ResponseWriter, r *http.Request) {
	now := s.now()
	st := HubStatus{Name: s.Mark, About: s.About}
	if st.Name == "" {
		st.Name = s.App.Name
	}
	var errs []error
	fail := func(err error) { errs = append(errs, err) }
	since := now.Add(-24 * time.Hour)
	alerts, err := s.Store.CountItems(core.LevelAlert, since, now.Add(time.Minute))
	fail(err)
	base, _, err := s.rBase(now)
	fail(err)
	base.Since = since
	st.New, err = s.Store.Count(base)
	fail(err)
	st.Alerts = alerts
	st.Failing = len(s.dashFailures(fail))
	if err := errors.Join(errs...); err != nil {
		s.Logger().Error("web: hub status", "err", err)
		http.Error(w, "could not read the status", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(st)
}

// listen opens the socket. One left by a process that was killed is replaced.
func (h Hub) listen() (net.Listener, error) {
	if fi, err := os.Lstat(h.Socket); err == nil && fi.Mode()&fs.ModeSocket != 0 {
		if err := os.Remove(h.Socket); err != nil {
			return nil, err
		}
	}
	ln, err := net.Listen("unix", h.Socket)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(h.Socket, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// hubHome starts an address of the hub itself in a template (func hubURL).
const hubHome = "foghorn-hub:"

// address matches the start of an attribute that holds a local address. Text
// of an item cannot hold one: its quotes are escaped.
var address = regexp.MustCompile(`(\s(?:href|src|action|formaction|hx-get|hx-post)=")/([^/])`)

// addresses puts Path in front of the local addresses in a page.
func (h Hub) addresses(page []byte) []byte {
	if h.Socket == "" {
		return page
	}
	page = address.ReplaceAll(page, []byte("${1}"+h.Path+"/${2}"))
	return bytes.ReplaceAll(page, []byte(`"`+hubHome+`/`), []byte(`"/`))
}

// redirects puts Path in front of the local address a redirect names.
func (h Hub) redirects(next http.Handler) http.Handler {
	if h.Socket == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(&hubWriter{ResponseWriter: w, path: h.Path}, r)
	})
}

type hubWriter struct {
	http.ResponseWriter
	path string
}

func (w *hubWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *hubWriter) WriteHeader(code int) {
	if to := w.Header().Get("Location"); strings.HasPrefix(to, "/") && !strings.HasPrefix(to, "//") {
		w.Header().Set("Location", w.path+to)
	}
	w.ResponseWriter.WriteHeader(code)
}

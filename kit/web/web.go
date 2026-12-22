// Package web serves an app's web interface: a login, Dashboard, the results
// of the searches with why each was found, Favourites, Searches and Sources.
// An app adds its own pages with Server.Routes and Server.Templates.
// Server-rendered HTML forms; every action also works without JavaScript.
package web

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/0xandi/foghorn/kit/config"
	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/sources"
	"github.com/0xandi/foghorn/kit/store"
)

// maxBody limits POST bodies; the forms are small.
const maxBody = 64 << 10

// Server serves the web interface. App, Store and Listen must be set.
type Server struct {
	App    core.App
	Store  *store.Store
	Listen string       // host:port
	Token  string       // if set, the login page asks for it, and any address and host name may be used
	Log    *slog.Logger // nil = slog.Default

	// ManagedURL returns the page where a managed search (core.Search.Managed)
	// is edited; "" or a nil func shows no link.
	ManagedURL func(core.Search) string
	// SubjectURL returns the page of an item's subject, given its id. The
	// opened item links to it; "" or a nil func: it does not name the subject.
	SubjectURL func(id string) string
	// SourceName names a source, given its state key, for people. "" or a nil
	// func gives a feed's host, "command" and the program, or
	// core.SourceLabel. The name must not hold URL paths or command
	// arguments: they may hold tokens.
	SourceName func(key string) string

	Nav []Link // pages of the app's own, after "Sources" in the menu
	// Routes adds the app's own pages. They get the same login, Host and
	// cross-site checks as the others. See Render and Post.
	Routes func(mux *http.ServeMux)
	// Templates is parsed after kit's: it defines the app's own pages, and may
	// replace the templates "limits", the sentence under the results that
	// says what the app cannot see, and "nothing", what the results say
	// before there is a search. Funcs are for use in it.
	Templates string
	Funcs     template.FuncMap

	Hub   Hub    // set by cli serve when foghorn-hub starts the app
	About string // what the app does, in one sentence; set by cli serve

	Brand   string        // rail and <title>; "" = App.Name
	Mark    string        // span under the brand; "" = none
	Flavour *core.Flavour // the words and facts of the items; nil = one without any
	// Describe lists the sources for people; set by cli serve.
	Describe   func() ([]core.SourceInfo, error)
	ReadNow    func(key string) error // set by cli serve; nil hides "Read now"
	Client     *sources.Client        // "Test this address"
	ConfigPath string
	AddSources bool             // the app's config lists sources of its own: show "Add a source"
	Now        func() time.Time // nil = time.Now
	Interval   time.Duration    // the app's poll interval, for "Next read"; set by cli serve

	parsed struct {
		once sync.Once
		tmpl *template.Template
		err  error
	}
}

// Link is an entry of the menu.
type Link struct {
	Text, URL string
	Pages     []string // the pages (View.Page) on which it is the current one
}

// Handler returns the HTTP handler:
//
//	GET  /                    Dashboard
//	GET  /login, POST /login, POST /logout   only when a token is set
//	GET  /static/{path...}    stylesheets, fonts and scripts
//
// the pages of the results, Favourites, Searches and Sources (see the routes
// below), and what Routes adds.
//
// Without a token the server listens on loopback only and checks the Host
// header against DNS rebinding. With a token every request needs the
// session cookie that POST /login sets, so the Host check is not needed and
// the page works behind any reverse proxy and domain. Cross-site POSTs are
// rejected (http.CrossOriginProtection).
func (s *Server) Handler() http.Handler {
	if s.Flavour == nil {
		s.Flavour = &core.Flavour{}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.dashboard)
	mux.HandleFunc("GET /results", s.results)
	mux.HandleFunc("GET /favourites", s.favourites)
	mux.HandleFunc("POST /verdict", s.verdict)
	mux.HandleFunc("POST /favourite", s.favourite)
	mux.HandleFunc("POST /split", s.split)
	mux.HandleFunc("POST /merge", s.merge)
	mux.HandleFunc("GET /searches", s.searches)
	mux.HandleFunc("GET /searches/new", s.searchNew)
	mux.HandleFunc("GET /searches/edit", s.searchEdit)
	mux.HandleFunc("POST /searches/draft", s.searchDraft)
	mux.HandleFunc("POST /searches/preview", s.searchPreview)
	mux.HandleFunc("POST /searches/save", s.searchSave)
	mux.HandleFunc("POST /searches/pause", s.searchPause)
	mux.HandleFunc("POST /searches/delete", s.searchDelete)
	mux.HandleFunc("POST /searches/restore", s.searchRestore)
	mux.HandleFunc("GET /sources", s.sources)
	mux.HandleFunc("POST /sources/test", s.sourceTest)
	mux.HandleFunc("POST /sources/add", s.sourceAdd)
	mux.HandleFunc("POST /sources/pause", s.sourcePause)
	mux.HandleFunc("POST /sources/settings", s.sourceSettings)
	mux.HandleFunc("POST /sources/read", s.sourceRead)
	mux.HandleFunc("GET /login", s.loginPage)
	mux.HandleFunc("POST /login", s.login)
	mux.HandleFunc("POST /logout", s.logout)
	mux.Handle("GET /static/{path...}", assets())
	if s.Routes != nil {
		s.Routes(mux)
	}
	if s.Hub.Socket != "" {
		mux.HandleFunc("GET /hub.json", s.hubStatus)
	}
	return s.Hub.redirects(s.guard(http.NewCrossOriginProtection().Handler(mux)))
}

// Bind checks the settings and opens the listening socket, so serve can
// stop before its first poll. It refuses a non-loopback address when Token
// is empty, and a Token that config.CheckToken rejects as too short. Behind
// a hub it opens Hub.Socket instead.
func (s *Server) Bind() (net.Listener, error) {
	if s.Hub.Socket != "" {
		return s.Hub.listen()
	}
	host, _, err := net.SplitHostPort(s.Listen)
	if err != nil {
		return nil, fmt.Errorf("web listen %q: want host:port", s.Listen)
	}
	if !config.IsLoopback(host) && s.Token == "" {
		return nil, fmt.Errorf("web listen %s is reachable from other machines: set web.token", s.Listen)
	}
	if err := config.CheckToken(s.Token); err != nil {
		return nil, err
	}
	return net.Listen("tcp", s.Listen)
}

// Serve serves on ln until ctx is cancelled, then shuts down gracefully.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	if s.Hub.Socket == "" {
		s.Logger().Info("web page listening", "url", "http://"+ln.Addr().String()+"/")
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(stop)
}

// guard lets a request through when it may see the page: without a token,
// when its Host header names this loopback server; with a token, when it
// carries the session cookie, goes to the login page or reads a static file.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case s.Hub.Socket != "": // the hub checked the login, and only it can open the socket
		case s.Token == "":
			if !s.hostAllowed(r.Host) {
				http.Error(w, "unexpected Host header: open the page at http://"+s.Listen+"/, or set web.token to use another address", http.StatusForbidden)
				return
			}
		case r.URL.Path == "/login" || s.loggedIn(r):
		case (r.Method == http.MethodGet || r.Method == http.MethodHead) && IsStatic(r.URL):
			// Stylesheets, fonts and scripts hold no data; the login page needs them.
		case r.Method == http.MethodGet || r.Method == http.MethodHead:
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		default:
			http.Error(w, "log in first", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// IsStatic reports whether u is a path under /static/ as ServeMux routes
// it: clean and without escapes, so an escaped "/" ("x%2F..%2Fstatic%2Fy")
// in another route's wildcard never passes for a static file.
func IsStatic(u *url.URL) bool {
	return u.RawPath == "" && path.Clean(u.Path) == u.Path && strings.HasPrefix(u.Path, "/static/")
}

// hostAllowed reports whether a Host header names this loopback server. A
// DNS rebinding page reaches the server under its own name, so only the
// listen address and loopback names with the same port are accepted.
func (s *Server) hostAllowed(host string) bool {
	lhost, lport, err := net.SplitHostPort(s.Listen)
	if err != nil {
		return false
	}
	h, port, err := net.SplitHostPort(host)
	if err != nil {
		h, port = host, "80" // browsers leave out the default port
	}
	if port != lport {
		return false
	}
	return strings.EqualFold(h, lhost) || (config.IsLoopback(lhost) && config.IsLoopback(h))
}

// sessionCookie names the login cookie. Its value is derived from the token,
// so changing the token logs everyone out.
func (s *Server) sessionCookie() string { return s.App.BaseName() + "_session" }

func (s *Server) session() string {
	mac := hmac.New(sha256.New, []byte(s.Token))
	mac.Write([]byte(s.App.BaseName() + " web session"))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) loggedIn(r *http.Request) bool {
	c, err := r.Cookie(s.sessionCookie())
	return err == nil && hmac.Equal([]byte(c.Value), []byte(s.session()))
}

// Login attempts take turns (loginTurn), and a wrong token keeps the turn
// for loginDelay: about one guess a second, however many are sent at once.
var (
	loginDelay = time.Second
	loginTurn  = make(chan struct{}, 1)
)

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if s.Token == "" || s.loggedIn(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.Render(w, r, http.StatusOK, &View{Page: "login", Title: "Log in"})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if s.Token == "" {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10) // a token, not a form
	token := r.PostFormValue("token")
	select {
	case loginTurn <- struct{}{}:
	case <-r.Context().Done():
		return // gave up waiting: no guess was made
	}
	got, want := sha256.Sum256([]byte(token)), sha256.Sum256([]byte(s.Token))
	ok := subtle.ConstantTimeCompare(got[:], want[:]) == 1
	if !ok {
		time.Sleep(loginDelay) // also when the client left, or leaving would end the wait
	}
	<-loginTurn
	if !ok {
		s.Render(w, r, http.StatusUnauthorized, &View{Page: "login", Title: "Log in", Err: "That is not the token from " + s.configFile() + " (web.token)."})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: s.sessionCookie(), Value: s.session(), Path: "/", MaxAge: 90 * 24 * 3600,
		HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: s.sessionCookie(), Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// Post adapts a form action: it limits the body, parses the form, runs the
// change and redirects to the page it names, with its message or error.
func (s *Server) Post(change func(r *http.Request) (msg, to string, err error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ParseForm(w, r) {
			return
		}
		msg, to, err := change(r)
		Redirect(w, r, to, msg, err)
	})
}

// ParseForm limits and parses a POST body, answering with an error if that
// fails.
func ParseForm(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil {
		code := http.StatusBadRequest
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			code = http.StatusRequestEntityTooLarge
		}
		http.Error(w, err.Error(), code)
		return false
	}
	return true
}

// Redirect sends the browser to the local path to (or / if it is not one)
// with msg or err in the query string. The page shows them only after its
// own form posts (Sec-Fetch-Site), so a link from elsewhere cannot put text
// on it.
func Redirect(w http.ResponseWriter, r *http.Request, to, msg string, err error) {
	u, perr := url.Parse(to)
	if perr != nil || !strings.HasPrefix(to, "/") || strings.HasPrefix(to, "//") || strings.HasPrefix(to, "/\\") || u.Host != "" {
		u = &url.URL{Path: "/"}
	}
	q := u.Query()
	q.Del("msg")
	q.Del("err")
	if err != nil {
		q.Set("err", err.Error())
	} else if msg != "" {
		q.Set("msg", msg)
	}
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusSeeOther)
}

// Logger returns Log, or the default logger.
func (s *Server) Logger() *slog.Logger {
	if s.Log == nil {
		return slog.Default()
	}
	return s.Log
}

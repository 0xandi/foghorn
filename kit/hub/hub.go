// Package hub is the one door to several Foghorn products on one machine: a
// login, a page to pick a product, and every product under a path of its own
// (/security). It starts the products it finds next to it and restarts one
// that stops. The products stay separate programs with a folder and a
// database each; the hub knows only their names.
package hub

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/0xandi/foghorn/kit/web"
)

// Prefix starts the file name of every product; the rest is its path.
const Prefix = "foghorn-"

// Product is a product the hub serves.
type Product struct {
	Slug string // its path, e.g. "security"
	Bin  string // its program
}

// slugs keeps paths simple, and leaves out files such as
// foghorn-security.old.
var slugs = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// reserved are the hub's own paths and its own name.
var reserved = []string{"hub", "login", "logout", "static"}

// Find returns the products in dir, by name: programs called foghorn-<name>.
func Find(dir string) ([]Product, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var list []Product
	for _, e := range entries {
		slug, ok := strings.CutPrefix(e.Name(), Prefix)
		if !ok || !slugs.MatchString(slug) || slices.Contains(reserved, slug) {
			continue
		}
		bin := filepath.Join(dir, e.Name())
		if fi, err := os.Stat(bin); err != nil || !fi.Mode().IsRegular() || fi.Mode()&0o111 == 0 {
			continue
		}
		list = append(list, Product{Slug: slug, Bin: bin})
	}
	return list, nil
}

// Hub serves Products. Data holds the password file, and a folder for each
// product with its config and database.
type Hub struct {
	Products []Product
	Data     string
	Listen   string // host:port
	Version  string
	Log      *slog.Logger

	run string // folder of the sockets
}

// Run starts the products and serves until ctx is cancelled.
func (h *Hub) Run(ctx context.Context) error {
	if len(h.Products) == 0 {
		return errors.New("no product found: put a program such as foghorn-security next to foghorn-hub")
	}
	run, err := os.MkdirTemp("", "foghorn-hub-") // short and private: a socket's path may have about 100 characters
	if err != nil {
		return err
	}
	defer os.RemoveAll(run)
	h.run = run
	for _, p := range h.Products {
		if err := h.prepare(ctx, p); err != nil {
			return fmt.Errorf("%s: %w", p.Slug, err)
		}
	}
	ln, err := net.Listen("tcp", h.Listen)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	for _, p := range h.Products {
		wg.Go(func() { h.keep(ctx, p) })
	}
	srv := &http.Server{Handler: h.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute}
	h.Log.Info("foghorn-hub started", "version", h.Version, "url", "http://"+ln.Addr().String()+"/", "products", len(h.Products))
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	select {
	case err = <-served:
	case <-ctx.Done():
		stop, done := context.WithTimeout(context.Background(), 5*time.Second)
		err = srv.Shutdown(stop)
		done()
	}
	cancel()
	wg.Wait()
	return err
}

func (h *Hub) dir(p Product) string    { return filepath.Join(h.Data, p.Slug) }
func (h *Hub) socket(p Product) string { return filepath.Join(h.run, p.Slug) }

// prepare makes the product's folder, and its first config with the
// product's own init when the folder has none.
func (h *Hub) prepare(ctx context.Context, p Product) error {
	dir := h.dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if have, err := filepath.Glob(filepath.Join(dir, "*.yaml")); err != nil || len(have) > 0 {
		return err
	}
	cmd := exec.CommandContext(ctx, p.Bin, "init")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("init: %w: %s", err, bytes.TrimSpace(out))
	}
	h.Log.Info("wrote a first config", "product", p.Slug, "folder", dir)
	return nil
}

// keep runs a product, and again when it stops: after 5 seconds, or up to a
// minute when it keeps stopping at once.
func (h *Hub) keep(ctx context.Context, p Product) {
	wait := 5 * time.Second
	for {
		args := []string{"serve", "--hub-socket", h.socket(p), "--hub-path", "/" + p.Slug}
		if len(h.Products) > 1 {
			args = append(args, "--hub-many")
		}
		cmd := exec.CommandContext(ctx, p.Bin, args...)
		cmd.Dir, cmd.Stdout, cmd.Stderr = h.dir(p), os.Stdout, os.Stderr
		cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
		cmd.WaitDelay = 20 * time.Second
		began := time.Now()
		err := cmd.Run()
		if ctx.Err() != nil {
			return
		}
		if time.Since(began) > 5*time.Minute {
			wait = 5 * time.Second
		}
		h.Log.Error("product stopped, starting it again", "product", p.Slug, "in", wait, "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(2*wait, time.Minute)
	}
}

// client returns a transport that reaches the product's socket.
func (h *Hub) client(p Product) *http.Transport {
	return &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", h.socket(p))
	}}
}

// Handler returns the hub's pages, and the products' behind the login.
func (h *Hub) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", h.pick)
	mux.HandleFunc("GET /login", h.loginPage)
	mux.HandleFunc("POST /login", h.login)
	mux.HandleFunc("POST /logout", h.logout)
	mux.Handle("GET /static/{path...}", web.Assets())
	mux.HandleFunc("GET /robots.txt", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "User-agent: *\nDisallow: /\n")
	})
	for _, p := range h.Products {
		path := "/" + p.Slug
		mux.HandleFunc("GET "+path+"/hub.json", http.NotFound) // for the hub, not for browsers
		mux.Handle(path+"/", http.StripPrefix(path, h.proxy(p)))
	}
	return h.guard(http.NewCrossOriginProtection().Handler(mux))
}

func (h *Hub) proxy(p Product) http.Handler {
	return &httputil.ReverseProxy{
		Transport: h.client(p),
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(&url.URL{Scheme: "http", Host: p.Slug})
			r.Out.Host = r.In.Host // the product compares it with Origin
			r.Out.Header.Del("Cookie")
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil {
				h.Log.Warn("product does not answer", "product", p.Slug, "err", err)
			}
			h.render(w, http.StatusBadGateway, "down", view{Title: title(p.Slug)})
		},
		ErrorLog: slog.NewLogLogger(h.Log.Handler(), slog.LevelWarn),
	}
}

// guard asks for the login everywhere but on the login page and for the
// files that page needs.
func (h *Hub) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		read := r.Method == http.MethodGet || r.Method == http.MethodHead
		switch {
		case r.URL.Path == "/login" || r.URL.Path == "/robots.txt" || h.loggedIn(r):
		case read && web.IsStatic(r.URL):
		case r.Header.Get("HX-Request") != "":
			w.Header().Set("HX-Redirect", "/login")
			w.WriteHeader(http.StatusNoContent)
			return
		case read:
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		default:
			http.Error(w, "log in first", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// card is a product on the page that lets the user pick one.
type card struct {
	Path string
	web.HubStatus
	Down bool // it does not answer, for example because it is starting
}

type view struct {
	Title, Err, Version string
	Cards               []card
}

// pick shows the products, or goes to the only one.
func (h *Hub) pick(w http.ResponseWriter, r *http.Request) {
	if len(h.Products) == 1 {
		http.Redirect(w, r, "/"+h.Products[0].Slug+"/", http.StatusSeeOther)
		return
	}
	cards := make([]card, len(h.Products))
	var wg sync.WaitGroup
	for i, p := range h.Products {
		wg.Go(func() {
			cards[i] = card{Path: "/" + p.Slug + "/"}
			st, err := h.status(r.Context(), p)
			if err != nil {
				cards[i].Down, cards[i].Name = true, title(p.Slug)
				return
			}
			cards[i].HubStatus = st
		})
	}
	wg.Wait()
	h.render(w, http.StatusOK, "pick", view{Cards: cards})
}

func (h *Hub) status(ctx context.Context, p Product) (st web.HubStatus, err error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+p.Slug+"/hub.json", nil)
	if err != nil {
		return st, err
	}
	tr := h.client(p)
	defer tr.CloseIdleConnections()
	res, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		return st, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return st, errors.New(res.Status)
	}
	return st, json.NewDecoder(res.Body).Decode(&st)
}

// title is a product's name while it cannot tell its own.
func title(slug string) string {
	return strings.ToUpper(slug[:1]) + strings.ReplaceAll(slug[1:], "-", " ")
}

//go:embed hub.html
var files embed.FS

var pages = template.Must(template.ParseFS(files, "hub.html"))

func (h *Hub) render(w http.ResponseWriter, code int, page string, v view) {
	v.Version = h.Version
	var buf bytes.Buffer
	if err := pages.ExecuteTemplate(&buf, page, v); err != nil {
		h.Log.Error("render page", "page", page, "err", err)
		http.Error(w, "could not render the page", http.StatusInternalServerError)
		return
	}
	head := w.Header()
	head.Set("Content-Type", "text/html; charset=utf-8")
	head.Set("Content-Security-Policy", web.CSP)
	head.Set("Referrer-Policy", "no-referrer")
	head.Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	buf.WriteTo(w)
}

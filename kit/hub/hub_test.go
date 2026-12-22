package hub

import (
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const password = "correct horse battery staple"

// newHub serves the products slugs, each a small server on its socket.
func newHub(t *testing.T, slugs ...string) *Hub {
	t.Helper()
	delay = 0
	run, err := os.MkdirTemp("", "hub") // t.TempDir is too long for a socket
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	h := &Hub{Data: t.TempDir(), Log: slog.New(slog.DiscardHandler), run: run}
	for _, slug := range slugs {
		p := Product{Slug: slug}
		h.Products = append(h.Products, p)
		ln, err := net.Listen("unix", h.socket(p))
		if err != nil {
			t.Fatal(err)
		}
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hub.json" {
				fmt.Fprintf(w, `{"name":"The %s","about":"Watches <b>things</b>.","alerts":3,"new":8,"failing":1}`, slug)
				return
			}
			fmt.Fprintf(w, "%s %s %s host=%s cookie=%q", slug, r.Method, r.URL.Path, r.Host, r.Header.Get("Cookie"))
		})}
		go srv.Serve(ln)
		t.Cleanup(func() { srv.Close() })
	}
	return h
}

type browser struct {
	t      *testing.T
	h      http.Handler
	cookie *http.Cookie
}

func (b *browser) do(method, path string, form url.Values, head ...string) *http.Response {
	b.t.Helper()
	r := httptest.NewRequest(method, "http://foghorn.example"+path, strings.NewReader(form.Encode()))
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for i := 0; i < len(head); i += 2 {
		r.Header.Set(head[i], head[i+1])
	}
	if b.cookie != nil {
		r.AddCookie(b.cookie)
	}
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	return w.Result()
}

func body(res *http.Response) string {
	b, _ := io.ReadAll(res.Body)
	return string(b)
}

func (b *browser) login(password string) *http.Response {
	res := b.do("POST", "/login", url.Values{"password": {password}}, "X-Forwarded-Proto", "https")
	for _, c := range res.Cookies() {
		b.cookie = c
	}
	return res
}

func TestLogin(t *testing.T) {
	h := newHub(t, "security", "jobs")
	b := &browser{t: t, h: h.Handler()}

	// Without a password nothing opens, not even with an empty one.
	if res := b.do("GET", "/login", nil); res.StatusCode != 503 || !strings.Contains(body(res), "foghorn-hub password") {
		t.Errorf("no password yet: %d", res.StatusCode)
	}
	if res := b.login(""); res.StatusCode != 401 || b.cookie != nil {
		t.Errorf("empty password: %d", res.StatusCode)
	}
	b.cookie = &http.Cookie{Name: cookie, Value: session("", time.Now().Add(time.Hour))}
	if res := b.do("GET", "/security/", nil); res.StatusCode != 303 {
		t.Errorf("a cookie signed with no password: %d", res.StatusCode)
	}
	b.cookie = nil

	if err := SetPassword(h.Data, "too short"); err == nil {
		t.Error("a short password was accepted")
	}
	if err := SetPassword(h.Data, password); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(passwordFile(h.Data))
	if fi, err := os.Stat(passwordFile(h.Data)); err != nil || fi.Mode().Perm() != 0o600 || strings.Contains(string(raw), "horse") {
		t.Errorf("password file: %v, %v", fi, err)
	}

	for _, path := range []string{"/", "/security/", "/security/results?show=stored", "/security/static/../results", "/jobs/hub.json", "/nothing"} {
		res := b.do("GET", path, nil)
		if res.StatusCode != 303 || res.Header.Get("Location") != "/login" || res.Header.Get("X-Robots-Tag") == "" {
			t.Errorf("GET %s without a login: %d %q", path, res.StatusCode, res.Header.Get("Location"))
		}
	}
	if res := b.do("POST", "/security/verdict", url.Values{"id": {"1"}}); res.StatusCode != 401 {
		t.Errorf("POST without a login: %d", res.StatusCode)
	}
	if res := b.do("GET", "/security/", nil, "HX-Request", "true"); res.Header.Get("HX-Redirect") != "/login" {
		t.Errorf("htmx without a login: %v", res.Header)
	}
	if res := b.do("GET", "/static/foghorn.css", nil); res.StatusCode != 200 {
		t.Errorf("stylesheet of the login page: %d", res.StatusCode)
	}
	if res := b.login("wrong horse battery staple"); res.StatusCode != 401 || b.cookie != nil || !strings.Contains(body(res), "not the password") {
		t.Errorf("wrong password: %d", res.StatusCode)
	}
	if res := b.login(password); res.StatusCode != 303 || b.cookie == nil || !b.cookie.Secure || !b.cookie.HttpOnly {
		t.Fatalf("login: %d, %+v", res.StatusCode, b.cookie)
	}
	if res := b.do("GET", "/", nil); res.StatusCode != 200 {
		t.Errorf("logged in: %d", res.StatusCode)
	}

	// Neither an expired nor a prolonged cookie works.
	good := b.cookie
	b.cookie = &http.Cookie{Name: cookie, Value: session(h.stored(), time.Now().Add(-time.Minute))}
	if res := b.do("GET", "/", nil); res.StatusCode != 303 {
		t.Errorf("expired: %d", res.StatusCode)
	}
	_, sig, _ := strings.Cut(good.Value, ".")
	b.cookie = &http.Cookie{Name: cookie, Value: fmt.Sprint(time.Now().AddDate(1, 0, 0).Unix()) + "." + sig}
	if res := b.do("GET", "/", nil); res.StatusCode != 303 {
		t.Errorf("prolonged: %d", res.StatusCode)
	}
	// A new password, even the same one, logs everyone out.
	b.cookie = good
	if err := SetPassword(h.Data, password); err != nil {
		t.Fatal(err)
	}
	if res := b.do("GET", "/", nil); res.StatusCode != 303 {
		t.Errorf("after a new password: %d", res.StatusCode)
	}
}

func TestProducts(t *testing.T) {
	h := newHub(t, "security", "jobs")
	h.Products = append(h.Products, Product{Slug: "gone"})
	if err := SetPassword(h.Data, password); err != nil {
		t.Fatal(err)
	}
	b := &browser{t: t, h: h.Handler()}
	b.login(password)

	page := body(b.do("GET", "/", nil))
	for _, want := range []string{`href="/security/"`, "The security", "The jobs", "Watches &lt;b&gt;things", "<b>3</b>", "<b>8</b>", "1 source cannot be read", `href="/gone/"`, "Not answering yet"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	// The product sees its own path and the browser's host, and not the login.
	if got := body(b.do("GET", "/jobs/results?x=1", nil)); got != `jobs GET /results host=foghorn.example cookie=""` {
		t.Errorf("proxied: %s", got)
	}
	if res := b.do("GET", "/security", nil); res.StatusCode/100 != 3 || !strings.HasSuffix(res.Header.Get("Location"), "/security/") {
		t.Errorf("without the slash: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if res := b.do("POST", "/jobs/verdict", url.Values{"id": {"1"}}, "Origin", "https://evil.example", "Sec-Fetch-Site", "cross-site"); res.StatusCode != 403 {
		t.Errorf("cross-site: %d", res.StatusCode)
	}
	if res := b.do("GET", "/jobs/hub.json", nil); res.StatusCode != 404 {
		t.Errorf("hub.json: %d", res.StatusCode)
	}
	if res := b.do("GET", "/gone/", nil); res.StatusCode != 502 || !strings.Contains(body(res), "Gone is not answering") {
		t.Errorf("a product that is down: %d", res.StatusCode)
	}

	// One product needs no page to pick it.
	h.Products = h.Products[:1]
	b.h = h.Handler()
	if res := b.do("GET", "/", nil); res.Header.Get("Location") != "/security/" {
		t.Errorf("one product: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
}

func TestFind(t *testing.T) {
	dir := t.TempDir()
	for name, mode := range map[string]os.FileMode{"foghorn-security": 0o755, "foghorn-jobs": 0o755, "foghorn-hub": 0o755, "foghorn-login": 0o755,
		"foghorn-notes.txt": 0o755, "foghorn-data": 0o644, "foghorn-security.old": 0o755, "foghorn": 0o755, "other": 0o755} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, mode); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Find(dir)
	if err != nil || len(got) != 2 || got[0].Slug != "jobs" || got[1].Slug != "security" {
		t.Errorf("Find = %+v, %v", got, err)
	}
}

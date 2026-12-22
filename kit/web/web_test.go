package web

import (
	"context"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/store"
)

func init() { loginDelay = 0 }

// newServer returns the server of a made-up app that has a page of its own.
func newServer(t *testing.T) *Server {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s := &Server{App: core.App{Name: "Testapp", Command: "testapp", Subject: "project"}, Store: st, Listen: "127.0.0.1:8484", Log: slog.New(slog.DiscardHandler)}
	s.Nav = []Link{{Text: "Hello", URL: "/hello", Pages: []string{"hello"}}}
	s.Templates = `{{define "hello"}}{{template "top" .}}<p>{{shout .Word}}</p>{{template "bottom" .}}{{end}}`
	s.Funcs = template.FuncMap{"shout": strings.ToUpper}
	s.Routes = func(mux *http.ServeMux) {
		mux.HandleFunc("GET /hello", func(w http.ResponseWriter, r *http.Request) {
			s.Render(w, r, http.StatusOK, &struct {
				View
				Word string
			}{View{Page: "hello", Title: "Hello"}, "hey"})
		})
	}
	return s
}

func addItem(t *testing.T, s *Server, it core.Item) int64 {
	t.Helper()
	it.SourceKey, it.SubjectID, it.SubjectName = "rss:acme:https://acme.example/feed.xml?token=hidden", "acme", "Acme"
	if err := s.Store.InsertItem(&it); err != nil {
		t.Fatal(err)
	}
	return it.ID
}

func verdict(t *testing.T, s *Server) string {
	t.Helper()
	it, err := s.Store.Item(1)
	if err != nil {
		t.Fatal(err)
	}
	return it.Verdict
}

func TestAppPagesAndWords(t *testing.T) {
	s := newServer(t)
	addItem(t, s, core.Item{Entry: core.Entry{GUID: "a", Title: "News", Keys: []string{"K-1"}}, Level: core.LevelAlert})
	body := getPage(t, s, "/hello", http.StatusOK)
	contains(t, body, "<title>Hello · Testapp</title>", `<a href="/hello" hx-boost="false" aria-current="page">Hello</a>`, "<p>HEY</p>")
	body = getPage(t, s, "/results?show=stored&project=acme&open=1", http.StatusOK)
	contains(t, body, `name="project" aria-label="Project"`, `<option value="">All projects</option>`, `<option value="acme" selected>Acme</option>`,
		"News", "Keys: K-1", "Alert, alert not sent", `<a href="/hello" hx-boost="false">Hello</a>`)
	// The design's stylesheet is called foghorn.css; nothing else names an app.
	lacks(t, strings.ReplaceAll(body, "/static/foghorn.css", ""), "oghorn", "echnolog", "token=hidden")
	lacks(t, getPage(t, s, "/results?show=stored&project=other", http.StatusOK), "News")

	s = newServer(t)
	s.Templates = `{{define "x"}}{{nope}}{{end}}`
	getPage(t, s, "/", http.StatusInternalServerError)
}

// request builds a same-origin request; form is sent as a POST body.
func request(s *Server, method, target string, form url.Values) *http.Request {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, target, body)
	req.Host = s.Listen
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	return req
}

func serve(s *Server, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

// submit posts form to path and returns where it redirects and the msg and
// err it carries.
func submit(t *testing.T, s *Server, path string, form url.Values) (to, msg, errMsg string) {
	t.Helper()
	rec := serve(s, request(s, "POST", path, form))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST %s: status %d, want 303; body %q", path, rec.Code, rec.Body)
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	q := loc.Query()
	msg, errMsg = q.Get("msg"), q.Get("err")
	q.Del("msg")
	q.Del("err")
	loc.RawQuery = q.Encode()
	return loc.String(), msg, errMsg
}

// getPage fetches target and fails unless it renders with want.
func getPage(t *testing.T, s *Server, target string, want int) string {
	t.Helper()
	rec := serve(s, request(s, "GET", target, nil))
	if rec.Code != want {
		t.Fatalf("GET %s: status %d, want %d; body %q", target, rec.Code, want, rec.Body)
	}
	return rec.Body.String()
}

func contains(t *testing.T, body string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("page lacks %q", w)
		}
	}
}

func lacks(t *testing.T, body string, unwanted ...string) {
	t.Helper()
	for _, w := range unwanted {
		if strings.Contains(body, w) {
			t.Errorf("page shows %q", w)
		}
	}
}

func TestRedirectStaysOnThisSite(t *testing.T) {
	s := newServer(t)
	id := strconv.FormatInt(addItem(t, s, core.Item{Entry: core.Entry{GUID: "a", Title: "x"}, Level: core.LevelAlert}), 10)
	for _, back := range []string{"//evil.example/x", "https://evil.example/", "/\\evil.example", "evil", ""} {
		if to, _, _ := submit(t, s, "/verdict", url.Values{"id": {id}, "verdict": {"relevant"}, "back": {back}}); to != "/" {
			t.Errorf("back %q: redirect to %q, want /", back, to)
		}
	}
}

// Without a token, only this loopback server's own names are accepted.
func TestHostCheckWithoutToken(t *testing.T) {
	tests := []struct {
		listen, host string
		ok           bool
	}{
		{"127.0.0.1:8484", "127.0.0.1:8484", true},
		{"127.0.0.1:8484", "localhost:8484", true},
		{"127.0.0.1:8484", "LOCALHOST:8484", true},
		{"127.0.0.1:8484", "[::1]:8484", true},
		{"127.0.0.1:8484", "evil.example:8484", false},
		{"127.0.0.1:8484", "127.0.0.1:9999", false},
		{"127.0.0.1:8484", "localhost", false},
		{"localhost:80", "localhost", true},
	}
	for _, tt := range tests {
		s := newServer(t)
		s.Listen = tt.listen
		req := request(s, "GET", "/", nil)
		req.Host = tt.host
		if ok := serve(s, req).Code == http.StatusOK; ok != tt.ok {
			t.Errorf("listen %s, Host %s: ok = %v, want %v", tt.listen, tt.host, ok, tt.ok)
		}
	}
}

func TestLogin(t *testing.T) {
	s := newServer(t)
	addItem(t, s, core.Item{Entry: core.Entry{GUID: "a", Title: "x"}})
	s.Token = "s3cret"

	// Any host name works with a token, e.g. behind a reverse proxy.
	req := request(s, "GET", "/hello", nil)
	req.Host = "testapp.example.org"
	if rec := serve(s, req); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("logged out: status %d to %q, want 303 to /login", rec.Code, rec.Header().Get("Location"))
	}
	if rec := serve(s, request(s, "POST", "/verdict", url.Values{"id": {"1"}, "verdict": {"relevant"}})); rec.Code != http.StatusUnauthorized {
		t.Errorf("POST logged out: status %d, want 401", rec.Code)
	}
	contains(t, getPage(t, s, "/login", http.StatusOK), `type="password"`)

	for _, wrong := range []string{"", "guess", "s3cre", "s3cret "} {
		rec := serve(s, request(s, "POST", "/login", url.Values{"token": {wrong}}))
		if rec.Code != http.StatusUnauthorized || len(rec.Result().Cookies()) != 0 {
			t.Errorf("token %q: status %d, cookies %v", wrong, rec.Code, rec.Result().Cookies())
		}
	}
	rec := serve(s, request(s, "POST", "/login", url.Values{"token": {"s3cret"}}))
	cookies := rec.Result().Cookies()
	if rec.Code != http.StatusSeeOther || len(cookies) != 1 || !cookies[0].HttpOnly || strings.Contains(cookies[0].Value, "s3cret") {
		t.Fatalf("login: status %d, cookies %+v", rec.Code, cookies)
	}

	req = request(s, "GET", "/", nil)
	req.Host = "testapp.example.org"
	req.AddCookie(cookies[0])
	contains(t, serve(s, req).Body.String(), "Log out")

	req = request(s, "POST", "/verdict", url.Values{"id": {"1"}, "verdict": {"relevant"}})
	req.AddCookie(cookies[0])
	if rec := serve(s, req); rec.Code != http.StatusSeeOther || verdict(t, s) != "relevant" {
		t.Errorf("POST logged in: status %d", rec.Code)
	}

	// A new token logs everyone out.
	s.Token = "n3w"
	req = request(s, "GET", "/", nil)
	req.AddCookie(cookies[0])
	if rec := serve(s, req); rec.Code != http.StatusSeeOther {
		t.Errorf("old cookie after token change: status %d", rec.Code)
	}

	rec = serve(s, request(s, "POST", "/logout", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("logout without session: status %d", rec.Code)
	}
}

// Login attempts take turns, the right token too: a guess sent while
// another attempt has the turn is not compared until the turn is free.
func TestLoginTakesTurns(t *testing.T) {
	s := newServer(t)
	s.Token = "s3cret"
	loginTurn <- struct{}{} // a wrong guess has the turn
	done := make(chan int, 1)
	go func() { done <- serve(s, request(s, "POST", "/login", url.Values{"token": {"s3cret"}})).Code }()
	select {
	case code := <-done:
		t.Fatalf("login answered %d while another attempt had the turn", code)
	case <-time.After(50 * time.Millisecond):
	}
	<-loginTurn
	if code := <-done; code != http.StatusSeeOther {
		t.Errorf("status %d after the turn, want 303", code)
	}

	// A request that gives up while waiting leaves without an answer.
	loginTurn <- struct{}{}
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(10*time.Millisecond, cancel)
	rec := serve(s, request(s, "POST", "/login", url.Values{"token": {"guess"}}).WithContext(ctx))
	<-loginTurn
	if rec.Body.Len() != 0 || len(rec.Result().Cookies()) != 0 {
		t.Errorf("gave up: status %d, body %q", rec.Code, rec.Body)
	}
}

func TestLoginPageWithoutToken(t *testing.T) {
	s := newServer(t)
	if rec := serve(s, request(s, "GET", "/login", nil)); rec.Code != http.StatusSeeOther {
		t.Errorf("GET /login without a token: status %d, want a redirect to /", rec.Code)
	}
	lacks(t, getPage(t, s, "/", http.StatusOK), "Log out")
}

func TestBindRefusesPublicWithoutToken(t *testing.T) {
	for _, listen := range []string{"0.0.0.0:0", ":0", "[::]:0", "192.0.2.10:0"} {
		s := newServer(t)
		s.Listen = listen
		ln, err := s.Bind()
		if err == nil || !strings.Contains(err.Error(), "token") {
			t.Errorf("%s: err = %v, want a token error", listen, err)
			if ln != nil {
				ln.Close()
			}
		}
	}
	s := newServer(t)
	s.Listen = "nonsense"
	if _, err := s.Bind(); err == nil {
		t.Error("listen nonsense: no error")
	}
}

func TestBindRefusesShortToken(t *testing.T) {
	for _, listen := range []string{"127.0.0.1:0", "0.0.0.0:0"} {
		s := newServer(t)
		s.Listen, s.Token = listen, "123456789012345"
		ln, err := s.Bind()
		if err == nil || !strings.Contains(err.Error(), "shorter than 16 characters") {
			t.Errorf("%s: err = %v, want a short-token error", listen, err)
			if ln != nil {
				ln.Close()
			}
		}
	}
}

func TestServeStopsOnCancel(t *testing.T) {
	s := newServer(t)
	s.Listen = "127.0.0.1:0"
	ln, err := s.Bind()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Serve(ctx, ln); err != nil {
		t.Errorf("err = %v, want nil after cancel", err)
	}
}

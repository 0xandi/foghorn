//go:debug x509usefallbackroots=1
package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
	"github.com/0xandi/foghorn/kit/store"
)

// TestMain runs the program itself when JOBS_MAIN is set, so a test can talk
// to "jobs mcp" over stdin and stdout.
func TestMain(m *testing.M) {
	if os.Getenv("JOBS_MAIN") != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

// world is everything outside the product: a board's API, a feed, an
// employer's page, a mailbox and a webhook that collects what is sent.
type world struct {
	t        *testing.T
	config   string
	postings []posting
	feed     []string // titles
	page     []string // titles
	mailbox  *imapmemserver.User
	sent     chan string // "<type>: <text>"
}

func newWorld(t *testing.T) *world {
	w := &world{t: t, sent: make(chan string, 20)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/jobs", func(rw http.ResponseWriter, _ *http.Request) { json.NewEncoder(rw).Encode(w.postings) })
	mux.HandleFunc("GET /feed", func(rw http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(rw, `<rss version="2.0"><channel><title>Board</title>`)
		for i, title := range w.feed {
			fmt.Fprintf(rw, `<item><guid>f%d</guid><title>%s</title><pubDate>%s</pubDate></item>`, i, title, time.Now().Add(-time.Hour).Format(time.RFC1123Z))
		}
		fmt.Fprint(rw, `</channel></rss>`)
	})
	mux.HandleFunc("GET /careers/", func(rw http.ResponseWriter, _ *http.Request) {
		for i, title := range w.page {
			fmt.Fprintf(rw, `<a href="/careers/%d">%s</a>`, i, title)
		}
	})
	mux.HandleFunc("POST /hook", func(_ http.ResponseWriter, r *http.Request) {
		var p struct{ Type, Text string }
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Error(err)
		}
		w.sent <- p.Type + ": " + p.Text
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	w.config = filepath.Join(t.TempDir(), "jobs.yaml")
	t.Setenv("JOBS_MAIL_USER", "me")
	t.Setenv("JOBS_MAIL_PASSWORD", "secret")
	yaml := strings.NewReplacer("BASE", srv.URL, "IMAPHOST", w.mailServer()).Replace(`
board: BASE/api/jobs?token=s3cret
digest_at: "00:00"
sources:
  - {type: rss, kind: job, name: Media board, url: BASE/feed}
  - {type: page, kind: internship, name: Harbour Radio, scope: organisation, url: BASE/careers/}
  - {type: mail, kind: freelance, name: Freelance mail, url: "imaps://IMAPHOST/INBOX", user: "${JOBS_MAIL_USER}", password: "${JOBS_MAIL_PASSWORD}", from: [alerts@mail.example]}
notify:
  alert: [BASE/hook]
  digest: [BASE/hook]
web:
  listen: 127.0.0.1:0
`)
	if err := os.WriteFile(w.config, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return w
}

// mailServer starts an in-memory IMAPS server. Its certificate is trusted
// through the go:debug line above, as the engine takes no certificates of its
// own.
func (w *world) mailServer() (addr string) {
	web := httptest.NewUnstartedServer(http.NotFoundHandler())
	web.StartTLS() // only for its certificate
	certs := web.TLS.Certificates
	trust.Do(func() {
		roots := x509.NewCertPool()
		roots.AddCert(web.Certificate()) // every httptest server has this one
		x509.SetFallbackRoots(roots)
	})
	web.Close()

	mem := imapmemserver.New()
	w.mailbox = imapmemserver.NewUser("me", "secret")
	if err := w.mailbox.Create("INBOX", nil); err != nil {
		w.t.Fatal(err)
	}
	mem.AddUser(w.mailbox)
	srv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		Caps: imap.CapSet{imap.CapIMAP4rev1: {}},
	})
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: certs})
	if err != nil {
		w.t.Fatal(err)
	}
	go srv.Serve(ln)
	w.t.Cleanup(func() { srv.Close() })
	return ln.Addr().String()
}

var trust sync.Once // SetFallbackRoots may be called once only

// literal is a message for the mail server.
type literal struct{ *strings.Reader }

func (l literal) Size() int64 { return int64(l.Reader.Len()) }

func (w *world) mail(id, title string) {
	w.t.Helper()
	msg := fmt.Sprintf("From: alerts@mail.example\r\nSubject: %s\r\nMessage-ID: <%s@mail.example>\r\nDate: %s\r\n\r\nSee https://mail.example/%s\r\n",
		title, id, time.Now().Format(time.RFC1123Z), id)
	if _, err := w.mailbox.Append("INBOX", literal{strings.NewReader(msg)}, &imap.AppendOptions{}); err != nil {
		w.t.Fatal(err)
	}
}

// run runs a command of the product and returns its output.
func (w *world) run(ctx context.Context, args ...string) string {
	w.t.Helper()
	var out bytes.Buffer
	cmd := newProduct().root(&out)
	cmd.SetArgs(append(args, "--config", w.config))
	if err := cmd.ExecuteContext(ctx); err != nil {
		w.t.Fatalf("jobs %v: %v", args, err)
	}
	return out.String()
}

// takeSent returns what was sent since the last call.
func (w *world) takeSent() (list []string) {
	for {
		select {
		case s := <-w.sent:
			list = append(list, s)
		default:
			return list
		}
	}
}

func contains(t *testing.T, what, s string, want ...string) {
	t.Helper()
	for _, sub := range want {
		if !strings.Contains(s, sub) {
			t.Errorf("%s lacks %q:\n%s", what, sub, s)
		}
	}
}

func TestJobs(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	yes := true
	applyBy := time.Now().AddDate(0, 0, 20)
	w.postings = []posting{{ID: "1", Title: "Go developer for maps", Text: "Write map servers.", URL: "https://board.example/1", Kind: "job", Employer: "Atlas Works",
		Salary: 65000, Currency: "EUR", ApplyBy: applyBy.Format(time.DateOnly), Country: "NOR", Remote: &yes, Posted: time.Now().Add(-time.Hour)}}

	// The embedded pack brings the first searches.
	contains(t, "import", w.run(ctx, "import"), "developer: Developer jobs (2 searches, 0 sources)")
	contains(t, "import developer", w.run(ctx, "import", "developer"), "Added search Go developer", "Added search Internships on the board")

	// A dry run prints the cards and the digest, and sends nothing.
	card := "[ALERT] Jobs\nGo developer for maps\nWrite map servers.\nEmployer: Atlas Works\nSalary: 65,000 EUR\nApply by: " + applyBy.Format("2 January") +
		"\nPlace: Norway\nRemote: yes\nFound by Go developer: title says “go developer”\nhttps://board.example/1\n"
	contains(t, "dry run", w.run(ctx, "poll", "--dry-run", "--since", "7d"), card, "Jobs digest", "1 new item", "All 4 sources OK")

	// The first poll only records what is there.
	w.run(ctx, "poll")
	if sent := w.takeSent(); len(sent) > 0 {
		t.Errorf("the first poll sent %q", sent)
	}

	// A search made by an agent; then every source has something new.
	mcpTools(t, w, func(call func(tool string, args map[string]any) string) {
		contains(t, "save_search", call("save_search", map[string]any{"name": "On air", "words": []string{"radio", "presenter"}}), `"name":"On air"`, `"notify":"summary"`)
	})
	next := w.postings[0]
	next.ID, next.Title, next.URL = "2", "Golang engineer", "https://board.example/2"
	low := next
	low.ID, low.Title, low.Salary = "3", "Junior golang engineer", 30000 // below the search's amount
	w.postings = append(w.postings, next, low)
	w.feed = []string{"Presenter for the morning show", "Accountant"}
	w.page = []string{"Radio summer internship"}
	w.mail("m1", "Presenter wanted for one week")

	w.run(ctx, "poll")
	sent := w.takeSent()
	if len(sent) != 1 || !strings.HasPrefix(sent[0], "alert: [ALERT] Jobs\nGolang engineer\n") {
		t.Errorf("sent %q, want one alert for the Go job", sent)
	}

	// serve sends the rest as one digest. digest_at is midnight, so it is due.
	serveCtx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	var digest []string
	go func() {
		select {
		case s := <-w.sent:
			digest = append(digest, s)
		case <-serveCtx.Done():
		}
		stop()
	}()
	w.run(serveCtx, "serve")
	<-serveCtx.Done()
	if digest = append(digest, w.takeSent()...); len(digest) != 1 {
		t.Fatalf("serve sent %q, want one digest", digest)
	}
	contains(t, "digest", digest[0], "digest: Jobs digest", "4 new items", "2 posts were dropped as not relevant; see the web page, Openings, Dropped.",
		"- [alert] Golang engineer · Employer: Atlas Works, Salary: 65,000 EUR, Apply by: ", "- [digest] Presenter for the morning show", "- [digest] Radio summer internship", "- [digest] Presenter wanted for one week")

	pages(t, w)
	mcpTools(t, w, func(call func(tool string, args map[string]any) string) {
		contains(t, "search_items", call("search_items", map[string]any{"search": "Go developer"}), `"title":"Golang engineer"`, `"salary":{"amount":65000,"currency":"EUR"}`, `"name":"Atlas Works"`)
		contains(t, "search_items", call("search_items", map[string]any{"kind": "freelance"}), "Presenter wanted for one week", "Freelance mail")
		contains(t, "list_entities", call("list_entities", nil), "Atlas Works", "Harbour Radio", `"role":"employer"`)
		contains(t, "source_health", call("source_health", nil), "board")
	})
}

// pages opens every page, as serve sets the web interface up.
func pages(t *testing.T, w *world) {
	p := newProduct()
	c, err := p.load(w.config)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(c.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv := p.web(w.config, st)
	srv.Listen = "127.0.0.1:8484"
	srv.Describe = func() ([]core.SourceInfo, error) {
		plan, _, err := p.watch(w.config)
		return engine.Describe(plan.Pollers, nil), err
	}
	h := srv.Handler()
	get := func(path string) string {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil)
		req.Host = srv.Listen
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `class="alarm" role="alert"`) {
			t.Errorf("GET %s: %d\n%s", path, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	items, err := st.Items(store.ItemFilter{Query: "Golang engineer", MinLevel: core.LevelAlert})
	if err != nil || len(items) != 1 {
		t.Fatalf("items %v, %v", items, err)
	}

	contains(t, "dashboard", get("/"), "Openings", "<mark>Golang</mark> engineer", "Atlas Works")
	contains(t, "results", get("/results"), "<title>Openings · Jobs</title>", "Find a title or employer", "Apply by", "65k <small>EUR</small>", "Atlas Works", "Norway",
		"<mark>Presenter</mark> for the morning show", "Media board", "Harbour Radio", "Internships", "Freelance", "Highest salary")
	contains(t, "opened job", get(fmt.Sprintf("/results?open=%d", items[0].ID)), "Found by Go developer: title says “golang”", "65,000 EUR. Apply by: ", "Remote: yes", "Open in Job board")
	contains(t, "dropped", get("/results?show=dropped"), "Accountant", "Junior golang engineer")
	contains(t, "stored", get("/results?show=stored"), "Accountant", "<mark>Golang</mark> engineer")
	if body := get("/results?q=" + url.QueryEscape("Presenter")); !strings.Contains(body, "morning show") || strings.Contains(body, "Atlas Works") {
		t.Error("the filter by title does not work")
	}
	contains(t, "favourites", get("/favourites"), "No favourites yet")
	contains(t, "searches", get("/searches"), "Go developer", "On air", "Tells you at once", "Daily summary")
	contains(t, "new search", get("/searches/new"), "Kind of work", "Employer", "Time left to apply", "Job board", "Harbour Radio", "Norway")
	contains(t, "search settings", get("/searches/edit?id=1"), "golang", "Search settings")
	contains(t, "sources", get("/sources"), "Job board", "Media board", "Harbour Radio", "Freelance mail", "Individual employers", "They collect jobs of many employers.", "Kind of work")
}

// mcpTools runs "jobs mcp" and hands do a func that calls one of its tools.
func mcpTools(t *testing.T, w *world, do func(call func(tool string, args map[string]any) string)) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "mcp", "--config", w.config)
	cmd.Env = append(os.Environ(), "JOBS_MAIN=1")
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(t.Context(), &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	do(func(tool string, args map[string]any) string {
		t.Helper()
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("%s: %v %+v", tool, err, res)
		}
		text := res.Content[0].(*mcp.TextContent).Text
		if strings.Contains(text, "s3cret") {
			t.Errorf("%s shows the token: %s", tool, text)
		}
		return text
	})
}

func TestConfig(t *testing.T) {
	for yaml, want := range map[string]string{
		"sources: []": "board: the address",
		"board: https://board.example\nsources:\n  - {type: rss, kind: gig, url: https://board.example/feed}": `unknown kind "gig"`,
		"board: https://board.example\nsources:\n  - {type: exec, command: [ls]}":                             "command sources are not allowed",
	} {
		path := filepath.Join(t.TempDir(), "jobs.yaml")
		if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := newProduct().load(path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %s", yaml, err, want)
		}
	}
}

// A product may use the engine only, never the code of another product.
func TestImportsOnlyKit(t *testing.T) {
	const module = "github.com/0xandi/foghorn/"
	out, err := exec.Command("go", "list", "-deps", "-test", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	for pkg := range strings.Lines(string(out)) {
		pkg, _, _ = strings.Cut(strings.TrimSpace(pkg), " ")
		if rest, ok := strings.CutPrefix(pkg, module); ok && !strings.HasPrefix(rest, "kit/") && !strings.HasPrefix(rest, "examples/jobs") {
			t.Errorf("jobs depends on %s", pkg)
		}
	}
}

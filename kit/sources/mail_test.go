package sources

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"github.com/0xandi/foghorn/kit/core"
)

// Two messages as a mail server stores them: plain text, and HTML only in
// another charset.
const (
	plainMail = "From: Board Alerts <Alerts@Board.example>\r\n" +
		"To: me@home.example\r\n" +
		"Subject: New gig: Jazz\r\n night at the harbour\r\n" +
		"Date: Tue, 22 Dec 2026 09:10:00 +0100\r\n" +
		"Message-ID: <abc123@board.example>\r\n" +
		"Content-Type: multipart/alternative; boundary=XX\r\n" +
		"\r\n" +
		"--XX\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n" +
		"\r\n" +
		"A new gig fits your profile.\r\n\r\nRead it at https://board.example/gigs/42.\r\n" +
		"--XX\r\n" +
		"Content-Type: text/html; charset=utf-8\r\n" +
		"\r\n" +
		"<p>A new gig. <a href=\"https://board.example/gigs/42?a=1&amp;b=2\">Read</a></p>\r\n" +
		"--XX--\r\n"
	htmlMail = "From: =?iso-8859-1?q?K=F6ln_Hall?= <news@hall.example>\r\n" +
		"Subject: =?iso-8859-1?q?Gro=DFe_B=FChne?=\r\n" +
		"Content-Type: text/html; charset=iso-8859-1\r\n" +
		"Content-Transfer-Encoding: quoted-printable\r\n" +
		"\r\n" +
		"<h1>Gro=DFe B=FChne</h1><p>Bewerbung bis Freitag: <a href=3D\"https://hall.example/b=\r\n" +
		"uehne\">hier</a></p>\r\n"
)

func TestParseMail(t *testing.T) {
	m, err := parseMail(7, []byte(plainMail))
	if err != nil {
		t.Fatal(err)
	}
	if m.UID != 7 || m.MessageID != "abc123@board.example" || m.From != "alerts@board.example" ||
		m.Subject != "New gig: Jazz night at the harbour" || !m.Date.Equal(time.Date(2026, 12, 22, 8, 10, 0, 0, time.UTC)) {
		t.Errorf("headers: %+v", m)
	}
	if m.Text != "A new gig fits your profile.\nRead it at https://board.example/gigs/42." {
		t.Errorf("text = %q", m.Text)
	}
	if want := []string{"https://board.example/gigs/42", "https://board.example/gigs/42?a=1&b=2"}; !slices.Equal(m.Links, want) {
		t.Errorf("links = %q, want %q", m.Links, want)
	}

	m, err = parseMail(8, []byte(htmlMail))
	if err != nil {
		t.Fatal(err)
	}
	if m.From != "news@hall.example" || m.Subject != "Große Bühne" || m.MessageID != "" || !m.Date.IsZero() {
		t.Errorf("headers: %+v", m)
	}
	if m.Text != "Große Bühne\nBewerbung bis Freitag: hier" {
		t.Errorf("text = %q", m.Text)
	}
	if !slices.Equal(m.Links, []string{"https://hall.example/buehne"}) {
		t.Errorf("links = %q", m.Links)
	}
}

func TestFromAllowed(t *testing.T) {
	from := []string{"Alerts@Board.example", "hall.example", "@club.example"}
	for addr, want := range map[string]bool{
		"alerts@board.example": true,
		"other@board.example":  false,
		"news@hall.example":    true,
		"x@sub.hall.example":   false,
		"x@club.example":       true,
		"x@evil.example":       false,
		"":                     false,
	} {
		if got := fromAllowed(addr, from); got != want {
			t.Errorf("fromAllowed(%q) = %v, want %v", addr, got, want)
		}
	}
	if fromSearch("hall.example") != "@hall.example" || fromSearch(" A@B.example ") != "a@b.example" {
		t.Error("fromSearch")
	}
}

func TestMailNeedsImaps(t *testing.T) {
	_, err := FetchMail(t.Context(), mailSource("https://mail.example/INBOX"), "u", "p", 0, 0, 50)
	if err == nil || !strings.Contains(err.Error(), "imaps") {
		t.Errorf("err = %v", err)
	}
}

func mailSource(u string) core.Source {
	return core.Source{Type: "mail", URL: u, User: "${U}", Password: "${P}", From: []string{"alerts@board.example"}}
}

// literal is a message for imapmemserver's Append.
type literal struct{ *strings.Reader }

func (l literal) Size() int64 { return int64(l.Reader.Len()) }

func rawMessage(from, subject string) literal {
	return literal{strings.NewReader("From: " + from + "\r\nSubject: " + subject + "\r\nMessage-ID: <" + subject + "@x>\r\n\r\nSee https://board.example/" + subject + "\r\n")}
}

// imapServer starts an in-memory IMAPS server with user u, password p and
// the folder INBOX, and makes FetchMail trust its certificate.
func imapServer(t *testing.T) (addr string, user *imapmemserver.User) {
	t.Helper()
	web := httptest.NewUnstartedServer(http.NotFoundHandler())
	web.StartTLS() // only for its certificate
	cert, pool := web.TLS.Certificates, web.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	web.Close()
	mem := imapmemserver.New()
	user = imapmemserver.NewUser("u", "p")
	if err := user.Create("INBOX", nil); err != nil {
		t.Fatal(err)
	}
	mem.AddUser(user)
	srv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return &watchedSession{mem.NewSession()}, nil, nil
		},
		Caps:   imap.CapSet{imap.CapIMAP4rev1: {}},
		Logger: discardLogger{},
	})
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: cert})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	old := mailRootCAs
	mailRootCAs = pool
	t.Cleanup(func() { mailRootCAs = old })
	return ln.Addr().String(), user
}

// bodyFetches lists the UID sets whose bodies the test server sent.
var (
	bodyMu      sync.Mutex
	bodyFetches []string
)

// watchedSession records every body fetch of its session.
type watchedSession struct{ imapserver.Session }

func (s *watchedSession) Fetch(w *imapserver.FetchWriter, numSet imap.NumSet, options *imap.FetchOptions) error {
	if len(options.BodySection) > 0 {
		bodyMu.Lock()
		bodyFetches = append(bodyFetches, numSet.String())
		bodyMu.Unlock()
	}
	return s.Session.Fetch(w, numSet, options)
}

// A FROM search matches the display name and longer domains too; those
// messages' bodies are never fetched.
func TestFetchMailOtherSenders(t *testing.T) {
	addr, user := imapServer(t)
	for i, from := range []string{"x@hall.example.evil.example", `"Fwd @hall.example" <someone@private.example>`, "x@hall.example"} {
		if _, err := user.Append("INBOX", rawMessage(from, fmt.Sprintf("m%d", i+1)), &imap.AppendOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	_, port, _ := net.SplitHostPort(addr)
	src := mailSource("imaps://127.0.0.1:" + port + "/INBOX")
	src.From = []string{"hall.example"}
	bodyMu.Lock()
	bodyFetches = nil
	bodyMu.Unlock()
	res, err := FetchMail(t.Context(), src, "u", "p", 1, 0, 10) // validity 1: the folder's differs, so a restart
	if err != nil {
		t.Fatal(err)
	}
	bodyMu.Lock()
	defer bodyMu.Unlock()
	if subjects(res) != "m3" || res.LastUID != 3 || len(bodyFetches) != 1 || bodyFetches[0] != "3" {
		t.Errorf("messages %q, last %d, bodies fetched %v; want m3, 3, [3]", subjects(res), res.LastUID, bodyFetches)
	}
}

type discardLogger struct{}

func (discardLogger) Printf(string, ...any) {}

func TestFetchMail(t *testing.T) {
	addr, user := imapServer(t)
	for i, from := range []string{"alerts@board.example", "spam@evil.example", "Alerts@Board.example", "x@hall.example"} {
		if _, err := user.Append("INBOX", rawMessage(from, fmt.Sprintf("m%d", i+1)), &imap.AppendOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	_, port, _ := net.SplitHostPort(addr)
	src := mailSource("imaps://127.0.0.1:" + port + "/INBOX")
	src.From = []string{"alerts@board.example", "hall.example"}
	ctx := t.Context()

	// First read: the newest 2, only to record.
	res, err := FetchMail(ctx, src, "u", "p", 0, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if res.UIDValidity == 0 || res.LastUID != 4 || subjects(res) != "m3 m4" {
		t.Fatalf("first read: validity %d, last %d, %s", res.UIDValidity, res.LastUID, subjects(res))
	}
	if m := res.Messages[0]; m.MessageID != "m3@x" || m.From != "alerts@board.example" || len(m.Links) != 1 {
		t.Errorf("message: %+v", m)
	}
	// Nothing new after it; then one new message, oldest first.
	res, err = FetchMail(ctx, src, "u", "p", res.UIDValidity, 4, 2)
	if err != nil || len(res.Messages) != 0 || res.LastUID != 4 {
		t.Fatalf("no news: %+v, %v", res, err)
	}
	user.Append("INBOX", rawMessage("alerts@board.example", "m5"), &imap.AppendOptions{})
	user.Append("INBOX", rawMessage("x@hall.example", "m6"), &imap.AppendOptions{})
	user.Append("INBOX", rawMessage("alerts@board.example", "m7"), &imap.AppendOptions{})
	res, err = FetchMail(ctx, src, "u", "p", res.UIDValidity, 4, 2)
	if err != nil || subjects(res) != "m5 m6" || res.LastUID != 6 {
		t.Fatalf("news: %s, last %d, %v", subjects(res), res.LastUID, err)
	}
	// Another UIDVALIDITY: read again from the start.
	res2, err := FetchMail(ctx, src, "u", "p", res.UIDValidity+1, 6, 2)
	if err != nil || subjects(res2) != "m6 m7" || res2.LastUID != 7 {
		t.Fatalf("new validity: %s, last %d, %v", subjects(res2), res2.LastUID, err)
	}

	// Nothing was marked read.
	conn, err := tls.Dial("tcp", addr, &tls.Config{RootCAs: mailRootCAs, ServerName: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	c := imapclient.New(conn, nil)
	defer c.Close()
	if err := c.Login("u", "p").Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
		t.Fatal(err)
	}
	var all imap.UIDSet
	all.AddRange(1, 0)
	msgs, err := c.Fetch(all, &imap.FetchOptions{Flags: true, UID: true}).Collect()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		for _, f := range m.Flags {
			if f == imap.FlagSeen {
				t.Errorf("message %d marked seen", m.UID)
			}
		}
	}

	// A refused login is ErrAuth, and no error shows the password.
	_, err = FetchMail(ctx, src, "u", "wrong-secret", 0, 0, 2)
	if !errors.Is(err, ErrAuth) || strings.Contains(err.Error(), "wrong-secret") {
		t.Errorf("wrong password: %v", err)
	}
}

func subjects(res MailResult) string {
	var s []string
	for _, m := range res.Messages {
		s = append(s, m.Subject)
	}
	return strings.Join(s, " ")
}

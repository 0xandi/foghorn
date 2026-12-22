package engine

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/sources"
	"github.com/0xandi/foghorn/kit/store"
)

func TestMailEntries(t *testing.T) {
	src := core.Source{Type: "mail"}
	date := time.Date(2026, 12, 22, 8, 10, 0, 0, time.UTC)
	got := MailEntries(src, sources.Mail{UID: 7, MessageID: "abc@board.example", From: "alerts@board.example", Subject: "New gig: Jazz night",
		Date: date, Text: "A new gig.", Links: []string{"https://board.example/gigs/42", "https://board.example/x"}})
	want := core.Entry{GUID: "abc@board.example", Title: "New gig: Jazz night", Text: "A new gig.", URL: "https://board.example/gigs/42", Published: date}
	if len(got) != 1 || got[0].GUID != want.GUID || got[0].Title != want.Title || got[0].Text != want.Text || got[0].URL != want.URL || !got[0].Published.Equal(date) {
		t.Errorf("MailEntries = %+v, want %+v", got, want)
	}
	got = MailEntries(src, sources.Mail{UID: 9, From: "news@hall.example", Text: "Hello"})
	if len(got) != 1 || got[0].GUID != "uid:9" || got[0].Title != "Mail from news@hall.example" || got[0].URL != "" || !got[0].Published.IsZero() {
		t.Errorf("MailEntries without id = %+v", got)
	}
}

func TestMailCursor(t *testing.T) {
	for in, want := range map[string][2]uint32{"": {0, 0}, "7:42": {7, 42}, "x:1": {0, 0}, "7": {0, 0}, "4294967295:1": {4294967295, 1}} {
		if v, l := mailCursor(in); v != want[0] || l != want[1] {
			t.Errorf("mailCursor(%q) = %d, %d", in, v, l)
		}
	}
}

type nothingSent struct{}

func (nothingSent) Alert(context.Context, core.Item) error    { return nil }
func (nothingSent) Digest(context.Context, core.Digest) error { return nil }

// fetchCall is what Mailbox passed to its fetch func.
type fetchCall struct {
	user, password  string
	validity, after uint32
}

func TestMailboxPoll(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "kit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	t.Setenv("BOX_USER", "me@example.net")
	t.Setenv("BOX_PASSWORD", "s3cret")
	good := core.Source{Type: "mail", Name: "Board alerts", URL: "imaps://mail.example.net/INBOX", User: "${BOX_USER}", Password: "${BOX_PASSWORD}", From: []string{"alerts@board.example"}}
	unset := good
	unset.Name, unset.Password, unset.From = "Hall news", "${BOX_NOT_SET}", []string{"news@hall.example"}
	sub := core.Subject{ID: "gigs", Name: "Gigs", Sources: []core.Source{good, unset}}

	all := core.Search{Name: "Everything", NoAmount: true, Notify: core.NotifySummary}
	if err := st.SaveSearch(&all, time.Now()); err != nil {
		t.Fatal(err)
	}

	var calls []fetchCall
	var answer sources.MailResult
	var answerErr error
	mb := &Mailbox{Subject: sub, fetch: func(_ context.Context, src core.Source, user, password string, validity, after uint32, max int) (sources.MailResult, error) {
		if src.Name != good.Name || max != mailMax {
			t.Errorf("fetch for %q, max %d", src.Name, max)
		}
		calls = append(calls, fetchCall{user, password, validity, after})
		return answer, answerErr
	}}
	at := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	e := &Engine{Store: st, Notify: nothingSent{}, Load: func() (Plan, error) { return Plan{Pollers: []Poller{mb}}, nil }, Now: func() time.Time { return at }}
	msg := func(uid uint32) sources.Mail {
		return sources.Mail{UID: uid, MessageID: "m" + string(rune('0'+uid)) + "@board.example", From: "alerts@board.example", Subject: "Gig " + string(rune('0'+uid))}
	}
	items := func() int {
		its, err := st.Items(store.ItemFilter{MinLevel: core.LevelDrop})
		if err != nil {
			t.Fatal(err)
		}
		return len(its)
	}
	key, unsetKey := good.Key("gigs"), unset.Key("gigs")

	// First read: only recorded.
	answer = sources.MailResult{UIDValidity: 7, LastUID: 3, Messages: []sources.Mail{msg(1), msg(2), msg(3)}}
	if err := e.Poll(t.Context()); err != nil {
		t.Fatal(err)
	}
	s, _ := st.SourceState(key)
	if s.Cursor != "7:3" || s.BaselineAt.IsZero() || items() != 0 {
		t.Fatalf("first read: cursor %q, baseline %v, %d items", s.Cursor, s.BaselineAt, items())
	}
	if calls[0] != (fetchCall{"me@example.net", "s3cret", 0, 0}) {
		t.Errorf("first fetch: %+v", calls[0])
	}
	if s, _ := st.SourceState(unsetKey); s.Failures != 1 || s.LastError != "the environment variable BOX_NOT_SET is not set" || s.ErrorKind != "" {
		t.Errorf("unset secret: %+v", s)
	}

	// Then new messages are items, read after the cursor.
	at = at.Add(time.Hour)
	answer = sources.MailResult{UIDValidity: 7, LastUID: 4, Messages: []sources.Mail{msg(4)}}
	e.Poll(t.Context())
	if calls[1] != (fetchCall{"me@example.net", "s3cret", 7, 3}) || items() != 1 {
		t.Errorf("second read: %+v, %d items", calls[1], items())
	}
	its, _ := st.Items(store.ItemFilter{MinLevel: core.LevelDrop})
	if it := its[0]; it.Title != "Gig 4" || it.GUID != "m4@board.example" || it.Level != core.LevelDigest || it.SourceKey != key {
		t.Errorf("item: %+v", it)
	}

	// Another UIDVALIDITY: recorded again, not stored.
	at = at.Add(time.Hour)
	answer = sources.MailResult{UIDValidity: 9, LastUID: 2, Messages: []sources.Mail{msg(5)}}
	e.Poll(t.Context())
	if s, _ := st.SourceState(key); s.Cursor != "9:2" || items() != 1 {
		t.Errorf("new validity: cursor %q, %d items", s.Cursor, items())
	}

	// A refused login is an auth failure; the cursor stays.
	at = at.Add(time.Hour)
	answerErr = sources.ErrAuth
	e.Poll(t.Context())
	if s, _ := st.SourceState(key); s.ErrorKind != "auth" || s.Failures != 1 || s.Cursor != "9:2" {
		t.Errorf("auth failure: %+v", s)
	}

	infos := mb.Describe()
	if len(infos) != 2 || infos[0] != (core.SourceInfo{Key: key, Name: "Board alerts", Arrival: core.ArrivalMail, Access: core.AccessLogin, Scope: core.ScopePlatform, Config: true}) {
		t.Errorf("Describe = %+v", infos)
	}
}

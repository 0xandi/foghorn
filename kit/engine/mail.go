package engine

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/0xandi/foghorn/kit/config"
	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/sources"
	"github.com/0xandi/foghorn/kit/store"
)

// mailMax is how many messages one poll reads from a mailbox source.
const mailMax = 50

// Mailbox polls the mail sources of its subject: mailbox folders read over
// IMAPS, only reading (sources.FetchMail), only the messages of each
// source's senders (From). Each source keeps the folder's UIDVALIDITY and
// the last UID read in its cursor, "<uidvalidity>:<lastuid>". The first
// read, and a read after the folder's UIDVALIDITY changed, only records
// what it finds (like a feed's first poll); later reads store the new
// messages as entries. User and Password are expanded from the environment
// when the source is read; an unset variable fails only that source.
type Mailbox struct {
	Subject core.Subject                                       // its Sources are the mail sources
	Level   LevelFunc                                          // nil: every entry is alert
	Parse   func(src core.Source, m sources.Mail) []core.Entry // nil = MailEntries

	// fetch replaces sources.FetchMail in tests.
	fetch func(ctx context.Context, src core.Source, user, password string, validity, after uint32, max int) (sources.MailResult, error)
}

// Keys implements Poller.
func (m *Mailbox) Keys() (polled, others []string) {
	for _, src := range m.Subject.Sources {
		polled = append(polled, src.Key(m.Subject.ID))
	}
	return polled, nil
}

// Describe implements Describer.
func (m *Mailbox) Describe() []core.SourceInfo {
	var out []core.SourceInfo
	for _, src := range m.Subject.Sources {
		out = append(out, describe(src, m.Subject.ID))
	}
	return out
}

// Poll implements Poller.
func (m *Mailbox) Poll(ctx context.Context, r *Run) error {
	for _, src := range m.Subject.Sources {
		if err := m.source(ctx, r, src); err != nil {
			return err
		}
	}
	return nil
}

func (m *Mailbox) source(ctx context.Context, r *Run, src core.Source) error {
	sub := m.Subject
	key := src.Key(sub.ID)
	st, ok, err := r.State(key)
	if err != nil || !ok {
		return err
	}
	login, err := config.ExpandSource(src)
	if err != nil {
		return r.Fail(ctx, st, err)
	}
	validity, after := mailCursor(st.Cursor)
	fetch := m.fetch
	if fetch == nil {
		fetch = sources.FetchMail
	}
	res, err := fetch(ctx, src, login.User, login.Password, validity, after, mailMax)
	if err != nil {
		return r.Fail(ctx, st, err)
	}
	first := st.BaselineAt.IsZero() || res.UIDValidity != validity
	parse := m.Parse
	if parse == nil {
		parse = MailEntries
	}
	return r.Store.Tx(func(tx *store.Store) error {
		for _, msg := range res.Messages {
			for _, en := range parse(src, msg) {
				r.complete(src, &en)
				isNew, err := r.IsNew(tx, key, first, en)
				if err != nil {
					return err
				}
				if isNew {
					level, reason := m.Level.rate(en, src, r.Now)
					if err := r.Save(tx, key, sub, en, level, reason); err != nil {
						return err
					}
				}
				if err := tx.MarkSeen(key, en); err != nil {
					return err
				}
			}
		}
		st.Cursor = fmt.Sprintf("%d:%d", res.UIDValidity, res.LastUID)
		r.Succeed(&st)
		return tx.SaveSourceState(st)
	})
}

// mailCursor reads "<uidvalidity>:<lastuid>"; anything else is 0, 0.
func mailCursor(cursor string) (validity, last uint32) {
	v, l, ok := strings.Cut(cursor, ":")
	vn, err1 := strconv.ParseUint(v, 10, 32)
	ln, err2 := strconv.ParseUint(l, 10, 32)
	if !ok || err1 != nil || err2 != nil {
		return 0, 0
	}
	return uint32(vn), uint32(ln)
}

// MailEntries makes one entry of a message: GUID its Message-ID (else
// "uid:<n>"), Title its subject, Text its text, URL its first link and
// Published its date.
func MailEntries(src core.Source, m sources.Mail) []core.Entry {
	en := core.Entry{GUID: m.MessageID, Title: m.Subject, Text: m.Text, Published: m.Date}
	if en.GUID == "" {
		en.GUID = fmt.Sprintf("uid:%d", m.UID)
	}
	if en.Title == "" {
		en.Title = "Mail from " + m.From
	}
	if len(m.Links) > 0 {
		en.URL = m.Links[0]
	}
	return []core.Entry{en}
}

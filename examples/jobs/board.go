package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
	"github.com/0xandi/foghorn/kit/sources"
	"github.com/0xandi/foghorn/kit/store"
)

// maxBoardBytes caps the board's answer.
const maxBoardBytes = 5 << 20

// board polls the JSON API of a job board: a source of the product's own,
// because no feed carries the salary and the last day to apply.
type board struct {
	url     string
	client  *sources.Client
	subject core.Subject
}

// posting is a job as the API gives it.
type posting struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Text     string    `json:"text"`
	URL      string    `json:"url"`
	Kind     string    `json:"kind"`
	Employer string    `json:"employer"`
	Salary   float64   `json:"salary"` // a year; 0 = not stated
	Currency string    `json:"currency"`
	ApplyBy  string    `json:"apply_by"` // YYYY-MM-DD, or ""
	Country  string    `json:"country"`  // ISO 3166-1 alpha-3
	Remote   *bool     `json:"remote"`
	Posted   time.Time `json:"posted"`
}

func (b *board) key() string { return "board:" + b.url }

// Keys implements engine.Poller.
func (b *board) Keys() (polled, others []string) { return []string{b.key()}, nil }

// Describe implements engine.Describer: the name packs and people use.
func (b *board) Describe() []core.SourceInfo {
	return []core.SourceInfo{{Key: b.key(), Name: "Job board", Arrival: core.ArrivalAPI, Access: core.AccessOpen, Scope: core.ScopePlatform}}
}

// Poll implements engine.Poller.
func (b *board) Poll(ctx context.Context, r *engine.Run) error {
	st, ok, err := r.State(b.key())
	if err != nil || !ok {
		return err
	}
	postings, res, err := b.fetch(ctx, st)
	if err != nil {
		return r.Fail(ctx, st, err)
	}
	first := st.BaselineAt.IsZero()
	return r.Store.Tx(func(tx *store.Store) error {
		for _, p := range postings {
			en := p.entry()
			// A stored posting is saved again: its salary or last day may have
			// changed.
			_, err := tx.Record(b.key(), en.GUID, b.subject.ID)
			known := err == nil
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
			isNew, err := r.IsNew(tx, b.key(), first, en)
			if err != nil {
				return err
			}
			if isNew || known {
				if err := r.Save(tx, b.key(), b.subject, en, core.LevelAlert, ""); err != nil {
					return err
				}
			}
			if err := tx.MarkSeen(b.key(), en); err != nil {
				return err
			}
		}
		st.ETag, st.LastModified = res.ETag, res.LastModified
		r.Succeed(&st)
		return tx.SaveSourceState(st)
	})
}

func (b *board) fetch(ctx context.Context, st core.SourceState) ([]posting, sources.Result, error) {
	body, res, err := b.client.Get(ctx, b.url, st.ETag, st.LastModified, maxBoardBytes)
	if err != nil || res.NotModified {
		return nil, res, err
	}
	var list []posting
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, res, fmt.Errorf("read the board's answer: %w", err)
	}
	return list, res, nil
}

// entry is the posting as the engine stores it. Facts the board does not
// state are left out.
func (p posting) entry() core.Entry {
	en := core.Entry{GUID: p.ID, Title: p.Title, Text: p.Text, URL: p.URL, Kind: p.Kind, Published: p.Posted}
	if p.Employer != "" {
		en.Orgs = []core.Org{{Role: roleEmployer, Name: p.Employer}}
	}
	if p.Salary > 0 {
		core.SetFact(&en, factSalary, core.Money{Amount: p.Salary, Currency: p.Currency})
	}
	if day, err := time.Parse(time.DateOnly, p.ApplyBy); err == nil {
		core.SetFact(&en, factApplyBy, core.Date{At: day})
	}
	if p.Country != "" {
		core.SetFact(&en, factPlace, []string{p.Country})
	}
	if p.Remote != nil {
		core.SetFact(&en, factRemote, *p.Remote)
	}
	return en
}

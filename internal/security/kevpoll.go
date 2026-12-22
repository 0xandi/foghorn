package security

import (
	"context"
	"slices"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
	"github.com/0xandi/foghorn/kit/store"
)

// kevKey is the state key of the KEV catalogue. Its seen GUIDs are the CVEs
// listed so far.
const kevKey = "kev"

// kevPoller polls the CISA KEV catalogue with a conditional GET and handles
// each newly listed CVE, oldest first, in one transaction with its state. The
// first poll records all CVEs as seen except those added at or after Since.
type kevPoller struct {
	client *Client
	techs  []Technology
}

func (p *kevPoller) Keys() (polled, others []string) { return []string{kevKey}, nil }

func (p *kevPoller) Describe() []core.SourceInfo {
	return []core.SourceInfo{sourceInfo(kevKey, "Known Exploited Vulnerabilities catalogue")}
}

func (p *kevPoller) Poll(ctx context.Context, r *engine.Run) error {
	st, ok, err := r.State(kevKey)
	if err != nil || !ok {
		return err
	}
	res, err := p.client.FetchKEV(ctx, st.ETag, st.LastModified)
	if err != nil {
		return r.Fail(ctx, st, err)
	}
	first := st.BaselineAt.IsZero()
	return r.Store.Tx(func(tx *store.Store) error {
		for _, en := range slices.Backward(res.Entries) {
			isNew, err := r.IsNew(tx, kevKey, first, en)
			if err != nil {
				return err
			}
			if isNew {
				if err := p.listed(tx, r, en); err != nil {
					return err
				}
			}
			if err := tx.MarkSeen(kevKey, en); err != nil {
				return err
			}
		}
		st.ETag, st.LastModified = res.ETag, res.LastModified
		r.Succeed(&st)
		return tx.SaveSourceState(st)
	})
}

// listed escalates every stored item of a watched technology that has the
// entry's CVE as a key, then creates an alert for every technology whose KEV
// identifiers match the entry. An item already sent as an alert is sent
// again, once, because now it is actively exploited.
func (p *kevPoller) listed(tx *store.Store, r *engine.Run, en core.Entry) error {
	items, err := tx.ItemsWithKey(en.GUID)
	if err != nil {
		return err
	}
	for _, it := range items {
		watched := slices.ContainsFunc(p.techs, func(t Technology) bool { return t.ID == it.SubjectID })
		f := FieldsOf(it.Entry)
		if !watched || f.KEV && it.Level == core.LevelAlert {
			continue
		}
		f.KEV = true
		it.SetExtra(f)
		r.AlertAgain(&it, "now actively exploited (CISA KEV)")
		engine.AddReport(&it, kevKey, en, r.Now)
		if err := tx.UpdateItem(&it); err != nil {
			return err
		}
	}
	f := FieldsOf(en)
	for _, t := range p.techs {
		matches := func(ident string) bool { return KEVMatch(ident, f.Vendor, f.Product) }
		if slices.ContainsFunc(t.KEV, matches) {
			level, reason := VulnLevel(en)
			if err := r.Save(tx, kevKey, t.Subject(), en, level, reason); err != nil {
				return err
			}
		}
	}
	return nil
}

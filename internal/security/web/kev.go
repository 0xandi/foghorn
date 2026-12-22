package web

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/0xandi/foghorn/internal/security"
	"github.com/0xandi/foghorn/kit/core"
)

// kevCacheFor is how long the page keeps the CISA KEV catalogue.
const kevCacheFor = time.Hour

// kevCache holds the CISA KEV catalogue, so a few saves in a row download it
// once.
type kevCache struct {
	mu      sync.Mutex
	at      time.Time // when entries were fetched; zero = never
	entries []core.Entry
}

// kevNotes checks the KEV names in names that known lacks against the CISA
// KEV catalogue and returns the notes for the status line: a name CISA never
// listed, or a vendor-only name and the products that would narrow it (see
// security.KEVName.Note). It returns "" without a Client or new names, and
// when the catalogue cannot be fetched (logged as a warning).
func (s *Server) kevNotes(ctx context.Context, names, known []string) string {
	names = slices.DeleteFunc(slices.Clone(names), func(n string) bool { return slices.Contains(known, n) })
	if s.Client == nil || len(names) == 0 {
		return ""
	}
	entries, err := s.kevEntries(ctx)
	if err != nil {
		s.Logger().Warn("web: could not check KEV names", "err", err)
		return ""
	}
	return strings.Join(security.KEVNotes(entries, names, time.Now()), " ")
}

// kevEntries returns the CISA KEV catalogue, fetched at most once an hour.
func (s *Server) kevEntries(ctx context.Context) ([]core.Entry, error) {
	s.kev.mu.Lock()
	defer s.kev.mu.Unlock()
	if !s.kev.at.IsZero() && time.Since(s.kev.at) < kevCacheFor {
		return s.kev.entries, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := s.Client.FetchKEV(ctx, "", "")
	if err != nil {
		return nil, err
	}
	s.kev.entries, s.kev.at = res.Entries, time.Now()
	return res.Entries, nil
}

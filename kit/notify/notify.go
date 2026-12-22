// Package notify formats alerts and digests as plain text cards and sends
// them: http(s) URLs receive JSON, every other URL goes through Shoutrrr.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/nicholas-fedor/shoutrrr/pkg/router"
	"github.com/nicholas-fedor/shoutrrr/pkg/types"

	"github.com/0xandi/foghorn/kit/core"
)

// sendTimeout bounds each send to one URL.
const sendTimeout = 30 * time.Second

// AlertJSON is one alert in webhook payloads, for apps without a Format.JSON.
type AlertJSON struct {
	ID          int64           `json:"id"`
	Level       string          `json:"level"`
	Subject     string          `json:"subject"`
	SubjectName string          `json:"subject_name"`
	Title       string          `json:"title"`
	Summary     string          `json:"summary"`
	URL         string          `json:"url"`
	Keys        []string        `json:"keys,omitempty"`
	Extra       json.RawMessage `json:"extra,omitempty"` // core.Entry.Extra as stored: not made safe for chats
	Published   time.Time       `json:"published,omitzero"`
	Source      string          `json:"source"`
	Posts       []PostJSON      `json:"posts,omitempty"` // later posts of the feed that the alert card lists
}

// PostJSON is a post grouped into an alert.
type PostJSON struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

// Payload is the JSON body POSTed to http(s) notification URLs.
type Payload struct {
	Type    string   `json:"type"`              // "alert", "alert_update", "digest" or "test"
	Text    string   `json:"text"`              // the same plain text a chat would get
	Alert   any      `json:"alert,omitempty"`   // type alert and alert_update: Format.JSON or AlertJSON
	Alerts  []any    `json:"alerts,omitempty"`  // type digest
	Failing []string `json:"failing,omitempty"` // type digest: failing sources, named by SourceLabel
}

// ToJSON converts an item for webhook payloads. Title and summary
// are sanitised like the text card; URL is "" unless it is a plain http(s) link;
// Source is named by SourceLabel, without feed URLs or command arguments.
// Posts are the grouped posts the card lists (newPosts), with titles and
// links treated like the item's.
func ToJSON(it core.Item) AlertJSON {
	var posts []PostJSON
	for _, r := range newPosts(it) {
		posts = append(posts, PostJSON{Title: Sanitize(r.Title), URL: safeLink(r.URL)})
	}
	return AlertJSON{
		ID:          it.ID,
		Level:       string(it.Level),
		Subject:     it.SubjectID,
		SubjectName: it.SubjectName,
		Title:       Sanitize(it.Title),
		Summary:     Summary(it.Text, 200),
		URL:         safeLink(it.URL),
		Keys:        it.Keys,
		Extra:       it.Extra,
		Published:   it.Published,
		Source:      core.SourceLabel(it.SourceKey),
		Posts:       posts,
	}
}

// Sender delivers notifications. Construct with NewSender. It is not safe
// for concurrent use: the engine sends one message at a time.
type Sender struct {
	alert, digest []channel
	format        Format
	userAgent     string
	client        *http.Client

	// After a partial failure the engine retries the alert. This remembers
	// which channels already have it, so they do not get it twice.
	alerted map[alertKey]map[string]bool // alert -> channels that have it

	// The digest names channels whose last send failed. Only in memory: a
	// restart forgets them.
	failed map[string]string // channel name -> last error, without the URL
}

// alertKey names one alert of an item: an item alerted again is a new alert that every channel must get.
type alertKey struct {
	item    int64
	alertAt int64
}

// channel is one notification URL.
type channel struct {
	name   string                // e.g. "alert channel 2 (matrix)", safe to show
	url    string                // holds tokens: never put it in errors or logs
	router *router.ServiceRouter // nil for http(s) webhooks
}

// NewSender validates every URL (http(s) URLs must parse; others must be
// accepted by Shoutrrr's router) and returns a Sender. userAgent is sent on
// webhook requests, and f words the messages.
func NewSender(alertURLs, digestURLs []string, userAgent string, f Format) (*Sender, error) {
	s := &Sender{
		userAgent: userAgent,
		format:    f,
		client:    &http.Client{Timeout: sendTimeout},
		alerted:   map[alertKey]map[string]bool{},
		failed:    map[string]string{},
	}
	var err error
	if s.alert, err = channels("alert", alertURLs); err != nil {
		return nil, err
	}
	if s.digest, err = channels("digest", digestURLs); err != nil {
		return nil, err
	}
	return s, nil
}

// channels validates one list of URLs; kind is "alert" or "digest".
func channels(kind string, urls []string) ([]channel, error) {
	var out []channel
	for i, raw := range urls {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme == "" {
			return nil, fmt.Errorf("%s channel %d: not a valid URL", kind, i+1)
		}
		scheme := strings.ToLower(u.Scheme)
		c := channel{name: fmt.Sprintf("%s channel %d (%s)", kind, i+1, scheme), url: raw}
		switch {
		case scheme == "http" || scheme == "https":
			if u.Host == "" {
				return nil, fmt.Errorf("%s: missing host", c.name)
			}
		default:
			r, err := router.NewWithOptions(nil, types.SenderOptions{Timeout: sendTimeout})
			if err == nil {
				err = r.AddService(raw)
			}
			if err != nil {
				msg := strings.TrimPrefix(err.Error(), scheme+": ") // c.name already says it
				return nil, fmt.Errorf("%s: %s", c.name, redact(msg, raw))
			}
			c.router = r
		}
		out = append(out, c)
	}
	return out, nil
}

// Alert sends one alert card to every alert URL. It tries all URLs and
// returns the joined errors, never including the URLs themselves (they hold
// tokens); errors name the URL's scheme and position instead. When some URLs
// fail, a later Alert for the same item goes only to those.
func (s *Sender) Alert(ctx context.Context, it core.Item) error {
	p := Payload{Type: "alert", Text: s.format.Alert(it), Alert: s.format.json(it)}
	if isUpdate(it) {
		p.Type = "alert_update"
	}
	key := alertKey{it.ID, it.AlertAt.UnixNano()}
	done := s.alerted[key]
	if done == nil {
		done = map[string]bool{}
	}
	var errs []error
	for _, c := range s.alert {
		if done[c.name] {
			continue
		}
		if err := s.sendTo(ctx, c, p); err != nil {
			errs = append(errs, err)
			continue
		}
		done[c.name] = true
	}
	if len(errs) == 0 {
		delete(s.alerted, key)
	} else {
		s.alerted[key] = done
	}
	return errors.Join(errs...)
}

// Digest sends one digest to every digest URL, even when nothing is new: it
// is the heartbeat. d.Channels lists every alert or digest channel whose
// last send failed. The digest counts as delivered when at
// least one URL accepted it: the other URLs' errors are then logged and
// Digest returns nil, so a retry never sends a URL the same digest twice.
// When no URL accepted it, Digest returns the joined errors.
func (s *Sender) Digest(ctx context.Context, d core.Digest) error {
	d.Channels = s.failing()
	p := Payload{Type: "digest", Text: s.format.Digest(d)}
	for _, it := range d.Items {
		p.Alerts = append(p.Alerts, s.format.json(it))
	}
	for _, f := range d.Failing {
		p.Failing = append(p.Failing, core.SourceLabel(f.Key))
	}
	errs := s.send(ctx, s.digest, p)
	if len(errs) == len(s.digest) {
		return errors.Join(errs...)
	}
	if len(errs) > 0 {
		slog.Warn("digest not delivered to every URL", "error", errors.Join(errs...))
	}
	return nil
}

// Test sends a short test message to every alert and digest URL.
func (s *Sender) Test(ctx context.Context) error {
	p := Payload{Type: "test", Text: s.format.App.Name + " test message: this channel works."}
	return errors.Join(s.send(ctx, slices.Concat(s.alert, s.digest), p)...)
}

// send delivers p to every channel and returns one error per channel that
// failed. Chat services get p.Text, webhooks get p as JSON.
func (s *Sender) send(ctx context.Context, chans []channel, p Payload) []error {
	var errs []error
	for _, c := range chans {
		if err := s.sendTo(ctx, c, p); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

// sendTo sends p to c and remembers whether it failed, for the digest. The
// error names c and leaves out its URL.
func (s *Sender) sendTo(ctx context.Context, c channel, p Payload) error {
	err := s.sendOne(ctx, c, p)
	if err != nil {
		err = c.error(err)
	}
	if err != nil {
		s.failed[c.name] = err.Error()
	} else {
		delete(s.failed, c.name)
	}
	return err
}

// failing lists the last error of every channel whose last send failed,
// alert channels first, in config order.
func (s *Sender) failing() []string {
	var out []string
	for _, c := range slices.Concat(s.alert, s.digest) {
		if msg, ok := s.failed[c.name]; ok {
			out = append(out, msg)
		}
	}
	return out
}

// error names the channel and removes its URL from err.
func (c channel) error(err error) error {
	return fmt.Errorf("%s: %s", c.name, redact(err.Error(), c.url))
}

func (s *Sender) sendOne(ctx context.Context, c channel, p Payload) error {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	if c.router != nil {
		err := c.router.SendContext(ctx, p.Text, nil)[0]
		// TargetError repeats the service name, which c.name already holds.
		if te, ok := errors.AsType[*types.TargetError](err); ok {
			err = te.Err
		}
		return err
	}
	return s.post(ctx, c.url, p)
}

// post sends p as JSON to a webhook. Errors leave out the URL.
func (s *Sender) post(ctx context.Context, rawURL string, p Payload) error {
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(body))
	if err != nil {
		return errors.New("cannot build request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", s.userAgent)
	resp, err := s.client.Do(req)
	if err != nil {
		// *url.Error quotes the URL; keep only the cause.
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err
		}
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("HTTP status %d", resp.StatusCode)
	}
	return nil
}

// redact removes rawURL and every part of it (user, password, host, path,
// query) from msg, since any part may be a token. Parts shorter than 6
// characters are left alone so ordinary words such as "hook" survive.
func redact(msg, rawURL string) string {
	rest := rawURL
	if _, r, ok := strings.Cut(rawURL, "://"); ok {
		rest = r
	}
	parts := strings.FieldsFunc(rest, func(r rune) bool { return strings.ContainsRune(":/@?&=#", r) })
	parts = append(parts, rawURL, rest)
	for _, p := range slices.Clone(parts) {
		if d, err := url.QueryUnescape(p); err == nil {
			parts = append(parts, d)
		}
	}
	slices.SortFunc(parts, func(a, b string) int { return len(b) - len(a) })
	for _, p := range parts {
		if len(p) >= 6 {
			msg = strings.ReplaceAll(msg, p, "***")
		}
	}
	return msg
}

// Printer writes notifications to W instead of sending them (--dry-run).
type Printer struct {
	W      io.Writer
	Format Format
}

// Alert prints the alert card followed by a blank line.
func (p Printer) Alert(ctx context.Context, it core.Item) error {
	_, err := fmt.Fprintf(p.W, "%s\n\n", p.Format.Alert(it))
	return err
}

// Digest prints the digest text without the cut at maxText: a dry run's
// database is thrown away, so the alerts command cannot list the rest.
func (p Printer) Digest(ctx context.Context, d core.Digest) error {
	_, err := fmt.Fprintln(p.W, p.Format.digestText(d))
	return err
}

// Package sources fetches entries from feeds (RSS/Atom) and commands (exec),
// and offers the HTTP client other sources use. It only fetches and converts;
// it never decides levels or touches the store.
package sources

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

// maxFeedBytes caps a feed's response body and a command's output.
const maxFeedBytes = 10 << 20

// maxRetryAfter caps how long one Retry-After header can pause a source.
const maxRetryAfter = 7 * 24 * time.Hour

// Client fetches over HTTP with the app's User-Agent.
type Client struct {
	HTTP      *http.Client // 30s timeout by default
	ExecExtra ExecExtra    // reads the app's own fields from command output; may be nil
	UserAgent string       // core.App.UserAgent
}

// NewClient returns a Client with defaults for app.
func NewClient(app core.App) *Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: refuseLinkLocal}).DialContext
	return &Client{
		HTTP:      &http.Client{Timeout: 30 * time.Second, Transport: tr},
		UserAgent: app.UserAgent(),
	}
}

// metadataAddrs are cloud metadata services outside 169.254.0.0/16: AWS
// over IPv6 and Alibaba Cloud.
var metadataAddrs = []netip.Addr{netip.MustParseAddr("fd00:ec2::254"), netip.MustParseAddr("100.100.100.200")}

// refuseLinkLocal is a net.Dialer Control function. It sees the IP address
// actually dialed, after DNS, and refuses 169.254.0.0/16, fe80::/10 (also
// as IPv4-mapped IPv6), fd00:ec2::254 and 100.100.100.200. Loopback and
// private addresses stay allowed, for feeds on the user's own network.
func refuseLinkLocal(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("refusing to connect to %q: %w", address, err)
	}
	if ip := ap.Addr().Unmap(); ip.IsLinkLocalUnicast() || slices.Contains(metadataAddrs, ip.WithZone("")) {
		return fmt.Errorf("refusing to connect to link-local address %s", ip)
	}
	return nil
}

// Result is what a conditional fetch returned.
type Result struct {
	Entries      []core.Entry
	NotModified  bool   // server answered 304; Entries is empty
	ETag         string // to send next time
	LastModified string // to send next time
}

// RetryLaterError is returned for 429 and 503 responses. Until comes from
// Retry-After (seconds or HTTP date); without it, one hour from now.
type RetryLaterError struct {
	Status int
	Until  time.Time
}

func (e *RetryLaterError) Error() string {
	return fmt.Sprintf("server answered %d, retry after %s", e.Status, e.Until.Format(time.RFC3339))
}

// Open sends a GET request, conditional when etag or lastModified is set,
// and returns the response for 2xx and 304 answers; the caller closes the
// body. 429 and 503 become *RetryLaterError. Errors never contain the URL,
// because a feed URL may carry a token.
func (c *Client) Open(ctx context.Context, rawURL, etag, lastModified string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("invalid url: %w", WithoutURL(err))
	}
	req.Header.Set("User-Agent", c.UserAgent)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if lastModified != "" {
		req.Header.Set("If-Modified-Since", lastModified)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request to %s: %w", req.URL.Host, WithoutURL(err))
	}
	if resp.StatusCode/100 == 2 || resp.StatusCode == http.StatusNotModified {
		return resp, nil
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
		return nil, &RetryLaterError{Status: resp.StatusCode, Until: retryAfter(resp.Header.Get("Retry-After"), time.Now())}
	}
	return nil, fmt.Errorf("%s answered %s", req.URL.Host, resp.Status)
}

// Get fetches rawURL like Open and reads at most max bytes of the body.
// On 304 the body is nil and NotModified is set. The Result carries the
// validators to send next time; a 304 that omits them keeps the ones sent.
func (c *Client) Get(ctx context.Context, rawURL, etag, lastModified string, max int64) ([]byte, Result, error) {
	resp, err := c.Open(ctx, rawURL, etag, lastModified)
	if err != nil {
		return nil, Result{}, err
	}
	defer resp.Body.Close()
	res := Result{ETag: resp.Header.Get("ETag"), LastModified: resp.Header.Get("Last-Modified")}
	if resp.StatusCode == http.StatusNotModified {
		res.NotModified = true
		res.ETag = cmp.Or(res.ETag, etag)
		res.LastModified = cmp.Or(res.LastModified, lastModified)
		return nil, res, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, Result{}, fmt.Errorf("read response from %s: %w", resp.Request.URL.Host, WithoutURL(err))
	}
	if int64(len(body)) > max {
		return nil, Result{}, fmt.Errorf("response from %s is larger than %d MB", resp.Request.URL.Host, max>>20)
	}
	return body, res, nil
}

// retryAfter reads a Retry-After value (seconds or HTTP date). A missing or
// unreadable value means one hour; anything beyond maxRetryAfter is capped.
func retryAfter(v string, now time.Time) time.Time {
	until := now.Add(time.Hour)
	if secs, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && secs >= 0 {
		secs = min(secs, int(maxRetryAfter/time.Second))
		until = now.Add(time.Duration(secs) * time.Second)
	} else if t, err := http.ParseTime(v); err == nil {
		until = t
	}
	if limit := now.Add(maxRetryAfter); until.After(limit) {
		until = limit
	}
	return until
}

// WithoutURL drops the URL that net/http and net/url put into their errors.
func WithoutURL(err error) error {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		return uerr.Err
	}
	return err
}

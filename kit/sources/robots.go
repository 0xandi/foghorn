package sources

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// ErrRobots is returned when a site's robots.txt does not allow reading it.
var ErrRobots = errors.New("the site's robots.txt does not allow reading it")

// robotsUnread is a robots.txt that could not be read (5xx, timeout): the
// page is not read this time, and the error counts as ErrRobots.
type robotsUnread struct{ msg string }

func (e *robotsUnread) Error() string { return e.msg }
func (e *robotsUnread) Unwrap() error { return ErrRobots }

// robotsTTL is how long a site's robots.txt is kept.
const robotsTTL = time.Hour

// maxRobotsBytes caps a robots.txt; Google reads the first 500 KiB.
const maxRobotsBytes = 500 << 10

// robotsCache holds the rules of each site by user agent token and
// scheme://host, for robotsTTL.
var robotsCache = struct {
	sync.Mutex
	m map[string]robotsEntry
}{m: map[string]robotsEntry{}}

type robotsEntry struct {
	rules []robotsRule
	at    time.Time
}

// robotsRule is one Allow or Disallow line of the group that applies.
type robotsRule struct {
	allow   bool
	pattern string
}

// Allowed reports whether the site's robots.txt lets the app read rawURL.
// It reads the groups "User-agent: <token>" (the first word of the
// User-Agent, the app's command) and "*", the first when present, and the
// longest matching Allow or Disallow rule wins (Allow on a tie). A
// robots.txt that does not exist (4xx) allows everything; one that cannot
// be read (5xx, timeout) allows nothing this time, as an error that
// errors.Is ErrRobots. The rules are kept for an hour per site.
func (c *Client) Allowed(ctx context.Context, rawURL string) (bool, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return false, errors.New("invalid url")
	}
	token, _, _ := strings.Cut(c.UserAgent, "/")
	site := u.Scheme + "://" + strings.ToLower(u.Host)
	cacheKey := token + " " + site
	robotsCache.Lock()
	e, ok := robotsCache.m[cacheKey]
	robotsCache.Unlock()
	if !ok || time.Since(e.at) > robotsTTL {
		rules, err := c.fetchRobots(ctx, site, token)
		if err != nil {
			return false, err
		}
		e = robotsEntry{rules: rules, at: time.Now()}
		robotsCache.Lock()
		robotsCache.m[cacheKey] = e
		robotsCache.Unlock()
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	return allowedBy(e.rules, path), nil
}

// fetchRobots reads site/robots.txt and returns the rules for token.
func (c *Client) fetchRobots(ctx context.Context, site, token string) ([]robotsRule, error) {
	host := strings.TrimPrefix(strings.TrimPrefix(site, "https://"), "http://")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, site+"/robots.txt", nil)
	if err != nil {
		return nil, fmt.Errorf("invalid url: %w", WithoutURL(err))
	}
	req.Header.Set("User-Agent", c.UserAgent)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &robotsUnread{fmt.Sprintf("the robots.txt of %s could not be read (%v), so the page is not read this time", host, WithoutURL(err))}
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests:
		return nil, &robotsUnread{fmt.Sprintf("the robots.txt of %s could not be read (%s answered %s), so the page is not read this time", host, host, resp.Status)}
	case resp.StatusCode >= 400:
		return nil, nil // no robots.txt: everything is allowed
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRobotsBytes))
	if err != nil {
		return nil, &robotsUnread{fmt.Sprintf("the robots.txt of %s could not be read (%v), so the page is not read this time", host, WithoutURL(err))}
	}
	return parseRobots(body, token), nil
}

// parseRobots returns the rules of the groups for token (case-insensitive),
// or, when there is none, of the groups for "*".
func parseRobots(body []byte, token string) []robotsRule {
	token = strings.ToLower(token)
	var own, any []robotsRule
	hasOwn := false
	var agents []string // the user agents of the group being read
	inRules := false    // a rule line ended the group's user-agent lines
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(make([]byte, 0, 64<<10), maxRobotsBytes)
	for sc.Scan() {
		line, _, _ := strings.Cut(sc.Text(), "#")
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key, val = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(val)
		switch key {
		case "user-agent":
			if inRules {
				agents, inRules = nil, false
			}
			a := strings.ToLower(val)
			agents = append(agents, a)
			hasOwn = hasOwn || token != "" && a == token
		case "allow", "disallow":
			inRules = true
			if key == "disallow" && val == "" {
				continue // "Disallow:" allows everything
			}
			r := robotsRule{allow: key == "allow", pattern: val}
			if token != "" && slices.Contains(agents, token) {
				own = append(own, r)
			}
			if slices.Contains(agents, "*") {
				any = append(any, r)
			}
		}
	}
	if hasOwn {
		return own
	}
	return any
}

// allowedBy applies the longest matching rule to path; Allow wins a tie,
// and no matching rule allows.
func allowedBy(rules []robotsRule, path string) bool {
	best, allow := -1, true
	for _, r := range rules {
		if !robotsMatch(r.pattern, path) {
			continue
		}
		if n := len(r.pattern); n > best || n == best && r.allow {
			best, allow = n, r.allow
		}
	}
	return allow
}

// robotsMatch reports whether path starts with pattern, where * matches any
// run of characters and a final $ anchors the end.
func robotsMatch(pattern, path string) bool {
	anchored := strings.HasSuffix(pattern, "$")
	pattern = strings.TrimSuffix(pattern, "$")
	parts := strings.Split(pattern, "*")
	if !strings.HasPrefix(path, parts[0]) {
		return false
	}
	rest := path[len(parts[0]):]
	for i, p := range parts[1:] {
		last := i == len(parts)-2
		if last && anchored {
			return strings.HasSuffix(rest, p)
		}
		j := strings.Index(rest, p)
		if j < 0 {
			return false
		}
		rest = rest[j+len(p):]
	}
	return !anchored || rest == ""
}

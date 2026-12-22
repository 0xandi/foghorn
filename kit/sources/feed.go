package sources

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/mmcdole/gofeed"
	"golang.org/x/net/html"

	"github.com/0xandi/foghorn/kit/core"
)

// FetchFeed fetches an RSS or Atom feed with If-None-Match/If-Modified-Since,
// parses it with gofeed and converts each item: GUID (falls back to link,
// then title), Title, URL, Text (HTMLToText of content or description,
// capped at core.MaxTextBytes), Published (published, else updated).
// Response bodies are capped at 10 MB. Non-2xx answers are errors.
// Items without guid, link and title are skipped.
func (c *Client) FetchFeed(ctx context.Context, url, etag, lastModified string) (Result, error) {
	body, res, err := c.Get(ctx, url, etag, lastModified, maxFeedBytes)
	if err != nil || res.NotModified {
		return res, err
	}
	res.Entries, err = parseFeed(body)
	return res, err
}

// parseFeed parses an RSS or Atom document into entries.
func parseFeed(body []byte) ([]core.Entry, error) {
	feed, err := gofeed.NewParser().Parse(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("parse feed: %w", err)
	}
	var entries []core.Entry
	for _, it := range feed.Items {
		if e, ok := feedEntry(it); ok {
			entries = append(entries, e)
		}
	}
	return entries, nil
}

// feedTitle returns a feed item's title as plain text. gofeed has decoded
// it already, so it is HTML only when it has a closing tag ("<em>New</em>
// release"): "Bug in Vec<T> parsing" and "XSS in <svg> handling" keep their
// brackets. Entities are decoded once more for feeds that escape twice.
func feedTitle(s string) string {
	if strings.Contains(s, "</") {
		return HTMLToText(s, core.MaxTextBytes)
	}
	return Cut(strings.Join(strings.Fields(html.UnescapeString(s)), " "), core.MaxTextBytes)
}

// feedEntry converts one feed item; ok is false when it has no usable GUID.
func feedEntry(it *gofeed.Item) (e core.Entry, ok bool) {
	e.Title = feedTitle(it.Title)
	e.URL = strings.TrimSpace(it.Link)
	e.GUID = cmp.Or(strings.TrimSpace(it.GUID), e.URL, e.Title)
	text := it.Content
	if strings.TrimSpace(text) == "" {
		text = it.Description
	}
	e.Text = HTMLToText(text, core.MaxTextBytes)
	if it.PublishedParsed != nil {
		e.Published = it.PublishedParsed.UTC()
	} else if it.UpdatedParsed != nil {
		e.Published = it.UpdatedParsed.UTC()
	}
	return e, e.GUID != ""
}

// FindFeed checks that rawURL is an RSS or Atom feed and returns it with its
// number of entries. If rawURL is a web page that names a feed in a
// <link rel="alternate" type="application/rss+xml"> (or atom+xml) tag, the
// first such feed is checked and returned instead, so a blog's or status
// page's own address is enough.
func (c *Client) FindFeed(ctx context.Context, rawURL string) (feedURL string, entries int, err error) {
	body, _, err := c.Get(ctx, rawURL, "", "", maxFeedBytes)
	if err != nil {
		return "", 0, err
	}
	if entries, err := parseFeed(body); err == nil {
		return rawURL, len(entries), nil
	}
	link := feedLink(body, rawURL)
	if link == "" {
		return "", 0, errors.New("this address is not an RSS or Atom feed, and the page links to none")
	}
	res, err := c.FetchFeed(ctx, link, "", "")
	if err != nil {
		return "", 0, err
	}
	return link, len(res.Entries), nil
}

// feedLink returns the first RSS or Atom feed an HTML page announces in its
// head, resolved against base, or "".
func feedLink(page []byte, base string) string {
	b, err := url.Parse(base)
	if err != nil {
		return ""
	}
	z := html.NewTokenizer(bytes.NewReader(page))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return ""
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			if string(name) == "body" {
				return ""
			}
			if string(name) != "link" || !hasAttr {
				continue
			}
			var rel, typ, href string
			for more := true; more; {
				var k, v []byte
				k, v, more = z.TagAttr()
				switch string(k) {
				case "rel":
					rel = strings.ToLower(string(v))
				case "type":
					typ = strings.ToLower(strings.TrimSpace(string(v)))
				case "href":
					href = strings.TrimSpace(string(v))
				}
			}
			if !slices.Contains(strings.Fields(rel), "alternate") || href == "" ||
				typ != "application/rss+xml" && typ != "application/atom+xml" {
				continue
			}
			if u, err := b.Parse(href); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
				return u.String()
			}
		}
	}
}

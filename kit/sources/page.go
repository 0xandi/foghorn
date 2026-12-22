package sources

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"path"
	"strings"

	"golang.org/x/net/html"

	"github.com/0xandi/foghorn/kit/core"
)

// maxPageBytes caps a web page's response body.
const maxPageBytes = 2 << 20

// maxPageEntries caps the entries read from one page.
const maxPageEntries = 200

// FetchPage reads a web page that lists items, such as an organisation's
// own list of calls, as entries. robots.txt is asked first (Allowed), and
// again for every redirect: a page it does not allow is ErrRobots. The
// page is fetched with
// If-None-Match/If-Modified-Since like a feed and capped at 2 MB. Every
// link to a page of the same host whose path starts with src.Links (by
// default the directory of the page's own path) becomes an entry: GUID and
// URL are the link without its fragment, Title the link's text with white
// space collapsed (the longest text when a link appears twice). Links
// without text, to other hosts or to the page itself are left out. At most
// 200 entries, in page order.
func (c *Client) FetchPage(ctx context.Context, src core.Source, etag, lastModified string) (Result, error) {
	ok, err := c.Allowed(ctx, src.URL)
	if err != nil {
		return Result{}, err
	}
	if !ok {
		return Result{}, ErrRobots
	}
	// A redirect is followed only to a page robots.txt allows too.
	hc := *c.HTTP
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		ok, err := c.Allowed(req.Context(), req.URL.String())
		if err == nil && !ok {
			err = ErrRobots
		}
		return err
	}
	pc := *c
	pc.HTTP = &hc
	body, res, err := pc.Get(ctx, src.URL, etag, lastModified, maxPageBytes)
	if err != nil || res.NotModified {
		return res, err
	}
	res.Entries, err = parsePage(body, src.URL, src.Links)
	return res, err
}

// parsePage returns the entries of the list page at pageURL.
func parsePage(body []byte, pageURL, links string) ([]core.Entry, error) {
	base, err := url.Parse(pageURL)
	if err != nil || base.Host == "" {
		return nil, errors.New("invalid url")
	}
	base.Fragment, base.RawFragment = "", ""
	if links == "" {
		links = linksOf(base.Path)
	}
	var entries []core.Entry
	index := map[string]int{} // URL to its entry
	add := func(href, text string) {
		u, err := base.Parse(strings.TrimSpace(href))
		if err != nil || u.Scheme != "http" && u.Scheme != "https" || !strings.EqualFold(u.Host, base.Host) {
			return
		}
		u.Fragment, u.RawFragment = "", ""
		if !strings.HasPrefix(u.Path, links) || u.String() == base.String() {
			return
		}
		text = Cut(strings.Join(strings.Fields(text), " "), core.MaxTextBytes)
		if text == "" {
			return
		}
		key := u.String()
		if i, ok := index[key]; ok {
			if len(text) > len(entries[i].Title) {
				entries[i].Title = text
			}
			return
		}
		if len(entries) == maxPageEntries {
			return
		}
		index[key] = len(entries)
		entries = append(entries, core.Entry{GUID: key, URL: key, Title: text})
	}
	z := html.NewTokenizer(bytes.NewReader(body))
	var href string          // the href of the link being read
	var text []string        // its text so far
	inLink, skip := false, 0 // skip > 0: inside script or style
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			if inLink {
				add(href, strings.Join(text, " "))
			}
			return entries, nil
		case html.TextToken:
			if inLink && skip == 0 {
				text = append(text, string(z.Text()))
			}
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			name, hasAttr := z.TagName()
			tag := string(name)
			switch {
			case tag == "script" || tag == "style":
				if tt == html.StartTagToken {
					skip++
				} else if tt == html.EndTagToken && skip > 0 {
					skip--
				}
			case tag == "a" && tt == html.EndTagToken:
				if inLink {
					add(href, strings.Join(text, " "))
				}
				inLink = false
			case tag == "a":
				if inLink { // an unclosed link ends where the next starts
					add(href, strings.Join(text, " "))
				}
				inLink, href, text = false, "", nil
				for more := hasAttr; more; {
					var k, v []byte
					k, v, more = z.TagAttr()
					if string(k) == "href" {
						href, inLink = string(v), true
					}
				}
				if tt == html.SelfClosingTagToken {
					inLink = false
				}
			}
		}
	}
}

// linksOf is the default path prefix of a page's entry links: the directory
// of its path, "/calls/" for "/calls/" and "/calls/index.html".
func linksOf(p string) string {
	switch {
	case p == "":
		return "/"
	case strings.HasSuffix(p, "/"):
		return p
	}
	if d := path.Dir(p); d != "/" {
		return d + "/"
	}
	return "/"
}

package sources

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-message"
	"github.com/emersion/go-message/mail"
	"golang.org/x/net/html/charset"

	"github.com/0xandi/foghorn/kit/core"
)

// ErrAuth is returned when a source refused the login.
var ErrAuth = errors.New("the login was refused")

// charsets lets go-message read mails in other charsets than UTF-8
// (ISO-8859-1, Windows-1252, ...). It runs when the first mail is read, so
// apps without mailboxes do not carry the charset tables.
var charsets sync.Once

// Mail is one message read from a mailbox.
type Mail struct {
	UID       uint32
	MessageID string // without angle brackets; "" when the message has none
	From      string // the sender's address, lower-cased
	Subject   string
	Date      time.Time // zero if unknown
	Text      string    // plain text, at most core.MaxTextBytes
	Links     []string  // every http(s) URL in the text parts, in order
}

// MailResult is what one read of a mailbox folder returned.
type MailResult struct {
	Messages    []Mail // oldest first
	UIDValidity uint32 // of the folder now
	LastUID     uint32 // the highest UID read, to pass as after next time
}

// mailRootCAs, when a test sets it, replaces the system's trusted
// certificates for mail servers.
var mailRootCAs *x509.CertPool

// maxMailBytes caps how much of one message is read.
const maxMailBytes = 1 << 20

// mailTimeout limits one read of a mailbox.
const mailTimeout = 2 * time.Minute

// FetchMail reads new messages of src's senders (src.From) from the folder
// of src.URL (imaps://host[:port]/Folder; port 993 by default), with
// IMAP over TLS. It only reads: the folder is opened with EXAMINE and
// bodies are fetched with BODY.PEEK, so nothing is marked, moved or
// deleted. validity and after are the folder's UIDVALIDITY and last UID of
// the previous read; when validity is not the folder's (also 0, before the first
// read), the read starts again and returns the newest max messages, which
// the caller only records. Otherwise it returns at most max messages with a
// UID above after, oldest first. Only the envelopes of the messages the
// FROM search finds are read before their senders are checked; the body of
// a message from another sender is never fetched. A refused login is
// ErrAuth.
func FetchMail(ctx context.Context, src core.Source, user, password string, validity, after uint32, max int) (MailResult, error) {
	u, err := url.Parse(src.URL)
	if err != nil || u.Scheme != "imaps" || u.Host == "" {
		return MailResult{}, errors.New("mail needs an imaps://host/folder url")
	}
	addr := u.Host
	if u.Port() == "" {
		addr = net.JoinHostPort(u.Hostname(), "993")
	}
	folder := strings.TrimPrefix(u.Path, "/")
	if folder == "" {
		folder = "INBOX"
	}
	ctx, cancel := context.WithTimeout(ctx, mailTimeout)
	defer cancel()
	d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 30 * time.Second, Control: refuseLinkLocal}, Config: &tls.Config{ServerName: u.Hostname(), RootCAs: mailRootCAs}}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return MailResult{}, fmt.Errorf("connect to %s: %w", u.Hostname(), err)
	}
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	c := imapclient.New(conn, nil)
	defer c.Close()
	res, err := readMailbox(c, src, user, password, folder, validity, after, max)
	if ctx.Err() != nil {
		return MailResult{}, fmt.Errorf("reading %s took too long or was stopped: %w", u.Hostname(), ctx.Err())
	}
	if err == nil {
		c.Logout().Wait()
	}
	return res, err
}

// readMailbox does FetchMail's work on a connected client.
func readMailbox(c *imapclient.Client, src core.Source, user, password, folder string, validity, after uint32, max int) (MailResult, error) {
	if err := c.WaitGreeting(); err != nil {
		return MailResult{}, fmt.Errorf("mail server greeting: %w", err)
	}
	if err := c.Login(user, password).Wait(); err != nil {
		if ierr, ok := errors.AsType[*imap.Error](err); ok && ierr.Type == imap.StatusResponseTypeNo {
			return MailResult{}, ErrAuth
		}
		return MailResult{}, fmt.Errorf("login: %w", err)
	}
	sel, err := c.Select(folder, &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil {
		return MailResult{}, fmt.Errorf("open folder %s: %w", folder, err)
	}
	res := MailResult{UIDValidity: sel.UIDValidity, LastUID: after}
	restart := validity == 0 || validity != sel.UIDValidity
	if restart {
		after, res.LastUID = 0, 0
	}
	var uids []imap.UID
	for _, from := range src.From {
		var set imap.UIDSet
		set.AddRange(imap.UID(after+1), 0) // after+1:*
		crit := &imap.SearchCriteria{UID: []imap.UIDSet{set}, Header: []imap.SearchCriteriaHeaderField{{Key: "From", Value: fromSearch(from)}}}
		data, err := c.UIDSearch(crit, nil).Wait()
		if err != nil {
			return MailResult{}, fmt.Errorf("search folder %s: %w", folder, err)
		}
		uids = append(uids, data.AllUIDs()...)
	}
	// "n:*" also returns the last message when n is beyond it.
	uids = slices.DeleteFunc(uids, func(u imap.UID) bool { return uint32(u) <= after })
	slices.Sort(uids)
	uids = slices.Compact(uids)
	if restart && len(uids) > max {
		uids = uids[len(uids)-max:] // the newest, only recorded
	} else if len(uids) > max {
		uids = uids[:max]
	}
	if len(uids) == 0 {
		return res, nil
	}
	last := uids[len(uids)-1]
	// The FROM search matches text anywhere in the header, display name
	// included, so the envelopes are checked before any body is fetched.
	envs, err := c.Fetch(imap.UIDSetNum(uids...), &imap.FetchOptions{UID: true, Envelope: true}).Collect()
	if err != nil {
		return MailResult{}, fmt.Errorf("fetch envelopes: %w", err)
	}
	uids = uids[:0]
	for _, m := range envs {
		if m.Envelope != nil && len(m.Envelope.From) > 0 && fromAllowed(m.Envelope.From[0].Addr(), src.From) {
			uids = append(uids, m.UID)
		}
	}
	res.LastUID = max32(res.LastUID, uint32(last))
	if len(uids) == 0 {
		return res, nil
	}
	section := &imap.FetchItemBodySection{Peek: true, Partial: &imap.SectionPartial{Offset: 0, Size: maxMailBytes}}
	msgs, err := c.Fetch(imap.UIDSetNum(uids...), &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{section}}).Collect()
	if err != nil {
		return MailResult{}, fmt.Errorf("fetch messages: %w", err)
	}
	slices.SortFunc(msgs, func(a, b *imapclient.FetchMessageBuffer) int { return cmp.Compare(a.UID, b.UID) })
	for _, m := range msgs {
		res.LastUID = max32(res.LastUID, uint32(m.UID))
		var raw []byte
		if len(m.BodySection) > 0 {
			raw = m.BodySection[0].Bytes
		}
		ml, err := parseMail(uint32(m.UID), raw)
		if err != nil || !fromAllowed(ml.From, src.From) {
			continue // a message that cannot be read, or its header disagrees with its envelope
		}
		res.Messages = append(res.Messages, ml)
	}
	return res, nil
}

func max32(a, b uint32) uint32 {
	if a > b {
		return a
	}
	return b
}

// fromSearch is the FROM search text of a from entry: an address as it is,
// a domain as "@domain".
func fromSearch(from string) string {
	from = strings.ToLower(strings.TrimSpace(from))
	if !strings.Contains(from, "@") {
		return "@" + from
	}
	return from
}

// fromAllowed reports whether the sender address is one of the from
// entries: the same address, or an address of the same domain when the
// entry is a domain ("example.org" or "@example.org").
func fromAllowed(addr string, from []string) bool {
	addr = strings.ToLower(addr)
	_, domain, ok := strings.Cut(addr, "@")
	if !ok {
		return false
	}
	for _, f := range from {
		f = strings.ToLower(strings.TrimSpace(f))
		switch {
		case strings.HasPrefix(f, "@"):
			if domain == f[1:] {
				return true
			}
		case strings.Contains(f, "@"):
			if addr == f {
				return true
			}
		case domain == f:
			return true
		}
	}
	return false
}

// urlPattern finds http(s) URLs in text.
var urlPattern = regexp.MustCompile(`https?://[^\s<>"'()\[\]{}]+`)

// parseMail reads a raw message: its headers, its text (text/plain when it
// has one, else text/html as text) and the links in its text parts. A
// message whose parts cannot all be read keeps what was read.
func parseMail(uid uint32, raw []byte) (Mail, error) {
	charsets.Do(func() { message.CharsetReader = charset.NewReaderLabel })
	m := Mail{UID: uid}
	r, err := mail.CreateReader(bytes.NewReader(raw))
	if r == nil {
		return m, fmt.Errorf("read message: %w", err)
	}
	defer r.Close()
	h := r.Header
	if addrs, err := h.AddressList("From"); err == nil && len(addrs) > 0 {
		m.From = strings.ToLower(addrs[0].Address)
	}
	m.Subject, _ = h.Subject()
	m.Subject = strings.Join(strings.Fields(m.Subject), " ")
	if t, err := h.Date(); err == nil {
		m.Date = t.UTC()
	}
	m.MessageID, _ = h.MessageID()
	var plain, htm string
	for {
		p, err := r.NextPart()
		if p == nil || err != nil && !message.IsUnknownCharset(err) {
			break
		}
		ih, ok := p.Header.(*mail.InlineHeader)
		if !ok {
			continue // attachments
		}
		typ, _, _ := ih.ContentType()
		if typ != "text/plain" && typ != "text/html" {
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(p.Body, maxMailBytes))
		text := string(body)
		if typ == "text/html" {
			text = html.UnescapeString(text) // &amp; in links
			if htm == "" {
				htm = string(body)
			}
		} else if plain == "" {
			plain = text
		}
		for _, l := range urlPattern.FindAllString(text, -1) {
			l = strings.TrimRight(l, ".,;:!?")
			if !slices.Contains(m.Links, l) {
				m.Links = append(m.Links, l)
			}
		}
	}
	if strings.TrimSpace(plain) != "" {
		m.Text = Cut(tidy(plain), core.MaxTextBytes)
	} else {
		m.Text = HTMLToText(htm, core.MaxTextBytes)
	}
	return m, nil
}

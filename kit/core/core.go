// Package core holds the domain types. Four nouns: a watched Subject has
// Sources; a source produces Entries; an entry linked to a subject is stored
// as an Item, and an item with level alert or digest is an alert.
package core

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// App says which app this is, wherever one has to name itself.
type App struct {
	Name    string // for people, e.g. "Foghorn"
	Command string // the command, e.g. "foghorn", for help, hints and messages
	Version string
	Base    string // names the config file, database, login cookie, environment variable and User-Agent; "" = Command
	OldBase string // an earlier Base, whose config file, database and environment variable still count; "" = none
	URL     string // where to read about the app; in the User-Agent, so site owners can see who asks
	Source  string // where users get the source code of this version: a link in the web page's footer, as the AGPL asks; "" = no link

	Subject      string // what a watched subject is called, e.g. "technology"; "" = "subject"
	Subjects     string // plural; "" = Subject + "s"
	SubjectShort string // the same as a command flag and web address parameter, e.g. "tech"; "" = Subject
}

// SubjectWord is what a watched subject is called.
func (a App) SubjectWord() string { return cmp.Or(a.Subject, "subject") }

// SubjectsWord is what watched subjects are called.
func (a App) SubjectsWord() string { return cmp.Or(a.Subjects, a.SubjectWord()+"s") }

// SubjectParam is the command flag and web address parameter that name one
// subject.
func (a App) SubjectParam() string { return cmp.Or(a.SubjectShort, a.SubjectWord()) }

// BaseName is what the app's files are named after.
func (a App) BaseName() string { return cmp.Or(a.Base, a.Command) }

// UserAgent is what the app's HTTP requests say.
func (a App) UserAgent() string {
	ua := a.BaseName() + "/" + cmp.Or(a.Version, "dev")
	if a.URL != "" {
		ua += " (+" + a.URL + ")"
	}
	return ua
}

// ConfigFile is the name of the app's config file, e.g. "foghorn.yaml".
func (a App) ConfigFile() string { return a.BaseName() + ".yaml" }

// Level says how urgently an item is reported.
type Level string

const (
	LevelDrop   Level = "drop"   // not relevant; kept for later model training
	LevelDigest Level = "digest" // reported in the daily digest
	LevelAlert  Level = "alert"  // reported immediately
)

// Rank orders levels: drop 0, digest 1, alert 2. Unknown levels rank 0.
func (l Level) Rank() int {
	switch l {
	case LevelAlert:
		return 2
	case LevelDigest:
		return 1
	}
	return 0
}

// ParseLevel accepts "alert", "digest" or "drop".
func ParseLevel(s string) (Level, error) {
	switch l := Level(strings.ToLower(strings.TrimSpace(s))); l {
	case LevelAlert, LevelDigest, LevelDrop:
		return l, nil
	}
	return "", fmt.Errorf("unknown level %q (want alert, digest or drop)", s)
}

// Verdicts a user can give an item.
const (
	VerdictRelevant   = "relevant"
	VerdictIrrelevant = "irrelevant"
)

// MaxTextBytes caps the plain text stored per entry.
const MaxTextBytes = 8 << 10

// Subject is what the engine knows about a watched thing: whose sources these
// are and whose items they produce.
type Subject struct {
	ID      string
	Name    string
	Sources []Source // rss and exec sources
}

// Source is a feed that belongs to one subject. Sources that several subjects
// share are an app's own pollers. The fields after Match are not in its
// JSON, so the MCP schema of a watch list stays as it was; SourceInfo
// describes a source to agents.
type Source struct {
	Type     string   `yaml:"type" json:"type"`                           // "rss", "page", "mail" or "exec"
	Kind     string   `yaml:"kind,omitempty" json:"-"`                    // Flavour.Kinds value of its entries that state none
	URL      string   `yaml:"url,omitempty" json:"url,omitempty"`         // rss, page: http(s); mail: imaps://host[:port]/Folder
	Command  []string `yaml:"command,omitempty" json:"command,omitempty"` // exec: argv, local config only
	Match    []string `yaml:"match,omitempty" json:"match,omitempty"`     // keywords; empty means every item counts
	Name     string   `yaml:"name,omitempty" json:"-"`                    // for people; "" = host
	Note     string   `yaml:"note,omitempty" json:"-"`                    // one line under the name on the Sources page
	Scope    Scope    `yaml:"scope,omitempty" json:"-"`                   // "" = platform
	Org      string   `yaml:"org,omitempty" json:"-"`                     // scope organisation: its name; "" = Name
	Role     string   `yaml:"role,omitempty" json:"-"`                    // scope organisation: role of Org; "" = Flavour.OwnRole
	Links    string   `yaml:"links,omitempty" json:"-"`                   // page: URL path prefix of the entry links; "" = the directory of the page URL's path
	User     string   `yaml:"user,omitempty" json:"-"`                    // mail: ${NAME} or a plain user name
	Password string   `yaml:"password,omitempty" json:"-"`                // mail: must be exactly one ${NAME}
	From     []string `yaml:"from,omitempty" json:"-"`                    // mail: sender addresses or domains read (required)
}

// Key identifies the source's state in the store. It is stable across runs.
// A mail source's key names the user as written (the ${NAME} text, never
// its value), the host and folder, and the sorted, lower-cased senders, so
// one folder can feed several sources.
func (s Source) Key(subjectID string) string {
	switch s.Type {
	case "exec":
		return "exec:" + subjectID + ":" + strings.Join(s.Command, " ")
	case "mail":
		host, folder := s.URL, ""
		if u, err := url.Parse(s.URL); err == nil && u.Host != "" {
			host, folder = u.Host, strings.TrimPrefix(u.Path, "/")
		}
		from := make([]string, len(s.From))
		for i, f := range s.From {
			from[i] = strings.ToLower(strings.TrimSpace(f))
		}
		slices.Sort(from)
		return "mail:" + subjectID + ":" + s.User + "@" + host + "/" + folder + "?from=" + strings.Join(from, ",")
	default:
		return s.Type + ":" + subjectID + ":" + s.URL
	}
}

// SourceLabel names a source by its state key (Source.Key) without the
// parts that may hold tokens: "rss:acme:https://acme.example/feed?token=x"
// becomes "acme rss acme.example" (the host only, never user info, path or
// query) and an exec command keeps only its program, never its arguments.
// Any other key that holds a URL is shortened the same way; the rest, such as
// "osv:npm:next", are returned as they are.
func SourceLabel(key string) string {
	typ, rest, _ := strings.Cut(key, ":")
	subject, target, _ := strings.Cut(rest, ":")
	switch {
	case typ == "exec":
		prog, _, _ := strings.Cut(target, " ")
		return subject + " exec " + prog
	case typ == "mail":
		// "mail:<subject>:<user>@<host>/<folder>?from=...": the host only.
		host, _, _ := strings.Cut(target, "?")
		host, _, _ = strings.Cut(host[strings.LastIndex(host, "@")+1:], "/")
		return strings.TrimSpace(subject + " mail " + host)
	case typ != "rss" && typ != "page" && !strings.Contains(key, "://"):
		return key
	case strings.HasPrefix(target, "//"): // "<type>:<url>", without a subject
		subject, target = "", rest
	}
	host := ""
	if u, err := url.Parse(target); err == nil {
		host = u.Host
	}
	return strings.TrimSpace(subject + " " + typ + " " + host)
}

// secretRef is the only form a mail password may take: one ${NAME}.
var secretRef = regexp.MustCompile(`^\$\{[A-Za-z_][A-Za-z0-9_]*\}$`)

// Validate checks a source definition.
func (s Source) Validate() error {
	switch s.Type {
	case "rss", "page":
		u, err := url.Parse(s.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("%s needs an http(s) url", s.Type)
		}
		if s.Type == "page" && s.Links != "" && !strings.HasPrefix(s.Links, "/") {
			return errors.New("page links must start with /")
		}
	case "mail":
		u, err := url.Parse(s.URL)
		if err != nil || u.Scheme != "imaps" || u.Host == "" {
			return errors.New("mail needs an imaps://host/folder url")
		}
		if len(s.From) == 0 {
			return errors.New("mail needs the senders it reads (from)")
		}
		for _, f := range s.From {
			if strings.TrimSpace(f) == "" {
				return errors.New("empty sender in from")
			}
		}
		if strings.TrimSpace(s.User) == "" {
			return errors.New("mail needs a user")
		}
		if !secretRef.MatchString(s.Password) {
			return errors.New("mail password must be one ${NAME}, read from the environment")
		}
	case "exec":
		if len(s.Command) == 0 || strings.TrimSpace(s.Command[0]) == "" {
			return errors.New("exec needs a command")
		}
	default:
		return fmt.Errorf("unknown type %q (want rss, page, mail or exec)", s.Type)
	}
	if s.Type != "exec" && len(s.Command) > 0 {
		return fmt.Errorf("%s sources take no command", s.Type)
	}
	switch s.Scope {
	case "", ScopePlatform, ScopeOrganisation:
	default:
		return fmt.Errorf("unknown scope %q (want platform or organisation)", s.Scope)
	}
	for _, m := range s.Match {
		if strings.TrimSpace(m) == "" {
			return errors.New("empty match keyword")
		}
	}
	return nil
}

// Entry is one thing a source produced, such as a feed post. Sources fill it;
// the app's rules decide what it means.
type Entry struct {
	GUID      string    `json:"guid"`               // unique within its source
	Title     string    `json:"title"`              // plain text
	URL       string    `json:"url,omitempty"`      // link to the original
	Text      string    `json:"text,omitempty"`     // plain text, at most MaxTextBytes
	Published time.Time `json:"published,omitzero"` // zero if unknown
	Keys      []string  `json:"keys,omitempty"`     // ids that other sources use for the same matter; entries sharing one merge
	// Extra holds the fields only the app knows, as a JSON object; nil if
	// there are none. Read it with ExtraOf and set it with SetExtra.
	Extra json.RawMessage `json:"extra,omitempty"`
	// SourceLevel is a level suggested by the source itself (exec sources
	// may set it). Empty means the engine decides. It is not stored.
	SourceLevel Level `json:"level,omitempty"`

	Lang  string `json:"lang,omitempty"`  // BCP 47 language of Title, e.g. "de"; "" unknown
	Kind  string `json:"kind,omitempty"`  // flavour value, e.g. what you do
	Form  string `json:"form,omitempty"`  // flavour value, form of support
	Stage string `json:"stage,omitempty"` // flavour value, e.g. planned, open, awarded
	Orgs  []Org  `json:"orgs,omitempty"`  // organisations named by the source, with their role
}

// ExtraOf returns the entry's extra fields as a T. Fields it lacks, or an
// Extra that is no T, give zero values.
func ExtraOf[T any](en Entry) T {
	var v T
	if len(en.Extra) > 0 && json.Unmarshal(en.Extra, &v) != nil {
		var zero T
		return zero
	}
	return v
}

// SetExtra stores v, a struct or map that encodes to a JSON object, as the
// entry's extra fields. It panics if v cannot be encoded: that is a mistake
// in its type, not in the data.
func (en *Entry) SetExtra(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("core: extra fields %T: %v", v, err))
	}
	if string(data) == "{}" {
		data = nil
	}
	en.Extra = data
}

// Item is an entry linked to a watched subject and stored.
type Item struct {
	ID          int64  `json:"id"`
	SourceKey   string `json:"source"`
	SubjectID   string `json:"subject"`
	SubjectName string `json:"subject_name"`
	Entry
	Level   Level     `json:"level"`
	SeenAt  time.Time `json:"seen_at"`
	AlertAt time.Time `json:"alert_at,omitzero"` // when the item last needed an alert (it became one, a post was grouped into it, or a poller alerted it again); zero = never
	SentAt  time.Time `json:"sent_at,omitzero"`  // when its last alert went out; zero = never. The alert for AlertAt is not sent while SentAt is before it
	Verdict string    `json:"verdict,omitempty"` // "", VerdictRelevant or VerdictIrrelevant
	Reason  string    `json:"reason,omitempty"`  // why the item has its level, e.g. `title says "security incident"`
	Also    []Report  `json:"also,omitempty"`    // other sources' reports merged into this item (they share a key), and later posts of its feed grouped into it

	Favourite bool    `json:"favourite,omitempty"`
	Matches   []Match `json:"matches,omitempty"` // filled only where a store function says so
}

// AlertAgain makes it an alert that is due now, also when it was sent before:
// the card then says "Update: " and reason. It goes out at the end of the next
// poll. The caller stores it.
func (it *Item) AlertAgain(now time.Time, reason string) {
	it.Level, it.Reason, it.AlertAt = LevelAlert, reason, now
}

// Report is another source's report of an item's matter, merged into
// the item instead of stored as an item of its own, or a later alert-level
// post of the item's own rss or exec source, grouped into the item.
type Report struct {
	Source string    `json:"source"` // source key
	Title  string    `json:"title"`
	URL    string    `json:"url,omitempty"`
	SeenAt time.Time `json:"seen_at"`
}

// SplitReports splits the item's Also into posts, the reports from its own
// source when that is an rss or exec source (posts grouped into the item),
// and others, the reports from other sources (the same matter). Both
// keep the order of Also.
func (it Item) SplitReports() (posts, others []Report) {
	feed := strings.HasPrefix(it.SourceKey, "rss:") || strings.HasPrefix(it.SourceKey, "exec:")
	for _, r := range it.Also {
		if feed && r.Source == it.SourceKey {
			posts = append(posts, r)
		} else {
			others = append(others, r)
		}
	}
	return posts, others
}

// SourceState is the machine state and health of one source.
type SourceState struct {
	Key          string    `json:"key"`
	BaselineAt   time.Time `json:"baseline_at,omitzero"` // zero = never polled successfully
	Cursor       string    `json:"cursor,omitempty"`     // for the poller, e.g. the time of the last change it saw
	ETag         string    `json:"etag,omitempty"`
	LastModified string    `json:"last_modified,omitempty"`
	LastSuccess  time.Time `json:"last_success,omitzero"`
	LastError    string    `json:"last_error,omitempty"`
	FailingSince time.Time `json:"failing_since,omitzero"` // set when consecutive failures start
	Failures     int       `json:"failures"`               // consecutive failures
	SkipUntil    time.Time `json:"skip_until,omitzero"`    // honour Retry-After
	Newest       time.Time `json:"newest,omitzero"`        // rss/exec: newest Published of the last fetch with dated entries

	// Settings of the user, written only by Store.SetSourcePaused and
	// Store.SetSourceSettings, and the kind of the last error. They are not
	// in the JSON, so the MCP tool source_health and its schema stay as
	// they were.
	Paused    bool          `json:"-"`
	Every     time.Duration `json:"-"` // 0 = the app's interval
	Ask       string        `json:"-"` // "" or "searches" = what the searches need; "all" = everything new
	ErrorKind string        `json:"-"` // "auth", "robots" or ""
}

// FrozenAfter is how old a feed's newest entry may be before the app notes
// that the feed may have moved. Only a note: quiet security feeds are normal.
const FrozenAfter = 180 * 24 * time.Hour

// LooksFrozen reports whether newest, the publication time of a feed's
// newest entry, is known and more than FrozenAfter before now.
func LooksFrozen(newest, now time.Time) bool {
	return !newest.IsZero() && now.Sub(newest) > FrozenAfter
}

// NeedsAttention reports whether the source has been failing for more than
// 72 h at now. Shorter failures are often an outage that passes by itself.
func (s SourceState) NeedsAttention(now time.Time) bool {
	return s.Failures > 0 && now.Sub(s.FailingSince) > 72*time.Hour
}

// Digest is the daily summary. It is also the app's health report, so it is
// sent even when nothing is new.
type Digest struct {
	Since, Until time.Time
	Items        []Item        // level >= digest, seen in [Since, Until)
	Dropped      int           // items with level drop seen in [Since, Until)
	Sources      int           // polled sources
	Failing      []SourceState // sources failing now, longest failing first
	Unsent       []Item        // alerts not delivered: still retried, or given up
	Channels     []string      // notification channels whose last send failed, with the error; notify.Sender fills it in
}

// ParseSince turns "7d", "24h", "30m", "2026-10-01" or an RFC 3339 time
// into an absolute time.
func ParseSince(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, errors.New("empty time")
	}
	if n, ok := strings.CutSuffix(s, "d"); ok {
		days, err := strconv.Atoi(n)
		if err == nil && days >= 0 {
			return now.AddDate(0, 0, -days), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return now.Add(-d), nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, now.Location()); err == nil {
		return t, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("cannot read time %q (use 7d, 24h, 2026-10-01 or RFC 3339)", s)
}

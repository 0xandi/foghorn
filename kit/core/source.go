package core

// Arrival is how a source arrives. Named so it never collides with
// Entry.Kind, Flavour.Kinds or the store's kind filter (the item type).
type Arrival string

const (
	ArrivalFeed Arrival = "feed"
	ArrivalAPI  Arrival = "api"
	ArrivalPage Arrival = "page"
	ArrivalMail Arrival = "mail"
	ArrivalExec Arrival = "exec"
)

// Access says whether reading a source needs a login.
type Access string

const (
	AccessOpen  Access = "open"
	AccessLogin Access = "login"
)

// Scope says whether a source collects items of many organisations
// (platform) or publishes only its own (organisation).
type Scope string

const (
	ScopePlatform     Scope = "platform"
	ScopeOrganisation Scope = "organisation"
)

// SourceInfo describes one source state key for people (Sources page,
// search editor, MCP).
type SourceInfo struct {
	Key     string  `json:"key"`
	Name    string  `json:"name"`
	Note    string  `json:"note,omitempty"`
	Arrival Arrival `json:"arrival"`
	Access  Access  `json:"access"`
	Scope   Scope   `json:"scope"`
	Org     string  `json:"org,omitempty"`
	Asks    bool    `json:"asks,omitempty"`   // asked with the searches' words (API platforms): offers "Ask it for"
	Config  bool    `json:"config,omitempty"` // defined in the config file
}

// ArrivalOf says how a source arrives: rss feed, page page, mail mail, exec
// exec.
func ArrivalOf(s Source) Arrival {
	switch s.Type {
	case "rss":
		return ArrivalFeed
	case "page":
		return ArrivalPage
	case "mail":
		return ArrivalMail
	case "exec":
		return ArrivalExec
	}
	return ArrivalAPI
}

// AccessOf says whether a source needs a login: mail does, the others not.
func AccessOf(s Source) Access {
	if s.Type == "mail" {
		return AccessLogin
	}
	return AccessOpen
}

package core

import "time"

// Org is an organisation a source names, with its role, such as the one who
// asks for the work.
type Org struct {
	Role    string   `json:"role"`
	Name    string   `json:"name"`
	Country string   `json:"country,omitempty"` // ISO 3166-1 alpha-3
	IDs     []string `json:"ids,omitempty"`     // "<scheme>:<id>", e.g. "id:DEU:DE173526990"
}

// Record is what one source said about an item, stored as said and never
// changed by a merge.
type Record struct {
	ID, ItemID int64
	SubjectID  string
	SourceKey  string
	Entry                // Extra holds the record's facts
	Scope      Scope     // the source's scope when it was read
	Level      Level     // the poller's rating of this record
	Reason     string    // why the poller rated it so
	SeenAt     time.Time // when the source first gave it
	UpdatedAt  time.Time // last time the source changed this record
}

// Entity is an organisation as stored, the same across items.
type Entity struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Country   string    `json:"country,omitempty"`
	Names     []string  `json:"names,omitempty"` // extra names added by hand
	IDs       []string  `json:"ids,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// ItemEntity links an item to an entity in a role.
type ItemEntity struct {
	ItemID, EntityID    int64
	Role, Name, Country string
}

// Hit says where a search found an item.
type Hit struct {
	Where string `json:"where"` // "title", "text", "code", "org", "all"
	Word  string `json:"word,omitempty"`
}

// Where values of Hit.
const (
	HitTitle = "title"
	HitText  = "text"
	HitCode  = "code"
	HitOrg   = "org"
	HitAll   = "all"
)

// Match is a search that matched an item, and why.
type Match struct {
	SearchID int64  `json:"search_id"`
	Search   string `json:"search"`
	Hit
	At time.Time `json:"at"`
}

// Diff is a fact the records of an item disagree on.
type Diff struct {
	Key, Label string
	Says       []Said // in record order
	Note       string // "Showing the earlier date." etc.
}

// Said is what one source says a fact is. Source is the state key; Value is
// formatted.
type Said struct{ Source, Value string }

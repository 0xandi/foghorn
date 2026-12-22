// Package kit is the shared layer for small self-hosted apps that watch
// sources and report what is new: Foghorn, and others. It never imports
// Foghorn's own code.
//
//   - core: the domain types (App, Subject, Source, Entry, Item, Search,
//     levels) and Flavour, which says what an app's items are made of
//   - engine: the poll cycle; Poller is what an app adds sources with, Feeds
//     polls rss, page and exec sources and Mailbox mail, Run is what a poller
//     works with. Searches decide what is told: the user's, and those the app
//     manages (Plan)
//   - match: what a search finds, and why
//   - sources: the HTTP client, feeds and commands
//   - store: the SQLite state; an app's own fields are in core.Entry.Extra
//   - notify: cards, digest and sending; Format words them
//   - config: the shared settings and edits that keep comments
//   - pack: files with searches and sources to import
//   - web, mcpserver, cli: the interfaces, to which an app adds its own pages,
//     tools and commands
//   - hub: one login and one page for several apps on a machine
//
// example_test.go is a complete app. The packages change with Foghorn's needs:
// minor versions may break their API until 1.0.
package kit

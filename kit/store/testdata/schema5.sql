CREATE TABLE IF NOT EXISTS sources (
	key           TEXT PRIMARY KEY,
	baseline_at   TEXT NOT NULL DEFAULT '',
	cursor        TEXT NOT NULL DEFAULT '',
	etag          TEXT NOT NULL DEFAULT '',
	last_modified TEXT NOT NULL DEFAULT '',
	last_success  TEXT NOT NULL DEFAULT '',
	last_error    TEXT NOT NULL DEFAULT '',
	failing_since TEXT NOT NULL DEFAULT '',
	failures      INTEGER NOT NULL DEFAULT 0,
	skip_until    TEXT NOT NULL DEFAULT '',
	newest        TEXT NOT NULL DEFAULT '',
	paused        INTEGER NOT NULL DEFAULT 0,
	every         TEXT NOT NULL DEFAULT '', -- Go duration; '' = the app's interval
	ask           TEXT NOT NULL DEFAULT '',
	error_kind    TEXT NOT NULL DEFAULT ''
);

-- url and title: the post's latest link and title, for the flood guard.
CREATE TABLE IF NOT EXISTS seen (
	source TEXT NOT NULL,
	guid   TEXT NOT NULL,
	url    TEXT NOT NULL DEFAULT '',
	title  TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (source, guid)
);

CREATE TABLE IF NOT EXISTS items (
	id             INTEGER PRIMARY KEY,
	source_key     TEXT NOT NULL,
	tech_id        TEXT NOT NULL,
	tech_name      TEXT NOT NULL DEFAULT '',
	guid           TEXT NOT NULL,
	title          TEXT NOT NULL DEFAULT '',
	url            TEXT NOT NULL DEFAULT '',
	text           TEXT NOT NULL DEFAULT '',
	published      TEXT NOT NULL DEFAULT '',
	keys           TEXT NOT NULL DEFAULT '[]', -- JSON array, as given
	extra          TEXT NOT NULL DEFAULT '{}', -- JSON object: the app's own fields
	level          TEXT NOT NULL DEFAULT '',
	seen_at        TEXT NOT NULL,
	alert_at       TEXT NOT NULL DEFAULT '',
	sent_at        TEXT NOT NULL DEFAULT '',
	reason         TEXT NOT NULL DEFAULT '',
	also           TEXT NOT NULL DEFAULT '[]', -- JSON array of core.Report
	kind           TEXT NOT NULL DEFAULT '',
	form           TEXT NOT NULL DEFAULT '',
	stage          TEXT NOT NULL DEFAULT '',
	lang           TEXT NOT NULL DEFAULT '',
	UNIQUE (source_key, guid, tech_id)
);
CREATE INDEX IF NOT EXISTS items_seen_at ON items (seen_at);
CREATE INDEX IF NOT EXISTS items_alert_at ON items (alert_at);

-- One row per key of an item, upper case for lookups.
CREATE TABLE IF NOT EXISTS item_keys (
	key     TEXT NOT NULL,
	item_id INTEGER NOT NULL REFERENCES items (id) ON DELETE CASCADE,
	PRIMARY KEY (key, item_id)
);
CREATE INDEX IF NOT EXISTS item_keys_item ON item_keys (item_id);

CREATE TABLE IF NOT EXISTS meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

-- What one source said about an item, as said. facts: JSON object.
CREATE TABLE IF NOT EXISTS records (
	id          INTEGER PRIMARY KEY,
	item_id     INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
	subject_id  TEXT NOT NULL,
	source_key  TEXT NOT NULL,
	guid        TEXT NOT NULL,
	title       TEXT NOT NULL DEFAULT '',
	url         TEXT NOT NULL DEFAULT '',
	text        TEXT NOT NULL DEFAULT '',
	lang        TEXT NOT NULL DEFAULT '',
	published   TEXT NOT NULL DEFAULT '',
	keys        TEXT NOT NULL DEFAULT '[]',
	facts       TEXT NOT NULL DEFAULT '{}',
	orgs        TEXT NOT NULL DEFAULT '[]',
	kind        TEXT NOT NULL DEFAULT '',
	form        TEXT NOT NULL DEFAULT '',
	stage       TEXT NOT NULL DEFAULT '',
	scope       TEXT NOT NULL DEFAULT '',
	level       TEXT NOT NULL DEFAULT '',
	reason      TEXT NOT NULL DEFAULT '',
	seen_at     TEXT NOT NULL,
	updated_at  TEXT NOT NULL,
	UNIQUE (source_key, guid, subject_id)
);
CREATE INDEX IF NOT EXISTS records_item ON records(item_id);
CREATE INDEX IF NOT EXISTS records_source_seen ON records(source_key, seen_at);

-- Records the user said are not the same item.
CREATE TABLE IF NOT EXISTS splits (
	record_a INTEGER NOT NULL REFERENCES records(id) ON DELETE CASCADE,
	record_b INTEGER NOT NULL REFERENCES records(id) ON DELETE CASCADE,
	at       TEXT NOT NULL,
	PRIMARY KEY (record_a, record_b),
	CHECK (record_a < record_b)
);

CREATE TABLE IF NOT EXISTS entities (
	id         INTEGER PRIMARY KEY,
	name       TEXT NOT NULL,
	name_key   TEXT NOT NULL,            -- fold(name): Go lower case, whitespace collapsed
	country    TEXT NOT NULL DEFAULT '',
	names      TEXT NOT NULL DEFAULT '[]',
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS entities_name ON entities(name_key, country);

CREATE TABLE IF NOT EXISTS entity_keys (
	key       TEXT PRIMARY KEY,          -- upper case, no spaces, e.g. "ID:DEU:DE173526990"
	entity_id INTEGER NOT NULL REFERENCES entities(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS entity_keys_entity ON entity_keys(entity_id);

CREATE TABLE IF NOT EXISTS item_entities (
	item_id   INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
	entity_id INTEGER NOT NULL REFERENCES entities(id) ON DELETE CASCADE,
	role      TEXT NOT NULL,
	PRIMARY KEY (item_id, entity_id, role)
);
CREATE INDEX IF NOT EXISTS item_entities_entity ON item_entities(entity_id, role);

CREATE TABLE IF NOT EXISTS searches (
	id         INTEGER PRIMARY KEY,
	name       TEXT NOT NULL,
	spec       TEXT NOT NULL DEFAULT '{}', -- JSON of core.Search without id, name, notify, paused and times
	notify     TEXT NOT NULL DEFAULT 'summary' CHECK (notify IN ('now','summary','never')),
	paused     INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	deleted_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS matches (
	search_id INTEGER NOT NULL REFERENCES searches(id) ON DELETE CASCADE,
	item_id   INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
	place     TEXT NOT NULL,             -- Hit.Where: title, text, code, org, all
	word      TEXT NOT NULL DEFAULT '',  -- Hit.Word; the reason is rendered from place and word
	at        TEXT NOT NULL,
	PRIMARY KEY (search_id, item_id)
);
CREATE INDEX IF NOT EXISTS matches_item ON matches(item_id);

CREATE TABLE IF NOT EXISTS verdicts (
	item_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
	verdict TEXT NOT NULL CHECK (verdict IN ('relevant','irrelevant')),
	at      TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS favourites (
	item_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
	at      TEXT NOT NULL
);

-- Rows of a build of schema 5 whose app had no flavour: item 1 was edited
-- after the migration (its record keeps the old title), items 2 and 3 were
-- stored without a record. Item 3 has a key and a report. Search 2 is the
-- user's, search 3 is deleted.
INSERT INTO items (id, source_key, tech_id, tech_name, guid, title, url, text, keys, extra, level, seen_at, alert_at, sent_at, reason, also, kind, lang) VALUES
	(1, 'rss:acme:x', 'acme', 'Acme', 'p1', 'Data breach (edited)', 'https://acme.example/new', 'New text', '[]', '{"severity":"HIGH"}', 'alert', '2026-11-01T08:00:00.000000000Z', '2026-11-01T08:00:00.000000000Z', '2026-11-01T08:00:01.000000000Z', 'why', '[]', '', ''),
	(2, 'rss:acme:x', 'acme', 'Acme', 'p2', 'Maintenance', '', '', '[]', '{}', 'drop', '2026-11-02T08:00:00.000000000Z', '', '', 'no match', '[]', '', ''),
	(3, 'exec:acme:cat x', 'acme', 'Acme', 'p3', 'Flaw', '', 'Text', '["CVE-2026-1"]', '{"kev":true}', 'alert', '2026-11-03T08:00:00.000000000Z', '2026-11-03T08:00:00.000000000Z', '', 'exec', '[{"source":"rss:acme:x","title":"Same flaw","seen_at":"2026-11-03T09:00:00Z"}]', 'flaw', 'en');
INSERT INTO item_keys (key, item_id) VALUES ('CVE-2026-1', 3);
INSERT INTO records (id, item_id, subject_id, source_key, guid, title, url, text, facts, level, reason, seen_at, updated_at) VALUES
	(1, 1, 'acme', 'rss:acme:x', 'p1', 'Data breach', 'https://acme.example/old', 'Old text', '{"severity":"HIGH"}', 'alert', 'why', '2026-11-01T08:00:00.000000000Z', '2026-11-01T08:00:00.000000000Z');
INSERT INTO verdicts (item_id, verdict, at) VALUES (1, 'relevant', '2026-11-02T08:00:00.000000000Z');
INSERT INTO searches (id, name, spec, notify, paused, created_at, updated_at, deleted_at) VALUES
	(2, 'Mine', '{"words":["flaw"],"no_amount":true}', 'summary', 1, '2026-11-01T08:00:00.000000000Z', '2026-11-01T08:00:00.000000000Z', ''),
	(3, 'Gone', '{"no_amount":true}', 'now', 0, '2026-11-01T08:00:00.000000000Z', '2026-11-01T08:00:00.000000000Z', '2026-11-04T08:00:00.000000000Z');
PRAGMA user_version = 5;

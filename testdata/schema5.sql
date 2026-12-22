-- Written by Foghorn at commit 27e74a5 (schema 5, never released), dumped with sqlite3. Never regenerate: see TestGoldenDatabase.
PRAGMA foreign_keys=OFF;
BEGIN TRANSACTION;
CREATE TABLE sources (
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
INSERT INTO sources VALUES('kev','2100-03-01T09:00:00.000000000Z','','','','2100-03-02T09:00:00.000000000Z','','',0,'','',0,'','','');
INSERT INTO sources VALUES('rss:acme:https://acme.example/feed.xml?token=s3cret','2100-03-01T09:00:00.000000000Z','','','','2100-03-02T09:00:00.000000000Z','','',0,'','2100-03-02T00:00:00.000000000Z',0,'','','');
INSERT INTO sources VALUES('exec:acme:cat testdata/golden/exec.json','2100-03-01T09:00:00.000000000Z','','','','2100-03-02T09:00:00.000000000Z','','',0,'','2100-02-28T13:00:00.000000000Z',0,'','','');
INSERT INTO sources VALUES('rss:widgets:https://widgets.example/feed.xml','2100-03-01T09:00:00.000000000Z','','','','2100-03-02T09:00:00.000000000Z','','',0,'','2020-01-01T00:00:00.000000000Z',0,'','','');
INSERT INTO sources VALUES('rss:widgets:https://down.example/feed.xml','','','','','','down.example answered 404 Not Found','2100-03-01T09:00:00.000000000Z',2,'','',0,'','','');
INSERT INTO sources VALUES('osv:npm:@acme/sdk','2100-02-25T09:00:00.000000000Z','','','','','','',0,'','',0,'','','');
INSERT INTO sources VALUES('osv:npm:next','2100-02-25T09:00:00.000000000Z','','','','','','',0,'','',0,'','','');
INSERT INTO sources VALUES('osv:npm','2100-03-01T09:00:00.000000000Z','2100-03-02T01:00:00Z','','','2100-03-02T09:00:00.000000000Z','','',0,'','',0,'','','');
CREATE TABLE seen (
	source TEXT NOT NULL,
	guid   TEXT NOT NULL,
	url    TEXT NOT NULL DEFAULT '',
	title  TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (source, guid)
);
INSERT INTO seen VALUES('kev','CVE-2099-0001','https://nvd.nist.gov/vuln/detail/CVE-2099-0001','Other Thing: Old Bug');
INSERT INTO seen VALUES('kev','CVE-2100-3333','https://nvd.nist.gov/vuln/detail/CVE-2100-3333','Fortinet FortiOS: Fortinet FortiOS Path Traversal');
INSERT INTO seen VALUES('rss:acme:https://acme.example/feed.xml?token=s3cret','old','https://acme.example/old','Security breach last year');
INSERT INTO seen VALUES('rss:acme:https://acme.example/feed.xml?token=s3cret','hiring','https://acme.example/hiring','We are hiring');
INSERT INTO seen VALUES('rss:acme:https://acme.example/feed.xml?token=s3cret','dashboard','https://acme.example/dashboard','New dashboard');
INSERT INTO seen VALUES('rss:acme:https://acme.example/feed.xml?token=s3cret','patch','https://acme.example/patch','Release 4.2');
INSERT INTO seen VALUES('rss:acme:https://acme.example/feed.xml?token=s3cret','incident','https://acme.example/incident','Security incident: build logs exposed');
INSERT INTO seen VALUES('exec:acme:cat testdata/golden/exec.json','acme-2','','Maintenance window');
INSERT INTO seen VALUES('exec:acme:cat testdata/golden/exec.json','acme-1','https://acme.example/advisories/1','Widget firmware lets anyone log in');
INSERT INTO seen VALUES('rss:widgets:https://widgets.example/feed.xml','w1','https://acme.example/w1','Hello');
INSERT INTO seen VALUES('kev','CVE-2100-2222','https://nvd.nist.gov/vuln/detail/CVE-2100-2222','Acme Widget: Acme Widget Login Bypass');
INSERT INTO seen VALUES('kev','CVE-2100-4444','https://nvd.nist.gov/vuln/detail/CVE-2100-4444','Vercel Next.js: Next.js Cache Poisoning');
INSERT INTO seen VALUES('rss:acme:https://acme.example/feed.xml?token=s3cret','followup','https://acme.example/followup','Unauthorized access: what we know');
CREATE TABLE items (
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
INSERT INTO items VALUES(1,'kev','vendor:Fortinet','Fortinet','CVE-2100-3333','Fortinet FortiOS: Fortinet FortiOS Path Traversal','https://nvd.nist.gov/vuln/detail/CVE-2100-3333',replace('FortiOS allows reading files.\nRequired action: Apply updates.','\n',char(10)),'2100-02-27T00:00:00.000000000Z','["CVE-2100-3333"]','{"kev":true,"vendor":"Fortinet","product":"FortiOS"}','alert','2100-03-01T09:00:00.000000000Z','2100-03-01T09:00:00.000000000Z','2100-03-01T09:00:00.000000000Z','actively exploited (CISA KEV)','[]','','','','');
INSERT INTO items VALUES(2,'rss:acme:https://acme.example/feed.xml?token=s3cret','acme','Acme Cloud','hiring','We are hiring','https://acme.example/hiring','Join us.','2100-02-26T00:00:00.000000000Z','[]','{}','drop','2100-03-01T09:00:00.000000000Z','','','none of the feed''s match words','[]','','','','');
INSERT INTO items VALUES(3,'rss:acme:https://acme.example/feed.xml?token=s3cret','acme','Acme Cloud','dashboard','New dashboard','https://acme.example/dashboard','It is blue. Update: it had a security hole.','2100-02-26T00:00:00.000000000Z','[]','{}','digest','2100-03-02T09:00:00.000000000Z','','','edited post: mentions "security"','[]','','','','');
INSERT INTO items VALUES(4,'rss:acme:https://acme.example/feed.xml?token=s3cret','acme','Acme Cloud','patch','Release 4.2','https://acme.example/patch','Fixes CVE-2100-1111.','2100-02-27T00:00:00.000000000Z','[]','{}','digest','2100-03-01T09:00:00.000000000Z','','','names CVE-2100-1111','[]','','','','');
INSERT INTO items VALUES(5,'rss:acme:https://acme.example/feed.xml?token=s3cret','acme','Acme Cloud','incident','Security incident: build logs exposed','https://acme.example/incident','Someone read build logs. We rotated all keys. @everyone','2100-02-28T00:00:00.000000000Z','[]','{}','alert','2100-03-01T09:00:00.000000000Z','2100-03-02T09:00:00.000000000Z','2100-03-02T09:00:00.000000000Z','title says "security incident"','[{"source":"rss:acme:https://acme.example/feed.xml?token=s3cret","title":"Unauthorized access: what we know","url":"https://acme.example/followup","seen_at":"2100-03-02T09:00:00Z"}]','','','','');
INSERT INTO items VALUES(6,'exec:acme:cat testdata/golden/exec.json','acme','Acme Cloud','acme-2','Maintenance window','','Security updates on Sunday.','2100-02-28T13:00:00.000000000Z','[]','{}','digest','2100-03-01T09:00:00.000000000Z','','','security feed: every post counts','[]','','','','');
INSERT INTO items VALUES(7,'exec:acme:cat testdata/golden/exec.json','acme','Acme Cloud','acme-1','Widget firmware lets anyone log in','https://acme.example/advisories/1','The admin page skips the password check. Update now.','2100-02-28T12:00:00.000000000Z','["CVE-2100-2222"]','{"severity":"HIGH","kev":true}','alert','2100-03-01T09:00:00.000000000Z','2100-03-02T09:00:00.000000000Z','2100-03-02T09:00:00.000000000Z','now actively exploited (CISA KEV)','[{"source":"kev","title":"Acme Widget: Acme Widget Login Bypass","url":"https://nvd.nist.gov/vuln/detail/CVE-2100-2222","seen_at":"2100-03-02T09:00:00Z"}]','','','','');
INSERT INTO items VALUES(8,'osv:npm:next','npm:next','next (npm)','GHSA-aaaa','Cache poisoning in Next.js','https://osv.dev/vulnerability/GHSA-aaaa',replace('### Impact\nPages may show other users'' data.','\n',char(10)),'2100-02-27T10:00:00.000000000Z','["GHSA-aaaa","CVE-2100-4444"]','{"severity":"HIGH","kev":true,"versions":"fixed in 15.2.3 and 14.2.30"}','alert','2100-03-01T09:00:00.000000000Z','2100-03-02T09:00:00.000000000Z','2100-03-02T09:00:00.000000000Z','now actively exploited (CISA KEV)','[{"source":"kev","title":"Vercel Next.js: Next.js Cache Poisoning","url":"https://nvd.nist.gov/vuln/detail/CVE-2100-4444","seen_at":"2100-03-02T09:00:00Z"}]','','','','');
INSERT INTO items VALUES(9,'osv:npm:@acme/sdk','acme','Acme Cloud','MAL-2100-1','Malicious code in @acme/sdk','https://osv.dev/vulnerability/MAL-2100-1','Steals tokens.','2100-02-28T10:00:00.000000000Z','["MAL-2100-1"]','{"malicious":true,"versions":"affects 0.0.16 and 0.0.12"}','alert','2100-03-01T09:00:00.000000000Z','2100-03-01T09:00:00.000000000Z','2100-03-01T09:00:00.000000000Z','malicious package','[]','','','','');
INSERT INTO items VALUES(10,'osv:npm:next','npm:next','next (npm)','GHSA-bbbb','Remote code execution','https://osv.dev/vulnerability/GHSA-bbbb','Run anything.','2100-03-02T00:00:00.000000000Z','["GHSA-bbbb"]','{"severity":"CRITICAL","versions":"no fixed version yet"}','alert','2100-03-02T09:00:00.000000000Z','2100-03-02T09:00:00.000000000Z','2100-03-02T09:00:00.000000000Z','severity CRITICAL','[]','','','','');
INSERT INTO items VALUES(11,'osv:npm:@acme/sdk','acme','Acme Cloud','GHSA-bbbb','Remote code execution','https://osv.dev/vulnerability/GHSA-bbbb','Run anything.','2100-03-02T00:00:00.000000000Z','["GHSA-bbbb"]','{"severity":"CRITICAL","versions":"affected up to 2.88.2, no fix yet"}','alert','2100-03-02T09:00:00.000000000Z','2100-03-02T09:00:00.000000000Z','2100-03-02T09:00:00.000000000Z','severity CRITICAL','[]','','','','');
CREATE TABLE item_keys (
	key     TEXT NOT NULL,
	item_id INTEGER NOT NULL REFERENCES items (id) ON DELETE CASCADE,
	PRIMARY KEY (key, item_id)
);
INSERT INTO item_keys VALUES('CVE-2100-3333',1);
INSERT INTO item_keys VALUES('MAL-2100-1',9);
INSERT INTO item_keys VALUES('CVE-2100-2222',7);
INSERT INTO item_keys VALUES('GHSA-AAAA',8);
INSERT INTO item_keys VALUES('CVE-2100-4444',8);
INSERT INTO item_keys VALUES('GHSA-BBBB',10);
INSERT INTO item_keys VALUES('GHSA-BBBB',11);
CREATE TABLE meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
INSERT INTO meta VALUES('last_digest','2100-03-02T09:00:00Z');
CREATE TABLE records (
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
CREATE TABLE splits (
	record_a INTEGER NOT NULL REFERENCES records(id) ON DELETE CASCADE,
	record_b INTEGER NOT NULL REFERENCES records(id) ON DELETE CASCADE,
	at       TEXT NOT NULL,
	PRIMARY KEY (record_a, record_b),
	CHECK (record_a < record_b)
);
CREATE TABLE entities (
	id         INTEGER PRIMARY KEY,
	name       TEXT NOT NULL,
	name_key   TEXT NOT NULL,            -- fold(name): Go lower case, whitespace collapsed
	country    TEXT NOT NULL DEFAULT '',
	names      TEXT NOT NULL DEFAULT '[]',
	created_at TEXT NOT NULL
);
CREATE TABLE entity_keys (
	key       TEXT PRIMARY KEY,          -- upper case, no spaces, e.g. "ID:DEU:DE173526990"
	entity_id INTEGER NOT NULL REFERENCES entities(id) ON DELETE CASCADE
);
CREATE TABLE item_entities (
	item_id   INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
	entity_id INTEGER NOT NULL REFERENCES entities(id) ON DELETE CASCADE,
	role      TEXT NOT NULL,
	PRIMARY KEY (item_id, entity_id, role)
);
CREATE TABLE searches (
	id         INTEGER PRIMARY KEY,
	name       TEXT NOT NULL,
	spec       TEXT NOT NULL DEFAULT '{}', -- JSON of core.Search without id, name, notify, paused and times
	notify     TEXT NOT NULL DEFAULT 'summary' CHECK (notify IN ('now','summary','never')),
	paused     INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	deleted_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE matches (
	search_id INTEGER NOT NULL REFERENCES searches(id) ON DELETE CASCADE,
	item_id   INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
	place     TEXT NOT NULL,             -- Hit.Where: title, text, code, org, all
	word      TEXT NOT NULL DEFAULT '',  -- Hit.Word; the reason is rendered from place and word
	at        TEXT NOT NULL,
	PRIMARY KEY (search_id, item_id)
);
CREATE TABLE verdicts (
	item_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
	verdict TEXT NOT NULL CHECK (verdict IN ('relevant','irrelevant')),
	at      TEXT NOT NULL
);
INSERT INTO verdicts VALUES(1,'irrelevant','2026-12-22T20:27:35.567377000Z');
CREATE TABLE favourites (
	item_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
	at      TEXT NOT NULL
);
ANALYZE sqlite_schema;
INSERT INTO sqlite_stat1 VALUES('meta','sqlite_autoindex_meta_1','1 1');
INSERT INTO sqlite_stat1 VALUES('item_keys','item_keys_item','7 2');
INSERT INTO sqlite_stat1 VALUES('item_keys','sqlite_autoindex_item_keys_1','7 2 1');
INSERT INTO sqlite_stat1 VALUES('sources','sqlite_autoindex_sources_1','8 1');
INSERT INTO sqlite_stat1 VALUES('seen','sqlite_autoindex_seen_1','13 4 1');
INSERT INTO sqlite_stat1 VALUES('items','items_alert_at','11 4');
INSERT INTO sqlite_stat1 VALUES('items','items_seen_at','11 6');
INSERT INTO sqlite_stat1 VALUES('items','sqlite_autoindex_items_1','11 3 1 1');
ANALYZE sqlite_schema;
CREATE INDEX items_seen_at ON items (seen_at);
CREATE INDEX items_alert_at ON items (alert_at);
CREATE INDEX item_keys_item ON item_keys (item_id);
CREATE INDEX records_item ON records(item_id);
CREATE INDEX records_source_seen ON records(source_key, seen_at);
CREATE INDEX entities_name ON entities(name_key, country);
CREATE INDEX entity_keys_entity ON entity_keys(entity_id);
CREATE INDEX item_entities_entity ON item_entities(entity_id, role);
CREATE INDEX matches_item ON matches(item_id);
COMMIT;
PRAGMA user_version = 5;

-- Written by Foghorn v0.1.0 (schema 3), dumped with sqlite3. Never regenerate: see TestGoldenDatabase.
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
	newest        TEXT NOT NULL DEFAULT ''
);
INSERT INTO sources VALUES('osv:npm:@acme/sdk','2100-02-25T09:00:00.000000000Z','','','','','','',0,'','');
INSERT INTO sources VALUES('osv:npm:next','2100-02-25T09:00:00.000000000Z','','','','','','',0,'','');
INSERT INTO sources VALUES('kev','2100-03-01T09:00:00.000000000Z','','','','2100-03-02T09:00:00.000000000Z','','',0,'','');
INSERT INTO sources VALUES('rss:acme:https://acme.example/feed.xml?token=s3cret','2100-03-01T09:00:00.000000000Z','','','','2100-03-02T09:00:00.000000000Z','','',0,'','2100-03-02T00:00:00.000000000Z');
INSERT INTO sources VALUES('exec:acme:cat testdata/golden/exec.json','2100-03-01T09:00:00.000000000Z','','','','2100-03-02T09:00:00.000000000Z','','',0,'','2100-02-28T13:00:00.000000000Z');
INSERT INTO sources VALUES('rss:widgets:https://widgets.example/feed.xml','2100-03-01T09:00:00.000000000Z','','','','2100-03-02T09:00:00.000000000Z','','',0,'','2020-01-01T00:00:00.000000000Z');
INSERT INTO sources VALUES('rss:widgets:https://down.example/feed.xml','','','','','','down.example answered 404 Not Found','2100-03-01T09:00:00.000000000Z',2,'','');
INSERT INTO sources VALUES('osv:npm','2100-03-01T09:00:00.000000000Z','2100-03-02T01:00:00Z','','','2100-03-02T09:00:00.000000000Z','','',0,'','');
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
	severity       TEXT NOT NULL DEFAULT '',
	kev            INTEGER NOT NULL DEFAULT 0,
	malicious      INTEGER NOT NULL DEFAULT 0,
	vendor         TEXT NOT NULL DEFAULT '',
	product        TEXT NOT NULL DEFAULT '',
	level          TEXT NOT NULL DEFAULT '',
	seen_at        TEXT NOT NULL,
	alert_at       TEXT NOT NULL DEFAULT '',
	sent_at        TEXT NOT NULL DEFAULT '',
	verdict        TEXT NOT NULL DEFAULT '',
	reason         TEXT NOT NULL DEFAULT '',
	also           TEXT NOT NULL DEFAULT '[]', -- JSON array of core.Report
	versions       TEXT NOT NULL DEFAULT '',
	UNIQUE (source_key, guid, tech_id)
);
INSERT INTO items VALUES(1,'kev','vendor:Fortinet','Fortinet','CVE-2100-3333','Fortinet FortiOS: Fortinet FortiOS Path Traversal','https://nvd.nist.gov/vuln/detail/CVE-2100-3333',replace('FortiOS allows reading files.\nRequired action: Apply updates.','\n',char(10)),'2100-02-27T00:00:00.000000000Z','["CVE-2100-3333"]','',1,0,'Fortinet','FortiOS','alert','2100-03-01T09:00:00.000000000Z','2100-03-01T09:00:00.000000000Z','2100-03-01T09:00:00.000000000Z','irrelevant','actively exploited (CISA KEV)','[]','');
INSERT INTO items VALUES(2,'rss:acme:https://acme.example/feed.xml?token=s3cret','acme','Acme Cloud','hiring','We are hiring','https://acme.example/hiring','Join us.','2100-02-26T00:00:00.000000000Z','[]','',0,0,'','','drop','2100-03-01T09:00:00.000000000Z','','','','none of the feed''s match words','[]','');
INSERT INTO items VALUES(3,'rss:acme:https://acme.example/feed.xml?token=s3cret','acme','Acme Cloud','dashboard','New dashboard','https://acme.example/dashboard','It is blue. Update: it had a security hole.','2100-02-26T00:00:00.000000000Z','[]','',0,0,'','','digest','2100-03-02T09:00:00.000000000Z','','','','edited post: mentions "security"','[]','');
INSERT INTO items VALUES(4,'rss:acme:https://acme.example/feed.xml?token=s3cret','acme','Acme Cloud','patch','Release 4.2','https://acme.example/patch','Fixes CVE-2100-1111.','2100-02-27T00:00:00.000000000Z','[]','',0,0,'','','digest','2100-03-01T09:00:00.000000000Z','','','','names CVE-2100-1111','[]','');
INSERT INTO items VALUES(5,'rss:acme:https://acme.example/feed.xml?token=s3cret','acme','Acme Cloud','incident','Security incident: build logs exposed','https://acme.example/incident','Someone read build logs. We rotated all keys. @everyone','2100-02-28T00:00:00.000000000Z','[]','',0,0,'','','alert','2100-03-01T09:00:00.000000000Z','2100-03-02T09:00:00.000000000Z','2100-03-02T09:00:00.000000000Z','','title says "security incident"','[{"source":"rss:acme:https://acme.example/feed.xml?token=s3cret","title":"Unauthorized access: what we know","url":"https://acme.example/followup","seen_at":"2100-03-02T09:00:00Z"}]','');
INSERT INTO items VALUES(6,'exec:acme:cat testdata/golden/exec.json','acme','Acme Cloud','acme-2','Maintenance window','','Security updates on Sunday.','2100-02-28T13:00:00.000000000Z','[]','',0,0,'','','digest','2100-03-01T09:00:00.000000000Z','','','','security feed: every post counts','[]','');
INSERT INTO items VALUES(7,'exec:acme:cat testdata/golden/exec.json','acme','Acme Cloud','acme-1','Widget firmware lets anyone log in','https://acme.example/advisories/1','The admin page skips the password check. Update now.','2100-02-28T12:00:00.000000000Z','["CVE-2100-2222"]','HIGH',1,0,'','','alert','2100-03-01T09:00:00.000000000Z','2100-03-02T09:00:00.000000000Z','2100-03-02T09:00:00.000000000Z','','now actively exploited (CISA KEV)','[{"source":"kev","title":"Acme Widget: Acme Widget Login Bypass","url":"https://nvd.nist.gov/vuln/detail/CVE-2100-2222","seen_at":"2100-03-02T09:00:00Z"}]','');
INSERT INTO items VALUES(8,'osv:npm:next','npm:next','next (npm)','GHSA-aaaa','Cache poisoning in Next.js','https://osv.dev/vulnerability/GHSA-aaaa',replace('### Impact\nPages may show other users'' data.','\n',char(10)),'2100-02-27T10:00:00.000000000Z','["GHSA-aaaa","CVE-2100-4444"]','HIGH',1,0,'','','alert','2100-03-01T09:00:00.000000000Z','2100-03-02T09:00:00.000000000Z','2100-03-02T09:00:00.000000000Z','','now actively exploited (CISA KEV)','[{"source":"kev","title":"Vercel Next.js: Next.js Cache Poisoning","url":"https://nvd.nist.gov/vuln/detail/CVE-2100-4444","seen_at":"2100-03-02T09:00:00Z"}]','fixed in 15.2.3 and 14.2.30');
INSERT INTO items VALUES(9,'osv:npm:@acme/sdk','acme','Acme Cloud','MAL-2100-1','Malicious code in @acme/sdk','https://osv.dev/vulnerability/MAL-2100-1','Steals tokens.','2100-02-28T10:00:00.000000000Z','["MAL-2100-1"]','',0,1,'','','alert','2100-03-01T09:00:00.000000000Z','2100-03-01T09:00:00.000000000Z','2100-03-01T09:00:00.000000000Z','','malicious package','[]','affects 0.0.16 and 0.0.12');
INSERT INTO items VALUES(10,'osv:npm:next','npm:next','next (npm)','GHSA-bbbb','Remote code execution','https://osv.dev/vulnerability/GHSA-bbbb','Run anything.','2100-03-02T00:00:00.000000000Z','["GHSA-bbbb"]','CRITICAL',0,0,'','','alert','2100-03-02T09:00:00.000000000Z','2100-03-02T09:00:00.000000000Z','2100-03-02T09:00:00.000000000Z','','severity CRITICAL','[]','no fixed version yet');
INSERT INTO items VALUES(11,'osv:npm:@acme/sdk','acme','Acme Cloud','GHSA-bbbb','Remote code execution','https://osv.dev/vulnerability/GHSA-bbbb','Run anything.','2100-03-02T00:00:00.000000000Z','["GHSA-bbbb"]','CRITICAL',0,0,'','','alert','2100-03-02T09:00:00.000000000Z','2100-03-02T09:00:00.000000000Z','2100-03-02T09:00:00.000000000Z','','severity CRITICAL','[]','affected up to 2.88.2, no fix yet');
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
COMMIT;
PRAGMA user_version = 3;

# Foghorn

Foghorn is an engine for small self-hosted programs that watch sources and tell you what is new, and the products built on it. This repository holds the engine and the first product, [Foghorn Security](#foghorn-security).

Every product is one binary with one config file and one SQLite file. It runs on a Raspberry Pi, sends no telemetry and needs no central service.

Status: early (0.x). Expect rough edges.

## The engine

The engine is the Go package tree [`kit/`](kit/doc.go). It knows nothing about security, or about any other product. It has:

- **Sources:** RSS and Atom feeds, web pages, mailboxes, commands, and an interface for APIs of your own, with source health, retries and `Retry-After`.
- **Items:** one SQLite file, reports of the same matter merged into one item, and which source said what.
- **Searches:** words, codes, organisations, places, amounts and dates decide what is told, at once or in a daily digest. Matching is plain code, so every result says why it was found.
- **Notifications:** Matrix, Slack, Telegram, Signal, email, ntfy, Discord and others, or JSON to a webhook.
- **Interfaces:** the command line, a web interface that works without JavaScript, and an MCP server for AI agents.

A product describes its items in one Go value (`core.Flavour`: the facts, words and rules), says what it polls, and adds sources, pages and commands of its own where it needs them. What one user watches is configuration, not code. [`examples/jobs`](examples/jobs) is a small complete product, a job watcher, and its README says how to build yours. Until 1.0 a minor version may change the packages' API.

# Foghorn Security

Foghorn Security tells you when a technology you depend on has a security problem: a new vulnerability, an exploited CVE, a malicious package, a vendor breach or a security incident. You list what you use (Railway, `npm:next`, `vendor:Fortinet`); Foghorn reads the vendors' own feeds, OSV.dev and the CISA Known Exploited Vulnerabilities catalogue, and sends you a short card in one format, now for alerts and once a day for the rest. It skips product updates, marketing and plain outages. CVE tools miss vendor breaches and status pages miss security incidents, so Foghorn reads both. It is one binary, one config file and one SQLite file, runs on a Raspberry Pi, and needs no account or API key.

The program is called `foghorn-security`. Its messages and the rest of this page say Foghorn for short.

## Install

**With Go** (1.27 or newer):

```sh
go install github.com/0xandi/foghorn/cmd/foghorn-security@latest
```

**Release binaries** for Linux, macOS and Windows on amd64 and arm64 are on the [releases page](https://github.com/0xandi/foghorn/releases). Example for a Raspberry Pi with a 64-bit OS:

```sh
curl -LO https://github.com/0xandi/foghorn/releases/latest/download/foghorn-security_linux_arm64.tar.gz
tar xzf foghorn-security_linux_arm64.tar.gz foghorn-security
sudo install foghorn-security /usr/local/bin/
foghorn-security version
```

Other archives follow the same pattern (`foghorn-security_darwin_arm64.tar.gz`, `foghorn-security_windows_amd64.zip`, ...); `checksums.txt` holds their SHA-256 sums. On macOS, if you downloaded with a browser, run `xattr -d com.apple.quarantine foghorn-security` once.

**On a server, with a login** (Linux with systemd): one command sets everything up as a service. Pick `amd64` or `arm64`:

```sh
curl -L https://github.com/0xandi/foghorn/releases/latest/download/foghorn-server_linux_arm64.tar.gz | tar xz
sudo ./foghorn-hub install     # asks for a password for the page
```

The page is then on `http://127.0.0.1:8480/`. Point your HTTPS proxy at it for a domain of your own, for example with Caddy:

```
foghorn.example.com {
	reverse_proxy 127.0.0.1:8480
}
```

`foghorn-hub` is one login for every Foghorn product on the machine, each under a path of its own such as `/security`. To add a product, run `sudo foghorn-hub install ./foghorn-<name>`; to upgrade, run the two commands above again. The old programs and data are copied to `/var/lib/foghorn/previous` first. Each product keeps its config and database in `/var/lib/foghorn/<name>/`; tokens for `${VAR}` go into `/var/lib/foghorn/env`. `sudo foghorn-hub password` changes the password and logs everyone out. The log: `journalctl -u foghorn`.

**As a service without the hub** (Linux with systemd), under your own user, with `foghorn.yaml` in `~/foghorn`:

```sh
mkdir -p ~/foghorn ~/.config/systemd/user && cd ~/foghorn && foghorn-security init
install -m 600 /dev/null env   # NAME=value lines for the ${VAR} tokens in foghorn.yaml
cat > ~/.config/systemd/user/foghorn-security.service <<'UNIT'
[Unit]
Description=Foghorn Security

[Service]
ExecStart=/usr/local/bin/foghorn-security serve --config %h/foghorn/foghorn.yaml
EnvironmentFile=-%h/foghorn/env
Restart=on-failure

[Install]
WantedBy=default.target
UNIT
systemctl --user enable --now foghorn-security
loginctl enable-linger "$USER"   # keep it running after you log out
journalctl --user -u foghorn-security -f  # its log
```

### Upgrading from `foghorn`

Up to v0.2 the program was called `foghorn`. That name still works: `go install github.com/0xandi/foghorn@latest` and the `foghorn_<os>_<arch>` archives give the same program as `foghorn`, so an existing service, script or MCP client keeps running as it is.

Your files keep their names under both: `foghorn.yaml`, `foghorn.db` and `$FOGHORN_CONFIG`. On the web page, Incoming now has a dashboard, favourites, searches and sources beside it, and old links to it still work.

The first command of the new version that opens the database brings it up to date; no alert is sent again. An older version cannot use the database after that. **A `serve` of the old version that is still running then stops alerting:** it keeps running, but every poll fails. So upgrade in this order:

1. Stop the service (`systemctl --user stop foghorn`) and close MCP clients that start `foghorn mcp`.
2. Copy `foghorn.db`, with `foghorn.db-wal` and `foghorn.db-shm` if they are there. Going back to the old version needs this copy.
3. Replace the program.
4. Start the service (`systemctl --user start foghorn`) and the MCP clients again.

## Quick start

```sh
mkdir ~/foghorn-data && cd ~/foghorn-data
foghorn-security init                        # writes a commented foghorn.yaml
$EDITOR foghorn.yaml                # pick what to watch, add a notification URL
foghorn-security poll --since 7d --dry-run   # prints the cards and digest the last 7 days would have produced; sends nothing
foghorn-security test-notify                 # sends a test message to every notification URL
foghorn-security serve                       # polls every 30 min, sends alerts and the daily digest, serves the web page
```

`--dry-run` prints the alert cards, then the digest, instead of sending them, and uses a throwaway in-memory database, so run it as often as you like while you tune the watch list. Without `--since` a dry run prints only the digest's health summary: every source is new to it, and the first poll of a source only records what exists.

Commands (all take `--config <path>`; the default is `./foghorn.yaml`, or `$FOGHORN_CONFIG` if set):

| Command | What it does |
|---|---|
| `foghorn-security init` | Write a commented starter `foghorn.yaml` (never overwrites). |
| `foghorn-security serve` | Poll on a schedule, send alerts and the digest, serve the web page. |
| `foghorn-security poll [--since 7d] [--dry-run]` | Run one poll cycle. `--since` replays history on a source's first poll (`7d`, `24h`, `2026-10-01`, RFC 3339). `--dry-run` prints instead of sending. One poll runs per database at a time: `poll` stops with an error while `serve` is polling. |
| `foghorn-security watch add <id>...` | Watch registry entries or shorthands. With `--feed <url> [--name <name>] [--match a,b]`, add your own feed under a new id. A `vendor:` name is checked against the CISA KEV catalogue: you get a note if CISA never listed it, or which products would narrow it. |
| `foghorn-security watch remove <id>`, `watch list` | Edit or show the watch list; `list` flags unknown ids. |
| `foghorn-security alerts [--since 7d] [--level digest] [--tech <id>] [--limit 50]` | List recent items with their ids. `--level alert` shows only alerts, `drop` everything; `--limit 0` shows all. |
| `foghorn-security mark <id> relevant` or `irrelevant` | Record whether an alert was useful. |
| `foghorn-security sources` | Show the health of every watched source: last success, failures, last error. |
| `foghorn-security registry list`, `registry check [<id>]` | List built-in technologies. `check <id>` fetches its feeds now and shows the newest entries with the level their feed text gets, and counts the CISA KEV entries each KEV name matches; without an id it checks every registry feed and KEV name plus the shared sources (CISA KEV, OSV.dev) and exits non-zero if one fails. A feed whose newest post is over 180 days old gets a warning: it may have moved. |
| `foghorn-security test-notify` | Send a test message to every alert and digest URL. |
| `foghorn-security mcp` | Serve alerts to an AI agent over MCP (stdio). |
| `foghorn-security version` | Print the version. |

## How it works

Four nouns: a **technology** (Railway, `npm:next`) has **sources**; a source produces **items**; an item that matters becomes an **alert** with a level.

- Every 30 minutes Foghorn polls the sources of the technologies you watch, plus two shared sources: OSV.dev (package advisories) and CISA KEV (exploited vulnerabilities).
- **The first poll of any source records what exists and sends nothing.** From then on you hear only about what is new. `foghorn-security poll --since 2026-10-01` replays history; add `--dry-run` to only look.
- Sources you stop watching are forgotten at the next poll. Watch one again and it starts with a fresh baseline, so its old entries are not reported. While the watch list contains an id Foghorn cannot resolve (a typo), or is empty, nothing is forgotten, so a typo never costs another technology its history.
- For packages, only advisories published after Foghorn started watching count. Vulnerabilities in the versions you already run are the job of Dependabot, OSV-Scanner or Trivy.
- **No alert does not mean nothing happened.** Foghorn only sees what vendors publish in their feeds and what OSV.dev and CISA KEV list.

Every item gets one of three levels:

| Level | Sent | When |
|---|---|---|
| `alert` | at once | The CVE is in CISA KEV (actively exploited); a malicious-package report (`MAL-*`) names a watched package; GitHub advisory severity is `CRITICAL`; a feed item's title says breach, breached, data breach, compromised, unauthorized access, unauthorised access, security incident or security disclosure; an `exec` item says `alert`. |
| `digest` | in the daily digest | Every other matched item. A feed item that names a CVE id (`CVE-2026-12345`) counts as matched. |
| `drop` | never | Feed items that match none of the source's `match` keywords. They are stored for later noise-filter training. |

A blog that moves to a new platform can give every post a new id. So after a source's first poll, a new post with the link and title of a post Foghorn already saw from that feed (including the posts it only recorded at the first poll) is skipped, and a new post published more than 14 days ago goes to the digest at most, also when it is edited later, unless an `exec` source set its level.

Items of one technology that share a CVE or GHSA id are merged. Each alert is sent once. A digest item that becomes an alert later, because a merge raises it or its CVE lands in KEV, is sent then as an alert. An alert that already went out is sent once more, as an `[ALERT UPDATE]`, when its CVE lands in KEV. Vendors edit posts as an incident unfolds: an edited post is levelled again, and only if its level rises does it go out again, at once as an alert or in the next digest. If a notification URL fails, later polls retry the alert on that URL only, for up to 24 hours after it became an alert.

An incident often brings many posts in a few days. A new feed post that would be an alert joins the alert Foghorn saw from the same feed less than 48 hours before, if there is one. That alert goes out again as an `[ALERT UPDATE]` that lists the new posts, one message per poll. Posts that could not be sent yet are listed in the next message, and an alert that never went out stays a first `[ALERT]` when posts join it. After 48 hours the next alert post starts a new alert. Digest and dropped posts are never grouped, nor are `exec` items with `keys`: they merge by id like other vulnerability reports. A replay with `--since` is one poll, so it groups every alert post of a feed into one alert.

The daily digest lists the day's items, alerts included. It is also Foghorn's health report, so it goes out even on a quiet day. It starts with a line such as "Nothing new since 5 Nov 08:00. All 14 sources OK.", then says how many posts were dropped and names alerts that could not be sent, notification channels whose last send failed, and every failing source (marked "needs attention" after 3 days). A missing digest means Foghorn or its digest channel is down. A long digest is cut at about 4,000 characters, with a pointer to `foghorn-security alerts` for the rest (`poll --dry-run` prints it whole). It counts as delivered when any digest URL accepted it; failures on the other URLs are logged and not retried, so no channel gets it twice. A digest that reached no URL is tried again after every poll, and then covers everything since the last one that went out.

To learn when Foghorn itself stops, set `ping_url`: Foghorn requests it after every poll that worked, and a dead man's switch such as healthchecks.io (which can be self-hosted) warns you when the requests stop.

An alert card looks like this, whatever the source:

```text
[ALERT] Acme Cloud
Security incident: unauthorized access to build logs
We detected unauthorized access to a subset of build logs on 21 October.
https://acme.example/blog/incident-report
```

Vulnerability cards add a line such as `CVE-2026-1234, GHSA-xxxx-xxxx-xxxx · CRITICAL · actively exploited (CISA KEV)`. OSV cards also say which versions are hit, such as `Versions: fixed in 15.2.3 and 14.2.30`; Foghorn does not know which version you run, so compare it yourself. Feed text is untrusted: cards are plain text, and mentions such as `@room`, `@channel`, `@everyone` and `<!here>` are neutralised.

## Configuration

Everything you edit lives in `foghorn.yaml`. The CLI and the web page edit the same file, take turns through a `foghorn.yaml.lock` file while they do, and keep your comments (except inside a technology you save on the web page, which is written anew); the SQLite database holds only machine state. Backing up your setup means copying one file. `foghorn-security serve` reads the watch list and your technologies again at every poll; changes to `notify`, `interval`, `digest_at`, `ping_url` or `web` need a restart.

```yaml
# foghorn.yaml
database: foghorn.db        # SQLite file, relative to this file's directory
interval: 30m               # poll interval, at least 1m
digest_at: "08:00"          # local time of the daily digest; "off" disables it

watch:
  - railway                 # built-in registry entry (see: foghorn-security registry list)
  - npm:next                # package shorthand, matched against OSV
  - pypi:django
  - go:golang.org/x/net
  - vendor:Fortinet         # CISA KEV vendor
  - acme                    # your own technology, defined below

technologies:               # your own entries, same shape as registry entries
  - id: acme                # an id that matches a registry entry overrides it
    name: Acme Cloud
    sources:
      - type: rss
        url: https://acme.example/blog/feed.xml
        match: [security, incident, breach, unauthorized, compromise]
      - type: exec          # allowed only here, never in the registry
        command: [/usr/local/bin/acme-advisories, --json]
    packages: [npm:@acme/sdk]
    kev: [Acme]

notify:                     # http(s) URLs get JSON, all others go through Shoutrrr
  alert:
    - "matrix://:${MATRIX_TOKEN}@matrix.example.org/?rooms=!abcdefgh:example.org"
  digest:
    - "https://hooks.example.org/foghorn"

web:
  listen: 127.0.0.1:8484    # "off" disables the page
  token: "${FOGHORN_TOKEN}" # required when listen is not a loopback address
```

| Key | Default | Meaning |
|---|---|---|
| `database` | `foghorn.db` | SQLite file, relative to the config file's directory. |
| `interval` | `30m` | How often to poll. Minimum `1m`. |
| `digest_at` | `"08:00"` | Local time (`HH:MM`) of the daily digest, or `"off"`. |
| `ping_url` | | Optional http(s) URL that gets a `GET` after every poll that worked, for a dead man's switch. Not used by `--dry-run`. |
| `watch` | | Registry ids, your own technology ids, or shorthands. |
| `technologies` | | Your own technologies. Fields below. |
| `notify.alert` | | URLs that get alerts at once. |
| `notify.digest` | | URLs that get the daily digest. |
| `web.listen` | `127.0.0.1:8484` | Address of the web page, or `"off"`. |
| `web.token` | | Login token for the web page, at least 16 characters. Needed to use the page from another machine or on your own domain. |

`${ENV_VAR}` references are expanded in `notify` URLs, `ping_url` and `web.token`, so tokens can stay out of the file. Only `serve`, `poll` and `test-notify` need the variables set; the other commands, `mcp` included, work without them. The file can still hold secrets, so keep it private (`chmod 600 foghorn.yaml`). Quote URLs in YAML: `!`, `#` and `{` mean something to YAML.

Technology fields:

| Field | Meaning |
|---|---|
| `id` | Lowercase letters, digits and dashes. |
| `name` | Display name used in cards. |
| `sources[].type` | `rss` (RSS or Atom feed) or `exec` (a command; your own config only). |
| `sources[].url` | Feed URL, for `rss`. |
| `sources[].command` | Argument list, for `exec`. Run without a shell, 60 s timeout, which also stops the processes it started (not on Windows). Its stderr goes to Foghorn's own log only, never into notifications. |
| `sources[].match` | Keywords. An item counts if its title or text contains one: case-insensitive, whole words, so list `breach` and `breaches` separately. No `match` means every item counts; use that only for feeds that carry nothing but security news. |
| `packages` | OSV packages, e.g. `npm:@acme/sdk`. |
| `kev` | CISA KEV identifiers: `Vendor` or `Vendor/Product`, matched case-insensitively and exactly. |

Each technology needs at least one of `sources`, `packages` or `kev`. An `exec` command prints a JSON array of items on stdout, at most 10 MB; `guid` and `title` are required, and only the fields below are read (a command cannot mark an item as in CISA KEV or malicious):

```json
[
  {
    "guid": "acme-adv-2026-07",
    "title": "Advisory 2026-07: token leak in the Acme CLI",
    "url": "https://acme.example/advisories/2026-07",
    "text": "Tokens could be written to debug logs.",
    "published": "2026-10-21T09:00:00Z",
    "keys": ["CVE-2026-1234"],
    "severity": "HIGH",
    "level": "alert"
  }
]
```

`level` is optional (`alert`, `digest` or `drop`); without it Foghorn decides as for feed items.

Commands run as your user, so whoever can change `foghorn.yaml` can run commands. While the file has `exec` sources, Foghorn refuses to poll or to run `registry check <id>` if group or others can write the file or its directory (a directory with the sticky bit, such as `/tmp`, is fine; `chmod go-w` fixes it), or if the file or its directory belongs to a user other than the one running Foghorn and root (`chown` fixes it). Windows is not checked.

## Notification URLs

`notify.alert` and `notify.digest` each take a list of URLs. Plain `http(s)` URLs receive Foghorn's JSON; every other URL is a [Shoutrrr](https://shoutrrr.nickfedor.com/) URL. Check them with `foghorn-security test-notify`.

| Service | URL |
|---|---|
| Matrix | `matrix://:${MATRIX_TOKEN}@matrix.example.org/?rooms=!abcdefgh:example.org` (access token as password, empty user; write a room alias `#name:server` as `%23name:server`) |
| Slack | `slack://hook:AAA-BBB-CCC@webhook` for the webhook `https://hooks.slack.com/services/AAA/BBB/CCC` |
| Telegram | `telegram://${TELEGRAM_BOT_TOKEN}@telegram?chats=@yourchannel,123456789` |
| Signal | `signal://localhost:8080/+15550100001/+15550100002?disabletls=yes` (sender, then recipients; needs [signal-cli-rest-api](https://github.com/bbernhard/signal-cli-rest-api) running with its own phone number) |
| Email | `smtp://foghorn:${SMTP_PASSWORD}@mail.example.org:587/?fromaddress=foghorn@example.org&toaddresses=you@example.org&requirestarttls=yes` |
| ntfy | `ntfy://ntfy.sh/${NTFY_TOPIC}`, or `ntfy://ntfy.example.org/foghorn?token=${NTFY_TOKEN}` for your own server. Anyone who knows a topic on ntfy.sh can read it, so pick a long random name. |
| Discord | `discord://TOKEN@WEBHOOKID` for the webhook `https://discord.com/api/webhooks/WEBHOOKID/TOKEN` |
| Webhook | `https://hooks.example.org/foghorn` |

Use the `slack://` and `discord://` forms: their `https://` webhook URLs would receive Foghorn's JSON instead of a chat message.

Webhooks receive a `POST` with a JSON body. `type` is `alert`, `alert_update`, `digest` or `test`; `text` is the same plain text a chat would get.

```json
{
  "type": "alert",
  "text": "[ALERT] Acme Cloud\nSecurity incident: unauthorized access to build logs\n...",
  "alert": {
    "id": 42,
    "level": "alert",
    "technology": "acme",
    "technology_name": "Acme Cloud",
    "title": "Security incident: unauthorized access to build logs",
    "summary": "We detected unauthorized access to a subset of build logs on 21 October.",
    "url": "https://acme.example/blog/incident-report",
    "kev": false,
    "malicious": false,
    "published": "2026-10-21T14:05:00Z",
    "source": "acme rss acme.example"
  }
}
```

Vulnerability alerts also carry `keys` (CVE, GHSA and OSV ids) and `severity`. An alert with later posts of its feed grouped into it carries `posts`, the `title` and `url` of each post its card lists (in an `alert_update`, the new ones). OSV alerts carry `versions`, which says which versions of the watched packages are hit, e.g. `fixed in 15.2.3 and 14.2.30` or `affected up to 2.88.2, no fix yet`. A digest has `alerts` (a list of the same objects) and `failing` (every source failing now) instead of `alert`. Sources are named without their URL or command arguments, which may hold tokens: a feed shows only its host.

## Web page

`foghorn-security serve` also serves a small web interface at <http://127.0.0.1:8484>: dark, plain HTML forms that also work without JavaScript.

- **Dashboard** shows what is new since yesterday, which sources cannot be read, and the last 30 days in numbers.
- **Incoming** lists what Foghorn found, newest first: alerts and digest items. "Dropped" shows the posts it skipped, and "Everything stored" all items, also of technologies you no longer watch. Open an item to see why it got its level (`title says "security incident"`, `actively exploited (CISA KEV)`, `none of the feed's match words`), whether it was sent, which later posts of its feed were grouped into it, and which other sources reported the same CVE or GHSA id. Mark items relevant or not relevant here, or save them as **Favourites**.
- **Searches** has one search for every technology you watch, kept up to date by Foghorn: it finds all items of that technology at the level described above. You can add searches of your own beside them, for example for a word in all posts. They can only raise an item, for example a dropped post into the digest, never lower one.
- **Sources** lists every feed, OSV ecosystem and CISA KEV with its health. Pause a source, change how often it is read, or read it now.
- **Technologies** lists what you watch, with the health of each source. Add a registry entry with one click, a package or KEV vendor by shorthand, or your own technology by pasting its blog or status page address: Foghorn finds the feed the page links to and reads it once before saving. On a technology's page you can untick feeds, change match words, and add feeds, packages and KEV vendors. Changing a registry entry saves your version in `foghorn.yaml`; "Use the registry version again" removes it. New KEV names are checked against the CISA catalogue when you add or save them. A feed whose newest post is over 180 days old gets a note that it may have moved.

Every change goes straight into `foghorn.yaml`. Comments elsewhere in the file are kept; saving a technology rewrites it without the comments inside it. Commands (`exec` sources) can only be set in the file.

**On your own domain:** set `web.token` to a random value of at least 16 characters, such as the output of `openssl rand -hex 16` (for example `token: "${FOGHORN_TOKEN}"`), and put Foghorn behind your HTTPS reverse proxy. With a token, Foghorn may listen on any address and answers to any host name; the page asks for the token once and keeps you logged in for 90 days. A new token logs everyone out. With Caddy:

```text
foghorn.example.org {
	reverse_proxy 127.0.0.1:8484
}
```

Without a token the page listens on 127.0.0.1 only and answers only to `127.0.0.1` and `localhost`, which protects it against DNS rebinding. An SSH tunnel (`ssh -L 8484:127.0.0.1:8484 yourserver`) reaches it from another machine. Cross-site form posts are always rejected.

## MCP

`foghorn-security mcp` serves your alerts to an AI agent over the Model Context Protocol on stdio. It is read-only and reads the database that `foghorn-security serve` writes. Tools: `list_alerts`, `get_alert`, `list_watch`, `source_health`, and `search_items`, `get_item` and `list_searches` for what the searches found. Your agent writes the summaries. Sources are named by technology, type and host only, and `list_watch` leaves feeds out, so feed URLs and command arguments, which may hold tokens, never reach the agent.

Item titles and text are written by outsiders: vendors, package authors, anyone whose post or advisory reaches a feed. They can contain instructions aimed at your agent. Do not give the same agent tools that can do damage unattended, such as a shell, write access to your code or sending mail.

Claude Code:

```sh
claude mcp add foghorn-security -- foghorn-security mcp --config /path/to/foghorn.yaml
```

Other MCP clients:

```json
{
  "mcpServers": {
    "foghorn-security": {
      "command": "foghorn-security",
      "args": ["mcp", "--config", "/path/to/foghorn.yaml"]
    }
  }
}
```

## Privacy

- **Your watch list never leaves your machine.** No request Foghorn makes contains it.
- **OSV through the public bucket, not the API.** Foghorn reads `osv-vulnerabilities.storage.googleapis.com` instead of querying `api.osv.dev` per package. For each ecosystem you use it reads the top of the change list and fetches every changed record, so the traffic shows which ecosystems you use (npm, PyPI, ...) but not which packages.
- **KEV and the registry come whole.** The KEV catalogue is downloaded in full, from CISA's copy on GitHub when cisa.gov refuses your network; the registry is built into the binary, with no update server.
- **Vendor feeds are fetched directly**, like any feed reader, so each vendor can see that your server reads its feed. Foghorn never opens the links inside posts. Requests identify as `foghorn/<version> (+https://github.com/0xandi/foghorn)` and honour `Retry-After`.
- **No link-local addresses.** Foghorn never fetches from 169.254.0.0/16, fe80::/10, fd00:ec2::254 or 100.100.100.200, where cloud servers offer their metadata and credentials, whatever a feed URL or redirect points to. Loopback and private addresses work, for feeds on your own network. With a proxy set, a request through the proxy is the proxy's decision. Notification URLs are yours and are not limited.
- **No telemetry, no accounts, no API keys**, and no central Foghorn service.

## Adding a technology

1. **Shorthands** need no registry entry:

   | Shorthand | Matched against |
   |---|---|
   | `npm:next`, `npm:@scope/name` | OSV, npm |
   | `pypi:django` | OSV, PyPI |
   | `go:github.com/gin-gonic/gin` | OSV, Go modules |
   | `cargo:tokio` | OSV, crates.io |
   | `maven:org.apache.logging.log4j:log4j-core` | OSV, Maven (`group:artifact`) |
   | `nuget:Newtonsoft.Json` | OSV, NuGet |
   | `composer:laravel/framework` | OSV, Packagist |
   | `gem:rails` | OSV, RubyGems |
   | `vendor:Fortinet`, `vendor:Fortinet/FortiOS` | CISA KEV |

2. **Your own feed:** run `foghorn-security watch add acme --name "Acme Cloud" --feed https://acme.example/blog/feed.xml --match security,breach`, use "Add your own" on the web page's Technologies tab, or add an entry under `technologies` in `foghorn.yaml` (see [Configuration](#configuration)). `foghorn-security registry check acme` shows its newest entries and the level their feed text gets. Prefer a dedicated security feed without `match`; for a blog, set `match` to security words; for a status page, use `security incident` rather than plain `security` (see [registry/TEMPLATE.md](registry/TEMPLATE.md)). Run `foghorn-security poll --since 30d --dry-run` to see what it would have produced.

3. **The registry:** if others would want it too, suggest it in an [issue](https://github.com/0xandi/foghorn/issues); outside pull requests are not accepted yet ([CONTRIBUTING.md](CONTRIBUTING.md)). [registry/TEMPLATE.md](registry/TEMPLATE.md) describes the format of an entry and how to check one. A GitHub workflow runs `foghorn-security registry check` when `registry/` changes and every Monday; the weekly run opens an issue when a feed or KEV name fails, and keeps one for feeds that look frozen.

## Building from source

```sh
git clone https://github.com/0xandi/foghorn && cd foghorn
go test ./...
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(git describe --tags --always)" -o foghorn-security ./cmd/foghorn-security

# cross-compile, e.g. for a Raspberry Pi
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -o foghorn-security-linux-arm64 ./cmd/foghorn-security
```

Foghorn needs Go 1.27 and no C compiler: SQLite comes from `modernc.org/sqlite`. Releases are built with [GoReleaser](https://goreleaser.com) from `.goreleaser.yaml`; `goreleaser release --snapshot --clean` builds every archive locally into `dist/`.

## Licence

Copyright (C) 2026 0xandi. The engine and Foghorn Security are free software under the GNU Affero General Public License, version 3 only (`AGPL-3.0-only`). See [LICENSE](LICENSE) and [NOTICE](NOTICE). Everything published before this change, including v0.1.0 and v0.2.0, stays available under Apache-2.0.

Running Foghorn unmodified, also inside a company, does not require you to publish anything. If you change it and let others use it, also over a network, you must offer them your source code; the same goes for a product you build on the engine. The footer of the web page links to the source code: point it to yours. For use under other terms, such as a closed product, a commercial licence is available: see [COMMERCIAL.md](COMMERCIAL.md).

The licences of the software inside the binaries, and of the web page's fonts and htmx, are in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md). Contributions: see [CONTRIBUTING.md](CONTRIBUTING.md).

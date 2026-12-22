# Adding a registry entry

A registry entry tells Foghorn where one technology announces its security problems. Entries live in `registry/entries/<id>.yaml`, one file per technology, and are built into the binary. Users watch an entry by its id (`watch: [acme]`).

## Format

```yaml
# registry/entries/acme.yaml (the file name must equal the id)
id: acme                  # lowercase letters, digits and dashes
name: Acme Cloud          # display name used in alert cards

sources:                  # feeds the vendor itself publishes; type rss only
  - type: rss             # RSS or Atom
    url: https://acme.example/security/feed.xml
    # no match: this feed carries nothing but security news, so every item counts

  - type: rss
    url: https://status.acme.example/history.rss
    match: [security incident, breach, breaches, unauthorized, compromise, compromised]
    # match: an item counts only if its title or text contains one of these
    # words (case-insensitive, whole words: "breach" does not match "breaches")

packages: [npm:@acme/cli, pypi:acme-sdk]  # OSV packages the vendor publishes (optional)
kev: [Acme]               # CISA KEV "Vendor" or "Vendor/Product" (optional)
```

Rules, checked when the registry loads:

- `id` equals the file name without `.yaml`.
- At least one of `sources`, `packages` or `kev`.
- Unknown fields are errors.
- Sources are `rss` only. **`exec` is not allowed in the registry**: a registry entry must never be able to run a command. `exec` sources work only in a user's own `foghorn.yaml`.

## Choosing sources

Use feeds the vendor publishes itself, over HTTPS. No news sites, aggregators or social media. In order of preference:

1. **A dedicated security feed, with no `match`.** A security advisories feed or a security category of the blog. Every item is a security item, so leave `match` out.
2. **A status page feed, with security words in `match`.** Atlassian Statuspage sites serve `https://<status host>/history.rss`. Status pages call every outage an incident and edit it with each update, and Foghorn levels an edited post again, so a word in any update pulls the whole incident in. Do not use `incident`, `outage`, `degraded` or a bare `security` here; use `security incident`, `breach`, `unauthorized`, `compromise`.
3. **A blog feed, with security words in `match`.** Blogs are mostly product news; `match` keeps only the security posts. `incident` is fine on a blog that rarely uses it otherwise.

Several sources are fine, for example a security feed and the blog. To find a feed, look for `<link rel="alternate" type="application/rss+xml">` (or `atom+xml`) in the page source, or try `/feed`, `/rss.xml`, `/atom.xml` and `/index.xml`.

Whatever passes `match` is reported, and so is a post that names a CVE id (`CVE-2026-12345`). Titles that say breach, breached, data breach, compromised, unauthorized access, unauthorised access, security incident or security disclosure become an `alert`; everything else that is reported goes to the daily digest.

## Finding KEV vendor strings

`kev` entries match the CISA Known Exploited Vulnerabilities catalogue exactly (ignoring case) on `vendorProject`, or on `vendorProject` and `product` when written as `Vendor/Product`. Copy the spelling from the catalogue:

```sh
curl -s https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json \
  | jq -r '.vulnerabilities[] | select(.vendorProject | test("fortinet"; "i")) | "\(.vendorProject)/\(.product)"' \
  | sort | uniq -c | sort -rn
```

Product names in KEV are inconsistent (Fortinet appears as `FortiOS`, `FortiOS and FortiProxy`, `Multiple Products`, ...), so prefer the vendor alone. Use `Vendor/Product` only for vendors with many unrelated products, and then list every spelling you find. If the vendor has never appeared in KEV, leave `kev` out: `registry check` fails on a name that matches no catalogue entry.

## Finding OSV package names

List packages the vendor publishes and its users install, such as an SDK, CLI or agent: a malicious release of one of those is a supply-chain risk for every user. Do not list libraries the vendor merely uses.

| Prefix | OSV ecosystem | Name as written | Example |
|---|---|---|---|
| `npm:` | npm | lowercase, with scope | `npm:@railway/cli` |
| `pypi:` | PyPI | any case, normalised | `pypi:django` |
| `go:` | Go | full module path | `go:github.com/acme/acme-go` |
| `cargo:` | crates.io | as on crates.io | `cargo:tokio` |
| `maven:` | Maven | `group:artifact` | `maven:org.apache.logging.log4j:log4j-core` |
| `nuget:` | NuGet | as on nuget.org, case-sensitive | `nuget:Newtonsoft.Json` |
| `composer:` | Packagist | `vendor/package` | `composer:laravel/framework` |
| `gem:` | RubyGems | as on rubygems.org | `gem:rails` |

To confirm a name, search it on <https://osv.dev/list> (pick the ecosystem) and compare with `affected[].package.name` in an existing advisory. A package with no advisories yet is fine: use the name exactly as its package registry shows it.

## Check an entry

The registry is built into the binary, so run the check from the source tree:

```sh
go run . registry check acme
```

It fetches each feed now and shows the newest items with the level their feed text gets. Check that:

- every feed loads without an error;
- every `kev` name matches at least one catalogue entry (the check prints how many);
- real security posts come out as `alert` or `digest`;
- product news and plain outages come out as `drop` (tighten `match` if they do not).

Outside pull requests are not accepted yet (see [CONTRIBUTING.md](../CONTRIBUTING.md)): suggest the entry in an [issue](https://github.com/0xandi/foghorn/issues), with the `registry check` output.

# Jobs: a small product on the Foghorn engine

An example, not a released program. It reads job boards, an employer's own page and a mailbox, and tells you about the jobs your searches find. It has its own binary, config file and database, and imports nothing but `kit/...`.

| File | What it holds |
|---|---|
| `flavour.go` | What a job is: words, facts (salary, apply by, place, remote), the role employer, card lines |
| `board.go` | A source of its own: the JSON API of a job board (`engine.Poller`) |
| `main.go` | The config file, the pollers, and `cli.App`, which brings the commands, web pages and MCP tools |
| `packs/developer.yaml` | A built-in pack of searches |
| `jobs_test.go` | The whole product against local servers |

To build your own product:

1. Describe your items in a `core.Flavour`. Every page, card and tool takes its words from it.
2. Embed `config.Settings` and `config.Sources` in your config struct. RSS, web pages and mail then need no code.
3. Write an `engine.Poller` for each API of your own.
4. Return them from `cli.App.Watch`. Leave the level func nil and the user's searches decide what is told and when.

Try it with this `jobs.yaml`, with real addresses in it:

```yaml
board: https://board.example/api/jobs
sources:
  - {type: rss, kind: job, name: Media board, url: https://media.example/feed}
  - {type: page, kind: internship, name: Harbour Radio, scope: organisation, url: https://radio.example/careers/}
  - type: mail
    kind: freelance
    name: Freelance mail
    url: imaps://mail.example/INBOX
    user: ${JOBS_MAIL_USER}
    password: ${JOBS_MAIL_PASSWORD}
    from: [alerts@freelance.example]
```

```sh
go run ./examples/jobs import developer --config jobs.yaml
go run ./examples/jobs poll --dry-run --since 7d --config jobs.yaml
go run ./examples/jobs serve --config jobs.yaml
```

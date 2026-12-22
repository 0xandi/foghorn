package config

// Template is the commented starter file written by Init.
var Template = `# Foghorn tells you when a technology you depend on has a security problem.
# Edit this file by hand, or with "foghorn watch add|remove" and the web page.
#
# Tip: write ${ENV_VAR} in notify URLs, ping_url and web.token to keep tokens
# out of this file. serve, poll and test-notify fill them in from the
# environment.

# What to watch: registry ids ("foghorn registry list"), ids of your
# own technologies below, or shorthands for packages and vendors.
watch:
  - railway
  - cloudflare
  - github
  - nodejs
  - postgresql
  # - npm:next          # a package; also pypi:, go:, cargo:, maven:, nuget:, composer:, gem:
  # - vendor:Fortinet   # a vendor in CISA's Known Exploited Vulnerabilities list

# Your own technologies, same shape as registry entries. Add their id to watch.
# technologies:
#   - id: acme
#     name: Acme Cloud
#     sources:
#       - type: rss
#         url: https://acme.example/blog/feed.xml
#         match: [security, incident, breach]

# Where to send news. "alert" goes out at once, "digest" once a day.
# http(s) URLs receive JSON; anything else is a Shoutrrr URL
# (https://shoutrrr.nickfedor.com).
notify:
  alert:
    # - matrix://:${MATRIX_TOKEN}@matrix.example.org/?rooms=!roomid:example.org
    # - slack://hook:${SLACK_WEBHOOK_TOKEN}@webhook
    # - telegram://${TELEGRAM_BOT_TOKEN}@telegram?chats=@yourchannel
    # - signal://localhost:8080/+15550001111/+15552223333?disabletls=yes   # signal-cli-rest-api
  digest:
    # - smtp://you:${SMTP_PASSWORD}@mail.example.org:587/?fromaddress=foghorn@example.org&toaddresses=you@example.org
    # - ntfy://ntfy.sh/${NTFY_TOPIC}   # anyone who knows the topic can read it: use a long random name
    # - https://hooks.example.org/foghorn

# When the daily digest goes out (local time, or "off"), and how often to poll.
digest_at: "08:00"
interval: 30m
# Optional dead man's switch: Foghorn requests this URL after every poll that
# worked, and a service such as healthchecks.io (also self-hosted) warns you
# when the requests stop.
# ping_url: https://hc-ping.com/${HEALTHCHECKS_UUID}

# The web page of "foghorn serve". Without a token it only listens on this
# machine. To use it from elsewhere, for example on your own domain behind an
# HTTPS reverse proxy, set a token of 16 or more characters: the page asks for
# it once. Set one too on a machine other users share. Use "off" to disable
# the page.
web:
  listen: 127.0.0.1:8484
  # token: ${FOGHORN_TOKEN}
`

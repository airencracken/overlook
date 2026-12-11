# Read Overlook from a terminal

Use the browser to arrange pages and configure widgets. The terminal views read
those same pages and share the running service's provider caches.

## Try it locally

With Overlook running on loopback, try these commands:

```sh
curl -fsS http://127.0.0.1:8086/
overlook once --list
curl -fsS -H 'Accept: application/json' http://127.0.0.1:8086/terminal/index
overlook once
overlook --once --page home --format text
overlook once --widget notes --format json
```

The last two commands use IDs from the initial dashboard. Your own pages and
widgets may have different IDs. When the admin turns on the shared household
page, it is the last page, with the ID `shared`. Use `overlook once --list` to find the IDs on
all your pages without waiting for any providers. Add `--format json` for a
`pages` array with a `widgets` array on each page. Each widget includes its
`id`, `title` and `kind`. Widget contents and settings stay out of the index.

`once` connects to the running service over HTTP. It uses
`http://127.0.0.1:8086` by default. Set `OVERLOOK_URL` or use `--url` for a
different instance. Remote URLs use HTTPS. A pipe or file gets plain text by
default, as do terminals with `NO_COLOR` set or `TERM=dumb`. Set
`--format ansi` to keep color in a pipe. `--width` sets the output width.
Request errors return a nonzero status and go to stderr.

## HTTP views

| Path | Result |
| --- | --- |
| `/` | First dashboard page for curl, wget, or HTTPie. Browsers get the web dashboard. |
| `/terminal` | First dashboard page and a list of available pages. |
| `/terminal/index` | Page and widget directory for this account. |
| `/terminal/pages/PAGE_ID` | One page and its widgets. |
| `/terminal/widgets/WIDGET_ID` | One widget and its data. |

Use `format=text`, `format=ansi`, or `format=json` on any of these paths.
An explicit format wins. Otherwise, send `Accept: application/json` for
scripts or `Accept: text/plain` to pipe clean output into a file. Terminal
clients default to ANSI. Send `Accept: text/html` to request the browser homepage from curl.
Other clients get text at the explicit terminal paths. Use `width=100`
to set the terminal width, from 20 to 240 columns. ANSI output uses the
dashboard’s saved palette and light or dark theme. The System theme uses the
dark variant. Cards follow the page’s saved column count and wide-widget
settings, with fewer columns on narrow terminals.

A JSON widget has `id`, `kind`, `title`, and structured `data`.
Provider failures can return an `error`. App health `data` has `checkedAt` and an `apps` list with `id`, `name`,
`url`, and `up`. A healthy app adds `responseMs` and `version` when published.
An app that is down adds a plain `reason`. Imvault `data` has `mode`
(`album` or `on-this-day`), `count`, `more`, `tiles`, and the Imvault `url` to
open. An album adds its `title`; On this day adds the `date`, `yearsAgo`, and
`off` when it is turned off in Imvault. `tiles` are Overlook addresses that
need your Overlook sign-in; text and ANSI output show only titles, counts, and
dates. Folkweave `data` has the `group` name, its `url`, and `posts`, each with
`url`, `kind` (`post` or `repost`), `author`, `username`, `createdAt`, `text`,
and counts of `photos`, `clips`, and `replies`, plus `edited`, `poll`, `event`
(`title`, `startsAt`), `photo` (`alt`, `width`, `height`, and an Overlook
`thumbnail` address), and `repostOf` when they apply. Songstead `data` has the
queue `total`, its `url`, and `items`, each with `position`, `title`, `artist`,
`service`, `serviceName`, `link`, `status` (`saved` or `revisit`), and
`statusName`. Witmoot `data` has the `conversations`, `replies`, and
`mentions` counts, `unreadUrl` and `mentionsUrl`, `threads` (each with
`title`, `board`, `unread`, and `url`), and `mentioned` (each with `title`,
`board`, `author`, `createdAt`, and `url`). Shared page widgets add `changed`,
with the name of the account that last edited it in `by` and the time in `at`.
The shared page is marked `"shared": true` in the `pages` index. A page response includes its
`id`, `title`, a `pages` index, and a `widgets` array. A page can still
return its other widgets when one provider is unavailable. Weather output
includes the forecast timestamp, any cached-data warning, and `sunrise` and
`sunset` when the provider supplies them. The times are `HH:MM` in the forecast
location for that day.

The terminal calendar displays the current month. Calendar and countdown
dates use UTC, and clocks configured as local use UTC for terminal requests.
Choose a named time zone for a clock that should display local time. Maps and
directions show the saved places in the terminal.

## Enroll a token or an SSH key

Sign in to a protected instance with a named account or the single-user
`owner` password. Open **Settings**, then **Terminal access**. Create a
token with a name you recognize, or paste an OpenSSH public key from a
`.pub` file. Enroll the key under your local Overlook username when
your account is linked to an OpenID Connect provider.

Copy the new token while the confirmation is open. It appears once.
Save the token and the SSH private key on your computer. The server
stores token digests and key fingerprints in `terminal-credentials.db`.
Revoke a token or key from the same page. A revoked SSH key disconnects
its active sessions.

If you used `OVERLOOK_TERMINAL_ACCESS_FILE` in the earlier implementation,
the first startup with that file imports its entries in one transaction.
Afterward, manage them in Settings and remove the old configuration entry.
The import runs once so the old file cannot restore a revoked credential.

Use HTTPS for remote token requests. A reverse proxy can terminate TLS
and connect to Overlook on loopback, as in the deployment guide.

Save the token at `$HOME/.config/overlook/token` with mode 0600. Use it in
curl's `Authorization: Bearer` header. This passes the header through stdin
so the token stays out of your command line.

```sh
printf 'Authorization: Bearer %s\n' "$(cat "$HOME/.config/overlook/token")" |
  curl -fsS -H @- 'https://overlook.example.org/terminal?format=ansi&width=100'
```

For the notes widget, replace the path with `/terminal/widgets/notes`. Use
`format=text` for plain output or `format=json` for scripts.

For the CLI, pass `--token-file` or set `OVERLOOK_TOKEN_FILE`.

```sh
overlook once --url https://overlook.example.org \
  --token-file "$HOME/.config/overlook/token" --widget notes --format json
```

## SSH

Set `OVERLOOK_SSH_ADDR`, for example `127.0.0.1:2222` for a local test.
For remote access, bind to the appropriate interface and allow the TCP port
through your firewall. The service keeps a host key in its data directory by
default. Set `OVERLOOK_SSH_HOST_KEY` to use a different private key file.

```sh
ssh -p 2222 alice@overlook.example.org
```

Use Tab and Shift+Tab to change pages. Use Up and Down or j and k to
select a widget. Page Down or Space advances a screen. Page Up or Backspace
goes back a screen. Home and End jump to the first and last screens.
The percentage shows how far you have scrolled. Use r to read the widget again
through the shared cache, c to toggle color, and q to quit. The session uses
the dashboard's saved Sage or Slate palette. A connection without a
terminal, such as `ssh -T`, prints one plain-text snapshot.

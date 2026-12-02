# Read Overlook from a terminal

Use the browser to arrange pages and configure widgets. The terminal views read
those same pages and share the running service's provider caches.

## Try it locally

With Overlook running on loopback, try these commands:

```sh
curl -fsS http://127.0.0.1:8086/
overlook once
overlook --once --page home --format text
overlook once --widget notes --format json
```

The last two commands use IDs from the initial dashboard. Your own pages and
widgets may have different IDs. Find them under `pages` and `widgets` in
`overlook once --format json`. Once you know a page ID, request that page to
find the IDs of its widgets. You can have multiple instances of the same kind.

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
| `/terminal/pages/PAGE_ID` | One page and its widgets. |
| `/terminal/widgets/WIDGET_ID` | One widget and its data. |

Use `format=text`, `format=ansi`, or `format=json` on any of these paths.
An explicit format overrides client detection. Terminal clients default to
ANSI. Send `Accept: text/html` to request the browser homepage from curl.
Other clients get text at the explicit terminal paths. Use `width=100`
to set terminal wrapping, from 20 to 240 columns.

A JSON widget has `id`, `kind`, `title`, and structured `data`.
Provider failures can return an `error`. A page response includes its
`id`, `title`, a `pages` index, and a `widgets` array. A page can still
return its other widgets when one provider is unavailable. Weather output
includes the forecast timestamp and any cached-data warning.

The terminal calendar displays the current month. Calendar and countdown
dates use UTC, and clocks configured as local use UTC for terminal requests.
Choose a named time zone for a clock that should display local time. Maps and
directions show the saved places in the terminal.

## Enroll a token or an SSH key

Set up a protected instance with a named account or the single-user
`owner` password. You can add keys or read-only tokens to those accounts.
For an account linked to an OpenID Connect provider, use the local
Overlook account name.

On the client, create a token and save it in a private file:

```sh
umask 077
mkdir -p "$HOME/.config/overlook"
overlook terminal-token > "$HOME/.config/overlook/token"
```

The command prints a digest to stderr. Give the server administrator the
digest and, for SSH, the contents of your OpenSSH public key file. The token
file and SSH private key stay on your computer.

Set `OVERLOOK_TERMINAL_ACCESS_FILE` on the server to a private JSON file
readable by the service account. Use mode `0600` or `0640`. Each username
must exist in Overlook. Omit either credential array if you only need one
interface. Replace the sample values with the digest and public key you
want to associate with that account.

```json
{
  "users": [
    {
      "username": "alice",
      "tokenHashes": ["paste the 64-character token digest here"],
      "sshKeys": ["paste one OpenSSH public key here"]
    }
  ]
}
```

Restart after editing the access file. To revoke a credential, remove it
and restart. Remove an account's entry from this file when removing the
account from Overlook. Tokens authorize read-only terminal views for the
associated account.

Use HTTPS for a remote token request. A reverse proxy can terminate TLS
and connect to Overlook on loopback, as in the deployment guide.

For curl, put the authorization header in a private configuration file:

```sh
read -r overlook_token < "$HOME/.config/overlook/token"
printf 'header = "Authorization: Bearer %s"\n' "$overlook_token" > "$HOME/.config/overlook/curl.conf"
unset overlook_token
curl -fsS --config "$HOME/.config/overlook/curl.conf" \
  'https://overlook.example.org/terminal/widgets/notes?format=text'
```

For the CLI, pass `--token-file` or set `OVERLOOK_TOKEN_FILE`:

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
select a widget, Page Up and Page Down to scroll, r to read the widget again
through the shared cache, c to toggle color, and q to quit. The session uses
the dashboard's saved Sage or Slate palette. A connection without a
terminal, such as `ssh -T`, prints one plain-text snapshot.

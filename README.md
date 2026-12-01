# Hearthstead

Hearthstead is a self-hosted start page from Comfyware. Give work, hobbies, and everyday links their own pages. Add widgets, choose a layout, and use the same dashboard from every browser that can reach your instance.

- **Pages and layout**. Add up to eight pages, choose one to four columns, and make individual widgets span two columns. Use Arrange to drag widgets or move them with Earlier and Later.
- **Widgets**. Save bookmarks, notes, and checklists. Add clocks for other time zones and headline lists from RSS or Atom feeds.
- **Search and appearance**. Choose DuckDuckGo, Google, Brave Search, Kagi, or your own HTTPS search address. Choose light, dark, or system appearance.
- **Backups**. Download your dashboard as JSON and restore it from Settings.

## Run locally

Build from source with Go 1.26.11 or later.

```sh
go build -o hearthstead ./cmd/hearthstead
./hearthstead
```

Open [Hearthstead on port 8086](http://127.0.0.1:8086) and set that address as your browser homepage. The binary includes the interface and stores one dashboard per instance in `./data/dashboard.json`. Web searches go to your chosen search provider on submit. The server fetches only the public RSS or Atom addresses you add, with a five-minute cache for successful requests. There are no analytics or external frontend assets.

## Configuration

| Environment variable | Default | Purpose |
| --- | --- | --- |
| `HEARTHSTEAD_ADDR` | `127.0.0.1:8086` | HTTP listen address. Also available as `-addr`. |
| `HEARTHSTEAD_DATA_DIR` | `./data` | Persistent data directory. Also available as `-data-dir`. |
| `HEARTHSTEAD_PASSWORD_FILE` | Unset | Path to a private file containing the `owner` password. Required for access beyond the host. |
| `HEARTHSTEAD_APPS` | Unset | Comfylib suite links, for example `[{"id":"tidings","url":"https://tidings.example.com"}]`. These are always listed in Apps when configured and seed Quick links on first run. |

To use Hearthstead from other devices, leave it listening on loopback and proxy it over HTTPS with the public Host header preserved. Configure `HEARTHSTEAD_PASSWORD_FILE` with a one-line password of at least 12 bytes and file permissions `0600`. Sign in as `owner`. All devices signing in as `owner` share the same dashboard.

## Development

```sh
go test -race ./...
go vet ./...
```

For the browser checks, build `bin/hearthstead` and install the pinned development dependencies under `scripts/browser`. The test starts a disposable local instance. Set `HEARTHSTEAD_CHROMIUM` to use an existing Chromium executable.

```sh
go build -o bin/hearthstead ./cmd/hearthstead
npm ci --prefix scripts/browser
npm exec --prefix scripts/browser -- playwright install chromium
node scripts/browser/test.mjs
```

Run the targeted mutation checks with the Comfylib mutation runner.

```sh
python3 "$(go list -m -f '{{.Dir}}' github.com/airencracken/comfylib)/tools/mutate.py" scripts/mutations.json
```

Licensed under the GNU Affero General Public License, version 3 or later.

# Overlook

Overlook is a self-hosted home page from Comfyware to check throughout the day. Give work, hobbies, and everyday links their own pages. Each user can choose a layout and use their dashboard from every browser that can reach the instance.

iGoogle inspired the personal widget page. [Glance](https://github.com/glanceapp/glance) is an inspiration for gathering feeds, weather, and other information you check throughout the day.

- **Pages and layout**. Add up to eight pages, choose one to four columns, and make individual widgets span two columns. Use Arrange to drag widgets or move them with Earlier and Later.
- **Widgets**. Save bookmarks, notes, and checklists. Add clocks with up to eight time zones and 12-hour or 24-hour time, month calendars, and countdowns alongside your connectors.
- **Search and appearance**. Choose DuckDuckGo, Google, Brave Search, Kagi, or your own HTTPS search address. Comfylib supplies the Sage and Slate color palettes, each with light, dark, and system appearance.
- **Backups**. Download your dashboard as JSON and restore it from Settings.

## Run locally

Build from source with Go 1.26.11 or later.

```sh
go build -o overlook ./cmd/overlook
./overlook
```

Open [Overlook on port 8086](http://127.0.0.1:8086) and set that address as your browser homepage. The binary includes the interface and saves dashboards under `./data`. Web searches go to your chosen provider on submit. Overlook uses no analytics.

## Connectors

Add the cards you want from **Add widget**.

| Card | What it does | When it contacts a service |
| --- | --- | --- |
| Comfyware apps | Launches your configured Tidings, Folkweave, Imvault, Witmoot, or Songstead instance. | The browser opens an instance when you choose its link. |
| RSS or Atom feed | Shows headlines from a public feed. Pick a subscription from a Tidings or other OPML export, or paste an address. | The server fetches the selected feed and caches it for five minutes. OPML is read in your browser. |
| Weather | Shows current conditions and a three-day forecast in Celsius or Fahrenheit. | The server sends the saved coordinates to Open-Meteo and caches forecasts for 15 minutes. The city or postal code search contacts Open-Meteo when you submit it. |
| Map | Keeps a place handy with an interactive OpenStreetMap preview. | The browser loads OpenStreetMap when you select **Show map** or follow the link. |
| Directions | Saves the start, destination, and travel mode for a regular trip. It supports walking, cycling, and driving through OpenStreetMap or Google Maps, with transit through Google Maps. | The browser sends the endpoints to the selected provider when you open directions. The provider calculates the route. |

Map and Directions can use the same place search as Weather. You can enter coordinates directly for an exact location. The bundled [Open-Meteo public API](https://open-meteo.com/en/terms) is available for noncommercial use.

## Configuration

| Environment variable | Default | Purpose |
| --- | --- | --- |
| `OVERLOOK_ADDR` | `127.0.0.1:8086` | HTTP listen address. Also available as `-addr`. |
| `OVERLOOK_DATA_DIR` | `./data` | Persistent data directory. Also available as `-data-dir`. |
| `OVERLOOK_USERS_FILE` | Unset | Path to a private file of named accounts, one `username:bcrypt-hash` per line. |
| `OVERLOOK_PASSWORD_FILE` | Unset | Path to a private one-line password for the single `owner` account when named accounts are disabled. |
| `OVERLOOK_APPS` | Unset | Comfylib suite links, for example `[{"id":"tidings","url":"https://tidings.example.com"}]`. These are always listed in Apps when configured and seed Quick links on first run. |

To use Overlook from other devices, leave it listening on loopback and proxy it over HTTPS with the public Host header preserved. Configure named accounts or a single `owner` password before exposing it.

### Named accounts

On first setup, create a private accounts file. `user-hash` prompts for each password with terminal echo disabled and prints one line for the file.

```sh
umask 077
./overlook user-hash owner > users.txt
./overlook user-hash sam >> users.txt
OVERLOOK_USERS_FILE=./users.txt ./overlook
```

Usernames begin with a lowercase letter and can include lowercase letters, digits, hyphens, and underscores. Choose a password of at least 12 characters and at most 72 bytes. Add or remove lines to manage accounts, then restart. Users sign in again after a restart.

Each user has separate pages, preferences, widgets, and JSON backups. The `owner` account uses `data/dashboard.json`, including the existing dashboard if you are adding named accounts to an instance. Other dashboards live under `data/users/<username>/dashboard.json`. With `OVERLOOK_USERS_FILE` set, the accounts file controls access.

The prototype was called Hearthstead. Overlook opens its existing dashboard data and JSON backups. The old `HEARTHSTEAD_` environment variables are accepted when the matching `OVERLOOK_` setting is empty.

## Development

```sh
go test -race ./...
go vet ./...
```

For the browser checks, build `bin/overlook` and install the pinned development dependencies under `scripts/browser`. The test starts a disposable local instance. Set `OVERLOOK_CHROMIUM` to use an existing Chromium executable.

```sh
go build -o bin/overlook ./cmd/overlook
npm ci --prefix scripts/browser
npm exec --prefix scripts/browser -- playwright install chromium
node scripts/browser/test.mjs
```

Run the targeted mutation checks with the Comfylib mutation runner.

```sh
python3 "$(go list -m -f '{{.Dir}}' github.com/airencracken/comfylib)/tools/mutate.py" scripts/mutations.json
```

Licensed under the GNU Affero General Public License, version 3 or later.

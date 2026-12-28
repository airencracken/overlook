# Overlook

<img src="internal/dashboard/static/lookout.webp" alt="Overlook’s fire lookout tower" width="144" height="144" align="right">

Overlook is a self-hosted home page from Comfyware to check throughout the day. Give work, hobbies, and everyday links their own pages. Each user can choose a layout and use their dashboard from every browser that can reach the instance.


<br clear="right">

[Comfyware](https://comfyware.org/) · [Project page](https://comfyware.org/overlook/) · [Help and bugs](https://github.com/airencracken/overlook/issues) · [Sponsor on Ko-fi](https://ko-fi.com/airencracken)

Current release **[0.11.0](https://github.com/airencracken/overlook/releases/tag/v0.11.0)** · [Release notes](docs/release-notes.md)

iGoogle inspired the personal widget page. [Glance](https://github.com/glanceapp/glance) is an inspiration for gathering feeds, weather, and other information you check throughout the day.

- **Pages and layout**. Add up to eight pages and choose one to four columns. Widgets stack in columns so short ones leave no blank space, and any widget can span two columns. Choose Arrange to drag widgets, move them with Earlier and Later, or make them Wide, then save the whole arrangement at once or cancel it. On a touch screen, drag a widget by its grip.
- **A shared household page**. With named accounts, the admin can turn on one page that everyone signed in sees and edits, like a fridge door for the shopping list and this week’s plans.
- **Widgets**. Save bookmarks, notes, and checklists. Add clocks with up to eight time zones and 12-hour or 24-hour time, month calendars, and countdowns alongside your connectors.
- **Search and appearance**. Choose DuckDuckGo, Google, Brave Search, Bing, Kagi, Startpage, your SearXNG instance, or a custom HTTPS search address. Comfylib supplies the search choices and the Sage and Slate color palettes, each with light, dark, and system appearance.
- **Backups**. Download your dashboard as JSON and restore it from Settings.

## Install

Use the [hosting guide](docs/deployment.md) for Linux archives, Gentoo packages, OpenRC, and systemd.

## Today

Once sign-in is on, Overlook opens on **Today**: what people sent or said to you, replies waiting in Witmoot, events today and tomorrow, open tasks, unread Tidings stories, the first Weather widget's forecast, photos from this day in earlier years, new posts from your Folkweave group, and songs in your queue. A section with nothing in it is left out. Finish a checklist item from Today and it is done on its own page too. Your pages stay beside it as tabs.

**For you** lists what people in your household sent or said to you, newest first: stories sent in Tidings with their notes, replies in Folkweave, songs and comments in Songstead, and mentions in Witmoot. Each links to the exact place. Reading Today marks nothing as seen anywhere. An item leaves once you have dealt with it in its app:

- a story once you open or dismiss it;
- a Folkweave reply once you mark Replies as seen or reply after it;
- a song once you give it a listening status or comment on it;
- a comment on a song once you comment after it, or after a week, since Songstead does not record which comments you have read;
- a mention once you have read it in Witmoot.

Apart from mentions, anything older than two weeks leaves too, and waits only in its app. A story listed here is not repeated under unread stories, nor a conversation where the mention is all that is unread. This needs app releases that offer the list; older ones are left out. A Tidings or Songstead connection made before then was approved for less, so Today asks you to connect again; that covers [searching](#search-your-apps) too.

Today brings itself up to date when you come back to it after a minute, and every five minutes while it is open. Stories and posts that arrived since your last visit say **New**. A visit ends after half an hour away. Overlook keeps only two times for this, when each account last opened Today and when the visit before that ended.

Without sign-in, Overlook opens on your first page as before, because no app can connect.

## Search your apps

Search once and see what matches in every app you connected: photos and albums in Imvault, conversations in Witmoot, posts in Folkweave, songs and comments in Songstead, and stories in Tidings. It also looks on your own dashboard and the shared page. Choose **Your apps** in the search box, or open `/search`, which works without JavaScript and can be bookmarked. Web search stays the default.

Overlook asks each app with your own key, and each app answers with what its own search page would show you. You get up to five matches from each, linked to the exact place, and a link to all results in that app. Witmoot also looks through what posts say, but shows only the conversation. An app gets three seconds. The others show without waiting for it, and one that fails gets a single line.

On your dashboard, it looks at the dates in Upcoming dates widgets and the calendars they show, countdowns, checklists and task lists, so “mum birthday” finds the birthday. A repeating date shows the next time it comes round. Calendars are searched two years ahead, further than the widget lists. A date that has passed is not found, nor is a calendar that no widget shows. If a calendar does not answer, Overlook names it and shows the rest. Each match links to its page.

This needs app releases that can be searched. For an older one, Overlook links to that app’s own search page. Connections to Tidings, Songstead, Witmoot and Imvault made before then were approved for less, so Overlook asks you to connect those again.

Nothing is sent while you type. Overlook never logs or keeps what you search for, and neither do the apps. The words are in the page’s address, so they stay in your browser’s history, and a reverse proxy in front of Overlook or an app may write them to its access log. To avoid that, leave the query string out of the proxy’s log format; in nginx, log `$uri` instead of `$request`.

## Sunday paper

A front page of what your household shared with each other last week: photos, posts, songs, conversations, stories people sent, and the week ahead. Choose **Sunday paper** on Today, or open `/paper`.

A paper covers Sunday to Saturday where you are and is out on Sunday. **The week before** opens older ones, as far back as a year, and `/paper?date=2026-08-09` opens the one that was out that day. It prints on ordinary paper and works on a phone.

Your paper is yours. Overlook reads each app with your own key, so it has only what you can open there, and another member gets a different one. The week ahead comes from the agendas on your own pages and from events people posted in Folkweave. Witmoot conversations show who wrote, not what they said. Tidings adds only stories sent to you or by you.

The main story is an album with three or more photos from the week, or else a post with a photo, a photo, a post, or a story. What people liked or answered plays no part.

**This week in** an earlier year ends the paper when there is something to put there: a photo and one or two posts, songs or stories from the same dates in the latest of the past five years that has any. Photos go by the date from the camera, and Imvault leaves out any whose camera details are hidden. Everything else goes by when it was shared. The rest of the page never waits for it, and if an app does not answer in time, that section is simply missing.

Overlook puts the paper together when you open it. It keeps no copy, marks nothing as read in any app, and records nothing about who opened it. An app gets three seconds; one that fails gets a single line at the end. This needs app releases with a weekly list. Connections to Tidings, Songstead, Witmoot and Imvault made before then were approved for less, so Overlook asks you to connect those again. If you already did that for search or Today with the same release, there is nothing more to do.

## Day view

Open **Day view** or press **Alt+Shift+D** from any dashboard page.
**My day** shows checklists, connected task lists, upcoming calendar
events and countdowns across pages. Each agenda keeps its own time zone.
Check an item off here, or expand **Completed** to bring it back. Connected
task exports are read-only. Select the page and widget name under an item
to jump straight to it.

**Quick add** can paste a whole checklist (one item per line), append
to a note or save a bookmark. Choose the destination first. Shared
destinations are labeled and show a warning before you add anything.

**Browse** brings together notes, bookmarks and widgets. **Catch up**
loads headlines, feeds, Tidings shelves and Imvault photos from your
configured widgets. The Day view search box filters across pages locally,
including stories and photos once loaded. Close and reopen to refresh.
If the apps are configured, **Link radar** and **Photo moments** under
the main search bar open those features in Tidings and Imvault.

## Family book

With sign-in on, **Family book** makes a book of one year at home. Somebody
starts it with a title and a year. Then everyone downloads their own export
from Imvault, Folkweave, Witmoot or Songstead and adds the file. Overlook
groups it by occasion, using events, albums and when photos were taken, and
puts what people wrote and the songs they shared beside the photos.

Read it in Overlook, print it from the browser to get a PDF, or download a
folder that opens in any browser without Overlook or the internet.

- Overlook keeps only what that member made and shared with everyone in that
  year. Private photos, deleted things, owners' conversations, songs for one
  person, and other people's things are not stored.
- Everyone who signs in to this Overlook can read the book. You can leave out
  or remove what you added; whoever started the book can do that for anything.
- Photos in the book carry no location. Web addresses are shortened to the
  site's name, because a share link's address is its key.
- Overlook cannot check that an export is really from the person it names, so
  the page shows who added each one.
- A long occasion shows up to 17 photos, those with a caption first.
- The book lives in `family-book` under the data directory. An export may be
  up to 20 GiB. A reverse proxy may allow less; in nginx, raise
  `client_max_body_size` for `/book/add`.
- Photos must be JPEG, PNG or GIF.

`overlook book --out FOLDER EXPORT...` makes the same folder from a terminal,
without a server. See `overlook book --help`.

## Pages for different places

In **Page settings**, set a location and time zone for a trip or another city.
Place search can fill in the time zone when the provider supplies one. You can
also enter coordinates and an IANA time zone yourself.

Weather and map widgets can follow the page location. A route can use it as
the destination while keeping its own starting point. Clocks and upcoming
dates can inherit the page time zone or use a widget-specific zone. The
calendar and countdown use the page’s date. The same defaults apply in
terminal views.

## A shared household page

When Overlook has named accounts, the admin can add one page that everyone
signed in shares. Open **Settings**, check **Show a shared page to everyone
signed in**, and give the page a name. It appears as the last tab, marked
**Shared**, and in curl, `overlook once`, and SSH under the page ID `shared`.

Everyone signed in can add, edit, remove, and arrange the shared widgets and
change the page’s columns, location, and time zone. Only the admin can rename
the page or turn it off. Turning it off hides the page and keeps its widgets
for when you turn it back on. The admin is the account named by
`OVERLOOK_ADMIN_USER`, or the account with the `owner` key.

The shared page offers widgets that keep their own content or use settings
for the whole installation: notes, checklists, quick links, clocks, the
calendar, countdowns, upcoming dates, timers, weather, maps, directions,
photos, feeds, headlines, and Comfyware apps. Weather uses each viewer’s own
provider choice. The Tidings reading shelf, Imvault photos, Folkweave timeline,
Songstead queue, Witmoot unread, task lists, and calendar connections depend on one person’s token or access, so they stay on
personal pages. A shared Upcoming dates widget holds the dates you type into it.

Each widget saves on its own, so two people can edit different widgets at the
same time. If someone else saved the same widget after you opened it, Overlook
keeps their change and asks you to try again on the refreshed page. A small
line under each card shows who changed it last and when. An open page checks
for other people’s changes every minute.

The admin can download and restore the shared page from Settings. Personal
backups do not include it. The shared page lives in `settings.db`, so a
server backup of the data directory keeps it. Removing an account keeps the
shared page and that person’s edits, shown as changed by a former member.
**Download page template** works on the shared page too. The single-password
setup and the loopback setup without sign-in have one account, so they do not
offer a shared page.

## Run locally

Build from source with Go 1.26.12 or later on Go 1.26, or Go 1.27.5 or later on Go 1.27. Earlier patch releases have standard library vulnerabilities.

```sh
go build -o overlook ./cmd/overlook
./overlook
```

Open [Overlook on port 8086](http://127.0.0.1:8086) and set that address as your browser homepage. The binary includes the interface and saves dashboards under `./data`. Web searches go to your chosen provider on submit. Overlook uses no analytics.

You can share a dashboard layout from **Settings → Download page template**. A template carries the column count, widget types, order, and widths. **Import page template** adds a fresh page. Edit the empty weather, feed, and other connector widgets to connect your own data.

## Use Overlook from a terminal

Run `overlook once` to print your first dashboard page from the local service.
Use `--page` or `--widget` with a saved instance ID and `--format json` for scripts.
The same views work over HTTP. You can also enable SSH for an interactive dashboard.
See the [terminal guide](docs/terminal.md) for curl, account enrollment, and Wish.

## Connectors

Open **Add widget** to browse previews and choose a card to configure.

**Upcoming dates** keeps up to 20 manually entered events in a time zone you choose. Mark a birthday or anniversary to repeat yearly. February 29 dates appear in leap years.

Sign in and open **Settings → Calendar connections** to connect up to eight read-only calendars. Then edit an **Upcoming dates** widget and check the calendars you want to see together.

- In Google Calendar, copy the **Secret address in iCal format** under the calendar’s **Integrate calendar** section. Treat this URL like a password. [Google Calendar help](https://support.google.com/calendar/answer/37648)
- For an Apple iCloud calendar you already share publicly, copy its **Public Calendar** link. Private iCloud calendars require an authenticated integration. [Apple iCloud calendar sharing](https://support.apple.com/en-ca/guide/icloud/mm6b1a9479/1.0/icloud/1.0)
- Other providers can use a public-network HTTPS iCalendar feed or a `webcal://` subscription address. Overlook opens `webcal://` links over HTTPS.

Upcoming dates shows up to 40 entries, including calendar starts from the next 90 days. It supports all-day dates, timed events, and daily through yearly recurrences with single-event changes and cancellations. It uses known time zone IDs and shows a message if any events could not be included. Web, SSH, curl, and the CLI use the same server-side cache, which keeps a feed for up to five minutes.

Calendar URLs live in `settings.db` in Overlook’s private data directory. Dashboard JSON backups contain the calendar selections, so copy the private SQLite database as part of a server migration to retain the connections.

**Timer** runs for 1 to 1,440 minutes. Start, reset, or restart it from the card. The timer keeps its deadline across reloads and shows its remaining time in the terminal.

| Card | What it does | When it contacts a service |
| --- | --- | --- |
| Comfyware apps | Launches your configured Tidings, Folkweave, Imvault, Witmoot, or Songstead instance. | The browser opens an instance when you choose its link. |
| App health | Shows whether each of your apps is up, its response time, and its version when the app publishes one. A down app shows a plain reason. | The server requests `/healthz` at each configured app’s origin with a 3-second timeout. One result is shared by every account for 60 seconds. |
| RSS or Atom feed | Shows headlines from a public feed. Pick a subscription from a Tidings or other OPML export, or paste an address. | The server fetches the selected feed and caches it for five minutes. OPML is read in your browser. |
| Headlines | Shows up to 12 stories from up to six public feeds. It takes a headline from each source in turn and shows each story URL once. Paste feed URLs or pick them from a Tidings OPML export. | The server uses the same cache as the single-feed card. If a feed is unavailable, other sources still display. |
| Tidings reading shelf | Shows the Unread or Saved shelf from your Tidings account. Open a story directly and return to that shelf from Tidings. | Overlook requests the shelf using a read-only token and caches it for 30 seconds per connection and shelf. |
| Imvault photos | Shows **On this day** from your Imvault gallery or the cover of one of your albums, drawn as the same collage Imvault uses. Choose the card to open the album or gallery in Imvault. | The server reads your Imvault with your read-only key, caches the cover for a minute and each thumbnail for ten minutes per key, and serves thumbnails to your browser from Overlook. |
| Folkweave timeline | Shows the newest posts in your Folkweave group: who posted, a line of text, an event, the first photo, and counts of photos, clips, replies, and polls. Choose a post to open it in Folkweave. | The server reads `/api/v1/timeline` with your read-only key, caches the posts for a minute and each photo for ten minutes per key, and serves photos to your browser from Overlook. |
| Songstead queue | Shows the start of your Songstead listening queue, with each song’s artist, service, and whether you saved it to listen later or again. | The server reads `/api/v1/queue` with your read-only key and caches it for a minute per key. Song links open the music service in your browser. |
| Witmoot unread | Shows how many unread replies and mentions wait for you in Witmoot, the conversations with unread replies, and who mentioned you where. Choose one to open it in Witmoot. Witmoot never sends what posts say, so neither does the card. | The server reads `/api/v1/unread` with your read-only key and caches the first page for a minute per key. |
| Photo | Shows an image from a direct HTTPS address, such as an Imvault thumbnail. Optionally link it to the original photo or an album. | The browser contacts the image host when you choose **Show photo** or enable automatic loading. Use an image the browser can open directly. |
| Weather | Shows current conditions and a three-day forecast in Celsius or Fahrenheit, with local sunrise and sunset when available. | The server sends the saved coordinates to your weather provider and caches forecasts for 15 minutes. Place search contacts its own provider when you submit a city or postal code. |
| Map | Keeps a place handy with an interactive OpenStreetMap preview or a link to Google Maps or a custom map. | The browser loads the chosen provider when you select **Show map** or follow the link. |
| Directions | Saves the start, destination, and travel mode for a regular trip. Choose OpenStreetMap, Google Maps, or a custom directions URL. | The browser sends the endpoints to the selected provider when you open directions. The provider calculates the route. |

App health contacts only the origins in **Your apps**, never an address from a dashboard. It follows a redirect only within the same origin, up to three times, and reads at most a short reply. An app is up when `/healthz` answers HTTP 200 with `ok`. Overlook shows a version when the health response carries a `Comfyware-Version` header. Current Comfyware releases do not send one yet. Overlook keeps only the latest result in memory and stores nothing. It logs a warning when an app stops answering and a note when it recovers, with the app name and reason.

Each user can change or turn off these providers in **Settings → Connector providers**. Existing locations and routes stay saved. A directions widget can follow your default provider or pick OpenStreetMap or Google Maps for that trip. You can enter coordinates directly even when place search is off. The default [Open-Meteo public API](https://open-meteo.com/en/terms) is available for noncommercial use.

Add one Weather widget per place to see several forecasts on the same page. Each card has its own location and temperature units.

When your apps include Imvault or Tidings, use **Search in** to open a search in your Imvault gallery or look up stories in Tidings. The shortcuts below the search box open Imvault albums and saved Tidings stories. These links open the configured app in your browser using your session there. Sign in to that app before searching.

### Connect your apps

Open **Settings → Your apps**. Overlook sign-in must be on: set `OVERLOOK_PASSWORD_FILE` for one person or `OVERLOOK_USERS_FILE` for a household.

1. The Overlook admin adds each app once by its address, such as `https://news.example.org`. Overlook asks the address which app it is. Nothing needs a restart. Apps in `OVERLOOK_APPS` are already listed, and only the server's settings can change those.
2. Press **Connect**. The app opens, asks you to sign in if you are not, and says what Overlook will be able to see. Enter your password for that app and choose **Allow**.
3. You are back on Today with that app's section on it.

Each person connects their own account, and nobody else sees it. Overlook receives a key that can only read, checks that it can do nothing more, keeps it in `settings.db`, and never shows it. Press **Disconnect** to end it in both places, or revoke it in the app. Changing or removing an app's address disconnects everyone from that app, so a key is never sent to another server.

Connecting needs HTTPS, for the app and for the address you open Overlook at. HTTP works only for a loopback address, such as `http://127.0.0.1:8085`, opened on that same machine, unless you allow [plain HTTP on a home network](#plain-http-on-a-home-network). The app must be new enough to offer connections. For older releases, use a key as described below.

### Connect Tidings with a token file

1. In Tidings, open **Account → Reading preferences → Connect your reading shelf to Overlook** and create a reading token.
2. Include your Tidings instance in `OVERLOOK_APPS`, for example `[{"id":"tidings","url":"https://tidings.example.org"}]`. An HTTP loopback IP is also supported for a same-machine connection.
3. Copy **Connector account key** from **Settings → Connector providers** in Overlook. This key stays the same if you rename the account. Set `OVERLOOK_TIDINGS_FILE` to a private JSON file readable by the Overlook service. Use mode `0600` for the service owner or `0640` for its dedicated group. Enter the key as `user` and paste the token from Tidings.

   ```json
   [{"user":"alex","token":"tds_REPLACE_WITH_YOUR_READING_TOKEN"}]
   ```

4. Restart Overlook and sign in to the configured account. In **Add widget**, choose **Tidings reading shelf**, then **Unread** or **Saved**. Add two cards to see both shelves. The card also works in terminal views. Story links use your browser’s normal Tidings sign-in.

Keep the connection file private. Dashboard backups contain only widget settings. To disconnect, revoke the token in Tidings. Overlook’s cached shelf expires within 30 seconds.

### Show your Imvault photos with a key

1. Include your Imvault instance in `OVERLOOK_APPS`, for example `[{"id":"imvault","url":"https://photos.example.org"}]`. Use HTTPS, or an HTTP loopback IP for a same-machine connection; with any other address Overlook logs a warning and leaves the widget off, because the address would carry keys in the clear. Overlook sign-in must be configured.
2. In Imvault, open **API keys** and create a key with only the **Read** permission.
3. In Overlook, open **Settings → Your apps**, choose **Use a key instead** beside Imvault, and paste the key. Overlook asks Imvault what the key may do and refuses a key that can also upload or change your photos, or one from an Imvault too old to say. A key kept on a server should not be able to add, change, or delete anything if that server is ever broken into.
4. In **Add widget**, choose **Imvault photos**, then **On this day** or **Album**. For an album, paste its address from Imvault or the part after `/a/`. Only your own albums appear.

Each account connects its own key, and nobody else can see your photos through Overlook, even with the same widget. Overlook contacts only the Imvault address in **Your apps**, sends the key in a header and never in a link, does not follow redirects, and fetches thumbnails only from Imvault’s thumbnail route, whatever a reply names. It re-encodes each thumbnail, at most 2 MiB and 2048 pixels on a side, so your browser receives only plain JPEG or PNG pixels without camera details. Terminal views show the album title, photo count, and dates. The key is kept in `settings.db` in the data directory, outside dashboard exports, and is never shown again or logged. To disconnect, choose **Disconnect Imvault** or revoke the key in Imvault.

### Show your Folkweave timeline, Songstead queue, and Witmoot unread with a key

These cards work like Imvault photos: each account connects its own key, which Overlook keeps only if it can do nothing but read.

1. Include the app in `OVERLOOK_APPS`, for example `{"id":"folkweave","url":"https://people.example.org"}`, `{"id":"songstead","url":"https://music.example.org"}`, or `{"id":"witmoot","url":"https://forum.example.org"}`. Use HTTPS, or an HTTP loopback IP for a same-machine connection; with any other address Overlook logs a warning and leaves that card off. Folkweave answers only on the address in its `FOLKWEAVE_BASE_URL`, so list Folkweave by that address rather than a loopback IP. Overlook sign-in must be configured.
2. In Folkweave, open **Account → API keys**; in Songstead, open **Your settings → API keys**; in Witmoot, open **Your account → API keys**. Create a key with only the **Read** permission.
3. In Overlook, open **Settings → Your apps**, choose **Use a key instead** beside the app, and paste the key. Folkweave reports what a key may do at `/api/v1/me`, and Overlook refuses a key with any permission besides Read. Songstead has no such route yet, so Overlook reads one queue item with the key and refuses it when Songstead does (401 for an unknown or revoked key, 403 for one without Read). Songstead offers only the Read permission today; once it reports permissions at `/api/v1/me`, Overlook checks them the same way it does for Folkweave. Witmoot works like Songstead: Overlook reads the first page of unread replies with the key, and Witmoot gives every key only Read. A Witmoot in Personal mode lets only its owners read, so Overlook says so instead of connecting.
4. In **Add widget**, choose **Folkweave timeline** (1 to 20 posts), **Songstead queue** (1 to 20 songs), or **Witmoot unread** (1 to 20 conversations and mentions).

Overlook contacts only the address in **Your apps**, without a proxy, sends the key in a header, does not follow redirects, and reads at most 256 KiB per reply. Links are built from that address, whatever a reply names. Folkweave photos come only from its `/photos/ID?width=320` route and are re-encoded like Imvault thumbnails. Witmoot links keep only the conversation, page, and post numbers from a reply. A song, conversation, mention, or photo that Overlook cannot use, such as one with a link that is not a web address, is left out and the rest of the card still shows; titles and names are shown on one line, without control characters, and cut to fit. A card says when the key was revoked, when it can no longer read, when a Witmoot is in Personal mode, when the app cannot be reached, and when the app is too old to offer the card. Terminal views show the same posts and songs as text. Keys are kept in `settings.db`, outside dashboard exports, and are never shown again or logged. To disconnect, choose **Disconnect** in the connection settings or revoke the key in the app.

Custom map URLs use `{latitude}` and `{longitude}`. Custom directions URLs use `{origin}` and `{destination}` as `latitude,longitude` pairs, plus an optional `{mode}`. Overlook URL-encodes the values and opens the link in the browser.

## Configuration

| Environment variable | Default | Purpose |
| --- | --- | --- |
| `OVERLOOK_ADDR` | `127.0.0.1:8086` | HTTP listen address. Also available as `-addr`. |
| `OVERLOOK_DATA_DIR` | `./data` | Persistent data directory. Also available as `-data-dir`. |
| `OVERLOOK_USERS_FILE` | Unset | Path to a private file of named accounts, one `username:bcrypt-hash` per line. |
| `OVERLOOK_PASSWORD_FILE` | Unset | Path to a private one-line password for the single `owner` account when named accounts are disabled. |
| `OVERLOOK_ADMIN_USER` | Account with the `owner` key | Named account that manages invitations and registration settings. Set this when the users file has no `owner` key. |
| `OVERLOOK_TRUSTED_PROXIES` | none | Reverse proxy IPs or CIDRs, comma-separated, whose `X-Forwarded-For` names the visitor for the sign-in, registration, and request-to-join limits, for example `127.0.0.1/32,::1/128`. Unset, Overlook believes no forwarding header and uses the connecting address, so every visitor behind a proxy shares one budget. An invalid value stops startup. |
| `OVERLOOK_BASE_URL` | Unset | Public HTTPS origin for shareable invitations and optional Community sign-in. HTTP loopback origins work for local use. |
| `OVERLOOK_HOME_HTTP` | `false` | `true` allows plain HTTP at private IP addresses, and a list such as `nas.local,100.64.0.0/10` at those too, for signing in and for app connections. Nothing is encrypted. See [plain HTTP on a home network](#plain-http-on-a-home-network). |
| `OVERLOOK_APPS` | Unset | Comfylib suite links, for example `[{"id":"tidings","url":"https://tidings.example.com"}]`. These are always listed in Apps when configured and seed Quick links on first run. The admin can add others in **Settings → Your apps**. |
| `OVERLOOK_PROVIDERS_FILE` | Unset | Private JSON file with additional weather or place search providers. |
| `OVERLOOK_TASK_SOURCES_FILE` | Unset | Private JSON file with Taskwarrior or todo.txt exports and their allowed accounts. |
| `OVERLOOK_TIDINGS_FILE` | Unset | Private JSON file assigning a Tidings reading token to each connected Overlook account. Not needed when people connect Tidings in **Settings → Your apps**. |
| `OVERLOOK_TERMINAL_ACCESS_FILE` | Unset | Optional one-time import of a legacy terminal access file. |
| `OVERLOOK_SSH_ADDR` | Unset | Optional SSH listen address. Also available as `-ssh-addr`. |
| `OVERLOOK_SSH_HOST_KEY` | `ssh-host-ed25519` in the data directory | Persistent SSH server identity. |

To use Overlook from other devices, leave it listening on loopback and proxy it over HTTPS with the public Host header preserved. Configure named accounts or a single `owner` password before exposing it.

### Plain HTTP on a home network

HTTPS is the better choice. If you only use Overlook at home and have no HTTPS, set `OVERLOOK_HOME_HTTP=true` to open it and its apps over plain HTTP at private IP addresses, such as `http://192.168.1.20:8086`.

**Nothing sent this way is encrypted.** Other devices on your network could read passwords, sessions and what your apps show. Leave it off if you don't trust every device on the network, or if Overlook can be reached from the internet.

1. Listen on the network and turn the setting on: `OVERLOOK_ADDR=0.0.0.0:8086` and `OVERLOOK_HOME_HTTP=true`.
2. Set the matching setting on each app, such as `TIDINGS_HOME_HTTP=true`.
3. In **Settings → Your apps**, add each app at the address your other devices use, such as `http://192.168.1.20:8085`. An app added at `127.0.0.1` only opens on the machine it runs on.

`true` covers private addresses: `10.x.x.x`, `172.16.x.x` to `172.31.x.x`, `192.168.x.x`, and IPv6 addresses starting with `fc` or `fd`. To also use names or other addresses, list them instead, such as `OVERLOOK_HOME_HTTP="nas.local,100.64.0.0/10"`, here and on each app.

Routers often change the numbers they hand out, and an app at a new address has to be connected again by everyone. Use a name, or reserve a fixed address in your router. Overlook's server must be able to look the name up; containers often cannot do that for `.local` names.

Terminal tokens and Community sign-in always need HTTPS.

### Named accounts

On first setup, create a private accounts file. `user-hash` prompts for each password with terminal echo disabled and prints one line for the file.

```sh
umask 077
./overlook user-hash owner > users.txt
./overlook user-hash sam >> users.txt
OVERLOOK_USERS_FILE=./users.txt ./overlook
```

Usernames begin with a lowercase letter and can include lowercase letters, digits, hyphens, and underscores. Choose a password of at least 12 characters and at most 72 bytes. Add or remove lines to manage accounts, then restart. Users sign in again after a restart.

Use `overlook list-users` to see local logins. Stop Overlook before running
`overlook reset-password USERNAME`, `overlook rename-user OLD_NAME NEW_NAME`, or
`overlook remove-user USERNAME`, then start it again. Pass `--users-file` and
`--data-dir` when the service settings are unavailable in your shell. `remove-user`
revokes access for a web-created account and retains its dashboard data. Manage
the manually provisioned accounts in the users file. Resetting in single-password
mode uses `owner` and `OVERLOOK_PASSWORD_FILE` or `--owner-password-file`.

A rename keeps the account's dashboard, task-source access, terminal credentials,
and linked Community sign-in identity. The command retains the original account
key as a third field in the users file. Keep that field when editing the file.

Each user has separate pages, preferences, widgets, and JSON exports. Overlook stores dashboards by stable account key in `settings.db`. The account with the `owner` key uses the same dashboard in single-password and named-account installations. The users file controls access for manually provisioned accounts.

On first start after upgrading, Overlook imports the old dashboard JSON files and `registration.db` together. It reports an error and rolls back the import if it cannot read a saved dashboard. The original files are kept as pre-upgrade copies. For a server backup, copy the data directory while Overlook is stopped. For portable dashboard exports, use **Settings → Download backup**.

### Invitations and registration

The owner of a named-account installation can open **Invitations** from the
username menu. Registration starts in invitation-only mode. Choose who can
create an account:

| Setting | Who can create an account |
| --- | --- |
| People with an invitation (default) | Only people with an invitation link |
| Anyone can ask; you approve each account | Anyone can ask to join at `/ask`; the owner approves each account. An invitation still makes an account at once |
| Anyone | Anybody, at once |
| No one | Nobody, not even with an unspent invitation |

Every new account has a separate dashboard and regular user permissions; an
approved request never makes another owner.

Choose **Copy link** while the invitation is visible. Use **Show open invitations** to find links that still have uses left.
**Older invitations** continues through the list in groups of 100.

#### Requests to join

When the owner lets people ask, the sign-in page links to **Ask to join**.
Someone without an invitation chooses a username, a password of at least 12
characters, and an optional message to the owner of up to 500 characters. Until
the owner answers, that account can do nothing: signing in with its password
shows only "Your request is waiting for an owner to approve it", with buttons to
sign out and to withdraw the request. It sees no dashboard, widget, shared
household page, terminal output, or app data, and terminal tokens and SSH keys
never work for it. `/join` without an invitation sends people to `/ask`.

The owner sees a count beside their username and the **Invitations** link, and
the waiting requests on the Invitations page with each username, message, time,
and how it came in. **Approve** makes an ordinary account with its own
dashboard. **Decline** deletes the request and frees the username. A request
nobody answers is deleted after 30 days. Overlook sends no email, so check the
count. Approved accounts are listed under **Joined by request** with who
approved them, when, and their original message.

Two limits protect the queue, and the owner can change them on the same page
while Overlook runs: how many requests may wait at once (default 50, 1 to
1,000; past it the form says requests are paused) and how many requests one
network may send an hour (default 5, 1 to 60). Behind a reverse proxy, set
`OVERLOOK_TRUSTED_PROXIES` so each visitor gets a budget of their own.

Requests are available only with named accounts. Single-password and
loopback-only installations answer `/ask` with a note that requests to join
are unavailable. The command-line `list-users` leaves pending requests out,
and `rename-user` refuses a name a request holds.

Every way of choosing a password on the web, `reset-password` and
`user-hash` use the shared Comfyware rule: at least 12 characters and at most
72 bytes.

Set `OVERLOOK_BASE_URL` to the origin you use in your browser to get a complete
link. Each link admits one person and defaults to seven days. Choose a lifetime
up to 3,650 days or leave it blank or zero for no expiry. Copy the link when it
appears. You can revoke it at any time.

Overlook stores web-created accounts, pending requests, invitations, the
current registration mode, and the request limits in `settings.db` in its data directory. Back it up with the rest of the
data directory. Single-password and loopback-only installations can switch to
named accounts to use registration.

The prototype was called Hearthstead. Overlook opens its existing dashboard data and JSON backups. The old `HEARTHSTEAD_` environment variables are accepted when the matching `OVERLOOK_` setting is empty.

### Optional community sign-in

With named accounts configured, register a confidential OpenID Connect client with your issuer. Use Overlook's public origin followed by `/auth/shared/callback` as the redirect URI. Set these in Overlook's private service environment and restart.

```sh
OVERLOOK_BASE_URL=https://overlook.example.org
OVERLOOK_SHARED_ISSUER=https://id.example.org
OVERLOOK_SHARED_CLIENT_ID=overlook
OVERLOOK_SHARED_CLIENT_SECRET=replace-with-the-issuer-secret
```

Sign in with your existing password and choose **Community sign-in** in your username menu. Connect your identity once. On future visits, use **Community sign-in** from Overlook's sign-in page. The link belongs to this Overlook account and uses its existing dashboard.

Each person must first join Overlook under its registration policy or have the
operator provision their account. They can link their ComfySSO identity as soon
as they sign in with their Overlook password.

Keep your local password for recovery. Leave all three `OVERLOOK_SHARED_*` variables unset for local sign-in only. Back up `shared-identities.db` with the data directory while Overlook is stopped. Removing an account revokes its shared sign-in when Overlook restarts.

### Weather and place search backends

Set `OVERLOOK_PROVIDERS_FILE` to a private JSON file with permissions `0600` to offer additional Open-Meteo-compatible endpoints. A profile can supply a weather endpoint, a place search endpoint, or both. Use `siteUrl` to link the provider’s attribution.

```json
[
  {
    "id": "home-weather",
    "name": "Home weather",
    "forecastUrl": "http://127.0.0.1:8000/v1/forecast",
    "siteUrl": "https://weather.example/"
  },
  {
    "id": "my-places",
    "name": "My place search",
    "placesUrl": "http://127.0.0.1:8001/v1/search"
  }
]
```

Users select these profiles by name. The server keeps the API addresses and any fixed query parameters, such as API keys, in the operator file. Dashboards and exports store only the profile ID. The endpoints receive the [Open-Meteo forecast](https://open-meteo.com/en/docs) or [geocoding](https://open-meteo.com/en/docs/geocoding-api) query parameters and must return the corresponding JSON.

### Task lists

Overlook can display pending tasks from a [Taskwarrior export](https://taskwarrior.org/docs/commands/export/) or a todo.txt file. Set `OVERLOOK_TASK_SOURCES_FILE` to an operator-managed JSON list. Each source has an explicit list of accounts that can see it.

```json
[
  {
    "id": "household",
    "name": "Household tasks",
    "format": "taskwarrior",
    "path": "/var/lib/overlook/household-tasks.json",
    "users": ["owner", "sam"]
  }
]
```

Use `"format": "todo.txt"` for a plain-text list. Both files must be regular and private. Mode `0600` works when Overlook owns the files, and `0640` works when it reads through its group. The authenticated single-user setup uses the name `owner`. The loopback setup without sign-in offers personal dashboard widgets only.

Run `task rc.json.array=on status:pending export` as the Taskwarrior user who owns the tasks. Have your job write to a temporary file and rename it over the configured export when it succeeds. The **Task list** widget reads the current export when you open the card or choose **Refresh tasks**. Complete tasks in their source. The built-in **Checklist** supports adding, removing, and checking items directly.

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
node scripts/browser/book.mjs
go build -o bin/browser-apps ./scripts/browser/apps
node scripts/browser/connect.mjs
node scripts/browser/paper.mjs
```

Run the targeted mutation checks with the Comfylib mutation runner. `--check` first confirms, in a second or so, that every entry's code still occurs exactly once and that each entry runs exactly one anchored test.

```sh
runner=$(go list -m -f '{{.Dir}}' github.com/airencracken/comfylib)
python3 "$runner/tools/mutate.py" --check scripts/mutations.json
python3 "$runner/tools/mutate.py" scripts/mutations.json
```

Licensed under the GNU Affero General Public License, version 3 or later.

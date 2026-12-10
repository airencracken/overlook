# Overlook 0.7.0

With named accounts, the admin can turn on a shared household page in Settings. Everyone signed in sees it as a tab and can edit its notes, checklists, links, dates, and other widgets. Each widget saves on its own, a stale edit asks you to try again instead of replacing a newer change, and each card shows who changed it last. The page appears in curl, `overlook once`, and SSH as `shared`.

Terminal tokens now work only in an `Authorization: Bearer` header, with one space and one token. Overlook used to accept a token after any scheme name.

A plain `go build` now reports a development version, such as `dev+1a2b3c4d5e6f`, instead of an old release number. Release builds still report their version.

A note, checklist item, title, or other text with a control character now asks you to remove it, instead of saying the text is too long.

Add the App health widget to see whether each app in `OVERLOOK_APPS` is up, how quickly it answered, and why it is down. Overlook checks only the configured origins and shares one result with every account for a minute. It also works in curl and SSH.

The App health widget now follows up to three redirects within an app's own address, as the README says, instead of stopping after two.

Add the Imvault photos widget to see On this day from your Imvault gallery, or the cover of one of your albums, as the same collage Imvault draws. Connect it in Settings with an Imvault key that can only read: Overlook asks Imvault what the key may do and refuses one that can also upload or change your photos. Each account uses its own key, which stays on the server; thumbnails reach the browser re-encoded through Overlook. Curl and SSH show titles, counts, and dates. This needs an Imvault that reports key permissions.

Dashboards with many feeds and forecasts load much faster. Overlook now keeps up to 512 feeds and 1,024 forecasts between refreshes instead of 64 and 96, and stops decoding the whole dashboard for each widget.

Add the Folkweave timeline and Songstead queue widgets to see your group’s newest posts and the start of your listening queue. Connect each in Settings with a key that can only read; Overlook refuses a key that can do more. Each account uses its own key, which stays on the server, and Folkweave photos reach the browser re-encoded through Overlook. The cards say when a key was revoked or the app cannot be reached, and curl and SSH show them as text. This needs the Folkweave and Songstead releases that add their read-only API keys.

Add the Witmoot unread widget to see how many replies and mentions wait for you, which conversations they are in, and who mentioned you. Connect it in Settings with a Witmoot key; Overlook checks it by reading your first unread page and explains when the forum is in Personal mode. Witmoot sends no post text, and links are rebuilt on the address in `OVERLOOK_APPS`. Curl and SSH show the same list as text. This needs the Witmoot release that adds API keys.

Feed headlines and calendar event names no longer carry invisible characters that reverse or hide the text after them.

A song, conversation, mention, or photo that a widget cannot use, such as one whose link is not a web address, is now left out on its own, and the rest of the card still shows. Titles and names from Imvault, Songstead, and Witmoot appear on one line, without invisible characters, and are cut to fit instead of hiding the whole card.

An Imvault key without the Read permission now gets a message saying it cannot view your photos, instead of one saying it was revoked. The Tidings reading shelf now tells a revoked token or one without the shelf permission, which needs replacing, apart from a connection Tidings refused because it did not arrive over HTTPS or from the same machine, which needs the address or proxy fixed.

For those who build from source, the README's mutation checks now start with `mutate.py --check`, which confirms in about a second that every entry still matches the code. CI runs the Go checks, mutation shards, and browser checks side by side.

To use the new widgets, list each app in `OVERLOOK_APPS` with an HTTPS address, or an HTTP loopback IP on the same machine, and configure Overlook sign-in. Folkweave answers only on its own public address, so list it by that address rather than a loopback IP. Then each account creates a key with only the Read permission in each app and pastes it in Overlook's Settings: Imvault under **API keys**, Folkweave under **Account → API keys**, Songstead under **Your settings → API keys**, and Witmoot under **Your account → API keys**. Overlook refuses an Imvault or Folkweave key that `/api/v1/me` reports with any permission besides Read, and a Songstead or Witmoot key the app itself refuses to read with. The Tidings reading shelf keeps its existing token file. Keys stay in `settings.db`, outside dashboard exports, and are never shown again or logged.

This release upgrades `settings.db`. Back up the stopped data directory first. An older Overlook cannot open the upgraded database.

This release uses Comfylib 0.15.1 and updates go-jose to 4.1.6 for reported vulnerabilities reachable through ComfySSO sign-in. Release binaries are built with Go 1.27.5 for the standard library vulnerabilities fixed there; if you build from source, use Go 1.26.12 or 1.27.5 or later.

# Overlook 0.6.0

Choose a location and time zone in Page settings. Map and weather widgets and route destinations can inherit the location. Clocks, calendars, and upcoming dates can follow the page time zone in the browser, curl, and SSH.

Connect Google Calendar, Apple Calendar, Folkweave, or another iCalendar subscription to Upcoming dates. Export and share a page layout with its widget types, order, and widths.

Overlook imports existing dashboard settings into `settings.db`. Back up the private data directory before upgrading and include the SQLite database in future server backups.

This release uses Comfylib 0.13.0.

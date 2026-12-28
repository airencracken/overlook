# Overlook 0.11.0

Connect your Comfyware apps with one approval. The admin adds each app's
address in **Settings → Your apps**, with no server file and no restart.
Press **Connect**, allow it in the app, and you are back in Overlook with
that app's section on the page. You never see or copy a key. Every
connection can only read, belongs to one person, and can be ended from
either side. Connecting needs an app release that offers it; keys and the
Tidings token file keep working.

Connecting needs HTTPS, or everything on one machine. For a home without
HTTPS, `OVERLOOK_HOME_HTTP=true` allows plain HTTP at private IP addresses,
unencrypted, for signing in and for connections. It can list names and other
ranges too, and is off by default. See
[plain HTTP on a home network](../README.md#plain-http-on-a-home-network).

Overlook now opens on **Today** when sign-in is on. It gathers replies
waiting, today's and tomorrow's dates, open tasks, unread stories, the
forecast, photos from this day, new group posts, and songs in your queue.
It leaves out whatever is empty, says **New** beside what arrived since
your last visit, except on your own posts, and is up to date as soon as you
come back from an app. Your pages are tabs
beside it.

**For you** comes first on Today: stories, songs, replies, comments and
mentions people sent you, in their own words, each linking to its place.
They leave once you deal with them in their app, and reading Today marks
nothing as seen. It needs Tidings 0.30.0, Folkweave 0.21.0 and Songstead 0.27.0.
Tidings and Songstead connections made earlier were approved for less, so
Today asks you to connect those again. Witmoot mentions move there from
**Replies waiting**. See [Today](../README.md#today) for when each one leaves.

**Search your apps** looks in every app you connected at once: photos and
albums, conversations, posts, songs and stories, a few from each, linked to
the exact place. It also finds your own dates, linked calendar events,
countdowns and to-dos, and says when each one is.
Choose **Your apps** in the search box or open `/search`.
Web search stays the default. A slow or failing app does not hold up the
others. It needs Tidings 0.30.0, Imvault 0.37.0, Witmoot 0.34.0,
Folkweave 0.21.0 and Songstead 0.27.0. Tidings, Songstead, Witmoot
and Imvault connections made earlier were approved for less, so connect those
once more; Folkweave needs nothing. Searches are never logged or kept. See
[Search your apps](../README.md#search-your-apps) for what your browser and a
reverse proxy may still record.

Tidings, Imvault, Folkweave, Songstead and Witmoot widgets also refresh when
you come back. On a phone, content starts higher on the screen.

**Sunday paper** is a front page of what your household shared last week:
photos, posts, songs, conversations, stories people sent, and the week ahead.
It can end with a photo and a thing or two from the same week in an earlier
year. Open it from Today or at `/paper`, on a phone or printed. Everyone gets their
own, read with their own keys. It is put together when you open it, marks
nothing as read, and is not kept. It needs the same app releases as search, and
the same new approval as search, so nobody approves twice. See
[Sunday paper](../README.md#sunday-paper).

**Family book** turns a year at home into a book. Everyone adds their own
export from Imvault, Folkweave, Witmoot or Songstead, and Overlook puts it
together by occasion. Read it, print it, or download a folder that opens
without Overlook. Only what people shared with everyone is kept.

This release changes the settings database. Back up the data directory
before upgrading; earlier releases cannot open it afterward.

# Overlook 0.10.0

Widgets now stack in columns, so a short widget no longer leaves blank
space under it beside a tall one, and a wide widget no longer leaves an
empty cell at the end of a row. The saved order still decides where each
widget goes.

**Arrange** is easier to use. Drag a widget from anywhere on its card, or
from its grip on a touch screen. Other widgets make room as you go, and a
dashed outline shows where it will land. Press Escape to put it back. Make
any widget **Wide** or normal width from the same controls. Changes save
together when you choose **Save arrangement**, and **Cancel** puts
everything back. On the shared household page, widths save with the
order.

This release uses Comfylib 0.19.0. Back up the data directory before upgrading.

# Overlook 0.9.0

Use **Day view** to see upcoming dates, tasks, photos and stories across
pages. Search notes and bookmarks locally, add tasks in batches and jump
back to the original widget. Shared lists keep their existing permissions.
Open Link radar or Photo moments from the shortcuts under the search box.

List widgets from the terminal without contacting providers. Browse older
invitations and filter to those still open.

Press Ctrl K or Command K to open **Jump to**. With connected apps, type
`@` to browse shortcuts or enter a search and choose its destination.
Typing stays local. Only the app you choose receives the search.

This release uses Comfylib 0.19.0. Back up the data directory before upgrading.

# Overlook 0.8.0

With named accounts, the owner can let people ask to join. Choose **Anyone can ask; you approve each account** under **Invitations**. The sign-in page then links to **Ask to join**, where someone picks a username and password and writes a short message to you. Until you approve it, that account sees only a page saying its request is waiting, with buttons to sign out or withdraw; it reaches no dashboard, widget, shared household page, terminal output, or app data, and no terminal token or SSH key works for it. A count beside your username and the Invitations link shows waiting requests. Approve makes an ordinary account with its own dashboard, never another owner; Decline deletes the request. Requests nobody answers are deleted after 30 days. Approved accounts are listed with who approved them and their message. An invitation link still makes an account at once, and **No one** still refuses invitations. Overlook sends no email about requests. Requests are off until you turn them on.

You can change how many requests may wait at once (50 by default) and how many one network may send an hour (5 by default) on the Invitations page, without a restart. Behind a reverse proxy, set the new `OVERLOOK_TRUSTED_PROXIES` to the proxy's addresses, such as `127.0.0.1/32,::1/128`, so this limit and the existing sign-in and registration limits count each visitor by `X-Forwarded-For` instead of all sharing the proxy's budget. Unset, Overlook believes no forwarding header and counts the connecting address, as before; an invalid value stops startup. These limits now also group IPv6 visitors by their /64 network.

Overlook now enforces the 12-character password minimum itself when an account is created on the web, instead of relying on the form. Before, a request sent without the form could create an account with a shorter password. `reset-password` and the account functions behind it check the same rule.

A member who joined with an invitation or open registration now sees their new dashboard at once, instead of an empty one until Overlook restarted.

`list-users` no longer shows pending requests, and `rename-user` refuses a name that a pending request holds.

This release upgrades `settings.db` to version 5: it rebuilds the registration tables to add the requests mode, the request limits, a key that signs the waiting page, and the pending state on web accounts. Existing accounts keep their ids and their registration mode. Back up the stopped data directory before upgrading. An older Overlook cannot open the upgraded database.

This release uses Comfylib 0.18.0 and its OIDC module 0.1.1, and release binaries are built with Go 1.27.5.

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

# Unreleased

With named accounts, the admin can turn on a shared household page in Settings. Everyone signed in sees it as a tab and can edit its notes, checklists, links, dates, and other widgets. Each widget saves on its own, a stale edit asks you to try again instead of replacing a newer change, and each card shows who changed it last. The page appears in curl, `overlook once`, and SSH as `shared`.

Terminal tokens now work only in an `Authorization: Bearer` header, with one space and one token. Overlook used to accept a token after any scheme name.

A plain `go build` now reports a development version, such as `dev+1a2b3c4d5e6f`, instead of an old release number. Release builds still report their version.

A note, checklist item, title, or other text with a control character now asks you to remove it, instead of saying the text is too long.

Add the App health widget to see whether each app in `OVERLOOK_APPS` is up, how quickly it answered, and why it is down. Overlook checks only the configured origins and shares one result with every account for a minute. It also works in curl and SSH.

This release upgrades `settings.db`. Back up the stopped data directory first. An older Overlook cannot open the upgraded database.

# Overlook 0.6.0

Choose a location and time zone in Page settings. Map and weather widgets and route destinations can inherit the location. Clocks, calendars, and upcoming dates can follow the page time zone in the browser, curl, and SSH.

Connect Google Calendar, Apple Calendar, Folkweave, or another iCalendar subscription to Upcoming dates. Export and share a page layout with its widget types, order, and widths.

Overlook imports existing dashboard settings into `settings.db`. Back up the private data directory before upgrading and include the SQLite database in future server backups.

This release uses Comfylib 0.13.0.

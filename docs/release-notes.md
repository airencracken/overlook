# Overlook 0.3.0

- Read your dashboard in ANSI cards with its saved color palette and theme. The layout follows your page columns and wide widgets, adapting to the terminal width. Weather cards show conditions and daily ranges.
- Use `overlook list-users`, `rename-user`, and `reset-password` to manage local logins. Renaming preserves the dashboard, terminal credentials, task-source access, and linked Community sign-in. Stop the service before changing credentials.
- See the manual and Info guide for examples of curl token authentication, SSH, and account recovery. On Gentoo, the `ssh` USE flag controls whether the SSH listener is built.

Use [the terminal guide](terminal.md) to get started. Back up the private users file and data directory before upgrading.

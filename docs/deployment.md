# Host Overlook

Install with `emerge www-apps/overlook` from the [Comfyware overlay](https://github.com/airencracken/comfyware#add-the-overlay), download a [Linux archive](https://github.com/airencracken/overlook/releases/latest), or build from source with Go.

The packaged service runs as `overlook`, stores dashboards in `/var/lib/overlook`, and listens on `127.0.0.1:8086`. For a manual install, put the program in `/usr/local/bin`, create the service account and group, and install the matching examples under `deploy/`.

1. Generate entries for a named-user file with `overlook user-hash yourname`. Keep the file private and readable by the service account. Set `OVERLOOK_USERS_FILE` to its path.
2. With OpenRC, edit `/etc/conf.d/overlook` and run `rc-service overlook start`. With systemd, edit `/etc/overlook/overlook.env` and run `systemctl enable --now overlook`.
3. Use the [Caddy example](../deploy/caddy/Caddyfile) to put Overlook behind HTTPS. Preserve the original Host header.

Set `OVERLOOK_BASE_URL` to your public origin for complete invitation links.
Seed the first named account with `overlook user-hash owner`; renaming it keeps
its invitation-management permissions. If the named users file has no account
with the `owner` key, set `OVERLOOK_ADMIN_USER` to the operator's local username.

Use `man overlook` or `info overlook` for curl, SSH, and account recovery
commands. For a manual Info installation, build `docs/overlook.texi` with
`makeinfo --no-split docs/overlook.texi`.

Back up `/var/lib/overlook` and your private configuration while Overlook is
stopped. This includes `registration.db` for web-created accounts and invites,
and `shared-identities.db` if you use Community sign-in. You can also export and
restore an individual dashboard from Settings.

For curl and SSH access, sign in and enroll credentials under **Settings** →
**Terminal access**. Enable the SSH listener in the service configuration.
Back up the host key and `terminal-credentials.db` with your instance.
See the [terminal guide](terminal.md) for configuration and commands.

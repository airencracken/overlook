# Host Overlook

Install with `emerge www-apps/overlook` from the [Comfyware overlay](https://github.com/airencracken/comfyware#add-the-overlay), download a [Linux archive](https://github.com/airencracken/overlook/releases/latest), or build from source with Go.

The packaged service runs as `overlook`, stores dashboards in `/var/lib/overlook`, and listens on `127.0.0.1:8086`. For a manual install, put the program in `/usr/local/bin`, create the service account and group, and install the matching examples under `deploy/`.

1. Generate entries for a named-user file with `overlook user-hash yourname`. Keep the file private and readable by the service account. Set `OVERLOOK_USERS_FILE` to its path.
2. With OpenRC, edit `/etc/conf.d/overlook` and run `rc-service overlook start`. With systemd, edit `/etc/overlook/overlook.env` and run `systemctl enable --now overlook`.
3. Use the [Caddy example](../deploy/caddy/Caddyfile) to put Overlook behind HTTPS. Preserve the original Host header.

Back up `/var/lib/overlook` and your private configuration. You can also export and restore an individual dashboard from Settings.

For curl and SSH access, associate credentials with existing accounts and set the
terminal options in the same service configuration file. The SSH address defaults
to unset. Back up the host key and terminal access file with your instance.
See the [terminal guide](terminal.md) for configuration and commands.

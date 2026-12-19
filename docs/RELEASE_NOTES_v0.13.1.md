# Hedioum v0.13.1

A patch release for the apps: the server's version and location in the numbers card,
Update and Restart for your own server, clearer reasons on the Users page, and a window
that tells you it was updated. The server and every app share one version, as before.

## In the apps

- **Location** is now a row in the numbers card (flag, country, city) instead of a card
  of its own. The rows of that card are a little more compact.
- **Server version** is a new row in the same card. On your own server (set up by this
  app, or connected with the server's own token) it offers:
  - **Update**, when the server runs an older Hedioum than this app installs;
  - **Restart**, when it is up to date. Nothing on the server changes; the tunnel drops
    for a few seconds and comes back by itself.
  Both ask for the server's SSH login, which is never saved. A user's token sees the
  version only, with "Ask the server owner to update it."
- **Users page.** It now says which of the two reasons applies: the server is older than
  v0.13 (with an Update button), or the connection is a user's and only the server's
  own token manages users.
- **After an update** the app says once which version it runs now.
- **Linux.** The package restarts only the service, so an open window kept the old
  program. From this version on, the window offers to open itself again after an
  update.

## Fixes

- Gateway/TUN mode with `--socks-bind` on an address other than 127.0.0.1 (the MikroTik
  container guide): the engine now dials SOCKS where it listens, instead of refusing
  every gateway client.

## Upgrade notes

- **Linux:** the update from v0.13.0 to this version still leaves the open window on
  the old program once. Close and open it after the update; later updates offer it.
- Servers need no update for this release; v0.13.0 servers keep working as they are.
  The Update button installs the server of this release.
- `hedioum-client server-restart` restarts a server from the command line, with the
  same login JSON on stdin as `server-update`.
- Docker images: `:0.13.1` and `:latest`.

## Verifying the downloads

Every release has `SHA256SUMS` and a signed manifest:
- `hedioum-manifest.json` lists every file with its SHA-256 and size;
- `hedioum-manifest.json.minisig` is its minisign signature.

The public key is in [packaging/minisign.pub](https://github.com/hedioum/Hedioum-Pool-Tunnel/blob/main/packaging/minisign.pub):

```
RWQ9xQzRP028etQEpQc3qVFyVs9TtGWJKOTGtd6aChCXNi7zeXGhqOr2
```

1. Check the manifest's signature with [minisign](https://jedisct1.github.io/minisign/):

   ```bash
   minisign -V -P RWQ9xQzRP028etQEpQc3qVFyVs9TtGWJKOTGtd6aChCXNi7zeXGhqOr2 -m hedioum-manifest.json
   ```

   It must say `Signature and comment signature verified`, with the trusted comment
   `hedioum 0.13.1`.

2. Check your file against the manifest:

   ```bash
   sha256sum Hedioum-0.13.1.dmg            # Linux; on macOS: shasum -a 256 FILE
   grep '"Hedioum-0.13.1.dmg"' hedioum-manifest.json   # its line shows the sha256
   ```

   On Windows: `Get-FileHash .\hedioum-client-0.13.1-windows-x64-setup.exe`. It prints
   the SHA-256 in capitals; the two values must be the same, ignoring case.

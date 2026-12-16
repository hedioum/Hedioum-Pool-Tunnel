# Hedioum v0.13.0

Users: give each person a token of their own, with a traffic quota, an end date and a
device limit, and manage them from the server or from any Hedioum app. The server and
every app share one version, as before.

## Highlights

### Users with their own token (foreign server)

- `sudo hedioum-tunnel users add NAME [--quota 50G] [--days 30] [--devices 2]` makes a
  user and prints its pairing token and QR code. `list`, `show`, `set`, `remove`,
  `reset-key` and `reset-usage` do the rest.
- A user's token works in every Hedioum app, v0.12 included. The server's own token
  stays yours and your hubs'. Adding or removing users never changes how the server looks
  from outside.
- **Limits.** A user over a limit (traffic used up, past the end date, turned off, or too
  many devices) still connects, but carries no traffic. Apps of v0.13 say why. A removed
  user is a stranger to the server at once.
- **Devices.** Apps of v0.13 name their device inside the tunnel, with a separate id for
  each server. So two phones behind one address are two devices, and one phone on Wi-Fi
  and mobile data is one. Older apps are counted by address (/24 or /64).
- The running server picks changes up within seconds, without a restart. Users and their
  traffic live in `/etc/hedioum/users/`, which is inside the Docker volume too.

### In the apps

- **Users of this server** (in the server menu) lists the users with their traffic, end
  date and devices online. It adds, changes, turns off, resets traffic, gives a new token
  and removes users. It shows a user's token as text and QR code. Only the server's own
  token can manage users, and keys never reach the app this way.
- **Share this server** now makes a new user for the person you share with, so your own
  token never leaves your device. The same user is offered again until someone uses it.
  Or choose **My own token** to hand on full access to someone who runs the server with
  you.
- **Ports filled in after connecting.** Two seconds after connecting, the ports nobody
  has tried yet are visited once each, one after another, so the list of ports shows
  their state without a manual test.

### Fixes

- `uninstall` now also removes `/var/lib/hedioum` and the unit's backup file.
- `users add` and `users reset-key` respect `--no-qr`.

## Upgrade notes

- **Update the foreign server to use users.** Older servers ignore what is new: Share
  then hands on the token as it is, and the Users page says the server needs v0.13.
- **Shared before v0.13?** Anyone who got your server through Share in an older app holds
  the server's own token: no limits, and they can manage users. If that is not someone
  you trust, change the token (`sudo hedioum-tunnel edit-foreign --rotate-token`). The
  server's look changes with it, and your hubs and apps need the new token.
- **Share needs the server.** Making a user needs the server reachable from your device.
- The systemd unit gains write access to `/etc/hedioum/users`; the server updates its own
  unit on the first start.
- Docker images: `:0.13.0` and `:latest`.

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
   `hedioum 0.13.0`.

2. Check your file against the manifest:

   ```bash
   sha256sum Hedioum-0.13.0.dmg            # Linux; on macOS: shasum -a 256 FILE
   grep '"Hedioum-0.13.0.dmg"' hedioum-manifest.json   # its line shows the sha256
   ```

   On Windows: `Get-FileHash .\hedioum-client-0.13.0-windows-x64-setup.exe`. It prints
   the SHA-256 in capitals; the two values must be the same, ignoring case.

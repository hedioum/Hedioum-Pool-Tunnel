# Hedioum v0.12.0

One release, one version number, for the server and every client app. The apps for
macOS, Android, Linux and Windows are new; the server gets a full security audit and a
reworked connection pool.

<p>
  <img src="https://raw.githubusercontent.com/hedioum/Hedioum-Pool-Tunnel/v0.12.0/docs/screenshots/android-connected-en.png" width="200" align="top" alt="Android, connected">
  <img src="https://raw.githubusercontent.com/hedioum/Hedioum-Pool-Tunnel/v0.12.0/docs/screenshots/macos-menubar-en.png" width="200" align="top" alt="macOS menu bar">
  <img src="https://raw.githubusercontent.com/hedioum/Hedioum-Pool-Tunnel/v0.12.0/docs/screenshots/linux-connected-en.png" width="200" align="top" alt="Linux, connected">
  <img src="https://raw.githubusercontent.com/hedioum/Hedioum-Pool-Tunnel/v0.12.0/docs/screenshots/windows-details-en.png" width="200" align="top" alt="Windows, connection details">
</p>

## Highlights

### New client apps

You no longer need a separate SOCKS or VPN app. Every app does the same things:
- connect straight to your foreign server; no Iran hub is needed. Paste the foreign's
  pairing token (`sudo hedioum-tunnel pairing-token`, or the dashboard's Advanced
  Settings → "Pairing token for the hub"), or scan the QR code that another Hedioum app
  shows under "Share this server";
- set up a new server over SSH for you, or update an old one;
- block the internet while the tunnel is down (kill switch);
- check for updates daily and update in one click from signed releases. Automatic
  install is optional and off by default; Android hands the file to the system installer.

| App | Runs on | File |
|---|---|---|
| macOS | macOS 13 or newer, Apple Silicon and Intel | `Hedioum-0.12.0.dmg` |
| Android | Android 9 or newer | `hedioum-0.12.0-android-arm64.apk`, `…-armv7.apk` for older phones |
| Linux | amd64 and arm64; tested on Ubuntu 22.04–26.04, Debian 12–13, Fedora, Arch | `hedioum-client-0.12.0-linux-<arch>.deb`, `.rpm` or `.tar.gz` |
| Windows | Windows 10 1809 or newer, Windows 11, x64 | `hedioum-client-0.12.0-windows-x64-setup.exe` |

- **Whole-device tunnel.** TCP and UDP go through the tunnel. DNS is answered inside it.
  You can list domains that stay direct and turn on "Iranian sites without the tunnel".
  Android can also tunnel only some apps, or all apps but some.
- **Kill switch** on every platform:
  - nftables on Linux;
  - pf on macOS;
  - WFP on Windows;
  - the VPN service on Android, plus Android's own "always-on + block" if you turn it on.
- **Connection details:**
  - the exit address and its country and city;
  - ping to the server and through the tunnel;
  - the state of each port of the server;
  - traffic and reconnects.
- **Speed test** to the server and through the tunnel, so you can see what the tunnel
  takes from your line.
- **Speed presets** (Careful, Balanced, Fast). Above 75 Mbit/s per connection the app
  warns that the traffic is easier to detect. "No limit" asks you to confirm first.
- **Server setup over SSH:**
  - the app checks the server's host key;
  - it installs the server program of its own release, checked with that release's
    signed manifest;
  - it moves the server's SSH to another port without risking a lockout;
  - it recognises an outdated server and updates it.
- **Tray and menu bar:**
  - a menu bar icon on macOS;
  - a tray icon on Windows and on Linux desktops that have a tray;
  - a notification and a quick settings tile on Android.
- **Signed in-app updates.** The apps install only a file named in the release's signed
  manifest with a matching SHA-256 and size. They never install an older version, except
  a rollback to exactly the version they replaced. Android hands the checked file to the
  system installer.
- Persian and English throughout, right-to-left first. Light and dark. The apps follow
  your reduced-motion and text-size settings.

### Server: core security audit (#54)

- **Probe resistance.** Every listener answers a stranger in its own protocol and never
  with an error of its own:
  - HTTPS and port 80 behave like Apache 2.4;
  - submission (587) like Postfix, IMAP/IMAPS like Dovecot;
  - the database ports like PostgreSQL and MySQL;
  - SSH probes reach the real sshd.

  The decoys' version strings follow the host's real OS and package versions.
- **Current hubs are recognised from their first bytes.** On SSH the login comes with the
  banner. On TLS the ClientHello carries a mark that only the token holder can make and
  that a copied ClientHello cannot reuse. Everyone else gets the decoy at once.
- **Pre-auth limits:**
  - deadlines on every handshake and decoy dialogue;
  - at most 1024 unauthenticated connections in total, 32 per address;
  - backoff on accept errors;
  - a cap on hub SOCKS clients, and public SOCKS clients are refused.
- **Replay journal.** Every accepted login salt is kept for 30 days in
  `/var/lib/hedioum/replay`, and the journal survives restarts.
- **sshd per-source penalty.** The foreign keeps your own `PerSourcePenaltyExemptList`
  and never penalises loopback. It warns when sshd still accepts passwords.
- **Keep-alive.** Public listeners use the operating system's keep-alive. Tunnel pipes
  move to the tunnel's own 60–120 s timing after login. A hub closes a pipe whose
  keep-alive ping fails.
- **Other fixes:**
  - Let's Encrypt never blocks a TLS handshake;
  - half-close is carried through the tunnel;
  - UDP mapping is endpoint-independent;
  - the SSRF deny list is wider;
  - config saves are atomic, with a backup;
  - one validation covers every front end;
  - the systemd unit has a tighter sandbox and a real health check after self-update;
  - `install.sh` verifies the binary against `SHA256SUMS`;
  - Go 1.26.12, with updated `x/net` and `brotli`.

### Server: sharing a port with other services

- **Front proxy** (#49): the foreign's TLS listeners can sit behind an nginx stream or
  HAProxy front proxy on 127.0.0.1, with the PROXY protocol, and share 443 with a panel
  or other services. `hedioum-tunnel front-proxy` prints the matching configuration. See
  [docs/FRONT_PROXY.md](https://github.com/hedioum/Hedioum-Pool-Tunnel/blob/main/docs/FRONT_PROXY.md).
- **Routing by source IP** (#50): `front-proxy --source-ips HUB_IP` lets the tunnel
  share an SNI with a real service. Listed addresses reach the tunnel; every other address
  reaches the real service with its own certificate.
- **SOCKS5 egress upstream** (#55): `edit-foreign --egress-upstream 127.0.0.1:PORT` sends
  the foreign's outgoing TCP and UDP through a SOCKS5 proxy on the same host, for example
  a 3x-ui inbound that routes through WARP. It fails closed: when the proxy is down
  nothing leaves directly. The SSRF checks stay in front of the proxy. See
  [docs/EGRESS_UPSTREAM.md](https://github.com/hedioum/Hedioum-Pool-Tunnel/blob/main/docs/EGRESS_UPSTREAM.md).

### Connection pool

- A pipe is retired after 90 s without traffic, or after 30 minutes at most. A busy
  pipe is no longer cut in the middle of a download.
- New streams go to the least-loaded pipe, scored by its rate, its open streams and
  how long it has been silent.
- Opening a stream tries up to three pipes before it fails.
- New pipes are dialed in the background, spread out in time, with a backoff per
  endpoint. Hubs open at most 3 dials at once, clients 8.
- Rates are kept in bytes per second. Totals are shown with decimals.
- A phone's slow streams are kept alive. This fixes the freezes in Instagram and other
  video feeds on slow or lossy lines.
- The hub's default minimum pool is **6** pipes, down from 10.
  - `setup` presets: Balanced 6/20, High speed 10/40.

## Upgrade notes

- **Update the foreign servers first, then the hubs.**
  - Hubs of v0.11 and older keep working with an updated foreign. While old hubs are
    around, `legacy_hubs` (default `auto`) gives them a few seconds of grace. This lasts
    until 7 days after the last old hub logged in.
  - Once every hub is updated you can set `edit-foreign --legacy-hubs off`. SSH and mail
    probes are then answered at once.
  - See [docs/MIMICS.md](https://github.com/hedioum/Hedioum-Pool-Tunnel/blob/main/docs/MIMICS.md).
- **Connecting an app to an older foreign.** A v0.11.1 foreign has no `pairing-token`
  command. Update it first with `sudo hedioum-tunnel update`, or give the app its
  32-character Auth Token together with the server's address.
- **Default pool.** New hubs start with a minimum pool of 6 pipes. A hub whose
  configuration already names its own value keeps it.
- **Android test builds: uninstall once.** The release APKs are signed with the new
  release key. A phone that has a beta or test build must uninstall it before installing
  0.12.0. Android refuses an update with a different signature. Later releases update
  in place.
- **macOS and Windows apps are not signed by Apple or Microsoft.**
  - macOS: the first start needs System Settings → Privacy & Security → "Open Anyway".
  - Windows: SmartScreen asks once.
- **One version for everything.** An app and the server it sets up are always the same
  release. An app shows when its server is older or newer than itself, and can update the
  server.
- Docker images: `:0.12.0` and `:latest`.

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
   `hedioum 0.12.0`.

2. Check your file against the manifest:

   ```bash
   sha256sum Hedioum-0.12.0.dmg            # Linux; on macOS: shasum -a 256 FILE
   grep '"Hedioum-0.12.0.dmg"' hedioum-manifest.json   # its line shows the sha256
   ```

   On Windows: `Get-FileHash .\hedioum-client-0.12.0-windows-x64-setup.exe`. It prints
   the SHA-256 in capitals; the two values must be the same, ignoring case.

   `sha256sum -c SHA256SUMS --ignore-missing` is a quick check against download errors.
   Only the manifest is signed.

Android: `apksigner verify --print-certs FILE.apk` shows the release certificate.

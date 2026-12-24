🌐 **🇬🇧 English** · **[🇮🇷 فارسی](CLIENTS.fa.md)** · **[🇷🇺 Русский](CLIENTS.ru.md)** · **[🇨🇳 中文](CLIENTS.zh.md)** · **[↩ Back to README](../README.md)**

# 📱 Client Apps

Since v0.12.0, Hedioum has its own apps for Android, macOS, Windows and Linux. They
connect a whole phone or computer straight to your **foreign** server, so you need no Iran
hub and no separate SOCKS or VPN client. Download them from the
**[latest release](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/latest)**.

<p>
  <img src="screenshots/android-add-server-en.png" width="200" alt="Add server">
  <img src="screenshots/android-server-setup-en.png" width="200" alt="Set up a server over SSH">
  <img src="screenshots/android-connected-en.png" width="200" alt="Connected">
  <img src="screenshots/android-speed-test-en.png" width="200" alt="Speed test">
</p>

<a id="getting-started"></a>

## Getting started

1. **Get the pairing token** on your foreign server:

       sudo hedioum-tunnel pairing-token            # add --public-ip IP if the detected address is wrong

   It is also in the dashboard: Advanced Settings → "Pairing token for the hub". A
   v0.11.1 server does not have this command yet: run `sudo hedioum-tunnel update` first,
   or use its old 32-character Auth Token together with the server's address.
2. **Install the app** for your device (below).
3. **Add the server.** Paste the token. Or scan the QR code that another Hedioum app
   shows under "Share this server": with the camera on Android; the desktop apps read
   the QR code from a picture. On a server of v0.13 or newer, Share makes a separate user
   for the person you share with, so you can limit or remove them later
   ([Users](SERVER.md#users)).
4. **Press the big button.** The app connects and blocks the internet whenever the tunnel is
   down.

**No server yet?** Choose "No server yet? Set one up". The app installs and sets up the
server for you over SSH. You need a fresh Ubuntu or Debian server outside Iran, its root
login, and a server that can reach GitHub to download the server program and its signed
manifest.

| Platform | Minimum OS | File | Install | Kill switch · Tray · Updates |
|---|---|---|---|---|
| **Android** | Android 9 | `hedioum-X.Y.Z-android-arm64.apk` (`…-armv7.apk` for older phones) | Open the APK | VPN service · notification + quick tile · signed; you install it with Android's installer |
| **macOS** | macOS 13, Apple Silicon or Intel | `Hedioum-X.Y.Z.dmg` | Drag to Applications | pf · menu bar · signed; daily check, one-click update (automatic optional) |
| **Windows** | Windows 10 1809 / 11, x64 | `hedioum-client-X.Y.Z-windows-x64-setup.exe` | Run the installer | WFP · tray · signed; daily check, one-click update (automatic optional) |
| **Linux** | amd64 / arm64 with systemd | `hedioum-client-X.Y.Z-linux-<arch>.deb`, `.rpm` or `.tar.gz` | Package manager | nftables · tray (if the desktop has one) · signed; daily check, one-click update (automatic optional) |

Every app blocks the internet while the tunnel is down (kill switch). Turn the app off to
go online without the tunnel. Every app shows the exit address and its country, the
ping, each port's state and a speed test. You choose how fast and how visible the tunnel
is (Careful / Balanced / Fast).

<a id="route"></a>

**Route (v0.14).** When the server's owner has added relays (boxes inside Iran that carry
the tunnel to the server, see [Relays](SERVER.md#relays)), a server has more than one
route: Direct (the server itself) and each relay. Choose it under "Route to this server"
in the server list (macOS: the Route button beside Share and Users). Auto (recommended)
measures each route once, keeps the one that works and moves to the next when it stops
working, also when a relay is up but the server behind it does not answer. The numbers
card shows the route in use; through a relay the ping shows both legs, to the relay and to
the server via the relay. Update and Restart of your own server always go to the server
itself, never through a relay. With the server's own token, the app first makes a user of
its own for the relays (named `owner-…`, shown in Users as "this owner's device"); the
relays are offered from the connection after that. The app learns changed relays only
from the server's own answer: over the direct route, or sealed through a relay with your
key, which the relay can neither read nor forge. A token that names relays only follows
the changes this way while one of its relays works (ask the owner for a new token when
none does). A relay cannot read what it
carries: each stream is sealed between the app and the server with your own key, and the
relay sees only sealed bytes, their sizes and timing. With no other route to move to (a
token with relays only, or a relay chosen by hand), the app says "the relay answers, but
the server does not answer through it" instead of showing connected, and keeps trying.
The owner chooses which relays each user may use.

<a id="install"></a>

## Installing

**Android.** Install the `arm64` APK; if the phone says it does not fit, use `armv7`.
Allow installing from the app you opened it with. If Play Protect warns, choose "More
details" and then "Install anyway". Open Hedioum, add your server, press the big button and
allow the VPN. On Xiaomi, Huawei, Oppo and Vivo, also allow "Autostart".

**macOS.** Open the dmg and drag Hedioum to Applications. The first start is refused
because the app is not registered with Apple: open System Settings → Privacy & Security →
"Open Anyway". Click the shield in the menu bar, then **Install**, then add your server.

If there is no "Open Anyway" button, or macOS says the app is damaged, run `xattr -dr com.apple.quarantine /Applications/Hedioum.app` in Terminal and open the app again. This is needed once; updates from inside the app do not need it.

<p><img src="screenshots/macos-menubar-en.png" width="240" alt="Hedioum in the macOS menu bar"></p>

**Windows.** Run the installer and accept the administrator prompt. If SmartScreen
warns, choose "More info" → "Run anyway". Open Hedioum from the Start menu and add your
server.

<p><img src="screenshots/windows-details-en.png" width="240" alt="Hedioum on Windows with connection details"></p>

**Linux.** Tested on Ubuntu 22.04, 24.04 and 26.04, Debian 12 and 13, Fedora and Arch.

    sudo apt install ./hedioum-client-X.Y.Z-linux-amd64.deb    # Debian, Ubuntu
    sudo dnf install ./hedioum-client-X.Y.Z-linux-amd64.rpm    # Fedora
    # Others, such as Arch: install nftables and gtk3 first
    tar xzf hedioum-client-X.Y.Z-linux-amd64.tar.gz && cd hedioum-client-X.Y.Z-linux-amd64 && sudo ./install.sh

Then open **Hedioum** from the applications menu. Closing the window does not disconnect.
Without a window, use `hedioum-client help`.

<p><img src="screenshots/linux-connected-en.png" width="240" alt="Hedioum on Linux, connected"></p>

<a id="updates"></a>

## Updates

The apps check for a new release once a day (Settings: daily, weekly or never) and show
an **Update** button. "Update automatically" is off unless you turn it on. Before
installing, an app checks the release's signature and the file's SHA-256, and it never
installs an older version.

- **macOS** updates only a copy in `/Applications`.
- **Windows** updates only a copy installed by the installer.
- **Android** downloads and checks the file; you confirm it in Android's installer.
- **Android beta testers: uninstall once.** The release key changed, so Android refuses to
  update a beta in place. Uninstalling deletes the saved servers: add them again.

One version covers everything: the server and all apps share one version number and ship
in one release. When an app sets up or updates a server, it installs the server program
of its own release. An app tells you when its server is older or newer than itself.

<a id="uninstall"></a>

## Uninstalling

- **Android:** uninstall like any app.
- **macOS:** Settings → "Remove Hedioum…" (or
  `sudo /Applications/Hedioum.app/Contents/MacOS/hedioum-client uninstall`). This
  removes the service and the saved servers. Then drag Hedioum from Applications to the
  Trash.
- **Windows:** Settings → Apps → Hedioum → Uninstall. This removes the
  service, the network driver, the firewall rules and the saved servers.
- **Linux:** `sudo apt remove hedioum-client` keeps the saved servers; `sudo apt purge
  hedioum-client` deletes them too. `sudo dnf remove hedioum-client` deletes them. For the
  tar.gz, run `sudo ./uninstall.sh` in the unpacked folder (unpack it again if you
  deleted it).
- **Server:** `sudo hedioum-tunnel uninstall`.

<a id="troubleshooting"></a>

## Troubleshooting

- **macOS refuses to open Hedioum** ("damaged", or no "Open Anyway" button): in Terminal run
  `xattr -dr com.apple.quarantine /Applications/Hedioum.app`, then open the app again.
- **The internet stays blocked** after a crash or a forced quit:
  - Linux: `sudo hedioum-client repair`
  - macOS: `sudo /Applications/Hedioum.app/Contents/MacOS/hedioum-client repair`
  - Windows, in a terminal opened as administrator:
    `& "C:\Program Files\Hedioum\hedioum-client.exe" repair`
- **A report for support:** Settings → "Save report", or `hedioum-client diag` (on macOS and Windows, with the full path shown above). The report
  holds no tokens or keys.

<a id="verify"></a>

## Verify your download

Each release has `SHA256SUMS` and a manifest of every file, signed with minisign
(`hedioum-manifest.json` + `.minisig`). Check the signature with the project's key, then
compare your file's SHA-256 with its line in the manifest:

    minisign -V -P RWQ9xQzRP028etQEpQc3qVFyVs9TtGWJKOTGtd6aChCXNi7zeXGhqOr2 -m hedioum-manifest.json
    sha256sum FILE && grep '"FILE"' hedioum-manifest.json     # macOS: shasum -a 256 FILE

On Windows, `Get-FileHash FILE` prints the SHA-256 in capitals; compare it ignoring case.
For Android, `apksigner verify --print-certs FILE.apk` shows the release certificate. The
key is also in [packaging/minisign.pub](../packaging/minisign.pub). The apps run the same
check before they install an update. See **[docs/UPDATES.md](UPDATES.md)**.

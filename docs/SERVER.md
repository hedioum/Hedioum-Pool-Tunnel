🌐 **🇬🇧 English** · **[🇮🇷 فارسی](SERVER.fa.md)** · **[🇷🇺 Русский](SERVER.ru.md)** · **[🇨🇳 中文](SERVER.zh.md)** · **[↩ Back to README](../README.md)**

# 🖥 Server: install, manage, Docker

<a id="install"></a>

## 🚀 Installation & Updates

The binary is self-sufficient: it installs its own systemd service, opens the
firewall, and manages its config — so `install.sh` is just a thin bootstrap
(detect architecture → download → run the binary). See **[docs/DEPLOY.md](DEPLOY.md)** for the full guide, including non-interactive (Ansible-friendly) setup and the GitHub-blocked path.

**Installation Order:** install the **Foreign (egress)** node first to generate the auth token the Iran node needs.

### One-line bootstrap (GitHub reachable)
Run on each VPS as root (foreign first):

    bash <(curl -fsSL https://raw.githubusercontent.com/hedioum/Hedioum-Pool-Tunnel/main/install.sh)

### Manual (GitHub blocked)
Copy the matching binary (`hedioum-tunnel` / `hedioum-tunnel-arm64`) to the server, then:

    chmod +x hedioum-tunnel && ./hedioum-tunnel install && hedioum-tunnel

### Non-interactive (automation)

    hedioum-tunnel install
    hedioum-tunnel setup-foreign --persona auto --move-ssh --domain vpn.example.com   # foreign; prints a pairing token
    hedioum-tunnel setup-iran   --alias DE-01 --token <PAIRING_TOKEN> --socks-port 40001   # paste the token; add --tun --dns to expose a TUN interface
    systemctl start hedioum.service

`--persona auto|cpanel|directadmin|devops` picks a coherent identity (SSH + 9 mimics);
`--mimics all` (or a comma list) still works for an explicit set. `setup-foreign` prints a
self-contained **pairing token** — paste it into `setup-iran` and the exit IP, ports and
persona are configured for you (no `--target-ip`/`--mimics` needed). `--domain` is optional
(a real Let's Encrypt cert once DNS points at the node; self-signed otherwise). Add `--tun`
(and `--dns`) on the hub to expose a TUN interface + a leak-free `:53` resolver. Updates are
rollback-safe (`hedioum-tunnel update`, or `update --file <path>` when GitHub is blocked).

**Editing a node in place** (only the flags you pass change; the token is kept unless
`--token`/`--rotate-token`):

    hedioum-tunnel edit-foreign --tls-port 2087 --decoy-style directadmin   # on the foreign
    hedioum-tunnel edit-node --alias DE-01 --bw 12                          # on the Iran hub

### Diagnostics

    hedioum-tunnel probe     --node DE-01                 # per-mimic reachability of every endpoint (hub)
    hedioum-tunnel speedtest --node DE-01 --mimic tls     # real un-shaped egress throughput (hub)
    hedioum-tunnel check-ip                               # egress IP reputation: CLEAN / LIKELY-FLAGGED (foreign; on a hub, through --node's tunnel)

<a id="app-update"></a>

### Update and restart from the app (v0.14+)

An app connected with the server's own token can update or restart the server through the
tunnel, without its SSH login:

- The server downloads the release itself and installs it only if the signature, the
  checksum and the version (newer only) are right. A root helper (`hedioum-admin.path`) does
  the work; the tunnel service cannot change the program itself.
- If the new version does not start, or the app cannot connect again within 3 minutes, the
  server goes back to the old version by itself, also after a reboot in between.
- It always goes to the server's own address, never through a relay. Users' tokens cannot do
  it.
- A server on v0.13 or older needs one update the old way first (`hedioum-tunnel update`, or
  the app's Update over SSH).

**Small servers:** with up to 2 GB of RAM, the service sizes the TCP buffers to the memory at
each start (`/etc/sysctl.d/99-hedioum-tcp.conf`), so many busy connections do not run the
server out of TCP memory.

<a id="users"></a>

## 👥 Users (foreign, v0.13+)

Give each person a key of their own instead of the server's token. A user's token works in
every Hedioum app, never changes how the server looks, and can be limited or removed alone.

    sudo hedioum-tunnel users add ali --quota 50G --days 30 --devices 2   # prints ali's token and QR code
    sudo hedioum-tunnel users                                             # list: state, traffic used, limits
    sudo hedioum-tunnel users show ali                                    # the token and QR code again
    sudo hedioum-tunnel users set ali --quota 100G --expires 2027-03-01   # change limits (--disable / --enable)
    sudo hedioum-tunnel users reset-usage ali                             # count from zero again
    sudo hedioum-tunnel users reset-key ali                               # new token; the old one stops working
    sudo hedioum-tunnel users remove ali                                  # the token stops working at once

- **Limits:** `--quota` counts both directions together (`500M`, `50G`, `none`); `--days` or
  `--expires LAST-DAY` sets the end; `--devices` limits how many devices use the user at once.
  Apps of v0.13 or newer name their device, so two phones behind one address (a relay, a home
  router) are two devices and one phone on Wi-Fi and mobile data is one. Older apps are counted
  by address (its /24 or /64). A device that goes quiet stops counting after a minute.
- A user over a limit still connects, and apps of v0.13 or newer say why ("traffic used up",
  "expired", "too many devices"); older apps show "the server does not answer". A removed
  user is a stranger to the server.
- The running server picks changes up within seconds, without a restart. Users and their
  traffic live in `/etc/hedioum/users/` (inside the Docker volume too).
- **Share this server** in the apps makes a new user on a v0.13+ server, so the server's own
  token never leaves the owner's device. The new user is named `share-MMDD-xxxx`; limit it
  with `users set`. Share needs the server reachable from the owner's device. Share can also
  hand on **your own token** (full access: no limits, and it can manage users) for someone
  who runs the server with you.
- **Users of this server** in the apps (v0.13+) lists, adds, limits, turns off and removes
  users, and shows a user's token as text and QR code, without a terminal.
- Hubs (server-to-server) keep using the server's own token.
- **Shared before v0.13?** Anyone who got this server through Share in an older app holds the
  server's own token: they can connect without limits and manage users. If that is not
  someone you trust, change the token (`edit-foreign --rotate-token`): the server's look
  changes with it, and hubs and your own apps need the new token.

<a id="relays"></a>

## 🔁 Relays (v0.14+)

A relay is a box (usually inside Iran) that the apps connect to instead of the foreign. It
ends the apps' pipes with keys it fetches from the foreign, and carries their streams there
over a pool of its own. Those keys are not the users' own: each is derived from the
user's key and the relay's id (random, new each time a relay is added), so they open no direct connection to the foreign, do not
read anyone's direct sessions and do not work on another relay. The foreign stays the one place that decides:
users, quotas, end dates, devices, traffic and the exit to the internet are all there. The
relay never resolves names and never dials the internet, so a censor's resolver next to it
neither learns the names nor answers them with a block page.

**The relay is blind.** Every stream through a relay carries an inner layer between the app
and the foreign: a fresh X25519 key exchange per stream, authenticated with the user's own
key (which the relay never has), then ChaCha20-Poly1305 records. Where the stream goes, its
bytes and the app's device id travel inside it; the relay passes sealed bytes on. A key
derived for the relay cannot open such a stream, a recorded one cannot be played again, and
each stream's keys are gone when it ends (forward secrecy). The foreign refuses a stream
from a relay without the inner layer. It costs one round trip when a stream opens and 19
bytes per record; on one core it seals about 280 MB/s (2.3 Gbit/s). Direct routes are
unchanged.

    app ──(mimic pipes, the user's key derived for the relay)──▶ RELAY ──(its own pool, the relay key)──▶ FOREIGN ──▶ internet
       └─────────────────────── inner layer (the user's own key): the relay sees sealed bytes ───────────────────────┘

### 1. On the foreign: register the relay

    sudo hedioum-tunnel relays add tehran --host r.example.ir    # prints the relay token
    sudo hedioum-tunnel relays                                   # list
    sudo hedioum-tunnel relays set tehran --host 203.0.113.5 --ports ssh=22,tls=443   # change what the apps dial
    sudo hedioum-tunnel relays show tehran                       # the relay token again
    sudo hedioum-tunnel relays remove tehran                     # the relay's pipes close at once
    sudo hedioum-tunnel users set ali --routes relay             # ali only through relays (all | relay | direct)
    sudo hedioum-tunnel users set ali --relays tehran,tabriz     # which relays ali may come through (all | none | names)

- **Relay token:** `relays add` prints a token with the foreign's address and ports, the
  relay's name and a key of the relay's own (never yours or a user's). It also gives the
  relay a new random id, kept in `relays.json` and sent to the apps with the route; a
  relay from an older `relays.json` gets one when the file is next read. Keep it private: it
  lets the relay fetch the keys derived for it. Removing the relay stops it at once.
- **What the apps are told:** `--host` / `--ip` are what the apps dial to reach the relay
  (behind NAT, the public addresses), `--ports` the relay's public mimic ports (default: the
  foreign's), `--sni` the TLS name the apps send to it. You do not need to know the ports
  yet: the relay box prints the exact `relays set` line after its setup (step 2).
- **`relays set`** changes only the flags you give and keeps the relay's key and id, so the
  relay and its pipes stay up. `--ip ""` clears the extra addresses, `--ports ""` copies the
  foreign's ports again.
- Every user's token (`users show`) and account answer list the relay as a route; apps of
  v0.14 learn a relay added, changed or removed later on their next connect, from the
  foreign's own answer: over the direct route, or through a relay inside the sealed inner
  layer (the relay can neither read nor forge it; an answer that is not sealed is
  ignored). Through a relay the answer names the user's relays only, and no answer ever
  changes the direct route: it comes from the token. So a relay-only user's app follows
  the changes too, as long as one of its relays still works; it needs a new token only
  when none does. Apps older than v0.14
  cannot log in to a relay: they use the token's first route, which must be the foreign.
- **The foreign's own address for the apps:** the domain when there is one, else the address
  in the last relay token (`relays add`, auto-detected or `--public-ip`). It is kept in
  `relays.json` as `direct_host`.
- **Routes per user:** `all` (default: the foreign first, then every relay), `relay` (only
  relays: the token never names the foreign, and the user's key does not open it directly:
  such a connection meets the decoy) or `direct` (never through a relay).
- **Relays per user:** `users add|set NAME --relays a,b` gives a user some relays only;
  `all` (the default for every user, relays added later included) or `none`. Only the
  user's relays get the user's derived key, carry the user and appear in the user's token
  and account answer; another relay refuses the user like a stranger. `users` and
  `users show` list them, and the apps' Users page picks them. Taking a relay from a user
  ends the user's streams through it; `relays remove` takes the relay out of every user's
  list (a user left with none keeps none). The apps learn the change on their next
  connect. `relays add` names the users on every relay that the new relay serves at once.
  The owner's own device users (`owner-…`) are on every relay.
- **Your own token and the relays:** the relay never receives the owner's key. An app
  connected with your own token learns the relays and makes a user of its own for them,
  over the direct route: `owner-` and 4 hex letters of the device (one per device, no
  limits, relays only). Relay routes dial with that user's key (derived for each relay);
  the direct route and all
  management (users, update, restart) keep your key, over the direct route or SSH, never
  through a relay. These users show in `users` and in the apps' Users page as "this
  owner's device"; removing one is fine: that device makes it again on its next connect.
  They are never shared (Share and Show token refuse them). Until it has one (offline, a
  server older than v0.14), the app does not use the relays.
- **Devices and limits** work through a relay exactly as on a direct connection: the app's
  device id travels inside each stream's inner layer, so one phone is one device on either
  route. A relay
  cannot make up devices without end: the foreign keeps at most twice a user's device
  limit (at least 16) of a user's devices behind relays, and 4096 per relay.
- The relay's own connections count as trusted once they log in, like a hub's, so one relay
  carrying many users is never locked out by the SSH penalty.
- Relays live in `/etc/hedioum/users/relays.json` next to the users; the running foreign picks
  changes up within seconds, without a restart. A relays file that cannot be used adds
  and changes nothing, but its removals still apply; `relays remove` works even when the
  users file cannot be read, and says so.

### A relay was seized or is no longer trusted

    sudo hedioum-tunnel relays remove tehran
    sudo hedioum-tunnel users show NAME           # a new token for a relay-only user with no other relay
    sudo hedioum-tunnel users reset-key NAME      # optional: stops the box serving NAME's app at once

- Its pipes to the foreign close at once and its relay token stops working.
- **What it held:** the keys derived for it, never the users' own keys or yours. Nothing
  it holds opens the foreign or reads a user's direct sessions, and the keys do not work
  on another relay.
- **What it can still do:** apps that still list it keep dialing it, and it can still let
  them in (it has their keys for it), though it can no longer carry anything to the
  foreign. Apps drop it at their next connect to the foreign (direct, or through another
  relay of theirs: the foreign no longer names it); a relay-only user with no other relay
  needs a new token (`users show NAME`). Resetting a user's key is only needed to stop the seized
  box serving that user's app before then, not to protect the user's direct sessions: the
  key it held is derived and does not reveal the user's own.
- **Adding a relay again** under the same name (`relays remove`, then `relays add`) is
  safe: it gets a new id, so none of the old box's keys work on it. The apps learn it on
  their next connect; a relay-only user with no other relay needs a new token for it (the
  token names the old id).
- **What it could see:** for each stream, one clear byte (whether it is TCP, UDP, a speed
  test, the account question...), the user's name, the sizes and timing of the sealed
  records, and the app's address. Not where the stream went, not its bytes (plain HTTP
  included), not the device id: those are inside the inner layer, under the user's own key,
  which the relay never had. A recording of that traffic stays sealed later too: each
  stream's keys came from a key exchange and are gone. It never had the users' keys, so it
  saw nothing of their direct routes either.

### 2. On the relay box: set it up

    sudo hedioum-tunnel install
    sudo hedioum-tunnel setup-relay --token RELAY_TOKEN --move-ssh [--persona auto|cpanel|directadmin|devops] [--mimics ssh,tls,...] [--domain r.example.ir] [--public-ip IP]

- The relay wears a persona of its own (its own seed, certificate name and decoys), so it
  does not look like the foreign. The camouflage flags are those of `setup-foreign`.
- At the end it prints the line to run on the foreign, with its name and ports (and its
  host when this setup was given one with `--domain` or `--public-ip`):

      hedioum-tunnel relays set tehran --ports ssh=22,tls=443,postgres=5432

  Run it on the foreign before you hand out tokens. An app learns a later change from the
  foreign's own answer on its next connect, but only if it can still reach the foreign: with a
  wrong port list a relay-only user's app cannot.
  The host given at `relays add` (a name, a CDN, a NAT address) is kept unless the line
  says `--host`.
- **Behind NAT** (a box whose public address is not on its interface): pass `--public-ip`
  with the public address, or set `--host` on the foreign to the name or address the apps
  can reach. Forward the relay's mimic ports from the public address to the box.
- **The pool to the foreign:** 4 pipes when idle (`--min`, at most 4 with the adaptive cap),
  growing under load (pipes carrying 20 Mbit/s or 3 streams each on average) to 24
  (`--max` raises it); the per-pipe cap adapts to the load (32±8, 60±15, then 90±20 Mbit/s, a step
  after 2 s at the cap; one step down per 90 s idle, never below 32), or set a fixed one
  with `--cap MBPS`. A relay's pipes run between two datacenters, a path watched far less
  than a home line, so they favour speed; the apps' own pools and hubs keep their rules.
- **One relay, several foreigns:** `hedioum-tunnel relay-add-upstream --token RELAY_TOKEN
  --name NAME` adds another foreign (it prints its `relays set` line too);
  `relay-remove-upstream NAME` removes one. The key an app logs in with picks the foreign.
- `hedioum-tunnel status` shows each upstream (pipes, traffic, last key sync) and the users
  online. The relay fetches the keys at start and keeps a request open on the foreign,
  which answers it when the users change: a user added on the foreign is known on the
  relay within a second, and the app can connect through it at once. The relay pings its
  pipes to the foreign every 10-15 s: when the foreign goes away, `status` shows the
  upstream down within about 35 s, and the apps' new streams through it fail at once. An
  app whose streams went unanswered for about 20 s asks the server through the relay and,
  when it does not answer, moves to another route or, with none, says that the server does
  not answer through the relay. After an outage the pipes come back spread over the foreign's
  mimics. Nothing an app or a prober does on the relay's ports makes it talk to the
  foreign: a key it does not know meets the decoy at once. It keeps the last list on disk
  (`0600`), so it can restart while the foreign is down.
- **Speed and pipe health:** a pipe whose cap climbed stays warm (one step down per 90 s
  idle), and new streams go where the cap has the most room, so a new download gets full
  speed at once. A pipe whose path goes bad (many segments sent again, or a round trip
  far above the others', read from the kernel on Linux) takes no new streams at once;
  it is replaced only 1-5 min later if it is still bad, on the same port first, at most
  three times an hour per pool, so slowing one flow down teaches a prober nothing.
  Some paths drop ~20% of a TCP flow's packets for its whole life when it carried little
  in its first seconds. A pipe that loses 11% or more over 2 MB (or 15% in two checks in a row, on a
  smaller sample) is flagged for good: no new streams at once; a few seconds on (random) a fresh pipe is dialed, and only then does
  the flagged one drain, closing once its streams end. New streams prefer pipes known
  clean, then young ones; when none has room, a fresh pipe is dialed for the stream
  (the stream waits for it about as
  long as a dial takes on that line, 0.4 to 1.5 s, and only when every other pipe is an old
  one never proven clean; at most 4 a minute, at random gaps); an idle pipe that carried under 3 MB by 20 s old retires on the
  short (random, minutes) lifetime of the other mimics. The flag holds for every pool;
  the rest for the apps' pipes too.
- The relay runs the foreign's sandboxed unit, with no egress rules: it never reaches the
  internet itself.

### CDN in front of a relay (TCP / L4)

A CDN's TCP (L4) forwarding, such as Arvan's, can carry the apps' pipes to the relay: the
apps dial the CDN's edge, the CDN forwards each connection byte for byte to the relay's
mimic ports. Point `relays set NAME --host` at the CDN's name or edge address, with the
ports the CDN listens on.

- Without the PROXY protocol every app seems to come from the CDN's addresses: per-source
  limits then see the CDN as one source.
- With the PROXY protocol (v1 or v2) the relay reads each app's real address from the
  header. The relay takes it the way a foreign behind a front proxy does: a local TCP proxy
  (nginx `stream` with `listen ... proxy_protocol` toward the CDN and `proxy_protocol on`
  toward the relay) in front of the relay's listeners, and `front_proxy` /
  `proxy_protocol: true` in the relay's `/etc/hedioum/hedioum.json` (loopback bind only;
  `edit-foreign` does not edit a relay yet, so set them by hand and restart with
  `systemctl restart hedioum`). SSH has no SNI and is never behind the proxy.
- Paid CDN L4 is an option for owners who pay for it, not a default. The PROXY recipe
  uses the same listeners as a foreign behind a front proxy ([FRONT_PROXY.md](FRONT_PROXY.md)),
  but has not been tried on a live CDN in front of a relay yet.

<a id="dashboard"></a>

## ⚙️ Management Dashboard

To manage servers, view live connection status, or perform lifecycle operations, run the interactive dashboard from your terminal at any time:

    hedioum-tunnel

**Dashboard Capabilities:**
- View active egress pools, per-node endpoints (mimic → target), and live DPI Evasion dynamics (Limits & Jitter).
- Monitor real-time daemon logs for Scale-Up/Down events and bandwidth usage.
- Add, **Edit**, or Remove foreign egress nodes dynamically (edit pre-fills each field with its current value — press Enter to keep it), and **Edit the foreign configuration** in place.
- Run a **Speedtest** or **Probe** endpoints (per-mimic reachability) straight from the menu.
- Perform a safe Self-Update (fetches latest GitHub release).
- Completely Uninstall and purge the daemon.

<a id="docker"></a>

## 🐳 Docker & MikroTik

Hedioum ships as a tiny multi-arch (`amd64/arm64/armv7`) `FROM scratch` image (~17 MB) at
`ghcr.io/hedioum/pool-tunnel`. Run the hub in a container:

    docker run -d --name hedioum --restart unless-stopped \
      --cap-add NET_ADMIN --device /dev/net/tun \
      -v /etc/hedioum:/etc/hedioum ghcr.io/hedioum/pool-tunnel:latest

(SOCKS-only needs neither the cap nor the device.) Write the config first with a one-off
run, e.g. `docker run --rm -v /etc/hedioum:/etc/hedioum ghcr.io/hedioum/pool-tunnel:latest
setup-iran --alias FR --token <PAIRING_TOKEN> --socks-port 40001 --tun --dns`. The image has
no shell, but you still run any subcommand via `docker exec hedioum hedioum-tunnel test
--node FR` (speedtest, probe, edit-node, …); after a config edit, `docker restart hedioum`
to apply.

**On MikroTik/RouterOS** the same image runs inside a RouterOS container — with TUN and
**gateway mode** working. Turn on `--gateway`, then on the router just `mark` the traffic and
`route` it to the container's veth IP to send a **whole LAN** through the tunnel (no per-device
change). Full step-by-step from a bare router: **[docs/MIKROTIK.md](MIKROTIK.md)**.

<a id="build"></a>

## 🛠 Building from Source

If you wish to compile the static binary manually:

    git clone https://github.com/hedioum/Hedioum-Pool-Tunnel.git
    cd Hedioum-Pool-Tunnel
    make build-linux

# Protocol Mimicry (Arsenal & Camouflage)

Hedioum disguises each physical tunnel connection as an ordinary internet
service. A foreign (egress) node can run **several mimics at once**, each on its
own port, and the Iran (hub) node spreads its pool of physical pipes across them
with a **fluctuating, per-install distribution** — so no two deployments show the
same on-wire signature, and the mix drifts over time as the pool scales.

All mimics share one design:

```
[ camouflage handshake ] → [ single-layer auth + crypto ] → [ yamux multiplexing ]
```

Unauthenticated peers (active probes, scanners, a curious browser) are answered
by a **protocol-appropriate decoy**: the real `sshd`, an Apache-shaped web site,
a Postfix/Dovecot-shaped mail dialogue, or a PostgreSQL/MySQL-shaped error, each
failing the way that service fails (a TLS alert and a close after a bad
ClientHello, `400` for plain HTTP on a TLS web port, `530` before STARTTLS, and
so on).

**Known limits.** The decoys are built-in imitations, not the real programs:
their texts follow the real servers but are not byte-verified against every
version, the server's TLS stack is Go's (not OpenSSL's), and a determined prober
with time to compare against real installs can still find differences. For the
strongest camouflage, point a listener's `decoy` at a real service, use the SSH
mimic (its decoy *is* the real sshd), and set a domain so the TLS ports present a
real Let's Encrypt certificate.

---

## The mimics

| Mimic   | Default port | On the wire looks like             | Decoy for unauthorized peers        |
|---------|--------------|------------------------------------|-------------------------------------|
| `ssh`   | 22           | An OpenSSH server                  | The host's **real `sshd`** (banner mirrored byte-for-byte) |
| `tls`   | 443          | An HTTPS web server                | A built-in **Apache-shaped web site** (or a real backend)  |
| `smtp`  | 587          | A mail server doing **STARTTLS**   | A Postfix-shaped SMTP dialogue, before and after STARTTLS |
| `imap`  | 143          | A mail server doing **STARTTLS**   | A Dovecot-shaped IMAP dialogue, before and after STARTTLS |
| `smtps` | 465          | **Implicit-TLS** SMTP submission   | The Postfix-shaped dialogue inside TLS (greets after ~1 s of silence) |
| `imaps` | 993          | **Implicit-TLS** IMAP (IMAPS)      | The Dovecot-shaped dialogue inside TLS (greets after ~1 s of silence) |
| `postgres` | 5432      | PostgreSQL negotiating SSL         | PostgreSQL errors (no `pg_hba.conf` entry, SCRAM failure) |
| `mysql` | 3306         | MySQL 8.0 negotiating SSL          | MySQL errors (`1043`, `3159`, `1045`) |

**STARTTLS vs implicit TLS.** `smtp`/`imap` (587/143) start in *plaintext* and
upgrade to TLS via a `STARTTLS` command — a mail client negotiating STARTTLS is
what a probe sees. `smtps`/`imaps` (465/993) are **TLS from the first byte**
(no plaintext prologue) — the `tls` mimic on the conventional mail-over-TLS
ports, with a mail decoy. Pick whichever your network treats as least suspicious.

### SSH mimic
Presents a real `SSH-2.0-...` banner mirrored **byte-for-byte** from the host's
own `sshd` (SSH binds the banner into its key-exchange hash, so this must match
exactly). Relocate the real `sshd` to a decoy port first (`--move-ssh` moves it
to `--decoy-port`, default 2022); unauthorized probes are proxied there and
complete a genuine SSH handshake. The hub sends its banner and its
authentication in one flight, so a peer that sends only its banner (or an SSH
key exchange) is handed to `sshd` at once and gets sshd's own timing. On
OpenSSH 9.8 and later the foreign exempts loopback from sshd's
`PerSourcePenalties` (a drop-in in `sshd_config.d`), because every forwarded
stranger reaches sshd from 127.0.0.1.
With `--move-ssh` the same `sshd` (same host key) also answers directly on the
decoy port; restrict that port in your firewall if you have another way in.

### TLS mimic
Performs a **real TLS handshake**. With a domain set it presents a real Let's
Encrypt certificate (obtained in the background; handshakes never wait for it).
Without one it uses a self-signed certificate shaped like a Debian/Ubuntu
snake-oil certificate (RSA-2048, the host name, 10 years), generated on first
start.
That TLS session is the *single* crypto layer — there is **no second encryption
inside it**, so throughput stays uniform.

The peer is then authenticated with a **channel-bound token**: an
`HMAC-SHA256(token, serverCertFP ‖ nonce ‖ direction)`. This proves both sides
know the shared token **without ever putting it on the wire**, and because the
HMAC is bound to the live certificate fingerprint, a man-in-the-middle that
terminates TLS with its own cert cannot pass. A wrong token — or a real
browser — fails this check and is served the built-in web page instead.

The **client** side uses [uTLS](https://github.com/refraction-networking/utls)
with the `ClientHello` of the client a real user of that port runs: Chrome on web
ports and panels, a Firefox/NSS (Thunderbird) hello without ALPN on mail ports,
and Go's own hello on database ports. The server certificate is pinned **TOFU**
(trust-on-first-use, warn-only — the token auth is the real gate).

### Hubs of v0.11 and older (`legacy_hubs`)
A current hub is recognized from its first bytes: on SSH its authentication
arrives with its banner, on TLS its ClientHello carries a mark (the session ID is
an HMAC of the ClientHello random under the token; to anyone else it is 32
random bytes). The foreign then answers a stranger with the real service's
timing: sshd's key exchange and the Postfix/Dovecot greeting at once.

Hubs of v0.11 and older send their authentication a round trip later and do
not mark their hello, so for them the foreign waits a little before it treats a
silent peer as a stranger: max(4 RTT, 2 RTO) + 300 ms, between 3 and 8 s. This
grace is controlled by `legacy_hubs` in the foreign's config
(`edit-foreign --legacy-hubs`):

- `auto` (default): kept until 7 days after the last old hub authenticated
  (remembered in `/var/lib/hedioum/legacy-hub`). An update from v0.11 starts
  with the grace (its hubs may still be old); a fresh `setup-foreign` with a
  new token starts without it, since no old hub can know that token. If an old
  hub dials while the grace is off, its first dial goes to the decoy, the
  foreign notices a valid, never-used login on the way, logs a warning and
  re-opens the grace for 7 days (saved at once), so its next dial works. A
  recorded login sent again does not re-open it.
- `on`: always wait (mixed fleets that update slowly).
- `off`: never wait (every hub is current); old hubs then fail on ssh, smtps
  and imaps.

While the grace is on, a banner-only SSH probe gets sshd's key exchange and a
silent client on smtps/imaps gets the greeting after the grace, not at once.

### SMTP / IMAP mimics (STARTTLS)
These emit a plaintext mail-protocol prologue (a Postfix `220 <host> ESMTP
Postfix (Ubuntu)` greeting and EHLO list, or a Dovecot `* OK [CAPABILITY ...]`
greeting) and then upgrade into the **same TLS mimic** described above. The hub
says `EHLO` with its own address literal, as a mail client without a host name
does. A prober that stays in plaintext, or completes STARTTLS and then speaks
SMTP/IMAP inside TLS, gets the mail dialogue (authentication always fails); it
never gets HTTP. For the strongest mail decoy, point the listener's `decoy` at a
real mail server.

---

## Configuring mimics

### Foreign (egress) — declare which camouflages to listen behind

```bash
# SSH + TLS, relocating the real sshd to the decoy port
hedioum-tunnel setup-foreign --mimics ssh,tls --move-ssh

# Everything, custom ports
hedioum-tunnel setup-foreign \
  --mimics ssh,tls,smtp,imap \
  --listen-port 22 --tls-port 443 --smtp-port 587 --imap-port 143 \
  --move-ssh
```

`--mimics all` is shorthand for `ssh,tls`. The command prints the **auth token**
— you need it on the Iran side.

### Iran (hub) — reach a node over one or more mimics

A node has **one local SOCKS port** but may be reached over several endpoints;
the dialer picks among them per new pipe with a fluctuating weighting.

```bash
# One node reachable over ssh + tls + smtp, all at the same foreign IP
hedioum-tunnel setup-iran \
  --alias de1 --target-ip 203.0.113.9 \
  --mimics ssh,tls,smtp \
  --ssh-port 22 --tls-port 443 --smtp-port 587 \
  --socks-port 40001 --token <TOKEN> \
  --profile high-speed
```

The legacy single-endpoint form still works:
`--target 203.0.113.9:22` (implies the `ssh` mimic).

---

## Measuring throughput

`speedtest` opens an **un-shaped** stream to a node's egress and measures real
end-to-end Mbps (bypasses the per-connection bandwidth shaper), so you can verify
a link independent of the pool's DPI-evasion caps:

```bash
hedioum-tunnel speedtest --node de1                    # down + up, 10s each
hedioum-tunnel speedtest --node de1 --dir down          # download only
hedioum-tunnel speedtest --node de1 --mimic tls --seconds 20  # test a specific endpoint
```

BBR + `fq` and 16 MB Yamux windows (both enabled automatically) are what let a
single pipe approach line rate on high-latency links.

---

## Observing which mimics are actually working

Because the pool spreads pipes across mimics with a fluctuating distribution, it
helps to see which are connecting and which are blocked on the current path.

**Probe every endpoint of a node** (dials + pings each mimic end-to-end, reports
latency or the failure):

```bash
hedioum-tunnel probe --node de1
# ✓ ssh    203.0.113.9:22    OK  (61 ms)
# ✓ tls    203.0.113.9:443   OK  (63 ms)
# ✗ smtp   203.0.113.9:587   FAIL: dial tcp ...:587: i/o timeout
```

**Watch live pipe establishment** — the hub logs each new pipe with its mimic:

```bash
journalctl -u hedioum.service -f | grep "pipe established"
# INFO pipe established node=de1 mimic=tls target=203.0.113.9:443
```

On the foreign side, `journalctl -u hedioum | grep "authentic hub connection"`
shows the mimic mix from the egress's point of view.

> Which mimics work is a property of the **network path**, not the tool: a port
> may be blocked upstream, or a DPI box may be hostile to a specific protocol.
> `tls`/`imaps` on 443/993 are usually the safest; `smtp`/`imap` on 587/143 are
> more often blocked or scrutinised. Use `probe` to find out for a given network.

---

## DNS: no leak by design

DNS resolution happens on the **foreign** node, never on the Iran box — provided
the client sends a **domain** (not a pre-resolved IP) into SOCKS:

1. The SOCKS5 ingress reads the destination and, for a domain target, forwards the
   **domain string unchanged** — it never calls a resolver locally.
2. The domain travels through the tunnel to the egress, which resolves it there
   (with the same SSRF vetting applied to the result). Targets on the foreign's
   own addresses are refused too: from the host itself they arrive over the
   loopback interface, which the host firewall accepts unconditionally, so they
   would expose services the firewall hides from the internet. Open a panel that
   runs on the exit server directly, not through that server's tunnel.
3. UDP DNS queries (port 53) ride the UDP-associate path and are likewise
   forwarded to the resolver from the foreign side.

So configure Xray/X-UI for **remote DNS** (e.g. `"domainStrategy": "AsIs"` and a
DNS server reached *through* the proxy). If Xray resolves names locally before
handing an IP to SOCKS, that lookup leaves the Iran box directly — that is a
client-side leak the tunnel cannot prevent.

**Verify no leak** from the hub:

```bash
# remote DNS (domain sent to us) — no local lookup:
curl --socks5-hostname 127.0.0.1:40001 https://example.com
# contrast with local resolution (leaks the query on the hub):
curl --socks5           127.0.0.1:40001 https://example.com
# and confirm nothing queries 53 outside the tunnel:
sudo tcpdump -ni any port 53
```

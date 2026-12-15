# Protocol v2: design note (needs the owner's decision)

The core audit found a few issues that cannot be fixed without changing the
bytes on the wire. Every fix in the `fix/core-audit` branch keeps the v0.11
wire format, so old hubs and new foreigns (and the other way round) still
talk. This note collects the rest, proposes one versioned change for all of
them, and lists what has to be decided.

## Items

| ID | Today | Proposal |
|---|---|---|
| S2 | SSH mimic: both directions derive keys with the same HKDF info from their own salt; no forward secrecy. (Done without a wire change: the client refuses a server salt equal to its own, which closes the reflection.) | Info strings `hedioum-aead-v2-c2s` / `-s2c`; both salts in both keys (`salt = saltC ‖ saltS`); an ephemeral X25519 share next to each salt, mixed into the HKDF input, for forward secrecy. |
| D10 | The filter is now kept across restarts (`/var/lib/hedioum/replay`) and remembers salts for 30 days (at most 300 000 entries; when full it forgets the oldest first and logs it). The auth carries no time, so a login recorded more than 30 days ago (or pushed out of a full filter) still passes the auth check again. The replayer cannot use the session (it lacks the token), but the server's answer shows it is a tunnel. | Put a coarse authenticated epoch (e.g. hour number) in the auth frame / TLS proof, accept ±1 epoch, and keep the filter for 3 epochs. A restart then forgets nothing that is still acceptable. No clock sync beyond ±1 h. |
| D9 | TLS mimic: first client record is always 56 bytes of plaintext (78 on the wire), the server's ack always 32. | v2 auth message = magic ‖ nonce ‖ HMAC ‖ len-prefixed random padding, total drawn from the size distribution of a browser's first HTTP/2 request (≈ 300-700 bytes); ack padded the same way to a response-like size. Go's TLS stack does not expose record padding, so padding must be in the payload. |
| D3 (b) | SSH mimic sends a banner and then random-looking bytes, never a KEXINIT. (D3 (a), the banner-only probe, is fixed.) | Run a real SSH key exchange with `x/crypto/ssh` and carry yamux in a `session` or `direct-tcpip` channel; authenticate with the token as a public-key/HMAC user auth. The wire is then plain SSH; cost is SSH's framing and window. This is the largest item and could be a separate mimic type (`ssh2`) instead of a replacement. **First flight (since round 2 of the core fixes):** a current hub writes its banner, salt and auth in one segment before the server's banner arrives, so the foreign can hand a banner-only or KEXINIT-sending stranger to sshd at once (sshd's own timing). OpenSSH sends its banner alone and its KEXINIT only after reading the server's banner, so "bytes after the banner line in the client's first segment" is a one-packet rule for the new hub; before, telling the mimic from SSH needed the stateful view of D3 (b) (no KEXINIT ever). The trade-off was taken on purpose: the old two-step send needs a timer on the server, and every timer showed up in active probes (round-1 and round-2 verification). It ends with D3 (b), where the first flight is a real KEXINIT. With `legacy_hubs off` a path that splits the flight after the banner line sends the hub to sshd (no recovery); in `auto` the decoy-path check re-opens the grace. |
| D6 | Server TLS is Go `crypto/tls` (Go's ServerHello and extension order) under `Server: Apache`. | Not a wire-format change but a persona decision: (a) make the default TLS persona one whose real stack is Go (Caddy, Grafana, Prometheus, a registry), or (b) document "front with a real nginx/Apache" (the front-proxy support from PR #49) as the recommended setup. Measure JA4S against real servers first. |
| D8 (rest) | Per-port ClientHello is done (Chrome / Firefox-NSS without ALPN / Go). | Optional: an OpenSSL-like hello for mail and database ports (Postfix, psql, mysql are OpenSSL). uTLS has no ready OpenSSL parrot; it needs a hand-written spec. |
| D14 | Default 10 TCP + 2 UDP pipes 500 ms apart to one IP; every persona opens 10 listeners. | Pool side (`internal/pool`, coordinated with the pool work): smaller default, randomized warm-up. Persona side: vary listener count per install. Not a wire change. |

## How to version

- **SSH mimic:** the client salt is 32 random bytes. v2 clients send a
  different-length first message (salt ‖ X25519 share = 64 bytes). A v2 server
  tries v2 first and falls back to v1 when the auth frame does not open under the
  v2 key; a v1 server cannot read a v2 client. So the order is: update every
  foreign, then the hubs. A config flag `protocol: 1|2` per node lets the hub
  stay on v1 for foreigns that are not updated yet.
- **TLS mimic:** v2 uses a different MAGIC (`HEDIOTL2`) and a length-prefixed,
  padded message. A v2 server reads the first 8 bytes and branches; a v1 server
  only knows `HEDIOTLS` and hands a v2 client to the decoy. Same order: foreign
  first, then hubs, with the same per-node flag.
- The pairing token can carry the protocol version so a new hub picks the right
  one automatically.

## Decisions needed

1. Do S2/D9/D10 together as v2 (one rollout), or separately?
2. D3 (b): replace the SSH mimic, or add a protocol-complete `ssh2` mimic next to it?
3. D6: change the default TLS persona to a Go-native one, or recommend fronting?
4. Minimum supported foreign version for hubs after v2 (how long to keep v1).

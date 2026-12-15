# Handing outgoing traffic to a local proxy (egress upstream)

By default a foreign node dials every destination itself ("freedom"). With
`egress_upstream` set, it instead hands each TCP stream and each UDP datagram to a
**SOCKS5 proxy** you run next to it, for example a `socks` or `mixed` inbound of 3x-ui /
Xray listening on `127.0.0.1`. The proxy's own routing rules then decide what goes
direct and what goes through WARP or another outbound.

```
user -> inbound (Iran) -> outbound (Iran) -> hub -> foreign -> 127.0.0.1 inbound -> outbound (foreign)
```

## Turn it on

```
hedioum-tunnel edit-foreign --egress-upstream 127.0.0.1:10808     # SOCKS5, TCP and UDP
hedioum-tunnel edit-foreign --egress-upstream ''                  # back to direct
```

`setup-foreign` takes the same flags. In the menu: **Advanced Settings -> Outgoing
traffic**. Off by default. `socks5://IP:PORT` is accepted too.

- The address must be an **IP literal on this host** (`127.0.0.1`, `::1`, any loopback
  address). A name is refused: it would be resolved outside the checks below. The hop to
  the proxy is plain SOCKS5 without a password, so the proxy should listen on loopback
  only. A proxy on another host needs `--allow-remote-upstream`; then the destinations
  and the traffic cross the network between the two unencrypted.
- The rule is checked when the setting is saved and again when the daemon starts: a
  hand-edited config with a remote address stops the daemon instead of running with it.

## Behaviour

- **Fails closed.** If the proxy is down or refuses, the connection fails and the UDP
  datagram is dropped. Nothing falls back to a direct connection, so traffic meant for
  WARP never leaves with the server's own address.
- **The SSRF gate stays.** Loopback, private, link-local, CGNAT and the other special
  ranges are refused before the proxy is asked, for TCP and UDP.
- **The proxy gets the vetted address, not the name.** The foreign resolves a name once,
  checks every answer, and hands the proxy that IP. If the proxy were given the name it
  would resolve it again, and a name that answers with a public address the first time
  and `127.0.0.1` the second (DNS rebinding) would reach this server's own services.
  Consequences:
  - `egress_ip_mode` still chooses which address family of a name is used (default
    IPv4; `dual` prefers IPv4 and falls back to IPv6; `ipv6`). `egress_bind_ip` does not
    apply: the proxy chooses the source address.
  - Domain rules in the proxy's routing see an IP. To route by domain anyway, turn on
    **sniffing** on the proxy's inbound (Xray: `"sniffing": {"enabled": true,
    "destOverride": ["http", "tls", "quic"], "routeOnly": true}`): it reads the name from
    the TLS / HTTP / QUIC headers and routes by it without resolving it again.
- **Sending names (opt-in, TCP only).** `--egress-upstream-names` sends TCP destinations
  to the proxy as names, so its domain rules match without sniffing. The foreign still
  vets the name first, but the proxy resolves it again, so **the proxy must refuse
  private and loopback addresses itself**, for example in Xray:

  ```json
  { "type": "field", "ip": ["geoip:private"], "outboundTag": "block" }
  ```

  with a `blackhole` outbound tagged `block`, as the first routing rule. UDP always uses
  the vetted address (replies are matched against it, see below).
- **UDP** uses SOCKS5 `UDP ASSOCIATE`. The proxy has to support it (Xray's `socks` /
  `mixed` inbound does when `udp` is enabled on it). Each tunnel UDP stream opens one
  association on the proxy, on its first datagram, and uses it for every destination of
  that stream (so the mapping is the same as without a proxy). While it opens, up to 32
  datagrams wait; if it fails, datagrams are dropped for 2 seconds before the next try.
  A reply is passed back only when its source is an address the stream sent to;
  replies from any other address, with a non-zero reserved field or fragmented, are
  dropped. The relay must be on the proxy's own address.
- **Name lookups** for the destinations still leave the foreign directly (to its system
  resolver), as without a proxy; only the connections go through the proxy.

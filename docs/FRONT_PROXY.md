# Sharing a port with the tunnel

The foreign egress listens and the Iran hub dials it, and the best port for that is 443.
But 443 is often wanted for something else on the same server too: a panel, user
configs, a website. Two ways let them share the port. Both route by the TLS **SNI** and
never terminate TLS; both are off unless you turn them on, and nothing changes for an
existing install.

| | native pass-through | front proxy (nginx / HAProxy) |
| --- | --- | --- |
| who owns 443 | Hedioum | nginx or HAProxy |
| extra software | none | nginx `stream` + `ssl_preread`, or HAProxy |
| set up with | `edit-foreign --sni-passthrough` | `edit-foreign --front-proxy`, then `front-proxy` prints the config |

What a client sees stays the same as without sharing: a client with the tunnel SNI and
the token gets the tunnel; a client with the tunnel SNI (or no SNI) but no token gets
Hedioum's real TLS certificate and decoy page. Only the names you route elsewhere reach
your other service.

Only implicit-TLS mimics can share a port (`tls`, `https-alt`, `smtps`, `imaps`,
`docker`, `grafana`, `prometheus`, `cpanel`, `whm`, `webmail`, `directadmin`). SSH and the
STARTTLS mimics (`smtp`, `imap`, `postgres`, `mysql`) start in plaintext, so there is no
SNI to route on; they keep their own ports.

The tunnel SNI is the foreign's `--tls-servername` (or the `--domain` when no SNI is
set). It must not be a name your other service uses. With a Let's Encrypt domain the
tunnel SNI must be that domain (see [Let's Encrypt](#lets-encrypt)).

## Native pass-through (no nginx)

Hedioum keeps the public port, reads the ClientHello and forwards connections whose SNI
you list, raw and unmodified, to a local backend that does its own TLS:

```
hedioum-tunnel edit-foreign --sni-passthrough 'panel.example.com=127.0.0.1:2053'
hedioum-tunnel edit-foreign --sni-passthrough 'panel.example.com=127.0.0.1:2053,*=127.0.0.1:8080'
hedioum-tunnel edit-foreign --sni-passthrough 'https-alt:panel.example.com=127.0.0.1:2053'
hedioum-tunnel edit-foreign --sni-passthrough ''        # off
```

- Each entry is `[TYPE:]SNI=HOST:PORT`; TYPE is the mimic whose port is shared (default
  `tls`). `*` means any SNI other than the tunnel's.
- The tunnel SNI, the `--domain`, ClientHellos without SNI and anything that is not TLS
  always stay with Hedioum. A listed SNI whose backend is down is served by Hedioum too.
- The backend sees `127.0.0.1` as the client address (no PROXY header is sent).
- Check every hub's SNI first (`edit-node --tls-servername`, or the token from
  `pairing-token`): a hub that sends a name other than the foreign's tunnel SNI is sent
  to the backend under `*` (or a listed name), and only that mimic stops working. The
  same holds after you change the tunnel SNI later.
- The tunnel's own traffic is not changed in any way; only connections with a listed SNI
  take the other path.

## Front proxy (nginx / HAProxy)

nginx or HAProxy owns the public port. The chosen Hedioum listeners move to a local port
on 127.0.0.1; their public port does not change, so the hub keeps dialling the same port
and the pairing token stays the same. The local port is `20000 + port % 10000`
(443 -> 20443, 8443 -> 28443, 2083 -> 22083): below Linux's default ephemeral port range
(32768-60999), where an outgoing connection could hold it when Hedioum restarts (you are
warned if your kernel's range covers it). Choose it yourself with
`--front-proxy-local TYPE=PORT` if it is taken.

```
hedioum-tunnel edit-foreign --tls-servername cdn.example.com --front-proxy tls
hedioum-tunnel front-proxy --kind nginx                            # or --kind haproxy
hedioum-tunnel front-proxy --kind nginx --backend 127.0.0.1:10001  # your other service
```

| flag (edit-foreign) | what it does |
| --- | --- |
| `--front-proxy TYPE[,TYPE]` or `all` | puts these mimics behind the proxy |
| `--front-proxy-off TYPE[,TYPE]` or `all` | takes them out again (back on their public port) |
| `--front-proxy-local TYPE=PORT` | sets the local port yourself |
| `--proxy-protocol` | the listeners require a PROXY header from the proxy (only adds the client address to Hedioum's log) |
| `--bind IP` | the local address the listeners bind to (default 127.0.0.1) |

`--proxy-protocol` is refused unless the bind address is loopback: on a public address it
would drop every client that reaches the listener directly. Keep it off unless you want
the client address in the log; if you turn it on, the proxy must send the header too.

`front-proxy` only prints; it never edits the proxy's files. **Without `--backend`, the
printed default route goes to Hedioum as well**, so the port behaves exactly as it did
when Hedioum owned it. Replace that default with your other service (or pass
`--backend HOST:PORT`, or `--backend 443=HOST:PORT,8443=HOST:PORT` per port). Do not
leave a default that points at nothing: every client without the tunnel SNI would then
get its connection closed without a TLS answer, which is easy to spot.

The printed configuration listens on IPv4 and IPv6 (`listen 443; listen [::]:443;` for
nginx, `bind :::443 v4v6` for HAProxy); drop the IPv6 part if the host has no IPv6. Its
timeouts (10 minutes) keep idle tunnel pipes open.

On the hub nothing changes except that it must send the tunnel SNI:

```
hedioum-tunnel edit-node --alias NAME --tls-servername cdn.example.com
```

(or re-pair with the token from `hedioum-tunnel pairing-token` on the foreign).

### nginx

```
stream {
    # tls: public port 443 -> Hedioum listener 127.0.0.1:20443
    map $ssl_preread_server_name $hedioum_443 {
        cdn.example.com  127.0.0.1:20443;   # the tunnel
        default  127.0.0.1:10001;   # your other service
    }
    server {
        listen 443;
        listen [::]:443;
        ssl_preread on;
        proxy_pass $hedioum_443;
        proxy_connect_timeout 5s;
        proxy_timeout 10m;
    }
}
```

If a stream server already listens on 443 with `ssl_preread`, do not add a second one:
add the tunnel line to its map. `proxy_protocol on;` sends the PROXY header to every
upstream of that server, so your other service must accept it as well. Then
`nginx -t && systemctl reload nginx`.

### HAProxy

```
frontend hedioum_443
    bind :::443 v4v6
    mode tcp
    timeout client 10m
    tcp-request inspect-delay 5s
    tcp-request content accept if { req_ssl_hello_type 1 }
    use_backend hedioum_tls if { req_ssl_sni -i cdn.example.com }
    default_backend other_443

backend hedioum_tls
    mode tcp
    timeout connect 5s
    timeout server 10m
    server s1 127.0.0.1:20443          # add send-proxy with --proxy-protocol

backend other_443
    mode tcp
    timeout connect 5s
    timeout server 10m
    server s1 127.0.0.1:10001
```

### Sharing an SNI with a real service (route by source IP)

SNI routing needs the tunnel to have its own SNI. If the tunnel should use the **same**
name as a real service on that port, the proxy cannot tell them apart by SNI, but it can
by who connects: the tunnel's peer is your own Iran hub, with a known address.

```
hedioum-tunnel front-proxy --source-ips 203.0.113.10 --kind haproxy --backend 127.0.0.1:10001
```

nginx gets a `map $remote_addr` whose default is the SNI map (which then no longer names
the tunnel); HAProxy gets `use_backend ... if { src ... }` instead of the SNI rule. Only
exact addresses are accepted (IPv4 or IPv6, no ranges). Name the real service with
`--backend`: without it, clients that are not on the list still reach Hedioum and routing
by source changes nothing. `--source-ips` needs at least one listener behind the front
proxy; the command stops with an error otherwise. Menu: **Advanced Settings** > "Share an
SNI with a real service: proxy config routed by the hub's IP" (it asks for the same values
and prints the same configuration).

Know the trade-offs before you use it (the command prints them as warnings too):

- **Everything from a listed address goes to the tunnel.** The proxy cannot tell the hub's
  tunnel pipes from anything else the hub host sends to that port, so a browser, a
  monitor or a panel client on the hub that uses the real service through these ports
  breaks.
- **One name, two TLS servers.** The same IP, port and SNI answer with Hedioum's TLS to the
  hub and the real service's TLS to everyone else. Someone who can connect from the hub's
  address, or compare what both sides see, can notice the difference. Let's Encrypt's
  TLS-ALPN-01 check arrives from Let's Encrypt's addresses, so it reaches the real
  service: if Hedioum has its own certificate for that name, keep port 80 (HTTP-01) on
  Hedioum's HTTP decoy or forward `/.well-known/acme-challenge/` to it.
- **A changed hub address fails silently.** If the hub's outgoing address changes (a new
  IP, NAT, a second uplink), its pipes reach the real service and fail. Update the list
  and reload the proxy. It only works when the hub reaches the proxy directly, not through
  a CDN or a relay.

### Firewall

Hedioum opens the ports on the host firewall (ufw, firewalld or iptables) every time
the service starts. With a front proxy on the same host it keeps opening the public ports
(443, 8443, ...) and the HTTP decoy port 80, not the local ones, so an iptables-only host
still works after a reboot. With `--bind` set to a non-loopback address (a proxy on
another host) it opens the local listener ports instead.

### Menu

**Advanced Settings** (foreign menu 7) > **Front proxy (nginx / HAProxy shares a port
such as 443)**, shown as ON or OFF:

- **Choose which mimics go behind the proxy**: tick the mimics; it asks for the tunnel
  SNI if none is set and whether your proxy sends the PROXY protocol (default no), then
  saves, restarts and prints the nginx and HAProxy configs.
- **Show the nginx / HAProxy config**
- **Remove the front proxy (every listener back on its public port)**: afterwards remove
  the Hedioum entries from nginx / HAProxy, since the listeners own their ports again.

## Let's Encrypt

With `--domain`, Hedioum gets its certificate through ACME: TLS-ALPN-01 on port 443 with
the domain as SNI, or HTTP-01 on port 80.

- The tunnel SNI must be the domain (edit-foreign refuses anything else while a front
  proxy is in use), so the proxy routes the domain, and its TLS-ALPN-01 check, to Hedioum.
- HTTP-01 needs port 80. Leave it to Hedioum's HTTP decoy, or, if your web server owns
  port 80, move the decoy (`--http-decoy-port 8081`) and forward
  `/.well-known/acme-challenge/` to it.
- Native pass-through never routes the domain away, so ACME keeps working there as is.

## Going back

`edit-foreign --front-proxy-off all` (or the menu's Remove) and remove the Hedioum entries
from the proxy; `edit-foreign --sni-passthrough ''` turns the native mode off.

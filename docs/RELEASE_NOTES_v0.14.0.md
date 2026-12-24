# Hedioum v0.14.0

The relay release. You can now put a server inside the country between your apps and your
foreign server. It carries the traffic and cannot read it. Your own server can also be
updated and restarted from the app without its SSH login, and connections cope better with
lines that drop packets.

## Relays

- **A relay box** (`setup-relay`) stands between the apps and the foreign server. Users,
  limits and the exit to the internet stay on the foreign server.
- **The relay is blind.** Every stream through it has its own encryption between the app and
  the foreign server. The relay sees the user's name, the app's address, one byte for the
  kind of stream, and sizes and timing. It does not see the destination or the content, and
  it never looks up a name.
- **A seized relay does not give your keys away.** For each user it holds a key that works
  on that relay only. The owner's key never goes to a relay.
- **Choose who uses which relay:** `users add|set NAME --relays a,b|all|none`, or the
  Users page. Manage relays with `relays add|list|show|set|remove`.
- Setup, and what to do if a relay is seized: [the relay guide](https://github.com/hedioum/Hedioum-Pool-Tunnel/blob/main/docs/SERVER.md#relays)
  ([فارسی](https://github.com/hedioum/Hedioum-Pool-Tunnel/blob/main/docs/SERVER.fa.md#relays)).

## In the apps

- **Route:** Auto, Direct, or a relay by name. Auto stays on the route that works and moves
  to another when it stops (about 35 seconds in our tests).
- **Update and Restart** your own server through the tunnel. An update that does not come
  back within 3 minutes is undone by the server itself.
- **Speed test:** a countdown shows when you can test again.
- **Kill switch:** if the lock cannot be applied, the connection ends with an error. Before,
  it went on without the lock.

## Connections

- Some networks drop about 20% of the packets of a connection that was quiet in its first
  seconds, for as long as it lives. Hedioum now notices such a connection, stops using it for
  new traffic and opens a fresh one. An upload that is already running on it can still be
  slow or fail.
- Uploads on a slow line are no longer cut after 10 seconds of waiting.
- Servers with up to 2 GB of RAM size their TCP buffers to their memory, so many busy
  connections do not slow each other to a crawl.

## Upgrade notes

- **Without a relay**, update servers and apps in any order. v0.13.1 apps keep working with
  a v0.14.0 server.
- **With a relay**, the foreign server, the relay and the apps all need v0.14.0. Older apps
  use the direct route.
- **Servers on v0.13 or older** need one update the old way first: `hedioum-tunnel update`,
  or Update in the app over SSH. After that, Update works through the tunnel.
- On servers with up to 2 GB of RAM, the service writes `/etc/sysctl.d/99-hedioum-tcp.conf`.
- Docker images: `:0.14.0` and `:latest`.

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
   `hedioum 0.14.0`.

2. Check your file against the manifest:

   ```bash
   sha256sum Hedioum-0.14.0.dmg            # Linux; on macOS: shasum -a 256 FILE
   grep '"Hedioum-0.14.0.dmg"' hedioum-manifest.json   # its line shows the sha256
   ```

   On Windows: `Get-FileHash .\hedioum-client-0.14.0-windows-x64-setup.exe`. It prints
   the SHA-256 in capitals; the two values must be the same, ignoring case.

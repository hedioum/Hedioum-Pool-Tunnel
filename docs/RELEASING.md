# Releasing

One tag makes one GitHub release with the server and every client, at one version.

## Once

- The secrets in [UPDATES.md](UPDATES.md): `MINISIGN_SECRET_KEY` (and
  `MINISIGN_PASSWORD` if the key has one), and the four Android release key secrets.
  Without them the release workflow stops before it publishes anything.
- `packaging/minisign.pub` holds the public key. Every client build embeds it.

## Each release

1. Choose the number. It must be above the last server release (v0.11.1 at the time
   of writing). Servers and `install.sh` compare it with `releases/latest`, and a lower
   number would never reach them.
2. `scripts/set-version.sh X.Y.Z`, then commit. It writes `VERSION`, the client's
   default version, the pubspec version with the next Android build number, and the
   server's `AppVersion`. `scripts/set-version.sh --check` (also run in CI) shows any
   place that disagrees.
3. Push the commit, then the tag `vX.Y.Z`. `.github/workflows/release.yml` then runs these
   jobs:
   - `check`: the tag equals `VERSION`, every place agrees, and the server's
     `AppVersion` is the tag.
   - `server`: race tests, then `hedioum-tunnel`, `hedioum-tunnel-arm64` and
     `hedioum-tunnel-armv7`. `install.sh` and the servers' self-update use these exact
     names.
   - `android`: two APKs with the release signature. A debug signature fails the job.
   - `linux`: deb, rpm and tar.gz for amd64 and arm64, built on Ubuntu 22.04.
   - `macos`: the universal dmg.
   - `windows`: the Inno Setup installer `hedioum-client-X.Y.Z-windows-x64-setup.exe`.
   - `publish`: the only job with write access and the signing key. It checks that every
     file is there and writes `SHA256SUMS` over all of them. It writes and signs
     `hedioum-manifest.json` with `scripts/sign-release.sh`. It uploads everything to a
     draft and publishes the draft last, so `releases/latest` never points at a
     half-filled release.
4. `docker-publish.yml` runs on the same tag. It pushes `:X.Y.Z` and, for a release
   without a pre-release part, `:latest`.

## Pre-releases

A tag like `vX.Y.Z-beta.1` becomes a GitHub pre-release. `releases/latest` skips
pre-releases, so `install.sh`, the servers' self-update and the apps' update check keep
the last full release. Testers install a pre-release by hand from its page. Docker does
not move `:latest` for it.

## After the release

- `internal/client/provision.go` pins the server that the apps install on a new server
  (`serverVersion` and a SHA-256 per architecture). The checksums exist only after the
  server is built, so the apps of release N install the server of the release before.
  That works because the server accepts clients one protocol version apart. After
  publishing, copy the three lines for `hedioum-tunnel`, `-arm64` and `-armv7` from the
  release's `SHA256SUMS` into `serverAssets`. Set `serverVersion` to the new number and
  commit, so the next release installs this server.
- To mark a release critical, or to sign it again, run `sign-release.yml` by hand with
  the tag. It replaces the manifest and its signature.

## The per-platform workflows

`android.yml`, `linux.yml`, `client.yml` (macOS) and `windows.yml` test pull requests
and their branches, and keep their builds as workflow artifacts. They never publish a
release; only `release.yml` does.

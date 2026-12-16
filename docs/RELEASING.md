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
2. Write `docs/RELEASE_NOTES_vX.Y.Z.md`. The release job uses it as the release's text;
   without it the text is GitHub's generated list of changes.
3. `scripts/set-version.sh X.Y.Z`, then commit. It writes `VERSION`, the client's
   default version, the pubspec version with the next Android build number, the
   server's `AppVersion` and, for a release without a `-pre` part, the download buttons
   in the four READMEs (they link to this release's files, so push the tag soon). `scripts/set-version.sh --check` (also run in CI) shows any
   place that disagrees.
4. Push the commit, then the tag `vX.Y.Z`. `.github/workflows/release.yml` then runs these
   jobs:
   - `check`: the tag equals `VERSION`, every place agrees, and the server's
     `AppVersion` is the tag.
   - `server`: race tests, then `hedioum-tunnel`, `hedioum-tunnel-arm64` and
     `hedioum-tunnel-armv7`. `install.sh` and the servers' self-update use these exact
     names. The manifest lists them too, as `server-linux-amd64`, `-arm64` and `-armv7`,
     for the apps' server setup.
   - `android`: two APKs with the release signature. A debug signature fails the job.
   - `linux`: deb, rpm and tar.gz for amd64 and arm64, built on Ubuntu 22.04.
   - `macos`: the universal dmg.
   - `windows`: the Inno Setup installer `hedioum-client-X.Y.Z-windows-x64-setup.exe`.
   - `publish`: the only job with write access and the signing key. It checks that every
     file is there and writes `SHA256SUMS` over all of them. It writes and signs
     `hedioum-manifest.json` with `scripts/sign-release.sh`. It uploads everything to a
     draft and publishes the draft last, so `releases/latest` never points at a
     half-filled release.
5. `docker-publish.yml` runs on the same tag. It pushes `:X.Y.Z` and, for a release
   without a pre-release part, `:latest`.

## Pre-releases

A tag like `vX.Y.Z-beta.1` becomes a GitHub pre-release. `releases/latest` skips
pre-releases, so `install.sh`, the servers' self-update and the apps' update check keep
the last full release. Testers install a pre-release by hand from its page. Docker does
not move `:latest` for it.

## After the release

- Nothing to change for the server the apps install. An app sets up or updates a server
  with the server program of its own release. The server downloads the release's
  `hedioum-manifest.json` and its signature and returns both over SSH; the app never
  contacts GitHub itself. The app checks the signature with its built-in key, checks that
  the signed version is its own, and takes the SHA-256 of
  `server-linux-amd64`, `-arm64` or `-armv7` from the manifest. The server then downloads
  the program and checks its SHA-256 before it runs it. A manifest that does not verify
  stops the setup.
- The pin in `internal/client/provision.go` (v0.11.1 with its checksums) is only the
  fallback for a build without the release key, or for a version with no release, such
  as a development build. It never needs an update.
- To mark a release critical, or to sign it again, run `sign-release.yml` by hand with
  the tag. It replaces the manifest and its signature.

## The per-platform workflows

`android.yml`, `linux.yml`, `client.yml` (macOS) and `windows.yml` test pull requests
and their branches, and keep their builds as workflow artifacts. They never publish a
release; only `release.yml` does.

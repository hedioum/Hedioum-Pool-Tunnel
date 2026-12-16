# Updates of the apps

The Android, Linux, macOS and Windows apps update themselves from the GitHub
releases of this repository. One version number and one release carry the server and all
clients.

## How it works

- Every release has a small signed file, `hedioum-manifest.json`, with its signature
  `hedioum-manifest.json.minisig` (minisign, Ed25519). The manifest names each app file
  with its SHA-256 and size.
- The apps carry the **public** key. They download the manifest from
  `https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/latest/download/`, check the
  signature, and install only a file whose size and SHA-256 match it. The signature's
  trusted comment must be exactly `hedioum <version>`.
- A build without the public key has updates turned off (the status says `enabled: false`).
  Nothing is ever installed unchecked.
- The apps install only a version above the running one. The single exception is a
  rollback to exactly the version recorded before the last update.
- Requests are a plain GET without a query string, cookies or IDs, with a generic
  User-Agent. They go through the tunnel while connected and directly while disconnected.
- **Linux:** the service downloads into `/var/lib/hedioum-client/update` (root only). It
  installs with `apt-get`/`dpkg`, `rpm -U` or the tar.gz's `install.sh`, in a separate
  systemd unit. It also downloads the running version's own signed package, so the user
  can go back.
- **macOS:** the service mounts the dmg privately, replaces `/Applications/Hedioum.app`
  and its own program, and keeps the old app for a rollback. An app kept anywhere else is
  not updated.
- **Windows:** the service downloads into `%ProgramData%\Hedioum\update` (system and
  administrators only) and runs the verified Inno Setup installer silently, outside its own
  process tree, with its temporary files in that folder. The installer stops the service
  (a live connection stays under the kill switch), replaces the program and starts the new
  service, which connects again. It also downloads the running version's own installer, so
  the user can go back. The installer closes the window; the new service opens it again as
  the tray icon for whoever had it open. Only a copy installed by the installer (in
  `Program Files\Hedioum`, with its uninstall entry) updates itself; x64 only.
- **Servers set up by the apps:** the manifest also names the server program
  (`server-linux-amd64`, `-arm64`, `-armv7`). An app installs or updates a server with
  the program of its own release, checked against this signed manifest (see
  [RELEASING.md](RELEASING.md)).
- **Android:** the service downloads and verifies the APK. The user installs it with
  Android's installer. Nothing is installed automatically.

## What the owner must create (once)

1. **The key pair.** On an offline or trusted machine with minisign 0.11 or newer:

   ```
   minisign -G -p minisign.pub -s minisign.key
   ```

   Give it a strong password when asked. Use `-W` instead only if you accept a key without
   a password.

2. **The public key in the repository.** Commit `minisign.pub` as
   `packaging/minisign.pub`. The build scripts read its second line and embed it with
   `-ldflags "-X github.com/hedioum/Hedioum-Pool-Tunnel/internal/update.PublicKey=…"`:
   - `apps/mobile/build-go.sh`, which `apps/mobile/build-apk.sh` calls
   - `scripts/build-linux.sh`
   - `apps/macos/build.sh`
   - the Windows build step

   The release is built by `release.yml` with these same scripts; the per-platform
   workflows (`android.yml`, `linux.yml`, `client.yml`, `windows.yml`) use them only to
   test pull requests.

   `HEDIOUM_UPDATE_KEY=RW…` in the environment overrides the file.

3. **Two GitHub secrets** (Settings → Secrets and variables → Actions):
   - `MINISIGN_SECRET_KEY`: the whole content of `minisign.key`, both lines
   - `MINISIGN_PASSWORD`: its password; leave it out for a key made with `-W`

   `release.yml` uses them in its `publish` job, and `sign-release.yml` when you sign a
   release again by hand. Optionally, put them in an environment with a required reviewer
   and add `environment: <name>` to those jobs.

4. **The offline backup.** Keep `minisign.key` and its password in two offline places,
   for example an encrypted USB stick in one place and the password on paper in another.
   Never put them on a server or in the repository. Without this key, installed apps
   cannot be updated again: users would have to install a new version by hand. If the key
   leaks, anyone who can serve files in place of GitHub can sign an update. To replace the
   key, publish a release built with the new public key and signed with the old key, then
   sign from then on with the new one.

5. **The Android signing key.** The system installer updates an app only with an APK
   signed by the same key as the installed one, so every release APK must carry one
   fixed key. Create a release keystore and keep it offline like the minisign key, with two
   backups:

   ```
   keytool -genkeypair -v -keystore hedioum-release.jks -keyalg EC -groupname secp256r1 -validity 10000 -alias hedioum
   ```

   Then add four GitHub secrets, which the `android` job of `release.yml` uses (and
   `android.yml`, for signed test builds):
   - `ANDROID_KEYSTORE_BASE64`: the keystore file in base64, `base64 -w0 hedioum-release.jks`
   - `ANDROID_KEYSTORE_PASSWORD`: the keystore's password
   - `ANDROID_KEY_ALIAS`: the key's alias (`hedioum` above)
   - `ANDROID_KEY_PASSWORD`: the key's password (the same as the keystore's, for a
     keystore made as above)

   The job decodes the keystore into its temporary folder, never prints a secret, shows the
   signer's certificate of each APK, and shreds the keystore at the end, also when the job
   fails. If the keystore secret is set but another one is missing, the job fails rather
   than sign with the wrong key.

   `android/app/build.gradle.kts` signs release builds with the key from the environment
   (`ANDROID_KEYSTORE_FILE`, `ANDROID_KEYSTORE_PASSWORD`, `ANDROID_KEY_ALIAS`,
   `ANDROID_KEY_PASSWORD`) or, on a developer's machine, from `apps/mobile/android/key.properties`,
   which git ignores:

   ```
   storeFile=/absolute/path/to/hedioum-release.jks
   storePassword=...
   keyAlias=hedioum
   keyPassword=...
   ```

   Without either, release builds keep the debug key: fine for testing, never for a
   release, and Gradle warns about it. Check a release APK with
   `apksigner verify --print-certs FILE.apk`: the signer must be the release key, not
   `CN=Android Debug`.

   Phones with an APK signed by a different key, such as the betas, must uninstall it once,
   which deletes the saved servers.

## Each release

The full steps are in [RELEASING.md](RELEASING.md). In short:

1. Run `scripts/set-version.sh X.Y.Z` and commit. It writes one version everywhere:
   `VERSION`, the client's `Version`, the pubspec `version: X.Y.Z+N` (N goes up every
   release, because Android refuses a lower version code) and the server's `AppVersion`.
   `scripts/set-version.sh --check` shows any place that disagrees.
2. Push the tag `vX.Y.Z`. `release.yml` builds every file, writes `SHA256SUMS`, writes
   and signs the manifest, uploads all of it to a draft and publishes the draft last. The
   names must stay as the build scripts make them, because `scripts/sign-release.sh` maps
   them to platform keys:

   | file | platform key |
   |---|---|
   | `hedioum-X.Y.Z-android-arm64.apk` | `android-arm64` |
   | `hedioum-X.Y.Z-android-armv7.apk` | `android-armv7` |
   | `hedioum-client-X.Y.Z-linux-amd64.deb` / `.rpm` / `.tar.gz` | `linux-amd64-deb` / `-rpm` / `-tar` |
   | `hedioum-client-X.Y.Z-linux-arm64.deb` / `.rpm` / `.tar.gz` | `linux-arm64-deb` / `-rpm` / `-tar` |
   | `Hedioum-X.Y.Z.dmg` | `macos-universal` |
   | `hedioum-client-X.Y.Z-windows-x64-setup.exe` | `windows-x64` |

3. For a security fix, run **Sign release** (Actions → Sign release → Run workflow) with
   the tag and tick "critical". It replaces the manifest and its signature. The same
   workflow signs a release again if ever needed.

`releases/latest` skips pre-releases and drafts, so the apps see only the latest full
release. Locally the signing step is `scripts/sign-release.sh DIR X.Y.Z minisign.key packaging/minisign.pub`.
To check a release by hand:

```
minisign -V -p packaging/minisign.pub -m hedioum-manifest.json
```

Notes:

- A rollback on Linux needs the previous release to have a manifest too. Releases from
  before this system have none, so the first update offers no way back.
- While the latest release has no manifest (all releases until the first signed one),
  the apps report "current" and log it.
- An app installs or updates a server with the server program of its own release,
  checked with that release's signed manifest. The pin in `internal/client/provision.go`
  (`serverVersion`, `serverAssets`) is only a fallback for a build without the release key
  or a version that was never released; it needs no change at a release.

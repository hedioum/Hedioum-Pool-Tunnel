#!/usr/bin/env bash
# Builds the Linux client for this machine's architecture: deb, rpm and tar.gz in out/.
# The window needs a C library at least as new as the one here, so release builds belong
# on the oldest supported system (Ubuntu 22.04).
set -euo pipefail
cd "$(dirname "$0")/.."
export VERSION=${VERSION:-$(tr -d '[:space:]' <VERSION)} # scripts/set-version.sh
case $(uname -m) in
	x86_64) export ARCH=amd64; flutter=x64 ;;
	aarch64) export ARCH=arm64; flutter=arm64 ;;
	*) echo "unsupported: $(uname -m)" >&2; exit 2 ;;
esac
NAME=hedioum-client-$VERSION-linux-$ARCH
# The release key the app trusts for updates (docs/UPDATES.md); without it updates are off.
UPDATE_KEY=${HEDIOUM_UPDATE_KEY:-$(sed -n 2p packaging/minisign.pub 2>/dev/null || true)}
export TREE=out/$NAME
(cd apps/mobile && flutter build linux --release)
rm -rf "$TREE" "out/$NAME".*
install -d "$TREE"/usr/{bin,lib/systemd/system,share/applications,share/doc/hedioum-client,share/icons/hicolor/{256x256,512x512,scalable}/apps}
cp -R "apps/mobile/build/linux/$flutter/release/bundle" "$TREE/usr/lib/hedioum-app"
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X github.com/hedioum/Hedioum-Pool-Tunnel/internal/client.Version=$VERSION -X github.com/hedioum/Hedioum-Pool-Tunnel/internal/update.PublicKey=$UPDATE_KEY" -o "$TREE/usr/bin/hedioum-client" ./cmd/hedioum-client
P=packaging/linux
cp $P/hedioum-client.service "$TREE/usr/lib/systemd/system/"
cp $P/com.hedioum.app.desktop "$TREE/usr/share/applications/"
cp $P/icon.png "$TREE/usr/share/icons/hicolor/256x256/apps/com.hedioum.app.png"
cp $P/icon-512.png "$TREE/usr/share/icons/hicolor/512x512/apps/com.hedioum.app.png"
cp $P/icon.svg "$TREE/usr/share/icons/hicolor/scalable/apps/com.hedioum.app.svg"
cp LICENSE "$TREE/usr/share/doc/hedioum-client/copyright"
chmod -R u=rwX,go=rX "$TREE"
NFPM="go run github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.43.4"
$NFPM package -f $P/nfpm.yaml -p deb -t "out/$NAME.deb"
$NFPM package -f $P/nfpm.yaml -p rpm -t "out/$NAME.rpm"
cp $P/install.sh $P/uninstall.sh $P/README-FIRST.txt "$TREE/"
tar -C out --owner=0 --group=0 -czf "out/$NAME.tar.gz" "$NAME"
rm -rf "$TREE"
(cd out && for f in "$NAME".*; do sha256sum "$f" >"$f.sha256"; done)
ls -l out/"$NAME".*

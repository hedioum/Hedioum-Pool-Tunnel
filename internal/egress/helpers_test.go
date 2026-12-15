package egress

import (
	"log/slog"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/netx"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tlscert"
)

// startMimicListener builds, binds and serves one listener the way
// StartForeignDaemon does (blocking; tests run it in a goroutine).
func startMimicListener(cfg *config.AppConfig, ml config.MimicListener, filter *securestream.ReplayFilter, certMgr *tlscert.CertManager) {
	m, err := buildServerMimic(cfg, ml, filter, certMgr)
	if err != nil {
		slog.Error("build", "err", err)
		return
	}
	ln, addr, proxied, err := bindMimicListener(cfg, ml)
	if err != nil {
		slog.Error("bind", "err", err)
		return
	}
	serveMimicListener(cfg, ml, m, ln, addr, proxied, netx.NewLimiter(maxPreAuthTotal, maxPreAuthPerIP))
}

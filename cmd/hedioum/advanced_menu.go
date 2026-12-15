package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/AlecAivazis/survey/v2"
	"github.com/fatih/color"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

// Advanced settings menus. They gather the options that most users never need - such as
// sharing a port like 443 with nginx / HAProxy - behind one entry, each with its ON/OFF
// state in the label. Nothing here changes unless the operator picks it.

func onOff(b bool) string {
	if b {
		return "ON"
	}
	return "OFF"
}

// foreignProxyOn reports whether any front-proxy setting is active on a foreign.
func foreignProxyOn(cfg *config.AppConfig) bool {
	return len(cfg.FrontProxy) > 0
}

// runForeignAdvancedMenu is the foreign's "Advanced Settings" entry.
func runForeignAdvancedMenu(cfg *config.AppConfig) {
	for {
		optProxy := fmt.Sprintf("Front proxy (nginx / HAProxy shares a port such as 443)   [%s]", onOff(foreignProxyOn(cfg)))
		optSource := "Share an SNI with a real service: proxy config routed by the hub's IP"
		optToken := "Pairing token for the hub"
		optUp := fmt.Sprintf("Outgoing traffic: direct, or hand it to a SOCKS5 proxy on this host   [%s]", upstreamLabel(cfg))
		var choice string
		if err := survey.AskOne(&survey.Select{
			Message: "Advanced settings (everything here is off unless you turn it on):",
			Options: []string{optProxy, optSource, optToken, optUp, "Back"},
		}, &choice); err != nil || choice == "Back" {
			return
		}
		switch choice {
		case optProxy:
			runForeignFrontProxyMenu(cfg)
		case optSource:
			showForeignConfigBySource(cfg)
		case optToken:
			cmdPairingToken(nil)
		case optUp:
			runEgressUpstreamMenu(cfg)
		}
	}
}

// showForeignConfigBySource prints the proxy configuration that sends the hub's address
// to the tunnel whatever SNI it presents, so the tunnel can share an SNI with a real
// service. It asks for the same values as `front-proxy --source-ips` and goes through
// the same path; it only prints.
func showForeignConfigBySource(cfg *config.AppConfig) {
	var req frontProxyRequest
	if err := survey.AskOne(&survey.Input{Message: "IP address(es) of the Iran hub, comma separated:"}, &req.SourceIPs,
		survey.WithValidator(func(v interface{}) error {
			ips, err := parseSourceIPs(strings.TrimSpace(fmt.Sprint(v)))
			if err == nil && len(ips) == 0 {
				err = fmt.Errorf("enter at least one exact IP address")
			}
			return err
		})); err != nil {
		return
	}
	if err := survey.AskOne(&survey.Input{
		Message: "The real service that keeps the shared SNI (HOST:PORT, or PORT=HOST:PORT,...):",
		Help:    "Clients that are not on the list go here. Empty = Hedioum itself, which makes routing by source pointless.",
	}, &req.Backend); err != nil {
		return
	}
	if err := survey.AskOne(&survey.Select{Message: "Which proxy?", Options: []string{"nginx", "haproxy"}}, &req.Kind); err != nil {
		return
	}
	fmt.Println()
	if err := runFrontProxy(os.Stdout, cfg, req); err != nil {
		color.Red("[x] %v", err)
	}
}

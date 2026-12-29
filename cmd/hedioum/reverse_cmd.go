package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/ingress"
)

func cmdReverseRetire(args []string) {
	flags := flag.NewFlagSet("reverse-retire", flag.ExitOnError)
	alias := flags.String("node", "", "Reverse node alias")
	flags.Parse(args)
	if *alias == "" || flags.NArg() != 0 {
		fail("reverse-retire requires --node NAME")
	}
	if err := ingress.RetireReversePipe(*alias); err != nil {
		fail("%v", err)
	}
	fmt.Println("Reverse TCP pipe is draining. The foreign will request its replacement.")
}

func cmdReverseIran(args []string) {
	flags := flag.NewFlagSet("reverse-iran", flag.ExitOnError)
	alias := flags.String("alias", "", "Existing foreign node alias")
	bind := flags.String("listen", "", "Opt in to a reverse listener on this IP:port")
	allow := flags.String("allow", "", "Foreign source CIDR")
	advertise := flags.String("advertise", "", "Hub address the foreign can reach (host:port)")
	pipes := flags.Int("pipes", 3, "Fixed number of reverse pipes (including two UDP pipes)")
	off := flags.Bool("off", false, "Restore ordinary forward dialing")
	flags.Parse(args)
	cfg, err := config.LoadConfig()
	if err != nil {
		fail("%v", err)
	}
	if cfg.Role != "iran" || *alias == "" {
		fail("reverse-iran requires an Iran hub config and --alias")
	}
	for i := range cfg.ForeignNodes {
		node := &cfg.ForeignNodes[i]
		if !strings.EqualFold(node.Alias, *alias) {
			continue
		}
		if *off {
			node.ReverseListener = nil
			if err := config.SaveConfig(cfg); err != nil {
				fail("%v", err)
			}
			fmt.Fprintln(os.Stderr, "Reverse listener disabled. Restart the hub and remove its firewall rule if one was added.")
			return
		}
		if *bind == "" || *allow == "" || *advertise == "" {
			fail("reverse-iran requires --listen, --allow and --advertise")
		}
		token := ""
		if node.ReverseListener != nil {
			token = node.ReverseListener.Token
		} else {
			var secret [32]byte
			if _, err := rand.Read(secret[:]); err != nil {
				fail("generate reverse token: %v", err)
			}
			token = hex.EncodeToString(secret[:])
		}
		reverse := config.ReverseHub{Address: *advertise, Token: token, Pipes: *pipes}
		if err := (&config.AppConfig{Role: "foreign", ReverseHub: &reverse}).ValidateReverse(); err != nil {
			fail("%v", err)
		}
		node.ReverseListener = &config.ReverseListener{Bind: *bind, Allow: *allow, Token: token}
		if err := config.SaveConfig(cfg); err != nil {
			fail("%v", err)
		}
		if err := json.NewEncoder(os.Stdout).Encode(reverse); err != nil {
			fail("write reverse pairing data: %v", err)
		}
		fmt.Fprintln(os.Stderr, "Restart the hub to activate the reverse listener.")
		return
	}
	fail("node %q not found", *alias)
}

func cmdReverseForeign(args []string) {
	flags := flag.NewFlagSet("reverse-foreign", flag.ExitOnError)
	off := flags.Bool("off", false, "Stop dialing the reverse hub")
	dialOnly := flags.Bool("dial-out-only", false, "Skip foreign inbound listeners and HTTP decoy")
	flags.Parse(args)
	cfg, err := config.LoadConfig()
	if err != nil {
		fail("%v", err)
	}
	if cfg.Role != "foreign" {
		fail("reverse-foreign requires a foreign config")
	}
	if *off {
		cfg.ReverseHub = nil
	} else {
		var hub config.ReverseHub
		decoder := json.NewDecoder(io.LimitReader(os.Stdin, 4096))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&hub); err != nil {
			fail("invalid reverse pairing data on stdin")
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			fail("unexpected data after reverse pairing object")
		}
		hub.DialOutOnly = *dialOnly
		cfg.ReverseHub = &hub
	}
	if err := config.SaveConfig(cfg); err != nil {
		fail("%v", err)
	}
	fmt.Fprintln(os.Stderr, "Restart the foreign daemon to apply the reverse settings.")
}

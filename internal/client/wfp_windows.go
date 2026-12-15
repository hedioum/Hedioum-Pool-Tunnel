package client

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tailscale/wf"
	"golang.org/x/sys/windows"
)

// Our objects in the Windows Filtering Platform. Fixed GUIDs, so that repair and
// uninstall find them after any kind of crash.
var (
	wfpProvider    = wf.ProviderID{Data1: 0x6865_6469, Data2: 0x6f75, Data3: 0x6d00, Data4: [8]byte{0x68, 0x65, 0x64, 0x69, 0x6f, 0x75, 0x6d, 0x01}}
	lockSublayer   = wf.SublayerID{Data1: 0x6865_6469, Data2: 0x6f75, Data3: 0x6d00, Data4: [8]byte{0x68, 0x65, 0x64, 0x69, 0x6f, 0x75, 0x6d, 0x02}}
	engineSublayer = wf.SublayerID{Data1: 0x6865_6469, Data2: 0x6f75, Data3: 0x6d00, Data4: [8]byte{0x68, 0x65, 0x64, 0x69, 0x6f, 0x75, 0x6d, 0x03}}
)

// Sublayers of more weight are asked first. A block in any of them wins over a permit
// in another, so the order matters only to programs with hard permits of their own.
const (
	lockWeight   = 0xf000
	engineWeight = 0xef00
)

// wfpTargets fills in what the rules name.
type wfpTargets struct {
	tunnel  uint64 // our adapter's LUID; 0 while it does not exist
	appID   string // the installed program, as WFP names it
	service *windows.SECURITY_DESCRIPTOR
}

// serviceTargets describes the processes of our service: the installed program run with
// the service's SID, which no user's process carries.
func serviceTargets(exe string) (wfpTargets, error) {
	id, err := wf.AppID(exe)
	if err != nil {
		return wfpTargets{}, fmt.Errorf("program %s: %w", exe, err)
	}
	const matchFilter = "0x1" // FWP_ACTRL_MATCH_FILTER
	sd, err := windows.SecurityDescriptorFromString("O:SYD:(A;;" + matchFilter + ";;;" + serviceSID(winService) + ")")
	if err != nil {
		return wfpTargets{}, err
	}
	return wfpTargets{appID: id, service: sd}, nil
}

// underService reports whether this process carries the service's SID: the service and
// the engines it starts do, a person's own "run" does not.
func underService() bool {
	groups, err := windows.GetCurrentProcessToken().GetTokenGroups()
	if err != nil {
		return false
	}
	want := serviceSID(winService)
	for _, g := range groups.AllGroups() {
		if g.Sid.String() == want {
			return true
		}
	}
	return false
}

// installedProgram is the program the service runs. The rules always name that one, also
// when a user's copy elsewhere asks for them.
func installedProgram() string { return filepath.Join(ProgramDir, "hedioum-client.exe") }

// openWFP opens a session. A dynamic one takes everything it added with it when it
// closes or its process dies.
func openWFP(dynamic bool) (*wf.Session, error) {
	s, err := wf.New(&wf.Options{Name: "Hedioum", Description: "Hedioum client", Dynamic: dynamic})
	if err != nil {
		return nil, fmt.Errorf("the Windows Filtering Platform: %w", err)
	}
	return s, nil
}

// replaceRules puts rules in the place of everything in sub, in one transaction, so there
// is no moment without them.
func replaceRules(s *wf.Session, sub wf.SublayerID, weight uint16, layers []wf.LayerID, rules []wfpRule, t wfpTargets) error {
	tx, err := s.BeginTransaction()
	if err != nil {
		return err
	}
	defer tx.Abort() // after a commit it does nothing
	// Only the lasting session owns the provider: a dynamic one would take it along.
	provider := wf.ProviderID{}
	if sub == lockSublayer {
		provider = wfpProvider
		have, err := s.Providers()
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(have, func(p *wf.Provider) bool { return p.ID == wfpProvider }) {
			if err := s.AddProvider(&wf.Provider{ID: wfpProvider, Name: "Hedioum", Description: "Hedioum client: kill switch"}); err != nil {
				return fmt.Errorf("provider: %w", err)
			}
		}
	}
	have, err := s.Sublayers()
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(have, func(l *wf.Sublayer) bool { return l.ID == sub }) {
		if err := s.AddSublayer(&wf.Sublayer{ID: sub, Name: "Hedioum", Provider: provider, Weight: weight}); err != nil {
			return fmt.Errorf("sublayer: %w", err)
		}
	}
	if err := deleteRules(s, sub); err != nil {
		return err
	}
	for _, r := range rules {
		for _, layer := range layers {
			v6 := layer == wf.LayerALEAuthConnectV6 || layer == wf.LayerALEAuthRecvAcceptV6
			if r.V6 != v6 {
				continue
			}
			rule, ok := toWF(r, layer, sub, provider, t)
			if !ok {
				continue
			}
			if err := s.AddRule(rule); err != nil {
				return fmt.Errorf("rule %q: %w", r.Name, err)
			}
		}
	}
	return tx.Commit()
}

func deleteRules(s *wf.Session, sub wf.SublayerID) error {
	all, err := s.Rules()
	if err != nil {
		return err
	}
	for _, r := range all {
		if r.Sublayer == sub {
			if err := s.DeleteRule(r.ID); err != nil {
				return fmt.Errorf("deleting rule %q: %w", r.Name, err)
			}
		}
	}
	return nil
}

func newRuleID() wf.RuleID {
	g, err := windows.GenerateGUID()
	if err != nil {
		panic(err)
	}
	return wf.RuleID(g)
}

// toWF translates a rule; false when it names something absent, such as the adapter.
func toWF(r wfpRule, layer wf.LayerID, sub wf.SublayerID, provider wf.ProviderID, t wfpTargets) (*wf.Rule, bool) {
	out := &wf.Rule{ID: newRuleID(), Name: "Hedioum: " + r.Name, Layer: layer, Sublayer: sub, Provider: provider, Weight: r.Weight, Action: wf.ActionBlock}
	if r.Permit {
		out.Action = wf.ActionPermit
	}
	add := func(f wf.FieldID, op wf.MatchType, v any) {
		out.Conditions = append(out.Conditions, &wf.Match{Field: f, Op: op, Value: v})
	}
	if r.Loopback {
		add(wf.FieldFlags, wf.MatchTypeFlagsAllSet, wf.ConditionFlagIsLoopback)
	}
	if r.Tunnel {
		if t.tunnel == 0 {
			return nil, false
		}
		add(wf.FieldIPLocalInterface, wf.MatchTypeEqual, t.tunnel)
	}
	if r.Service {
		if t.appID == "" {
			return nil, false
		}
		add(wf.FieldALEAppID, wf.MatchTypeEqual, t.appID)
		if t.service != nil {
			add(wf.FieldALEUserID, wf.MatchTypeEqual, t.service)
		}
	}
	for _, p := range r.Protos {
		add(wf.FieldIPProtocol, wf.MatchTypeEqual, wf.IPProto(p))
	}
	for _, p := range r.Remote {
		add(wf.FieldIPRemoteAddress, wf.MatchTypeEqual, p)
	}
	for _, p := range r.RemotePort {
		add(wf.FieldIPRemotePort, wf.MatchTypeEqual, p)
	}
	if r.LocalPort != 0 {
		add(wf.FieldIPLocalPort, wf.MatchTypeEqual, r.LocalPort)
	}
	return out, true
}

// clearWFP removes every object of ours: what a crashed or uninstalled client left.
// Engine rules held by a live engine's dynamic session are left to it.
func clearWFP(s *wf.Session, engineToo bool) error {
	var errs []error
	errs = append(errs, deleteRules(s, lockSublayer))
	if engineToo {
		errs = append(errs, deleteRules(s, engineSublayer))
	}
	all, err := s.Rules()
	errs = append(errs, err)
	for _, r := range all {
		if r.Provider == wfpProvider && r.Sublayer != engineSublayer {
			errs = append(errs, s.DeleteRule(r.ID))
		}
	}
	errs = append(errs, ignoreMissing(s.DeleteSublayer(lockSublayer)))
	if engineToo {
		errs = append(errs, ignoreMissing(s.DeleteSublayer(engineSublayer)))
	}
	// Only the kill switch uses the provider; something still holding it
	// (a rule we could not delete) is already reported above.
	errs = append(errs, ignoreMissing(ignoreInUse(s.DeleteProvider(wfpProvider))))
	return errors.Join(errs...)
}

func ignoreMissing(err error) error {
	switch {
	case errors.Is(err, windows.Errno(0x80320007)), // FWP_E_SUBLAYER_NOT_FOUND
		errors.Is(err, windows.Errno(0x80320008)), // FWP_E_NOT_FOUND
		errors.Is(err, windows.Errno(0x80320005)), // FWP_E_PROVIDER_NOT_FOUND
		errors.Is(err, windows.Errno(0x80320003)): // FWP_E_FILTER_NOT_FOUND
		return nil
	}
	return err
}

func ignoreInUse(err error) error {
	if errors.Is(err, windows.Errno(0x8032000D)) { // FWP_E_IN_USE
		return nil
	}
	return err
}

// wfpReport lists our rules, for the user's report.
func wfpReport(b *strings.Builder) {
	s, err := openWFP(true)
	if err != nil {
		fmt.Fprintf(b, "\n== firewall ==\n%v\n", err)
		return
	}
	defer s.Close()
	all, err := s.Rules()
	fmt.Fprintf(b, "\n== firewall rules of Hedioum ==\n")
	if err != nil {
		fmt.Fprintln(b, err)
	}
	for _, r := range all {
		if r.Provider == wfpProvider || r.Sublayer == lockSublayer || r.Sublayer == engineSublayer {
			fmt.Fprintf(b, "%s weight %d action %#x sublayer %s\n", r.Name, r.Weight, r.Action, r.Sublayer)
		}
	}
}

// fileExists is a small helper for the Windows files.
func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	tMaster = "00112233445566778899aabbccddeeff"
	tUser   = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
	tRelay  = "d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4"
)

func goodRelay() Relay {
	return Relay{Name: "tehran", Key: tRelay, ID: "e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1", Host: "r.example.ir", Eps: map[string]int{"tls": 443}}
}

func TestValidateRelays(t *testing.T) {
	users := []User{{Name: "ali", Key: tUser}}
	if err := ValidateRelays(tMaster, users, []Relay{goodRelay()}); err != nil {
		t.Fatal(err)
	}
	ipOnly := goodRelay()
	ipOnly.Host, ipOnly.IPs = "", []string{"203.0.113.5", "2001:db8::1"}
	if err := ValidateRelays(tMaster, users, []Relay{ipOnly}); err != nil {
		t.Fatal(err)
	}
	bad := map[string]func(*Relay){
		"name":      func(r *Relay) { r.Name = "-x" },
		"key form":  func(r *Relay) { r.Key = "ABC" },
		"owner key": func(r *Relay) { r.Key = tMaster },
		"user key":  func(r *Relay) { r.Key = tUser },
		"no addr":   func(r *Relay) { r.Host = "" },
		"bad host":  func(r *Relay) { r.Host = "a b" },
		"bad ip":    func(r *Relay) { r.IPs = []string{"1.2.3"} },
		"bad sni":   func(r *Relay) { r.SNI = "x_y!" },
		"no ports":  func(r *Relay) { r.Eps = nil },
		"bad port":  func(r *Relay) { r.Eps = map[string]int{"tls": 70000} },
	}
	for what, f := range bad {
		r := goodRelay()
		f(&r)
		if err := ValidateRelays(tMaster, users, []Relay{r}); err == nil {
			t.Errorf("%s: accepted", what)
		}
	}
	other := goodRelay()
	other.Name = "TEHRAN"
	other.Key = "e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5"
	if err := ValidateRelays(tMaster, users, []Relay{goodRelay(), other}); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("same name twice: %v", err)
	}
	other.Name, other.Key = "karaj", tRelay
	if err := ValidateRelays(tMaster, users, []Relay{goodRelay(), other}); err == nil {
		t.Error("same key twice: accepted")
	}
}

func TestSaveLoadRelays(t *testing.T) {
	dir := t.TempDir()
	defer OverridePath(filepath.Join(dir, "hedioum.json"))()
	if l, err := LoadRelays(); err != nil || l != nil {
		t.Fatalf("no file: %v %v", l, err)
	}
	bad := goodRelay()
	bad.Key = tMaster
	if err := SaveRelays(tMaster, nil, []Relay{bad}); err == nil {
		t.Fatal("saved a relay with the owner's key")
	}
	if err := SaveRelays(tMaster, nil, []Relay{goodRelay()}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(RelaysPath())
	if err != nil || fi.Mode().Perm() != 0o600 || filepath.Dir(RelaysPath()) != UsersDir() {
		t.Fatalf("relays file: %v %v", fi, err)
	}
	l, err := LoadRelays()
	if err != nil || len(l) != 1 || l[0].Name != "tehran" || l[0].Eps["tls"] != 443 {
		t.Fatalf("load: %+v %v", l, err)
	}
	if RelayIndex(l, "TEHRAN") != 0 || RelayIndex(l, "x") != -1 {
		t.Fatal("RelayIndex")
	}
}

func TestUserRoutesValidated(t *testing.T) {
	for _, r := range []string{RoutesAll, RoutesRelay, RoutesDirect} {
		if err := ValidateUsers(tMaster, []User{{Name: "ali", Key: tUser, Routes: r}}); err != nil {
			t.Errorf("%q: %v", r, err)
		}
	}
	if err := ValidateUsers(tMaster, []User{{Name: "ali", Key: tUser, Routes: "all"}}); err == nil {
		t.Error("routes \"all\" stored as is")
	}
}

// Relay ids: required, well formed and unique; a file from before ids gets them on
// load, the same on every read, and is written back with them once.
func TestRelayIDs(t *testing.T) {
	bad := map[string]func(*Relay){
		"no id":   func(r *Relay) { r.ID = "" },
		"id form": func(r *Relay) { r.ID = "E1E1E1E1E1E1E1E1E1E1E1E1E1E1E1E1" },
	}
	for name, f := range bad {
		r := goodRelay()
		f(&r)
		if err := ValidateRelays(tMaster, nil, []Relay{r}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	a, b := goodRelay(), goodRelay()
	b.Name, b.Key = "tabriz", "d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5"
	if err := ValidateRelays(tMaster, nil, []Relay{a, b}); err == nil || !strings.Contains(err.Error(), "id") {
		t.Errorf("two relays with one id: %v", err)
	}
	if x, y := NewRelayID(), NewRelayID(); x == y || !userKeyForm.MatchString(x) {
		t.Errorf("new ids %q %q", x, y)
	}

	dir := t.TempDir()
	defer OverridePath(filepath.Join(dir, "hedioum.json"))()
	if err := os.MkdirAll(UsersDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{"relays":[{"name":"tehran","key":"` + tRelay + `","host":"r.example.ir","eps":{"tls":443}},` +
		`{"name":"tabriz","key":"d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5","host":"t.example.ir","eps":{"tls":443}}],"direct_host":"198.51.100.9"}`
	if err := os.WriteFile(RelaysPath(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := LoadRelayFile()
	if err != nil || len(f.Relays) != 2 || f.DirectHost != "198.51.100.9" {
		t.Fatalf("%+v %v", f, err)
	}
	if f.Relays[0].ID == "" || f.Relays[0].ID == f.Relays[1].ID || ValidateRelays(tMaster, nil, f.Relays) != nil {
		t.Fatalf("ids %q %q", f.Relays[0].ID, f.Relays[1].ID)
	}
	if f.Relays[0].ID != legacyRelayID(tRelay) {
		t.Error("a legacy id does not come from the relay's key")
	}
	written, _ := os.ReadFile(RelaysPath())
	if !strings.Contains(string(written), f.Relays[0].ID) || !strings.Contains(string(written), "198.51.100.9") {
		t.Fatalf("not written back: %s", written)
	}
	again, err := LoadRelayFile()
	if err != nil || again.Relays[0].ID != f.Relays[0].ID || again.Relays[1].ID != f.Relays[1].ID {
		t.Fatalf("second load: %+v %v", again, err)
	}
	if now, _ := os.ReadFile(RelaysPath()); string(now) != string(written) {
		t.Error("a file with ids was written again")
	}
	// A relay saved without an id (a caller that built it by hand) gets one.
	c := goodRelay()
	c.ID = ""
	if err := SaveRelays(tMaster, nil, []Relay{c}); err != nil {
		t.Fatal(err)
	}
	if l, _ := LoadRelays(); len(l) != 1 || l[0].ID == "" {
		t.Fatalf("%+v", l)
	}
}

// A user's relays: absent is all, empty is none (kept through a save and a load), and
// removing a user's last relay leaves none, never all.
func TestUserRelays(t *testing.T) {
	all := User{Name: "a", Key: tUser}
	if !all.MayUseRelay("e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1") || all.MayUseRelay("") {
		t.Fatal("absent is not every relay")
	}
	none := User{Name: "b", Key: "b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1", Relays: []string{}}
	one := User{Name: "c", Key: "c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1", Relays: []string{"e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1"}}
	direct := User{Name: "d", Key: "d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1", Routes: RoutesDirect}
	if none.MayUseRelay("e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1") || !one.MayUseRelay("e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1") ||
		one.MayUseRelay("e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2") || direct.MayUseRelay("e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1") {
		t.Fatal("MayUseRelay")
	}
	dir := t.TempDir()
	defer OverridePath(filepath.Join(dir, "hedioum.json"))()
	if err := SaveUsers(tMaster, []User{all, none, one}); err != nil {
		t.Fatal(err)
	}
	got, err := LoadUsers()
	if err != nil || got[0].Relays != nil || got[1].Relays == nil || len(got[1].Relays) != 0 || len(got[2].Relays) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	if !DropRelayFromUsers(got, "e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1") || got[2].Relays == nil || len(got[2].Relays) != 0 || got[0].Relays != nil {
		t.Fatalf("after the drop: %+v", got)
	}
	bad := one
	bad.Relays = []string{"tehran"}
	if err := ValidateUsers(tMaster, []User{bad}); err == nil {
		t.Fatal("a relay name taken for an id")
	}
}

package client

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
	"golang.zx2c4.com/wintun"
)

// Where the service keeps its files. ProgramDir is writable by administrators only, so no
// user can swap the program the service runs; InstallDir holds the servers' secrets and is
// closed to users altogether.
var (
	ProgramDir = filepath.Join(knownFolder(windows.FOLDERID_ProgramFiles, `C:\Program Files`), "Hedioum")
	InstallDir = filepath.Join(knownFolder(windows.FOLDERID_ProgramData, `C:\ProgramData`), "Hedioum")
	LogDir     = filepath.Join(InstallDir, "logs")
	RunDir     = filepath.Join(InstallDir, "run") // journal of the serviceless "run" command
)

// SocketPath is the service's named pipe.
const SocketPath = `\\.\pipe\hedioum-client`

// ServiceName is the Windows service.
const ServiceName = winService

// stateSDDL: the local system and administrators, nobody else, not inherited from above.
const stateSDDL = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"

func knownFolder(id *windows.KNOWNFOLDERID, fallback string) string {
	if p, err := windows.KnownFolderPath(id, 0); err == nil && p != "" {
		return p
	}
	return fallback
}

// NewSystem returns this computer's network settings.
func NewSystem(string) System { return newWinNet() }

// NewKillSwitch returns this computer's kill switch, with its state in dir.
func NewKillSwitch(dir string) KillSwitch { return newWinLock(dir) }

// engineProcess: the engine is a child of the service, with its rights and its SID.
func engineProcess() *syscall.SysProcAttr { return nil }

// mayOwn is for Unix user ids; Windows uses maySIDOwn.
func mayOwn(int) bool { return false }

// bindToInterface pins a socket to an interface whatever the routes say. Windows wants the
// index in network byte order for IPv4, and in host order for IPv6.
func bindToInterface(fd int, network string, index int) error {
	const ipUnicastIF = 31 // IP_UNICAST_IF and IPV6_UNICAST_IF
	h := windows.Handle(fd)
	if strings.HasSuffix(network, "6") {
		return windows.SetsockoptInt(h, windows.IPPROTO_IPV6, ipUnicastIF, index)
	}
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], uint32(index))
	return windows.SetsockoptInt(h, windows.IPPROTO_IP, ipUnicastIF, int(binary.NativeEndian.Uint32(b[:])))
}

// limitUnsent: Windows sizes its send buffer by itself, from the measured round trip.
func limitUnsent(net.Conn) {}

// secureDir creates d, open to the local system and administrators only.
func secureDir(d string) error {
	if err := os.MkdirAll(d, 0o700); err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString(stateSDDL)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(d, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION|windows.OWNER_SECURITY_INFORMATION, admins, nil, dacl, nil)
}

// resumeFile marks a connection that the next service must bring back after an upgrade.
func resumeFile() string { return filepath.Join(InstallDir, "resume") }

// StopForUpgrade ends the service so that its program can be replaced. A live connection
// is not ended in order: the service is killed, its kill switch stays, and the next
// service takes it over and connects again.
func StopForUpgrade() error {
	if !Privileged() {
		return errors.New("this needs administrator rights")
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(ServiceName)
	if err != nil {
		return nil // not installed
	}
	defer s.Close()
	st, err := s.Query()
	if err != nil || st.State == svc.Stopped {
		return err
	}
	resp, err := Call(SocketPath, Request{Cmd: "status"})
	wasUp := err == nil && resp.Status != nil && resp.Status.State != StateDisconnected
	if !wasUp {
		return stopService(s)
	}
	if err := secureDir(InstallDir); err != nil {
		return err
	}
	if err := writeFileAtomic(resumeFile(), nil, 0o600); err != nil {
		return err
	}
	// Windows would restart a killed service at once, still from the old program.
	if err := s.ResetRecoveryActions(); err != nil {
		return err
	}
	p, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, st.ProcessId)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(p)
	if err := windows.TerminateProcess(p, 1); err != nil {
		return err
	}
	_, _ = windows.WaitForSingleObject(p, 10_000)
	return waitStopped(s)
}

func stopService(s *mgr.Service) error {
	if _, err := s.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
		return err
	}
	return waitStopped(s)
}

// waitStopped also waits for the engine, which holds the program and wintun.dll open.
func waitStopped(s *mgr.Service) error {
	for range 150 {
		if st, err := s.Query(); err != nil || st.State == svc.Stopped {
			if engines() == 0 {
				return err
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("the service does not stop")
}

// engines counts running processes of the installed program other than this one.
func engines() int {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(snap)
	n := 0
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err := windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if e.ProcessID == windows.GetCurrentProcessId() || !strings.EqualFold(windows.UTF16ToString(e.ExeFile[:]), "hedioum-client.exe") {
			continue
		}
		if p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, e.ProcessID); err == nil {
			var buf [windows.MAX_LONG_PATH]uint16
			size := uint32(len(buf))
			if windows.QueryFullProcessImageName(p, 0, &buf[0], &size) == nil && strings.EqualFold(windows.UTF16ToString(buf[:size]), installedProgram()) {
				n++
			}
			windows.CloseHandle(p)
		}
	}
	return n
}

// Install installs or upgrades the service. exe is this program; when it is not the one
// in ProgramDir, it is copied there with wintun.dll. owner, a user's SID, becomes the
// owner; "" leaves the owner as it is.
func Install(exe, owner string) error {
	if !Privileged() {
		return errors.New("installation needs administrator rights")
	}
	if owner != "" && !maySIDOwn(owner) {
		return fmt.Errorf("not a person's account: %s", owner)
	}
	if err := StopForUpgrade(); err != nil {
		return fmt.Errorf("stopping the old service: %w", err)
	}
	for _, d := range []string{InstallDir, LogDir} {
		if err := secureDir(d); err != nil {
			return err
		}
	}
	if !strings.EqualFold(filepath.Clean(exe), installedProgram()) {
		if err := os.MkdirAll(ProgramDir, 0o755); err != nil {
			return err
		}
		for _, f := range []string{filepath.Base(installedProgram()), "wintun.dll"} {
			if err := copyFile(filepath.Join(filepath.Dir(exe), f), filepath.Join(ProgramDir, f)); err != nil {
				return err
			}
		}
	}
	st, err := OpenStore(InstallDir)
	if err != nil {
		// Do not lock the user out over a damaged file; keep it aside.
		p := filepath.Join(InstallDir, "state.json")
		if rerr := os.Rename(p, p+".damaged"); rerr != nil {
			return err
		}
		if st, err = OpenStore(InstallDir); err != nil {
			return err
		}
	}
	if owner != "" {
		st.OwnerSID = owner
	}
	if err := st.Save(); err != nil {
		return err
	}
	if err := register(); err != nil {
		return err
	}
	for range 50 {
		if _, err := Call(SocketPath, Request{Cmd: "status"}); err == nil {
			if _, err := os.Stat(resumeFile()); err == nil {
				_, err = Call(SocketPath, Request{Cmd: "up"})
				_ = os.Remove(resumeFile())
				return err
			}
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("the service was installed but does not answer")
}

// register creates or updates the service and starts it.
func register() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	cfg := mgr.Config{
		DisplayName: "Hedioum",
		Description: "Hedioum client: keeps the tunnel to your foreign server.",
		StartType:   mgr.StartAutomatic,
		ServiceType: windows.SERVICE_WIN32_OWN_PROCESS,
		// The firewall lets the service out by its SID; no user's process carries it.
		SidType: windows.SERVICE_SID_TYPE_UNRESTRICTED,
	}
	s, err := m.OpenService(ServiceName)
	if err == nil {
		old, qerr := s.Config()
		if qerr != nil {
			s.Close()
			return qerr
		}
		old.BinaryPathName = `"` + installedProgram() + `" helper`
		old.DisplayName, old.Description, old.StartType, old.ServiceType, old.SidType = cfg.DisplayName, cfg.Description, cfg.StartType, cfg.ServiceType, cfg.SidType
		err = s.UpdateConfig(old)
	} else {
		s, err = m.CreateService(ServiceName, installedProgram(), cfg, "helper")
	}
	if err != nil {
		return err
	}
	defer s.Close()
	again := mgr.RecoveryAction{Type: mgr.ServiceRestart, Delay: 2 * time.Second}
	if err := s.SetRecoveryActions([]mgr.RecoveryAction{again, again, again}, 24*60*60); err != nil {
		return err
	}
	if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return err
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.CreateTemp(filepath.Dir(dst), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	if _, err = io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(out.Name(), dst)
}

// Uninstall stops the service, restores the network and forgets the servers. The program
// files belong to the installer.
func Uninstall() error {
	if !Privileged() {
		return errors.New("removal needs administrator rights")
	}
	if m, err := mgr.Connect(); err == nil {
		if s, err := m.OpenService(ServiceName); err == nil {
			_ = stopService(s) // an orderly stop disconnects
			if err := s.Delete(); err != nil {
				slog.Warn("cannot delete the service", "err", err)
			}
			s.Close()
		}
		m.Disconnect()
	}
	if err := errors.Join(NewSystem(InstallDir).Repair(), clearAllWFP()); err != nil {
		return fmt.Errorf("the network settings could not be restored, nothing was removed: %w", err)
	}
	_ = wintun.Uninstall() // the driver goes when no adapter uses it
	forgetNetworkProfiles()
	return errors.Join(os.RemoveAll(InstallDir))
}

// clearAllWFP removes every filter of ours, also those of an engine that is gone.
func clearAllWFP() error {
	s, err := openWFP(false)
	if err != nil {
		return err
	}
	defer s.Close()
	return clearWFP(s, true)
}

// forgetNetworkProfiles removes the network Windows remembered for our adapter.
func forgetNetworkProfiles() {
	const base = `SOFTWARE\Microsoft\Windows NT\CurrentVersion\NetworkList`
	profiles, err := registry.OpenKey(registry.LOCAL_MACHINE, base+`\Profiles`, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return
	}
	names, _ := profiles.ReadSubKeyNames(-1)
	profiles.Close()
	var gone []string
	for _, n := range names {
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, base+`\Profiles\`+n, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		name, _, _ := k.GetStringValue("ProfileName")
		desc, _, _ := k.GetStringValue("Description")
		k.Close()
		if isOurProfile(name) || isOurProfile(desc) {
			if registry.DeleteKey(registry.LOCAL_MACHINE, base+`\Profiles\`+n) == nil {
				gone = append(gone, n)
			}
		}
	}
	for _, kind := range []string{"Unmanaged", "Managed"} {
		sigs, err := registry.OpenKey(registry.LOCAL_MACHINE, base+`\Signatures\`+kind, registry.ENUMERATE_SUB_KEYS)
		if err != nil {
			continue
		}
		names, _ := sigs.ReadSubKeyNames(-1)
		sigs.Close()
		for _, n := range names {
			k, err := registry.OpenKey(registry.LOCAL_MACHINE, base+`\Signatures\`+kind+`\`+n, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			profile, _, _ := k.GetStringValue("ProfileGuid")
			desc, _, _ := k.GetStringValue("Description")
			k.Close()
			for _, g := range gone {
				if strings.EqualFold(profile, g) || isOurProfile(desc) {
					_ = registry.DeleteKey(registry.LOCAL_MACHINE, base+`\Signatures\`+kind+`\`+n)
					break
				}
			}
		}
	}
}

// isOurProfile matches "Hedioum" and the "Hedioum 2" Windows makes of it.
func isOurProfile(name string) bool {
	rest, ok := strings.CutPrefix(name, tunAdapter)
	return ok && (rest == "" || strings.TrimLeft(rest, " 0123456789") == "")
}

// systemReport appends the machine's network state.
func systemReport(b *strings.Builder) {
	for _, c := range [][]string{
		{"cmd", "/c", "ver"}, {"ipconfig", "/all"}, {"route", "print", "-4"}, {"netsh", "interface", "ipv4", "show", "interfaces"},
		{"sc", "qc", ServiceName}, {"sc", "query", ServiceName},
	} {
		out, err := runCommand("", c[0], c[1:]...)
		fmt.Fprintf(b, "\n== %s ==\n%s", strings.Join(c, " "), out)
		if err != nil {
			fmt.Fprintf(b, "(%v)\n", err)
		}
	}
	wfpReport(b)
}

// LocalReport is the report when the service cannot be reached to make a full one.
func LocalReport(cause error) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Hedioum client %s, %s\nservice: %v\n", Version, time.Now().Format(time.RFC3339), cause)
	systemReport(&b)
	return b.String()
}

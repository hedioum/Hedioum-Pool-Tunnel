package client

import (
	"fmt"
	"path/filepath"

	"github.com/tailscale/wf"
)

// winLock is the kill switch on Windows: filters of our own in the Windows Filtering
// Platform. They are added outside a dynamic session, so they outlive the service and its
// engine, and are not persistent, so a restart of Windows clears them; lock.json then
// tells the next service to put them back, as on Linux and the Mac.
type winLock struct {
	Lock
	exe string // the program the rules let out
}

func newWinLock(dir string) *winLock {
	return &winLock{Lock: Lock{file: filepath.Join(dir, "lock.json")}, exe: installedProgram()}
}

var lockLayers = []wf.LayerID{wf.LayerALEAuthConnectV4, wf.LayerALEAuthConnectV6, wf.LayerALEAuthRecvAcceptV4, wf.LayerALEAuthRecvAcceptV6}

// Close blocks everything but the tunnel s describes. Calling it again replaces the rules
// without a gap; it always does, since the adapter may have come back under a new LUID.
func (l *winLock) Close(s lockState) error {
	if err := s.checkAddrs(); err != nil {
		return err
	}
	if s.Tun != "" && s.Tun != tunAdapter {
		return fmt.Errorf("unexpected interface name %q", s.Tun)
	}
	t, err := serviceTargets(l.exe)
	if err != nil {
		return err
	}
	if s.Tun != "" {
		if t.tunnel, err = adapterLUID(); err != nil {
			return fmt.Errorf("the tunnel's adapter: %w", err)
		}
	}
	old, held := l.State()
	// Written first: a crash from here on leaves a file that gets the rules removed.
	if err := l.save(s); err != nil {
		return err
	}
	ses, err := openWFP(false)
	if err != nil {
		return l.Lock.failed(err, old, held, l.Open, nil)
	}
	defer ses.Close()
	// One transaction: when it fails, the filters before it are still in force.
	if err := replaceRules(ses, lockSublayer, lockWeight, lockLayers, killSwitchRules(s), t); err != nil {
		return l.Lock.failed(err, old, held, l.Open, nil)
	}
	return nil
}

// Open removes the lock, whatever the file says: Windows keeps the rules until a restart,
// and a lost file must not leave a computer without its network.
func (l *winLock) Open() error {
	ses, err := openWFP(false)
	if err != nil {
		return err // keep the file, so the next attempt tries again
	}
	defer ses.Close()
	if err := clearWFP(ses, false); err != nil {
		return err
	}
	return removeIfExists(l.file)
}

package client

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xjasonlyu/tun2socks/v2/core/device"
	"github.com/xjasonlyu/tun2socks/v2/core/device/fdbased"
	"golang.org/x/sys/unix"
)

// Phone is the System of an Android app. Only the app's VPN service may change the
// network, so every change is a call that the service picks up with Next and answers.
// The app itself is left out of its VPN, which keeps the tunnel's own pipes out of it.
type Phone struct {
	mu      sync.Mutex
	net     Network
	changed []chan<- struct{}
	tun     *fdTUN
	held    int // a second descriptor of the TUN: while it is open, nothing passes around the tunnel
	lock    lockState
	report  string

	calls   chan PhoneCall
	answers chan int
}

// PhoneCall is what the VPN service must do.
type PhoneCall struct {
	// Open a TUN and answer with its descriptor, or -1.
	TUN *TUNSpec `json:"tun,omitempty"`
	// Or show this state.
	State *Status `json:"state,omitempty"`
}

// TUNSpec describes the interface the service opens.
type TUNSpec struct {
	Address  string   `json:"address"`
	DNS      string   `json:"dns"`
	MTU      int      `json:"mtu"`
	Routes   []string `json:"routes"`
	Apps     []string `json:"apps"`
	AppsMode string   `json:"apps_mode"`
}

// NewPhone returns a Phone that is offline until SetNetwork.
func NewPhone() *Phone {
	return &Phone{held: -1, calls: make(chan PhoneCall, 16), answers: make(chan int, 1)}
}

// phoneRoutes are all public addresses. Home printers and the like stay reachable.
var phoneRoutes = []string{
	"1.0.0.0/8", "2.0.0.0/7", "4.0.0.0/6", "8.0.0.0/7", "11.0.0.0/8", "12.0.0.0/6", "16.0.0.0/4", "32.0.0.0/3",
	"64.0.0.0/3", "96.0.0.0/4", "112.0.0.0/5", "120.0.0.0/6", "124.0.0.0/7", "126.0.0.0/8",
	"128.0.0.0/3", "160.0.0.0/5", "168.0.0.0/8", "169.0.0.0/9", "169.128.0.0/10", "169.192.0.0/11",
	"169.224.0.0/12", "169.240.0.0/13", "169.248.0.0/14", "169.252.0.0/15", "169.255.0.0/16", "170.0.0.0/7",
	"172.0.0.0/12", "172.32.0.0/11", "172.64.0.0/10", "172.128.0.0/9", "173.0.0.0/8", "174.0.0.0/7", "176.0.0.0/4",
	"192.0.0.0/9", "192.128.0.0/11", "192.160.0.0/13", "192.169.0.0/16", "192.170.0.0/15", "192.172.0.0/14",
	"192.176.0.0/12", "192.192.0.0/10", "193.0.0.0/8", "194.0.0.0/7", "196.0.0.0/6", "200.0.0.0/5", "208.0.0.0/4",
}

// SetNetwork tells which network the phone uses now; an empty Interface means none.
func (p *Phone) SetNetwork(n Network) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if n.id() == p.net.id() && strings.Join(n.DNS, " ") == strings.Join(p.net.DNS, " ") {
		return
	}
	p.net = n
	for _, ch := range p.changed {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// SetReport keeps what the service knows about the phone, for the user's report.
func (p *Phone) SetReport(text string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.report = text
}

// Next waits for the next call.
func (p *Phone) Next() PhoneCall { return <-p.calls }

// Answer passes the descriptor of the TUN that was asked for, and its ownership.
func (p *Phone) Answer(fd int) {
	select {
	case p.answers <- fd:
	default:
		if fd >= 0 {
			unix.Close(fd) // nobody waits any more
		}
	}
}

// show passes a state on, or drops it when the service is busy; more follow.
func (p *Phone) show(s Status) {
	select {
	case p.calls <- PhoneCall{State: &s}:
	default:
	}
}

// Current implements System.
func (p *Phone) Current() (Network, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.net.Interface == "" {
		return Network{}, errors.New("no network connection")
	}
	return p.net, nil
}

// Watch implements System.
func (p *Phone) Watch(ctx context.Context, ch chan<- struct{}) {
	p.mu.Lock()
	p.changed = append(p.changed, ch)
	p.mu.Unlock()
	<-ctx.Done()
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, c := range p.changed {
		if c == ch {
			p.changed = append(p.changed[:i], p.changed[i+1:]...)
			break
		}
	}
}

// Pin implements System. The app's own connections never enter its VPN.
func (p *Phone) Pin(*Physical, Network) error { return nil }

// OpenTUN implements System. Android swaps an older TUN for the new one without a gap.
func (p *Phone) OpenTUN(s Settings) (device.Device, error) {
	select {
	case fd := <-p.answers: // too late for whoever asked
		if fd >= 0 {
			unix.Close(fd)
		}
	default:
	}
	spec := &TUNSpec{Address: tunLocal.String(), DNS: tunPeer.String(), MTU: tunMTU, Routes: phoneRoutes, Apps: s.Apps, AppsMode: s.AppsMode}
	limit := time.After(10 * time.Second)
	select {
	case p.calls <- PhoneCall{TUN: spec}:
	case <-limit:
		return nil, errors.New("the VPN service does not react")
	}
	var fd int
	select {
	case fd = <-p.answers:
	case <-limit:
		return nil, errors.New("the VPN service did not open the tunnel")
	}
	if fd < 0 {
		return nil, errors.New("Android did not allow the VPN")
	}
	d, err := newFDTUN(fd)
	if err != nil {
		unix.Close(fd)
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tun = d
	if p.held >= 0 {
		p.hold()
	}
	return d, nil
}

// EnableTunnel implements System; the TUN came with its routes.
func (p *Phone) EnableTunnel(string) error { return nil }

// EnableProxy implements System.
func (p *Phone) EnableProxy(string, []string) error {
	return errors.New("a phone has no proxy mode")
}

// Repair implements System. Everything ends with the TUN.
func (p *Phone) Repair() error { return nil }

// Report implements System.
func (p *Phone) Report(b *strings.Builder) {
	p.mu.Lock()
	defer p.mu.Unlock()
	files, _ := os.ReadDir("/proc/self/fd")
	fmt.Fprintf(b, "\n== phone ==\n%s\nnetwork: %+v\ngoroutines: %d, open files: %d\n", p.report, p.net, runtime.NumGoroutine(), len(files))
}

// hold replaces the second descriptor by one of the current TUN. Caller holds p.mu.
func (p *Phone) hold() {
	fd, err := unix.FcntlInt(uintptr(p.tun.fd), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return
	}
	p.release()
	p.held = fd
}

func (p *Phone) release() {
	if p.held >= 0 {
		unix.Close(p.held)
		p.held = -1
	}
}

// phoneLock is the kill switch while the app lives: Android keeps sending everything
// into a TUN that nobody reads. Beyond that only Android's own setting helps.
type phoneLock struct{ *Phone }

func (l phoneLock) State() (lockState, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lock, l.held >= 0
}

func (l phoneLock) Close(s lockState) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lock = s
	if l.held < 0 && l.tun != nil {
		l.hold()
	}
	if l.held < 0 {
		return errors.New("no tunnel to hold")
	}
	return nil
}

func (l phoneLock) Open() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lock = lockState{}
	l.release()
	return nil
}

// fdTUN is a TUN given to us as an open descriptor.
type fdTUN struct {
	device.Device
	fd int
}

func newFDTUN(fd int) (*fdTUN, error) {
	d, err := fdbased.Open(strconv.Itoa(fd), tunMTU, 0)
	if err != nil {
		return nil, err
	}
	return &fdTUN{d, fd}, nil
}

// closeAfter lets go of the TUN now and closes its descriptor once windDown has
// returned. Until then the number must not be reused: the stack still writes to it, and
// would write into whatever connection got it.
func (d *fdTUN) closeAfter(windDown func()) {
	null, err := unix.Open("/dev/null", unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err == nil {
		_ = unix.Dup3(null, d.fd, unix.O_CLOEXEC)
		unix.Close(null)
	}
	go func() {
		windDown()
		d.Device.Close()
	}()
}

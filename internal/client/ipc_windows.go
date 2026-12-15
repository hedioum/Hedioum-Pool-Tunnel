package client

import (
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"time"

	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wireguard/ipc/namedpipe"
)

// The pipe takes requests from the local system, administrators and people logged in at
// this computer; other services and network logons get nothing. serve still checks who
// the caller is. Remote clients are refused by the pipe itself.
// The pipe belongs to SYSTEM; administrators and signed-in users may use it,
// the helper then decides who it obeys. Tests change both, as they do not run
// as SYSTEM.
var (
	pipeSDDL                              = "O:SYD:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GRGW;;;IU)"
	pipeOwner windows.WELL_KNOWN_SID_TYPE = windows.WinLocalSystemSid
)

func listenService(path string) (net.Listener, error) {
	sd, err := windows.SecurityDescriptorFromString(pipeSDDL)
	if err != nil {
		return nil, err
	}
	return (&namedpipe.ListenConfig{SecurityDescriptor: sd}).Listen(path)
}

// pipeConn is the caller's end of the pipe.
type pipeConn struct{ *os.File }

type pipeAddr string

func (a pipeAddr) Network() string { return "pipe" }
func (a pipeAddr) String() string  { return string(a) }

func (c pipeConn) LocalAddr() net.Addr  { return pipeAddr(c.Name()) }
func (c pipeConn) RemoteAddr() net.Addr { return pipeAddr(c.Name()) }

// dialService connects to the service. The pipe must belong to the local system, so a
// program that took the name first cannot pose as the service; and the service may only
// identify the caller, never act as them.
func dialService(path string) (net.Conn, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(3 * time.Second)
	var h windows.Handle
	for {
		h, err = windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
		if err == nil {
			break
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) || time.Now().After(deadline) {
			return nil, &os.PathError{Op: "open", Path: path, Err: err}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := ownedBySystem(h); err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	return pipeConn{os.NewFile(uintptr(h), path)}, nil
}

func ownedBySystem(h windows.Handle) error {
	sd, err := windows.GetSecurityInfo(h, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	if !owner.IsWellKnown(pipeOwner) {
		return fmt.Errorf("the pipe belongs to %s, not to the service", owner)
	}
	return nil
}

var (
	advapi32                       = windows.NewLazySystemDLL("advapi32.dll")
	procImpersonateNamedPipeClient = advapi32.NewProc("ImpersonateNamedPipeClient")
)

// callerOf returns the user at the other end of the service's pipe, and whether they are
// the local system or an elevated administrator.
func callerOf(c net.Conn) (sid string, privileged bool, err error) {
	p, ok := c.(interface{ Handle() windows.Handle })
	if !ok {
		return "", false, errors.New("not a pipe")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if r, _, e := procImpersonateNamedPipeClient.Call(uintptr(p.Handle())); r == 0 {
		return "", false, e
	}
	var tok windows.Token
	err = windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &tok)
	if rerr := windows.RevertToSelf(); rerr != nil {
		// The thread must not go on with someone else's rights.
		panic(rerr)
	}
	if err != nil {
		return "", false, err
	}
	defer tok.Close()
	return tokenIdentity(tok)
}

func tokenIdentity(tok windows.Token) (sid string, privileged bool, err error) {
	user, err := tok.GetTokenUser()
	if err != nil {
		return "", false, err
	}
	if user.User.Sid.IsWellKnown(windows.WinLocalSystemSid) {
		return user.User.Sid.String(), true, nil
	}
	// Only an administrator's full token is elevated; the filtered one of a UAC session is not.
	return user.User.Sid.String(), tok.IsElevated(), nil
}

func (h *Helper) caller(c net.Conn) (string, error) {
	sid, privileged, err := callerOf(c)
	if err != nil {
		return sid, err
	}
	if !h.obeysSID(sid, privileged) {
		return sid, errors.New("not the owner")
	}
	return sid, nil
}

// Privileged reports whether this process may change the system: the local system or an
// elevated administrator.
func Privileged() bool {
	tok := windows.GetCurrentProcessToken()
	_, privileged, err := tokenIdentity(tok)
	return err == nil && privileged
}

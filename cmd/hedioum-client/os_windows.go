package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/client"
)

func install(exe string, _ int, owner string) error { return client.Install(exe, owner) }

// service answers the Windows service manager.
type service struct{ run func(context.Context) error }

func (s service) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.run(ctx) }()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case err := <-done:
			cancel()
			if err != nil {
				return true, 1
			}
			return false, 0
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				status <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				// An orderly stop disconnects and opens the kill switch, as on Linux.
				status <- svc.Status{State: svc.StopPending, WaitHint: 15_000}
				cancel()
				err := <-done
				if err != nil {
					return true, 1
				}
				return false, 0
			}
		}
	}
}

// serveHelper runs the service under the service manager, or in this console for tests.
func serveHelper(run func(context.Context) error) error {
	if is, err := svc.IsWindowsService(); err == nil && is {
		return svc.Run(client.ServiceName, service{run})
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return run(ctx)
}

func systemCommand(cmd string) error {
	switch cmd {
	case "stop-for-upgrade":
		return client.StopForUpgrade()
	case "take-over":
		return takeOver()
	}
	return fmt.Errorf("unknown command %q", cmd)
}

// takeOver makes the user who runs it the owner of the service. Windows asks an
// administrator's consent; the elevated copy may run as another account, so it is told
// whose the service becomes.
func takeOver() error {
	tok := windows.GetCurrentProcessToken()
	user, err := tok.GetTokenUser()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	code, err := runElevated(exe, "install --owner "+user.User.Sid.String())
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("the installation ended with code %d", code)
	}
	return nil
}

// shellExecuteInfo is SHELLEXECUTEINFOW.
type shellExecuteInfo struct {
	size       uint32
	mask       uint32
	hwnd       windows.Handle
	verb       *uint16
	file       *uint16
	parameters *uint16
	directory  *uint16
	show       int32
	instApp    windows.Handle
	idList     uintptr
	class      *uint16
	keyClass   windows.Handle
	hotKey     uint32
	iconOrMon  windows.Handle
	process    windows.Handle
}

var procShellExecuteEx = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")

// runElevated starts exe with args through the consent prompt and waits for it.
func runElevated(exe, args string) (uint32, error) {
	const seeMaskNoCloseProcess, seeMaskNoAsync = 0x40, 0x100
	verb, _ := windows.UTF16PtrFromString("runas")
	file, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return 0, err
	}
	params, err := windows.UTF16PtrFromString(args)
	if err != nil {
		return 0, err
	}
	info := shellExecuteInfo{mask: seeMaskNoCloseProcess | seeMaskNoAsync, verb: verb, file: file, parameters: params, show: windows.SW_HIDE}
	info.size = uint32(unsafe.Sizeof(info))
	if r, _, e := procShellExecuteEx.Call(uintptr(unsafe.Pointer(&info))); r == 0 {
		if errors.Is(e, windows.ERROR_CANCELLED) {
			return 0, errors.New("cancelled")
		}
		return 0, e
	}
	if info.process == 0 {
		return 0, errors.New("no process")
	}
	defer windows.CloseHandle(info.process)
	if _, err := windows.WaitForSingleObject(info.process, windows.INFINITE); err != nil {
		return 0, err
	}
	var code uint32
	err = windows.GetExitCodeProcess(info.process, &code)
	return code, err
}

const installHint = "hedioum-client install, as administrator"

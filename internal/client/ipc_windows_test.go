package client

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"golang.org/x/sys/windows"
)

// TestHelperPipe runs the helper on a named pipe: the caller is found by
// impersonation, and an administrator is obeyed.
func TestHelperPipe(t *testing.T) {
	if !Privileged() {
		t.Skip("needs an elevated test")
	}
	defer func(s string, o windows.WELL_KNOWN_SID_TYPE) { pipeSDDL, pipeOwner = s, o }(pipeSDDL, pipeOwner)
	pipeSDDL, pipeOwner = "O:BAD:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GRGW;;;IU)", windows.WinBuiltinAdministratorsSid
	h, _ := newTestHelper(t)
	pipe := fmt.Sprintf(`\\.\pipe\hedioum-test-%d`, windows.GetCurrentProcessId())
	ln, err := Listen(pipe)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- h.Run(ctx, ln) }()
	if r, err := Call(pipe, Request{Cmd: "status"}); err != nil || !r.OK || r.Status.Version != Version {
		t.Fatalf("%+v %v", r, err)
	}
	c, err := dialService(pipe)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(c, "{bad\n")
	var r Response
	if err := json.NewDecoder(c).Decode(&r); err != nil || r.OK {
		t.Errorf("%+v %v", r, err)
	}
	c.Close()
	pipeOwner = windows.WinLocalSystemSid
	if _, err := dialService(pipe); err == nil {
		t.Error("a pipe that is not the service's was trusted")
	}
	cancel()
	if err := <-done; err != nil {
		t.Error(err)
	}
}

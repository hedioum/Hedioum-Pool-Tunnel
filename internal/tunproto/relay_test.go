package tunproto

import (
	"bytes"
	"testing"
)

func TestAsHeaderRoundTrip(t *testing.T) {
	var b bytes.Buffer
	in := AsHeader{User: "ali", Device: "00112233445566778899aabbccddeeff", Src: "5.6.7.8:1234"}
	if err := WriteAsHeader(&b, in); err != nil {
		t.Fatal(err)
	}
	b.WriteString("inner")
	ty, err := ReadStreamType(&b)
	if err != nil || ty != StreamAs {
		t.Fatalf("type %x %v", ty, err)
	}
	out, err := ReadAsHeader(&b)
	if err != nil || out != in {
		t.Fatalf("header %+v %v", out, err)
	}
	if b.String() != "inner" {
		t.Fatalf("inner stream changed: %q", b.String())
	}
}

func TestAsHeaderNeedsUser(t *testing.T) {
	var b bytes.Buffer
	if err := WriteJSON(&b, AsHeader{}); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadAsHeader(&b); err == nil {
		t.Fatal("a header without a user was accepted")
	}
}

func TestSyncRequestFrame(t *testing.T) {
	var b bytes.Buffer
	if err := WriteSyncRequest(&b, SyncRequest{Since: 7}); err != nil {
		t.Fatal(err)
	}
	ty, _ := ReadStreamType(&b)
	var q SyncRequest
	if ty != StreamRelaySync || ReadJSON(&b, &q) != nil || q.Since != 7 {
		t.Fatalf("sync frame: %x %+v", ty, q)
	}
}

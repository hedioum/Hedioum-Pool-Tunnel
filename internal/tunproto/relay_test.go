package tunproto

import (
	"bytes"
	"fmt"
	"strings"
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

// A sync answer of the most users a server holds goes in several frames, each under
// the JSON frame cap, and is read back whole.
func TestSyncReplyChunks(t *testing.T) {
	var users []RelayUser
	for i := 0; i < 1000; i++ {
		users = append(users, RelayUser{Name: fmt.Sprintf("%032d", i), Key: fmt.Sprintf("%032x", i)})
	}
	var b bytes.Buffer
	if err := WriteSyncReply(&b, SyncReply{Gen: 9, Full: true, Users: users}); err != nil {
		t.Fatal(err)
	}
	if b.Len() < maxJSONFrame {
		t.Fatalf("the test list is too small to need chunks (%d bytes)", b.Len())
	}
	got, err := ReadSyncReply(&b)
	if err != nil || got.Gen != 9 || !got.Full || len(got.Users) != 1000 || got.Users[999] != users[999] || got.More {
		t.Fatalf("read back: gen %d full %v n %d err %v", got.Gen, got.Full, len(got.Users), err)
	}
	// An empty answer is one frame with an empty list.
	b.Reset()
	if err := WriteSyncReply(&b, SyncReply{Gen: 3}); err != nil {
		t.Fatal(err)
	}
	got, err = ReadSyncReply(&b)
	if err != nil || got.Gen != 3 || got.Users == nil || len(got.Users) != 0 || b.Len() != 0 {
		t.Fatalf("empty answer: %+v %v", got, err)
	}
}

func TestKeyID(t *testing.T) {
	a, b := KeyID("a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"), KeyID("b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2")
	if len(a) != 16 || a == b || a != KeyID("a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1") || a != strings.ToLower(a) {
		t.Fatalf("KeyID %q %q", a, b)
	}
	var buf bytes.Buffer
	in := AsHeader{User: "ali", KeyID: a}
	_ = WriteAsHeader(&buf, in)
	_, _ = ReadStreamType(&buf)
	if out, err := ReadAsHeader(&buf); err != nil || out.KeyID != a {
		t.Fatalf("KeyID lost on the wire: %+v %v", out, err)
	}
}

// A relay key is the user's key derived for one relay: fixed, 32 hex, other for each
// relay, and never the key itself.
func TestRelayAuthKey(t *testing.T) {
	const user = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
	k := RelayAuthKey(user, "tehran")
	if len(k) != 32 || strings.Trim(k, "0123456789abcdef") != "" || k == user {
		t.Fatalf("%q", k)
	}
	if RelayAuthKey(user, "tehran") != k || RelayAuthKey(user, "tabriz") == k || RelayAuthKey("b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2", "tehran") == k {
		t.Fatal("not one key per user and relay")
	}
}

// A StreamAs header is small: a relay cannot make the foreign read a long one.
func TestAsHeaderBounded(t *testing.T) {
	var b bytes.Buffer
	if err := WriteAsHeader(&b, AsHeader{User: "ali", Device: strings.Repeat("a", 32), Src: "203.0.113.5:443", KeyID: "0123456789abcdef"}); err != nil {
		t.Fatal(err)
	}
	b.Next(1)
	if _, err := ReadAsHeader(&b); err != nil {
		t.Fatal(err)
	}
	b.Reset()
	_ = WriteAsHeader(&b, AsHeader{User: "ali", Src: strings.Repeat("x", 2000), KeyID: "k"})
	b.Next(1)
	if _, err := ReadAsHeader(&b); err == nil {
		t.Fatal("a long header was read")
	}
}

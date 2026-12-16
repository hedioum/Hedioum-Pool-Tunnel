package egress

import (
	"net"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

func TestVersionStream(t *testing.T) {
	Version = "v9.9.9"
	defer func() { Version = "" }()
	client, server := net.Pipe()
	defer client.Close()
	go handleLogicalStream(server, nil)
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	if err := tunproto.WriteVersionRequest(client, tunproto.Protocol); err != nil {
		t.Fatal(err)
	}
	p, v, err := tunproto.ReadVersionReply(client)
	if err != nil || p != tunproto.Protocol || v != "v9.9.9" {
		t.Fatalf("got %d %q %v", p, v, err)
	}
}

// An unknown stream type is closed unanswered: that is how a client recognises a
// server from before StreamVersion, and it must stay so for the next new type.
func TestUnknownStreamClosed(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	go handleLogicalStream(server, nil)
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := client.Write([]byte{0x7f}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := tunproto.ReadVersionReply(client); err == nil {
		t.Fatal("an unknown stream type got an answer")
	}
}

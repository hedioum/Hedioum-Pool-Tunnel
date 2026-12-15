package egress

import (
	"net"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

// Version is this server's release, told to a client that asks; set by the program.
var Version string

// handleVersionStream answers a client's question about our protocol. The question
// only comes after the pipe has authenticated, inside its encryption. The client
// decides alone whether the two can work together.
func handleVersionStream(stream net.Conn) {
	_ = stream.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := tunproto.ReadVersionRequest(stream); err != nil {
		return
	}
	_ = tunproto.WriteVersionReply(stream, tunproto.Protocol, Version)
}

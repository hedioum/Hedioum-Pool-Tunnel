package netx

import (
	"encoding/binary"
	"net"
	"sync"
)

// yamux frame header: version(1) type(1) flags(2) stream(4) length(4).
const (
	yamuxHeaderLen = 12
	yamuxTypeData  = 0
)

// coalescer joins each yamux data-frame header with the frame body that yamux
// writes right after it, so the pair leaves as one write: one TLS record, or one
// AEAD frame on the SSH mimic, instead of a fixed 12-byte record in front of
// every data record (a regular small/large pattern no browser produces). The
// bytes on the stream are unchanged, so either side may run without it.
type coalescer struct {
	net.Conn
	mu  sync.Mutex
	hdr []byte // a pending data header, waiting for its body
	buf []byte
}

// CoalesceYamux wraps the authenticated connection a yamux session runs on.
func CoalesceYamux(c net.Conn) net.Conn { return &coalescer{Conn: c} }

func isDataHeader(p []byte) bool {
	return len(p) == yamuxHeaderLen && p[0] == 0 && p[1] == yamuxTypeData && binary.BigEndian.Uint32(p[8:12]) > 0
}

func (c *coalescer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.hdr == nil {
		if isDataHeader(p) {
			// yamux writes the body next (session sendLoop); hold the header.
			c.hdr = append(c.buf[:0], p...)
			return len(p), nil
		}
		return c.Conn.Write(p)
	}
	c.buf = append(c.hdr, p...)
	c.hdr = nil
	n, err := c.Conn.Write(c.buf)
	n -= yamuxHeaderLen
	if n < 0 {
		n = 0
	}
	if len(c.buf) > 1<<20 {
		c.buf = nil // do not pin a large buffer
	}
	return n, err
}

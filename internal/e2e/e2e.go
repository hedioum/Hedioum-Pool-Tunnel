// Package e2e is the layer an app and the foreign put inside every stream that goes
// through a relay, so the relay carries bytes it cannot read or forge.
//
// The relay sees the stream's type byte (it picks the pool by it) and then only this
// layer. The app opens it with a fresh X25519 key, authenticated with the user's own
// key, which the relay never holds (it holds a key derived from it); the foreign
// answers with a fresh key of its own, authenticated the same way. The session keys
// come from both: what a relay records cannot be read later, even with the user's key.
//
//	app → foreign  hello:  version(1) | app's public key(32) | mac(16)
//	foreign → app  reply:  foreign's public key(32) | mac(16)
//	then records both ways: length(2) | sealed(kind(1) | data)
//
// The macs bind the relay's id and the type byte, so a relay cannot move a hello to
// another relay or another kind of stream. The app's first record (kindFinished)
// proves it holds the session keys and carries its device id: the foreign counts the
// stream for the user only then, so a replayed hello opens nothing. Every record is
// one write; a write of a datagram is one record. An end of stream is a record too
// (kindEnd), so the relay cannot cut a stream short unnoticed.
package e2e

import (
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
)

// Version is the hello's first byte.
const Version = 1

// DeviceIDLen is the length of the device id the app's first record carries (zeros:
// the app names none).
const DeviceIDLen = 16

const (
	pubLen    = 32
	macLen    = 16
	helloLen  = 1 + pubLen + macLen
	replyLen  = pubLen + macLen
	overhead  = chacha20poly1305.Overhead
	maxRecord = 16 << 10 // sealed bytes in one record, kind and tag included
	maxData   = maxRecord - 1 - overhead
)

// Record kinds.
const (
	kindData     = 0
	kindEnd      = 1
	kindFinished = 2
)

// Overhead is what one record adds to the data it carries.
const Overhead = 2 + 1 + overhead

// ErrAuth is a hello or a reply whose mac is not the key's, or a first record that
// is not the app's: the stream is closed as if the user were unknown.
var ErrAuth = errors.New("e2e: authentication failed")

// ErrNoReply: the hello got no reply (closed or timed out). The foreign refuses a hello
// by closing, but so does a relay that cannot reach the foreign: this says nothing of
// the key, so it is not ErrAuth.
var ErrNoReply = errors.New("e2e: no reply from the server through the relay")

// ErrTruncated is a stream that ended without its end record.
var ErrTruncated = errors.New("e2e: the stream ended early")

func macKey(userKey string) []byte {
	k, err := hkdf.Key(sha256.New, []byte(userKey), nil, "hedioum e2e v1", 32)
	if err != nil {
		panic(err)
	}
	return k
}

func mac(key []byte, parts ...[]byte) []byte {
	m := hmac.New(sha256.New, key)
	for _, p := range parts {
		var n [2]byte
		binary.BigEndian.PutUint16(n[:], uint16(len(p)))
		m.Write(n[:])
		m.Write(p)
	}
	return m.Sum(nil)[:macLen]
}

// sessionKeys are the two directions' keys, from the shared secret, the user's key
// and everything both sides sent.
func sessionKeys(shared, mk []byte, transcript ...[]byte) (c2s, s2c []byte) {
	h := sha256.New()
	for _, t := range transcript {
		h.Write(t)
	}
	k, err := hkdf.Key(sha256.New, append(append([]byte{}, shared...), mk...), h.Sum(nil), "hedioum e2e v1 keys", 64)
	if err != nil {
		panic(err)
	}
	return k[:32], k[32:]
}

// Conn is one stream inside the layer.
type Conn struct {
	raw net.Conn

	// client only: the handshake runs on the first Write. state is stIdle, stShaking
	// (the handshake runs) or stReady (ready is closed, err set).
	state     atomic.Int32
	hsTimeout time.Duration // handshakeTimeout; shorter in tests
	ready     chan struct{}
	err       error
	clientKey []byte // mac key
	relayID   string
	device    []byte

	wmu   sync.Mutex
	wseal cipherState
	ended bool // the end record went out

	rmu   sync.Mutex
	ropen cipherState
	rbuf  []byte
	reof  bool
	rerr  error
}

type cipherState struct {
	aead  cipher.AEAD
	count uint64
}

func (c *cipherState) nonce() []byte {
	var n [chacha20poly1305.NonceSize]byte
	binary.BigEndian.PutUint64(n[4:], c.count)
	c.count++
	return n[:]
}

func newState(key []byte) cipherState {
	a, err := chacha20poly1305.New(key)
	if err != nil {
		panic(err)
	}
	return cipherState{aead: a}
}

// Client returns raw with the layer put on lazily: the first Write's first byte is the
// stream's type byte, sent as it is; the hello follows it, the handshake completes
// (one round trip through the relay) and the rest goes sealed. key is the user's own
// key, relayID the id of the relay the stream goes through, device the app's device id
// (nil: none).
func Client(raw net.Conn, key, relayID string, device []byte) *Conn {
	return &Conn{raw: raw, ready: make(chan struct{}), hsTimeout: handshakeTimeout, clientKey: macKey(key), relayID: relayID, device: device}
}

const (
	stIdle int32 = iota
	stShaking
	stReady
)

// handshakeTimeout bounds waiting for the foreign's reply to the hello.
const handshakeTimeout = 12 * time.Second

// ErrCloseWriteFirst: CloseWrite came before any Write, so the layer never started.
var ErrCloseWriteFirst = errors.New("e2e: CloseWrite before the first Write")

func (c *Conn) handshake(t byte) error {
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	pub := priv.PublicKey().Bytes()
	tb := []byte{t}
	hello := append([]byte{Version}, pub...)
	hello = append(hello, mac(c.clientKey, []byte("c"), []byte(c.relayID), tb, pub)...)
	if _, err := c.raw.Write(append(tb, hello...)); err != nil {
		return err
	}
	reply := make([]byte, replyLen)
	_ = c.raw.SetReadDeadline(time.Now().Add(c.hsTimeout))
	_, err = io.ReadFull(c.raw, reply)
	_ = c.raw.SetReadDeadline(time.Time{})
	if err != nil {
		var ne net.Error
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &ne) && ne.Timeout() {
			return fmt.Errorf("%w: %v", ErrNoReply, err) // refused, or the relay cut it
		}
		return err
	}
	peer := reply[:pubLen]
	if !hmac.Equal(reply[pubLen:], mac(c.clientKey, []byte("s"), []byte(c.relayID), tb, pub, peer)) {
		return ErrAuth
	}
	pk, err := ecdh.X25519().NewPublicKey(peer)
	if err != nil {
		return ErrAuth
	}
	shared, err := priv.ECDH(pk)
	if err != nil {
		return ErrAuth
	}
	c2s, s2c := sessionKeys(shared, c.clientKey, []byte(c.relayID), tb, hello, reply)
	c.wseal, c.ropen = newState(c2s), newState(s2c)
	dev := make([]byte, DeviceIDLen)
	copy(dev, c.device)
	return c.writeRecord(kindFinished, dev)
}

// Server completes the layer on a stream whose type byte t has been read, for the user
// whose own key is key, through the relay with id relayID. It returns the device id the
// app named (nil: none). Any failure is ErrAuth or the stream's error; the caller closes.
func Server(raw net.Conn, t byte, key, relayID string) (*Conn, []byte, error) {
	hello := make([]byte, helloLen)
	if _, err := io.ReadFull(raw, hello); err != nil {
		return nil, nil, err
	}
	mk := macKey(key)
	tb := []byte{t}
	pub := hello[1 : 1+pubLen]
	if hello[0] != Version || !hmac.Equal(hello[1+pubLen:], mac(mk, []byte("c"), []byte(relayID), tb, pub)) {
		return nil, nil, ErrAuth
	}
	if !hellos.fresh(relayID, pub, time.Now()) {
		return nil, nil, ErrAuth // a replay: refused before any key exchange
	}
	pk, err := ecdh.X25519().NewPublicKey(pub)
	if err != nil {
		return nil, nil, ErrAuth
	}
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	shared, err := priv.ECDH(pk)
	if err != nil {
		return nil, nil, ErrAuth
	}
	mine := priv.PublicKey().Bytes()
	reply := append(append([]byte{}, mine...), mac(mk, []byte("s"), []byte(relayID), tb, pub, mine)...)
	if _, err := raw.Write(reply); err != nil {
		return nil, nil, err
	}
	c2s, s2c := sessionKeys(shared, mk, []byte(relayID), tb, hello, reply)
	c := &Conn{raw: raw, ready: make(chan struct{})}
	c.state.Store(stReady) // nothing lazy on this side
	close(c.ready)
	c.wseal, c.ropen = newState(s2c), newState(c2s)
	kind, data, err := c.readRecord()
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, ErrTruncated) {
			return nil, nil, ErrAuth
		}
		return nil, nil, err
	}
	if kind != kindFinished || len(data) != DeviceIDLen {
		return nil, nil, ErrAuth
	}
	if subtle.ConstantTimeCompare(data, make([]byte, DeviceIDLen)) == 1 {
		return c, nil, nil
	}
	return c, data, nil
}

// helloWindow is how long the foreign remembers a hello's public key: one replayed
// within it is refused at once. A replay later still fails (the relay never has the
// app's private key); this only makes it cheap.
const helloWindow = 60 * time.Second

// maxHellos bounds the memory; past it the oldest half is forgotten.
const maxHellos = 1 << 16

// seenHellos is the hellos of the last helloWindow, per relay.
type seenHellos struct {
	mu   sync.Mutex
	seen map[string]time.Time // relay id + public key
}

var hellos = &seenHellos{seen: map[string]time.Time{}}

// fresh reports whether pub was not seen through relayID within helloWindow, and notes it.
func (h *seenHellos) fresh(relayID string, pub []byte, now time.Time) bool {
	k := relayID + "\x00" + string(pub)
	h.mu.Lock()
	defer h.mu.Unlock()
	if at, ok := h.seen[k]; ok && now.Sub(at) < helloWindow {
		return false
	}
	if len(h.seen) >= maxHellos {
		for key, at := range h.seen {
			if now.Sub(at) >= helloWindow || len(h.seen) >= maxHellos/2 {
				delete(h.seen, key)
			}
		}
	}
	h.seen[k] = now
	return true
}

func (c *Conn) writeRecord(kind byte, data []byte) error {
	out := make([]byte, 2, 2+1+len(data)+overhead)
	pt := append([]byte{kind}, data...)
	out = c.wseal.aead.Seal(out, c.wseal.nonce(), pt, nil)
	binary.BigEndian.PutUint16(out, uint16(len(out)-2))
	_, err := c.raw.Write(out)
	return err
}

func (c *Conn) readRecord() (byte, []byte, error) {
	var n [2]byte
	if _, err := io.ReadFull(c.raw, n[:]); err != nil {
		if errors.Is(err, io.EOF) {
			return 0, nil, ErrTruncated
		}
		return 0, nil, err
	}
	l := int(binary.BigEndian.Uint16(n[:]))
	if l < 1+overhead || l > maxRecord {
		return 0, nil, ErrAuth
	}
	buf := make([]byte, l)
	if _, err := io.ReadFull(c.raw, buf); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return 0, nil, ErrTruncated
		}
		return 0, nil, err
	}
	pt, err := c.ropen.aead.Open(buf[:0], c.ropen.nonce(), buf, nil)
	if err != nil {
		return 0, nil, ErrAuth
	}
	return pt[0], pt[1:], nil
}

// Write seals p, one record per maxData bytes. On a client the first Write starts the
// layer: its first byte is the stream's type byte.
func (c *Conn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	sent := 0
	if c.state.CompareAndSwap(stIdle, stShaking) {
		c.wmu.Lock()
		c.err = c.handshake(p[0])
		c.wmu.Unlock()
		c.state.Store(stReady)
		close(c.ready)
		sent = 1
	}
	<-c.ready
	if c.err != nil {
		return 0, c.err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.ended {
		return sent, net.ErrClosed
	}
	for rest := p[sent:]; len(rest) > 0; {
		n := min(len(rest), maxData)
		if err := c.writeRecord(kindData, rest[:n]); err != nil {
			return sent, err
		}
		sent += n
		rest = rest[n:]
	}
	return sent, nil
}

// Read opens the records the peer sent. The peer's end record is io.EOF; a stream that
// ends without one is ErrTruncated.
func (c *Conn) Read(p []byte) (int, error) {
	<-c.ready
	if c.err != nil {
		return 0, c.err
	}
	c.rmu.Lock()
	defer c.rmu.Unlock()
	for len(c.rbuf) == 0 {
		if c.reof {
			return 0, io.EOF
		}
		if c.rerr != nil {
			return 0, c.rerr
		}
		kind, data, err := c.readRecord()
		if err != nil {
			c.rerr = err // a record half read cannot be resumed, a timeout included
			return 0, err
		}
		switch kind {
		case kindData:
			c.rbuf = data
		case kindEnd:
			c.reof = true
		default:
			c.rerr = ErrAuth
		}
	}
	n := copy(p, c.rbuf)
	c.rbuf = c.rbuf[n:]
	return n, nil
}

// CloseWrite sends the end record and half-closes the stream (a yamux stream's Close
// is a half-close); reading goes on.
func (c *Conn) CloseWrite() error {
	if c.state.Load() == stIdle {
		return ErrCloseWriteFirst // a half-closed stream with no handshake is none
	}
	<-c.ready
	if c.err != nil {
		return c.err
	}
	err := c.end()
	if cw, ok := c.raw.(interface{ CloseWrite() error }); ok {
		if e := cw.CloseWrite(); err == nil {
			err = e
		}
		return err
	}
	if e := c.raw.Close(); err == nil {
		err = e
	}
	return err
}

// endTimeout bounds sending the end record on Close.
const endTimeout = 2 * time.Second

// end sends the end record once (only after the layer is up).
func (c *Conn) end() error {
	select {
	case <-c.ready:
	default:
		return nil // the layer never started: nothing to end
	}
	if c.err != nil {
		return nil
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.ended {
		return nil
	}
	c.ended = true
	return c.writeRecord(kindEnd, nil)
}

// Close sends the end record (bounded by endTimeout) and closes the stream. A client
// closed before its first Write never starts the layer; one closed while its handshake
// waits closes the stream at once, which ends the handshake.
func (c *Conn) Close() error {
	if c.state.CompareAndSwap(stIdle, stReady) {
		c.err = net.ErrClosed
		close(c.ready)
	} else if c.state.Load() == stShaking {
		return c.raw.Close()
	}
	_ = c.raw.SetWriteDeadline(time.Now().Add(endTimeout))
	_ = c.end()
	return c.raw.Close()
}

func (c *Conn) LocalAddr() net.Addr                { return c.raw.LocalAddr() }
func (c *Conn) RemoteAddr() net.Addr               { return c.raw.RemoteAddr() }
func (c *Conn) SetDeadline(t time.Time) error      { return c.raw.SetDeadline(t) }
func (c *Conn) SetReadDeadline(t time.Time) error  { return c.raw.SetReadDeadline(t) }
func (c *Conn) SetWriteDeadline(t time.Time) error { return c.raw.SetWriteDeadline(t) }

// String names the layer in logs.
func (c *Conn) String() string { return fmt.Sprintf("e2e(%v)", c.raw.RemoteAddr()) }

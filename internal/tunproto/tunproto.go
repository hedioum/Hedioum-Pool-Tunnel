// Package tunproto defines the framing that rides inside each authenticated
// yamux stream between the Iran hub and the foreign egress. Keeping it in one
// place stops the ingress and egress sides from drifting.
//
// Every logical stream begins with a 1-byte stream type:
//
//	0x01 StreamTCP  -> [0x01][u16 targetLen][target "host:port"] , then raw bytes
//	0x03 StreamUDP  -> [0x03] , then a sequence of length-prefixed datagrams:
//	                   [u16 recordLen][ATYP][ADDR][PORT][payload]
//
// The ATYP/ADDR/PORT encoding is identical to SOCKS5's address encoding, so the
// hub can move bytes between the SOCKS UDP header and a datagram record with no
// reformatting. This package is deliberately OS-independent so the ingress side
// can later be reused in a cross-platform client package.
package tunproto

import (
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
)

// Stream types (first byte of every logical stream).
const (
	StreamTCP       byte = 0x01
	StreamUDP       byte = 0x03
	StreamSpeedtest byte = 0x05 // [0x05][dir 1B][u16 seconds] then random data
	StreamVersion   byte = 0x06 // [0x06][u16 protocol] -> [u16 protocol][u8 len][version]
	// StreamAccount asks about the key the pipe authenticated with (v0.13+):
	// [0x07] -> [u16 len][JSON account].
	StreamAccount byte = 0x07
	// StreamAdmin manages the server's users; only the owner's key may use it
	// (v0.13+): [0x08][u16 len][JSON request] -> [u16 len][JSON reply].
	StreamAdmin byte = 0x08
	// StreamDevice names the device a pipe belongs to, so the server counts a
	// user's devices by what they are rather than by address (v0.13+). It is the
	// first stream of a pipe and gets no answer: [0x09][16-byte id]. Older servers
	// drop it.
	StreamDevice byte = 0x09
	// StreamAs carries one app stream through a relay (v0.14). Only a pipe that
	// authenticated with a relay's key may send it: [0x0A][u16 len][JSON AsHeader],
	// then the app's stream exactly as the app sent it, its own type byte first. The
	// relay never parses or resolves the inner target. Older servers drop it.
	StreamAs byte = 0x0A
	// StreamRelaySync gives a relay the keys of the users it may let in (v0.14):
	// [0x0B][u16 len][JSON SyncRequest] -> [u16 len][JSON SyncReply]. Relay keys only.
	StreamRelaySync byte = 0x0B
)

// AsHeader names the user and device an app stream relayed with StreamAs belongs to.
type AsHeader struct {
	User   string `json:"u"`           // the user the app authenticated as on the relay
	Device string `json:"d,omitempty"` // hex of the app's StreamDevice id; "" = the app named none
	Src    string `json:"s,omitempty"` // the app's address as the relay saw it (PROXY protocol included)
	// KeyID is KeyID of the key the app authenticated with on the relay (its RelayAuthKey
	// for that relay), so the foreign refuses a reset key before the relay's next sync.
	// Required: the foreign closes a StreamAs without it like one of an unknown user.
	KeyID string `json:"k,omitempty"`
}

// KeyID names a key without giving it away: the lower-hex of the first 8 bytes of
// the SHA-256 of the key as written (32 hex).
func KeyID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:8])
}

// RelayAuthKey is the key an app logs in to a relay with instead of its own key:
// HKDF-SHA256 of the user's key (as written) with "hedioum relay auth v1|" and the
// relay's id (random, new for every relay added: a relay added again under an old name
// accepts none of the old one's keys), as 32 hex. The foreign syncs each relay only these keys, and accepts
// only a user's own key on its direct pipes, so a seized relay holds nothing that opens
// the foreign or reads a user's direct sessions, nor a key of another relay.
func RelayAuthKey(userKey, relayID string) string {
	k, err := hkdf.Key(sha256.New, []byte(userKey), nil, "hedioum relay auth v1|"+relayID, 16)
	if err != nil {
		panic(err) // a fixed hash and length: never
	}
	return hex.EncodeToString(k)
}

// SyncRequest asks the foreign for its relay users.
type SyncRequest struct {
	Since int64 `json:"since,omitempty"` // the generation the relay holds; 0 = send the full list
	// Wait (seconds, at most MaxSyncWait): when Since is the current generation, the
	// foreign holds the answer until the users change or Wait runs out (a long poll), so
	// a user added on the foreign is known on the relay within a moment.
	Wait int `json:"wait,omitempty"`
}

// MaxSyncWait bounds SyncRequest.Wait, in seconds.
const MaxSyncWait = 60

// SyncReply lists the users a relay may let in. It never carries the owner's key.
type SyncReply struct {
	Gen   int64       `json:"gen"`
	Full  bool        `json:"full"` // Users is the whole list, not changes since Since
	Users []RelayUser `json:"users"`
	// More says another SyncReply frame of the same answer follows on the stream: a
	// long list is sent in several frames (each under the JSON frame cap), all with
	// the same Gen and Full. ReadSyncReply joins them.
	More bool `json:"more,omitempty"`
}

// RelayUser is a user as a relay knows it: enough to authenticate the app.
type RelayUser struct {
	Name string `json:"n"`
	Key  string `json:"k"`             // 32 hex
	Off  bool   `json:"off,omitempty"` // removed (in a change list): drop the key
}

// WriteAsHeader writes the StreamAs type byte and header; the inner stream follows.
func WriteAsHeader(w io.Writer, h AsHeader) error {
	if _, err := w.Write([]byte{StreamAs}); err != nil {
		return err
	}
	return WriteJSON(w, h)
}

// ReadAsHeader reads the header of a StreamAs stream (its type byte already consumed).
func ReadAsHeader(r io.Reader) (AsHeader, error) {
	var h AsHeader
	if err := readJSONMax(r, &h, maxAsHeader); err != nil {
		return h, err
	}
	if h.User == "" {
		return h, errors.New("tunproto: relayed stream names no user")
	}
	return h, nil
}

// WriteSyncRequest writes the StreamRelaySync type byte and request.
func WriteSyncRequest(w io.Writer, q SyncRequest) error {
	if _, err := w.Write([]byte{StreamRelaySync}); err != nil {
		return err
	}
	return WriteJSON(w, q)
}

// syncChunk is how many users one SyncReply frame carries: a user is at most about
// 80 bytes of JSON (a 32-character name and the key), so a frame stays near 40 KB.
const syncChunk = 500

// maxSyncFrames bounds the frames of one sync answer a reader accepts.
const maxSyncFrames = 64

// WriteSyncReply writes rep as one or more frames (rep.Users split in chunks, More
// set on every frame but the last).
func WriteSyncReply(w io.Writer, rep SyncReply) error {
	users := rep.Users
	for {
		part := rep
		part.Users = users
		if len(users) > syncChunk {
			part.Users = users[:syncChunk]
		}
		users = users[len(part.Users):]
		part.More = len(users) > 0
		if part.Users == nil {
			part.Users = []RelayUser{}
		}
		if err := WriteJSON(w, part); err != nil {
			return err
		}
		if !part.More {
			return nil
		}
	}
}

// ReadSyncReply reads a whole sync answer, joining the frames WriteSyncReply split.
func ReadSyncReply(r io.Reader) (SyncReply, error) {
	var out SyncReply
	for i := 0; ; i++ {
		if i == maxSyncFrames {
			return SyncReply{}, errors.New("tunproto: sync answer too long")
		}
		var part SyncReply
		if err := ReadJSON(r, &part); err != nil {
			return SyncReply{}, err
		}
		if i > 0 && (part.Gen != out.Gen || part.Full != out.Full) {
			return SyncReply{}, errors.New("tunproto: sync answer frames disagree")
		}
		out.Gen, out.Full = part.Gen, part.Full
		out.Users = append(out.Users, part.Users...)
		if !part.More {
			if out.Users == nil {
				out.Users = []RelayUser{}
			}
			return out, nil
		}
	}
}

// DeviceIDLen is the length of the id a StreamDevice carries.
const DeviceIDLen = 16

// maxJSONFrame bounds one JSON frame of the account, admin and relay streams. A sync
// reply of a few thousand users fits (about 60 bytes each).
const maxJSONFrame = 64 << 10

// WriteJSON writes v as one length-prefixed JSON frame.
func WriteJSON(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(b) > maxJSONFrame {
		return errors.New("tunproto: JSON frame too long")
	}
	out := binary.BigEndian.AppendUint16(make([]byte, 0, 2+len(b)), uint16(len(b)))
	_, err = w.Write(append(out, b...))
	return err
}

// ReadJSON reads one length-prefixed JSON frame into v.
func ReadJSON(r io.Reader, v any) error { return readJSONMax(r, v, maxJSONFrame) }

// maxAsHeader bounds a StreamAs header: a user name, a device id, an address and a key id.
const maxAsHeader = 512

func readJSONMax(r io.Reader, v any, max int) error {
	var n [2]byte
	if _, err := io.ReadFull(r, n[:]); err != nil {
		return err
	}
	if int(binary.BigEndian.Uint16(n[:])) > max {
		return errors.New("tunproto: JSON frame too long")
	}
	b := make([]byte, binary.BigEndian.Uint16(n[:]))
	if _, err := io.ReadFull(r, b); err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// Protocol counts changes to what rides inside the streams. 1 is every server before
// StreamVersion: such a server closes the stream unanswered. Each side works with the
// one before and the one after its own.
//
// StreamAccount and StreamAdmin came without a new protocol number: a server
// without them closes the stream unanswered, like any unknown stream type.
const Protocol = 2

// maxVersionLen bounds the release name in a version reply.
const maxVersionLen = 64

// WriteVersionRequest asks the other side for its protocol, giving ours.
func WriteVersionRequest(w io.Writer, protocol uint16) error {
	var b [3]byte
	b[0] = StreamVersion
	binary.BigEndian.PutUint16(b[1:3], protocol)
	_, err := w.Write(b[:])
	return err
}

// ReadVersionRequest reads the asker's protocol (the stream type byte must already be
// consumed via ReadStreamType).
func ReadVersionRequest(r io.Reader) (uint16, error) {
	var b [2]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint16(b[:]), nil
}

// WriteVersionReply answers with our protocol and release name, cut to 64 bytes.
func WriteVersionReply(w io.Writer, protocol uint16, version string) error {
	if len(version) > maxVersionLen {
		version = version[:maxVersionLen]
	}
	b := make([]byte, 3, 3+len(version))
	binary.BigEndian.PutUint16(b[0:2], protocol)
	b[2] = byte(len(version))
	_, err := w.Write(append(b, version...))
	return err
}

// ReadVersionReply reads the other side's protocol and release name.
func ReadVersionReply(r io.Reader) (uint16, string, error) {
	var b [3]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return 0, "", err
	}
	if b[2] > maxVersionLen {
		return 0, "", errors.New("tunproto: version name too long")
	}
	name := make([]byte, b[2])
	if _, err := io.ReadFull(r, name); err != nil {
		return 0, "", err
	}
	return binary.BigEndian.Uint16(b[0:2]), string(name), nil
}

// Speedtest directions (from the hub's perspective).
const (
	SpeedDown byte = 0x01 // egress sends, hub receives (download)
	SpeedUp   byte = 0x02 // hub sends, egress drains (upload)
)

// WriteSpeedtestHeader writes [StreamSpeedtest][dir][u16 seconds].
func WriteSpeedtestHeader(w io.Writer, dir byte, seconds uint16) error {
	var b [4]byte
	b[0] = StreamSpeedtest
	b[1] = dir
	binary.BigEndian.PutUint16(b[2:4], seconds)
	_, err := w.Write(b[:])
	return err
}

// ReadSpeedtestHeader reads [dir][u16 seconds] (the stream type byte must already
// be consumed via ReadStreamType).
func ReadSpeedtestHeader(r io.Reader) (dir byte, seconds uint16, err error) {
	var b [3]byte
	if _, err = io.ReadFull(r, b[:]); err != nil {
		return 0, 0, err
	}
	return b[0], binary.BigEndian.Uint16(b[1:3]), nil
}

// SOCKS-style address types.
const (
	atypIPv4   byte = 0x01
	atypDomain byte = 0x03
	atypIPv6   byte = 0x04
)

const (
	// maxTargetLen bounds the TCP target string.
	maxTargetLen = 2048
	// maxRecord is the largest UDP datagram record (u16 length prefix).
	maxRecord = 0xFFFF
)

var (
	errTargetLen  = errors.New("tunproto: target length out of range")
	errRecordLen  = errors.New("tunproto: datagram record too large")
	errShortAddr  = errors.New("tunproto: truncated address")
	errBadAtyp    = errors.New("tunproto: unknown address type")
	errEmptyChunk = errors.New("tunproto: empty datagram record")
)

// ReadStreamType reads the leading stream-type byte.
func ReadStreamType(r io.Reader) (byte, error) {
	var b [1]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return 0, err
	}
	return b[0], nil
}

// --- TCP header ---

// WriteTCPHeader writes [StreamTCP][u16 len][target].
func WriteTCPHeader(w io.Writer, target string) error {
	if len(target) == 0 || len(target) > maxTargetLen {
		return errTargetLen
	}
	buf := make([]byte, 1+2+len(target))
	buf[0] = StreamTCP
	binary.BigEndian.PutUint16(buf[1:3], uint16(len(target)))
	copy(buf[3:], target)
	_, err := w.Write(buf)
	return err
}

// ReadTCPTarget reads [u16 len][target] (the stream type byte must already be
// consumed via ReadStreamType).
func ReadTCPTarget(r io.Reader) (string, error) {
	var lenBuf [2]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return "", err
	}
	n := int(binary.BigEndian.Uint16(lenBuf[:]))
	if n == 0 || n > maxTargetLen {
		return "", errTargetLen
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", err
	}
	return string(buf), nil
}

// --- UDP header + datagrams ---

// WriteUDPHeader writes the [StreamUDP] marker that opens a UDP stream.
func WriteUDPHeader(w io.Writer) error {
	_, err := w.Write([]byte{StreamUDP})
	return err
}

// Addr is a SOCKS-style destination used in UDP datagram records. Exactly one of
// IP or Domain is set.
type Addr struct {
	IP     net.IP
	Domain string
	Port   uint16
}

// HostPort renders the address for dialing (net.JoinHostPort form).
func (a Addr) HostPort() string {
	host := a.Domain
	if host == "" && a.IP != nil {
		host = a.IP.String()
	}
	return net.JoinHostPort(host, strconv.Itoa(int(a.Port)))
}

// encodedLen returns the number of bytes Addr.encode will write.
func (a Addr) encodedLen() int {
	if a.Domain != "" {
		return 1 + 1 + len(a.Domain) + 2 // ATYP + dlen + domain + port
	}
	if ip4 := a.IP.To4(); ip4 != nil {
		return 1 + 4 + 2
	}
	return 1 + 16 + 2
}

// encode writes ATYP+ADDR+PORT into dst (which must be >= encodedLen) and
// returns the number of bytes written.
func (a Addr) encode(dst []byte) int {
	n := 0
	switch {
	case a.Domain != "":
		dst[0] = atypDomain
		dst[1] = byte(len(a.Domain))
		n = 2 + copy(dst[2:], a.Domain)
	case a.IP.To4() != nil:
		dst[0] = atypIPv4
		n = 1 + copy(dst[1:], a.IP.To4())
	default:
		dst[0] = atypIPv6
		n = 1 + copy(dst[1:], a.IP.To16())
	}
	binary.BigEndian.PutUint16(dst[n:], a.Port)
	return n + 2
}

// decodeAddr parses a SOCKS-style address from the front of b, returning the
// address and the number of bytes it consumed.
func decodeAddr(b []byte) (Addr, int, error) {
	if len(b) < 1 {
		return Addr{}, 0, errShortAddr
	}
	switch b[0] {
	case atypIPv4:
		if len(b) < 1+4+2 {
			return Addr{}, 0, errShortAddr
		}
		ip := make(net.IP, 4)
		copy(ip, b[1:5])
		return Addr{IP: ip, Port: binary.BigEndian.Uint16(b[5:7])}, 7, nil
	case atypIPv6:
		if len(b) < 1+16+2 {
			return Addr{}, 0, errShortAddr
		}
		ip := make(net.IP, 16)
		copy(ip, b[1:17])
		return Addr{IP: ip, Port: binary.BigEndian.Uint16(b[17:19])}, 19, nil
	case atypDomain:
		if len(b) < 2 {
			return Addr{}, 0, errShortAddr
		}
		dlen := int(b[1])
		end := 2 + dlen + 2
		if len(b) < end {
			return Addr{}, 0, errShortAddr
		}
		domain := string(b[2 : 2+dlen])
		return Addr{Domain: domain, Port: binary.BigEndian.Uint16(b[2+dlen : end])}, end, nil
	default:
		return Addr{}, 0, errBadAtyp
	}
}

// WriteDatagram frames one datagram as [u16 recordLen][ATYP][ADDR][PORT][payload]
// and writes it in a single Write. Callers with concurrent writers to the same
// stream must serialize their WriteDatagram calls externally.
func WriteDatagram(w io.Writer, addr Addr, payload []byte) error {
	recordLen := addr.encodedLen() + len(payload)
	if recordLen == 0 {
		return errEmptyChunk
	}
	if recordLen > maxRecord {
		return errRecordLen
	}
	buf := make([]byte, 2+recordLen)
	binary.BigEndian.PutUint16(buf[0:2], uint16(recordLen))
	n := addr.encode(buf[2:])
	copy(buf[2+n:], payload)
	_, err := w.Write(buf)
	return err
}

// ReadDatagram reads one framed datagram, returning its destination/source
// address and an owned copy of the payload.
func ReadDatagram(r io.Reader) (Addr, []byte, error) {
	var lenBuf [2]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return Addr{}, nil, err
	}
	recordLen := int(binary.BigEndian.Uint16(lenBuf[:]))
	if recordLen == 0 {
		return Addr{}, nil, errEmptyChunk
	}
	record := make([]byte, recordLen)
	if _, err := io.ReadFull(r, record); err != nil {
		return Addr{}, nil, err
	}
	addr, n, err := decodeAddr(record)
	if err != nil {
		return Addr{}, nil, err
	}
	payload := make([]byte, recordLen-n)
	copy(payload, record[n:])
	return addr, payload, nil
}

// AddrFromUDP builds an Addr from a resolved UDP address (used for egress->hub
// response datagrams).
func AddrFromUDP(u *net.UDPAddr) Addr {
	return Addr{IP: u.IP, Port: uint16(u.Port)}
}

// ParseSocksUDPHeader parses a SOCKS5 UDP request header
// ([RSV(2)][FRAG(1)][ATYP][ADDR][PORT]) and returns the destination address and
// the offset where the DATA payload begins. FRAG != 0 is rejected.
func ParseSocksUDPHeader(b []byte) (Addr, int, error) {
	if len(b) < 3 {
		return Addr{}, 0, errShortAddr
	}
	if b[2] != 0 {
		return Addr{}, 0, fmt.Errorf("tunproto: fragmented UDP not supported (FRAG=%d)", b[2])
	}
	addr, n, err := decodeAddr(b[3:])
	if err != nil {
		return Addr{}, 0, err
	}
	return addr, 3 + n, nil
}

// BuildSocksUDPHeader writes a SOCKS5 UDP reply header for addr into a new slice
// and appends payload, ready to send to the local SOCKS client.
func BuildSocksUDPHeader(addr Addr, payload []byte) []byte {
	out := make([]byte, 3+addr.encodedLen()+len(payload))
	// RSV(2)=0, FRAG(1)=0 already zero.
	n := addr.encode(out[3:])
	copy(out[3+n:], payload)
	return out
}

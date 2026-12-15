package mimic

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

// Database STARTTLS-family prologues (PostgreSQL, MySQL/MariaDB). Like the mail
// STARTTLS mimics, a short plaintext protocol negotiation upgrades to TLS, after
// which the shared TLS mimic (real TLS + channel-bound token auth) takes over. So a
// passive observer sees a genuine Postgres/MySQL SSL negotiation on the wire, then
// TLS — indistinguishable from a real database that requires SSL — with no domain
// required. Both are the same StartTLSMimic/StartTLSClient, only the prologue differs.
//
// A peer that is not the tunnel client gets what the real server answers: an
// ErrorResponse / ERR packet where the server sends one, silence and a close
// where it does not (garbage, an idle client). The texts and source line
// numbers were compared with a live PostgreSQL 14 and MySQL 8.0 on Ubuntu 22.04.

const (
	pgAuthTimeout    = 60 * time.Second // authentication_timeout
	mysqlConnTimeout = 10 * time.Second // connect_timeout
	dbMaxPacket      = 10000            // PostgreSQL's limit for a startup packet
)

// --- PostgreSQL: client sends SSLRequest, server replies 'S', then TLS. ---
//
// SSLRequest is a fixed 8-byte message: Int32 length=8, Int32 code=80877103. The
// server answers a single byte 'S' (SSL supported) and the TLS handshake follows on
// the same socket. This is exactly what `psql "sslmode=require"` and libpq do.

const (
	pgSSLRequestCode   = 80877103 // 0x04D2162F
	pgGSSENCRequest    = 80877104
	pgCancelRequest    = 80877102
	pgProtocol3        = 196608 // 3.0
	pgMaxStartupFrames = 3
)

// readPGStartup reads one length-prefixed startup-phase message (no type byte).
func readPGStartup(conn net.Conn) (code uint32, body []byte, err error) {
	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n < 8 || n > dbMaxPacket {
		return 0, nil, errNoStartTLS // "invalid length of startup packet": closed silently
	}
	buf := make([]byte, n-4)
	if _, err := io.ReadFull(conn, buf); err != nil {
		return 0, nil, err
	}
	return binary.BigEndian.Uint32(buf[:4]), buf[4:], nil
}

// pgParams parses the key/value pairs of a v3 StartupMessage.
func pgParams(b []byte) map[string]string {
	out := map[string]string{}
	parts := strings.Split(string(b), "\x00")
	for i := 0; i+1 < len(parts); i += 2 {
		if parts[i] == "" {
			break
		}
		out[parts[i]] = parts[i+1]
	}
	return out
}

// pgError builds a FATAL ErrorResponse as the backend sends it.
func pgError(code, msg, file, line, routine string) []byte {
	var f bytes.Buffer
	for _, kv := range [][2]string{{"S", "FATAL"}, {"V", "FATAL"}, {"C", code}, {"M", msg}, {"F", file}, {"L", line}, {"R", routine}} {
		f.WriteString(kv[0])
		f.WriteString(kv[1])
		f.WriteByte(0)
	}
	f.WriteByte(0)
	out := []byte{'E', 0, 0, 0, 0}
	binary.BigEndian.PutUint32(out[1:], uint32(4+f.Len()))
	return append(out, f.Bytes()...)
}

func remoteIP(conn net.Conn) string {
	if a, ok := conn.RemoteAddr().(*net.TCPAddr); ok {
		return a.IP.String()
	}
	h, _, _ := net.SplitHostPort(conn.RemoteAddr().String())
	return h
}

func serverPostgresPrologue(conn net.Conn) error {
	for i := 0; i < pgMaxStartupFrames; i++ {
		_ = conn.SetDeadline(time.Now().Add(pgAuthTimeout))
		code, body, err := readPGStartup(conn)
		if err != nil {
			return err
		}
		if code>>16 == 3 {
			code = pgProtocol3 | code&0xffff // 3.x: handled as 3.0 below
		}
		switch {
		case code == pgSSLRequestCode:
			if len(body) != 0 {
				return errNoStartTLS
			}
			_, err := conn.Write([]byte{'S'}) // SSL supported; TLS ClientHello follows
			return err
		case code == pgGSSENCRequest:
			// Ubuntu's server is built with GSSAPI and accepts; the GSSAPI
			// exchange then fails for want of a keytab, which ends the session.
			if _, err := conn.Write([]byte{'G'}); err != nil {
				return err
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(conn, dbMaxPacket))
			return errNoStartTLS
		case code == pgCancelRequest:
			return errNoStartTLS // processed silently
		case code>>16 == 3:
			p := pgParams(body)
			if code != pgProtocol3 {
				// A newer 3.x minor: NegotiateProtocolVersion (newest minor 0,
				// no unrecognized options), then the startup as 3.0.
				if _, err := conn.Write([]byte{'v', 0, 0, 0, 12, 0, 3, 0, 0, 0, 0, 0, 0}); err != nil {
					return err
				}
			}
			db := p["database"]
			if db == "" {
				db = p["user"]
			}
			msg := fmt.Sprintf(`no pg_hba.conf entry for host "%s", user "%s", database "%s", no encryption`, remoteIP(conn), p["user"], db)
			_, _ = conn.Write(pgError("28000", msg, "auth.c", "553", "ClientAuthentication"))
			return errNoStartTLS
		default:
			msg := fmt.Sprintf("unsupported frontend protocol %d.%d: server supports 3.0 to 3.0", code>>16, code&0xffff)
			switch major := code >> 16; {
			case major == 1 || major == 2:
				// The error goes out in the client's (v2) format.
				_, _ = conn.Write(append([]byte("EFATAL:  "+msg+"\n"), 0))
			case major > 3 && major < 1234:
				_, _ = conn.Write(pgError("0A000", msg, "postmaster.c", "2165", "ProcessStartupPacket"))
			}
			return errNoStartTLS
		}
	}
	return errNoStartTLS
}

// postgresInTLS answers a non-tunnel peer after the TLS handshake: a v3
// StartupMessage gets the SCRAM exchange the server offers over TLS and then a
// failed password; anything else is closed silently.
func postgresInTLS(conn net.Conn) {
	_ = conn.SetDeadline(time.Now().Add(pgAuthTimeout))
	code, body, err := readPGStartup(conn)
	if err != nil || code != pgProtocol3 {
		return
	}
	user := pgParams(body)["user"]
	fail := pgError("28P01", fmt.Sprintf(`password authentication failed for user "%s"`, user), "auth.c", "326", "auth_failed")
	// AuthenticationSASL: channel binding is offered over TLS.
	mechs := "SCRAM-SHA-256-PLUS\x00SCRAM-SHA-256\x00\x00"
	msg := []byte{'R', 0, 0, 0, 0, 0, 0, 0, 10}
	msg = append(msg, mechs...)
	binary.BigEndian.PutUint32(msg[1:], uint32(len(msg)-1))
	if _, err := conn.Write(msg); err != nil {
		return
	}
	// SASLInitialResponse: 'p', len, mechanism\0, int32 len, client-first-message.
	t, payload, err := readPGMessage(conn)
	if err != nil || t != 'p' {
		return
	}
	nonce := ""
	if i := bytes.Index(payload, []byte("r=")); i >= 0 {
		nonce = string(payload[i+2:])
		if j := strings.IndexAny(nonce, ",\x00"); j >= 0 {
			nonce = nonce[:j]
		}
	}
	if nonce == "" {
		_, _ = conn.Write(fail)
		return
	}
	var salt, extra [18]byte
	_, _ = rand.Read(salt[:])
	_, _ = rand.Read(extra[:])
	sfm := "r=" + nonce + base64.StdEncoding.EncodeToString(extra[:]) + ",s=" + base64.StdEncoding.EncodeToString(salt[:16]) + ",i=4096"
	cont := []byte{'R', 0, 0, 0, 0, 0, 0, 0, 11}
	cont = append(cont, sfm...)
	binary.BigEndian.PutUint32(cont[1:], uint32(len(cont)-1))
	if _, err := conn.Write(cont); err != nil {
		return
	}
	if _, _, err := readPGMessage(conn); err != nil {
		return
	}
	_, _ = conn.Write(fail)
}

// readPGMessage reads one typed protocol message.
func readPGMessage(conn net.Conn) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(hdr[1:])
	if n < 4 || n > dbMaxPacket {
		return 0, nil, errNoStartTLS
	}
	b := make([]byte, n-4)
	_, err := io.ReadFull(conn, b)
	return hdr[0], b, err
}

func clientPostgresPrologue(conn net.Conn) error {
	var msg [8]byte
	binary.BigEndian.PutUint32(msg[0:4], 8)
	binary.BigEndian.PutUint32(msg[4:8], pgSSLRequestCode)
	if _, err := conn.Write(msg[:]); err != nil {
		return err
	}
	var resp [1]byte
	if _, err := io.ReadFull(conn, resp[:]); err != nil {
		return err
	}
	if resp[0] != 'S' {
		return errNoStartTLS
	}
	return nil
}

// --- MySQL/MariaDB: server sends the v10 handshake greeting, client replies with an
// SSL-request packet (CLIENT_SSL set), then TLS. Server-speaks-first. ---

const mysqlClientSSL = 0x00000800 // CLIENT_SSL capability bit

// mysqlVersions are version strings of Ubuntu's mysql-server 8.0 packages; one is
// picked per install.
var mysqlVersions = []string{
	"8.0.36-0ubuntu0.22.04.1",
	"8.0.39-0ubuntu0.22.04.1",
	"8.0.40-0ubuntu0.24.04.1",
	"8.0.41-0ubuntu0.24.04.1",
	"8.0.42-0ubuntu0.22.04.1",
}

// mysqlProfile returns the per-install server version and the first connection id
// (a server that has been up for a while has handed out some ids already).
func mysqlProfile(seed string) (string, uint32) {
	h := sha256.Sum256([]byte("hedioum-mysql\x00" + seed))
	ver := hostInfo().mysql
	if ver == "" { // not a known distribution: a stock Ubuntu version
		ver = mysqlVersions[int(h[0])%len(mysqlVersions)]
	}
	return ver, 8 + uint32(binary.BigEndian.Uint16(h[1:3]))%5000
}

// mysqlPacket frames a payload with the 3-byte length and sequence id.
func mysqlPacket(seq byte, p []byte) []byte {
	out := []byte{byte(len(p)), byte(len(p) >> 8), byte(len(p) >> 16), seq}
	return append(out, p...)
}

// mysqlErr builds an ERR packet.
func mysqlErr(seq byte, code uint16, state, msg string) []byte {
	p := []byte{0xff, byte(code), byte(code >> 8), '#'}
	p = append(p, state...)
	p = append(p, msg...)
	return mysqlPacket(seq, p)
}

// readMySQLPacket reads one packet (bounded).
func readMySQLPacket(conn net.Conn) (byte, []byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return 0, nil, err
	}
	plen := int(hdr[0]) | int(hdr[1])<<8 | int(hdr[2])<<16
	if plen < 4 || plen > 4096 {
		return hdr[3], nil, errNoStartTLS
	}
	payload := make([]byte, plen)
	_, err := io.ReadFull(conn, payload)
	return hdr[3], payload, err
}

func serverMySQLPrologue(conn net.Conn, seed string, n uint32) error {
	_ = conn.SetDeadline(time.Now().Add(mysqlConnTimeout))
	if _, err := conn.Write(buildMySQLGreeting(seed, n)); err != nil {
		return err
	}
	// Read the client's SSL-request packet: 4-byte header (3-byte LE length + seq),
	// then exactly length bytes — never over-reading into the TLS ClientHello.
	// mysqld checks the sequence number as soon as the header is in, before the
	// length and the payload.
	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		if isTimeout(err) {
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			_, _ = conn.Write(mysqlErr(1, 1159, "08S01", "Got timeout reading communication packets"))
		}
		return err
	}
	seq := hdr[3]
	if seq != 1 {
		_, _ = conn.Write(mysqlErr(2, 1156, "08S01", "Got packets out of order"))
		return errNoStartTLS
	}
	plen := int(hdr[0]) | int(hdr[1])<<8 | int(hdr[2])<<16
	if plen < 4 || plen > 4096 {
		_, _ = conn.Write(mysqlErr(seq+1, 1043, "08S01", "Bad handshake"))
		return errNoStartTLS
	}
	payload := make([]byte, plen)
	if _, err := io.ReadFull(conn, payload); err != nil {
		if isTimeout(err) {
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			_, _ = conn.Write(mysqlErr(seq+1, 1159, "08S01", "Got timeout reading communication packets"))
		}
		return err
	}
	// Client capability flags are the first 4 bytes (LE). CLIENT_SSL must be set for
	// the client to start TLS next.
	if binary.LittleEndian.Uint32(payload[0:4])&mysqlClientSSL != 0 {
		return nil
	}
	if len(payload) > 32 {
		// A full login without TLS on a server that requires it.
		_, _ = conn.Write(mysqlErr(seq+1, 3159, "HY000", "Connections using insecure transport are prohibited while --require_secure_transport=ON."))
	} else {
		_, _ = conn.Write(mysqlErr(seq+1, 1043, "08S01", "Bad handshake"))
	}
	return errNoStartTLS
}

// mysqlInTLS answers a non-tunnel peer after the TLS handshake: the login is
// refused as a wrong password; malformed input gets "Bad handshake".
func mysqlInTLS(conn net.Conn) {
	_ = conn.SetDeadline(time.Now().Add(mysqlConnTimeout))
	seq, p, err := readMySQLPacket(conn)
	if err != nil {
		if err == errNoStartTLS {
			_, _ = conn.Write(mysqlErr(seq+1, 1043, "08S01", "Bad handshake"))
		}
		return
	}
	if len(p) < 33 {
		_, _ = conn.Write(mysqlErr(seq+1, 1043, "08S01", "Bad handshake"))
		return
	}
	rest := p[32:]
	user := string(rest)
	if i := bytes.IndexByte(rest, 0); i >= 0 {
		user = string(rest[:i])
		rest = rest[i+1:]
	}
	withPW := len(rest) > 0 && rest[0] > 0
	if withPW {
		// caching_sha2_password with an empty cache asks for the full
		// authentication (the password, in clear over TLS), then fails it.
		if _, err := conn.Write(mysqlPacket(seq+1, []byte{0x01, 0x04})); err != nil {
			return
		}
		s2, _, err := readMySQLPacket(conn)
		if err != nil {
			return
		}
		seq = s2
	}
	pw := "NO"
	if withPW {
		pw = "YES"
	}
	_, _ = conn.Write(mysqlErr(seq+1, 1045, "28000", fmt.Sprintf("Access denied for user '%s'@'%s' (using password: %s)", user, remoteIP(conn), pw)))
}

func clientMySQLPrologue(conn net.Conn) error {
	// Consume the server greeting: header + exactly length payload bytes.
	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return err
	}
	plen := int(hdr[0]) | int(hdr[1])<<8 | int(hdr[2])<<16
	if plen <= 0 || plen > 4096 {
		return errNoStartTLS
	}
	if _, err := io.ReadFull(conn, make([]byte, plen)); err != nil {
		return err
	}
	_, err := conn.Write(buildMySQLSSLRequest()) // TLS ClientHello follows immediately
	return err
}

// mysqlSalt returns n random scramble bytes the way the server makes them: 7-bit,
// never NUL or '$'.
func mysqlSalt(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] &= 0x7f
		if b[i] == 0 || b[i] == '$' {
			b[i]++
		}
	}
	return b
}

// buildMySQLGreeting builds a MySQL 8.0 v10 handshake packet as Ubuntu's
// mysql-server sends it: per-install version, incrementing connection id, 7-bit
// scramble, MySQL 8.0 capability flags (CLIENT_SSL included) and the default
// caching_sha2_password plugin.
func buildMySQLGreeting(seed string, n uint32) []byte {
	version, base := mysqlProfile(seed)
	salt := mysqlSalt(20)
	tid := base + n

	p := []byte{0x0a} // protocol version 10
	p = append(p, version...)
	p = append(p, 0x00) // NUL-terminated version
	p = binary.LittleEndian.AppendUint32(p, tid)
	p = append(p, salt[:8]...)
	p = append(p, 0x00)                // filler
	p = append(p, 0xff, 0xff)          // capability flags, lower 16 bits
	p = append(p, 0xff)                // character set: utf8mb4_0900_ai_ci (255)
	p = append(p, 0x02, 0x00)          // status flags: AUTOCOMMIT
	p = append(p, 0xff, 0xdf)          // capability flags, upper 16 bits
	p = append(p, 0x15)                // length of auth-plugin-data (21)
	p = append(p, make([]byte, 10)...) // reserved
	p = append(p, salt[8:]...)         // auth-plugin-data part 2 (12 bytes)
	p = append(p, 0x00)                // NUL terminator for the scramble
	p = append(p, "caching_sha2_password"...)
	p = append(p, 0x00)
	return mysqlPacket(0, p)
}

// buildMySQLSSLRequest builds the client SSL-request packet (sequence 1): capability
// flags with CLIENT_SSL set, max-packet-size, charset, 23 reserved bytes — after
// which the client immediately begins the TLS handshake.
func buildMySQLSSLRequest() []byte {
	payload := make([]byte, 32)
	// capability flags (LE): LONG_PASSWORD|LONG_FLAG|PROTOCOL_41|SSL|TRANSACTIONS|
	// SECURE_CONNECTION|PLUGIN_AUTH|DEPRECATE_EOF
	binary.LittleEndian.PutUint32(payload[0:4], 0x0108AA05)
	binary.LittleEndian.PutUint32(payload[4:8], 0x01000000) // max packet size 16MB
	payload[8] = 0xff                                       // charset utf8mb4
	// payload[9:32] reserved (already zero)
	return mysqlPacket(1, payload)
}

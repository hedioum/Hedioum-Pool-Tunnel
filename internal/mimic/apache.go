package mimic

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"strconv"
	"strings"
	"sync"
	"time"
)

// An Apache-shaped HTTP/1.1 responder for the web decoys (TLS web personas and
// the plaintext :80 port). It follows what a stock Ubuntu Apache 2.4 does with
// the default site, compared with a live Apache 2.4.52 on Ubuntu 22.04: 200 for
// the index with 304 for a matching If-None-Match/If-Modified-Since and 206 for
// a single byte range; Apache's own 404/403/405/501/400/414/408 pages; HEAD
// without a body; OPTIONS with Allow; "100 Continue"; keep-alive headers only
// for a client that asked for them; mod_reqtimeout's 20 s for the request head
// and 5 s between requests; and the "plain HTTP to an SSL-enabled port" 400.

const (
	apacheFirstRequestTimeout = 20 * time.Second // mod_reqtimeout header=20
	apacheKeepAliveTimeout    = 5 * time.Second  // KeepAliveTimeout 5
	apacheMaxKeepAlive        = 100              // MaxKeepAliveRequests 100
	apacheLimitLine           = 8190             // LimitRequestLine, LimitRequestFieldSize
	apacheLimitFields         = 100              // LimitRequestFields
	apacheAllow               = "GET,POST,OPTIONS,HEAD"
)

// apacheSite describes one Apache virtual host as the decoy serves it.
type apacheSite struct {
	server       string // Server header (ServerTokens OS)
	host         string // ServerName ("" = none set: Apache shows the local IP)
	index        string // body of / and /index.html
	indexType    string // Content-Type of the index
	vary         string // Vary header of the index ("" = none)
	gzip         bool   // mod_deflate compresses the index for gzip clients
	lastModified string
	etag         string // quoted ETag of the index
	// redirect, when set, answers every request with a 301 to https://redirect/...
	// (the certbot-style :80 vhost of a site with a certificate).
	redirect string
	// acme, when set, serves /.well-known/acme-challenge/ (HTTP-01).
	acme http.Handler

	gzOnce sync.Once
	gzBody []byte
}

type apacheResp struct {
	status int
	mid    [][2]string // headers between Server and Content-Length
	vary   [][2]string // headers between Content-Length and Keep-Alive
	ctype  string      // "" = no Content-Type
	body   []byte
	head   bool // HEAD: send the headers of body, without it
	close  bool // force Connection: close
	noBody bool // 304: no Content-Length, no Content-Type, no body
}

// errNoRequestLine: the connection ended or timed out before a full request
// line; Apache closes such a connection without an answer.
var errNoRequestLine = errors.New("no request line")

// apacheHeadError is a request head Apache refuses with a status.
type apacheHeadError struct {
	status int
	para   string // the error page's paragraph ("" = the default one)
	host   string // Host header, if it was read
}

func (e *apacheHeadError) Error() string { return "apache: " + strconv.Itoa(e.status) }

// readApacheHead reads one request head (request line and header fields) with
// Apache's limits. It returns the raw head, errNoRequestLine, or an
// *apacheHeadError for 400/408/414. br must be at least apacheLimitLine+2 big.
func readApacheHead(conn net.Conn, br *bufio.Reader) ([]byte, error) {
	var head []byte
	host := ""
	trimmed := func(b []byte) int { return len(bytes.TrimRight(b, "\r\n")) }
	_ = conn.SetReadDeadline(time.Now().Add(apacheFirstRequestTimeout))
	// Request line (Apache skips empty lines before it).
	for {
		line, err := br.ReadSlice('\n')
		if err == bufio.ErrBufferFull || trimmed(line) > apacheLimitLine {
			return nil, &apacheHeadError{status: 414}
		}
		if err != nil {
			return nil, errNoRequestLine
		}
		if trimmed(line) == 0 {
			continue
		}
		head = append(head, line...)
		break
	}
	if isHTTP09(head) {
		return head, nil // the caller closes
	}
	for n := 0; ; n++ {
		line, err := br.ReadSlice('\n')
		if err == bufio.ErrBufferFull || trimmed(line) > apacheLimitLine {
			return nil, &apacheHeadError{status: 400, host: host, para: "<p>Your browser sent a request that this server could not understand.<br />\nSize of a request header field exceeds server limit.</p>"}
		}
		if err != nil {
			if isTimeout(err) {
				return nil, &apacheHeadError{status: 408, host: host}
			}
			return nil, errNoRequestLine
		}
		head = append(head, line...)
		if trimmed(line) == 0 {
			return head, nil
		}
		if n >= apacheLimitFields {
			return nil, &apacheHeadError{status: 400, host: host, para: "<p>Your browser sent a request that this server could not understand.<br />\nThe number of request header fields exceeds this server's limit.</p>"}
		}
		if k, v, ok := strings.Cut(string(line), ":"); ok && strings.EqualFold(strings.TrimSpace(k), "host") {
			host = strings.TrimSpace(v)
		}
	}
}

// serveApache answers HTTP/1.1 requests on conn the way Apache does, until the
// client closes, a timeout fires, or the keep-alive budget is used up.
func serveApache(conn net.Conn, site *apacheSite) {
	defer lingerClose(conn)
	br := bufio.NewReaderSize(conn, apacheLimitLine+2)
	left := apacheMaxKeepAlive
	for first := true; ; first = false {
		if !first {
			_ = conn.SetReadDeadline(time.Now().Add(apacheKeepAliveTimeout))
			if _, err := br.Peek(1); err != nil {
				return // idle: Apache closes without an answer
			}
		}
		head, err := readApacheHead(conn, br)
		if err != nil {
			var he *apacheHeadError
			if errors.As(err, &he) {
				var req *http.Request
				if he.host != "" {
					req = &http.Request{Host: he.host}
				}
				var para []byte
				if he.para != "" {
					para = []byte(he.para)
				}
				_ = conn.SetWriteDeadline(time.Now().Add(apacheFirstRequestTimeout))
				_ = site.write(conn, site.errorPage(he.status, req, conn, para), false)
			}
			return
		}
		if isHTTP09(head) {
			return // HTTP/0.9 is refused: Apache closes without an answer
		}
		req, err := http.ReadRequest(bufio.NewReader(bytes.NewReader(head)))
		if err != nil {
			// Unparseable (a bad escape, a bad version): 400 and close.
			var hreq *http.Request
			if h := headerValue(head, "Host"); h != "" {
				hreq = &http.Request{Host: h}
			}
			_ = conn.SetWriteDeadline(time.Now().Add(apacheFirstRequestTimeout))
			_ = site.write(conn, site.errorPage(400, hreq, conn, nil), false)
			return
		}
		// The body: "100 Continue" first when the client waits for it.
		chunked := len(req.TransferEncoding) > 0
		if req.ContentLength > 0 || chunked {
			if strings.EqualFold(req.Header.Get("Expect"), "100-continue") && req.ProtoAtLeast(1, 1) {
				_ = conn.SetWriteDeadline(time.Now().Add(apacheFirstRequestTimeout))
				if _, err := io.WriteString(conn, "HTTP/1.1 100 Continue\r\n\r\n"); err != nil {
					return
				}
			}
			_ = conn.SetReadDeadline(time.Now().Add(apacheFirstRequestTimeout))
			if chunked {
				_, _ = io.Copy(io.Discard, io.LimitReader(httputil.NewChunkedReader(br), 1<<20))
			} else if _, err := io.CopyN(io.Discard, br, min(req.ContentLength, 1<<20)); err != nil {
				return
			}
		}
		resp := site.route(req, conn)
		keep := !resp.close && persistent(req) && left > 1 && !chunked
		announce := keep && asksKeepAlive(req)
		left--
		_ = conn.SetWriteDeadline(time.Now().Add(apacheFirstRequestTimeout))
		var werr error
		if announce {
			werr = site.writeKeepAlive(conn, resp, left+1)
		} else {
			werr = site.write(conn, resp, keep)
		}
		if werr != nil || !keep {
			return
		}
	}
}

// lingerClose closes like Apache's lingering close: send FIN first, then read
// and discard what the client still sends (up to 2 s of quiet, 30 s in all),
// so unread request bytes do not turn the close into a reset that could cut
// off the answer.
func lingerClose(conn net.Conn) {
	defer conn.Close()
	cw, ok := conn.(interface{ CloseWrite() error })
	if !ok || cw.CloseWrite() != nil {
		return
	}
	end := time.Now().Add(30 * time.Second)
	buf := make([]byte, 4096)
	for time.Now().Before(end) {
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := conn.Read(buf); err != nil {
			return
		}
	}
}

// isHTTP09 reports an HTTP/0.9 simple request line ("GET /path").
func isHTTP09(line []byte) bool {
	f := bytes.Fields(line)
	return len(f) == 2 && string(f[0]) == "GET"
}

// headerValue returns a header of a raw request head.
func headerValue(head []byte, name string) string {
	for _, line := range strings.Split(string(head), "\n")[1:] {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(k), name) {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// persistent reports whether the connection stays open after this request.
func persistent(req *http.Request) bool {
	if req.ProtoAtLeast(1, 1) {
		return !hasToken(req.Header.Get("Connection"), "close")
	}
	return hasToken(req.Header.Get("Connection"), "keep-alive")
}

// asksKeepAlive reports whether the client sent "Connection: keep-alive";
// Apache announces Keep-Alive only then.
func asksKeepAlive(req *http.Request) bool {
	return hasToken(req.Header.Get("Connection"), "keep-alive")
}

func hasToken(v, tok string) bool {
	for _, t := range strings.Split(v, ",") {
		if strings.EqualFold(strings.TrimSpace(t), tok) {
			return true
		}
	}
	return false
}

// cleanApachePath merges repeated slashes (MergeSlashes On) and resolves dot
// segments; ok is false for a path that climbs above the root (Apache: 400).
func cleanApachePath(p string) (string, bool) {
	var out []string
	for _, seg := range strings.Split(p, "/") {
		switch seg {
		case "", ".":
		case "..":
			if len(out) == 0 {
				return "", false
			}
			out = out[:len(out)-1]
		default:
			out = append(out, seg)
		}
	}
	c := "/" + strings.Join(out, "/")
	if strings.HasSuffix(p, "/") && c != "/" {
		c += "/"
	}
	return c, true
}

// route maps one request to Apache's answer for the default site.
func (s *apacheSite) route(req *http.Request, conn net.Conn) apacheResp {
	if req.ProtoAtLeast(1, 1) && req.Host == "" {
		return s.errorPage(400, req, conn, nil) // HTTP/1.1 requires Host
	}
	head := req.Method == http.MethodHead
	path, ok := cleanApachePath(req.URL.Path)
	if !ok && req.RequestURI != "*" {
		return s.errorPage(400, req, conn, nil)
	}
	if s.acme != nil && strings.HasPrefix(path, "/.well-known/acme-challenge/") {
		return s.acmeResp(req, conn)
	}
	if s.redirect != "" {
		loc := "https://" + s.redirect + req.URL.RequestURI()
		r := s.errorPage(301, req, conn, []byte(`<p>The document has moved <a href="`+html.EscapeString(loc)+`">here</a>.</p>`))
		r.mid = append([][2]string{{"Location", loc}}, r.mid...)
		r.head = head
		return r
	}
	if req.Method == http.MethodOptions && req.RequestURI == "*" {
		return apacheResp{status: 200} // core's answer: no Allow, no Content-Type
	}
	switch {
	case path == "/" || path == "/index.html":
		switch req.Method {
		case http.MethodGet, http.MethodPost, http.MethodHead:
			return s.indexResp(req, head)
		case http.MethodOptions:
			return apacheResp{status: 200, mid: [][2]string{{"Allow", apacheAllow}}, ctype: "text/html"}
		case http.MethodTrace, http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodConnect:
			r := s.errorPage(405, req, conn, []byte("<p>The requested method "+html.EscapeString(req.Method)+" is not allowed for this URL.</p>"))
			r.mid = [][2]string{{"Allow", apacheAllow}}
			return r
		default:
			r := s.errorPage(501, req, conn, []byte("<p>"+html.EscapeString(req.Method)+" not supported for current URL.<br />\n</p>"))
			r.mid = [][2]string{{"Allow", apacheAllow}}
			r.close = true
			return r
		}
	case strings.HasPrefix(path, "/.ht") || path == "/server-status" || path == "/server-info" || path == "/icons/":
		r := s.errorPage(403, req, conn, nil)
		r.head = head
		return r
	default:
		r := s.errorPage(404, req, conn, nil)
		r.head = head
		return r
	}
}

func (s *apacheSite) indexResp(req *http.Request, head bool) apacheResp {
	body, etag := []byte(s.index), s.etag
	r := apacheResp{status: 200, ctype: s.indexType, head: head}
	r.mid = [][2]string{{"Last-Modified", s.lastModified}}
	gz := s.gzip && acceptsGzip(req) && req.Header.Get("Range") == ""
	if gz {
		etag = strings.TrimSuffix(etag, `"`) + `-gzip"`
	}
	if s.notModified(req, etag) {
		r.status, r.noBody = 304, true
		r.mid = append(r.mid, [2]string{"ETag", etag}, [2]string{"Accept-Ranges", "bytes"})
		return r
	}
	if from, to, ok := singleRange(req.Header.Get("Range"), len(body)); ok && (req.Method == http.MethodGet || head) {
		r.status = 206
		r.mid = append(r.mid, [2]string{"ETag", etag}, [2]string{"Accept-Ranges", "bytes"})
		if s.vary != "" {
			r.vary = [][2]string{{"Vary", s.vary}}
		}
		r.vary = append(r.vary, [2]string{"Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, to, len(body))})
		r.body = body[from : to+1]
		return r
	}
	if gz {
		s.gzOnce.Do(func() {
			var b bytes.Buffer
			zw, _ := gzip.NewWriterLevel(&b, gzip.DefaultCompression)
			zw.OS = 3 // Unix, as zlib in mod_deflate writes
			_, _ = zw.Write([]byte(s.index))
			_ = zw.Close()
			s.gzBody = b.Bytes()
		})
		body = s.gzBody
		r.mid = append(r.mid, [2]string{"ETag", etag}, [2]string{"Accept-Ranges", "bytes"},
			[2]string{"Vary", "Accept-Encoding"}, [2]string{"Content-Encoding", "gzip"})
	} else {
		r.mid = append(r.mid, [2]string{"ETag", etag}, [2]string{"Accept-Ranges", "bytes"})
		if s.vary != "" {
			r.vary = [][2]string{{"Vary", s.vary}}
		}
	}
	r.body = body
	return r
}

// notModified applies If-None-Match (weak comparison, "*") and, without it,
// If-Modified-Since against the index.
func (s *apacheSite) notModified(req *http.Request, etag string) bool {
	if inm := req.Header.Get("If-None-Match"); inm != "" {
		for _, t := range strings.Split(inm, ",") {
			t = strings.TrimPrefix(strings.TrimSpace(t), "W/")
			if t == "*" || t == etag {
				return true
			}
		}
		return false
	}
	if ims := req.Header.Get("If-Modified-Since"); ims != "" {
		since, err1 := http.ParseTime(ims)
		lm, err2 := http.ParseTime(s.lastModified)
		return err1 == nil && err2 == nil && !lm.After(since)
	}
	return false
}

// singleRange parses a single "bytes=" range against size. Several ranges or an
// unsatisfiable one are answered with the full body (ok false).
func singleRange(h string, size int) (from, to int, ok bool) {
	spec, found := strings.CutPrefix(strings.TrimSpace(h), "bytes=")
	if !found || strings.Contains(spec, ",") || size == 0 {
		return 0, 0, false
	}
	a, b, found := strings.Cut(strings.TrimSpace(spec), "-")
	if !found {
		return 0, 0, false
	}
	if a == "" { // suffix: the last b bytes
		n, err := strconv.Atoi(b)
		if err != nil || n <= 0 {
			return 0, 0, false
		}
		return max(size-n, 0), size - 1, true
	}
	x, err := strconv.Atoi(a)
	if err != nil || x >= size {
		return 0, 0, false
	}
	from, to = x, size-1
	if b != "" {
		y, err := strconv.Atoi(b)
		if err != nil || y < x {
			return 0, 0, false
		}
		to = min(y, size-1)
	}
	return from, to, true
}

func acceptsGzip(req *http.Request) bool {
	for _, v := range strings.Split(req.Header.Get("Accept-Encoding"), ",") {
		if strings.EqualFold(strings.TrimSpace(strings.SplitN(v, ";", 2)[0]), "gzip") {
			return true
		}
	}
	return false
}

// acmeResp runs the autocert HTTP-01 handler and wraps its answer in Apache's
// header frame.
func (s *apacheSite) acmeResp(req *http.Request, conn net.Conn) apacheResp {
	rec := httptest.NewRecorder()
	s.acme.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		// An unknown token: Apache's own 404 page, not the handler's text.
		r := s.errorPage(http.StatusNotFound, req, conn, nil)
		r.head = req.Method == http.MethodHead
		return r
	}
	ct := rec.Header().Get("Content-Type")
	if ct == "" {
		ct = "text/plain"
	}
	return apacheResp{status: rec.Code, ctype: ct, body: rec.Body.Bytes(), head: req.Method == http.MethodHead}
}

var apacheReasons = map[int]string{
	200: "OK", 206: "Partial Content", 301: "Moved Permanently", 304: "Not Modified", 400: "Bad Request",
	403: "Forbidden", 404: "Not Found", 405: "Method Not Allowed", 408: "Request Timeout",
	414: "Request-URI Too Long", 501: "Not Implemented",
}

// errorPage builds Apache's built-in error document for status.
func (s *apacheSite) errorPage(status int, req *http.Request, conn net.Conn, para []byte) apacheResp {
	reason := apacheReasons[status]
	if para == nil {
		switch status {
		case 400:
			para = []byte("<p>Your browser sent a request that this server could not understand.<br />\n</p>")
		case 408:
			para = []byte("<p>Server timeout waiting for the HTTP request from the client.</p>")
		case 403:
			para = []byte("<p>You don't have permission to access this resource.</p>")
		case 404:
			para = []byte("<p>The requested URL was not found on this server.</p>")
		case 414:
			para = []byte("<p>The requested URL's length exceeds the capacity\nlimit for this server.<br />\n</p>")
		}
	}
	host, port := s.addressFor(req, conn)
	body := fmt.Sprintf("<!DOCTYPE HTML PUBLIC \"-//IETF//DTD HTML 2.0//EN\">\n<html><head>\n<title>%d %s</title>\n</head><body>\n<h1>%s</h1>\n%s\n<hr>\n<address>%s Server at %s Port %d</address>\n</body></html>\n",
		status, reason, reason, para, s.server, html.EscapeString(host), port)
	return apacheResp{status: status, ctype: "text/html; charset=iso-8859-1", body: []byte(body), close: status == 400 || status == 408 || status == 414}
}

// addressFor returns the host and port Apache prints in its signature line
// (UseCanonicalName Off: from the Host header, else ServerName and the local port).
func (s *apacheSite) addressFor(req *http.Request, conn net.Conn) (string, int) {
	port := 0
	if conn != nil {
		if a, ok := conn.LocalAddr().(*net.TCPAddr); ok {
			port = a.Port
		}
	}
	host := s.host
	if host == "" && conn != nil {
		// No ServerName (Ubuntu's default): Apache names the local address.
		if a, ok := conn.LocalAddr().(*net.TCPAddr); ok {
			host = a.IP.String()
		}
	}
	if req != nil && req.Host != "" {
		h, p, err := net.SplitHostPort(req.Host)
		if err != nil {
			h = req.Host
		} else if n, err := strconv.Atoi(p); err == nil {
			port = n
		}
		host = strings.Trim(h, "[]")
	}
	if host == "" {
		host = "localhost"
	}
	return host, port
}

// write emits one response in Apache's header order: Date, Server, the
// response's own headers, Content-Length, Vary, Connection, then Content-Type.
// keep tells whether the connection stays open (no Connection header then, as
// Apache does for a client that did not ask for keep-alive).
func (s *apacheSite) write(w io.Writer, r apacheResp, keep bool) error {
	conn := ""
	if !keep {
		conn = "Connection: close\r\n"
	}
	return s.writeWith(w, r, conn)
}

// writeKeepAlive emits a response that announces keep-alive with left requests.
func (s *apacheSite) writeKeepAlive(w io.Writer, r apacheResp, left int) error {
	return s.writeWith(w, r, fmt.Sprintf("Keep-Alive: timeout=%d, max=%d\r\nConnection: Keep-Alive\r\n", int(apacheKeepAliveTimeout/time.Second), left))
}

func (s *apacheSite) writeWith(w io.Writer, r apacheResp, connHdr string) error {
	var b bytes.Buffer
	reason := apacheReasons[r.status]
	if reason == "" {
		reason = http.StatusText(r.status)
	}
	fmt.Fprintf(&b, "HTTP/1.1 %d %s\r\n", r.status, reason)
	fmt.Fprintf(&b, "Date: %s\r\n", time.Now().UTC().Format(http.TimeFormat))
	fmt.Fprintf(&b, "Server: %s\r\n", s.server)
	for _, h := range r.mid {
		fmt.Fprintf(&b, "%s: %s\r\n", h[0], h[1])
	}
	if !r.noBody {
		fmt.Fprintf(&b, "Content-Length: %d\r\n", len(r.body))
	}
	for _, h := range r.vary {
		fmt.Fprintf(&b, "%s: %s\r\n", h[0], h[1])
	}
	b.WriteString(connHdr)
	if r.ctype != "" && !r.noBody {
		fmt.Fprintf(&b, "Content-Type: %s\r\n", r.ctype)
	}
	b.WriteString("\r\n")
	if !r.head && !r.noBody {
		b.Write(r.body)
	}
	_, err := w.Write(b.Bytes())
	return err
}

// readHTTPHead reads (bounded, with a short deadline) the rest of a plain HTTP
// request whose first bytes are in prefix, so the answer is written after the
// request like a real server does, and returns the Host header if any.
func readHTTPHead(conn net.Conn, prefix []byte) string {
	buf := append([]byte(nil), prefix...)
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	tmp := make([]byte, 2048)
	for !bytes.Contains(buf, []byte("\r\n\r\n")) && !bytes.Contains(buf, []byte("\n\n")) && len(buf) < 16<<10 {
		n, err := conn.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if err != nil {
			break
		}
	}
	for _, line := range strings.Split(string(buf), "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "host") {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// servePlainHTTPOnTLS answers a plain HTTP request sent to a TLS port the way
// Apache's mod_ssl does: 400 with its "speaking plain HTTP" reason, then close.
func (s *apacheSite) servePlainHTTPOnTLS(conn net.Conn, prefix []byte) {
	defer conn.Close()
	host := readHTTPHead(conn, prefix)
	var req *http.Request
	if host != "" {
		req = &http.Request{Host: host}
	}
	r := s.errorPage(400, req, conn, []byte("<p>Your browser sent a request that this server could not understand.<br />\n"+
		"Reason: You're speaking plain HTTP to an SSL-enabled server port.<br />\n"+
		" Instead use the HTTPS scheme to access this URL, please.<br />\n</p>"))
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_ = s.write(conn, r, false)
}

// ServeGoPlainHTTPOnTLS answers a plain HTTP request on a TLS port the way Go's
// net/http server does (Grafana, Prometheus and the Docker registry are Go
// programs), then closes.
func ServeGoPlainHTTPOnTLS(conn net.Conn, prefix []byte) {
	defer conn.Close()
	_ = readHTTPHead(conn, prefix)
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(conn, "HTTP/1.0 400 Bad Request\r\n\r\nClient sent an HTTP request to an HTTPS server.\n")
}

// looksLikeHTTP reports whether the first bytes of a connection are a plain HTTP
// request line (the same test net/http uses on a TLS port).
func looksLikeHTTP(b []byte) bool {
	if len(b) < 5 {
		return false
	}
	switch string(b[:5]) {
	case "GET /", "HEAD ", "POST ", "PUT /", "OPTIO", "DELET", "CONNE", "PATCH", "TRACE":
		return true
	}
	return false
}

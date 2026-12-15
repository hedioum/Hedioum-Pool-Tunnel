package mimic

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"
)

// An Apache-shaped HTTP/1.1 responder for the web decoys (TLS web personas and
// the plaintext :80 port). It follows what a stock Ubuntu Apache 2.4 does with
// the default site: 200 for the index, Apache's own 404/403/405/501/400 pages for
// everything else, HEAD without a body, OPTIONS with Allow, keep-alive with
// "Keep-Alive: timeout=5, max=N", a 20 s wait for the first request and 5 s
// between requests, and the "plain HTTP to an SSL-enabled port" 400. The header
// order and the error pages follow Apache 2.4; they were written from Apache's
// source and documentation, not byte-compared with a live capture.

const (
	apacheFirstRequestTimeout = 20 * time.Second // mod_reqtimeout header=20
	apacheKeepAliveTimeout    = 5 * time.Second  // KeepAliveTimeout 5
	apacheMaxKeepAlive        = 100              // MaxKeepAliveRequests 100
	apacheMaxHeaderBytes      = 16 << 10
	apacheAllow               = "GET,POST,OPTIONS,HEAD"
)

// apacheSite describes one Apache virtual host as the decoy serves it.
type apacheSite struct {
	server       string // Server header (ServerTokens OS)
	host         string // ServerName, used when the request has no Host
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
	ctype  string
	body   []byte
	head   bool // HEAD: send the headers of body, without it
	close  bool // force Connection: close
}

// serveApache answers HTTP/1.1 requests on conn the way Apache does, until the
// client closes, a timeout fires, or the keep-alive budget is used up.
func serveApache(conn net.Conn, site *apacheSite) {
	defer conn.Close()
	// The limit bounds each request head (reset per request), like Apache's
	// LimitRequestFieldSize/LimitRequestFields do.
	lr := &io.LimitedReader{R: conn, N: apacheMaxHeaderBytes}
	br := bufio.NewReaderSize(lr, 4096)
	left := apacheMaxKeepAlive
	for first := true; ; first = false {
		wait := apacheKeepAliveTimeout
		if first {
			wait = apacheFirstRequestTimeout
		}
		lr.N = apacheMaxHeaderBytes
		_ = conn.SetReadDeadline(time.Now().Add(wait))
		if _, err := br.Peek(1); err != nil {
			return // idle: Apache closes without an answer
		}
		_ = conn.SetReadDeadline(time.Now().Add(apacheFirstRequestTimeout))
		req, err := http.ReadRequest(br)
		if err != nil {
			// A partial request that stalls gets mod_reqtimeout's 408; anything
			// unparseable gets 400. Both close the connection.
			status := 400
			if isTimeout(err) {
				status = 408
			}
			_ = conn.SetWriteDeadline(time.Now().Add(apacheFirstRequestTimeout))
			_ = site.write(conn, site.errorPage(status, nil, conn, nil), 0)
			return
		}
		lr.N = 1 << 20
		if req.Body != nil {
			_, _ = io.Copy(io.Discard, req.Body)
			_ = req.Body.Close()
		}
		resp := site.route(req, conn)
		keep := !resp.close && wantsKeepAlive(req) && left > 1
		kaLeft := 0
		if keep {
			kaLeft = left
			left--
		}
		_ = conn.SetWriteDeadline(time.Now().Add(apacheFirstRequestTimeout))
		if err := site.write(conn, resp, kaLeft); err != nil || !keep {
			return
		}
	}
}

func wantsKeepAlive(req *http.Request) bool {
	c := strings.ToLower(req.Header.Get("Connection"))
	if req.ProtoAtLeast(1, 1) {
		return !strings.Contains(c, "close")
	}
	return strings.Contains(c, "keep-alive")
}

// route maps one request to Apache's answer for the default site.
func (s *apacheSite) route(req *http.Request, conn net.Conn) apacheResp {
	if req.ProtoAtLeast(1, 1) && req.Host == "" {
		return s.errorPage(400, req, conn, nil) // HTTP/1.1 requires Host
	}
	head := req.Method == http.MethodHead
	path := req.URL.Path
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
	if req.Method == http.MethodOptions && (path == "*" || req.RequestURI == "*") {
		return apacheResp{status: 200, mid: [][2]string{{"Allow", apacheAllow}}, ctype: "text/html"}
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
			return s.errorPage(501, req, conn, []byte("<p>"+html.EscapeString(req.Method)+" not supported for current URL.<br />\n</p>"))
		}
	case strings.HasPrefix(path, "/.ht") || path == "/server-status" || path == "/server-info":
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
	if s.gzip && acceptsGzip(req) {
		s.gzOnce.Do(func() {
			var b bytes.Buffer
			zw, _ := gzip.NewWriterLevel(&b, gzip.DefaultCompression)
			_, _ = zw.Write([]byte(s.index))
			_ = zw.Close()
			s.gzBody = b.Bytes()
		})
		body = s.gzBody
		etag = strings.TrimSuffix(etag, `"`) + `-gzip"`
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
	200: "OK", 301: "Moved Permanently", 400: "Bad Request", 403: "Forbidden",
	404: "Not Found", 405: "Method Not Allowed", 408: "Request Timeout", 501: "Not Implemented",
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
		}
	}
	host, port := s.addressFor(req, conn)
	body := fmt.Sprintf("<!DOCTYPE HTML PUBLIC \"-//IETF//DTD HTML 2.0//EN\">\n<html><head>\n<title>%d %s</title>\n</head><body>\n<h1>%s</h1>\n%s\n<hr>\n<address>%s Server at %s Port %d</address>\n</body></html>\n",
		status, reason, reason, para, s.server, html.EscapeString(host), port)
	return apacheResp{status: status, ctype: "text/html; charset=iso-8859-1", body: []byte(body), close: status == 400 || status == 408}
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
// response's own headers, Content-Length, Vary, Keep-Alive/Connection, then
// Content-Type. keepLeft > 0 announces keep-alive with that many requests left.
func (s *apacheSite) write(w io.Writer, r apacheResp, keepLeft int) error {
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
	fmt.Fprintf(&b, "Content-Length: %d\r\n", len(r.body))
	for _, h := range r.vary {
		fmt.Fprintf(&b, "%s: %s\r\n", h[0], h[1])
	}
	if keepLeft > 0 {
		fmt.Fprintf(&b, "Keep-Alive: timeout=%d, max=%d\r\nConnection: Keep-Alive\r\n", int(apacheKeepAliveTimeout/time.Second), keepLeft)
	} else {
		b.WriteString("Connection: close\r\n")
	}
	fmt.Fprintf(&b, "Content-Type: %s\r\n\r\n", r.ctype)
	if !r.head {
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
	for !bytes.Contains(buf, []byte("\r\n\r\n")) && !bytes.Contains(buf, []byte("\n\n")) && len(buf) < apacheMaxHeaderBytes {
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
	_ = s.write(conn, r, 0)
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

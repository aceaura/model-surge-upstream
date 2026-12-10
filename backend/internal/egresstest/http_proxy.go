package egresstest

import (
	"bufio"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// HTTPProxyOptions configures a recording HTTP proxy. Setting either credential
// enables Proxy Basic authentication; normally both Username and Password are
// supplied together.
type HTTPProxyOptions struct {
	Username string
	Password string
}

// HTTPProxy is a loopback-only recording proxy supporting ordinary HTTP
// forwarding and CONNECT tunnels. All observation methods are safe for
// concurrent use.
type HTTPProxy struct {
	options HTTPProxyOptions
	addr    string

	listener  net.Listener
	server    *http.Server
	transport *http.Transport
	log       proxyLog
	tunnels   connTracker

	closeOnce sync.Once
	closeErr  error
}

// StartHTTPProxy starts a loopback recording HTTP proxy. Call Close when it is
// no longer needed.
func StartHTTPProxy(options HTTPProxyOptions) (*HTTPProxy, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("egresstest: listen HTTP proxy: %w", err)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	p := &HTTPProxy{
		options:   options,
		addr:      listener.Addr().String(),
		listener:  listener,
		transport: transport,
	}
	p.server = &http.Server{
		Handler:           http.HandlerFunc(p.serveHTTP),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() { _ = p.server.Serve(listener) }()
	return p, nil
}

// NewHTTPProxy starts a recording HTTP proxy and registers Close with t.
func NewHTTPProxy(t testing.TB, options HTTPProxyOptions) *HTTPProxy {
	t.Helper()
	p, err := StartHTTPProxy(options)
	if err != nil {
		t.Fatalf("start HTTP proxy: %v", err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

// Addr returns the proxy's 127.0.0.1:port listener address.
func (p *HTTPProxy) Addr() string { return p.addr }

// URL returns an http:// proxy URL, including configured credentials.
func (p *HTTPProxy) URL() string { return p.ProxyURL().String() }

// ProxyURL returns a fresh proxy URL suitable for http.Transport.Proxy.
func (p *HTTPProxy) ProxyURL() *url.URL {
	u := &url.URL{Scheme: "http", Host: p.addr}
	if p.options.Username != "" || p.options.Password != "" {
		u.User = url.UserPassword(p.options.Username, p.options.Password)
	}
	return u
}

// Count returns the number of authenticated requests accepted by the proxy.
func (p *HTTPProxy) Count() int { return p.log.count() }

// ConnectCount returns the number of accepted CONNECT requests.
func (p *HTTPProxy) ConnectCount() int { return p.log.countKind(RecordConnect) }

// ForwardCount returns the number of accepted ordinary forwarding requests.
func (p *HTTPProxy) ForwardCount() int { return p.log.countKind(RecordForward) }

// TargetCount returns how many accepted requests used target.
func (p *HTTPProxy) TargetCount(target string) int { return p.log.targetCount(target) }

// Targets returns accepted request targets in arrival order, including
// duplicates. The returned slice is independent of the proxy's internal state.
func (p *HTTPProxy) Targets() []string { return p.log.targets() }

// Records returns a snapshot of accepted requests in arrival order.
func (p *HTTPProxy) Records() []ProxyRecord { return p.log.recordsSnapshot() }

// Close stops accepting connections, closes active tunnels and idle upstream
// connections. It is safe to call more than once.
func (p *HTTPProxy) Close() error {
	p.closeOnce.Do(func() {
		p.closeErr = p.server.Close()
		p.tunnels.closeAll()
		p.transport.CloseIdleConnections()
	})
	return p.closeErr
}

func (p *HTTPProxy) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if !p.authenticated(r.Header.Get("Proxy-Authorization")) {
		w.Header().Set("Proxy-Authenticate", `Basic realm="egresstest"`)
		http.Error(w, "proxy authentication required", http.StatusProxyAuthRequired)
		return
	}
	if r.Method == http.MethodConnect {
		p.serveConnect(w, r)
		return
	}
	p.serveForward(w, r)
}

func (p *HTTPProxy) authenticated(header string) bool {
	if p.options.Username == "" && p.options.Password == "" {
		return true
	}
	username, password, ok := parseBasicAuth(header)
	if !ok {
		return false
	}
	usernameOK := subtle.ConstantTimeCompare([]byte(username), []byte(p.options.Username)) == 1
	passwordOK := subtle.ConstantTimeCompare([]byte(password), []byte(p.options.Password)) == 1
	return usernameOK && passwordOK
}

func parseBasicAuth(header string) (username, password string, ok bool) {
	scheme, encoded, found := strings.Cut(header, " ")
	if !found || !strings.EqualFold(scheme, "Basic") {
		return "", "", false
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", "", false
	}
	username, password, found = strings.Cut(string(decoded), ":")
	return username, password, found
}

func (p *HTTPProxy) serveForward(w http.ResponseWriter, r *http.Request) {
	if r.URL == nil || !r.URL.IsAbs() || r.URL.Host == "" {
		http.Error(w, "proxy request requires an absolute URL", http.StatusBadRequest)
		return
	}
	p.log.add(RecordForward, r.URL.Host)

	out := r.Clone(r.Context())
	out.RequestURI = ""
	out.Header = r.Header.Clone()
	out.Header.Del("Proxy-Authorization")
	removeHopHeaders(out.Header)

	resp, err := p.transport.RoundTrip(out)
	if err != nil {
		http.Error(w, "upstream request failed", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for key, values := range resp.Header {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	removeHopHeaders(w.Header())
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(flushWriter{writer: w}, resp.Body)
}

func (p *HTTPProxy) serveConnect(w http.ResponseWriter, r *http.Request) {
	target := r.Host
	if target == "" && r.URL != nil {
		target = r.URL.Host
	}
	if _, _, err := net.SplitHostPort(target); err != nil {
		http.Error(w, "CONNECT target must be host:port", http.StatusBadRequest)
		return
	}
	p.log.add(RecordConnect, target)

	upstream, err := net.DialTimeout("tcp", target, 10*time.Second)
	if err != nil {
		http.Error(w, "CONNECT dial failed", http.StatusBadGateway)
		return
	}
	if !p.tunnels.add(upstream) {
		return
	}
	defer p.tunnels.remove(upstream)

	hijacker, ok := w.(http.Hijacker)
	if !ok {
		_ = upstream.Close()
		http.Error(w, "CONNECT unsupported", http.StatusInternalServerError)
		return
	}
	client, rw, err := hijacker.Hijack()
	if err != nil {
		_ = upstream.Close()
		return
	}
	if !p.tunnels.add(client) {
		_ = upstream.Close()
		return
	}
	defer p.tunnels.remove(client)
	defer client.Close()
	defer upstream.Close()

	if err := writeConnectResponse(rw); err != nil {
		return
	}
	relayTunnel(client, upstream)
}

func writeConnectResponse(rw *bufio.ReadWriter) error {
	if _, err := rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return err
	}
	return rw.Flush()
}

func removeHopHeaders(header http.Header) {
	for _, key := range header.Values("Connection") {
		for _, name := range strings.Split(key, ",") {
			header.Del(strings.TrimSpace(name))
		}
	}
	for _, key := range []string{
		"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate",
		"Proxy-Authorization", "TE", "Trailer", "Transfer-Encoding", "Upgrade",
	} {
		header.Del(key)
	}
}

type flushWriter struct {
	writer http.ResponseWriter
}

func (w flushWriter) Write(data []byte) (int, error) {
	n, err := w.writer.Write(data)
	if flusher, ok := w.writer.(http.Flusher); ok {
		flusher.Flush()
	}
	return n, err
}

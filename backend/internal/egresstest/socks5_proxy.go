package egresstest

import (
	"crypto/subtle"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"
)

// SOCKS5ProxyOptions configures a recording SOCKS5 proxy. Setting either
// credential enables RFC 1929 username/password authentication.
type SOCKS5ProxyOptions struct {
	Username string
	Password string
}

// SOCKS5Proxy is a loopback-only recording SOCKS5 CONNECT proxy. All
// observation methods are safe for concurrent use.
type SOCKS5Proxy struct {
	options SOCKS5ProxyOptions
	addr    string

	listener net.Listener
	log      proxyLog
	conns    connTracker

	acceptDone chan struct{}
	handlers   sync.WaitGroup
	closeOnce  sync.Once
}

// StartSOCKS5Proxy starts a loopback recording SOCKS5 proxy. Call Close when it
// is no longer needed.
func StartSOCKS5Proxy(options SOCKS5ProxyOptions) (*SOCKS5Proxy, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("egresstest: listen SOCKS5 proxy: %w", err)
	}
	p := &SOCKS5Proxy{
		options:    options,
		addr:       listener.Addr().String(),
		listener:   listener,
		acceptDone: make(chan struct{}),
	}
	go p.accept()
	return p, nil
}

// NewSOCKS5Proxy starts a recording SOCKS5 proxy and registers Close with t.
func NewSOCKS5Proxy(t testing.TB, options SOCKS5ProxyOptions) *SOCKS5Proxy {
	t.Helper()
	p, err := StartSOCKS5Proxy(options)
	if err != nil {
		t.Fatalf("start SOCKS5 proxy: %v", err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

// Addr returns the proxy's 127.0.0.1:port listener address.
func (p *SOCKS5Proxy) Addr() string { return p.addr }

// URL returns a socks5:// proxy URL, including configured credentials.
func (p *SOCKS5Proxy) URL() string { return p.ProxyURL().String() }

// ProxyURL returns a fresh proxy URL suitable for http.Transport.Proxy.
func (p *SOCKS5Proxy) ProxyURL() *url.URL {
	u := &url.URL{Scheme: "socks5", Host: p.addr}
	if p.options.Username != "" || p.options.Password != "" {
		u.User = url.UserPassword(p.options.Username, p.options.Password)
	}
	return u
}

// Count returns the number of authenticated CONNECT requests accepted by the
// proxy.
func (p *SOCKS5Proxy) Count() int { return p.log.count() }

// ConnectCount returns the number of accepted CONNECT requests. It equals
// Count and is provided for symmetry with HTTPProxy.
func (p *SOCKS5Proxy) ConnectCount() int { return p.log.count() }

// TargetCount returns how many accepted CONNECT requests used target.
func (p *SOCKS5Proxy) TargetCount(target string) int { return p.log.targetCount(target) }

// Targets returns accepted CONNECT targets in arrival order, including
// duplicates. The returned slice is independent of the proxy's internal state.
func (p *SOCKS5Proxy) Targets() []string { return p.log.targets() }

// Records returns a snapshot of accepted CONNECT requests in arrival order.
func (p *SOCKS5Proxy) Records() []ProxyRecord { return p.log.recordsSnapshot() }

// Close stops accepting connections and closes all handshakes and active
// tunnels. It is safe to call more than once.
func (p *SOCKS5Proxy) Close() error {
	p.closeOnce.Do(func() {
		_ = p.listener.Close()
		<-p.acceptDone
		p.conns.closeAll()
		p.handlers.Wait()
	})
	return nil
}

func (p *SOCKS5Proxy) accept() {
	defer close(p.acceptDone)
	for {
		conn, err := p.listener.Accept()
		if err != nil {
			return
		}
		p.handlers.Add(1)
		go func() {
			defer p.handlers.Done()
			p.serve(conn)
		}()
	}
}

func (p *SOCKS5Proxy) serve(client net.Conn) {
	if !p.conns.add(client) {
		return
	}
	defer p.conns.remove(client)
	defer client.Close()

	if !p.negotiate(client) {
		return
	}
	target, ok := readConnectRequest(client)
	if !ok {
		return
	}
	p.log.add(RecordConnect, target)

	upstream, err := net.DialTimeout("tcp", target, 10*time.Second)
	if err != nil {
		_ = writeSOCKS5Reply(client, 0x05)
		return
	}
	if !p.conns.add(upstream) {
		return
	}
	defer p.conns.remove(upstream)
	defer upstream.Close()

	if err := writeSOCKS5Reply(client, 0x00); err != nil {
		return
	}
	relayTunnel(client, upstream)
}

func (p *SOCKS5Proxy) negotiate(conn net.Conn) bool {
	var header [2]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil || header[0] != 0x05 {
		return false
	}
	if header[1] == 0 {
		return false
	}
	methods := make([]byte, int(header[1]))
	if _, err := io.ReadFull(conn, methods); err != nil {
		return false
	}
	required := byte(0x00)
	if p.options.Username != "" || p.options.Password != "" {
		required = 0x02
	}
	found := false
	for _, method := range methods {
		if method == required {
			found = true
			break
		}
	}
	if !found {
		_, _ = conn.Write([]byte{0x05, 0xff})
		return false
	}
	if _, err := conn.Write([]byte{0x05, required}); err != nil {
		return false
	}
	if required == 0x00 {
		return true
	}
	return p.authenticate(conn)
}

func (p *SOCKS5Proxy) authenticate(conn net.Conn) bool {
	var version [1]byte
	if _, err := io.ReadFull(conn, version[:]); err != nil || version[0] != 0x01 {
		return false
	}
	username, ok := readLengthPrefixed(conn)
	if !ok {
		return false
	}
	password, ok := readLengthPrefixed(conn)
	if !ok {
		return false
	}
	usernameOK := subtle.ConstantTimeCompare(username, []byte(p.options.Username)) == 1
	passwordOK := subtle.ConstantTimeCompare(password, []byte(p.options.Password)) == 1
	if !usernameOK || !passwordOK {
		_, _ = conn.Write([]byte{0x01, 0x01})
		return false
	}
	_, err := conn.Write([]byte{0x01, 0x00})
	return err == nil
}

func readLengthPrefixed(r io.Reader) ([]byte, bool) {
	var length [1]byte
	if _, err := io.ReadFull(r, length[:]); err != nil || length[0] == 0 {
		return nil, false
	}
	value := make([]byte, int(length[0]))
	_, err := io.ReadFull(r, value)
	return value, err == nil
}

func readConnectRequest(conn net.Conn) (string, bool) {
	var header [4]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil || header[0] != 0x05 || header[2] != 0x00 {
		return "", false
	}
	if header[1] != 0x01 {
		_ = writeSOCKS5Reply(conn, 0x07)
		return "", false
	}
	var host string
	switch header[3] {
	case 0x01:
		var address [net.IPv4len]byte
		if _, err := io.ReadFull(conn, address[:]); err != nil {
			return "", false
		}
		host = net.IP(address[:]).String()
	case 0x03:
		domain, ok := readLengthPrefixed(conn)
		if !ok {
			return "", false
		}
		host = string(domain)
	case 0x04:
		var address [net.IPv6len]byte
		if _, err := io.ReadFull(conn, address[:]); err != nil {
			return "", false
		}
		host = net.IP(address[:]).String()
	default:
		_ = writeSOCKS5Reply(conn, 0x08)
		return "", false
	}
	var rawPort [2]byte
	if _, err := io.ReadFull(conn, rawPort[:]); err != nil {
		return "", false
	}
	port := binary.BigEndian.Uint16(rawPort[:])
	return net.JoinHostPort(host, strconv.Itoa(int(port))), true
}

func writeSOCKS5Reply(w io.Writer, reply byte) error {
	_, err := w.Write([]byte{0x05, reply, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00})
	return err
}

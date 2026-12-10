// Package egresstest provides local recording proxies and upstream servers for
// verifying account-specific egress routing in tests.
package egresstest

import (
	"io"
	"net"
	"sync"
)

const (
	// RecordConnect identifies a CONNECT tunnel through either proxy type.
	RecordConnect = "connect"
	// RecordForward identifies an ordinary, non-CONNECT HTTP proxy request.
	RecordForward = "forward"
)

// ProxyRecord describes one authenticated request accepted by a recording
// proxy. Target is a host:port for CONNECT requests and the upstream URL host
// for ordinary HTTP forwarding.
type ProxyRecord struct {
	Kind   string
	Target string
}

type proxyLog struct {
	mu      sync.RWMutex
	records []ProxyRecord
}

func (l *proxyLog) add(kind, target string) {
	l.mu.Lock()
	l.records = append(l.records, ProxyRecord{Kind: kind, Target: target})
	l.mu.Unlock()
}

func (l *proxyLog) count() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return len(l.records)
}

func (l *proxyLog) countKind(kind string) int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	n := 0
	for _, record := range l.records {
		if record.Kind == kind {
			n++
		}
	}
	return n
}

func (l *proxyLog) targetCount(target string) int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	n := 0
	for _, record := range l.records {
		if record.Target == target {
			n++
		}
	}
	return n
}

func (l *proxyLog) recordsSnapshot() []ProxyRecord {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return append([]ProxyRecord(nil), l.records...)
}

func (l *proxyLog) targets() []string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	targets := make([]string, len(l.records))
	for i, record := range l.records {
		targets[i] = record.Target
	}
	return targets
}

// connTracker makes Close terminate established tunnels as well as listeners.
// A connection is registered before any blocking handshake or relay operation.
type connTracker struct {
	mu     sync.Mutex
	closed bool
	conns  map[net.Conn]struct{}
}

func (t *connTracker) add(conn net.Conn) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		_ = conn.Close()
		return false
	}
	if t.conns == nil {
		t.conns = make(map[net.Conn]struct{})
	}
	t.conns[conn] = struct{}{}
	return true
}

func (t *connTracker) remove(conn net.Conn) {
	t.mu.Lock()
	delete(t.conns, conn)
	t.mu.Unlock()
}

func (t *connTracker) closeAll() {
	t.mu.Lock()
	t.closed = true
	conns := make([]net.Conn, 0, len(t.conns))
	for conn := range t.conns {
		conns = append(conns, conn)
	}
	t.mu.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
	}
}

// relayTunnel closes both endpoints when either copy finishes. This unblocks
// the peer copy and makes proxy Close deterministic even for active tunnels.
func relayTunnel(a, b net.Conn) {
	var once sync.Once
	closeBoth := func() {
		_ = a.Close()
		_ = b.Close()
	}
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(a, b)
		once.Do(closeBoth)
		close(done)
	}()
	_, _ = io.Copy(b, a)
	once.Do(closeBoth)
	<-done
}

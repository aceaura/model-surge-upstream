package egresstest

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// UpstreamOptions configures an Upstream. StatusCodes are consumed in request
// order and the final entry repeats. An empty sequence always returns 200.
// SSEData switches the response to text/event-stream and emits each string as
// one flushed SSE data event instead of writing Body.
type UpstreamOptions struct {
	StatusCodes []int
	Headers     http.Header
	Body        string
	SSEData     []string
}

// RecordedRequest is a deep-copied snapshot of one request received by an
// Upstream. RemoteAddr identifies the immediate TCP peer, allowing tests to
// distinguish a proxy connection from a direct client connection.
type RecordedRequest struct {
	Method     string
	Host       string
	RequestURI string
	RemoteAddr string
	Header     http.Header
	Body       []byte
}

// Upstream is an httptest-backed recording HTTP server with deterministic
// status sequences and SSE responses.
type Upstream struct {
	server *httptest.Server
	body   string
	sse    []string
	header http.Header

	mu       sync.Mutex
	statuses []int
	next     int
	requests []RecordedRequest

	closeOnce sync.Once
}

// NewUpstream starts a recording upstream and registers Close with t. Every
// configured status code must be a valid three-digit HTTP status.
func NewUpstream(t testing.TB, options UpstreamOptions) *Upstream {
	t.Helper()
	for _, status := range options.StatusCodes {
		if status < 100 || status > 999 {
			t.Fatalf("invalid upstream status code %d", status)
		}
	}
	u := &Upstream{
		body:     options.Body,
		header:   options.Headers.Clone(),
		statuses: append([]int(nil), options.StatusCodes...),
	}
	if options.SSEData != nil {
		u.sse = append([]string{}, options.SSEData...)
	}
	u.server = httptest.NewServer(http.HandlerFunc(u.serveHTTP))
	t.Cleanup(u.Close)
	return u
}

// URL returns the upstream base URL.
func (u *Upstream) URL() string { return u.server.URL }

// Addr returns the upstream listener's host:port.
func (u *Upstream) Addr() string { return u.server.Listener.Addr().String() }

// Count returns the number of fully recorded requests.
func (u *Upstream) Count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.requests)
}

// Requests returns a deep-copied request snapshot in arrival order.
func (u *Upstream) Requests() []RecordedRequest {
	u.mu.Lock()
	defer u.mu.Unlock()
	requests := make([]RecordedRequest, len(u.requests))
	for i, request := range u.requests {
		requests[i] = cloneRecordedRequest(request)
	}
	return requests
}

// LastRequest returns the most recent request, or false when none arrived.
func (u *Upstream) LastRequest() (RecordedRequest, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.requests) == 0 {
		return RecordedRequest{}, false
	}
	return cloneRecordedRequest(u.requests[len(u.requests)-1]), true
}

// Close shuts down the upstream. It is safe to call more than once.
func (u *Upstream) Close() {
	u.closeOnce.Do(u.server.Close)
}

func (u *Upstream) serveHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "read request body", http.StatusBadRequest)
		return
	}

	u.mu.Lock()
	u.requests = append(u.requests, RecordedRequest{
		Method:     r.Method,
		Host:       r.Host,
		RequestURI: r.URL.RequestURI(),
		RemoteAddr: r.RemoteAddr,
		Header:     r.Header.Clone(),
		Body:       append([]byte(nil), body...),
	})
	status := http.StatusOK
	if len(u.statuses) > 0 {
		index := u.next
		if index >= len(u.statuses) {
			index = len(u.statuses) - 1
		} else {
			u.next++
		}
		status = u.statuses[index]
	}
	u.mu.Unlock()

	for key, values := range u.header {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	if u.sse != nil {
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", "text/event-stream")
		}
		w.WriteHeader(status)
		flusher, _ := w.(http.Flusher)
		for _, data := range u.sse {
			for _, line := range strings.Split(data, "\n") {
				_, _ = fmt.Fprintf(w, "data: %s\n", line)
			}
			_, _ = io.WriteString(w, "\n")
			if flusher != nil {
				flusher.Flush()
			}
		}
		return
	}
	if w.Header().Get("Content-Type") == "" && u.body != "" {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(status)
	_, _ = io.WriteString(w, u.body)
}

func cloneRecordedRequest(request RecordedRequest) RecordedRequest {
	request.Header = request.Header.Clone()
	request.Body = append([]byte(nil), request.Body...)
	return request
}

package egress

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"strings"
	"time"
)

type Kind string

const KindFixed Kind = "fixed"

type ProfileStatus string

const (
	StatusReady      ProfileStatus = "ready"
	StatusUntested   ProfileStatus = "untested"
	StatusTestFailed ProfileStatus = "test_failed"
)

type Profile struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	Kind      Kind        `json:"kind"`
	Scheme    string      `json:"scheme"`
	Host      string      `json:"host"`
	Port      int         `json:"port"`
	Username  string      `json:"username,omitempty"`
	Password  string      `json:"-"`
	LastTest  *TestResult `json:"last_test,omitempty"`
	CreatedAt time.Time   `json:"created_at"`
	UpdatedAt time.Time   `json:"updated_at"`
}

type TestResult struct {
	At        time.Time `json:"at"`
	OK        bool      `json:"ok"`
	LatencyMS int       `json:"latency_ms"`
	Error     string    `json:"error,omitempty"`
}

type ProfileView struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Kind         Kind          `json:"kind"`
	Scheme       string        `json:"scheme"`
	Host         string        `json:"host"`
	Port         int           `json:"port"`
	Username     string        `json:"username,omitempty"`
	HasPassword  bool          `json:"has_password"`
	Summary      string        `json:"summary"`
	Status       ProfileStatus `json:"status"`
	AccountCount int           `json:"account_count"`
	LastTest     *TestResult   `json:"last_test,omitempty"`
	CreatedAt    time.Time     `json:"created_at"`
	UpdatedAt    time.Time     `json:"updated_at"`
}

func (p Profile) Summary() string {
	host := strings.TrimPrefix(strings.TrimSuffix(p.Host, "]"), "[")
	return fmt.Sprintf("%s %s", p.Scheme, net.JoinHostPort(host, fmt.Sprint(p.Port)))
}

func (p Profile) Status() ProfileStatus {
	if p.LastTest == nil {
		return StatusUntested
	}
	if !p.LastTest.OK {
		return StatusTestFailed
	}
	return StatusReady
}

func newID(prefix string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("generate egress id: %v", err))
	}
	return prefix + hex.EncodeToString(b[:])
}

package egress

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
)

type Kind string

const (
	KindFixed        Kind = "fixed"
	KindSubscription Kind = "subscription"
)

type ProfileStatus string

const (
	StatusReady               ProfileStatus = "ready"
	StatusUntested            ProfileStatus = "untested"
	StatusTestFailed          ProfileStatus = "test_failed"
	StatusCoreUnavailable     ProfileStatus = "core_unavailable"
	StatusNodeMissing         ProfileStatus = "node_missing"
	StatusSubscriptionMissing ProfileStatus = "subscription_missing"
)

const (
	CoreDisabled = "disabled"
	CoreStarting = "starting"
	CoreReady    = "ready"
	CoreError    = "error"
)

type Profile struct {
	ID               string      `json:"id"`
	Name             string      `json:"name"`
	Kind             Kind        `json:"kind"`
	Scheme           string      `json:"scheme,omitempty"`
	Host             string      `json:"host,omitempty"`
	Port             int         `json:"port,omitempty"`
	Username         string      `json:"username,omitempty"`
	Password         string      `json:"-"`
	SubscriptionID   string      `json:"subscription_id,omitempty"`
	SubscriptionName string      `json:"-"`
	NodeName         string      `json:"node_name,omitempty"`
	ListenPort       int         `json:"listen_port,omitempty"`
	LastTest         *TestResult `json:"last_test,omitempty"`
	CreatedAt        time.Time   `json:"created_at"`
	UpdatedAt        time.Time   `json:"updated_at"`
}

type Subscription struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	URL             string     `json:"-"`
	AutoUpdate      bool       `json:"auto_update"`
	IntervalMinutes int        `json:"interval_minutes"`
	NodeCount       int        `json:"node_count"`
	UpdatedOKAt     *time.Time `json:"updated_ok_at,omitempty"`
	LastError       string     `json:"last_error,omitempty"`
	LastErrorAt     *time.Time `json:"last_error_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

type TestResult struct {
	At        time.Time `json:"at"`
	OK        bool      `json:"ok"`
	LatencyMS int       `json:"latency_ms"`
	Error     string    `json:"error,omitempty"`
}

type ProfileView struct {
	ID               string        `json:"id"`
	Name             string        `json:"name"`
	Kind             Kind          `json:"kind"`
	Scheme           string        `json:"scheme,omitempty"`
	Host             string        `json:"host,omitempty"`
	Port             int           `json:"port,omitempty"`
	Username         string        `json:"username,omitempty"`
	HasPassword      bool          `json:"has_password"`
	SubscriptionID   string        `json:"subscription_id,omitempty"`
	SubscriptionName string        `json:"subscription_name,omitempty"`
	NodeName         string        `json:"node_name,omitempty"`
	NodeType         string        `json:"node_type,omitempty"`
	Summary          string        `json:"summary"`
	Status           ProfileStatus `json:"status"`
	AccountCount     int           `json:"account_count"`
	LastTest         *TestResult   `json:"last_test,omitempty"`
	CreatedAt        time.Time     `json:"created_at"`
	UpdatedAt        time.Time     `json:"updated_at"`
}

type SubscriptionView struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	HasURL          bool       `json:"has_url"`
	URLHost         string     `json:"url_host"`
	AutoUpdate      bool       `json:"auto_update"`
	IntervalMinutes int        `json:"interval_minutes"`
	NodeCount       int        `json:"node_count"`
	UpdatedOKAt     *time.Time `json:"updated_ok_at,omitempty"`
	LastError       string     `json:"last_error,omitempty"`
	LastErrorAt     *time.Time `json:"last_error_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

type NodeView struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	LatencyMS *int   `json:"latency_ms,omitempty"`
	Timeout   bool   `json:"timeout,omitempty"`
	Added     bool   `json:"added"`
	ProfileID string `json:"profile_id,omitempty"`
}

type CoreStatus struct {
	State     string     `json:"state"`
	Version   string     `json:"version,omitempty"`
	LastError string     `json:"last_error,omitempty"`
	StartedAt *time.Time `json:"started_at,omitempty"`
}

func (p Profile) Summary() string {
	if p.Kind == KindSubscription {
		if p.SubscriptionName == "" {
			return p.NodeName
		}
		return p.SubscriptionName + " · " + p.NodeName
	}
	host := strings.TrimPrefix(strings.TrimSuffix(p.Host, "]"), "[")
	return fmt.Sprintf("%s %s", p.Scheme, net.JoinHostPort(host, fmt.Sprint(p.Port)))
}

func (p Profile) Status(core CoreStatus, subscriptionExists, nodeExists bool) ProfileStatus {
	if p.Kind == KindSubscription {
		if !subscriptionExists {
			return StatusSubscriptionMissing
		}
		if core.State != CoreReady {
			return StatusCoreUnavailable
		}
		if !nodeExists {
			return StatusNodeMissing
		}
	}
	if p.LastTest == nil {
		return StatusUntested
	}
	if !p.LastTest.OK {
		return StatusTestFailed
	}
	return StatusReady
}

func (s Subscription) View() SubscriptionView {
	v := SubscriptionView{
		ID: s.ID, Name: s.Name, HasURL: s.URL != "", AutoUpdate: s.AutoUpdate,
		IntervalMinutes: s.IntervalMinutes, NodeCount: s.NodeCount, UpdatedOKAt: s.UpdatedOKAt,
		LastError: s.LastError, LastErrorAt: s.LastErrorAt, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt,
	}
	if u, err := url.Parse(s.URL); err == nil {
		v.URLHost = u.Hostname()
	}
	return v
}

func newID(prefix string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("generate egress id: %v", err))
	}
	return prefix + hex.EncodeToString(b[:])
}

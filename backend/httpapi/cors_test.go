package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCORSDisabledPassesPreflightThrough(t *testing.T) {
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusTeapot)
	})
	req := preflightRequest("https://admin.example.com")
	response := httptest.NewRecorder()
	withCORS(next, nil).ServeHTTP(response, req)
	if !called || response.Code != http.StatusTeapot {
		t.Fatalf("disabled CORS preflight: called=%v status=%d", called, response.Code)
	}
	assertNoCORSHeaders(t, response)
}

func TestCORSAllowedOrigin(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler := withCORS(next, []string{"https://admin.example.com", "http://localhost:8080"})
	req := httptest.NewRequest(http.MethodGet, "/admin/providers", nil)
	req.Header.Set("Origin", "https://admin.example.com")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	if response.Code != http.StatusOK {
		t.Fatalf("allowed response status = %d", response.Code)
	}
	if origin := response.Header().Get("Access-Control-Allow-Origin"); origin != "https://admin.example.com" {
		t.Fatalf("allow origin = %q", origin)
	}
	if vary := response.Header().Get("Vary"); vary != "Origin" {
		t.Fatalf("Vary = %q", vary)
	}
	if credentials := response.Header().Get("Access-Control-Allow-Credentials"); credentials != "" {
		t.Fatalf("unexpected credentials header = %q", credentials)
	}
}

func TestCORSRejectsUnlistedOrigin(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler := withCORS(next, []string{"https://admin.example.com"})
	req := httptest.NewRequest(http.MethodGet, "/admin/providers", nil)
	req.Header.Set("Origin", "https://evil.example.com")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	if response.Code != http.StatusOK {
		t.Fatalf("unlisted response status = %d", response.Code)
	}
	assertNoCORSHeaders(t, response)
}

func TestCORSPreflightBypassesAuthentication(t *testing.T) {
	for _, test := range []struct {
		name    string
		origin  string
		allowed bool
	}{
		{name: "allowed", origin: "https://admin.example.com", allowed: true},
		{name: "unlisted", origin: "https://evil.example.com"},
	} {
		t.Run(test.name, func(t *testing.T) {
			handler := NewServer(Deps{AdminKey: "secret", CORSOrigins: []string{"https://admin.example.com"}})
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, preflightRequest(test.origin))
			if response.Code != http.StatusNoContent {
				t.Fatalf("preflight without authorization = %d %s", response.Code, response.Body.String())
			}
			if !test.allowed {
				assertNoCORSHeaders(t, response)
				return
			}
			if origin := response.Header().Get("Access-Control-Allow-Origin"); origin != test.origin {
				t.Fatalf("allow origin = %q", origin)
			}
			if methods := response.Header().Get("Access-Control-Allow-Methods"); methods != corsAllowedMethods {
				t.Fatalf("allow methods = %q", methods)
			}
			if headers := response.Header().Get("Access-Control-Allow-Headers"); headers != corsAllowedHeaders {
				t.Fatalf("allow headers = %q", headers)
			}
			if vary := response.Header().Get("Vary"); vary != "Origin" {
				t.Fatalf("Vary = %q", vary)
			}
		})
	}
}

func TestCORSAllowsAllManagementMethods(t *testing.T) {
	handler := withCORS(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), []string{"https://admin.example.com"})
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		req := preflightRequest("https://admin.example.com")
		req.Header.Set("Access-Control-Request-Method", method)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if methods := response.Header().Get("Access-Control-Allow-Methods"); !containsToken(methods, method) {
			t.Errorf("allow methods %q does not contain %s", methods, method)
		}
	}
}

func preflightRequest(origin string) *http.Request {
	req := httptest.NewRequest(http.MethodOptions, "/admin/providers", nil)
	req.Header.Set("Origin", origin)
	req.Header.Set("Access-Control-Request-Method", http.MethodGet)
	return req
}

func containsToken(list, token string) bool {
	for _, item := range strings.Split(list, ",") {
		if strings.TrimSpace(item) == token {
			return true
		}
	}
	return false
}

func assertNoCORSHeaders(t *testing.T, response *httptest.ResponseRecorder) {
	t.Helper()
	for _, header := range []string{
		"Access-Control-Allow-Origin",
		"Access-Control-Allow-Methods",
		"Access-Control-Allow-Headers",
		"Access-Control-Allow-Credentials",
		"Vary",
	} {
		if value := response.Header().Get(header); value != "" {
			t.Errorf("unexpected %s: %q", header, value)
		}
	}
}

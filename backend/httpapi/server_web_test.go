package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestAdminRoutesRemainAuthenticatedJSON(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{"/admin/missing", "/admin"} {
		response := f.do(t, http.MethodGet, path, adminKey, "")
		if response.Code != http.StatusNotFound {
			t.Fatalf("authenticated unknown admin route %s = %d %s", path, response.Code, response.Body.String())
		}
		assertJSONResponse(t, response)
		var envelope errorEnvelope
		if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("unknown admin route returned invalid JSON: %v", err)
		}

		response = f.do(t, http.MethodGet, path, "", "")
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated unknown admin route %s = %d %s", path, response.Code, response.Body.String())
		}
		assertJSONResponse(t, response)
	}
}

func TestRootServesAdminWebIndex(t *testing.T) {
	f := newFixture(t)
	response := f.do(t, http.MethodGet, "/", "", "")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "管理端静态资源") {
		t.Fatalf("admin web root = %d %s", response.Code, response.Body.String())
	}
	if contentType := response.Header().Get("Content-Type"); !strings.Contains(contentType, "text/html") {
		t.Fatalf("admin web content type = %q", contentType)
	}
}

func assertJSONResponse(t *testing.T, response interface {
	Header() http.Header
}) {
	t.Helper()
	contentType := response.Header().Get("Content-Type")
	if !strings.Contains(contentType, "application/json") || strings.Contains(contentType, "text/html") {
		t.Fatalf("response content type = %q, want JSON", contentType)
	}
}

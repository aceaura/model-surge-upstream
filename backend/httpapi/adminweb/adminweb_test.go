package adminweb

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestHandlerServesPlaceholderIndex(t *testing.T) {
	response := httptest.NewRecorder()
	Handler("").ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "管理端静态资源") {
		t.Fatalf("placeholder index = %d %s", response.Code, response.Body.String())
	}
	if contentType := response.Header().Get("Content-Type"); !strings.Contains(contentType, "text/html") {
		t.Fatalf("placeholder content type = %q", contentType)
	}
}

func TestHandlerServesHeadWithoutBody(t *testing.T) {
	response := httptest.NewRecorder()
	Handler("").ServeHTTP(response, httptest.NewRequest(http.MethodHead, "/", nil))
	if response.Code != http.StatusOK || response.Body.Len() != 0 {
		t.Fatalf("HEAD index = %d %q", response.Code, response.Body.String())
	}
	if contentType := response.Header().Get("Content-Type"); !strings.Contains(contentType, "text/html") {
		t.Fatalf("HEAD content type = %q", contentType)
	}
}

func TestHandlerFallsBackToIndexForSPARoutes(t *testing.T) {
	response := httptest.NewRecorder()
	Handler("").ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/accounts/example", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "管理端静态资源") {
		t.Fatalf("SPA fallback = %d %s", response.Code, response.Body.String())
	}
}

func TestHandlerServesExistingFilesDirectly(t *testing.T) {
	const script = "window.flutterConfiguration = {};"
	dist := fstest.MapFS{
		"index.html":   &fstest.MapFile{Data: []byte("<html>fallback</html>")},
		"main.dart.js": &fstest.MapFile{Data: []byte(script), Mode: fs.FileMode(0o644)},
	}
	response := httptest.NewRecorder()
	newHandler(dist, "").ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/main.dart.js", nil))
	if response.Code != http.StatusOK || response.Body.String() != script {
		t.Fatalf("existing asset = %d %q", response.Code, response.Body.String())
	}
}

func TestHandlerRejectsNonReadMethods(t *testing.T) {
	response := httptest.NewRecorder()
	Handler("").ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/", nil))
	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want %d", response.Code, http.StatusMethodNotAllowed)
	}
	if allow := response.Header().Get("Allow"); allow != "GET, HEAD" {
		t.Fatalf("Allow = %q", allow)
	}
}

func TestEnvJSInjectsStartupPinnedKey(t *testing.T) {
	response := httptest.NewRecorder()
	Handler(`sk-"quoted"`).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/env.js", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("env.js status = %d", response.Code)
	}
	body := response.Body.String()
	if !strings.Contains(body, `adminKey: "sk-\"quoted\""`) {
		t.Fatalf("env.js body = %q", body)
	}
	if cache := response.Header().Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("env.js cache control = %q", cache)
	}
}

func TestEnvJSFallsBackToStaticFileWithoutKey(t *testing.T) {
	response := httptest.NewRecorder()
	Handler("").ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/env.js", nil))
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "adminKey:") {
		t.Fatalf("env.js without key = %d %q", response.Code, response.Body.String())
	}
}

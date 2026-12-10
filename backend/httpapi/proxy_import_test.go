package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
)

func TestEgressProxyImportListsRevealedEndpoints(t *testing.T) {
	const proxyKey = "proxy-admin-secret"
	var endpointCalls int
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+proxyKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/admin/egresses":
			_, _ = fmt.Fprint(w, `{"egresses":[{"id":"eg_1","name":"香港","subscription_id":"sub_1","node_name":"节点 01","status":"ready"}]}`)
		case "/admin/egresses/eg_1/endpoint":
			endpointCalls++
			if r.URL.Query().Get("reveal") != "true" {
				t.Error("endpoint request omitted reveal=true")
			}
			_, _ = fmt.Fprint(w, `{"http_url":"http://user:pass@proxy.example:18080","socks5_url":"socks5://user:pass@proxy.example:18080"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer proxy.Close()

	server := NewServer(Deps{AdminKey: adminKey})
	rec := doEgressRequest(server, http.MethodPost, "/admin/egress/proxy-import", adminKey,
		fmt.Sprintf(`{"address":%q,"key":%q}`, proxy.URL, proxyKey))
	if rec.Code != http.StatusOK || endpointCalls != 1 {
		t.Fatalf("import status=%d calls=%d body=%s", rec.Code, endpointCalls, rec.Body.String())
	}
	var body struct {
		Egresses []struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			Endpoint struct {
				HTTPURL   string `json:"http_url"`
				SOCKS5URL string `json:"socks5_url"`
			} `json:"endpoint"`
		} `json:"egresses"`
		Endpoints map[string]struct {
			SOCKS5URL string `json:"socks5_url"`
		} `json:"endpoints"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Egresses) != 1 || body.Egresses[0].ID != "eg_1" ||
		!strings.Contains(body.Egresses[0].Endpoint.HTTPURL, "user:pass@") ||
		!strings.Contains(body.Endpoints["eg_1"].SOCKS5URL, "socks5://") {
		t.Fatalf("import response=%+v", body)
	}
}

func TestEgressProxyImportFailureIsRedacted(t *testing.T) {
	const proxyKey = "proxy-admin-secret"
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = fmt.Fprint(w, `{"error":"proxy-admin-secret endpoint-password"}`)
	}))
	defer proxy.Close()
	server := NewServer(Deps{AdminKey: adminKey})
	rec := doEgressRequest(server, http.MethodPost, "/admin/egress/proxy-import", adminKey,
		fmt.Sprintf(`{"address":%q,"key":%q}`, proxy.URL, proxyKey))
	if rec.Code != http.StatusBadGateway || codeOf(t, rec) != apperr.EgressUnavailable {
		t.Fatalf("import failure status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertNoEgressSecret(t, rec.Body.String(), proxyKey, "endpoint-password")

	unreachable := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	address := unreachable.URL
	unreachable.Close()
	rec = doEgressRequest(server, http.MethodPost, "/admin/egress/proxy-import", adminKey,
		fmt.Sprintf(`{"address":%q,"key":%q}`, address, proxyKey))
	if rec.Code != http.StatusBadGateway || codeOf(t, rec) != apperr.EgressUnavailable {
		t.Fatalf("unreachable status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertNoEgressSecret(t, rec.Body.String(), proxyKey)
}

func TestEgressProxyImportValidatesAddress(t *testing.T) {
	server := NewServer(Deps{AdminKey: adminKey})
	rec := doEgressRequest(server, http.MethodPost, "/admin/egress/proxy-import", adminKey,
		`{"address":"https://user:pass@example.com","key":"secret"}`)
	if rec.Code != http.StatusBadRequest || codeOf(t, rec) != apperr.InvalidRequest {
		t.Fatalf("invalid address status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertNoEgressSecret(t, rec.Body.String(), "pass", "secret")
}

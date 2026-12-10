package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
)

func TestEgressErrorStatuses(t *testing.T) {
	for _, tc := range []struct {
		code apperr.Code
		want int
	}{
		{apperr.InUse, http.StatusConflict},
		{apperr.EgressUnavailable, http.StatusBadGateway},
	} {
		rec := httptest.NewRecorder()
		writeError(rec, apperr.New(tc.code, "test"))
		if rec.Code != tc.want {
			t.Errorf("%s status = %d, want %d", tc.code, rec.Code, tc.want)
		}
	}
}

func TestErrorRefsSerialization(t *testing.T) {
	rec := httptest.NewRecorder()
	writeError(rec, apperr.WithRefs(apperr.New(apperr.InUse, "in use"), []string{"z-account", "a-account"}))
	var body struct {
		Error struct {
			Refs []string `json:"refs"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Error.Refs) != 2 || body.Error.Refs[0] != "z-account" || body.Error.Refs[1] != "a-account" {
		t.Fatalf("refs = %v", body.Error.Refs)
	}

	rec = httptest.NewRecorder()
	writeError(rec, apperr.New(apperr.InUse, "in use"))
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["error"].(map[string]any)["refs"]; ok {
		t.Fatal("refs must be omitted when empty")
	}
}

func TestWrappedErrorRefs(t *testing.T) {
	base := apperr.Wrap(apperr.InUse, "in use", errors.New("foreign key"))
	rec := httptest.NewRecorder()
	writeError(rec, apperr.WithRefs(base, []string{"account"}))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d", rec.Code)
	}
}

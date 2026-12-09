package dashboard

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	internalConfig "github.com/mtavano/golden-gate/internal/config"
	"github.com/mtavano/golden-gate/internal/storage/storagetest"
	"go.uber.org/zap"
)

func newTestHandler(t *testing.T) *Handler {
	t.Helper()
	seed := filepath.Join(t.TempDir(), "service.json")
	initial := `{"buda":{"base_prefix":"/buda","target":"https://www.buda.com/api/v2"}}`
	if err := os.WriteFile(seed, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	db := storagetest.SQLite(t)
	mgr, err := internalConfig.NewManager(internalConfig.NewDBStore(db, db.Describe()), seed, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	return NewHandler(nil, mgr)
}

func post(h http.Handler, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestRouteCreateRenameDelete(t *testing.T) {
	h := newTestHandler(t)
	services := func() map[string]internalConfig.ServiceConfig { return h.cfgMgr.Current().Services }

	// Create, with a trailing slash that gets normalized.
	rr := post(h.RouteSaveHandler(), url.Values{"name": {"xerpa"}, "base_prefix": {"/xerpa/"}, "target": {"https://sandbox.getxerpa.com"}})
	if rr.Code != http.StatusSeeOther {
		t.Fatalf("create: status %d body %s", rr.Code, rr.Body)
	}
	if services()["xerpa"].BasePrefix != "/xerpa" {
		t.Fatalf("create: got %+v", services()["xerpa"])
	}

	// Rename + change target.
	rr = post(h.RouteSaveHandler(), url.Values{"original_name": {"xerpa"}, "name": {"xerpa_sb"}, "base_prefix": {"/xerpa"}, "target": {"https://other.com"}})
	if rr.Code != http.StatusSeeOther {
		t.Fatalf("rename: status %d body %s", rr.Code, rr.Body)
	}
	if _, old := services()["xerpa"]; old || services()["xerpa_sb"].Target != "https://other.com" {
		t.Fatalf("rename: got %v", services())
	}

	// Delete.
	rr = post(h.RouteDeleteHandler(), url.Values{"original_name": {"xerpa_sb"}})
	if rr.Code != http.StatusSeeOther || len(services()) != 1 {
		t.Fatalf("delete: status %d services %v", rr.Code, services())
	}
}

func TestRouteSaveRejectsBadInput(t *testing.T) {
	h := newTestHandler(t)
	cases := map[string]url.Values{
		"name taken":      {"name": {"buda"}, "base_prefix": {"/other"}, "target": {"https://x.com"}},
		"bad name":        {"name": {"con espacio"}, "base_prefix": {"/x"}, "target": {"https://x.com"}},
		"prefix in use":   {"name": {"x"}, "base_prefix": {"/buda"}, "target": {"https://x.com"}},
		"no scheme":       {"name": {"x"}, "base_prefix": {"/x"}, "target": {"x.com"}},
		"reserved prefix": {"name": {"x"}, "base_prefix": {"/dashboard/x"}, "target": {"https://x.com"}},
		"missing route":   {"original_name": {"ghost"}, "name": {"ghost"}, "base_prefix": {"/g"}, "target": {"https://x.com"}},
	}
	for name, form := range cases {
		t.Run(name, func(t *testing.T) {
			rr := post(h.RouteSaveHandler(), form)
			if rr.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status %d, want 422", rr.Code)
			}
			if len(h.cfgMgr.Current().Services) != 1 {
				t.Fatal("config changed on invalid input")
			}
		})
	}
}

func TestRawJSONSave(t *testing.T) {
	h := newTestHandler(t)
	rr := post(h.EditorPostHandler(), url.Values{"content": {`{"a":{"base_prefix":"/a","target":"https://a.com"}}`}})
	if rr.Code != http.StatusSeeOther {
		t.Fatalf("status %d body %s", rr.Code, rr.Body)
	}
	if _, ok := h.cfgMgr.Current().Services["buda"]; ok {
		t.Fatal("raw save must replace the whole config")
	}

	rr = post(h.EditorPostHandler(), url.Values{"content": {`{not json`}})
	if rr.Code != http.StatusUnprocessableEntity || !strings.Contains(rr.Body.String(), "JSON inválido") {
		t.Fatalf("bad JSON: status %d", rr.Code)
	}
}

package discover

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestDiscoverFromNginxAndHealthProbe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	tmpDir := t.TempDir()
	conf := filepath.Join(tmpDir, "storages.conf")
	content := `
location /services/storages {
    proxy_pass ` + srv.URL + `/;
}
`
	if err := os.WriteFile(conf, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	var logs []string
	found, err := storagesURLWithNginxDir(context.Background(), "", tmpDir, true, func(format string, args ...any) {
		logs = append(logs, format)
	})
	if err != nil {
		t.Fatalf("storagesURLWithNginxDir failed: %v", err)
	}
	if found != srv.URL {
		t.Fatalf("expected %q, got %q", srv.URL, found)
	}
	if len(logs) == 0 {
		t.Fatalf("expected debug logs")
	}
}

func TestDiscoverSkipsHTMLSPAFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/services/storages/health":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"UP"}`))
		default:
			// Simulate Carbonio Admin Panel SPA returning index.html with 200 OK
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<!DOCTYPE html><html><title>Carbonio Admin Panel</title></html>`))
		}
	}))
	defer srv.Close()

	found, err := storagesURLWithNginxDir(context.Background(), srv.URL, "", true, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if found != srv.URL+"/services/storages" {
		t.Fatalf("expected %q, got %q", srv.URL+"/services/storages", found)
	}
}

package auth

import (
	"testing"
	"time"
)

func TestTokenCacheLifecycle(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	if got := store.LoadToken("https://127.0.0.1:7071/service/admin/soap", nil); got != nil {
		t.Fatalf("expected nil on empty store, got %+v", got)
	}

	tok := CachedToken{
		AdminURL:  "https://127.0.0.1:7071/service/admin/soap",
		Username:  "zextras@example.com",
		Token:     "abc-123",
		ExpiresAt: time.Now().Add(1 * time.Hour),
	}
	if err := store.SaveToken(tok, nil); err != nil {
		t.Fatalf("SaveToken failed: %v", err)
	}

	loaded := store.LoadToken("https://127.0.0.1:7071/service/admin/soap", nil)
	if loaded == nil || loaded.Token != "abc-123" {
		t.Fatalf("expected abc-123, got %+v", loaded)
	}

	// Mismatched admin URL should not return cached token.
	if other := store.LoadToken("https://other:7071/service/admin/soap", nil); other != nil {
		t.Fatalf("expected nil for different admin URL, got %+v", other)
	}

	// Expired token should be ignored.
	expired := tok
	expired.ExpiresAt = time.Now().Add(-1 * time.Minute)
	if err := store.SaveToken(expired, nil); err != nil {
		t.Fatalf("SaveToken(expired) failed: %v", err)
	}
	if got := store.LoadToken(tok.AdminURL, nil); got != nil {
		t.Fatalf("expected nil for expired token, got %+v", got)
	}

	store.ClearToken(nil)
}

func TestConfigSaveAndLoad(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	cfg := SavedConfig{
		BaseURL:  "https://mail.example.com",
		AdminURL: "https://mail.example.com:7071/service/admin/soap",
		Username: "zextras@example.com",
		Password: "secret",
		Insecure: true,
	}
	if err := store.SaveConfig(cfg, nil); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}
	loaded := store.LoadConfig(nil)
	if loaded == nil || loaded.Username != "zextras@example.com" || loaded.Password != "secret" || !loaded.Insecure {
		t.Fatalf("unexpected loaded config: %+v", loaded)
	}
}

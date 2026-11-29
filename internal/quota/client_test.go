package quota_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/francesco/carbonioce-quota/internal/quota"
)

func TestParseSizeAndLimit(t *testing.T) {
	b, err := quota.ParseSize("10GiB")
	if err != nil || b != 10*1024*1024*1024 {
		t.Fatalf("ParseSize(10GiB) = %d, %v", b, err)
	}
	b, err = quota.ParseSize("500MB")
	if err != nil || b != 500*1000*1000 {
		t.Fatalf("ParseSize(500MB) = %d, %v", b, err)
	}
	lim, err := quota.ParseLimitArg("unlimited")
	if err != nil || lim.Type != quota.LimitTypeUnlimited || lim.Value != nil {
		t.Fatalf("ParseLimitArg(unlimited) = %+v, %v", lim, err)
	}
}

func TestQuotaClientAndAggregation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie("ZM_ADMIN_AUTH_TOKEN")
		if err != nil || cookie.Value != "tok-123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/admin/quota/accounts/acc-1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total": map[string]any{
					"used": 1000,
					"computedLimit": map[string]any{
						"type":   "LIMITED",
						"value":  2000,
						"source": "ACCOUNT",
					},
					"status": "UNDERQUOTA",
				},
				"modules": map[string]any{
					"mailbox": map[string]any{"used": 700},
					"files":   map[string]any{"used": 200},
					"wsc":     map[string]any{"used": 100},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/admin/quota/accounts/acc-2":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total": map[string]any{
					"used": 3000,
					"computedLimit": map[string]any{
						"type":   "LIMITED",
						"value":  2500,
						"source": "COS",
					},
					"status": "OVERQUOTA",
				},
				"modules": map[string]any{
					"mailbox": map[string]any{"used": 2500},
					"files":   map[string]any{"used": 500},
				},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/admin/quota/config/accounts/acc-1":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/admin/quota/config/domains/dom-missing":
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	c := quota.NewClient(srv.URL, "tok-123", true, 5*time.Second)
	ctx := context.Background()

	if _, err := c.GetDomainConfig(ctx, "dom-missing"); !errors.Is(err, quota.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	val := int64(2048)
	if err := c.SetAccountQuota(ctx, "acc-1", quota.SetLimitField{Type: quota.LimitTypeLimited, Value: &val}); err != nil {
		t.Fatalf("SetAccountQuota failed: %v", err)
	}

	domLimit := int64(10000)
	summary := c.AggregateDomainQuota(ctx, "example.com", &domLimit, []quota.AccountTarget{
		{ID: "acc-1", Email: "alice@example.com"},
		{ID: "acc-2", Email: "bob@example.com"},
	}, 2)

	if summary.TotalUsed != 4000 || summary.MailboxUsed != 3200 || summary.FilesUsed != 700 || summary.WSCUsed != 100 {
		t.Fatalf("unexpected aggregated usage: %+v", summary)
	}
	if summary.OverQuotaCount != 1 || summary.UnderQuotaCount != 1 {
		t.Fatalf("unexpected status counts: %+v", summary)
	}
}

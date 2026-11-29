package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/francesco/carbonioce-quota/internal/cli"
)

func TestCLIDomainAggregateAndUserSet(t *testing.T) {
	soapSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := string(raw)
		w.Header().Set("Content-Type", "application/soap+xml")
		switch {
		case strings.Contains(body, "GetAllDomainsRequest"):
			_, _ = w.Write([]byte(`<soap:Envelope xmlns:soap="http://www.w3.org/2003/05/soap-envelope"><soap:Body><GetAllDomainsResponse xmlns="urn:zimbraAdmin"><domain id="dom-1" name="example.com"/></GetAllDomainsResponse></soap:Body></soap:Envelope>`))
		case strings.Contains(body, "GetAllAccountsRequest"):
			_, _ = w.Write([]byte(`<soap:Envelope xmlns:soap="http://www.w3.org/2003/05/soap-envelope"><soap:Body><GetAllAccountsResponse xmlns="urn:zimbraAdmin"><account id="acc-1" name="alice@example.com"/></GetAllAccountsResponse></soap:Body></soap:Envelope>`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer soapSrv.Close()

	restSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/admin/quota/config/domains/dom-1":
			_ = json.NewEncoder(w).Encode(map[string]any{"limit": 10737418240})
		case r.Method == http.MethodGet && r.URL.Path == "/admin/quota/accounts/acc-1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total": map[string]any{
					"used": 1048576,
					"computedLimit": map[string]any{
						"type":   "LIMITED",
						"value":  1073741824,
						"source": "ACCOUNT",
					},
					"status": "UNDERQUOTA",
				},
				"modules": map[string]any{
					"mailbox": map[string]any{"used": 1048576},
				},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/admin/quota/config/accounts/acc-1":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer restSrv.Close()

	var stdout, stderr bytes.Buffer
	code := cli.Run(context.Background(), []string{
		"--url", restSrv.URL,
		"--admin-url", soapSrv.URL,
		"--token", "tok-123",
		"domain", "aggregate", "example.com",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("domain aggregate exited %d: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "alice@example.com") || !strings.Contains(stdout.String(), "1.00 MiB") {
		t.Fatalf("unexpected aggregate output:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = cli.Run(context.Background(), []string{
		"--url", restSrv.URL,
		"--admin-url", soapSrv.URL,
		"--token", "tok-123",
		"user", "set", "alice@example.com", "2GiB",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("user set exited %d: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Updated quota for alice@example.com") {
		t.Fatalf("unexpected user set output:\n%s", stdout.String())
	}
}

func TestCLIAutoAuthAndTokenCache(t *testing.T) {
	t.Setenv("CARBONIO_CONFIG_DIR", t.TempDir())

	authCalls := 0
	soapSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := string(raw)
		w.Header().Set("Content-Type", "application/soap+xml")
		switch {
		case strings.Contains(body, "AuthRequest"):
			authCalls++
			_, _ = w.Write([]byte(`<soap:Envelope xmlns:soap="http://www.w3.org/2003/05/soap-envelope"><soap:Body><AuthResponse xmlns="urn:zimbraAdmin"><authToken>cached-tok</authToken><lifetime>3600000</lifetime></AuthResponse></soap:Body></soap:Envelope>`))
		case strings.Contains(body, "GetAllAccountsRequest"):
			_, _ = w.Write([]byte(`<soap:Envelope xmlns:soap="http://www.w3.org/2003/05/soap-envelope"><soap:Body><GetAllAccountsResponse xmlns="urn:zimbraAdmin"><account id="acc-1" name="alice@example.com"/></GetAllAccountsResponse></soap:Body></soap:Envelope>`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer soapSrv.Close()

	restSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie("ZM_ADMIN_AUTH_TOKEN")
		if err != nil || cookie.Value != "cached-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"total": map[string]any{
				"used": 512,
				"computedLimit": map[string]any{
					"type":   "LIMITED",
					"value":  1024,
					"source": "ACCOUNT",
				},
				"status": "UNDERQUOTA",
			},
			"modules": map[string]any{},
		})
	}))
	defer restSrv.Close()

	var stdout, stderr bytes.Buffer
	// 1. Configure once with credentials
	code := cli.Run(context.Background(), []string{
		"--url", restSrv.URL,
		"--admin-url", soapSrv.URL,
		"--user", "zextras@example.com",
		"--password", "secret",
		"--debug",
		"configure",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("configure failed (%d): %s", code, stderr.String())
	}

	// 2. Subsequent command runs without --token, --user, --password, or --url
	stdout.Reset()
	stderr.Reset()
	code = cli.Run(context.Background(), []string{
		"--debug",
		"user", "get", "alice@example.com",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("user get with cached token failed (%d): %s", code, stderr.String())
	}
	if authCalls != 1 {
		t.Fatalf("expected 1 SOAP AuthRequest (cached on 2nd call), got %d", authCalls)
	}
	if !strings.Contains(stderr.String(), "[auth] loaded valid cached token") {
		t.Fatalf("expected debug log for cached token, got:\n%s", stderr.String())
	}
}

func TestCLISoapFallbackOnRBACOr404(t *testing.T) {
	t.Setenv("CARBONIO_CONFIG_DIR", t.TempDir())

	soapSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := string(raw)
		w.Header().Set("Content-Type", "application/soap+xml")
		switch {
		case strings.Contains(body, "GetAllAccountsRequest"):
			_, _ = w.Write([]byte(`<soap:Envelope xmlns:soap="http://www.w3.org/2003/05/soap-envelope"><soap:Body><GetAllAccountsResponse xmlns="urn:zimbraAdmin"><account id="acc-1" name="alice@example.com"/></GetAllAccountsResponse></soap:Body></soap:Envelope>`))
		case strings.Contains(body, "GetQuotaUsageRequest"):
			_, _ = w.Write([]byte(`<soap:Envelope xmlns:soap="http://www.w3.org/2003/05/soap-envelope"><soap:Body><GetQuotaUsageResponse xmlns="urn:zimbraAdmin" more="0" searchTotal="1"><account id="acc-1" name="alice@example.com" used="2097152" limit="10485760"/></GetQuotaUsageResponse></soap:Body></soap:Envelope>`))
		case strings.Contains(body, "GetAccountRequest"):
			_, _ = w.Write([]byte(`<soap:Envelope xmlns:soap="http://www.w3.org/2003/05/soap-envelope"><soap:Body><GetAccountResponse xmlns="urn:zimbraAdmin"><account id="acc-1" name="alice@example.com"><a n="zimbraMailQuota">10485760</a></account></GetAccountResponse></soap:Body></soap:Envelope>`))
		case strings.Contains(body, "GetAllDomainsRequest"):
			_, _ = w.Write([]byte(`<soap:Envelope xmlns:soap="http://www.w3.org/2003/05/soap-envelope"><soap:Body><GetAllDomainsResponse xmlns="urn:zimbraAdmin"><domain id="dom-1" name="example.com"/></GetAllDomainsResponse></soap:Body></soap:Envelope>`))
		case strings.Contains(body, "GetDomainRequest"):
			_, _ = w.Write([]byte(`<soap:Envelope xmlns:soap="http://www.w3.org/2003/05/soap-envelope"><soap:Body><GetDomainResponse xmlns="urn:zimbraAdmin"><domain id="dom-1" name="example.com"><a n="zimbraDomainAdminMaxMailQuota">10737418240</a></domain></GetDomainResponse></soap:Body></soap:Envelope>`))
		case strings.Contains(body, "ModifyAccountRequest"):
			_, _ = w.Write([]byte(`<soap:Envelope xmlns:soap="http://www.w3.org/2003/05/soap-envelope"><soap:Body><ModifyAccountResponse xmlns="urn:zimbraAdmin"/></soap:Body></soap:Envelope>`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer soapSrv.Close()

	// REST server simulates Envoy returning 403 RBAC: access denied
	restSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("RBAC: access denied"))
	}))
	defer restSrv.Close()

	var stdout, stderr bytes.Buffer
	code := cli.Run(context.Background(), []string{
		"--url", restSrv.URL,
		"--admin-url", soapSrv.URL,
		"--token", "tok-123",
		"--debug",
		"user", "get", "alice@example.com",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("user get SOAP fallback failed (%d): %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "2.00 MiB") || !strings.Contains(stdout.String(), "10.00 MiB (ACCOUNT)") {
		t.Fatalf("unexpected user get output:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = cli.Run(context.Background(), []string{
		"--admin-url", soapSrv.URL,
		"--token", "tok-123",
		"--backend", "soap",
		"domain", "aggregate", "example.com",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("domain aggregate SOAP failed (%d): %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "alice@example.com") || !strings.Contains(stdout.String(), "10.00 GiB") {
		t.Fatalf("unexpected domain aggregate output:\n%s", stdout.String())
	}
}

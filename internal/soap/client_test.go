package soap_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/francesco/carbonioce-quota/internal/soap"
)

func TestSoapClientAuthAndDiscovery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := string(raw)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")

		switch {
		case strings.Contains(body, "AuthRequest"):
			_, _ = w.Write([]byte(`<soap:Envelope xmlns:soap="http://www.w3.org/2003/05/soap-envelope"><soap:Body><AuthResponse xmlns="urn:zimbraAdmin"><authToken>tok-123</authToken><lifetime>43200000</lifetime></AuthResponse></soap:Body></soap:Envelope>`))
		case strings.Contains(body, "GetAllDomainsRequest"):
			_, _ = w.Write([]byte(`<soap:Envelope xmlns:soap="http://www.w3.org/2003/05/soap-envelope"><soap:Body><GetAllDomainsResponse xmlns="urn:zimbraAdmin"><domain id="dom-1" name="example.com"/></GetAllDomainsResponse></soap:Body></soap:Envelope>`))
		case strings.Contains(body, "GetAllAccountsRequest"):
			_, _ = w.Write([]byte(`<soap:Envelope xmlns:soap="http://www.w3.org/2003/05/soap-envelope"><soap:Body><GetAllAccountsResponse xmlns="urn:zimbraAdmin"><account id="acc-1" name="alice@example.com"/><account id="acc-2" name="bob@example.com"/></GetAllAccountsResponse></soap:Body></soap:Envelope>`))
		case strings.Contains(body, "GetAllCosRequest"):
			_, _ = w.Write([]byte(`<soap:Envelope xmlns:soap="http://www.w3.org/2003/05/soap-envelope"><soap:Body><GetAllCosResponse xmlns="urn:zimbraAdmin"><cos id="cos-1" name="default"/></GetAllCosResponse></soap:Body></soap:Envelope>`))
		default:
			t.Fatalf("unexpected SOAP request: %s", body)
		}
	}))
	defer srv.Close()

	c := soap.NewClient(srv.URL, true, 5*time.Second)
	ctx := context.Background()

	tok, err := c.Auth(ctx, "zextras", "secret")
	if err != nil {
		t.Fatalf("Auth failed: %v", err)
	}
	if tok != "tok-123" {
		t.Fatalf("expected tok-123, got %q", tok)
	}

	domains, err := c.GetAllDomains(ctx)
	if err != nil || len(domains) != 1 || domains[0].Name != "example.com" {
		t.Fatalf("unexpected domains: %+v, err=%v", domains, err)
	}

	accounts, err := c.GetAllAccounts(ctx, "example.com")
	if err != nil || len(accounts) != 2 || accounts[1].Name != "bob@example.com" {
		t.Fatalf("unexpected accounts: %+v, err=%v", accounts, err)
	}

	cosList, err := c.GetAllCos(ctx)
	if err != nil || len(cosList) != 1 || cosList[0].ID != "cos-1" {
		t.Fatalf("unexpected cos: %+v, err=%v", cosList, err)
	}
}

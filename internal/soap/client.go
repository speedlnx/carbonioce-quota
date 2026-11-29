package soap

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Domain represents a Carbonio domain returned by Admin SOAP.
type Domain struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Account represents a Carbonio account returned by Admin SOAP.
type Account struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Cos represents a Carbonio Class of Service returned by Admin SOAP.
type Cos struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Client communicates with the Carbonio Admin SOAP endpoint (usually :7071/service/admin/soap).
type Client struct {
	endpoint   string
	httpClient *http.Client
	authToken  string
	debug      func(format string, args ...any)
}

// SetDebug configures an optional debug logger.
func (c *Client) SetDebug(fn func(format string, args ...any)) {
	c.debug = fn
}

// NewClient creates a new Admin SOAP client.
func NewClient(endpoint string, insecure bool, timeout time.Duration) *Client {
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: insecure}, //nolint:gosec // user-controlled --insecure flag for self-signed certs
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &Client{
		endpoint: strings.TrimRight(endpoint, "/"),
		httpClient: &http.Client{
			Transport: tr,
			Timeout:   timeout,
		},
	}
}

// SetToken sets an existing ZM_ADMIN_AUTH_TOKEN on the client.
func (c *Client) SetToken(token string) {
	c.authToken = token
}

// Token returns the current ZM_ADMIN_AUTH_TOKEN.
func (c *Client) Token() string {
	return c.authToken
}

type soapEnvelopeReq struct {
	XMLName xml.Name       `xml:"soap:Envelope"`
	SoapNS  string         `xml:"xmlns:soap,attr"`
	Header  *soapHeaderReq `xml:"soap:Header,omitempty"`
	Body    soapBodyReq    `xml:"soap:Body"`
}

type soapHeaderReq struct {
	Context soapContextReq `xml:"context"`
}

type soapContextReq struct {
	XMLName   xml.Name `xml:"context"`
	ZimbraNS  string   `xml:"xmlns,attr"`
	AuthToken string   `xml:"authToken,omitempty"`
}

type soapBodyReq struct {
	Payload any `xml:",any"`
}

type authRequest struct {
	XMLName  xml.Name `xml:"AuthRequest"`
	Xmlns    string   `xml:"xmlns,attr"`
	Name     string   `xml:"name"`
	Password string   `xml:"password"`
}

type getAllDomainsRequest struct {
	XMLName xml.Name `xml:"GetAllDomainsRequest"`
	Xmlns   string   `xml:"xmlns,attr"`
}

type getAllCosRequest struct {
	XMLName xml.Name `xml:"GetAllCosRequest"`
	Xmlns   string   `xml:"xmlns,attr"`
}

type getAllAccountsRequest struct {
	XMLName xml.Name    `xml:"GetAllAccountsRequest"`
	Xmlns   string      `xml:"xmlns,attr"`
	Domain  *domainByEl `xml:"domain,omitempty"`
}

type domainByEl struct {
	By    string `xml:"by,attr"`
	Value string `xml:",chardata"`
}

type soapFault struct {
	Code   string `xml:"Code>Value"`
	Reason string `xml:"Reason>Text"`
	String string `xml:"faultstring"`
}

type soapEnvelopeResp struct {
	Body struct {
		Fault           *soapFault `xml:"Fault"`
		AuthResponse    *struct {
			AuthToken string `xml:"authToken"`
			Lifetime  int64  `xml:"lifetime"`
		} `xml:"AuthResponse"`
		GetAllDomainsResponse *struct {
			Domains []struct {
				ID   string `xml:"id,attr"`
				Name string `xml:"name,attr"`
			} `xml:"domain"`
		} `xml:"GetAllDomainsResponse"`
		GetAllAccountsResponse *struct {
			Accounts []struct {
				ID   string `xml:"id,attr"`
				Name string `xml:"name,attr"`
			} `xml:"account"`
		} `xml:"GetAllAccountsResponse"`
		GetAllCosResponse *struct {
			Cos []struct {
				ID   string `xml:"id,attr"`
				Name string `xml:"name,attr"`
			} `xml:"cos"`
		} `xml:"GetAllCosResponse"`
	} `xml:"Body"`
}

func (c *Client) do(ctx context.Context, payload any, withAuth bool) (*soapEnvelopeResp, error) {
	env := soapEnvelopeReq{
		SoapNS: "http://www.w3.org/2003/05/soap-envelope",
		Body:   soapBodyReq{Payload: payload},
	}
	if withAuth {
		if c.authToken == "" {
			return nil, fmt.Errorf("admin auth token is empty; run login or provide --token")
		}
		env.Header = &soapHeaderReq{
			Context: soapContextReq{
				ZimbraNS:  "urn:zimbra",
				AuthToken: c.authToken,
			},
		}
	}

	raw, err := xml.Marshal(env)
	if err != nil {
		return nil, fmt.Errorf("marshal soap request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("create soap request: %w", err)
	}
	req.Header.Set("Content-Type", "application/soap+xml; charset=utf-8")

	if c.debug != nil {
		c.debug("[soap] POST %s (auth=%v)", c.endpoint, withAuth)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if strings.Contains(err.Error(), "x509:") || strings.Contains(err.Error(), "tls:") {
			return nil, fmt.Errorf("soap TLS error on %s: %w (try --insecure)", c.endpoint, err)
		}
		return nil, fmt.Errorf("soap request to %s failed: %w", c.endpoint, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read soap response: %w", err)
	}
	if c.debug != nil {
		c.debug("[soap] status=%d bytes=%d", resp.StatusCode, len(body))
	}

	var parsed soapEnvelopeResp
	if err := xml.Unmarshal(body, &parsed); err != nil {
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 200 {
			snippet = snippet[:200] + "..."
		}
		return nil, fmt.Errorf("unmarshal soap response (status %d, body=%q): %w", resp.StatusCode, snippet, err)
	}

	if parsed.Body.Fault != nil {
		msg := strings.TrimSpace(parsed.Body.Fault.Reason)
		if msg == "" {
			msg = strings.TrimSpace(parsed.Body.Fault.String)
		}
		if c.debug != nil {
			c.debug("[soap] fault code=%q reason=%q", parsed.Body.Fault.Code, msg)
		}
		return nil, fmt.Errorf("soap fault (%s): %s", parsed.Body.Fault.Code, msg)
	}

	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("soap http error: %d", resp.StatusCode)
	}

	return &parsed, nil
}

// Auth authenticates an admin user and stores the resulting ZM_ADMIN_AUTH_TOKEN.
func (c *Client) Auth(ctx context.Context, username, password string) (string, error) {
	tok, _, err := c.AuthWithLifetime(ctx, username, password)
	return tok, err
}

// AuthWithLifetime authenticates an admin user and returns the token plus its lifetime in milliseconds.
func (c *Client) AuthWithLifetime(ctx context.Context, username, password string) (string, int64, error) {
	if c.debug != nil {
		c.debug("[soap] authenticating admin user %q at %s", username, c.endpoint)
	}
	resp, err := c.do(ctx, authRequest{
		Xmlns:    "urn:zimbraAdmin",
		Name:     username,
		Password: password,
	}, false)
	if err != nil {
		return "", 0, err
	}
	if resp.Body.AuthResponse == nil || resp.Body.AuthResponse.AuthToken == "" {
		return "", 0, fmt.Errorf("missing authToken in AuthResponse")
	}
	c.authToken = resp.Body.AuthResponse.AuthToken
	if c.debug != nil {
		c.debug("[soap] AuthResponse OK (lifetimeMs=%d)", resp.Body.AuthResponse.Lifetime)
	}
	return c.authToken, resp.Body.AuthResponse.Lifetime, nil
}

// GetAllDomains returns all domains in Carbonio.
func (c *Client) GetAllDomains(ctx context.Context) ([]Domain, error) {
	resp, err := c.do(ctx, getAllDomainsRequest{
		Xmlns: "urn:zimbraAdmin",
	}, true)
	if err != nil {
		return nil, err
	}
	if resp.Body.GetAllDomainsResponse == nil {
		return nil, nil
	}
	out := make([]Domain, 0, len(resp.Body.GetAllDomainsResponse.Domains))
	for _, d := range resp.Body.GetAllDomainsResponse.Domains {
		out = append(out, Domain{ID: d.ID, Name: d.Name})
	}
	return out, nil
}

// GetAllAccounts returns accounts, optionally filtered by domain name.
func (c *Client) GetAllAccounts(ctx context.Context, domainName string) ([]Account, error) {
	req := getAllAccountsRequest{
		Xmlns: "urn:zimbraAdmin",
	}
	if domainName != "" {
		req.Domain = &domainByEl{By: "name", Value: domainName}
	}
	resp, err := c.do(ctx, req, true)
	if err != nil {
		return nil, err
	}
	if resp.Body.GetAllAccountsResponse == nil {
		return nil, nil
	}
	out := make([]Account, 0, len(resp.Body.GetAllAccountsResponse.Accounts))
	for _, a := range resp.Body.GetAllAccountsResponse.Accounts {
		out = append(out, Account{ID: a.ID, Name: a.Name})
	}
	return out, nil
}

// GetAllCos returns all Classes of Service in Carbonio.
func (c *Client) GetAllCos(ctx context.Context) ([]Cos, error) {
	resp, err := c.do(ctx, getAllCosRequest{
		Xmlns: "urn:zimbraAdmin",
	}, true)
	if err != nil {
		return nil, err
	}
	if resp.Body.GetAllCosResponse == nil {
		return nil, nil
	}
	out := make([]Cos, 0, len(resp.Body.GetAllCosResponse.Cos))
	for _, cs := range resp.Body.GetAllCosResponse.Cos {
		out = append(out, Cos{ID: cs.ID, Name: cs.Name})
	}
	return out, nil
}

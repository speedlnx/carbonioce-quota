package quota

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ErrNotFound is returned when the API responds with 404 (e.g. no domain limit configured).
var ErrNotFound = errors.New("not found")

// LimitType represents LIMITED or UNLIMITED.
type LimitType string

const (
	LimitTypeLimited   LimitType = "LIMITED"
	LimitTypeUnlimited LimitType = "UNLIMITED"
)

// AdminComputedTotalLimit represents AdminComputedTotalLimitDto.
type AdminComputedTotalLimit struct {
	Type   LimitType `json:"type"`
	Value  *int64    `json:"value,omitempty"`
	Source string    `json:"source,omitempty"`
}

// ModuleQuota represents ModuleQuota.
type ModuleQuota struct {
	Used int64 `json:"used"`
}

// ModulesQuota represents ModulesQuota.
type ModulesQuota struct {
	Mailbox *ModuleQuota `json:"mailbox,omitempty"`
	Files   *ModuleQuota `json:"files,omitempty"`
	WSC     *ModuleQuota `json:"wsc,omitempty"`
}

// AdminTotalQuotaSection represents AdminTotalQuotaSection.
type AdminTotalQuotaSection struct {
	Used          int64                   `json:"used"`
	ComputedLimit AdminComputedTotalLimit `json:"computedLimit"`
	Status        string                  `json:"status"`
}

// AdminGetAccountFullQuotaResponse represents AdminGetAccountFullQuotaResponse.
type AdminGetAccountFullQuotaResponse struct {
	Total   AdminTotalQuotaSection `json:"total"`
	Modules ModulesQuota           `json:"modules"`
}

// GetConfiguredLimitResponse represents GetConfiguredLimitResponse.
type GetConfiguredLimitResponse struct {
	Limit int64 `json:"limit"`
}

// GetCosTotalLimitResponse represents GetCosTotalLimitResponse.
type GetCosTotalLimitResponse struct {
	ComputedLimit AdminComputedTotalLimit `json:"computedLimit"`
}

// SetLimitField represents SetLimitField.
type SetLimitField struct {
	Type  LimitType `json:"type"`
	Value *int64    `json:"value,omitempty"`
}

// SetLimitRequest represents SetLimitRequest.
type SetLimitRequest struct {
	Limit SetLimitField `json:"limit"`
}

// SetDomainLimitRequest represents SetDomainLimitRequest.
type SetDomainLimitRequest struct {
	Limit int64 `json:"limit"`
}

// AccountTarget identifies an account for aggregation.
type AccountTarget struct {
	ID    string
	Email string
}

// AccountAggregateRow holds a single account's quota details for domain aggregation.
type AccountAggregateRow struct {
	AccountID   string                           `json:"accountId"`
	Email       string                           `json:"email"`
	Quota       *AdminGetAccountFullQuotaResponse `json:"quota,omitempty"`
	Error       string                           `json:"error,omitempty"`
}

// DomainAggregateSummary holds aggregated storage usage across all accounts in a domain.
type DomainAggregateSummary struct {
	DomainName      string                `json:"domainName"`
	DomainLimit     *int64                `json:"domainLimit,omitempty"`
	TotalAccounts   int                   `json:"totalAccounts"`
	SuccessCount    int                   `json:"successCount"`
	ErrorCount      int                   `json:"errorCount"`
	TotalUsed       int64                 `json:"totalUsed"`
	MailboxUsed     int64                 `json:"mailboxUsed"`
	FilesUsed       int64                 `json:"filesUsed"`
	WSCUsed         int64                 `json:"wscUsed"`
	OverQuotaCount  int                   `json:"overQuotaCount"`
	OverThreshCount int                   `json:"overThresholdCount"`
	UnderQuotaCount int                   `json:"underQuotaCount"`
	Accounts        []AccountAggregateRow `json:"accounts"`
}

// Client communicates with the Carbonio Storages Quota REST API.
type Client struct {
	baseURL    string
	token      string
	httpClient *http.Client
	debug      func(format string, args ...any)
}

// SetDebug configures an optional debug logger.
func (c *Client) SetDebug(fn func(format string, args ...any)) {
	c.debug = fn
}

// NewClient creates a new Storages Quota API client.
func NewClient(baseURL, token string, insecure bool, timeout time.Duration) *Client {
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: insecure}, //nolint:gosec // user-controlled --insecure flag
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		httpClient: &http.Client{
			Transport: tr,
			Timeout:   timeout,
		},
	}
}

func (c *Client) doJSON(ctx context.Context, method, path string, reqBody, respBody any) error {
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		bodyReader = bytes.NewReader(raw)
	}

	fullURL := c.baseURL + path
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if c.token != "" {
		req.AddCookie(&http.Cookie{Name: "ZM_ADMIN_AUTH_TOKEN", Value: c.token})
	}

	if c.debug != nil {
		c.debug("[quota] %s %s", method, fullURL)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("request %s %s failed: %w", method, fullURL, err)
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if c.debug != nil {
		c.debug("[quota] status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(rawResp)))
	}

	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("http 404 on %s %s: %w", method, fullURL, ErrNotFound)
	}
	if resp.StatusCode >= 400 {
		msg := strings.TrimSpace(string(rawResp))
		if msg != "" {
			return fmt.Errorf("http %d on %s %s: %s", resp.StatusCode, method, fullURL, msg)
		}
		return fmt.Errorf("http %d on %s %s", resp.StatusCode, method, fullURL)
	}

	if respBody != nil && len(rawResp) > 0 {
		if err := json.Unmarshal(rawResp, respBody); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
}

// GetAccountQuota fetches full quota info for an account.
func (c *Client) GetAccountQuota(ctx context.Context, accountID string) (*AdminGetAccountFullQuotaResponse, error) {
	var out AdminGetAccountFullQuotaResponse
	path := "/admin/quota/accounts/" + url.PathEscape(accountID)
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SetAccountQuota sets a LIMITED or UNLIMITED quota override on an account.
func (c *Client) SetAccountQuota(ctx context.Context, accountID string, limit SetLimitField) error {
	path := "/admin/quota/config/accounts/" + url.PathEscape(accountID)
	return c.doJSON(ctx, http.MethodPut, path, SetLimitRequest{Limit: limit}, nil)
}

// DeleteAccountQuota removes the account-level quota override.
func (c *Client) DeleteAccountQuota(ctx context.Context, accountID string) error {
	path := "/admin/quota/config/accounts/" + url.PathEscape(accountID)
	return c.doJSON(ctx, http.MethodDelete, path, nil, nil)
}

// GetCosQuota fetches the computed quota limit for a COS.
func (c *Client) GetCosQuota(ctx context.Context, cosID string) (*GetCosTotalLimitResponse, error) {
	var out GetCosTotalLimitResponse
	path := "/admin/quota/cos/" + url.PathEscape(cosID)
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SetCosQuota sets a LIMITED or UNLIMITED quota on a COS.
func (c *Client) SetCosQuota(ctx context.Context, cosID string, limit SetLimitField) error {
	path := "/admin/quota/config/cos/" + url.PathEscape(cosID)
	return c.doJSON(ctx, http.MethodPut, path, SetLimitRequest{Limit: limit}, nil)
}

// DeleteCosQuota removes the quota configured on a COS.
func (c *Client) DeleteCosQuota(ctx context.Context, cosID string) error {
	path := "/admin/quota/config/cos/" + url.PathEscape(cosID)
	return c.doJSON(ctx, http.MethodDelete, path, nil, nil)
}

// GetDomainConfig fetches the configured quota limit for a domain.
func (c *Client) GetDomainConfig(ctx context.Context, domainID string) (*GetConfiguredLimitResponse, error) {
	var out GetConfiguredLimitResponse
	path := "/admin/quota/config/domains/" + url.PathEscape(domainID)
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SetDomainConfig sets the quota limit for a domain.
func (c *Client) SetDomainConfig(ctx context.Context, domainID string, limitBytes int64) error {
	path := "/admin/quota/config/domains/" + url.PathEscape(domainID)
	return c.doJSON(ctx, http.MethodPut, path, SetDomainLimitRequest{Limit: limitBytes}, nil)
}

// DeleteDomainConfig removes the configured quota limit for a domain.
func (c *Client) DeleteDomainConfig(ctx context.Context, domainID string) error {
	path := "/admin/quota/config/domains/" + url.PathEscape(domainID)
	return c.doJSON(ctx, http.MethodDelete, path, nil, nil)
}

// GetDomainReport fetches the raw JSON report from /admin/quota/domain/report/{domainName}.
func (c *Client) GetDomainReport(ctx context.Context, domainName string) (json.RawMessage, error) {
	var out json.RawMessage
	path := "/admin/quota/domain/report/" + url.PathEscape(domainName)
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// AggregateDomainQuota concurrently fetches quota for all accounts in a domain and computes totals.
func (c *Client) AggregateDomainQuota(ctx context.Context, domainName string, domainLimit *int64, accounts []AccountTarget, workers int) *DomainAggregateSummary {
	if workers <= 0 {
		workers = 8
	}
	if workers > len(accounts) && len(accounts) > 0 {
		workers = len(accounts)
	}

	rows := make([]AccountAggregateRow, len(accounts))
	jobs := make(chan int, len(accounts))
	for i := range accounts {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				acc := accounts[idx]
				q, err := c.GetAccountQuota(ctx, acc.ID)
				if err != nil {
					rows[idx] = AccountAggregateRow{
						AccountID: acc.ID,
						Email:     acc.Email,
						Error:     err.Error(),
					}
					continue
				}
				rows[idx] = AccountAggregateRow{
					AccountID: acc.ID,
					Email:     acc.Email,
					Quota:     q,
				}
			}
		}()
	}
	wg.Wait()

	summary := &DomainAggregateSummary{
		DomainName:    domainName,
		DomainLimit:   domainLimit,
		TotalAccounts: len(accounts),
		Accounts:      rows,
	}

	for _, r := range rows {
		if r.Error != "" || r.Quota == nil {
			summary.ErrorCount++
			continue
		}
		summary.SuccessCount++
		summary.TotalUsed += r.Quota.Total.Used
		if r.Quota.Modules.Mailbox != nil {
			summary.MailboxUsed += r.Quota.Modules.Mailbox.Used
		}
		if r.Quota.Modules.Files != nil {
			summary.FilesUsed += r.Quota.Modules.Files.Used
		}
		if r.Quota.Modules.WSC != nil {
			summary.WSCUsed += r.Quota.Modules.WSC.Used
		}
		switch strings.ToUpper(r.Quota.Total.Status) {
		case "OVERQUOTA":
			summary.OverQuotaCount++
		case "OVERTHRESHOLD":
			summary.OverThreshCount++
		case "UNDERQUOTA":
			summary.UnderQuotaCount++
		}
	}

	return summary
}

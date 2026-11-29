package cli

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/francesco/carbonioce-quota/internal/auth"
	"github.com/francesco/carbonioce-quota/internal/discover"
	"github.com/francesco/carbonioce-quota/internal/quota"
	"github.com/francesco/carbonioce-quota/internal/soap"
)

// Config holds global CLI options.
type Config struct {
	BaseURL    string
	AdminURL   string
	User       string
	Password   string
	Token      string
	Backend    string
	Insecure   bool
	Debug      bool
	NoDiscover bool
	JSON       bool
	CSV        bool
	Workers    int
	Timeout    time.Duration
}

// Run executes the CLI with the given arguments and output writers.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	dbgEnv := os.Getenv("CARBONIO_DEBUG")
	backendEnv := os.Getenv("CARBONIO_BACKEND")
	if backendEnv == "" {
		backendEnv = "auto"
	}
	cfg := Config{
		BaseURL:  os.Getenv("CARBONIO_URL"),
		AdminURL: os.Getenv("CARBONIO_ADMIN_URL"),
		User:     os.Getenv("CARBONIO_USER"),
		Password: os.Getenv("CARBONIO_PASSWORD"),
		Token:    os.Getenv("CARBONIO_TOKEN"),
		Backend:  backendEnv,
		Debug:    dbgEnv == "1" || strings.EqualFold(dbgEnv, "true"),
		Workers:  8,
		Timeout:  30 * time.Second,
	}

	fs := flag.NewFlagSet("carbonio-quota", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&cfg.BaseURL, "url", cfg.BaseURL, "Carbonio Storages base URL (env: CARBONIO_URL, auto-discovered if omitted)")
	fs.StringVar(&cfg.AdminURL, "admin-url", cfg.AdminURL, "Carbonio Admin SOAP URL (default: https://<host>:7071/service/admin/soap)")
	fs.StringVar(&cfg.User, "user", cfg.User, "Admin username (env: CARBONIO_USER)")
	fs.StringVar(&cfg.Password, "password", cfg.Password, "Admin password (env: CARBONIO_PASSWORD)")
	fs.StringVar(&cfg.Token, "token", cfg.Token, "ZM_ADMIN_AUTH_TOKEN (env: CARBONIO_TOKEN)")
	fs.StringVar(&cfg.Backend, "backend", cfg.Backend, "Quota backend: auto, rest, or soap (env: CARBONIO_BACKEND)")
	fs.BoolVar(&cfg.Insecure, "insecure", false, "Skip TLS certificate verification")
	fs.BoolVar(&cfg.Debug, "debug", cfg.Debug, "Enable verbose HTTP/SOAP/discovery debug logging (env: CARBONIO_DEBUG)")
	fs.BoolVar(&cfg.NoDiscover, "no-discover", false, "Disable automatic Storages URL/port discovery")
	fs.BoolVar(&cfg.JSON, "json", false, "Output JSON")
	fs.BoolVar(&cfg.CSV, "csv", false, "Output CSV (domain aggregate)")
	fs.IntVar(&cfg.Workers, "workers", cfg.Workers, "Concurrent workers for domain aggregate")
	fs.Usage = func() { printUsage(stderr) }

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	rest := fs.Args()
	if len(rest) == 0 {
		printUsage(stderr)
		return 2
	}

	if err := dispatch(ctx, cfg, rest, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

func printUsage(w io.Writer) {
	fmt.Fprint(w, `carbonio-quota - Manage per-user, COS, and domain quotas on Carbonio CE

Usage:
  carbonio-quota [global flags] <command> <subcommand> [args...]

Global Flags:
  --url string         Carbonio Storages base URL (or CARBONIO_URL)
  --admin-url string   Carbonio Admin SOAP URL (default: https://<host>:7071/service/admin/soap)
  --user string        Admin username (or CARBONIO_USER)
  --password string    Admin password (or CARBONIO_PASSWORD)
  --token string       Existing ZM_ADMIN_AUTH_TOKEN (or CARBONIO_TOKEN)
  --backend string     Quota backend: auto, rest, or soap (default: auto)
  --insecure           Skip TLS certificate verification
  --debug              Enable verbose HTTP/SOAP/discovery debug logging (or CARBONIO_DEBUG=1)
  --no-discover        Disable automatic Storages URL/port discovery
  --json               Output JSON
  --csv                Output CSV (for 'domain aggregate')
  --workers int        Concurrent workers for 'domain aggregate' (default 8)

Commands:
  login                               Authenticate and cache ZM_ADMIN_AUTH_TOKEN
  logout                              Remove cached ZM_ADMIN_AUTH_TOKEN
  configure                           Save URL/credentials locally (~/.config/carbonio-quota/config.json)
  user get <email|id>                 Get account quota and per-module usage
  user set <email|id> <size|unlimited>  Set account quota override (e.g. 10GiB, 500MB)
  user unset <email|id>               Remove account quota override
  domain list                         List all domains
  domain get <domain|id>              Get configured domain quota limit
  domain set <domain|id> <size>       Set domain quota limit
  domain unset <domain|id>            Remove domain quota limit
  domain report <domainName>          Fetch raw /admin/quota/domain/report/{domainName}
  domain aggregate <domainName>       Aggregate usage across all accounts in a domain
  cos list                            List all Classes of Service
  cos get <cos|id>                    Get COS computed quota limit
  cos set <cos|id> <size|unlimited>   Set COS quota limit
  cos unset <cos|id>                  Remove COS quota limit
`)
}

func makeDebugFn(cfg Config, stderr io.Writer) func(string, ...any) {
	if !cfg.Debug || stderr == nil {
		return nil
	}
	return func(format string, args ...any) {
		fmt.Fprintf(stderr, format+"\n", args...)
	}
}

func deriveAdminURL(baseURL, adminURL string) (string, error) {
	if adminURL != "" {
		return adminURL, nil
	}
	if baseURL == "" {
		return "https://127.0.0.1:7071/service/admin/soap", nil
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Hostname() == "" {
		return "", fmt.Errorf("invalid --url %q", baseURL)
	}
	return fmt.Sprintf("https://%s:7071/service/admin/soap", u.Hostname()), nil
}

func getAuthStore(dbg auth.DebugFunc) *auth.Store {
	if custom := os.Getenv("CARBONIO_CONFIG_DIR"); custom != "" {
		return auth.NewStore(custom)
	}
	s, err := auth.NewDefaultStore()
	if err != nil {
		if dbg != nil {
			dbg("[auth] config store disabled: %v", err)
		}
		return nil
	}
	return s
}

func applySavedConfig(cfg Config, store *auth.Store, dbg auth.DebugFunc) Config {
	saved := store.LoadConfig(dbg)
	if saved == nil {
		return cfg
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = saved.BaseURL
	}
	if cfg.AdminURL == "" {
		cfg.AdminURL = saved.AdminURL
	}
	if cfg.User == "" {
		cfg.User = saved.Username
	}
	if cfg.Password == "" {
		cfg.Password = saved.Password
	}
	if !cfg.Insecure && saved.Insecure {
		cfg.Insecure = true
	}
	return cfg
}

func authenticateAndCache(ctx context.Context, sc *soap.Client, store *auth.Store, adminURL, user, pass string, dbg auth.DebugFunc) (string, error) {
	if user == "" || pass == "" {
		var err error
		user, pass, err = auth.PromptCredentials(user, os.Stdin, os.Stderr)
		if err != nil {
			return "", err
		}
	}
	tok, lifetimeMs, err := sc.AuthWithLifetime(ctx, user, pass)
	if err != nil {
		return "", fmt.Errorf("admin login failed: %w", err)
	}
	exp := time.Now().Add(12 * time.Hour)
	if lifetimeMs > 0 {
		exp = time.Now().Add(time.Duration(lifetimeMs) * time.Millisecond)
	}
	if err := store.SaveToken(auth.CachedToken{
		AdminURL:  adminURL,
		Username:  user,
		Token:     tok,
		ExpiresAt: exp,
	}, auth.DebugFunc(dbg)); err != nil && dbg != nil {
		dbg("[auth] warning: could not cache token: %v", err)
	}
	return tok, nil
}

func ensureAuth(ctx context.Context, cfg Config, stderr io.Writer) (*soap.Client, *quota.Client, error) {
	dbg := makeDebugFn(cfg, stderr)
	store := getAuthStore(auth.DebugFunc(dbg))
	cfg = applySavedConfig(cfg, store, auth.DebugFunc(dbg))

	adminURL, err := deriveAdminURL(cfg.BaseURL, cfg.AdminURL)
	if err != nil {
		return nil, nil, err
	}

	storagesURL := cfg.BaseURL
	backend := strings.ToLower(strings.TrimSpace(cfg.Backend))
	if backend == "" {
		backend = "auto"
	}

	if backend != "soap" && !cfg.NoDiscover {
		discovered, derr := discover.StoragesURL(ctx, cfg.BaseURL, cfg.Insecure, dbg)
		if derr == nil {
			storagesURL = discovered
			if dbg != nil {
				dbg("[discover] selected storages URL: %s", storagesURL)
			}
		} else if backend == "rest" && storagesURL == "" {
			return nil, nil, derr
		} else if dbg != nil {
			dbg("[discover] Storages REST /health unavailable (%v); will use Admin SOAP fallback if needed", derr)
		}
	}
	if backend == "rest" && storagesURL == "" {
		return nil, nil, fmt.Errorf("--url (or CARBONIO_URL) is required when --backend=rest and --no-discover is set")
	}

	soapClient := soap.NewClient(adminURL, cfg.Insecure, cfg.Timeout)
	soapClient.SetDebug(dbg)

	token := cfg.Token
	if token == "" {
		if cached := store.LoadToken(adminURL, auth.DebugFunc(dbg)); cached != nil {
			token = cached.Token
			soapClient.SetToken(token)
		} else {
			token, err = authenticateAndCache(ctx, soapClient, store, adminURL, cfg.User, cfg.Password, auth.DebugFunc(dbg))
			if err != nil {
				return nil, nil, err
			}
		}
	} else {
		if dbg != nil {
			dbg("[auth] using explicit --token / CARBONIO_TOKEN")
		}
		soapClient.SetToken(token)
	}

	var quotaClient *quota.Client
	if backend != "soap" && storagesURL != "" {
		quotaClient = quota.NewClient(storagesURL, token, cfg.Insecure, cfg.Timeout)
		quotaClient.SetDebug(dbg)
	} else if dbg != nil {
		dbg("[backend] using Admin SOAP backend (%s)", adminURL)
	}
	return soapClient, quotaClient, nil
}

func dispatch(ctx context.Context, cfg Config, args []string, stdout, stderr io.Writer) error {
	dbg := makeDebugFn(cfg, stderr)
	store := getAuthStore(auth.DebugFunc(dbg))

	switch args[0] {
	case "login":
		cfg = applySavedConfig(cfg, store, auth.DebugFunc(dbg))
		adminURL, err := deriveAdminURL(cfg.BaseURL, cfg.AdminURL)
		if err != nil {
			return err
		}
		sc := soap.NewClient(adminURL, cfg.Insecure, cfg.Timeout)
		sc.SetDebug(dbg)
		tok, err := authenticateAndCache(ctx, sc, store, adminURL, cfg.User, cfg.Password, auth.DebugFunc(dbg))
		if err != nil {
			return err
		}
		if cfg.JSON {
			return writeJSON(stdout, map[string]string{"token": tok})
		}
		fmt.Fprintf(stdout, "export CARBONIO_TOKEN=%q\n", tok)
		return nil

	case "logout":
		store.ClearToken(auth.DebugFunc(dbg))
		fmt.Fprintln(stdout, "Cleared cached admin token.")
		return nil

	case "configure":
		user, pass := cfg.User, cfg.Password
		if user == "" || pass == "" {
			var err error
			user, pass, err = auth.PromptCredentials(user, os.Stdin, stderr)
			if err != nil {
				return err
			}
		}
		adminURL, err := deriveAdminURL(cfg.BaseURL, cfg.AdminURL)
		if err != nil {
			return err
		}
		sc := soap.NewClient(adminURL, cfg.Insecure, cfg.Timeout)
		sc.SetDebug(dbg)
		if _, err := authenticateAndCache(ctx, sc, store, adminURL, user, pass, auth.DebugFunc(dbg)); err != nil {
			return err
		}
		if err := store.SaveConfig(auth.SavedConfig{
			BaseURL:  cfg.BaseURL,
			AdminURL: adminURL,
			Username: user,
			Password: pass,
			Insecure: cfg.Insecure,
		}, auth.DebugFunc(dbg)); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "Saved configuration and cached admin token.")
		return nil

	case "user":
		return handleUser(ctx, cfg, args[1:], stdout, stderr)
	case "domain":
		return handleDomain(ctx, cfg, args[1:], stdout, stderr)
	case "cos":
		return handleCos(ctx, cfg, args[1:], stdout, stderr)
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func looksLikeUUID(s string) bool {
	return len(s) == 36 && strings.Count(s, "-") == 4 && !strings.Contains(s, "@")
}

func resolveAccountID(ctx context.Context, sc *soap.Client, target string) (string, string, error) {
	if looksLikeUUID(target) {
		return target, target, nil
	}
	domain := ""
	if parts := strings.SplitN(target, "@", 2); len(parts) == 2 {
		domain = parts[1]
	}
	accounts, err := sc.GetAllAccounts(ctx, domain)
	if err != nil {
		return "", "", err
	}
	for _, a := range accounts {
		if strings.EqualFold(a.Name, target) || a.ID == target {
			return a.ID, a.Name, nil
		}
	}
	return "", "", fmt.Errorf("account %q not found", target)
}

func resolveDomainID(ctx context.Context, sc *soap.Client, target string) (string, string, error) {
	if looksLikeUUID(target) {
		return target, target, nil
	}
	domains, err := sc.GetAllDomains(ctx)
	if err != nil {
		return "", "", err
	}
	for _, d := range domains {
		if strings.EqualFold(d.Name, target) || d.ID == target {
			return d.ID, d.Name, nil
		}
	}
	return "", "", fmt.Errorf("domain %q not found", target)
}

func resolveCosID(ctx context.Context, sc *soap.Client, target string) (string, string, error) {
	if looksLikeUUID(target) {
		return target, target, nil
	}
	cosList, err := sc.GetAllCos(ctx)
	if err != nil {
		return "", "", err
	}
	for _, c := range cosList {
		if strings.EqualFold(c.Name, target) || c.ID == target {
			return c.ID, c.Name, nil
		}
	}
	return "", "", fmt.Errorf("cos %q not found", target)
}

func shouldFallbackToSOAP(cfg Config, err error) bool {
	if err == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(cfg.Backend), "rest") {
		return false
	}
	if errors.Is(err, quota.ErrNotFound) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "RBAC: access denied") || strings.Contains(msg, "http 404") || strings.Contains(msg, "invalid character '<'")
}

func soapUserQuota(ctx context.Context, sc *soap.Client, accID, accName string) (*quota.AdminGetAccountFullQuotaResponse, error) {
	domain := ""
	if parts := strings.SplitN(accName, "@", 2); len(parts) == 2 {
		domain = parts[1]
	}
	usageList, err := sc.GetQuotaUsage(ctx, domain)
	if err != nil {
		return nil, err
	}
	var used, limit int64
	found := false
	for _, u := range usageList {
		if u.ID == accID || strings.EqualFold(u.Name, accName) {
			used = u.Used
			limit = u.Limit
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("account %q not found in GetQuotaUsageResponse", accName)
	}

	attrs, _ := sc.GetAccountAttrs(ctx, accID, "zimbraMailQuota")
	source := "COS"
	if raw := attrs["zimbraMailQuota"]; raw != "" {
		source = "ACCOUNT"
		if v, perr := strconv.ParseInt(raw, 10, 64); perr == nil {
			limit = v
		}
	}

	comp := quota.AdminComputedTotalLimit{
		Type:   quota.LimitTypeUnlimited,
		Source: source,
	}
	status := "UNDERQUOTA"
	if limit > 0 {
		v := limit
		comp.Type = quota.LimitTypeLimited
		comp.Value = &v
		if used >= limit {
			status = "OVERQUOTA"
		}
	}

	return &quota.AdminGetAccountFullQuotaResponse{
		Total: quota.AdminTotalQuotaSection{
			Used:          used,
			ComputedLimit: comp,
			Status:        status,
		},
		Modules: quota.ModulesQuota{
			Mailbox: &quota.ModuleQuota{Used: used},
		},
	}, nil
}

func soapAggregateDomain(ctx context.Context, sc *soap.Client, domID, domName string) (*quota.DomainAggregateSummary, error) {
	var domLimit *int64
	if domID != "" {
		if raw, err := sc.GetDomainAttr(ctx, domID, "zimbraDomainAdminMaxMailQuota"); err == nil && raw != "" {
			if v, perr := strconv.ParseInt(raw, 10, 64); perr == nil && v > 0 {
				domLimit = &v
			}
		}
	}

	usageList, err := sc.GetQuotaUsage(ctx, domName)
	if err != nil {
		return nil, err
	}

	summary := &quota.DomainAggregateSummary{
		DomainName:    domName,
		DomainLimit:   domLimit,
		TotalAccounts: len(usageList),
		Accounts:      make([]quota.AccountAggregateRow, 0, len(usageList)),
	}

	for _, u := range usageList {
		comp := quota.AdminComputedTotalLimit{Type: quota.LimitTypeUnlimited}
		status := "UNDERQUOTA"
		if u.Limit > 0 {
			v := u.Limit
			comp.Type = quota.LimitTypeLimited
			comp.Value = &v
			if u.Used >= u.Limit {
				status = "OVERQUOTA"
				summary.OverQuotaCount++
			} else {
				summary.UnderQuotaCount++
			}
		} else {
			summary.UnderQuotaCount++
		}

		summary.SuccessCount++
		summary.TotalUsed += u.Used
		summary.MailboxUsed += u.Used
		summary.Accounts = append(summary.Accounts, quota.AccountAggregateRow{
			AccountID: u.ID,
			Email:     u.Name,
			Quota: &quota.AdminGetAccountFullQuotaResponse{
				Total: quota.AdminTotalQuotaSection{
					Used:          u.Used,
					ComputedLimit: comp,
					Status:        status,
				},
				Modules: quota.ModulesQuota{
					Mailbox: &quota.ModuleQuota{Used: u.Used},
				},
			},
		})
	}
	return summary, nil
}

func handleUser(ctx context.Context, cfg Config, args []string, stdout, stderr io.Writer) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: user <get|set|unset> <email|id> [limit]")
	}
	sc, qc, err := ensureAuth(ctx, cfg, stderr)
	if err != nil {
		return err
	}
	dbg := makeDebugFn(cfg, stderr)

	sub, target := args[0], args[1]
	accID, accName, err := resolveAccountID(ctx, sc, target)
	if err != nil {
		return err
	}

	switch sub {
	case "get":
		var res *quota.AdminGetAccountFullQuotaResponse
		if qc != nil {
			res, err = qc.GetAccountQuota(ctx, accID)
		}
		if qc == nil || shouldFallbackToSOAP(cfg, err) {
			if dbg != nil && err != nil {
				dbg("[backend] REST failed (%v), falling back to Admin SOAP", err)
			}
			res, err = soapUserQuota(ctx, sc, accID, accName)
		}
		if err != nil {
			return err
		}
		if cfg.JSON {
			return writeJSON(stdout, res)
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintf(tw, "Account:\t%s (%s)\n", accName, accID)
		fmt.Fprintf(tw, "Status:\t%s\n", res.Total.Status)
		fmt.Fprintf(tw, "Total Used:\t%s (%d B)\n", quota.FormatBytes(res.Total.Used), res.Total.Used)
		fmt.Fprintf(tw, "Computed Limit:\t%s\n", quota.FormatComputedLimit(res.Total.ComputedLimit))
		if res.Modules.Mailbox != nil {
			fmt.Fprintf(tw, "  Mailbox:\t%s\n", quota.FormatBytes(res.Modules.Mailbox.Used))
		}
		if res.Modules.Files != nil {
			fmt.Fprintf(tw, "  Files:\t%s\n", quota.FormatBytes(res.Modules.Files.Used))
		}
		if res.Modules.WSC != nil {
			fmt.Fprintf(tw, "  WSC:\t%s\n", quota.FormatBytes(res.Modules.WSC.Used))
		}
		return tw.Flush()

	case "set":
		if len(args) < 3 {
			return fmt.Errorf("usage: user set <email|id> <size|unlimited>")
		}
		lim, err := quota.ParseLimitArg(args[2])
		if err != nil {
			return err
		}
		if qc != nil {
			err = qc.SetAccountQuota(ctx, accID, lim)
		}
		if qc == nil || shouldFallbackToSOAP(cfg, err) {
			if dbg != nil && err != nil {
				dbg("[backend] REST failed (%v), falling back to Admin SOAP", err)
			}
			val := "0"
			if lim.Type == quota.LimitTypeLimited && lim.Value != nil {
				val = strconv.FormatInt(*lim.Value, 10)
			}
			err = sc.SetAccountAttr(ctx, accID, "zimbraMailQuota", val)
		}
		if err != nil {
			return err
		}
		if cfg.JSON {
			return writeJSON(stdout, map[string]any{"accountId": accID, "limit": lim})
		}
		fmt.Fprintf(stdout, "Updated quota for %s (%s)\n", accName, accID)
		return nil

	case "unset":
		if qc != nil {
			err = qc.DeleteAccountQuota(ctx, accID)
		}
		if qc == nil || shouldFallbackToSOAP(cfg, err) {
			if dbg != nil && err != nil {
				dbg("[backend] REST failed (%v), falling back to Admin SOAP", err)
			}
			err = sc.SetAccountAttr(ctx, accID, "zimbraMailQuota", "")
		}
		if err != nil {
			return err
		}
		if cfg.JSON {
			return writeJSON(stdout, map[string]string{"accountId": accID, "status": "deleted"})
		}
		fmt.Fprintf(stdout, "Removed account quota override for %s (%s)\n", accName, accID)
		return nil

	default:
		return fmt.Errorf("unknown user subcommand %q", sub)
	}
}

func handleDomain(ctx context.Context, cfg Config, args []string, stdout, stderr io.Writer) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: domain <list|get|set|unset|report|aggregate> ...")
	}
	sc, qc, err := ensureAuth(ctx, cfg, stderr)
	if err != nil {
		return err
	}

	switch args[0] {
	case "list":
		domains, err := sc.GetAllDomains(ctx)
		if err != nil {
			return err
		}
		if cfg.JSON {
			return writeJSON(stdout, domains)
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "DOMAIN\tID")
		for _, d := range domains {
			fmt.Fprintf(tw, "%s\t%s\n", d.Name, d.ID)
		}
		return tw.Flush()

	case "get":
		if len(args) < 2 {
			return fmt.Errorf("usage: domain get <domain|id>")
		}
		domID, domName, err := resolveDomainID(ctx, sc, args[1])
		if err != nil {
			return err
		}
		dbg := makeDebugFn(cfg, stderr)
		var res *quota.GetConfiguredLimitResponse
		if qc != nil {
			res, err = qc.GetDomainConfig(ctx, domID)
		}
		if qc == nil || (err != nil && !errors.Is(err, quota.ErrNotFound) && shouldFallbackToSOAP(cfg, err)) {
			if dbg != nil && err != nil {
				dbg("[backend] REST failed (%v), falling back to Admin SOAP", err)
			}
			raw, serr := sc.GetDomainAttr(ctx, domID, "zimbraDomainAdminMaxMailQuota")
			if serr != nil {
				return serr
			}
			if raw == "" || raw == "0" {
				err = quota.ErrNotFound
			} else if v, perr := strconv.ParseInt(raw, 10, 64); perr == nil {
				res = &quota.GetConfiguredLimitResponse{Limit: v}
				err = nil
			}
		}
		if err != nil {
			if errors.Is(err, quota.ErrNotFound) {
				if cfg.JSON {
					return writeJSON(stdout, map[string]any{"domainId": domID, "configured": false})
				}
				fmt.Fprintf(stdout, "Domain %s (%s): no limit configured\n", domName, domID)
				return nil
			}
			return err
		}
		if cfg.JSON {
			return writeJSON(stdout, res)
		}
		fmt.Fprintf(stdout, "Domain %s (%s) limit: %s (%d B)\n", domName, domID, quota.FormatBytes(res.Limit), res.Limit)
		return nil

	case "set":
		if len(args) < 3 {
			return fmt.Errorf("usage: domain set <domain|id> <size>")
		}
		domID, domName, err := resolveDomainID(ctx, sc, args[1])
		if err != nil {
			return err
		}
		bytesVal, err := quota.ParseSize(args[2])
		if err != nil {
			return err
		}
		dbg := makeDebugFn(cfg, stderr)
		if qc != nil {
			err = qc.SetDomainConfig(ctx, domID, bytesVal)
		}
		if qc == nil || shouldFallbackToSOAP(cfg, err) {
			if dbg != nil && err != nil {
				dbg("[backend] REST failed (%v), falling back to Admin SOAP", err)
			}
			err = sc.SetDomainAttr(ctx, domID, "zimbraDomainAdminMaxMailQuota", strconv.FormatInt(bytesVal, 10))
		}
		if err != nil {
			return err
		}
		if cfg.JSON {
			return writeJSON(stdout, map[string]any{"domainId": domID, "limit": bytesVal})
		}
		fmt.Fprintf(stdout, "Updated domain quota for %s (%s) to %s\n", domName, domID, quota.FormatBytes(bytesVal))
		return nil

	case "unset":
		if len(args) < 2 {
			return fmt.Errorf("usage: domain unset <domain|id>")
		}
		domID, domName, err := resolveDomainID(ctx, sc, args[1])
		if err != nil {
			return err
		}
		dbg := makeDebugFn(cfg, stderr)
		if qc != nil {
			err = qc.DeleteDomainConfig(ctx, domID)
		}
		if qc == nil || shouldFallbackToSOAP(cfg, err) {
			if dbg != nil && err != nil {
				dbg("[backend] REST failed (%v), falling back to Admin SOAP", err)
			}
			err = sc.SetDomainAttr(ctx, domID, "zimbraDomainAdminMaxMailQuota", "")
		}
		if err != nil {
			return err
		}
		if cfg.JSON {
			return writeJSON(stdout, map[string]string{"domainId": domID, "status": "deleted"})
		}
		fmt.Fprintf(stdout, "Removed domain quota limit for %s (%s)\n", domName, domID)
		return nil

	case "report":
		if len(args) < 2 {
			return fmt.Errorf("usage: domain report <domainName>")
		}
		if qc == nil {
			return fmt.Errorf("domain report requires REST Storages API; use 'domain aggregate %s' for SOAP backend", args[1])
		}
		raw, err := qc.GetDomainReport(ctx, args[1])
		if err != nil {
			return err
		}
		var pretty any
		if err := json.Unmarshal(raw, &pretty); err == nil {
			return writeJSON(stdout, pretty)
		}
		_, err = fmt.Fprintln(stdout, string(raw))
		return err

	case "aggregate":
		if len(args) < 2 {
			return fmt.Errorf("usage: domain aggregate <domainName>")
		}
		domName := args[1]
		dbg := makeDebugFn(cfg, stderr)
		domID, _, _ := resolveDomainID(ctx, sc, domName)

		var summary *quota.DomainAggregateSummary
		if qc != nil {
			var domLimit *int64
			if domID != "" {
				if dc, derr := qc.GetDomainConfig(ctx, domID); derr == nil {
					domLimit = &dc.Limit
				}
			}
			accounts, aerr := sc.GetAllAccounts(ctx, domName)
			if aerr != nil {
				return aerr
			}
			targets := make([]quota.AccountTarget, 0, len(accounts))
			for _, a := range accounts {
				targets = append(targets, quota.AccountTarget{ID: a.ID, Email: a.Name})
			}
			summary = qc.AggregateDomainQuota(ctx, domName, domLimit, targets, cfg.Workers)
			if summary.SuccessCount == 0 && summary.ErrorCount > 0 && !strings.EqualFold(cfg.Backend, "rest") {
				if dbg != nil {
					dbg("[backend] REST aggregate returned errors (%s), falling back to Admin SOAP", summary.Accounts[0].Error)
				}
				summary = nil
			}
		}
		if summary == nil {
			var serr error
			summary, serr = soapAggregateDomain(ctx, sc, domID, domName)
			if serr != nil {
				return serr
			}
		}
		if cfg.JSON {
			return writeJSON(stdout, summary)
		}
		if cfg.CSV {
			return writeAggregateCSV(stdout, summary)
		}
		return writeAggregateTable(stdout, summary)

	default:
		return fmt.Errorf("unknown domain subcommand %q", args[0])
	}
}

func handleCos(ctx context.Context, cfg Config, args []string, stdout, stderr io.Writer) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: cos <list|get|set|unset> ...")
	}
	sc, qc, err := ensureAuth(ctx, cfg, stderr)
	if err != nil {
		return err
	}

	switch args[0] {
	case "list":
		cosList, err := sc.GetAllCos(ctx)
		if err != nil {
			return err
		}
		if cfg.JSON {
			return writeJSON(stdout, cosList)
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "COS\tID")
		for _, c := range cosList {
			fmt.Fprintf(tw, "%s\t%s\n", c.Name, c.ID)
		}
		return tw.Flush()

	case "get":
		if len(args) < 2 {
			return fmt.Errorf("usage: cos get <cos|id>")
		}
		cosID, cosName, err := resolveCosID(ctx, sc, args[1])
		if err != nil {
			return err
		}
		dbg := makeDebugFn(cfg, stderr)
		var res *quota.GetCosTotalLimitResponse
		if qc != nil {
			res, err = qc.GetCosQuota(ctx, cosID)
		}
		if qc == nil || shouldFallbackToSOAP(cfg, err) {
			if dbg != nil && err != nil {
				dbg("[backend] REST failed (%v), falling back to Admin SOAP", err)
			}
			raw, serr := sc.GetCosAttr(ctx, cosID, "zimbraMailQuota")
			if serr != nil {
				return serr
			}
			comp := quota.AdminComputedTotalLimit{Type: quota.LimitTypeUnlimited, Source: "COS"}
			if raw != "" && raw != "0" {
				if v, perr := strconv.ParseInt(raw, 10, 64); perr == nil {
					comp.Type = quota.LimitTypeLimited
					comp.Value = &v
				}
			}
			res = &quota.GetCosTotalLimitResponse{ComputedLimit: comp}
			err = nil
		}
		if err != nil {
			return err
		}
		if cfg.JSON {
			return writeJSON(stdout, res)
		}
		fmt.Fprintf(stdout, "COS %s (%s): %s\n", cosName, cosID, quota.FormatComputedLimit(res.ComputedLimit))
		return nil

	case "set":
		if len(args) < 3 {
			return fmt.Errorf("usage: cos set <cos|id> <size|unlimited>")
		}
		cosID, cosName, err := resolveCosID(ctx, sc, args[1])
		if err != nil {
			return err
		}
		lim, err := quota.ParseLimitArg(args[2])
		if err != nil {
			return err
		}
		dbg := makeDebugFn(cfg, stderr)
		if qc != nil {
			err = qc.SetCosQuota(ctx, cosID, lim)
		}
		if qc == nil || shouldFallbackToSOAP(cfg, err) {
			if dbg != nil && err != nil {
				dbg("[backend] REST failed (%v), falling back to Admin SOAP", err)
			}
			val := "0"
			if lim.Type == quota.LimitTypeLimited && lim.Value != nil {
				val = strconv.FormatInt(*lim.Value, 10)
			}
			err = sc.SetCosAttr(ctx, cosID, "zimbraMailQuota", val)
		}
		if err != nil {
			return err
		}
		if cfg.JSON {
			return writeJSON(stdout, map[string]any{"cosId": cosID, "limit": lim})
		}
		fmt.Fprintf(stdout, "Updated COS quota for %s (%s)\n", cosName, cosID)
		return nil

	case "unset":
		if len(args) < 2 {
			return fmt.Errorf("usage: cos unset <cos|id>")
		}
		cosID, cosName, err := resolveCosID(ctx, sc, args[1])
		if err != nil {
			return err
		}
		dbg := makeDebugFn(cfg, stderr)
		if qc != nil {
			err = qc.DeleteCosQuota(ctx, cosID)
		}
		if qc == nil || shouldFallbackToSOAP(cfg, err) {
			if dbg != nil && err != nil {
				dbg("[backend] REST failed (%v), falling back to Admin SOAP", err)
			}
			err = sc.SetCosAttr(ctx, cosID, "zimbraMailQuota", "")
		}
		if err != nil {
			return err
		}
		if cfg.JSON {
			return writeJSON(stdout, map[string]string{"cosId": cosID, "status": "deleted"})
		}
		fmt.Fprintf(stdout, "Removed COS quota for %s (%s)\n", cosName, cosID)
		return nil

	default:
		return fmt.Errorf("unknown cos subcommand %q", args[0])
	}
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func writeAggregateTable(w io.Writer, s *quota.DomainAggregateSummary) error {
	fmt.Fprintf(w, "Domain: %s\n", s.DomainName)
	if s.DomainLimit != nil {
		fmt.Fprintf(w, "Configured Domain Limit: %s (%d B)\n", quota.FormatBytes(*s.DomainLimit), *s.DomainLimit)
	} else {
		fmt.Fprintln(w, "Configured Domain Limit: not set")
	}
	fmt.Fprintf(w, "Accounts: %d total (%d ok, %d errors) | UNDERQUOTA: %d | OVERTHRESHOLD: %d | OVERQUOTA: %d\n",
		s.TotalAccounts, s.SuccessCount, s.ErrorCount, s.UnderQuotaCount, s.OverThreshCount, s.OverQuotaCount)
	fmt.Fprintf(w, "Aggregated Used: %s (Mailbox: %s | Files: %s | WSC: %s)\n\n",
		quota.FormatBytes(s.TotalUsed),
		quota.FormatBytes(s.MailboxUsed),
		quota.FormatBytes(s.FilesUsed),
		quota.FormatBytes(s.WSCUsed),
	)

	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "EMAIL\tUSED\tLIMIT\tSTATUS\tMAILBOX\tFILES\tWSC")
	for _, r := range s.Accounts {
		if r.Error != "" || r.Quota == nil {
			fmt.Fprintf(tw, "%s\tERROR\t-\t%s\t-\t-\t-\n", r.Email, r.Error)
			continue
		}
		mb, fl, wsc := "-", "-", "-"
		if r.Quota.Modules.Mailbox != nil {
			mb = quota.FormatBytes(r.Quota.Modules.Mailbox.Used)
		}
		if r.Quota.Modules.Files != nil {
			fl = quota.FormatBytes(r.Quota.Modules.Files.Used)
		}
		if r.Quota.Modules.WSC != nil {
			wsc = quota.FormatBytes(r.Quota.Modules.WSC.Used)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			r.Email,
			quota.FormatBytes(r.Quota.Total.Used),
			quota.FormatComputedLimit(r.Quota.Total.ComputedLimit),
			r.Quota.Total.Status,
			mb, fl, wsc,
		)
	}
	return tw.Flush()
}

func writeAggregateCSV(w io.Writer, s *quota.DomainAggregateSummary) error {
	cw := csv.NewWriter(w)
	if err := cw.Write([]string{
		"email", "account_id", "used_bytes", "limit_type", "limit_bytes", "limit_source",
		"status", "mailbox_bytes", "files_bytes", "wsc_bytes", "error",
	}); err != nil {
		return err
	}
	for _, r := range s.Accounts {
		if r.Error != "" || r.Quota == nil {
			_ = cw.Write([]string{r.Email, r.AccountID, "", "", "", "", "", "", "", "", r.Error})
			continue
		}
		limVal := ""
		if r.Quota.Total.ComputedLimit.Value != nil {
			limVal = strconv.FormatInt(*r.Quota.Total.ComputedLimit.Value, 10)
		}
		var mb, fl, wsc int64
		if r.Quota.Modules.Mailbox != nil {
			mb = r.Quota.Modules.Mailbox.Used
		}
		if r.Quota.Modules.Files != nil {
			fl = r.Quota.Modules.Files.Used
		}
		if r.Quota.Modules.WSC != nil {
			wsc = r.Quota.Modules.WSC.Used
		}
		_ = cw.Write([]string{
			r.Email,
			r.AccountID,
			strconv.FormatInt(r.Quota.Total.Used, 10),
			string(r.Quota.Total.ComputedLimit.Type),
			limVal,
			r.Quota.Total.ComputedLimit.Source,
			r.Quota.Total.Status,
			strconv.FormatInt(mb, 10),
			strconv.FormatInt(fl, 10),
			strconv.FormatInt(wsc, 10),
			"",
		})
	}
	cw.Flush()
	return cw.Error()
}

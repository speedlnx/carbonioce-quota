package discover

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const defaultNginxConfDir = "/opt/zextras/conf/nginx"

var (
	reLocation  = regexp.MustCompile(`(?i)^\s*location\s+(?:[=~*]+\s+)?([^\s{]+)`)
	reProxyPass = regexp.MustCompile(`(?i)proxy_pass\s+(https?://[^\s;]+)`)
)

// DebugFunc is a callback for debug log lines.
type DebugFunc func(format string, args ...any)

// StoragesURL attempts to auto-discover the Carbonio Storages API base URL.
// It checks baseURL/health first, then inspects local Carbonio Nginx configs (if present)
// and probes common path prefixes and ports.
func StoragesURL(ctx context.Context, baseURL string, insecure bool, debug DebugFunc) (string, error) {
	return storagesURLWithNginxDir(ctx, baseURL, defaultNginxConfDir, insecure, debug)
}

func storagesURLWithNginxDir(ctx context.Context, baseURL, nginxDir string, insecure bool, debug DebugFunc) (string, error) {
	candidates := buildCandidates(baseURL, nginxDir, debug)
	if len(candidates) == 0 {
		return "", fmt.Errorf("no candidate URLs to probe; pass --url")
	}

	client := &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: insecure}, //nolint:gosec // user-controlled --insecure
		},
	}

	for _, cand := range candidates {
		healthURL := strings.TrimRight(cand, "/") + "/health"
		ok, status, detail := probeHealth(ctx, client, healthURL)
		if debug != nil {
			debug("[discover] GET %s -> %d (%s)", healthURL, status, detail)
		}
		if ok {
			return strings.TrimRight(cand, "/"), nil
		}
	}

	return "", fmt.Errorf("could not auto-discover carbonio-storages /health endpoint (tried %d candidates); run with --debug to inspect", len(candidates))
}

func probeHealth(ctx context.Context, client *http.Client, healthURL string) (bool, int, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
	if err != nil {
		return false, 0, err.Error()
	}
	req.Header.Set("Accept", "application/json, text/plain")
	resp, err := client.Do(req)
	if err != nil {
		return false, 0, err.Error()
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	msg := strings.TrimSpace(string(raw))
	ct := strings.ToLower(resp.Header.Get("Content-Type"))

	if resp.StatusCode == http.StatusOK {
		// Reject SPA HTML catch-all pages (e.g. Carbonio Admin Panel returning index.html with 200 OK).
		if strings.Contains(ct, "text/html") || strings.HasPrefix(msg, "<") {
			return false, resp.StatusCode, "rejected HTML SPA fallback"
		}
		return true, resp.StatusCode, "ok"
	}
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}
	return false, resp.StatusCode, msg
}

func buildCandidates(baseURL, nginxDir string, debug DebugFunc) []string {
	seen := make(map[string]struct{})
	var out []string
	add := func(u string) {
		u = strings.TrimRight(strings.TrimSpace(u), "/")
		if u == "" {
			return
		}
		if _, exists := seen[u]; !exists {
			seen[u] = struct{}{}
			out = append(out, u)
		}
	}

	var host string
	var scheme = "https"
	if baseURL != "" {
		add(baseURL)
		if parsed, err := url.Parse(baseURL); err == nil && parsed.Hostname() != "" {
			host = parsed.Hostname()
			if parsed.Scheme != "" {
				scheme = parsed.Scheme
			}
			origin := fmt.Sprintf("%s://%s", scheme, parsed.Host)
			for _, p := range []string{"/services/storages", "/storages", "/api/storages"} {
				add(origin + p)
			}
			add(fmt.Sprintf("https://%s:6071", host))
			for _, p := range []string{"/services/storages", "/storages"} {
				add(fmt.Sprintf("https://%s:6071%s", host, p))
			}
		}
	}

	// Parse local Nginx config if running on a Carbonio node.
	if nginxDir != "" {
		locations, upstreams := parseNginxStorages(nginxDir)
		if debug != nil && (len(locations) > 0 || len(upstreams) > 0) {
			debug("[discover] nginx scan found locations=%v upstreams=%v", locations, upstreams)
		}
		targetHost := host
		if targetHost == "" {
			targetHost = "127.0.0.1"
		}
		for _, loc := range locations {
			if !strings.HasPrefix(loc, "/") {
				continue
			}
			add(fmt.Sprintf("%s://%s%s", scheme, targetHost, loc))
			add(fmt.Sprintf("https://%s:6071%s", targetHost, loc))
			add(fmt.Sprintf("https://127.0.0.1%s", loc))
			add(fmt.Sprintf("https://127.0.0.1:6071%s", loc))
		}
		for _, up := range upstreams {
			add(up)
		}
	}

	if baseURL == "" {
		for _, u := range []string{
			"https://127.0.0.1/services/storages",
			"https://127.0.0.1:6071/services/storages",
			"https://127.0.0.1",
			"https://127.0.0.1:6071",
		} {
			add(u)
		}
	}

	return out
}

func parseNginxStorages(nginxDir string) (locations []string, upstreams []string) {
	info, err := os.Stat(nginxDir)
	if err != nil || !info.IsDir() {
		return nil, nil
	}

	_ = filepath.WalkDir(nginxDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer f.Close()

		var currentLoc string
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			line := scanner.Text()
			if m := reLocation.FindStringSubmatch(line); len(m) == 2 {
				currentLoc = m[1]
				low := strings.ToLower(currentLoc)
				if strings.Contains(low, "storage") || strings.Contains(low, "quota") {
					locations = append(locations, currentLoc)
				}
			}
			if m := reProxyPass.FindStringSubmatch(line); len(m) == 2 {
				up := m[1]
				lowUp := strings.ToLower(up)
				lowLoc := strings.ToLower(currentLoc)
				if strings.Contains(lowUp, "storage") || strings.Contains(lowLoc, "storage") || strings.Contains(lowLoc, "quota") {
					if currentLoc != "" {
						locations = append(locations, currentLoc)
					}
					if parsed, err := url.Parse(up); err == nil && parsed.Host != "" && !strings.Contains(parsed.Host, "$") {
						upstreams = append(upstreams, fmt.Sprintf("%s://%s", parsed.Scheme, parsed.Host))
					}
				}
			}
		}
		return nil
	})

	return locations, upstreams
}

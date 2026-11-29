package auth

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// DebugFunc logs diagnostic messages when --debug is enabled.
type DebugFunc func(format string, args ...any)

// CachedToken stores an admin auth token and its expiration timestamp.
type CachedToken struct {
	AdminURL  string    `json:"adminUrl"`
	Username  string    `json:"username,omitempty"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// SavedConfig stores optional default connection settings and credentials.
type SavedConfig struct {
	BaseURL  string `json:"baseUrl,omitempty"`
	AdminURL string `json:"adminUrl,omitempty"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	Insecure bool   `json:"insecure,omitempty"`
}

// Store manages local config and cached token files under a directory (default ~/.config/carbonio-quota).
type Store struct {
	dir string
}

// NewDefaultStore returns a Store rooted at ~/.config/carbonio-quota.
func NewDefaultStore() (*Store, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil || cfgDir == "" {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return nil, fmt.Errorf("cannot determine config directory: %w", herr)
		}
		cfgDir = filepath.Join(home, ".config")
	}
	return &Store{dir: filepath.Join(cfgDir, "carbonio-quota")}, nil
}

// NewStore returns a Store rooted at the given directory (useful for tests).
func NewStore(dir string) *Store {
	return &Store{dir: dir}
}

func (s *Store) tokenPath() string  { return filepath.Join(s.dir, "token.json") }
func (s *Store) configPath() string { return filepath.Join(s.dir, "config.json") }

// LoadToken returns a non-expired cached token matching adminURL, or nil if absent/expired/corrupt.
func (s *Store) LoadToken(adminURL string, debug DebugFunc) *CachedToken {
	if s == nil {
		return nil
	}
	raw, err := os.ReadFile(s.tokenPath())
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) && debug != nil {
			debug("[auth] cannot read token cache %s: %v", s.tokenPath(), err)
		}
		return nil
	}
	var tok CachedToken
	if err := json.Unmarshal(raw, &tok); err != nil {
		if debug != nil {
			debug("[auth] corrupt token cache %s (%v), ignoring", s.tokenPath(), err)
		}
		return nil
	}
	if tok.Token == "" || (adminURL != "" && tok.AdminURL != "" && tok.AdminURL != adminURL) {
		return nil
	}
	if !tok.ExpiresAt.IsZero() && time.Now().Add(30*time.Second).After(tok.ExpiresAt) {
		if debug != nil {
			debug("[auth] cached token expired at %s", tok.ExpiresAt.Format(time.RFC3339))
		}
		return nil
	}
	if debug != nil {
		debug("[auth] loaded valid cached token for %s (expires %s)", tok.AdminURL, tok.ExpiresAt.Format(time.RFC3339))
	}
	return &tok
}

// SaveToken persists the token with 0600 permissions.
func (s *Store) SaveToken(tok CachedToken, debug DebugFunc) error {
	if s == nil {
		return nil
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	raw, err := json.MarshalIndent(tok, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(s.tokenPath(), raw, 0o600); err != nil {
		return fmt.Errorf("write token cache: %w", err)
	}
	if debug != nil {
		debug("[auth] cached token to %s (expires %s)", s.tokenPath(), tok.ExpiresAt.Format(time.RFC3339))
	}
	return nil
}

// ClearToken removes the cached token file.
func (s *Store) ClearToken(debug DebugFunc) {
	if s == nil {
		return
	}
	if err := os.Remove(s.tokenPath()); err != nil && !errors.Is(err, os.ErrNotExist) && debug != nil {
		debug("[auth] failed to clear token cache: %v", err)
	}
}

// LoadConfig reads saved config/credentials if present.
func (s *Store) LoadConfig(debug DebugFunc) *SavedConfig {
	if s == nil {
		return nil
	}
	raw, err := os.ReadFile(s.configPath())
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) && debug != nil {
			debug("[auth] cannot read config %s: %v", s.configPath(), err)
		}
		return nil
	}
	var cfg SavedConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		if debug != nil {
			debug("[auth] corrupt config %s (%v), ignoring", s.configPath(), err)
		}
		return nil
	}
	if debug != nil {
		debug("[auth] loaded saved config from %s (user=%q)", s.configPath(), cfg.Username)
	}
	return &cfg
}

// SaveConfig persists config/credentials with 0600 permissions.
func (s *Store) SaveConfig(cfg SavedConfig, debug DebugFunc) error {
	if s == nil {
		return nil
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(s.configPath(), raw, 0o600); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	if debug != nil {
		debug("[auth] saved config to %s", s.configPath())
	}
	return nil
}

// IsTerminal reports whether f is an interactive character device.
func IsTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return (info.Mode() & os.ModeCharDevice) != 0
}

// PromptCredentials interactively asks for username (if empty) and password on an interactive terminal.
func PromptCredentials(existingUser string, stdin *os.File, stderr io.Writer) (string, string, error) {
	if !IsTerminal(stdin) {
		return "", "", fmt.Errorf("cannot prompt for credentials on non-interactive stdin; pass --user/--password, --token, or run 'configure'")
	}

	reader := bufio.NewReader(stdin)
	user := strings.TrimSpace(existingUser)
	if user == "" {
		fmt.Fprint(stderr, "Carbonio Admin username (e.g. zextras@domain.tld): ")
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", "", fmt.Errorf("read username: %w", err)
		}
		user = strings.TrimSpace(line)
		if user == "" {
			return "", "", fmt.Errorf("username cannot be empty")
		}
	}

	fmt.Fprintf(stderr, "Password for %s: ", user)
	pass, err := readPasswordNoEcho(stdin, reader)
	fmt.Fprintln(stderr)
	if err != nil {
		return "", "", err
	}
	if pass == "" {
		return "", "", fmt.Errorf("password cannot be empty")
	}
	return user, pass, nil
}

func readPasswordNoEcho(stdin *os.File, reader *bufio.Reader) (string, error) {
	// Disable terminal echo via stty when available so we keep zero external dependencies.
	sttyOff := exec.Command("stty", "-echo")
	sttyOff.Stdin = stdin
	echoDisabled := sttyOff.Run() == nil
	if echoDisabled {
		defer func() {
			sttyOn := exec.Command("stty", "echo")
			sttyOn.Stdin = stdin
			_ = sttyOn.Run()
		}()
	}

	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read password: %w", err)
	}
	return strings.TrimRight(line, "\r\n"), nil
}

package tplinkap

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"sync"
	"time"
)

// Web UI JSON error codes the station collector treats specially.
const (
	codeOK            = 0
	codeInvalidMethod = -40101 // token or method no longer accepted, log in again
	codeInvalidStok   = -40401 // session expired, log in again
	codeAuthFailed    = -40407 // wrong password; the UI locks out repeated tries
)

// authBackoff is how long a rejected password stops all further attempts. The
// firmware answers -40407 with a 20 second penalty, so retrying sooner only
// deepens the lockout.
const authBackoff = 5 * time.Minute

var (
	// ErrAuthBackoff reports that the AP rejected the password and the client is
	// intentionally idle until the lockout window passes.
	ErrAuthBackoff = errors.New("tplink ap: password rejected, waiting out the lockout")
	// ErrNotConfigured reports a missing AP address or password.
	ErrNotConfigured = errors.New("tplink ap: address or password not configured")
)

// Options configures one AP web UI session.
type Options struct {
	Host     string        // AP address on the LAN (no scheme, no path)
	Password string        // web UI password
	Timeout  time.Duration // per request, default 6s
}

// Client keeps one long-lived login session per AP. The router keeps a session
// alive while it is polled, so the collector logs in once and only logs in again
// after the firmware reports the session as invalid. It never logs out: that
// would invalidate the session the next poll depends on.
type Client struct {
	host     string
	password string
	http     *http.Client

	mu           sync.Mutex // serializes all session state and requests
	stok         string
	backoffUntil time.Time
}

// New builds a client. No network access happens until FetchHosts.
func New(opts Options) *Client {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 6 * time.Second
	}
	jar, err := cookiejar.New(nil)
	if err != nil { // nil jar is only returned for bad options; keep the session working
		jar = nil
	}
	return &Client{
		host:     strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(opts.Host, "http://"), "https://")),
		password: opts.Password,
		http: &http.Client{
			Timeout: timeout,
			Jar:     jar,
			Transport: &http.Transport{
				MaxIdleConnsPerHost: 2,
				IdleConnTimeout:     90 * time.Second,
				DisableCompression:  true,
			},
		},
	}
}

func (c *Client) url(path string) string {
	return "http://" + strings.TrimRight(c.host, "/") + path
}

// post sends one JSON request and returns the decoded top-level object.
func (c *Client) post(ctx context.Context, path string, payload any) (map[string]json.RawMessage, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url(path), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tplink ap: %s returned HTTP %d", path, resp.StatusCode)
	}
	out := make(map[string]json.RawMessage)
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("tplink ap: %s returned non-JSON body: %w", path, err)
	}
	return out, nil
}

func errorCodeOf(obj map[string]json.RawMessage) int {
	raw, ok := obj["error_code"]
	if !ok {
		return 0
	}
	var v flexValue
	if err := json.Unmarshal(raw, &v); err != nil {
		return 0
	}
	return v.Int()
}

// loginLocked negotiates a session and stores the stok token. Caller holds mu.
func (c *Client) loginLocked(ctx context.Context) error {
	body := map[string]any{"method": "do"}
	login := map[string]any{}
	if nonce, ok := c.encryptNonce(ctx); ok {
		sum := md5.Sum([]byte(c.password + ":" + nonce))
		login["password"] = hex.EncodeToString(sum[:])
		login["encrypt_type"] = "3"
	} else {
		login["password"] = encodeLoginPassword(c.password)
	}
	body["login"] = login

	obj, err := c.post(ctx, "/", body)
	if err != nil {
		return err
	}
	code := errorCodeOf(obj)
	if code == codeAuthFailed {
		c.backoffAfterAuthFailure()
		return ErrAuthBackoff
	}
	if code != codeOK {
		return fmt.Errorf("tplink ap: login rejected with error_code %d", code)
	}
	var stok string
	if raw, ok := obj["stok"]; ok {
		if err := json.Unmarshal(raw, &stok); err != nil {
			return fmt.Errorf("tplink ap: login stok is not a string: %w", err)
		}
	}
	if stok == "" {
		return errors.New("tplink ap: login succeeded without a stok token")
	}
	c.stok = stok
	return nil
}

// encryptNonce probes the newer firmware login handshake. Devices that do not
// support it answer with an error, and the probe then costs nothing.
func (c *Client) encryptNonce(ctx context.Context) (string, bool) {
	obj, err := c.post(ctx, "/", map[string]any{
		"method":          "do",
		"user_management": map[string]any{"get_encrypt_info": nil},
	})
	if err != nil || errorCodeOf(obj) != codeOK {
		return "", false
	}
	var types []flexValue
	if raw, ok := obj["encrypt_type"]; ok {
		if err := json.Unmarshal(raw, &types); err != nil {
			return "", false
		}
	}
	md5Login := false
	for _, t := range types {
		if string(t) == "3" {
			md5Login = true
		}
	}
	if !md5Login {
		return "", false
	}
	var nonce string
	if raw, ok := obj["nonce"]; ok {
		if err := json.Unmarshal(raw, &nonce); err != nil {
			return "", false
		}
	}
	if nonce == "" {
		return "", false
	}
	return nonce, true
}

func (c *Client) backoffAfterAuthFailure() {
	c.stok = ""
	c.backoffUntil = time.Now().Add(authBackoff)
}

// readHostsLocked fetches the online_host table and returns the firmware error
// code alongside any rows. Caller holds mu.
func (c *Client) readHostsLocked(ctx context.Context) ([]Host, int, error) {
	obj, err := c.post(ctx, "/stok="+c.stok+"/ds", map[string]any{
		"method":     "get",
		"hosts_info": map[string]any{"table": []string{"online_host"}},
	})
	if err != nil {
		return nil, 0, err
	}
	code := errorCodeOf(obj)
	if code != codeOK {
		return nil, code, nil
	}
	raw, ok := obj["hosts_info"]
	if !ok {
		return nil, 0, errors.New("tplink ap: response has no hosts_info payload")
	}
	var info struct {
		OnlineHost json.RawMessage `json:"online_host"`
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return nil, 0, fmt.Errorf("tplink ap: hosts_info is malformed: %w", err)
	}
	hosts, err := parseOnlineHosts(info.OnlineHost)
	return hosts, codeOK, err
}

// FetchHosts returns the current online stations, logging in on demand and once
// more if the session expired.
func (c *Client) FetchHosts(ctx context.Context) ([]Host, error) {
	if c.host == "" || c.password == "" {
		return nil, ErrNotConfigured
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Now().Before(c.backoffUntil) {
		return nil, ErrAuthBackoff
	}
	if c.stok == "" {
		if err := c.loginLocked(ctx); err != nil {
			return nil, err
		}
	}
	hosts, code, err := c.readHostsLocked(ctx)
	if err != nil {
		c.stok = ""
		return nil, err
	}
	switch code {
	case codeOK:
		return hosts, nil
	case codeInvalidStok, codeInvalidMethod:
		c.stok = ""
		if err := c.loginLocked(ctx); err != nil {
			return nil, err
		}
		hosts, code, err = c.readHostsLocked(ctx)
		if err != nil {
			c.stok = ""
			return nil, err
		}
		if code != codeOK {
			return nil, fmt.Errorf("tplink ap: online_host rejected with error_code %d after re-login", code)
		}
		return hosts, nil
	case codeAuthFailed:
		c.backoffAfterAuthFailure()
		return nil, ErrAuthBackoff
	default:
		return nil, fmt.Errorf("tplink ap: online_host rejected with error_code %d", code)
	}
}

package googledrive

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"driveshift/internal/metrics"
	"driveshift/internal/redact"
)

// Client is a minimal Google OAuth + Drive "about" client (stdlib HTTP only).
type Client struct {
	ID     string
	Secret string
	HTTP   *http.Client
	// Metrics, when set, receives bounded-cardinality Drive API counters
	// and duration histograms (FR17 §3.3). Nil-safe.
	Metrics *metrics.Registry
}

// record emits one Drive-API observation (operation/status/reason labels
// only — never IDs, names, or emails).
func (c *Client) record(op string, status int, body string, dur time.Duration) {
	if c.Metrics == nil {
		return
	}
	statusLabel := "network"
	reason := "none"
	if status != 0 {
		statusLabel = strconv.Itoa(status)
	}
	switch {
	case strings.Contains(body, "quotaExceeded"):
		reason = "quota_exceeded"
	case strings.Contains(body, "rateLimitExceeded"):
		reason = "rate_limit"
	case status == 429:
		reason = "rate_limit"
	case status == 403:
		reason = "permission"
	}
	c.Metrics.Inc("driveshift_drive_api_requests_total",
		map[string]string{"operation": op, "status": statusLabel, "reason": reason}, 1)
	c.Metrics.Observe("driveshift_drive_api_request_duration_seconds",
		map[string]string{"operation": op}, dur.Seconds())
}

func New(id, secret string) *Client {
	return &Client{ID: id, Secret: secret, HTTP: &http.Client{Timeout: 30 * time.Second}}
}

func PKCEPair() (verifier, challenge string, err error) {
	b := make([]byte, 48)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

func RandomToken(bytesLen int) (string, error) {
	b := make([]byte, bytesLen)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// AuthURL builds the Google authorization URL. extra may carry
// access_type/prompt/include_granted_scopes for the connect flow.
func (c *Client) AuthURL(redirectURI string, scopes []string, state, challenge string, extra url.Values) string {
	q := url.Values{
		"client_id":             {c.ID},
		"response_type":         {"code"},
		"redirect_uri":          {redirectURI},
		"scope":                 {strings.Join(scopes, " ")},
		"state":                 {state},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	for k, vs := range extra {
		q[k] = vs
	}
	return "https://accounts.google.com/o/oauth2/v2/auth?" + q.Encode()
}

type TokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope"`
	TokenType    string `json:"token_type"`
}

// HTTPError carries the provider status and a short body snippet (never tokens).
type HTTPError struct {
	Status int
	Body   string
	// RetryAfter is the parsed Retry-After response header (FR14 §3.2/E5),
	// 0 when absent/unparseable.
	RetryAfter time.Duration
}

func (e *HTTPError) Error() string { return fmt.Sprintf("google http %d: %s", e.Status, e.Body) }

// parseRetryAfter reads a Retry-After header in delta-seconds or HTTP-date
// form (FR14 E5). Absurd values are returned as-is; the policy caps them.
func parseRetryAfter(v string) time.Duration {
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && secs >= 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

func (c *Client) postToken(ctx context.Context, form url.Values) (*TokenResponse, error) {
	form.Set("client_id", c.ID)
	form.Set("client_secret", c.Secret)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://oauth2.googleapis.com/token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	start := time.Now()
	resp, err := c.HTTP.Do(req)
	if err != nil {
		c.record("token", 0, "", time.Since(start))
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	c.record("token", resp.StatusCode, string(body), time.Since(start))
	if resp.StatusCode != http.StatusOK {
		return nil, &HTTPError{Status: resp.StatusCode, Body: redact.Truncate(string(body), 300), RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	}
	var tr TokenResponse
	if err := json.Unmarshal(body, &tr); err != nil {
		return nil, err
	}
	return &tr, nil
}

func (c *Client) Exchange(ctx context.Context, code, redirectURI, verifier string) (*TokenResponse, error) {
	return c.postToken(ctx, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {verifier},
	})
}

func (c *Client) Refresh(ctx context.Context, refreshToken string) (*TokenResponse, error) {
	return c.postToken(ctx, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
	})
}

func (c *Client) Revoke(ctx context.Context, token string) error {
	form := url.Values{"token": {token}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://oauth2.googleapis.com/revoke", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return &HTTPError{Status: resp.StatusCode, Body: "revoke failed"}
	}
	return nil
}

type UserInfo struct {
	Sub   string `json:"sub"`
	Email string `json:"email"`
	Name  string `json:"name"`
}

func (c *Client) UserInfo(ctx context.Context, accessToken string) (*UserInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://openidconnect.googleapis.com/v1/userinfo", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	start := time.Now()
	resp, err := c.HTTP.Do(req)
	if err != nil {
		c.record("userinfo", 0, "", time.Since(start))
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	c.record("userinfo", resp.StatusCode, string(body), time.Since(start))
	if resp.StatusCode != http.StatusOK {
		return nil, &HTTPError{Status: resp.StatusCode, Body: redact.Truncate(string(body), 300), RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	}
	var ui UserInfo
	if err := json.Unmarshal(body, &ui); err != nil {
		return nil, err
	}
	if ui.Sub == "" {
		return nil, fmt.Errorf("userinfo missing sub")
	}
	return &ui, nil
}

// StorageQuota is Google's v3 storageQuota object. NOTE: v3 field names are
// limit/usage/usageInDrive/usageInTrash (the quotaLimit/quotaUsage names are
// v2 and never appear in v3 responses — verified live 2026-12-29). All
// values are strings; limit "-1" or absent means unlimited/unknown (FR3 §3.2).
type StorageQuota struct {
	Limit        string `json:"limit"`
	Usage        string `json:"usage"`
	UsageInDrive string `json:"usageInDrive"`
	UsageTrash   string `json:"usageInTrash"`
}

type About struct {
	User struct {
		DisplayName string `json:"displayName"`
		Email       string `json:"emailAddress"`
	} `json:"user"`
	StorageQuota StorageQuota `json:"storageQuota"`
}

// About fetches the about resource restricted to field selections Drive v3
// actually accepts today (verified live 2026-12-29): rootFolderId and
// storageQuota subfield selections are rejected with 400 invalidParameter,
// while whole-object storageQuota works. For the root folder ID use
// RootFolderID (files.get "root").
func (c *Client) About(ctx context.Context, accessToken string) (*About, error) {
	u := "https://www.googleapis.com/drive/v3/about?fields=user(displayName,emailAddress),storageQuota"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	start := time.Now()
	resp, err := c.HTTP.Do(req)
	if err != nil {
		c.record("about", 0, "", time.Since(start))
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	c.record("about", resp.StatusCode, string(body), time.Since(start))
	if resp.StatusCode != http.StatusOK {
		return nil, &HTTPError{Status: resp.StatusCode, Body: redact.Truncate(string(body), 300), RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	}
	var ab About
	if err := json.Unmarshal(body, &ab); err != nil {
		return nil, err
	}
	return &ab, nil
}

// GetStorageQuota fetches storageQuota via about.get (FR3). The call is
// read-only and idempotent, so transient failures get a short bounded retry
// (FR3 E7); permanent errors (401/403/other 4xx) return immediately as
// *HTTPError so the caller can classify them (403 = scope denied, E6).
func (c *Client) GetStorageQuota(ctx context.Context, accessToken string) (*StorageQuota, error) {
	const maxAttempts = 3
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt) * 200 * time.Millisecond):
			}
		}
		q, err := c.storageQuotaOnce(ctx, accessToken)
		if err == nil {
			return q, nil
		}
		lastErr = err
		if !retryableStorageErr(err) {
			break
		}
	}
	return nil, lastErr
}

func retryableStorageErr(err error) bool {
	var he *HTTPError
	if errors.As(err, &he) {
		return he.Status == http.StatusTooManyRequests || he.Status >= 500
	}
	return true // network-level failure on a read-only call
}

func (c *Client) storageQuotaOnce(ctx context.Context, accessToken string) (*StorageQuota, error) {
	u := "https://www.googleapis.com/drive/v3/about?fields=storageQuota"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	start := time.Now()
	resp, err := c.HTTP.Do(req)
	if err != nil {
		c.record("about", 0, "", time.Since(start))
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	c.record("about", resp.StatusCode, string(body), time.Since(start))
	if resp.StatusCode != http.StatusOK {
		return nil, &HTTPError{Status: resp.StatusCode, Body: redact.Truncate(string(body), 300), RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	}
	var out struct {
		StorageQuota StorageQuota `json:"storageQuota"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	return &out.StorageQuota, nil
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

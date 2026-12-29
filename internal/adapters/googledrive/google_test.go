package googledrive

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TC-ADAPTER-*: FR1/FR2 OAuth helpers + FR3 storage retry (fake transport,
// no network). FR4 listing/streaming lives in drive_test.go.

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fakeClient(handler func(*http.Request) (*http.Response, error)) *Client {
	return &Client{ID: "cid-123", Secret: "shh-secret", HTTP: &http.Client{Transport: roundTripFunc(handler)}}
}

func respJSON(status int, body string) *http.Response {
	return &http.Response{
		StatusCode:    status,
		Status:        fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header:        http.Header{"Content-Type": {"application/json"}},
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
	}
}
func respBytes(status int, body []byte) *http.Response {
	return &http.Response{
		StatusCode:    status,
		Status:        fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header:        http.Header{},
		Body:          io.NopCloser(strings.NewReader(string(body))),
		ContentLength: int64(len(body)),
	}
}

func TestPKCEPairS256Correctness(t *testing.T) {
	v1, c1, err := PKCEPair()
	if err != nil {
		t.Fatal(err)
	}
	v2, c2, err := PKCEPair()
	if err != nil {
		t.Fatal(err)
	}
	if v1 == v2 || c1 == c2 {
		t.Fatal("pairs must be random per call")
	}
	// RFC 7636: challenge = BASE64URL(SHA256(verifier)), no padding.
	sum := sha256.Sum256([]byte(v1))
	want := base64.RawURLEncoding.EncodeToString(sum[:])
	if c1 != want {
		t.Fatalf("challenge = %q want %q", c1, want)
	}
	if strings.ContainsAny(v1+c1, "=+/") {
		t.Fatalf("must be url-safe unpadded: %q %q", v1, c1)
	}
	if len(v1) < 43 { // RFC minimum verifier length
		t.Fatalf("verifier too short: %d", len(v1))
	}
}

func TestRandomTokenLengthUniquenessURLSafe(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		tok, err := RandomToken(32)
		if err != nil {
			t.Fatal(err)
		}
		// 32 bytes raw-url-b64 = 43 chars.
		if len(tok) != 43 {
			t.Fatalf("len = %d (%q)", len(tok), tok)
		}
		if strings.ContainsAny(tok, "=+/") {
			t.Fatalf("not url-safe: %q", tok)
		}
		if seen[tok] {
			t.Fatal("collision")
		}
		seen[tok] = true
	}
	if tok, _ := RandomToken(0); tok != "" {
		t.Fatalf("0 bytes = %q", tok)
	}
	if tok, _ := RandomToken(12); len(tok) != 16 {
		t.Fatalf("12 bytes len = %d", len(tok))
	}
}

func TestAuthURLParamsAndExtras(t *testing.T) {
	c := New("cid-123", "secret")
	u := c.AuthURL("https://api.test/cb", []string{"openid", "email", "https://www.googleapis.com/auth/drive.readonly"}, "stateXYZ", "challengeABC", nil)
	parsed, err := url.Parse(u)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Scheme != "https" || parsed.Host != "accounts.google.com" || parsed.Path != "/o/oauth2/v2/auth" {
		t.Fatalf("url = %q", u)
	}
	q := parsed.Query()
	checks := map[string]string{
		"client_id":             "cid-123",
		"response_type":         "code",
		"redirect_uri":          "https://api.test/cb",
		"state":                 "stateXYZ",
		"code_challenge":        "challengeABC",
		"code_challenge_method": "S256",
	}
	for k, want := range checks {
		if q.Get(k) != want {
			t.Fatalf("%s = %q want %q", k, q.Get(k), want)
		}
	}
	if !strings.Contains(q.Get("scope"), "drive.readonly") || !strings.Contains(q.Get("scope"), "openid") {
		t.Fatalf("scope = %q", q.Get("scope"))
	}
	// Source intent / destination intent extras (FR2): offline + conditional prompt.
	u2 := c.AuthURL("https://api.test/cb", []string{"openid"}, "s", "ch", url.Values{
		"access_type": {"offline"}, "include_granted_scopes": {"true"}, "prompt": {"consent"},
	})
	q2, _ := url.Parse(u2)
	if q2.Query().Get("access_type") != "offline" || q2.Query().Get("prompt") != "consent" || q2.Query().Get("include_granted_scopes") != "true" {
		t.Fatalf("extras missing: %q", u2)
	}
	// Secret must never appear in an auth URL.
	if strings.Contains(u, "secret") {
		t.Fatal("client secret leaked into auth url")
	}
}

func TestExchangeSuccessSendsVerifierAndSecretServerSide(t *testing.T) {
	var gotForm url.Values
	var gotCT string
	c := fakeClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "oauth2.googleapis.com" || r.URL.Path != "/token" {
			t.Fatalf("unexpected url %s", r.URL)
		}
		b, _ := io.ReadAll(r.Body)
		gotForm, _ = url.ParseQuery(string(b))
		gotCT = r.Header.Get("Content-Type")
		return respJSON(200, `{"access_token":"at1","refresh_token":"rt1","expires_in":3600,"scope":"openid email","token_type":"Bearer"}`), nil
	})
	tr, err := c.Exchange(context.Background(), "code42", "https://api.test/cb", "verifierXYZ")
	if err != nil {
		t.Fatal(err)
	}
	if tr.AccessToken != "at1" || tr.RefreshToken != "rt1" || tr.ExpiresIn != 3600 {
		t.Fatalf("token = %+v", tr)
	}
	if gotForm.Get("grant_type") != "authorization_code" || gotForm.Get("code") != "code42" ||
		gotForm.Get("redirect_uri") != "https://api.test/cb" || gotForm.Get("code_verifier") != "verifierXYZ" ||
		gotForm.Get("client_id") != "cid-123" || gotForm.Get("client_secret") != "shh-secret" {
		t.Fatalf("form = %v", gotForm)
	}
	if gotCT != "application/x-www-form-urlencoded" {
		t.Fatalf("content-type = %q", gotCT)
	}
}

func TestRefreshAndTokenErrors(t *testing.T) {
	var grant string
	c := fakeClient(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		f, _ := url.ParseQuery(string(b))
		grant = f.Get("grant_type")
		if f.Get("refresh_token") != "rt-old" {
			t.Fatalf("refresh_token = %q", f.Get("refresh_token"))
		}
		return respJSON(200, `{"access_token":"at2","expires_in":3599,"scope":""}`), nil
	})
	tr, err := c.Refresh(context.Background(), "rt-old")
	if err != nil {
		t.Fatal(err)
	}
	if grant != "refresh_token" || tr.AccessToken != "at2" || tr.RefreshToken != "" {
		t.Fatalf("refresh = %+v grant=%q", tr, grant)
	}
	// invalid_grant (revoked / testing-mode expiry, FR2 E6) surfaces as HTTPError 400.
	bad := fakeClient(func(r *http.Request) (*http.Response, error) {
		return respJSON(400, `{"error":"invalid_grant","error_description":"Token has been expired or revoked."}`), nil
	})
	_, err = bad.Refresh(context.Background(), "rt-dead")
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != 400 {
		t.Fatalf("err = %v", err)
	}
}

func TestTokenEndpointBadJSONAndTransportError(t *testing.T) {
	badJSON := fakeClient(func(r *http.Request) (*http.Response, error) {
		return respJSON(200, `not json`), nil
	})
	if _, err := badJSON.Exchange(context.Background(), "c", "r", "v"); err == nil {
		t.Fatal("bad json must error")
	}
	boom := fakeClient(func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("dial boom")
	})
	if _, err := boom.Refresh(context.Background(), "rt"); err == nil {
		t.Fatal("transport error must propagate")
	}
	// HTTPError body: provider snippets are redacted (FR17 §3.2) and then
	// capped at 300 bytes. "error detail " is benign prose, so redaction is
	// a no-op and the cap is what the caller sees.
	long := fakeClient(func(r *http.Request) (*http.Response, error) {
		return respJSON(500, strings.Repeat("error detail ", 500)), nil
	})
	_, err := long.Refresh(context.Background(), "rt")
	var he *HTTPError
	want := strings.Repeat("error detail ", 500)[:300]
	if !errors.As(err, &he) || he.Body != want {
		t.Fatalf("truncate = %d %q err=%v", len(he.Body), he.Body, err)
	}
	if he.Error() != "google http 500: "+want {
		t.Fatalf("Error() = %q", he.Error())
	}
	// A body carrying a secret never reaches the error intact (FR17 E1).
	leaky := fakeClient(func(r *http.Request) (*http.Response, error) {
		return respJSON(500, `{"error":"invalid_grant","refresh_token":"`+strings.Repeat("s", 40)+`"}`), nil
	})
	_, err = leaky.Refresh(context.Background(), "rt")
	if !errors.As(err, &he) {
		t.Fatalf("leaky err = %v", err)
	}
	if strings.Contains(he.Body, strings.Repeat("s", 40)) || !strings.Contains(he.Body, "[REDACTED]") {
		t.Fatalf("Body not redacted = %q", he.Body)
	}
}

func TestRevokeSuccessAndFailure(t *testing.T) {
	var form url.Values
	ok := fakeClient(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		form, _ = url.ParseQuery(string(b))
		if r.URL.Path != "/revoke" {
			t.Fatalf("path = %s", r.URL.Path)
		}
		return respBytes(200, nil), nil
	})
	if err := ok.Revoke(context.Background(), "rt1"); err != nil {
		t.Fatal(err)
	}
	if form.Get("token") != "rt1" {
		t.Fatalf("revoke form = %v", form)
	}
	fail := fakeClient(func(r *http.Request) (*http.Response, error) { return respBytes(400, nil), nil })
	err := fail.Revoke(context.Background(), "rt1")
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != 400 {
		t.Fatalf("revoke err = %v", err)
	}
}

func TestUserInfoSubRequired(t *testing.T) {
	var authz string
	c := fakeClient(func(r *http.Request) (*http.Response, error) {
		authz = r.Header.Get("Authorization")
		if !strings.HasSuffix(r.URL.Path, "/v1/userinfo") {
			t.Fatalf("path = %s", r.URL.Path)
		}
		return respJSON(200, `{"sub":"sub-1","email":"a@b.c","name":"A B"}`), nil
	})
	ui, err := c.UserInfo(context.Background(), "at1")
	if err != nil {
		t.Fatal(err)
	}
	if ui.Sub != "sub-1" || ui.Email != "a@b.c" || ui.Name != "A B" || authz != "Bearer at1" {
		t.Fatalf("ui = %+v authz=%q", ui, authz)
	}
	// FR1 E5: no sub -> error (never fall back to email).
	noSub := fakeClient(func(r *http.Request) (*http.Response, error) {
		return respJSON(200, `{"email":"a@b.c"}`), nil
	})
	if _, err := noSub.UserInfo(context.Background(), "at"); err == nil {
		t.Fatal("missing sub must error")
	}
	unauth := fakeClient(func(r *http.Request) (*http.Response, error) { return respJSON(401, `{}`), nil })
	if _, err := unauth.UserInfo(context.Background(), "at"); err == nil {
		t.Fatal("401 must error")
	}
}

func TestAboutParsesUserAndQuota(t *testing.T) {
	c := fakeClient(func(r *http.Request) (*http.Response, error) {
		fields := r.URL.Query().Get("fields")
		// Drive v3 rejects rootFolderId / storageQuota subfield selections
		// (400 invalidParameter, verified live) — About must not ask for them.
		if strings.Contains(fields, "rootFolderId") || strings.Contains(fields, "storageQuota(") {
			t.Fatalf("fields = %q must not select rejected fields", fields)
		}
		if !strings.Contains(fields, "user") || !strings.Contains(fields, "storageQuota") {
			t.Fatalf("fields = %q", fields)
		}
		return respJSON(200, `{"user":{"displayName":"A","emailAddress":"a@b.c"},"storageQuota":{"limit":"15","usage":"5","usageInDrive":"4","usageInTrash":"1"}}`), nil
	})
	ab, err := c.About(context.Background(), "at")
	if err != nil {
		t.Fatal(err)
	}
	if ab.User.Email != "a@b.c" || ab.StorageQuota.Limit != "15" || ab.StorageQuota.Usage != "5" {
		t.Fatalf("about = %+v", ab)
	}
}

func TestRootFolderIDViaFilesGetRoot(t *testing.T) {
	c := fakeClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/drive/v3/files/root" {
			t.Fatalf("path = %s", r.URL.Path)
		}
		return respJSON(200, `{"id":"ROOT1","name":"My Drive","mimeType":"application/vnd.google-apps.folder","ownedByMe":true}`), nil
	})
	id, err := c.RootFolderID(context.Background(), "at")
	if err != nil || id != "ROOT1" {
		t.Fatalf("root = %q err=%v", id, err)
	}
}

func TestGetStorageQuotaRetriesTransientOnly(t *testing.T) {
	// 500 then 200 -> success after bounded retry (FR3 E7).
	var n atomic.Int32
	flaky := fakeClient(func(r *http.Request) (*http.Response, error) {
		if n.Add(1) == 1 {
			return respJSON(500, "{}"), nil
		}
		return respJSON(200, `{"storageQuota":{"limit":"-1","usage":"10"}}`), nil
	})
	q, err := flaky.GetStorageQuota(context.Background(), "at")
	if err != nil || q.Limit != "-1" || q.Usage != "10" {
		t.Fatalf("q=%+v err=%v calls=%d", q, err, n.Load())
	}
	if n.Load() != 2 {
		t.Fatalf("calls = %d", n.Load())
	}
	// 429 retried; 401/403/404 NOT retried (caller classifies, FR3 E6).
	for _, status := range []int{401, 403, 404, 400} {
		var m atomic.Int32
		c := fakeClient(func(r *http.Request) (*http.Response, error) {
			m.Add(1)
			return respJSON(status, "{}"), nil
		})
		_, err := c.GetStorageQuota(context.Background(), "at")
		var he *HTTPError
		if !errors.As(err, &he) || he.Status != status {
			t.Fatalf("status %d err = %v", status, err)
		}
		if m.Load() != 1 {
			t.Fatalf("status %d calls = %d (must not retry)", status, m.Load())
		}
	}
	// Persistent 503 -> exactly 3 attempts then error.
	var p atomic.Int32
	down := fakeClient(func(r *http.Request) (*http.Response, error) {
		p.Add(1)
		return respJSON(503, "{}"), nil
	})
	if _, err := down.GetStorageQuota(context.Background(), "at"); err == nil {
		t.Fatal("persistent 503 must error")
	}
	if p.Load() != 3 {
		t.Fatalf("attempts = %d want 3", p.Load())
	}
}

func TestGetStorageQuotaContextCancelDuringBackoff(t *testing.T) {
	c := fakeClient(func(r *http.Request) (*http.Response, error) { return respJSON(500, "{}"), nil })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.GetStorageQuota(ctx, "at")
	// First attempt may already fail with ctx error from fake ignoring ctx;
	// either way it must terminate quickly with an error.
	if err == nil {
		t.Fatal("cancelled ctx must error")
	}
}

func TestTruncateAndNewDefaults(t *testing.T) {
	if truncate("abc", 10) != "abc" || truncate("abcdef", 3) != "abc" || truncate("", 5) != "" {
		t.Fatal("truncate wrong")
	}
	c := New("i", "s")
	if c.HTTP == nil || c.HTTP.Timeout != 30*time.Second {
		t.Fatalf("New client = %+v", c.HTTP)
	}
	// JSON tags sanity for token response incl. empty optional fields.
	var tr TokenResponse
	if err := json.Unmarshal([]byte(`{"access_token":"a"}`), &tr); err != nil || tr.AccessToken != "a" || tr.RefreshToken != "" {
		t.Fatalf("token json = %+v %v", tr, err)
	}
	var he HTTPError
	if he.Error() == "" {
		t.Fatal("HTTPError.Error empty")
	}
}

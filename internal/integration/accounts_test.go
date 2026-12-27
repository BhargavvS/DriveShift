package integration

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"

	"driveshift/internal/accounts"
	"driveshift/internal/adapters/googledrive"
)

// TC-IT-ACCT-*: FR2 connect/upsert/token-lifecycle/validate/disconnect.

func connectStart(t *testing.T, e *env, token, body string) (loc string, q url.Values) {
	t.Helper()
	rec := e.do(t, "POST", "/api/v1/accounts/google/connect", token, []byte(body))
	if rec.Code != 302 {
		t.Fatalf("connect start = %d %q", rec.Code, rec.Body.String())
	}
	loc = rec.Header().Get("Location")
	return loc, locQuery(t, loc)
}

func TestIntegrationConnectFlowAndPromptConsentMatrix(t *testing.T) {
	e := setup(t)
	u := e.seedUser(t, "sub-owner", "owner@example.com", "Owner")
	tok := e.seedSession(t, u.ID)
	// Bad role / bad JSON -> 400 VALIDATION_ERROR (no state created).
	for _, body := range []string{`{"role":"admin"}`, `{"role":""}`, `not-json`, `{}`} {
		rec := e.do(t, "POST", "/api/v1/accounts/google/connect", tok, []byte(body))
		if rec.Code != 400 || errCode(t, rec) != "VALIDATION_ERROR" {
			t.Fatalf("body %q = %d %q", body, rec.Code, rec.Body.String())
		}
	}
	// Wrong Origin -> 403 before handler.
	rec := e.doFull(t, "POST", "/api/v1/accounts/google/connect", tok, []byte(`{"role":"source"}`), map[string]string{"Origin": "http://evil.test"})
	if rec.Code != 403 {
		t.Fatalf("evil origin connect = %d", rec.Code)
	}
	// First connect (source intent): offline + prompt=consent + readonly scope only.
	_, q := connectStart(t, e, tok, `{"role":"source"}`)
	if q.Get("access_type") != "offline" || q.Get("include_granted_scopes") != "true" {
		t.Fatalf("connect params = %v", q)
	}
	if q.Get("prompt") != "consent" {
		t.Fatalf("first connect must force consent (refresh token needed): %v", q)
	}
	if !strings.Contains(q.Get("scope"), "drive.readonly") || strings.Contains(q.Get("scope"), "drive.file") {
		t.Fatalf("source intent scope = %q", q.Get("scope"))
	}
	state := q.Get("state")
	// Complete the flow as Google user g-alice.
	e.fake.seedCode("code-conn1", fakeUser{Sub: "gsub-alice", Email: "alice@gmail.com", Name: "Alice G"})
	e.fake.mu.Lock()
	e.fake.exchangeScope = scopeRO
	e.fake.mu.Unlock()
	rec = e.do(t, "GET", "/api/v1/accounts/google/callback?code=code-conn1&state="+url.QueryEscape(state), tok, nil)
	if rec.Code != 302 || rec.Header().Get("Location") != "http://frontend.test/dashboard#accounts" {
		t.Fatalf("connect callback = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	// Account listed with derived capability, no token material anywhere (D-07).
	rec = e.do(t, "GET", "/api/v1/accounts", tok, nil)
	body := rec.Body.String()
	for _, leak := range []string{"at-code-conn1", "rt-code-conn1", "csecret"} {
		if strings.Contains(body, leak) {
			t.Fatalf("token leaked in accounts list: %q", body)
		}
	}
	items := mustJSON(t, rec)["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v", items)
	}
	acc := items[0].(map[string]any)
	if acc["email"] != "alice@gmail.com" || acc["status"] != "ACTIVE" || acc["canSource"] != true || acc["canDestination"] != false {
		t.Fatalf("account = %v", acc)
	}
	if _, hasSub := acc["providerSubject"]; hasSub {
		t.Fatalf("providerSubject must not serialize: %v", acc)
	}
	accID := acc["id"].(string)
	// Routine reconnect, same scopes, stored refresh present -> NO prompt (FR2 §3.3 rule 2).
	_, q = connectStart(t, e, tok, fmt.Sprintf(`{"role":"source","reconnectAccountId":%q}`, accID))
	if q.Get("prompt") == "consent" {
		t.Fatalf("routine reconnect must not force consent: %v", q)
	}
	// Scope upgrade (destination intent on a readonly row) -> prompt=consent.
	_, q = connectStart(t, e, tok, fmt.Sprintf(`{"role":"destination","reconnectAccountId":%q}`, accID))
	if q.Get("prompt") != "consent" {
		t.Fatalf("scope upgrade must force consent: %v", q)
	}
	if !strings.Contains(q.Get("scope"), "drive.file") {
		t.Fatalf("destination intent scope = %q", q.Get("scope"))
	}
	// REAUTH_REQUIRED row reconnect -> prompt=consent.
	e.exec(t, "UPDATE connected_accounts SET status='REAUTH_REQUIRED' WHERE id=$1", accID)
	_, q = connectStart(t, e, tok, fmt.Sprintf(`{"role":"source","reconnectAccountId":%q}`, accID))
	if q.Get("prompt") != "consent" {
		t.Fatalf("REAUTH reconnect must force consent: %v", q)
	}
	// Explicit forceConsent always prompts.
	_, q = connectStart(t, e, tok, `{"role":"source","forceConsent":true}`)
	if q.Get("prompt") != "consent" {
		t.Fatalf("forceConsent must prompt: %v", q)
	}
	// ReconnectAccountId of another user -> 404.
	other := e.seedUser(t, "sub-other", "other@example.com", "Other")
	otherAcc, _, _ := e.seedAccount(t, other.ID, "gsub-other", "other@gmail.com", scopeRO)
	rec = e.do(t, "POST", "/api/v1/accounts/google/connect", tok, []byte(fmt.Sprintf(`{"role":"source","reconnectAccountId":%q}`, otherAcc.ID)))
	if rec.Code != 404 {
		t.Fatalf("foreign reconnectAccountId = %d %q", rec.Code, rec.Body.String())
	}
}

func TestIntegrationConnectCallbackGuards(t *testing.T) {
	e := setup(t)
	u1 := e.seedUser(t, "sub-u1", "u1@example.com", "U1")
	u2 := e.seedUser(t, "sub-u2", "u2@example.com", "U2")
	tok1 := e.seedSession(t, u1.ID)
	tok2 := e.seedSession(t, u2.ID)
	_, q := connectStart(t, e, tok1, `{"role":"source"}`)
	state := q.Get("state")
	e.fake.seedCode("code-x", fakeUser{Sub: "gsub-x", Email: "x@gmail.com", Name: "X"})
	e.fake.mu.Lock()
	e.fake.exchangeScope = scopeRO
	e.fake.mu.Unlock()
	// Callback under a DIFFERENT user's session: state binds u1 -> fail closed.
	rec := e.do(t, "GET", "/api/v1/accounts/google/callback?code=code-x&state="+url.QueryEscape(state), tok2, nil)
	if !strings.Contains(rec.Header().Get("Location"), "oauth_state_invalid") {
		t.Fatalf("cross-user callback = %q", rec.Header().Get("Location"))
	}
	if n := e.queryInt(t, "SELECT count(*) FROM connected_accounts WHERE user_id=$1", u2.ID); n != 0 {
		t.Fatalf("u2 got an account from u1's flow: %d", n)
	}
	// The mismatched attempt CONSUMED the one-time state (validate+consume
	// precedes the user check, FR2 §3.3 rule 3): even the correct user must
	// restart the connect flow now — fail-closed by design.
	rec = e.do(t, "GET", "/api/v1/accounts/google/callback?code=code-x&state="+url.QueryEscape(state), tok1, nil)
	if !strings.Contains(rec.Header().Get("Location"), "oauth_state_invalid") {
		t.Fatalf("burned state for correct user = %q want oauth_state_invalid", rec.Header().Get("Location"))
	}
	// Restarted flow completes normally.
	_, q = connectStart(t, e, tok1, `{"role":"source"}`)
	state = q.Get("state")
	e.fake.seedCode("code-x2", fakeUser{Sub: "gsub-x", Email: "x@gmail.com", Name: "X"})
	rec = e.do(t, "GET", "/api/v1/accounts/google/callback?code=code-x2&state="+url.QueryEscape(state), tok1, nil)
	if !strings.Contains(rec.Header().Get("Location"), "dashboard#accounts") {
		t.Fatalf("valid callback = %q", rec.Header().Get("Location"))
	}
	rec = e.do(t, "GET", "/api/v1/accounts/google/callback?code=code-x&state="+url.QueryEscape(state), tok1, nil)
	if !strings.Contains(rec.Header().Get("Location"), "oauth_state_invalid") {
		t.Fatalf("replayed callback = %q", rec.Header().Get("Location"))
	}
	if n := e.queryInt(t, "SELECT count(*) FROM connected_accounts WHERE user_id=$1", u1.ID); n != 1 {
		t.Fatalf("u1 accounts = %d want exactly 1", n)
	}
	// Consent denied at Google.
	_, q = connectStart(t, e, tok1, `{"role":"destination"}`)
	rec = e.do(t, "GET", "/api/v1/accounts/google/callback?error=access_denied&state="+url.QueryEscape(q.Get("state")), tok1, nil)
	if !strings.Contains(rec.Header().Get("Location"), "oauth_denied") {
		t.Fatalf("denied = %q", rec.Header().Get("Location"))
	}
}

func TestIntegrationUpsertConnectedRules(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	u1 := e.seedUser(t, "sub-p1", "p1@example.com", "P1")
	u2 := e.seedUser(t, "sub-p2", "p2@example.com", "P2")
	// New row without refresh token -> hard error (no half-usable account, E4).
	_, err := e.acctSvc.UpsertConnected(ctx, u1.ID, "gsub-z", "z@gmail.com", "Z", &googledrive.TokenResponse{
		AccessToken: "at-z", RefreshToken: "", ExpiresIn: 3600, Scope: scopeRO,
	})
	if err == nil {
		t.Fatal("new row without refresh token must error")
	}
	if n := e.queryInt(t, "SELECT count(*) FROM connected_accounts"); n != 0 {
		t.Fatalf("half-usable row stored: %d", n)
	}
	acc, at1, _ := e.seedAccount(t, u1.ID, "gsub-z", "z@gmail.com", scopeRO)
	// Reconnect same user+sub, Google omits refresh token: stored one kept (E4),
	// scopes union (upgrade to destination), email updated, same UUID.
	e.counter++
	acc2, err := e.acctSvc.UpsertConnected(ctx, u1.ID, "gsub-z", "z2@gmail.com", "Z2", &googledrive.TokenResponse{
		AccessToken: "at-z-new", RefreshToken: "", ExpiresIn: 3600, Scope: "openid https://www.googleapis.com/auth/drive.file",
	})
	if err != nil {
		t.Fatalf("reconnect upgrade: %v", err)
	}
	if acc2.ID != acc.ID || acc2.Email != "z2@gmail.com" {
		t.Fatalf("reconnect identity = %+v vs %+v", acc2, acc)
	}
	if !acc2.CanSource || !acc2.CanDestination {
		t.Fatalf("union caps must both be true (FR2 E15): %+v scopes=%v", acc2, acc2.GrantedScopes)
	}
	// Stored refresh still the ORIGINAL (kept) — expire access token and let
	// the service refresh with it through fake Google.
	e.exec(t, "UPDATE connected_accounts SET token_expires_at = now() - interval '1 minute' WHERE id=$1", acc.ID)
	e.fake.mu.Lock()
	e.fake.registerTokens("at-z-new", "", fakeUser{Sub: "gsub-z", Email: "z2@gmail.com", Name: "Z2"}) // refresh mapping kept from seedAccount rt
	e.fake.mu.Unlock()
	// seedAccount registered rt = rt-gsub-z-<n>; Ensure must use it and succeed.
	before := e.fake.refreshCalls
	tok, err := e.acctSvc.EnsureAccessToken(ctx, u1.ID, acc.ID)
	if err != nil || tok == "" || tok == at1 {
		t.Fatalf("refresh with kept token = %q,%v (calls delta check next)", tok, err)
	}
	if e.fake.refreshCalls != before+1 {
		t.Fatalf("expected exactly one refresh call, delta=%d", e.fake.refreshCalls-before)
	}
	// Same Google sub connected by a DIFFERENT DriveShift user: separate row,
	// independent tokens (FR2 §3.4 example ACC001/ACC002).
	accOther, atOther, _ := e.seedAccount(t, u2.ID, "gsub-z", "z@gmail.com", scopeRO)
	if accOther.ID == acc.ID {
		t.Fatal("per-user rows must have distinct UUIDs")
	}
	// Overwriting u2's row must not touch u1's tokens.
	if _, err := e.acctSvc.UpsertConnected(ctx, u2.ID, "gsub-z", "z@gmail.com", "Z", &googledrive.TokenResponse{
		AccessToken: atOther + "-v2", RefreshToken: "rt-other-v2", ExpiresIn: 3600, Scope: scopeRO,
	}); err != nil {
		t.Fatal(err)
	}
	tokAfter, err := e.acctSvc.EnsureAccessToken(ctx, u1.ID, acc.ID)
	if err != nil || tokAfter == atOther+"-v2" {
		t.Fatalf("u1 token clobbered by u2 reconnect: %q %v", tokAfter, err)
	}
}

func TestIntegrationEnsureAccessTokenLifecycle(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	u := e.seedUser(t, "sub-life", "life@example.com", "Life")
	acc, at, rt := e.seedAccount(t, u.ID, "gsub-life", "life@gmail.com", scopeRO)
	// Fresh token: decrypted locally, zero Google refresh calls.
	tok, err := e.acctSvc.EnsureAccessToken(ctx, u.ID, acc.ID)
	if err != nil || tok != at {
		t.Fatalf("fresh token = %q,%v", tok, err)
	}
	if e.fake.refreshCalls != 0 {
		t.Fatalf("fresh token triggered refresh: %d", e.fake.refreshCalls)
	}
	// Expiring within 60s leeway -> refresh; rotated refresh token persisted.
	e.exec(t, "UPDATE connected_accounts SET token_expires_at = now() + interval '30 seconds' WHERE id=$1", acc.ID)
	tok2, err := e.acctSvc.EnsureAccessToken(ctx, u.ID, acc.ID)
	if err != nil || tok2 == at {
		t.Fatalf("refreshed = %q,%v", tok2, err)
	}
	if e.fake.lastRefreshToken != rt {
		t.Fatalf("refresh presented %q want stored %q", e.fake.lastRefreshToken, rt)
	}
	// Second cycle must present the ROTATED refresh token.
	e.exec(t, "UPDATE connected_accounts SET token_expires_at = now() - interval '1 minute' WHERE id=$1", acc.ID)
	if _, err := e.acctSvc.EnsureAccessToken(ctx, u.ID, acc.ID); err != nil {
		t.Fatal(err)
	}
	if e.fake.lastRefreshToken == rt {
		t.Fatalf("rotated refresh token was not persisted (still presenting old %q)", rt)
	}
	// Refresh returns no new refresh token (routine case): stored one kept,
	// so the NEXT cycle presents the same refresh token again.
	e.fake.mu.Lock()
	e.fake.refreshNoNew = true
	e.fake.mu.Unlock()
	e.exec(t, "UPDATE connected_accounts SET token_expires_at = now() - interval '1 minute' WHERE id=$1", acc.ID)
	if _, err := e.acctSvc.EnsureAccessToken(ctx, u.ID, acc.ID); err != nil {
		t.Fatal(err)
	}
	kept := e.fake.lastRefreshToken // token presented in the no-new-refresh cycle
	e.exec(t, "UPDATE connected_accounts SET token_expires_at = now() - interval '1 minute' WHERE id=$1", acc.ID)
	if _, err := e.acctSvc.EnsureAccessToken(ctx, u.ID, acc.ID); err != nil {
		t.Fatal(err)
	}
	if e.fake.lastRefreshToken != kept {
		t.Fatalf("kept refresh token changed: %q vs %q", e.fake.lastRefreshToken, kept)
	}
	e.fake.mu.Lock()
	e.fake.refreshNoNew = false
	e.fake.mu.Unlock()
	// invalid_grant (revoked / testing-mode 7-day expiry, FR2 E6): REAUTH_REQUIRED,
	// no retry loop (exactly one Google call for the failed attempt).
	e.fake.mu.Lock()
	e.fake.refreshStatus = 400
	e.fake.mu.Unlock()
	e.exec(t, "UPDATE connected_accounts SET token_expires_at = now() - interval '1 minute' WHERE id=$1", acc.ID)
	callsBefore := e.fake.refreshCalls
	if _, err := e.acctSvc.EnsureAccessToken(ctx, u.ID, acc.ID); !errors.Is(err, accounts.ErrReauthRequired) {
		t.Fatalf("dead refresh err = %v", err)
	}
	if e.fake.refreshCalls != callsBefore+1 {
		t.Fatal("dead refresh must be attempted exactly once per call (no loop)")
	}
	if st := e.queryString(t, "SELECT status FROM connected_accounts WHERE id=$1", acc.ID); st != "REAUTH_REQUIRED" {
		t.Fatalf("status after invalid_grant = %q", st)
	}
	e.fake.mu.Lock()
	e.fake.refreshStatus = 0
	e.fake.mu.Unlock()
	// Tampered access ciphertext (fresh expiry) -> REAUTH_REQUIRED fail-closed.
	acc2, _, _ := e.seedAccount(t, u.ID, "gsub-life2", "life2@gmail.com", scopeRO)
	e.exec(t, "UPDATE connected_accounts SET encrypted_access_token = (SELECT decode('deadbeef','hex') || substring(encrypted_access_token from 13)) WHERE id=$1", acc2.ID)
	if _, err := e.acctSvc.EnsureAccessToken(ctx, u.ID, acc2.ID); !errors.Is(err, accounts.ErrReauthRequired) {
		t.Fatalf("tampered access err = %v", err)
	}
	if st := e.queryString(t, "SELECT status FROM connected_accounts WHERE id=$1", acc2.ID); st != "REAUTH_REQUIRED" {
		t.Fatalf("tamper status = %q", st)
	}
	// Missing refresh token + expired access -> REAUTH_REQUIRED.
	acc3, _, _ := e.seedAccount(t, u.ID, "gsub-life3", "life3@gmail.com", scopeRO)
	e.exec(t, "UPDATE connected_accounts SET encrypted_refresh_token=NULL, token_expires_at=now()-interval '1 minute' WHERE id=$1", acc3.ID)
	if _, err := e.acctSvc.EnsureAccessToken(ctx, u.ID, acc3.ID); !errors.Is(err, accounts.ErrReauthRequired) {
		t.Fatalf("no-refresh err = %v", err)
	}
	// Cross-user access: another user's account id -> ErrNotFound (404 seam).
	other := e.seedUser(t, "sub-life-other", "lo@example.com", "LO")
	if _, err := e.acctSvc.EnsureAccessToken(ctx, other.ID, acc.ID); !errors.Is(err, accounts.ErrNotFound) {
		t.Fatalf("cross-user ensure err = %v", err)
	}
}

func TestIntegrationEnsureAccessTokenSingleFlight(t *testing.T) {
	e := setup(t)
	u := e.seedUser(t, "sub-flight", "flight@example.com", "Flight")
	acc, _, _ := e.seedAccount(t, u.ID, "gsub-flight", "flight@gmail.com", scopeRO)
	e.exec(t, "UPDATE connected_accounts SET token_expires_at = now() - interval '1 minute' WHERE id=$1", acc.ID)
	const n = 16
	var wg sync.WaitGroup
	toks := make([]string, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			toks[i], errs[i] = e.acctSvc.EnsureAccessToken(context.Background(), u.ID, acc.ID)
		}(i)
	}
	wg.Wait()
	for i := range toks {
		if errs[i] != nil {
			t.Fatalf("goroutine %d err = %v", i, errs[i])
		}
		if toks[i] != toks[0] {
			t.Fatalf("goroutine %d got different token %q vs %q", i, toks[i], toks[0])
		}
	}
	if e.fake.refreshCalls != 1 {
		t.Fatalf("single-flight violated: %d Google refresh calls for %d concurrent callers (FR2 E7)", e.fake.refreshCalls, n)
	}
}

func TestIntegrationValidateEndpoint(t *testing.T) {
	e := setup(t)
	u := e.seedUser(t, "sub-val", "val@example.com", "Val")
	tok := e.seedSession(t, u.ID)
	acc, at, _ := e.seedAccount(t, u.ID, "gsub-val", "val@gmail.com", scopeRO)
	// Healthy -> ACTIVE + validatedAt, truthful.
	rec := e.do(t, "POST", "/api/v1/accounts/"+acc.ID+"/validate", tok, []byte(`{}`))
	if rec.Code != 200 {
		t.Fatalf("validate = %d %q", rec.Code, rec.Body.String())
	}
	m := mustJSON(t, rec)
	if m["status"] != "ACTIVE" || m["validatedAt"] == nil || m["accountId"] != acc.ID {
		t.Fatalf("validate body = %v", m)
	}
	if n := e.queryInt(t, "SELECT count(*) FROM connected_accounts WHERE id=$1 AND last_validated_at IS NOT NULL", acc.ID); n != 1 {
		t.Fatal("last_validated_at not stamped")
	}
	// Expired access token: validate refreshes transparently then succeeds.
	e.exec(t, "UPDATE connected_accounts SET token_expires_at = now() - interval '1 minute' WHERE id=$1", acc.ID)
	rec = e.do(t, "POST", "/api/v1/accounts/"+acc.ID+"/validate", tok, []byte(`{}`))
	if rec.Code != 200 || mustJSON(t, rec)["status"] != "ACTIVE" {
		t.Fatalf("refresh-validate = %d %q", rec.Code, rec.Body.String())
	}
	// Google about fails (403 by token): truthful REAUTH_REQUIRED with reason, still 200.
	e.fake.mu.Lock()
	e.fake.aboutStatusByTok[at] = 403
	e.fake.mu.Unlock()
	// Note: token was refreshed above, so register the failure generally by
	// failing About for the refreshed token too: use a fresh account instead.
	acc2, at2, _ := e.seedAccount(t, u.ID, "gsub-val2", "val2@gmail.com", scopeRO)
	e.fake.mu.Lock()
	e.fake.aboutStatusByTok[at2] = 500
	e.fake.mu.Unlock()
	rec = e.do(t, "POST", "/api/v1/accounts/"+acc2.ID+"/validate", tok, []byte(`{}`))
	if rec.Code != 200 {
		t.Fatalf("dead-validate = %d %q", rec.Code, rec.Body.String())
	}
	m = mustJSON(t, rec)
	if m["status"] != "REAUTH_REQUIRED" || m["reason"] == nil {
		t.Fatalf("dead-validate body = %v", m)
	}
	// Dead refresh token -> REAUTH_REQUIRED (200), not 502 (apiDesign §3 validate).
	acc3, _, _ := e.seedAccount(t, u.ID, "gsub-val3", "val3@gmail.com", scopeRO)
	e.fake.mu.Lock()
	e.fake.refreshStatus = 400
	e.fake.mu.Unlock()
	e.exec(t, "UPDATE connected_accounts SET token_expires_at = now() - interval '1 minute' WHERE id=$1", acc3.ID)
	rec = e.do(t, "POST", "/api/v1/accounts/"+acc3.ID+"/validate", tok, []byte(`{}`))
	if rec.Code != 200 || mustJSON(t, rec)["status"] != "REAUTH_REQUIRED" {
		t.Fatalf("dead-refresh validate = %d %q", rec.Code, rec.Body.String())
	}
	e.fake.mu.Lock()
	e.fake.refreshStatus = 0
	e.fake.mu.Unlock()
}

func TestIntegrationDisconnectRules(t *testing.T) {
	e := setup(t)
	u := e.seedUser(t, "sub-dis", "dis@example.com", "Dis")
	tok := e.seedSession(t, u.ID)
	src, _, _ := e.seedAccount(t, u.ID, "gsub-dis-src", "src@gmail.com", scopeRO)
	dst, _, _ := e.seedAccount(t, u.ID, "gsub-dis-dst", "dst@gmail.com", scopeFile)
	// Missing confirm -> 400.
	rec := e.do(t, "DELETE", "/api/v1/accounts/"+src.ID, tok, []byte(`{}`))
	if rec.Code != 400 || errCode(t, rec) != "VALIDATION_ERROR" {
		t.Fatalf("no-confirm disconnect = %d %q", rec.Code, rec.Body.String())
	}
	// Active migration referencing src blocks disconnect (FR2 §3.7 rule 1).
	migID := seedMigrationRow(t, e, u.ID, src.ID, dst.ID, "PRESERVE", "QUEUED")
	rec = e.do(t, "DELETE", "/api/v1/accounts/"+src.ID, tok, []byte(`{"confirm":true}`))
	if rec.Code != 409 || errCode(t, rec) != "STATE_CONFLICT" {
		t.Fatalf("active-migration disconnect = %d %q", rec.Code, rec.Body.String())
	}
	// Also blocks via destination linkage.
	rec = e.do(t, "DELETE", "/api/v1/accounts/"+dst.ID, tok, []byte(`{"confirm":true}`))
	if rec.Code != 409 {
		t.Fatalf("dst active-migration disconnect = %d", rec.Code)
	}
	// Migration reaches terminal state -> disconnect succeeds, tokens cleared.
	e.exec(t, "UPDATE migrations SET status='CANCELLED' WHERE id=$1", migID)
	rec = e.do(t, "DELETE", "/api/v1/accounts/"+src.ID, tok, []byte(`{"confirm":true}`))
	if rec.Code != 200 {
		t.Fatalf("disconnect = %d %q", rec.Code, rec.Body.String())
	}
	m := mustJSON(t, rec)
	if m["status"] != "DISCONNECTED" {
		t.Fatalf("disconnect body = %v", m)
	}
	var hasTok bool
	_ = e.acctSvc.Pool.QueryRow(context.Background(),
		"SELECT encrypted_access_token IS NOT NULL OR encrypted_refresh_token IS NOT NULL FROM connected_accounts WHERE id=$1", src.ID).Scan(&hasTok)
	if hasTok {
		t.Fatal("tokens not cleared on disconnect")
	}
	// Idempotent second disconnect (E12).
	rec = e.do(t, "DELETE", "/api/v1/accounts/"+src.ID, tok, []byte(`{"confirm":true}`))
	if rec.Code != 200 {
		t.Fatalf("second disconnect = %d", rec.Code)
	}
	// Disconnected account cannot mint tokens / be used as source anymore.
	if _, err := e.acctSvc.EnsureAccessToken(context.Background(), u.ID, src.ID); !errors.Is(err, accounts.ErrReauthRequired) {
		t.Fatalf("disconnected ensure err = %v", err)
	}
	// Google revoke failure does not block local disconnect (E11).
	e.fake.mu.Lock()
	e.fake.revokeStatus = 500
	e.fake.mu.Unlock()
	rec = e.do(t, "DELETE", "/api/v1/accounts/"+dst.ID, tok, []byte(`{"confirm":true}`))
	if rec.Code != 200 {
		t.Fatalf("revoke-fail disconnect = %d %q", rec.Code, rec.Body.String())
	}
	e.fake.mu.Lock()
	e.fake.revokeStatus = 0
	e.fake.mu.Unlock()
	// Reconnect reactivates the SAME row/UUID (FR2 §3.7 rule 3).
	reconnected, err := e.acctSvc.UpsertConnected(context.Background(), u.ID, "gsub-dis-src", "src@gmail.com", "Src", &googledrive.TokenResponse{
		AccessToken: "at-reconnected", RefreshToken: "rt-reconnected", ExpiresIn: 3600, Scope: scopeRO,
	})
	if err != nil {
		t.Fatal(err)
	}
	if reconnected.ID != src.ID || reconnected.Status != "ACTIVE" {
		t.Fatalf("reconnected = %+v want same id ACTIVE", reconnected)
	}
}

// seedMigrationRow inserts a minimal migrations row (FKs: src/dst accounts of
// the same user, distinct accounts) and returns its ID.
func seedMigrationRow(t *testing.T, e *env, userID, srcID, dstID, mode, status string) string {
	t.Helper()
	var id string
	err := e.acctSvc.Pool.QueryRow(context.Background(), `
		INSERT INTO migrations(user_id, source_account_id, destination_account_id,
			destination_folder_id, folder_structure, status)
		VALUES($1,$2,$3,'DROOT',$4,$5) RETURNING id::text`, userID, srcID, dstID, mode, status).Scan(&id)
	if err != nil {
		t.Fatalf("seed migration: %v", err)
	}
	return id
}

package integration

import (
	"context"
	"errors"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"driveshift/internal/auth"
)

// TC-IT-AUTH-*: FR1 sign-in/session/state against real Postgres + fake Google.

func locQuery(t *testing.T, loc string) url.Values {
	t.Helper()
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("bad redirect %q: %v", loc, err)
	}
	return u.Query()
}

func TestIntegrationSignInRoundTripAndMe(t *testing.T) {
	e := setup(t)
	// Start sign-in (FR1 §3.2): identity scopes only, PKCE S256, one-time state.
	rec := e.do(t, "GET", "/api/v1/auth/login?returnTo=/dashboard", "", nil)
	if rec.Code != 302 {
		t.Fatalf("login start = %d %q", rec.Code, rec.Body.String())
	}
	loc := rec.Header().Get("Location")
	q := locQuery(t, loc)
	if !strings.HasPrefix(loc, "https://accounts.google.com/") {
		t.Fatalf("redirect = %q", loc)
	}
	scope := q.Get("scope")
	if strings.Contains(scope, "drive") || strings.Contains(scope, "offline") {
		t.Fatalf("sign-in must request identity scopes only, got %q", scope)
	}
	for _, want := range []string{"openid", "profile", "email"} {
		if !strings.Contains(scope, want) {
			t.Fatalf("scope %q missing %s", scope, want)
		}
	}
	if q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" || q.Get("state") == "" {
		t.Fatalf("pkce/state missing: %q", loc)
	}
	// Raw state must not be stored (only hash).
	state := q.Get("state")
	storedHash := e.queryString(t, "SELECT state_hash FROM oauth_states LIMIT 1")
	if storedHash == state || len(storedHash) != 64 {
		t.Fatalf("state stored raw/wrong: len=%d", len(storedHash))
	}
	// Google consents; callback exchanges code server-side and issues cookie.
	e.fake.seedCode("code-signin-1", fakeUser{Sub: "sub-alice", Email: "alice@example.com", Name: "Alice"})
	rec = e.do(t, "GET", "/api/v1/auth/google/callback?code=code-signin-1&state="+url.QueryEscape(state), "", nil)
	if rec.Code != 302 {
		t.Fatalf("callback = %d %q", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Location"); got != "http://frontend.test/dashboard" {
		t.Fatalf("callback lands %q want frontend/dashboard", got)
	}
	cookie := rec.Header().Get("Set-Cookie")
	for _, want := range []string{"driveshift_session=ds_sess_", "HttpOnly", "SameSite=Lax", "Path=/"} {
		if !strings.Contains(cookie, want) {
			t.Fatalf("cookie %q missing %q", cookie, want)
		}
	}
	if strings.Contains(cookie, "at-code-signin-1") || strings.Contains(rec.Header().Get("Location"), "at-") {
		t.Fatal("google token leaked to browser (D-07)")
	}
	rawToken := ""
	for _, c := range rec.Result().Cookies() {
		if c.Name == "driveshift_session" {
			rawToken = c.Value
		}
	}
	if rawToken == "" {
		t.Fatal("no session cookie parsed")
	}
	// DB stores hash only.
	dbHash := e.queryString(t, "SELECT token_hash FROM sessions LIMIT 1")
	if dbHash == rawToken {
		t.Fatal("session token stored raw (FR1 step 6)")
	}
	// /me works with the cookie; exactly one user row per sub.
	rec = e.do(t, "GET", "/api/v1/me", rawToken, nil)
	if rec.Code != 200 {
		t.Fatalf("me = %d %q", rec.Code, rec.Body.String())
	}
	me := mustJSON(t, rec)
	if me["email"] != "alice@example.com" || me["displayName"] != "Alice" || me["id"] == "" {
		t.Fatalf("me = %v", me)
	}
	if n := e.queryInt(t, "SELECT count(*) FROM users"); n != 1 {
		t.Fatalf("users = %d want 1", n)
	}
}

func TestIntegrationSignInReplayExpiredDeniedAndBadCode(t *testing.T) {
	e := setup(t)
	start := func() string {
		rec := e.do(t, "GET", "/api/v1/auth/login", "", nil)
		return locQuery(t, rec.Header().Get("Location")).Get("state")
	}
	e.fake.seedCode("code-ok", fakeUser{Sub: "sub-bob", Email: "bob@example.com", Name: "Bob"})
	state := start()
	cb := "/api/v1/auth/google/callback?code=code-ok&state=" + url.QueryEscape(state)
	rec := e.do(t, "GET", cb, "", nil)
	if !strings.Contains(rec.Header().Get("Location"), "/dashboard") {
		t.Fatalf("first callback = %q", rec.Header().Get("Location"))
	}
	// Replay identical callback: state already consumed -> fail closed, no cookie.
	rec = e.do(t, "GET", cb, "", nil)
	if rec.Code != 302 || !strings.Contains(rec.Header().Get("Location"), "error=auth_state_invalid") {
		t.Fatalf("replay = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if strings.Contains(rec.Header().Get("Set-Cookie"), "ds_sess_") {
		t.Fatal("replay issued a session!")
	}
	// Unknown/garbage state.
	rec = e.do(t, "GET", "/api/v1/auth/google/callback?code=code-ok&state=garbage-state", "", nil)
	if !strings.Contains(rec.Header().Get("Location"), "error=auth_state_invalid") {
		t.Fatalf("garbage state = %q", rec.Header().Get("Location"))
	}
	// Missing state param.
	rec = e.do(t, "GET", "/api/v1/auth/google/callback?code=code-ok", "", nil)
	if !strings.Contains(rec.Header().Get("Location"), "error=auth_state_invalid") {
		t.Fatalf("missing state = %q", rec.Header().Get("Location"))
	}
	// Expired state (>10 min): age the stored state past expiry.
	st2 := start()
	e.exec(t, "UPDATE oauth_states SET expires_at = now() - interval '1 minute' WHERE consumed_at IS NULL")
	rec = e.do(t, "GET", "/api/v1/auth/google/callback?code=code-ok&state="+url.QueryEscape(st2), "", nil)
	if !strings.Contains(rec.Header().Get("Location"), "error=auth_state_invalid") {
		t.Fatalf("expired state = %q", rec.Header().Get("Location"))
	}
	// Consent denied (error=access_denied): no user/session.
	st3 := start()
	before := e.queryInt(t, "SELECT count(*) FROM users")
	rec = e.do(t, "GET", "/api/v1/auth/google/callback?error=access_denied&state="+url.QueryEscape(st3), "", nil)
	if !strings.Contains(rec.Header().Get("Location"), "error=auth_failed") {
		t.Fatalf("denied = %q", rec.Header().Get("Location"))
	}
	if n := e.queryInt(t, "SELECT count(*) FROM users"); n != before {
		t.Fatalf("denied created a user (%d -> %d)", before, n)
	}
	// Unknown/bad code (exchange fails).
	st4 := start()
	rec = e.do(t, "GET", "/api/v1/auth/google/callback?code=no-such-code&state="+url.QueryEscape(st4), "", nil)
	if !strings.Contains(rec.Header().Get("Location"), "error=auth_failed") {
		t.Fatalf("bad code = %q", rec.Header().Get("Location"))
	}
	// userinfo without sub (FR1 E5): exchange ok, no session.
	e.fake.mu.Lock()
	e.fake.userinfoNoSub["at-code-nosub"] = true
	e.fake.mu.Unlock()
	e.fake.seedCode("code-nosub", fakeUser{Sub: "", Email: "x@y.z", Name: "X"})
	// fake token is "at-code-nosub"; mark it.
	e.fake.mu.Lock()
	e.fake.userinfoNoSub["at-code-nosub"] = true
	e.fake.mu.Unlock()
	st5 := start()
	sessionsBefore := e.queryInt(t, "SELECT count(*) FROM sessions")
	rec = e.do(t, "GET", "/api/v1/auth/google/callback?code=code-nosub&state="+url.QueryEscape(st5), "", nil)
	if !strings.Contains(rec.Header().Get("Location"), "error=auth_failed") {
		t.Fatalf("no-sub userinfo = %q", rec.Header().Get("Location"))
	}
	if n := e.queryInt(t, "SELECT count(*) FROM sessions"); n != sessionsBefore {
		t.Fatal("no-sub created a session")
	}
}

func TestIntegrationSignInSameSubReuseEmailChangeDisabled(t *testing.T) {
	e := setup(t)
	login := func(code, email string) *httptest.ResponseRecorder {
		e.fake.seedCode(code, fakeUser{Sub: "sub-carol", Email: email, Name: "Carol"})
		rec := e.do(t, "GET", "/api/v1/auth/login", "", nil)
		st := locQuery(t, rec.Header().Get("Location")).Get("state")
		return e.do(t, "GET", "/api/v1/auth/google/callback?code="+code+"&state="+url.QueryEscape(st), "", nil)
	}
	r1 := login("c1", "carol@old.example.com")
	var tok1 string
	for _, c := range r1.Result().Cookies() {
		if c.Name == "driveshift_session" {
			tok1 = c.Value
		}
	}
	u1 := e.queryString(t, "SELECT id::text FROM users WHERE provider_subject='sub-carol'")
	// Same sub, changed email (FR1 E6): same user row, email updated.
	r2 := login("c2", "carol@new.example.com")
	u2 := e.queryString(t, "SELECT id::text FROM users WHERE provider_subject='sub-carol'")
	if u1 != u2 {
		t.Fatalf("same sub created two users %s vs %s", u1, u2)
	}
	if n := e.queryInt(t, "SELECT count(*) FROM users"); n != 1 {
		t.Fatalf("users = %d", n)
	}
	var tok2 string
	for _, c := range r2.Result().Cookies() {
		if c.Name == "driveshift_session" {
			tok2 = c.Value
		}
	}
	me := mustJSON(t, e.do(t, "GET", "/api/v1/me", tok2, nil))
	if me["email"] != "carol@new.example.com" {
		t.Fatalf("email not updated: %v", me)
	}
	// Fixation check (E8): second login rotates the token.
	if tok1 == tok2 || tok1 == "" {
		t.Fatalf("session token must rotate on sign-in (%q vs %q)", tok1, tok2)
	}
	// DISABLED user gets no session (FR1 step 5) and existing sessions die (E10).
	e.exec(t, "UPDATE users SET status='DISABLED' WHERE provider_subject='sub-carol'")
	r3 := login("c3", "carol@new.example.com")
	if !strings.Contains(r3.Header().Get("Location"), "account_disabled") {
		t.Fatalf("disabled login = %q", r3.Header().Get("Location"))
	}
	if rec := e.do(t, "GET", "/api/v1/me", tok2, nil); rec.Code != 401 {
		t.Fatalf("disabled user's old session = %d want 401", rec.Code)
	}
}

func TestIntegrationReturnToOpenRedirectBlocked(t *testing.T) {
	e := setup(t)
	for i, evil := range []string{"https://evil.com/phish", "//evil.com", "https://evil.com%2f@good.com"} {
		code := "code-evil"
		e.fake.seedCode(code, fakeUser{Sub: "sub-eve", Email: "eve@example.com", Name: "Eve"})
		rec := e.do(t, "GET", "/api/v1/auth/login?returnTo="+url.QueryEscape(evil), "", nil)
		st := locQuery(t, rec.Header().Get("Location")).Get("state")
		rec = e.do(t, "GET", "/api/v1/auth/google/callback?code="+code+"&state="+url.QueryEscape(st), "", nil)
		loc := rec.Header().Get("Location")
		if strings.Contains(loc, "evil.com") {
			t.Fatalf("case %d open redirect survived: %q", i, loc)
		}
		if loc != "http://frontend.test/dashboard" {
			t.Fatalf("case %d lands %q want frontend/dashboard fallback", i, loc)
		}
	}
	// Legit relative returnTo is honored.
	e.fake.seedCode("code-ok2", fakeUser{Sub: "sub-eve", Email: "eve@example.com", Name: "Eve"})
	rec := e.do(t, "GET", "/api/v1/auth/login?returnTo="+url.QueryEscape("/migrate?step=2"), "", nil)
	st := locQuery(t, rec.Header().Get("Location")).Get("state")
	rec = e.do(t, "GET", "/api/v1/auth/google/callback?code=code-ok2&state="+url.QueryEscape(st), "", nil)
	if got := rec.Header().Get("Location"); got != "http://frontend.test/migrate?step=2" {
		t.Fatalf("legit returnTo = %q", got)
	}
}

func TestIntegrationSessionAndStateStoreDirect(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	u := e.seedUser(t, "sub-dave", "dave@example.com", "Dave")
	raw := e.seedSession(t, u.ID)
	if !strings.HasPrefix(raw, "ds_sess_") {
		t.Fatalf("session prefix = %q", raw)
	}
	// Happy lookup.
	uid, sid, err := e.authStore.LookupSession(ctx, raw)
	if err != nil || uid != u.ID || sid == "" {
		t.Fatalf("lookup = %q,%q,%v", uid, sid, err)
	}
	// Invalid tokens.
	for _, bad := range []string{"", "garbage", raw + "x", strings.ToUpper(raw)} {
		if _, _, err := e.authStore.LookupSession(ctx, bad); !errors.Is(err, auth.ErrSessionInvalid) {
			t.Fatalf("token %q err = %v", bad, err)
		}
	}
	// Idle expiry (E1): age idle_expires_at into the past.
	e.exec(t, "UPDATE sessions SET idle_expires_at = now() - interval '1 second' WHERE user_id=$1", u.ID)
	if _, _, err := e.authStore.LookupSession(ctx, raw); !errors.Is(err, auth.ErrSessionInvalid) {
		t.Fatalf("idle-expired err = %v", err)
	}
	// Absolute expiry beats a fresh idle window (never slides, FR1 step 7).
	e.exec(t, "UPDATE sessions SET idle_expires_at = now() + interval '1 hour', absolute_expires_at = now() - interval '1 second' WHERE user_id=$1", u.ID)
	if _, _, err := e.authStore.LookupSession(ctx, raw); !errors.Is(err, auth.ErrSessionInvalid) {
		t.Fatalf("absolute-expired err = %v", err)
	}
	// Throttle: fresh session, last_activity 6 min ago -> one slide write;
	// immediate second lookup -> no write (timestamp unchanged).
	e.exec(t, "UPDATE sessions SET absolute_expires_at = now() + interval '7 days', idle_expires_at = now() + interval '1 hour', last_activity_at = now() - interval '6 minutes' WHERE user_id=$1", u.ID)
	if _, _, err := e.authStore.LookupSession(ctx, raw); err != nil {
		t.Fatal(err)
	}
	var slid string
	_ = e.acctSvc.Pool.QueryRow(ctx, "SELECT last_activity_at::text FROM sessions WHERE user_id=$1", u.ID).Scan(&slid)
	if _, _, err := e.authStore.LookupSession(ctx, raw); err != nil {
		t.Fatal(err)
	}
	var slid2 string
	_ = e.acctSvc.Pool.QueryRow(ctx, "SELECT last_activity_at::text FROM sessions WHERE user_id=$1", u.ID).Scan(&slid2)
	if slid != slid2 {
		t.Fatalf("activity write not throttled within 5 min: %s -> %s", slid, slid2)
	}
	// Revoke kills immediately; double revoke is harmless.
	if err := e.authStore.RevokeSession(ctx, raw); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.authStore.LookupSession(ctx, raw); !errors.Is(err, auth.ErrSessionInvalid) {
		t.Fatalf("revoked lookup err = %v", err)
	}
	if err := e.authStore.RevokeSession(ctx, raw); err != nil {
		t.Fatalf("double revoke: %v", err)
	}
	// State: single-use + purpose-bound (FR1 steps 1/3), direct store.
	st, err := e.authStore.CreateState(ctx, "SIGNIN", nil, nil, "", "verifier", "nonce", "/", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.authStore.ConsumeState(ctx, st, "CONNECT"); !errors.Is(err, auth.ErrStateInvalid) {
		t.Fatalf("wrong-purpose consume err = %v", err)
	}
	got, err := e.authStore.ConsumeState(ctx, st, "SIGNIN")
	if err != nil || got.Verifier != "verifier" || got.UserID != nil {
		t.Fatalf("consume = %+v,%v (SIGNIN user-bind must be NULL)", got, err)
	}
	if _, err := e.authStore.ConsumeState(ctx, st, "SIGNIN"); !errors.Is(err, auth.ErrStateInvalid) {
		t.Fatalf("second consume err = %v", err)
	}
}

func TestIntegrationLogoutRevokesOnlyThatSession(t *testing.T) {
	e := setup(t)
	u := e.seedUser(t, "sub-frank", "frank@example.com", "Frank")
	acc, _, _ := e.seedAccount(t, u.ID, "gsub-frank", "frank@gmail.com", scopeRO)
	tokA := e.seedSession(t, u.ID)
	tokB := e.seedSession(t, u.ID) // second device/tab (FR1 E11)
	// Wrong Origin: rejected before handler, session survives (CSRF, E15).
	rec := e.doFull(t, "POST", "/api/v1/auth/logout", tokA, nil, map[string]string{"Origin": "http://evil.test"})
	if rec.Code != 403 || errCode(t, rec) != "FORBIDDEN_ORIGIN" {
		t.Fatalf("evil origin logout = %d %q", rec.Code, rec.Body.String())
	}
	if rec := e.do(t, "GET", "/api/v1/me", tokA, nil); rec.Code != 200 {
		t.Fatalf("session died on rejected logout: %d", rec.Code)
	}
	// Correct Origin logout: 204, cookie cleared.
	rec = e.do(t, "POST", "/api/v1/auth/logout", tokA, nil)
	if rec.Code != 204 {
		t.Fatalf("logout = %d %q", rec.Code, rec.Body.String())
	}
	if sc := rec.Header().Get("Set-Cookie"); !strings.Contains(sc, "driveshift_session=") {
		t.Fatalf("logout cookie = %q", sc)
	}
	// That session is dead everywhere; the other device still works (E11).
	if rec := e.do(t, "GET", "/api/v1/me", tokA, nil); rec.Code != 401 {
		t.Fatalf("logged-out session = %d", rec.Code)
	}
	if rec := e.do(t, "GET", "/api/v1/me", tokB, nil); rec.Code != 200 {
		t.Fatalf("other session killed by logout: %d", rec.Code)
	}
	// Logout does NOT disconnect Drive accounts (FR1 §3.3).
	rec = e.do(t, "GET", "/api/v1/accounts/"+acc.ID, tokB, nil)
	if rec.Code != 200 {
		t.Fatalf("account after logout = %d %q", rec.Code, rec.Body.String())
	}
	// GET with a bogus Origin is exempt from CSRF (safe method).
	rec = e.doFull(t, "GET", "/api/v1/me", tokB, nil, map[string]string{"Origin": "http://evil.test"})
	if rec.Code != 200 {
		t.Fatalf("GET evil origin = %d want 200 (exempt)", rec.Code)
	}
	// FR1 rule 10 / apiDesign §1.6 (testcases.md BUG-05, now fixed): a
	// cookie-authenticated state-changing request must carry an Origin, and
	// it must be allowlisted. Missing Origin on a browser session → 403.
	rec = e.doFull(t, "POST", "/api/v1/auth/logout", tokB, nil, map[string]string{"Origin": ""})
	if rec.Code != 403 || errCode(t, rec) != "FORBIDDEN_ORIGIN" {
		t.Fatalf("missing-origin cookie logout = %d %q (want 403 FORBIDDEN_ORIGIN)", rec.Code, rec.Body.String())
	}
	// The session survives the rejected attempt.
	if rec := e.do(t, "GET", "/api/v1/me", tokB, nil); rec.Code != 200 {
		t.Fatalf("session died on missing-origin logout: %d", rec.Code)
	}
	// Bearer clients (non-browser, no ambient credentials) may omit Origin.
	req := httptest.NewRequest("POST", "/api/v1/auth/logout", nil)
	req.Header.Set("Authorization", "Bearer "+tokB)
	rec = httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	if rec.Code != 204 {
		t.Fatalf("bearer logout without Origin = %d %q (want 204)", rec.Code, rec.Body.String())
	}
}

func TestIntegrationCrossUserResourceIs404(t *testing.T) {
	e := setup(t)
	alice := e.seedUser(t, "sub-alice2", "a2@example.com", "A2")
	bob := e.seedUser(t, "sub-bob2", "b2@example.com", "B2")
	accA, _, _ := e.seedAccount(t, alice.ID, "gsub-a2", "a2@gmail.com", scopeRO)
	tokB := e.seedSession(t, bob.ID)
	// Bob guessing Alice's account UUID: 404 everywhere (FR1 E9, not 403).
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/v1/accounts/" + accA.ID},
		{"POST", "/api/v1/accounts/" + accA.ID + "/validate"},
		{"GET", "/api/v1/accounts/" + accA.ID + "/storage"},
		{"GET", "/api/v1/accounts/" + accA.ID + "/files"},
		{"GET", "/api/v1/accounts/" + accA.ID + "/search?q=x"},
		{"GET", "/api/v1/accounts/" + accA.ID + "/files/somefile"},
	} {
		rec := e.do(t, tc.method, tc.path, tokB, nil)
		if rec.Code != 404 {
			t.Fatalf("%s %s = %d want 404 (%q)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
	// Bob's own list is empty (no leak of Alice's accounts).
	rec := e.do(t, "GET", "/api/v1/accounts", tokB, nil)
	items := mustJSON(t, rec)["items"].([]any)
	if len(items) != 0 {
		t.Fatalf("bob list leaked: %v", items)
	}
	// Bearer-token auth alternative works for non-browser clients (apiDesign §1.1).
	req := httptest.NewRequest("GET", "/api/v1/me", nil)
	req.Header.Set("Authorization", "Bearer "+tokB)
	rec2 := httptest.NewRecorder()
	e.handler.ServeHTTP(rec2, req)
	if rec2.Code != 200 {
		t.Fatalf("bearer auth = %d %q", rec2.Code, rec2.Body.String())
	}
}

func TestIntegrationSessionTokenNearExpiryStillValidWithinLeewayWindow(t *testing.T) {
	// FR1 E12: session expiry is server-clock only (no leeway concept needed
	// beyond DB timestamps) — a session expiring in 1s is still valid now,
	// and invalid after the clock passes it. Permanent behaviour: no
	// client-supplied clock is ever trusted.
	e := setup(t)
	u := e.seedUser(t, "sub-timer", "timer@example.com", "Timer")
	raw := e.seedSession(t, u.ID)
	e.exec(t, "UPDATE sessions SET idle_expires_at = now() + interval '2 seconds', last_activity_at = now() WHERE user_id=$1", u.ID)
	if _, _, err := e.authStore.LookupSession(context.Background(), raw); err != nil {
		t.Fatalf("not-yet-expired session rejected: %v", err)
	}
	// Force expiry in DB (simulating clock passage without sleeping).
	e.exec(t, "UPDATE sessions SET idle_expires_at = now() - interval '1 second' WHERE user_id=$1", u.ID)
	if _, _, err := e.authStore.LookupSession(context.Background(), raw); !errors.Is(err, auth.ErrSessionInvalid) {
		t.Fatalf("expired session accepted: %v", err)
	}
}

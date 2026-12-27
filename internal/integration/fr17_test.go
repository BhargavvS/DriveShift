package integration

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"driveshift/internal/adapters/googledrive"
	"driveshift/internal/retention"
)

// googledriveFile is a compact fake-Drive file for fixtures.
func googledriveFile(id, name, mime, parent string) googledrive.File {
	return googledrive.File{ID: id, Name: name, MimeType: mime, Parents: []string{parent}}
}

// TC-FR17-01/03/06: FR17 audit writes, per-endpoint rate limits, and the
// retention sweeper — real Postgres + fake Google.

// doOn issues a request against an arbitrary handler (the suite's default
// e.handler runs with rate limits disabled; e.throttled re-enables them).
func doOn(t *testing.T, h http.Handler, method, path, sessionToken string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	return doOnFrom(t, h, "", method, path, sessionToken, body, headers)
}

// doOnFrom is doOn with a caller-chosen client address — anonymous (IP-keyed)
// buckets need distinct sources to prove isolation.
func doOnFrom(t *testing.T, h http.Handler, remoteAddr, method, path, sessionToken string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rdr)
	if remoteAddr != "" {
		req.RemoteAddr = remoteAddr
	}
	if sessionToken != "" {
		req.AddCookie(&http.Cookie{Name: "driveshift_session", Value: sessionToken})
	}
	origin := "http://frontend.test"
	omitOrigin := false
	for k, v := range headers {
		if strings.EqualFold(k, "Origin") {
			origin, omitOrigin = v, v == ""
			continue
		}
		req.Header.Set(k, v)
	}
	if !omitOrigin {
		req.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// --- TC-FR17-01: audit writes ------------------------------------------------

// auditRow is one audit_logs projection used by the assertions below.
type auditRow struct {
	UserID      *string
	MigrationID *string
	Actor       string
	Action      string
	Details     string
	RequestID   *string
}

func auditRowsFor(t *testing.T, e *env, migID string) []auditRow {
	t.Helper()
	rows, err := e.acctSvc.Pool.Query(context.Background(), `
		SELECT user_id::text, migration_id::text, actor, action, details::text, request_id
		FROM audit_logs WHERE migration_id=$1 ORDER BY created_at, id`, migID)
	if err != nil {
		t.Fatalf("audit query: %v", err)
	}
	defer rows.Close()
	var out []auditRow
	for rows.Next() {
		var r auditRow
		if err := rows.Scan(&r.UserID, &r.MigrationID, &r.Actor, &r.Action, &r.Details, &r.RequestID); err != nil {
			t.Fatalf("audit scan: %v", err)
		}
		out = append(out, r)
	}
	return out
}

func TestIntegrationAuditWritesAreCorrelatedAndSecretFree(t *testing.T) {
	e := setup(t)
	fx := migSetup(t, e)
	e.fake.addFile(googledriveFile("auditfile", "audit.pdf", "application/pdf", "ROOTSRC"))

	// Create + pause, each with its own client-supplied correlation ID.
	rec := doOn(t, e.handler, "POST", "/api/v1/migrations", fx.tok,
		[]byte(createBody(fx, "PRESERVE", `{"id":"auditfile","type":"FILE"}`)),
		map[string]string{"Idempotency-Key": newUUID(100), "X-Request-ID": "req-audit-create"})
	if rec.Code != 202 {
		t.Fatalf("create = %d %q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Request-ID") != "req-audit-create" {
		t.Fatalf("echoed request id = %q", rec.Header().Get("X-Request-ID"))
	}
	migID := mustJSON(t, rec)["migrationId"].(string)

	rec = doOn(t, e.handler, "POST", "/api/v1/migrations/"+migID+"/pause", fx.tok,
		[]byte(`{"reason":"checking progress"}`),
		map[string]string{"X-Request-ID": "req-audit-pause"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("pause = %d %q", rec.Code, rec.Body.String())
	}

	rows := auditRowsFor(t, e, migID)
	byAction := map[string]auditRow{}
	for _, r := range rows {
		byAction[r.Action] = r
	}
	// Creation is audited in the same transaction as the row itself.
	created, ok := byAction["migration.created"]
	if !ok {
		t.Fatalf("migration.created missing; actions = %v", actionsOf(rows))
	}
	if created.UserID == nil || *created.UserID != fx.user.ID {
		t.Fatalf("created.user_id = %v want %s", created.UserID, fx.user.ID)
	}
	if created.Actor != "user:"+fx.user.ID {
		t.Fatalf("created.actor = %q want user:%s", created.Actor, fx.user.ID)
	}
	// TC-FR17-01: actor + requestId on every state-changing action.
	if created.RequestID == nil || *created.RequestID != "req-audit-create" {
		t.Fatalf("created.request_id = %v want req-audit-create", created.RequestID)
	}
	paused, ok := byAction["migration.paused"]
	if !ok {
		t.Fatalf("migration.paused missing; actions = %v", actionsOf(rows))
	}
	if paused.RequestID == nil || *paused.RequestID != "req-audit-pause" {
		t.Fatalf("paused.request_id = %v want req-audit-pause", paused.RequestID)
	}
	if !strings.Contains(paused.Details, "checking progress") {
		t.Fatalf("paused.details = %q want the reason echoed", paused.Details)
	}

	// Secret hygiene (TC-FR17-05/01): no credential material anywhere in
	// the audit trail — grep the whole table, not just this migration.
	secrets := []string{
		fx.srcAt, fx.dstAt, // access tokens
		"csecret", // Google client secret
		"refresh_token", "access_token", "client_secret",
		"Bearer ", "code=", "session",
	}
	var all strings.Builder
	rows2, err := e.acctSvc.Pool.Query(context.Background(), `SELECT actor, action, details::text, COALESCE(request_id,'') FROM audit_logs`)
	if err != nil {
		t.Fatalf("audit dump: %v", err)
	}
	for rows2.Next() {
		var a, act, d, rid string
		if err := rows2.Scan(&a, &act, &d, &rid); err != nil {
			rows2.Close()
			t.Fatalf("scan: %v", err)
		}
		all.WriteString(a)
		all.WriteString(act)
		all.WriteString(d)
		all.WriteString(rid)
		all.WriteString("\n")
	}
	rows2.Close()
	dump := all.String()
	for _, s := range secrets {
		if s == "" {
			continue
		}
		if strings.Contains(dump, s) {
			t.Fatalf("audit trail leaks %q:\n%s", s, dump)
		}
	}
	// Every row must name an actor (never an anonymous write).
	if n := e.queryInt(t, `SELECT count(*) FROM audit_logs WHERE actor='' OR actor IS NULL`); n != 0 {
		t.Fatalf("%d audit rows without an actor", n)
	}

	// The FR16 audit read endpoint serves the same trail: paginated and
	// secret-free (TC-FR16-03 cross-check).
	rec = doOn(t, e.handler, "GET", "/api/v1/migrations/"+migID+"/audit?page=1&pageSize=2", fx.tok, nil, nil)
	if rec.Code != 200 {
		t.Fatalf("audit read = %d %q", rec.Code, rec.Body.String())
	}
	page := mustJSON(t, rec)
	items, _ := page["items"].([]any)
	if len(items) == 0 || len(items) > 2 {
		t.Fatalf("audit page size = %d want 1..2", len(items))
	}
	pg, _ := page["pagination"].(map[string]any)
	if pg == nil || pg["total"] == nil {
		t.Fatalf("audit page missing pagination.total: %v", page)
	}
	if body := rec.Body.String(); strings.Contains(body, fx.srcAt) || strings.Contains(body, "csecret") {
		t.Fatalf("audit endpoint leaks a secret: %s", body)
	}
}

func actionsOf(rows []auditRow) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Action)
	}
	return out
}

// --- TC-FR17-03: rate limits -------------------------------------------------

// exhaust burns through a bucket and returns the number of allowed
// requests plus the first denied response. Token buckets refill while we
// hammer (general is 300/min = 5/s), so looping until denial is the only
// robust way to find the boundary — the assertion is that the burst itself
// is always honoured first.
func exhaust(t *testing.T, h http.Handler, method, path, tok string, body []byte, hdr map[string]string, burst int) (int, *httptest.ResponseRecorder) {
	t.Helper()
	// Headroom for refill during the loop; a 300/min bucket can gain ~5
	// tokens per second of loop time.
	for i := 1; i <= burst+240; i++ {
		rec := doOn(t, h, method, path, tok, body, hdr)
		if rec.Code == http.StatusTooManyRequests {
			return i - 1, rec
		}
	}
	t.Fatalf("%s %s never throttled within %d requests", method, path, burst+240)
	return 0, nil
}

func assertRateLimited(t *testing.T, rec *httptest.ResponseRecorder, label string) {
	t.Helper()
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("%s: %d want 429 (body %q)", label, rec.Code, rec.Body.String())
	}
	if code := errCode(t, rec); code != "RATE_LIMITED" {
		t.Fatalf("%s: error code = %q want RATE_LIMITED", label, code)
	}
	ra := rec.Header().Get("Retry-After")
	if ra == "" {
		t.Fatalf("%s: missing Retry-After", label)
	}
	if rec.Header().Get("RateLimit-Limit") == "" || rec.Header().Get("RateLimit-Remaining") != "0" {
		t.Fatalf("%s: RateLimit headers = %q/%q", label,
			rec.Header().Get("RateLimit-Limit"), rec.Header().Get("RateLimit-Remaining"))
	}
	// The 429 must still carry correlation + the JSON error envelope.
	if rec.Header().Get("X-Request-ID") == "" {
		t.Fatalf("%s: 429 without X-Request-ID", label)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("%s: content-type = %q", label, ct)
	}
}

// Each abuse-prone category has its own bucket (apiDesign §1.5), so one
// exhausted category must not throttle the others.
func TestIntegrationRateLimitsPerCategory(t *testing.T) {
	e := setup(t)
	fx := migSetup(t, e)
	e.fake.addFile(googledriveFile("rlfile", "rl.pdf", "application/pdf", "ROOTSRC"))
	migID := seedMigrationRow(t, e, fx.user.ID, fx.srcID, fx.dstID, "PRESERVE", "QUEUED")
	// Buckets are keyed by user (falls back to IP when anonymous), so the
	// "other bucket unaffected" check needs a *different user*.
	other := e.seedUser(t, "sub-rl-other", "rl-other@example.com", "Other")
	otherTok := e.seedSession(t, other.ID)

	cases := []struct {
		name         string
		method, path string
		body         []byte
		hdr          map[string]string
		burst        int
		// anonymous endpoints key their bucket by client IP (there is no
		// session yet), so the isolation check must vary the address.
		anonymous bool
	}{
		{name: "authStart", method: "GET", path: "/api/v1/auth/login", burst: 10, anonymous: true},
		{name: "create", method: "POST", path: "/api/v1/migrations",
			body: []byte(createBody(fx, "PRESERVE", `{"id":"rlfile","type":"FILE"}`)),
			hdr:  map[string]string{"Idempotency-Key": newUUID(200)}, burst: 10},
		{name: "control", method: "POST", path: "/api/v1/migrations/" + migID + "/pause",
			body: []byte(`{}`), burst: 30},
		{name: "search", method: "GET", path: "/api/v1/accounts/" + fx.srcID + "/search?q=x", burst: 60},
		{name: "preview", method: "GET", path: "/api/v1/accounts/" + fx.srcID + "/files/nope/preview", burst: 60},
		{name: "general", method: "GET", path: "/api/v1/me", burst: 300},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			allowed, rec := exhaust(t, e.throttled, tc.method, tc.path, fx.tok, tc.body, tc.hdr, tc.burst)
			// The whole burst must be served before denial…
			if allowed < tc.burst {
				t.Fatalf("%s: throttled after %d requests, burst is %d", tc.name, allowed, tc.burst)
			}
			// …and the denial carries the full FR17 envelope.
			assertRateLimited(t, rec, tc.name)

			// A fresh bucket (other user, or other IP when anonymous) is
			// unaffected — proving keys are per-principal, not global.
			if tc.anonymous {
				if rec := doOnFrom(t, e.throttled, "10.9.8.7:4444", tc.method, tc.path, "", tc.body, tc.hdr); rec.Code == http.StatusTooManyRequests {
					t.Fatalf("%s: fresh IP bucket throttled", tc.name)
				}
			} else if rec := doOn(t, e.throttled, tc.method, tc.path, otherTok, tc.body, tc.hdr); rec.Code == http.StatusTooManyRequests {
				t.Fatalf("%s: fresh user bucket throttled", tc.name)
			}

			// And the suite's unthrottled handler never denies: proves the
			// 429 above came from the limiter, not the handler.
			rec = doOn(t, e.handler, tc.method, tc.path, fx.tok, tc.body, tc.hdr)
			if rec.Code == http.StatusTooManyRequests {
				t.Fatalf("%s: unthrottled handler returned 429", tc.name)
			}
		})
	}
}

// --- TC-FR17-06: retention purge ---------------------------------------------

func TestIntegrationRetentionPurgeTerminalOnly(t *testing.T) {
	e := setup(t)
	u := e.seedUser(t, "sub-ret", "ret@example.com", "Ret")
	src, _, _ := e.seedAccount(t, u.ID, "gsub-ret-src", "src2@gmail.com", scopeRO)
	dst, _, _ := e.seedAccount(t, u.ID, "gsub-ret-dst", "dst2@gmail.com", scopeFile)

	now := time.Now().UTC()
	seed := func(status string, completedAt *time.Time) string {
		id := seedMigrationRow(t, e, u.ID, src.ID, dst.ID, "PRESERVE", status)
		e.exec(t, `UPDATE migrations SET completed_at=$2, current_phase=$3 WHERE id=$1`,
			id, completedAt, "DONE")
		// Children + audit + outbox so the cascade is observable.
		e.exec(t, `INSERT INTO migration_items(migration_id, source_entry_id, source_parent_id,
			entry_type, selection_type, name, depth, copy_status, verification_status)
			VALUES($1,'e1','p1','FILE','DISCOVERED','f.pdf',1,'COMPLETED','VERIFIED')`, id)
		e.exec(t, `INSERT INTO audit_logs(migration_id, actor, action, details)
			VALUES($1,'user:'||$2,'migration.created','{"k":1}'::jsonb)`, id, u.ID)
		e.exec(t, `INSERT INTO migration_outbox(aggregate_type, aggregate_id, event_type, payload)
			VALUES('migration',$1,'migration.work_requested','{"migrationId":"x"}'::jsonb)`, id)
		return id
	}

	old := now.AddDate(0, 0, -120)
	oldCompleted := seed("COMPLETED", &old)
	oldFailed := seed("FAILED", &old)
	oldCancelled := seed("CANCELLED", &old)
	// Terminal but too recent → retained.
	recentAt := now.AddDate(0, 0, -3)
	recent := seed("COMPLETED", &recentAt)
	// Not terminal (regardless of age) → never touched.
	activeOld := seed("QUEUED", &old)
	// Terminal but never completed (completed_at IS NULL) → not eligible.
	running := seed("CANCELLED", nil)

	// Retention off (the local-MVP default) must change nothing.
	if n, err := retention.Purge(context.Background(), e.acctSvc.Pool, 0); err != nil || n != 0 {
		t.Fatalf("Purge(days=0) = (%d, %v) want (0, nil)", n, err)
	}
	if got := e.queryInt(t, `SELECT count(*) FROM migrations`); got != 6 {
		t.Fatalf("days=0 changed the table: %d rows", got)
	}

	// 90-day retention: the three old terminal jobs are purged.
	n, err := retention.Purge(context.Background(), e.acctSvc.Pool, 90)
	if err != nil {
		t.Fatalf("Purge: %v", err)
	}
	if n != 3 {
		t.Fatalf("purged = %d want 3", n)
	}

	for _, id := range []string{oldCompleted, oldFailed, oldCancelled} {
		if got := e.queryInt(t, `SELECT count(*) FROM migrations WHERE id=$1`, id); got != 0 {
			t.Fatalf("terminal migration %s survived", id)
		}
		// Our records only: manifest, audit and outbox cascade with it.
		if got := e.queryInt(t, `SELECT count(*) FROM migration_items WHERE migration_id=$1`, id); got != 0 {
			t.Fatalf("manifest rows survived for %s", id)
		}
		if got := e.queryInt(t, `SELECT count(*) FROM audit_logs WHERE migration_id=$1`, id); got != 0 {
			t.Fatalf("audit rows survived for %s", id)
		}
		if got := e.queryInt(t, `SELECT count(*) FROM migration_outbox WHERE aggregate_id=$1`, id); got != 0 {
			t.Fatalf("outbox rows survived for %s", id)
		}
	}

	// Active jobs, recent terminal jobs and never-completed rows stay.
	for name, id := range map[string]string{
		"recent terminal": recent,
		"active (old)":    activeOld,
		"no completed_at": running,
	} {
		if got := e.queryInt(t, `SELECT count(*) FROM migrations WHERE id=$1`, id); got != 1 {
			t.Fatalf("%s (%s) was purged", name, id)
		}
	}
	if got := e.queryInt(t, `SELECT count(*) FROM migrations`); got != 3 {
		t.Fatalf("remaining migrations = %d want 3", got)
	}

	// Purge never touches Drive objects or other users' rows: only our
	// tables above are written, and a second run is a no-op.
	if n, err := retention.Purge(context.Background(), e.acctSvc.Pool, 90); err != nil || n != 0 {
		t.Fatalf("second Purge = (%d, %v) want (0, nil)", n, err)
	}
}

// The audit read endpoint must never expose a purged migration (FR16 +
// retention interaction): a purged ID reads as 404, not as an empty page.
func TestIntegrationPurgedMigrationReadsNotFound(t *testing.T) {
	e := setup(t)
	u := e.seedUser(t, "sub-ret2", "ret2@example.com", "Ret2")
	tok := e.seedSession(t, u.ID)
	src, _, _ := e.seedAccount(t, u.ID, "gsub-ret2-src", "src3@gmail.com", scopeRO)
	dst, _, _ := e.seedAccount(t, u.ID, "gsub-ret2-dst", "dst3@gmail.com", scopeFile)

	old := time.Now().UTC().AddDate(0, 0, -365)
	id := seedMigrationRow(t, e, u.ID, src.ID, dst.ID, "PRESERVE", "COMPLETED")
	e.exec(t, `UPDATE migrations SET completed_at=$2 WHERE id=$1`, id, old)

	if n, err := retention.Purge(context.Background(), e.acctSvc.Pool, 90); err != nil || n != 1 {
		t.Fatalf("Purge = (%d, %v) want (1, nil)", n, err)
	}
	rec := doOn(t, e.handler, "GET", "/api/v1/migrations/"+id, tok, nil, nil)
	if rec.Code != 404 {
		t.Fatalf("detail after purge = %d want 404: %q", rec.Code, rec.Body.String())
	}
	rec = doOn(t, e.handler, "GET", "/api/v1/migrations/"+id+"/audit", tok, nil, nil)
	if rec.Code != 404 {
		t.Fatalf("audit after purge = %d want 404: %q", rec.Code, rec.Body.String())
	}
}

# DriveShift — Backend Test Cases

> Scope: Go backend (`cmd/`, `internal/`). Requirements trace to
> `implementation.md` FR1–FR17 and contracts in `apiDesign.md`.
> Reference: `frontend-test-cases.md` (frontend scope, separate document).
> **Status legend:** ✅ **Passed (executed 26 Dec 2026)** · ⛔ **Blocked —
> feature not implemented yet** (steps defined, nothing to run against) ·
> 🟡 **Manual/live pending** (needs real Google accounts / spike).
> Nothing below claims a result that was not actually run this session.

| Field | Value |
|---|---|
| Last executed | 26 Dec 2026, Go 1.25.7 (windows/amd64) |
| Unit tests | No DB/network needed: `go test ./...` (adapter tests use a fake `http.RoundTripper`) |
| Integration tests | Real PostgreSQL + fake Google transport + real HTTP handler (`httptest`). Skipped unless `DRIVESHIFT_TEST_DATABASE_URL` is set |
| Test count | **118 test functions** (82 unit + 36 integration), plus table/sub-case loops inside them |
| Pre-existing | `internal/crypto/tokenbox_test.go` (1 test) predates this work and still passes |

## How to run

```powershell
# 1) Unit tests (no infrastructure):
go vet ./...
go test ./... -count=1

# 2) Integration tests — need a throwaway Postgres. Option A (compose):
docker compose up -d postgres
$env:DRIVESHIFT_TEST_DATABASE_URL = "postgres://driveshift:driveshift@127.0.0.1:5432/driveshift"
go test ./internal/integration/ -count=1 -v

# Option B (local binaries, what was used for the executed evidence below):
#   initdb -D <tmp>\ds-pgdata -U postgres --auth=trust
#   pg_ctl -D <tmp>\ds-pgdata -o "-p 55432 -h 127.0.0.1" start
#   createdb -h 127.0.0.1 -p 55432 -U postgres driveshift_test
$env:DRIVESHIFT_TEST_DATABASE_URL = "postgres://postgres@127.0.0.1:55432/driveshift_test"
go test ./internal/integration/ -count=1 -v
```

Integration tests **truncate all tables** in the target DB on setup and must
never run in parallel against a shared database (`go test` runs each package
in its own binary; within `internal/integration` tests are sequential).

Fake Google (`internal/integration/helpers_test.go`) routes by host+path:
OAuth token/revoke, `userinfo`, `about` (root + storageQuota), `files.list`
(search + children pagination), `files.get`, `alt=media` (Range-aware),
`files.export`. It injects per-token/per-file statuses, list failures by
folder+pageToken, denied-by-destination tokens, and counts calls so tests
can assert *"Google was never called"* for pre-upstream rejections.

---

## 1. Executed evidence (this session)

| ID | Check | Command / method | Result |
|---|---|---|---|
| E1 | `go vet ./...` | shell | ✅ Clean |
| E2 | Full suite, unit only | `go test ./... -count=1` | ✅ All packages pass (integration tests SKIP without the env var — verified) |
| E3 | Full suite + integration | `$env:DRIVESHIFT_TEST_DATABASE_URL=postgres://postgres@127.0.0.1:55432/driveshift_test; go test ./internal/... -count=1` | ✅ All 11 internal packages pass, incl. 36 integration tests against real Postgres 18 + schema migrations |
| E4 | Unit statement coverage (own-package tests only; integration exercises DB paths additionally and is not merged into these numbers) | `go test -cover ./internal/<pkg>/` | accounts 34.7% · adapters/googledrive 86.8% · auth 10.5% · config 100% · crypto 89.5% · database 26.1% · migrations 39.4% · scanner 23.3% · server 30.2% · worker 47.1% |
| E5 | Race-prone paths exercised deterministically | Single-flight refresh (16 goroutines → 1 Google call), concurrent idempotent create (8 goroutines → 1 migration), cursor/search abuse matrix | ✅ Pass (in E3) |
| E6 | Throwaway Postgres stopped after evidence run | `pg_ctl stop` | ✅ No test DB left running (see §10) |

**Not executed:** real-Google live tests (Phase-0 spike S1–S5, FR2 §3.2),
browser E2E (frontend doc), RabbitMQ (not implemented), `go test -race`
(no C compiler in this environment — concurrency cases above assert call
counts/single-winner outcomes instead).

---

## 2. Bugs found by these tests and fixed in the same session

| ID | Severity | Where | Defect | Fix |
|---|---|---|---|---|
| BUG-01 | 🔴 High | `internal/scanner/scan.go` `claimTaskSQL` | Claim query referenced the UPDATE target alias `t` inside the `FROM` join (`ON m.id = t.migration_id`) → Postgres `42P01` on every claim: **the FR6 scanner could never run**. Caught by every scanner integration test. | CTE now selects `migration_id`; join keys off `claimed.migration_id`. |
| BUG-02 | 🔴 High | `internal/auth/auth.go` `CreateState` + `loginStart` | Sign-in start passed `scopes=nil` → INSERT NULL into `requested_scopes NOT NULL` → `POST`ed login flow returned **500 for every sign-in**. | `CreateState` defaults nil scopes to `[]string{}`. |
| BUG-03 | 🔴 High | `internal/auth/auth.go` `CreateState` | Sign-in passed `role=""` → violates `oauth_states_role_check` (`source`/`destination`/NULL) → login start 500 even after BUG-02. | Empty role stored as SQL NULL (`*string` arg). |
| BUG-04 | 🟡 Medium | `internal/config/config.go` `Load` | `DATABASE_URL` / `TOKEN_ENCRYPTION_KEY` read raw (other env vars are trimmed) → a padded env value silently broke boot/connect. | `strings.TrimSpace` on both. |
| BUG-05 | 🟡 Medium (open) | `internal/server/server.go` `withAuth` | FR1 rule 10 / apiDesign §1.6 require an allowlisted `Origin` **present** on state-changing requests; the server only rejects a *present-but-wrong* Origin, so a missing Origin is accepted. Test `TestIntegrationLogoutRevokesOnlyThatSession` asserts current behaviour and is labelled `KNOWN GAP` — flip it when fixed. Bearer-token (non-browser) clients are the likely reason for leniency; decide explicitly. | ⛔ Not fixed (behaviour decision, not a typo) |

### Observations (no fix applied; candidates for review)

| ID | Note |
|---|---|
| OBS-01 | `accounts.Validate` marks the account `REAUTH_REQUIRED` on *any* `about.get` error (incl. transient 500). A Google outage therefore flips healthy accounts to "reconnect" until re-validated. Consider classifying 5xx/429 as retryable instead (FR14 taxonomy will own this). |
| OBS-02 | Connect-callback state-burn: a callback under the wrong user's session safely fails **and consumes** the one-time state, forcing the legitimate user to restart connect. Fail-closed per FR2 §3.3 rule order; recorded in `TestIntegrationConnectCallbackGuards`. |
| OBS-03 | `GET /api/v1/accounts?status=` filter (apiDesign §3) is not implemented — `List` ignores the query parameter. |
| OBS-04 | `GET /health/ready` dereferences `s.Accounts.Pool`; a `Server` wired without `Accounts` would panic. Production wiring (`cmd/api`) always sets it. |
| OBS-05 | Migration idempotency fingerprint excludes each root's *declared type* (IDs+accounts+mode+options only). Harmless today because declared-vs-actual type is re-validated live before the replay check, but worth knowing. |

---

## 3. FR traceability matrix

| FR | Requirement | Implemented? | Test location | Status |
|---|---|---|---|---|
| FR1 | Authentication (sign-in, session, state, CSRF) | ✅ | `internal/auth/auth_test.go`, `internal/server/server_test.go`, `internal/integration/auth_test.go` | ✅ Passed (BUG-05 open) |
| FR2 | Connect multiple Google accounts (+ credential service) | ✅ | `internal/accounts/*_test.go`, `internal/adapters/googledrive/*_test.go`, `internal/integration/accounts_test.go`, `internal/crypto/*_test.go` | ✅ Passed (OBS-01/02) |
| FR3 | Storage analysis | ✅ | `internal/accounts/storage_test.go`, `internal/integration/storage_browse_test.go` | ✅ Passed |
| FR4 | Drive browser, search, preview, metadata | ✅ | `internal/accounts/browse_test.go`, `internal/accounts/preview_test.go`, `internal/integration/storage_browse_test.go`, `internal/integration/preview_test.go`, `internal/server/filename_test.go`, adapter `drive_test.go` | ✅ Passed |
| FR5 | Selection semantics | ◐ Backend half via FR9 (§3.2 dedupe/re-validation); frontend store is frontend scope | `internal/migrations/service_test.go`, FR9 integration matrix | ✅ Backend rules passed; 🟡 UI locking/search-sharing in `frontend-test-cases.md` |
| FR6 | Discovery / manifest (BFS scanner) | ✅ | `internal/scanner/plan_test.go`, `internal/integration/scanner_test.go` | ✅ Passed (BUG-01 fixed) |
| FR7 | Destination selection (account + root) | ◐ Server rules via FR9; picker UI is frontend scope | FR9 integration matrix (distinct identity, capability, root resolution) | ✅ Server rules passed; 🟡 picker UX manual |
| FR8 | Automatic placement (PRESERVE/FLATTEN) | ❌ No placement code yet (manifest records parents; expected-parent resolution not implemented) | §12 defined cases only | ⛔ Blocked |
| FR9 | Migration creation + preflight | ✅ `POST /api/v1/migrations` landed during this session (concurrent work) | `internal/migrations/service_test.go`, `internal/integration/migrations_test.go`, `internal/server/server_test.go` | ✅ Passed |
| FR10 | Background processing (outbox, RabbitMQ, worker) | ◐ Worker drain loop over Postgres + outbox *rows* exist; publisher/RabbitMQ/consumers not implemented | `internal/worker/worker_test.go`, scanner integration (claim/lease/CAS paths) | ◐ Drain loop passed; ⛔ RabbitMQ/publisher blocked |
| FR11 | Folder creation phase + barrier | ❌ | §12 TC-FR11 | ⛔ Blocked |
| FR12 | File copy phase | ❌ Adapter has no create/copy calls yet | §12 TC-FR12 | ⛔ Blocked |
| FR13 | Verification | ❌ | §12 TC-FR13 | ⛔ Blocked |
| FR14 | Retry / recovery / resumability | ◐ Scanner-local classification only (retryDecision, page-token restart, permanent-vs-transient) | `internal/scanner/plan_test.go`, scanner integration retry test | ◐ Partial passed; ⛔ full taxonomy/uncertain-outcome protocol blocked |
| FR15 | Source cleanup (approval-gated) | ❌ (`migration_approvals` table exists, no endpoints/code) | §12 TC-FR15 | ⛔ Blocked |
| FR16 | Progress, history, pause/resume/cancel/retry, audit read | ❌ No read/control endpoints yet (only scanner/creation write state) | §12 TC-FR16 | ⛔ Blocked |
| FR17 | Audit, observability, security, ops | ◐ Config-from-env, request IDs, health endpoints tested; audit writes, `/metrics`, rate limiting not implemented | `internal/config/config_test.go`, `internal/server/server_test.go` | ◐ Partial passed; ⛔ metrics/rate-limit/audit blocked |

---

## 4. FR1 — Authentication (`internal/auth`, `internal/server`, integration `auth_test.go`)

| ID | Scenario | Expected | Status |
|---|---|---|---|
| TC-AUTH-01 | Sign-in start | 302 to Google; scopes exactly `openid profile email` (no Drive/offline); PKCE S256; state stored hashed only | ✅ E3 `TestIntegrationSignInRoundTripAndMe` |
| TC-AUTH-02 | Sign-in callback happy path | Session cookie `ds_sess_…` HttpOnly/SameSite=Lax/Path=/; lands on allowlisted `returnTo`; only SHA-256 hash in DB; Google token never reaches browser | ✅ E3 |
| TC-AUTH-03 | `/me` bootstrap | 200 `{id,email,displayName}` with cookie (and with Bearer token); 401 without | ✅ E3 |
| TC-AUTH-04 | Replay callback (same code+state) | Fail-closed `auth_state_invalid`, no second session | ✅ E3 |
| TC-AUTH-05 | Garbage / missing / expired (>10 min) state | Fail-closed, no token exchange, no session | ✅ E3 |
| TC-AUTH-06 | Consent denied (`error=access_denied`) | `auth_failed`; no user, no session created | ✅ E3 |
| TC-AUTH-07 | Bad/revoked code; `userinfo` without `sub` | Fail-closed; never falls back to email-as-key (FR1 E5) | ✅ E3 + adapter `TestUserInfoSubRequired` |
| TC-AUTH-08 | Same Google `sub` signs in twice / email changed | Exactly one DriveShift user; email updated; token rotates (fixation guard E8) | ✅ E3 |
| TC-AUTH-09 | `DISABLED` user | No session at callback (`account_disabled`); existing sessions rejected at middleware (E10) | ✅ E3 |
| TC-AUTH-10 | Malicious `returnTo` (`https://evil.com`, `//evil.com`) | Never an open redirect; falls back to `/dashboard`; legit relative path honored | ✅ E3 + unit `TestSafeReturnToOpenRedirectGuard` |
| TC-AUTH-11 | Session idle expiry / absolute expiry | Rejected at lookup; absolute never slides (E1) | ✅ E3 `TestIntegrationSessionAndStateStoreDirect` |
| TC-AUTH-12 | Activity-write throttle | Burst within 5 min → at most one `sessions` row update; expired session still rejected next request | ✅ E3 |
| TC-AUTH-13 | Revoke (logout) | Immediate `401` for that token only; other devices' sessions survive (E11); Drive accounts untouched (§3.3) | ✅ E3 |
| TC-AUTH-14 | CSRF Origin | Wrong Origin on POST → `403 FORBIDDEN_ORIGIN` pre-handler, session survives; GET exempt | ✅ E3 (missing-Origin gap = BUG-05) |
| TC-AUTH-15 | State purpose binding | SIGNIN state cannot be consumed as CONNECT and vice versa; single-use enforced at store level | ✅ E3 |
| TC-AUTH-16 | Cross-user resource IDs | Another user's account ID → `404` (never 403/data) on get/validate/storage/files/search/metadata (E9) | ✅ E3 |

## 5. FR2 — Connect accounts + credential service (`internal/accounts`, `internal/crypto`, adapter, integration `accounts_test.go`)

| ID | Scenario | Expected | Status |
|---|---|---|---|
| TC-ACCT-01 | Capability derivation from granted scopes | `canSource = readonly∨drive`; `canDestination = drive.file∨drive`; identity-only/unknown/substring scopes → both false; upgrade union makes both true and is never described as read-only (E15) | ✅ Unit matrix |
| TC-ACCT-02 | Scope-set merge on reconnect/refresh | Union de-duplicated, order-stable, inputs unmutated | ✅ Unit |
| TC-ACCT-03 | Connect start (source intent) | POST-only; 302 with `access_type=offline`, `include_granted_scopes=true`, readonly scope, `prompt=consent` on first connect | ✅ E3 |
| TC-ACCT-04 | Connect start intent selection | Destination intent asks `drive.file` (config-swappable to full `drive` per spike gate) | ✅ E3 + config tests |
| TC-ACCT-05 | `prompt=consent` matrix | Sent on: first-connect-for-user, scope upgrade, `REAUTH_REQUIRED` reconnect, `forceConsent=true`. **Not** sent on routine same-scope reconnect with stored refresh | ✅ E3 (asserted on generated auth URL) |
| TC-ACCT-06 | Connect callback happy path | Account upserted ACTIVE; list shows email/status/capabilities; **no** access/refresh token, secret, or `providerSubject` in any response (D-07) | ✅ E3 |
| TC-ACCT-07 | Callback under wrong user's session | Fails closed (`oauth_state_invalid`), no account created for the wrong user; state burned (OBS-02) | ✅ E3 |
| TC-ACCT-08 | Callback replay / consent denied | Replay fails; denied creates/changes nothing (E3/E14) | ✅ E3 |
| TC-ACCT-09 | Same identity × same user reconnect | One row updated (same UUID), "account exists" semantics; email/scopes/tokens refreshed | ✅ E3 |
| TC-ACCT-10 | Same identity × different user | Independent row + tokens (FR2 §3.4 ACC001/ACC002); neither clobbers the other | ✅ E3 |
| TC-ACCT-11 | Refresh token omitted by Google | Existing row: stored refresh kept (next cycle still works). New row: hard error, nothing stored (E4) | ✅ E3 |
| TC-ACCT-12 | Granted scopes ⊂ requested | Stored scopes are the *actual* grant; capabilities reflect reality (E5) | ✅ E3 (union path) + unit |
| TC-ACCT-13 | Token at rest | AES-256-GCM; AAD `driveShift:v1:<user>:<account>` — ciphertext moved to another user/account, tampered, truncated, or wrong-key all fail decryption; fresh nonce per encryption | ✅ Unit `tokenbox*_test.go` |
| TC-ACCT-14 | Transparent refresh | Fresh token: no Google call. Expiring (<60 s): one refresh, persisted; rotated refresh token replaces stored; routine no-new-refresh keeps stored | ✅ E3 |
| TC-ACCT-15 | `invalid_grant` (revoked / ~7-day testing expiry) | Exactly one attempt, account → `REAUTH_REQUIRED`, no retry loop (E6) | ✅ E3 |
| TC-ACCT-16 | Tampered/missing ciphertext | Fail-closed `REAUTH_REQUIRED` + status persisted; never plaintext fallback (E8) | ✅ E3 |
| TC-ACCT-17 | Concurrent refresh stampede | 16 goroutines, expired token → identical token for all, **exactly 1** Google refresh call (single-flight mutex) (E7) | ✅ E3 |
| TC-ACCT-18 | Validate endpoint | Healthy → `ACTIVE`+`validatedAt`; expired-access → transparent refresh then ACTIVE; dead refresh/About failure → truthful `200 REAUTH_REQUIRED`+reason (E16) | ✅ E3 (OBS-01) |
| TC-ACCT-19 | Disconnect guards | Missing `confirm` → 400; active migration (as source *or* destination) → `409 STATE_CONFLICT`; terminal migration → allowed; tokens nulled in DB, row retained, UUID stable on reconnect (E10) | ✅ E3 |
| TC-ACCT-20 | Disconnect resilience/idempotence | Google revoke 500 still disconnects locally (E11); double-disconnect → 200 (E12); disconnected account mints no tokens and resolves to 409 on storage/browse | ✅ E3 |
| TC-ACCT-21 | OAuth adapter mechanics | PKCE S256 correctness (RFC 7636), URL-safe tokens, AuthURL params/extras, secret never in URLs, token-endpoint form encoding, `HTTPError` truncation, `userinfo` sub-required, revoke semantics | ✅ Unit (`google_test.go`) |

## 6. FR3 — Storage analysis (`internal/accounts/storage*`)

| ID | Scenario | Expected | Status |
|---|---|---|---|
| TC-STOR-01 | Normal quota | total/used/in-drive/trash/free as **strings**, `retrievedAt` stamped, arithmetic exact | ✅ Unit + E3 |
| TC-STOR-02 | `quotaLimit="-1"` / absent / unparsable | `unlimited:true`, total+free `null` — never negative bytes (E1) | ✅ Unit + E3 |
| TC-STOR-03 | Usage > limit; limit `0` | Free clamped to `"0"`, `overQuota:true`; exactly-full is not over-quota (E2) | ✅ Unit + E3 |
| TC-STOR-04 | Missing/unparsable usage fields | Those fields `null` individually; no fabricated free-space number | ✅ Unit |
| TC-STOR-05 | >2⁵³ byte values | Preserved exactly as strings end-to-end (E8) | ✅ Unit |
| TC-STOR-06 | Scope-denied storage (Google 403) | Degraded `200 storageAvailable:false`, other accounts unaffected (E6) | ✅ E3 |
| TC-STOR-07 | Google 401 | `409 ACCOUNT_REAUTH_REQUIRED`, account marked REAUTH, no numbers (E4) | ✅ E3 |
| TC-STOR-08 | Transient 429/5xx | Bounded adapter retry (3 attempts, backoff) then success/error; 401/403/404 never retried; context-cancel aborts backoff (E7) | ✅ Unit (fake transport) + E3 (500×2→ok) |
| TC-STOR-09 | Ownership | Another user's account → 404 before any Google call | ✅ E3 |

## 7. FR4 — Browser / search / preview / metadata

| ID | Scenario | Expected | Status |
|---|---|---|---|
| TC-BR-01 | Root + folder listing | Root default query; `parentId` switches folder; items normalized (type from mimeType, native size null, parents `[]` not null) | ✅ E3 |
| TC-BR-02 | `pageSize` rules | Default 50; `0`/negative/non-integer → 400; `>100` clamped to 100 *at Google* (fake-asserted) (E10) | ✅ Unit + E3 |
| TC-BR-03 | `orderBy` allowlist | `name`, `modifiedTime desc`, `folder,…` pass; anything else (incl. case/space tricks) → 400, never forwarded raw | ✅ Unit + E3 |
| TC-BR-04 | Pagination cursor | Opaque encrypted (Google token unreadable client-side); page-2 via cursor works; last page `nextCursor:null`; empty folder → empty page (E1) | ✅ E3 |
| TC-BR-05 | Cursor abuse matrix | Tampered, cross-user, cross-account, LIST↔SEARCH replay, wrong parent/query/order/pageSize, expired (15 min), >4096 chars, garbage → `400 PAGE_TOKEN_INVALID`; Google-side 400 invalidated token maps to same (E2/E3) | ✅ Unit + E3 |
| TC-BR-06 | Search | Name-contains only, fixed `orderBy=name`, account-scoped, `parents[]` on hits; empty/blank/>200-rune/control-char `q` → 400; `\`→`\\` then `'`→`\'` escaping order asserted at the wire (E9) | ✅ Unit + E3 |
| TC-BR-07 | Source-capability gate | Destination-only account listing/search → `403 FORBIDDEN`; metadata has no such gate (apiDesign §4) | ✅ E3 |
| TC-BR-08 | Upstream classification | List 404→404, 403→`FORBIDDEN`, 400→`PAGE_TOKEN_INVALID`, 5xx→502; REAUTH account → 409 (E11/E13) | ✅ E3 |
| TC-BR-09 | Metadata shape | `trashed:false` present; native `sizeBytes:null` (E12); shortcut `type/targetId/targetMimeType`; trashed-by-ID → 404; unknown → 404; denied → 403; duplicate names resolve by ID (E5) | ✅ E3 |
| TC-BR-10 | Text preview | Body capped at `PREVIEW_MAX_BYTES` (+1 read bound); over-cap → truncated body + `X-Preview-Truncated:true`; exactly-at-cap not truncated; JSON served as `text/plain`; `nosniff` always | ✅ E3 |
| TC-BR-11 | Stream preview + Range | PDF/video/audio/image inline-stream with `Accept-Ranges`; Range intersected with cap (cannot widen); suffix/open ranges normalized; beyond-cap/multi/garbage ranges → `416 RANGE_NOT_SATISFIABLE` **before** upstream; ranged slice + `Content-Range` correct (E8) | ✅ Unit (`intersectRange` matrix) + E3 |
| TC-BR-12 | Download-only types | ZIP/Office/archives → attachment; SVG → attachment (scriptable); `disposition=inline` on those → `422 PREVIEW_UNSUPPORTED`; bad disposition → 400 pre-upstream | ✅ E3 |
| TC-BR-13 | MIME spoofing | File named `innocent.pdf` typed `application/x-msdownload` → served by Drive mimeType as attachment (extension never wins) (E14) | ✅ E3 |
| TC-BR-14 | Oversized media | Known size over cap, no Range → `413 PREVIEW_TOO_LARGE` with **zero** media calls; unknown-size over-cap upstream length → 413 before body; same file with in-cap Range → 206 slice | ✅ E3 |
| TC-BR-15 | Type gates | Folder/shortcut preview → 422; trashed → 404; unknown → 404; non-exportable native (Drawing) → 422; upstream media 403→403, 404→404, 416→416, 401→409+REAUTH mark | ✅ E3 |
| TC-BR-16 | Native export allowlist | Docs→pdf(default)/text/docx, Sheets→pdf/csv/xlsx, Slides→pdf/text/pptx; any other combo (incl. export param on non-native) → `422 PREVIEW_EXPORT_UNSUPPORTED` with **zero** export calls; oversized export → 413; upstream 500 → 502 | ✅ E3 + unit allowlist contract |
| TC-BR-17 | Filename sanitisation | CR/LF/quotes/backslash/control stripped (header-injection proof over HTTP); separators removed; >100 runes capped; unicode keeps RFC5987 `filename*` + ASCII fallback; empty/dots-only → `download<ext-from-mime>` | ✅ Unit + E3 |
| TC-BR-18 | Adapter request construction | Selective field masks (scan mask incl. md5), My-Drive-only flags `false/false`, path-escaped file IDs, folder-ID query escaping, scanner pageSize=100, media/export streaming (status passthrough, Range forwarding, transport-error ≠ HTTP error) | ✅ Unit (`drive_test.go`) |

## 8. FR5/FR7 (backend rules) + FR9 — Migration creation (`internal/migrations`)

| ID | Scenario | Expected | Status |
|---|---|---|---|
| TC-MIG-01 | Happy path create | `202 {migrationId, QUEUED, SCAN}`; migration + SELECTED roots + `migration.created` outbox in **one** transaction; client-supplied name/size ignored (server-fetched values stored); `destination_folder_id` = server-resolved root (never client-supplied) | ✅ E3 |
| TC-MIG-02 | Idempotent replay | Same key+body (incl. reordered items / spelled-out defaults) → same `202`, no duplicates | ✅ E3 + fingerprint unit tests |
| TC-MIG-03 | Key reuse, different body | `409 IDEMPOTENCY_CONFLICT` | ✅ E3 |
| TC-MIG-04 | Concurrent duplicate creates | 8 goroutines, same key → all `202`, identical ID, exactly 1 migration/idempotency row (unique-key race path) | ✅ E3 |
| TC-MIG-05 | Missing/malformed `Idempotency-Key`, broken JSON | 400; nothing created (E9) | ✅ E3 |
| TC-MIG-06 | Shape validation collects **all** violations | Bad mode/enums, empty selection, blank IDs, bad item types, client `destinationFolderId`, `includeShortcuts:true`, bad `sourceCleanup` → 400 with `details[]`; `>1000` roots → 400, exactly 1000 passes shape (E10) | ✅ Unit + E3 |
| TC-MIG-07 | Account validation | Not-owned source/destination → 404 (both named); non-ACTIVE → 422; missing capability each side → 422 with reconnect guidance; source==destination row **or** same Google identity on two rows → 422 (FR7 E1/E2) | ✅ E3 |
| TC-MIG-08 | Root re-validation (live) | Trashed/gone/type-changed roots → `422 UNPROCESSABLE_SELECTION` naming **every** offender in one response (valid roots not blamed, nothing queued) (E4) | ✅ E3 |
| TC-MIG-09 | Destination access (D-01 shares) | Unshared root → whole request rejected `422` naming each root + destination email to share with; no partial-scope migration (E5) | ✅ E3 |
| TC-MIG-10 | Shortcut roots | Shortcut+valid → 202 with `SHORTCUT:SKIPPED` root row (never traversed/copied as target); all-shortcut selection → 422 no eligible items (E6) | ✅ E3 |
| TC-MIG-11 | Google failure during validation | 500 on root fetch or empty destination `rootFolderId` → `502 UPSTREAM_UNAVAILABLE`, **no** migration/idempotency record; same-key retry after recovery succeeds (E2/E3) | ✅ E3 |
| TC-MIG-12 | Duplicate/overlapping roots | Repeated IDs deduped to one root row (first declaration wins — FR5 §3.2) | ✅ Unit + E3 |
| TC-MIG-13 | Auth guards on create | No session → 401; wrong Origin → 403 (pre-handler) | ✅ E3 |
| TC-MIG-14 | Create → scan end-to-end | PRESERVE folder create → scanner → `IN_PROGRESS/FOLDER_CREATE` with full manifest; FLATTEN → `FILE_COPY` (FR9→FR6 handoff, no Google calls in-request beyond validation) | ✅ E3 |
| TC-MIG-15 | Declared/actual type matrix (unit) | FILE/FOLDER match, mismatch invalid with declared-vs-actual reason; shortcut exception; 404/403 invalid vs 429/5xx/401/transport retryable | ✅ Unit `classifySourceFetch` |

## 9. FR6 — Discovery scanner (`internal/scanner`) + FR10 drain loop (`internal/worker`)

| ID | Scenario | Expected | Status |
|---|---|---|---|
| TC-SCAN-01 | PRESERVE folder tree | `College` SELECTED → `Projects`+files DISCOVERED, BFS `parent_item_id` chain, counters = inserted rows (4/2/2), scan `COMPLETED` → `FOLDER_CREATE`, all tasks COMPLETED, `migration.work_requested` outbox row (IDs only) | ✅ E3 |
| TC-SCAN-02 | Loose nested file PRESERVE | `A/B/file.pdf` → STRUCTURAL A(depth0,parent=source-root)/B(depth1) + file depth2; real `source_parent_id` retained (D-02) | ✅ E3 |
| TC-SCAN-03 | Loose file FLATTEN | No STRUCTURAL rows; phase → `FILE_COPY` directly (D-03) | ✅ E3 |
| TC-SCAN-04 | Shortcut in tree | Visible `SHORTCUT:SKIPPED:SHORTCUT_SKIPPED` row, **no** scan task (never traversed — cycle-safe) (E5) | ✅ E3 |
| TC-SCAN-05 | Trashed item returned by Drive | Defensively excluded from manifest (E11) | ✅ E3 |
| TC-SCAN-06 | Empty selected folder | Completes with just its row; counters correct | ✅ E3 |
| TC-SCAN-07 | Transient listing failure (500) | Task `RETRY_WAIT:UPSTREAM_UNAVAILABLE` with bounded backoff; after due time, page refetched, child inserted **once** (E1) | ✅ E3 (backoff fast-forwarded in DB) |
| TC-SCAN-08 | Permanent folder failure (403) | Task FAILED `PERMISSION_DENIED`; siblings still scanned (manifest maximised); migration `ACTION_REQUIRED` + scan `INCOMPLETE`; phase does **not** advance (E7) | ✅ E3 |
| TC-SCAN-09 | Google invalidates page token (400 mid-pagination, 150 children) | Task restarts at page 1; upserts dedupe; final rows 151/151 distinct, counters not inflated (E3/E10) | ✅ E3 |
| TC-SCAN-10 | Depth cap | Child folders beyond depth 100 recorded but not traversed; task FAILED `DEPTH_EXCEEDED` (unit boundary at exactly 100/101) (E9) | ✅ Unit |
| TC-SCAN-11 | Crash/resume simulation | Worker A seeds only → new Worker B instance completes; zero duplicates (E2) | ✅ E3 |
| TC-SCAN-12 | Overlapping roots (folder + file inside it) | File keeps `SELECTED` (never downgraded), single row, migrated once (E8) | ✅ E3 |
| TC-SCAN-13 | Seed failures | No source `rootFolderId` → `SOURCE_ROOT_UNKNOWN`; broken PRESERVE ancestor (404 parent) → `ANCESTOR_UNAVAILABLE`; both `ACTION_REQUIRED/INCOMPLETE` with no tasks seeded (E6, FR7 E8) | ✅ E3 |
| TC-SCAN-14 | Planning purity (unit) | `planSeed` (folder task, PRESERVE chains, dedupe of shared ancestors, FLATTEN no-ops), `planPage` (DISCOVERED rows, folder subtasks only, shortcut/trashed rules), `firstParent` fallback to concrete folder, size/modified parsing | ✅ Unit |
| TC-SCAN-15 | Retry classification/budget (unit) | Permanent = 400/401/403/404 (incl. wrapped errors); transient = 429/5xx/network; `retryDecision` backoff 5→10→20→40→60s cap; budget exhausted → FAILED | ✅ Unit |
| TC-WORK-01 | Drain loop shutdown | Pre-cancelled ctx → `Run` returns immediately without stepping; `sleepCtx` honours cancel vs elapsed | ✅ Unit |

## 10. FR8, FR10 (RabbitMQ), FR11–FR17 — defined cases, **not yet executable**

These requirements have no (or only partial) implementation. Cases below are
fully specified so they can be executed the moment the code lands; status
must not be read as "passed". Evidence for absence: route table in
`internal/server/server.go` (only FR1–FR4 + FR9 POST exist) and
`TestHealthLiveAndUnknownRoutes` asserting `/api/v1/migrations` GET → 405,
`/metrics` → 404.

### FR8 — Placement (pure function to be built over manifest + root IDs)

| ID | Scenario | Expected (implementation.md §3.4) |
|---|---|---|
| TC-FR8-01 | PRESERVE folder tree `College/Projects/Project1.pdf` | College→DROOT, Projects→mapped College, file→mapped Projects |
| TC-FR8-02 | PRESERVE loose file `A/B/file.pdf` (structural) | A→DROOT, B→mapped A, file→mapped B (full path recreated, D-02) |
| TC-FR8-03 | FLATTEN same selections | Zero folder mappings; every file expected parent = DROOT |
| TC-FR8-04 | Nested selected folder `X/B` (X unselected) | Folder is a placement root → DROOT (ancestors **not** recreated) |
| TC-FR8-05 | Shortcut rows / empty folder | Shortcut → NONE both modes; empty folder → mapping in PRESERVE, summary-only in FLATTEN |
| TC-FR8-06 | Unresolvable parent (parent neither DROOT-source-root nor manifest folder) | Item `BLOCKED` with scan-integrity reason — never guessed to root (E1) |

### FR10 — Outbox publisher / RabbitMQ / worker consumption

| ID | Scenario | Expected |
|---|---|---|
| TC-FR10-01 | Publisher crash after broker confirm, before `PUBLISHED` | Duplicate wakeup delivered; worker dedupes by DB state (E1) |
| TC-FR10-02 | RabbitMQ down at create/publish | Outbox stays PENDING with backoff; creation still 202; recovery scan wakes jobs on broker return (E2, §3.4) |
| TC-FR10-03 | Poison message (bad JSON/missing IDs) | Rejected to DLQ; valid work unaffected (E6) |
| TC-FR10-04 | Wakeup for terminal/paused migration; out-of-phase wakeup | Ack+discard / no-op pass; DB phase governs (E7) |
| TC-FR10-05 | Two workers claim concurrently | `SKIP LOCKED` single-owner per unit; stale-owner CAS write affects 0 rows (partially proven today by scanner claim SQL — extend to folder/file units) |
| TC-FR10-06 | Graceful `SIGTERM` | No new claims; in-flight outcomes persisted or left for FR14 reconciliation; exits within grace (E10) |

### FR11 — Folder creation + barrier (PRESERVE)

| ID | Scenario | Expected |
|---|---|---|
| TC-FR11-01 | Tree recreation order | Parent folder VERIFIED before any child create, under concurrent workers; root creates omit `parents` |
| TC-FR11-02 | Lost create response (timeout after Google created it) | Marker search (`driveshift_migration_id`+`driveshift_source_folder_id`) adopts exactly one match — destination has exactly one folder per mapping (E1) |
| TC-FR11-03 | Barrier | `FILE_COPY` never starts for dependents while any required mapping is pending/creating/retry/failed/blocked; zero-mapping jobs pass vacuously after scan |
| TC-FR11-04 | One branch permanently fails | Its subtree `BLOCKED`, sibling branch VERIFIED, migration cannot end COMPLETED (E3) |
| TC-FR11-05 | Verification rejects bad responses | Wrong name/MIME/parent/trashed → classified failure; absent `parents` ≡ root accepted; marker mismatch rejected |
| TC-FR11-06 | Duplicate names / multiple marker matches | Same-name siblings legal (keyed by markers/IDs); multiple matches → reconciliation-conflict, never a third create (E2/E5) |

### FR12 — File copy (destination-authenticated)

| ID | Scenario | Expected |
|---|---|---|
| TC-FR12-01 | PRESERVE + FLATTEN fixture jobs | Every file lands under FR8-planned parent with `driveshift_source_entry_id` marker; bytes never transit DriveShift (destination-auth `files.copy`) |
| TC-FR12-02 | Uncertain outcome (timeout/crash post-copy) | Marker adoption instead of duplicate copy (E1/E5) |
| TC-FR12-03 | Source deleted / share revoked / quota mid-copy | Per-item permanent/quota classification; siblings continue; copied files stay (E2–E4) |
| TC-FR12-04 | Native Workspace files | Copy identically; no MD5 expectation downstream; ACLs/comments not transferred (E7) |
| TC-FR12-05 | `COPIED` ≠ `VERIFIED` | Copy and verification statuses tracked separately on the item |

### FR13 — Verification

| ID | Scenario | Expected |
|---|---|---|
| TC-FR13-01 | Folder verify | id/name/mime/parents/markers all pass → VERIFIED + `verified_at`; absent-parents≡root accepted |
| TC-FR13-02 | File verify (binary) | Destination exists under expected parent; size/md5 match manifest snapshot when available (`METADATA_CHECKSUM`), else `METADATA` |
| TC-FR13-03 | Native files | No checksum demanded; metadata/parent verification only |
| TC-FR13-04 | Mismatch cases | Wrong parent/name/trashed/missing destination → FAILED verification, item reported, job ends partial (never COMPLETED) |
| TC-FR13-05 | Source mutated after scan | Copy holds current content; snapshot mismatch flagged (not silently “fixed”) |

### FR14 — Retry / recovery / resumability (beyond scanner-local rules already passed in §9)

| ID | Scenario | Expected |
|---|---|---|
| TC-FR14-01 | Full error taxonomy | 401→reauth path, 403→permanent, 404→permanent, 409→?, 429/5xx/network→retryable with exponential backoff+jitter, quota→action-required |
| TC-FR14-02 | Attempt budget | Default max 5 (configurable); exhausted → FAILED_PERMANENT with last error preserved |
| TC-FR14-03 | Uncertain-outcome protocol | `remote_operation_started_at` set + lease expiry → marker search first: one→adopt, none→retry create/copy, multiple→conflict; never blind re-create |
| TC-FR14-04 | Lease heartbeat + stale writer | Long Google call extends lease; expired-lease write after takeover is CAS-rejected |
| TC-FR14-05 | Manual retry eligibility | Verified items refused; blocked-by-parent items list their blocker; eligible units reset exactly |

### FR15 — Source cleanup (approval-gated trash)

| ID | Scenario | Expected |
|---|---|---|
| TC-FR15-01 | Approval required | No source item trashed without immutable `TRASH_SOURCE` approval (`confirm:true`); `KEEP_SOURCE` is terminal, zero writes |
| TC-FR15-02 | Scope snapshot | Only VERIFIED, owned, non-structural items in the approved scope are eligible; others reported with skip reasons |
| TC-FR15-03 | Double approval / wrong state | `409` already-approved; approval on non-completed job rejected |
| TC-FR15-04 | Partial cleanup failure | Failures itemised; verified copies untouched; trash failures resumable |

### FR16 — Progress / history / controls / audit read

| ID | Scenario | Expected |
|---|---|---|
| TC-FR16-01 | History list | Newest-first, pagination envelope, status filters per spec buckets |
| TC-FR16-02 | Detail & progress | Counts cross-checked against manifest rows (totals/verified/failed/blocked/pending), warnings surfaced (capacity), `destinationFolderId` echoes concrete root |
| TC-FR16-03 | Items + audit endpoints | Filterable item list with last-error objects; audit timeline secret-free, paginated |
| TC-FR16-04 | Pause/resume | Pause stops new claims (in-flight settles); resume re-dispatches current phase; invalid transitions → `409` naming current state |
| TC-FR16-05 | Cancel | `202 CANCEL_REQUESTED` → coordinator finalises `CANCELLED` once in-flight settles; terminal jobs reject cancel |
| TC-FR16-06 | Retry control | `retry` resets exactly eligible units (202 + `scheduledItems`); ineligible (verified/blocked) named in details |
| TC-FR16-07 | Polling discipline | Detail counts advance; clients stop at terminal (contract test vs apiDesign §7) |

### FR17 — Audit / observability / security / ops (beyond config+health already passed)

| ID | Scenario | Expected |
|---|---|---|
| TC-FR17-01 | Audit writes | Every state-changing action appends secret-free audit (no tokens/codes ever — grep-verifiable in tests) with actor + requestId |
| TC-FR17-02 | Metrics endpoint | `GET /metrics` Prometheus text, bounded label cardinality, auth/network-gated |
| TC-FR17-03 | Rate limits | Per-endpoint limits (reads/search/preview/auth-starts/create/controls) → `429 RATE_LIMITED` + `Retry-After` |
| TC-FR17-04 | Worker health | Worker `/health/ready` reflects DB **and** RabbitMQ reachability (API ready today only checks DB — passed in §2 env: live 200 without DB, ready via pool) |
| TC-FR17-05 | Secret hygiene | Client secret / tokens absent from logs, URLs, error bodies (asserted today for HTTP surface in TC-ACCT-06; extend to log capture) |
| TC-FR17-06 | Retention/purge | Terminal manifests/audit purged per retention config; active jobs untouched |

### Live-spike cases (need real Google accounts — 🟡)

| ID | Scenario | Expected |
|---|---|---|
| TC-SPIKE-S1..S5 | Destination scope gate (FR2 §3.2): root folder create, cross-account copy of shared item, verify-by-marker under candidate `drive.file`; expected `drive.file` failure on pre-existing folder (S4); full-`drive` fallback (S5) | MVP adopts `drive.file` **only if** S1–S3 pass; scope decision is config-only either way |
| TC-LIVE-01 | Two-account migration on real Drive | Folder+file copy end-to-end, destination-authenticated, markers present |
| TC-LIVE-02 | Token expiry mid-job (incl. Testing-mode ~7-day refresh death) | Transparent refresh / `REAUTH_REQUIRED`→`ACTION_REQUIRED` without data loss |

---

## 11. Test file map

| File | Covers |
|---|---|
| `internal/crypto/tokenbox_test.go` (pre-existing) + `tokenbox_more_test.go` | FR2 token encryption/AAD matrix |
| `internal/config/config_test.go` | FR17 env config, scope sets, cursor-key derivation/rotation, preview caps |
| `internal/auth/auth_test.go` | FR1 hash/guard units (DB behaviour in integration) |
| `internal/database/database_test.go` | Connect failure modes (migrations exercised by every integration test) |
| `internal/adapters/googledrive/google_test.go` | OAuth/PKCE/userinfo/about/storage-retry (fake transport) |
| `internal/adapters/googledrive/drive_test.go` | files.list/get/scan/media/export request construction |
| `internal/accounts/accounts_test.go` | FR2 capabilities, scope union, UUID, single-flight lock seam |
| `internal/accounts/storage_test.go` | FR3 normalisation matrix |
| `internal/accounts/browse_test.go` | FR4 page/order/search validation, cursor crypto + abuse matrix, item normalisation |
| `internal/accounts/preview_test.go` | FR4 Range intersection, mime classes, export allowlist contract |
| `internal/scanner/plan_test.go` | FR6 planning purity, retry classification/budget |
| `internal/migrations/service_test.go` | FR9 shape validation, fingerprint canonicalisation, fetch classification |
| `internal/server/server_test.go` | FR1/FR4 HTTP helpers, route table, auth guard, request IDs, error envelope |
| `internal/server/filename_test.go` | FR4 `Content-Disposition` sanitisation |
| `internal/worker/worker_test.go` | FR10 drain-loop shutdown |
| `internal/integration/helpers_test.go` | Fake Google transport + env/seed helpers (no tests) |
| `internal/integration/auth_test.go` | FR1 sign-in/session/CSRF/logout/cross-user (8 tests) |
| `internal/integration/accounts_test.go` | FR2 connect HTTP, upsert rules, token lifecycle, single-flight, validate, disconnect (7 tests) |
| `internal/integration/storage_browse_test.go` | FR3 storage matrix, FR4 browse/search/metadata (6 tests) |
| `internal/integration/preview_test.go` | FR4 preview text/stream/caps/exports (5 tests) |
| `internal/integration/scanner_test.go` | FR6 end-to-end scan scenarios (7 tests) |
| `internal/integration/migrations_test.go` | FR9 create/idempotency/validation matrix/create→scan (3 tests) |

## 12. Regression checklist for future changes

1. `go vet ./...` clean · `gofmt -l internal cmd` empty.
2. `go test ./... -count=1` green **without** `DRIVESHIFT_TEST_DATABASE_URL`
   (integration must SKIP, never fail, in plain CI).
3. With a test DB: `go test ./internal/integration/ -count=1` green.
4. After touching scanner SQL: re-run §9 (claim/lease paths are SQL-only
   bugs' natural habitat — BUG-01).
5. After touching auth/session: re-run §4 + flip BUG-05's test when the
   Origin policy is decided.
6. When FR11/FR12/FR13 land: implement §10 cases against the fake transport
   (extend `fakeGoogle` with `files.create`/`files.copy` + marker search)
   before any live-Google run; flip ⛔ rows to executed evidence here.
7. When FR16 lands: re-check `TestHealthLiveAndUnknownRoutes` expectations
   (GET `/api/v1/migrations` currently 405 by design).

---

*Evidence summary: 118 test functions executed green on 26 Dec 2026
(`go vet` clean; full suite pass with integration DB). Three production bugs
that would have broken sign-in (×2) and the entire scanner were found and
fixed by these tests; one security-policy gap (BUG-05) remains open by
design decision. FR8/FR11–FR17 execution paths are specified above as
blocked cases — not claimed as passed.*

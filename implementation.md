# DriveShift — Implementation Specification

> **Purpose:** For every functional requirement: *what* it must do, *how* we implement
> it (components, steps, algorithms), *edge cases* considered, and *acceptance criteria*.
> Database schema lives in `databaseDesign.md`; the HTTP/API contract lives in
> `apiDesign.md`. This document is written one FR at a time and reviewed before the
> next — see status table in §2.

| Field | Value |
|---|---|
| Sources | `DriveShift_Complete_Technical_Documentation.pdf` (typed spec v1.0, "A") + `2026-12-20 00-07-55.pdf` (handwritten notes, "B") |
| Stack (locked) | Go API + Go worker · Next.js · PostgreSQL (source of truth) · RabbitMQ |
| Deploy (locked) | Local `docker compose` first; public deploy later |
| Status | **FR1–FR10 — FINALIZED** (incl. review corrections). FR11–FR17 written — awaiting bulk review. |

---

## 1. Locked decisions (apply to all FRs)

| # | Decision | Consequence |
|---|---|---|
| D-01 | Copy model = **approach 1**: user shares selected source items with the destination account; worker calls `files.create`/`files.copy` **authenticated as destination**, server-to-server with Google. File bytes never pass through DriveShift. | Destination must actually have access to source items; preflight verifies this; inaccessible items = reported failure, never fake success. Google tokens are only ever sent **worker/API → Google**, never to the browser. |
| D-02 | **PRESERVE** recreates the full path from My Drive root for individually selected files (structural ancestor folders). | Scanner must walk *up* a selected file's parent chain as well as *down* selected folders. |
| D-03 | **FLATTEN** copies every discovered file to the destination root; no destination folders created. | Folder phase skipped entirely in FLATTEN. |
| D-04 | **Destination folder selection is a future enhancement.** MVP destination = destination account **root only**, stored as the destination account's **concrete root folder ID** (resolved server-side via `files.get("root")` — Drive v3 `about.get` no longer accepts a `rootFolderId` field selection, verified live 2026-12-29; never NULL/sentinel) in the destination-folder/parent columns — the future chosen folder will simply replace that value. | No destination-folder browser in MVP; workers compare concrete parent IDs, no NULL-root branching. |
| D-05 | **Google Photos transfer is a future enhancement**, not MVP. | MVP = Google Drive files/folders only. |
| D-06 | Restricted scopes handled in two tracks: **(1) now** — Google Cloud project in *Testing* mode with test users; **both connect intents request the full `drive` scope** (amended 2026-12-29 from live verification: `about.get` silently omits `storageQuota` and rejects other fields for `drive.readonly`/`drive.file`-only tokens, so the spike-gated split-scope design is superseded — see FR2 §3.2 and Appendix A); **(2) later** — publish + Google verification + security assessment before any public launch. Scopes attach to the OAuth authorization itself: **effective permission = scopes actually granted** (union after any upgrade); app source/destination labels are policy checks, not token sandboxing (FR2 §3.2). | Multi-day token expiry/reconnect must be handled gracefully from day one. |
| D-07 | Google OAuth tokens are **never sent to the client** and never logged. Encrypted at rest, AES-256-GCM with AAD bound to the account. Handwritten note B-FR1 ("send access token to client") is **superseded**. | Frontend only ever holds the DriveShift app session cookie. |
| D-08 | Defaults assumed (object in review): max retries **5, configurable**; browsing *into* folders always allowed (checkbox = selection, preview ≠ selection); shortcuts/Shared Drives/permission-transfer **deferred** in MVP (shortcuts recorded + reported, not silently copied). | Revisitable per-FR. |
| D-09 | **All API endpoints are version-prefixed `/api/v1/`** — e.g. `/api/v1/auth/login`, `/api/v1/auth/logout`, `/api/v1/me`, and every future resource (`accounts`, `migrations`, …) continues under the same prefix. Breaking contract changes bump to `/api/v2/`; no unversioned API endpoints. (Only infra probes `/health/*` and `/metrics` live outside the prefix.) | Every FR's endpoint references use the `/api/v1/` prefix. |
| D-10 | **Optimise for development time, storage space, and runtime/API efficiency:** (a) *Time* — spike first, then vertical slices (happy path → hardening → polish), official Go Drive client, no heavy frameworks; (b) *Space* — approach 1 moves **zero file bytes** through our servers and stores none (no object storage/temp files); DB holds only IDs, selective metadata, checkpoints, and small audit JSON — queue messages carry IDs only; targeted/partial indexes instead of broad ones; retention + purge of terminal manifests/audit logs (FR17); reconciliation prevents duplicate destination copies wasting destination quota; (c) *Efficiency* — manifest is written once and never re-discovered, verification is selective (`files.get`/`appProperties`, no full destination scans, no download-to-hash), bounded per-account concurrency with rate-limit backoff (quantified in FR10/FR14), previews stream with no whole-file buffering, frontend polls only active views. No Redis/SSE in MVP. | Every FR must state its storage/API-cost impact; features that add bytes, duplicate Google calls, or unbounded polling are rejected by design review. |

---

## 2. FR index & traceability

| Impl FR | Requirement | Handwritten (B) | Typed spec (A) | Status |
|---|---|---|---|---|
| FR1 | Authentication | B-FR1 | A FR-01, FR-02 (part) | ✅ **Finalized** |
| FR2 | Connect multiple Google accounts | B-FR2 | A FR-02, FR-03 | ✅ **Finalized** |
| FR3 | Storage analysis | B-FR3 | A FR-10 (part), §6.4 | ✅ **Finalized** |
| FR4 | Drive browser (+ search, preview) | Frontend notes | A FR-04, FR-05, FR-06 | ✅ **Finalized** |
| FR5 | Selection semantics | B-FR6 cases | A FR-07 | ✅ **Finalized** |
| FR6 | Discovery / manifest (BFS, durable) | B-FR4, B-FR5 | A FR-11 | ✅ **Finalized** |
| FR7 | Destination selection (MVP: account + root) | B-FR8 | A FR-08 (deferred part) | ✅ **Finalized** |
| FR8 | Automatic placement (PRESERVE/FLATTEN resolution) | B-FR9, B Option a/b | A FR-09 | ✅ **Finalized** |
| FR9 | Migration creation + preflight | — | A FR-10 | ✅ **Finalized** |
| FR10 | Background processing (outbox, RabbitMQ, worker) | B-FR10 | A FR-18, FR-19 | ✅ **Finalized** |
| FR11 | Folder creation phase + barrier (PRESERVE) | B-FR11 (1) | A FR-12, FR-13 | ✅ Written — awaiting review |
| FR12 | File copy phase (destination-authenticated) | B-FR11 (2) | A FR-14 | ✅ Written — awaiting review |
| FR13 | Verification | B-FR11 | A FR-15 | ✅ Written — awaiting review |
| FR14 | Retry, recovery, resumability | B Retry cases 1–3, max-retry cases | A FR-16, FR-17, FR-20 | ✅ Written — awaiting review |
| FR15 | Source cleanup (approval-gated) | B-FR12 | A FR-23 | ✅ Written — awaiting review |
| FR16 | Progress, history, pause/resume/cancel | B-FR14, B-FR15, feature 4–5 | A FR-21, FR-22 | ✅ Written — awaiting review |
| FR17 | Audit, observability, security | — | A FR-24, §9 | ✅ Written — awaiting review |

Complete end-to-end flow, database design, and API documentation are written after
all FRs above are reviewed (`databaseDesign.md`, `apiDesign.md`).

---
---

# FR1 — Authentication

**Traces to:** B-FR1 (OAuth 2.0, Google API console, client ID/secret in `.env`),
corrected by A FR-01/FR-02. **Depends on:** nothing. **Needed by:** every other FR.

## 1. Requirement

The platform must know *which DriveShift user* is making every request before
exposing any account, Drive, or migration data. Two different Google interactions
must not be conflated:

| Layer | Question it answers | Scopes | Token stored? |
|---|---|---|---|
| **A. DriveShift sign-in** | "Who is logged into DriveShift?" | `openid email profile` only | No refresh token needed; app session issued instead |
| **B. Drive account connection** (FR2) | "Which Google Drive identities may DriveShift act as?" | Drive scopes, offline access | Yes — encrypted refresh token, server-side only |

Signing in does **not** connect a Drive account, and connecting a Drive account
does not sign anyone in. A user may sign in with Google account X and connect
Drive accounts X, Y, Z (or only Y, Z).

## 2. Corrections to B-FR1 (decided)

| B-FR1 says | We implement | Why |
|---|---|---|
| "We get the access token & send that to the client; client uses that for subsequent requests" | Client receives only an opaque **DriveShift session cookie**; Google tokens stay server-side | A Google access token in browser JS/localStorage is stealable (XSS) and too powerful (Drive-wide). Superseded per D-07. |
| Client ID/secret in `.env` used "during login of the user" | ✅ Kept — server-side env/secret store only, never in frontend bundle | Frontend must never contain the client secret. |
| Auth = one Google login | Two layers (sign-in vs Drive connect), §1 above | Connecting a *second* account must not change who is logged in; sign-in needs no Drive scopes. |

## 3. How it is implemented

### 3.1 Components

- **Next.js frontend** — "Sign in with Google" button; calls backend start endpoint;
  on return, bootstraps identity via `GET /api/v1/me` (contract in `apiDesign.md`).
- **Go API** — owns all OAuth endpoints, user upsert, session issue/revoke.
  Middleware resolves the session → authenticated `user_id` injected into request
  context for *every* protected handler. Handlers never trust a `user_id` from
  the client.
- **PostgreSQL** — `users`, session records, one-time OAuth `state` records
  (exact schema in `databaseDesign.md`).

### 3.2 Sign-in flow (authorization-code + PKCE)

```mermaid
sequenceDiagram
    participant U as Browser (Next.js)
    participant API as Go API
    participant G as Google OAuth / userinfo
    participant DB as PostgreSQL
    U->>API: GET /api/v1/auth/login?returnTo=<allowlisted path>
    API->>DB: store state (+PKCE verifier, nonce, expiry 10 min; user-bind = NULL for sign-in)
    API-->>U: 302 → accounts.google.com (openid email profile, S256)
    U->>G: user consents
    G-->>API: GET /api/v1/auth/google/callback?code&state
    API->>DB: validate state (exists, unused, unexpired) → consume it
    API->>G: POST token endpoint (code + verifier + client secret)
    G-->>API: id_token / access token
    API->>G: GET userinfo (stable `sub`, email, name)
    API->>DB: upsert user by (provider, provider_subject)
    API->>DB: create session (store SHA-256 hash of token only)
    API-->>U: 302 → returnTo, Set-Cookie: driveshift_session (HttpOnly)
    U->>API: GET /api/v1/me (cookie) → user profile
```

Steps and rules:

1. **Start:** API generates `state` (≥32 random bytes), PKCE `code_verifier` +
   `S256` challenge, and `nonce` (for id_token replay protection). All three are
   stored server-side keyed by `state`, expiry **10 minutes**, single-use. The
   shared OAuth-state record also has a `user-bind` field, but for **normal
   sign-in it is NULL** — there is no previously authenticated user to bind to.
   The nullable field is retained so the same state infrastructure can be reused
   for authenticated operations (FR2 account connection/linking), where
   user-binding **is** required and enforced.
   `returnTo` is accepted only if it is a relative path on an allowlist
   (default `/`); arbitrary absolute URLs are rejected to prevent open redirects.
2. **Google consent:** scopes `openid email profile` only — *no Drive scopes and
   no `offline` access in this flow* (decision: sign-in must work even if the
   user later revokes Drive access; also keeps the sign-in screen minimal).
3. **Callback:** validate `state` first (mismatch/expired/replayed → fail closed,
   no session, generic error page). Consume the state *before* token exchange so
   a replayed callback can never succeed twice. Exchange code server-side.
4. **Identity:** call Google `userinfo` with the access token and take the stable
   **`sub`** claim as the user key — never email alone (emails change and can be
   re-issued). If an `id_token` is used instead, verify issuer, audience (= our
   client ID), expiry, and `nonce`.
5. **Upsert user** by `(provider='GOOGLE', provider_subject)`:
   - **One Google sign-in identity maps to exactly one DriveShift user.** The
     `(provider, provider_subject)` pair is the unique key of the app user.
   - **Repeated sign-ins with the same Google identity reuse the existing
     user** (update `email`/`display_name` only); they never create a second
     DriveShift user.
   - **Email changes do not create another user** — matching is by stable
     `sub`, so a changed email simply updates the same row (E6).
   - **Connecting a Google Drive account (FR2) neither creates nor changes the
     authenticated DriveShift user.** Drive connections are credentials owned
     by the currently signed-in user; they are not sign-in identities.
   A `DISABLED` user (status column) gets no session.
6. **Session issue:** generate opaque session token (≥32 random bytes, prefixed
   e.g. `ds_sess_`), store only its **SHA-256 hash** server-side with
   `created_at`, idle expiry **24 h** (sliding), absolute expiry **7 days**.
   Set cookie `driveshift_session`: `HttpOnly`, `SameSite=Lax`,
   `Path=/`, `Secure` in production (in local docker dev, `Secure=false` behind
   an explicit env flag only). Rotate (new token + invalidate old) after sign-in
   to prevent session fixation, and on sensitive actions (connect/disconnect
   account, approve cleanup — FR2/FR15).
   **Throttled activity writes:** do **not** update `last_activity_at`/idle
   expiry in PostgreSQL on every request — polling/browse endpoints would turn
   reads into constant writes. Persist the slide **at most once per 5 minutes
   per session** (write only if the stored activity timestamp is ≥5 min old;
   the next request after that writes once and resets the window). The absolute
   expiry never slides.
7. **Every request:** auth middleware loads the session by token hash and
   **checks idle/absolute expiry and user status on every request** (expiry
   enforcement is never throttled), slides idle expiry subject to the 5-minute
   write throttle in step 6, and injects `user_id`.
   No/invalid/expired session → `401`. Handler scoping: all account/migration/
   preview queries filter by `user_id`; an ID belonging to another user → `404`
   (not `403`, to avoid ID enumeration — final codes fixed in `apiDesign.md`).
8. **Bootstrap:** frontend calls `GET /api/v1/me` on load; `401` → show sign-in screen.
9. **Callback replay / double-submit protection:** code and state are both
   single-use; a second identical callback fails at state validation.
10. **CSRF protection (defence in depth — `SameSite=Lax` alone is NOT complete
    CSRF protection):**
    - **Validate `Origin` on every state-changing request**
      (`POST`/`PUT`/`PATCH`/`DELETE`): the `Origin` header must be present and
      exactly match an allowlisted frontend origin for the environment;
      **unexpected origins are rejected before the handler runs** (exact status
      code in `apiDesign.md`). Safe methods (`GET`/`HEAD`/`OPTIONS`) are exempt.
    - Cookie hardening backs this up, never replaces it: `HttpOnly`,
      `SameSite=Lax`, `Secure` in production (step 6).
    - **OAuth callbacks are protected by the one-time `state` parameter**
      (unpredictable, purpose-bound, 10-minute expiry, consumed on first use —
      steps 1/3), so a forged cross-site callback cannot complete a flow.
      For FR2's authenticated connect flow, `state` additionally binds the
      initiating user/session.

### 3.3 Logout

`POST /api/v1/auth/logout`: server deletes/revokes the session row (immediate, all
devices/tabs using that token lose access), clears the cookie, returns `204`.
Logout does **not** disconnect connected Drive accounts and does **not** revoke
Google tokens — that is FR2's separate, explicit disconnect action. Logout is a
POST (not GET) and CSRF-protected like all state-changing calls (Origin
validation + `SameSite` cookie per §3.2 rule 10; exact errors in `apiDesign.md`).

### 3.4 OAuth client setup (environment)

- One Google Cloud OAuth **web client** for MVP serving both flows, distinguished
  by `state` purpose and scope set; redirect URIs allowlisted per environment
  (local callback + production callback). *(Alternative — separate clients for
  sign-in vs Drive-connect — noted; does not reduce verification burden, since
  verification is per-scope-requested-by-app. Revisit only if credential hygiene
  demands it.)*
- `GOOGLE_CLIENT_ID` / `GOOGLE_CLIENT_SECRET` in server env/secret manager only.
- Testing-mode note (D-06): the sign-in scopes themselves need no verification,
  but the shared app will show Google's "unverified" warning once Drive scopes
  are requested in FR2 — acceptable for test users during development.

## 4. Edge cases

| # | Case | Handling |
|---|---|---|
| E1 | Session expired/idle-timed-out mid-work | `401`; frontend redirects to sign-in, preserving `returnTo`. Background jobs are unaffected (worker auth is from stored Drive tokens, FR2/FR14). |
| E2 | `state` missing, expired (>10 min), or reused | Fail closed; no token exchange, no session; generic error (no detail leak). |
| E3 | User denies consent (`error=access_denied`) or closes tab | No user/session created; state expires unused. |
| E4 | Code replayed or exchange fails (revoked/expired code) | State already consumed → fails; user restarts sign-in. Log provider error *code* only — never codes/tokens. |
| E5 | `userinfo` fails or returns no `sub` | No session; retryable server error. Never fall back to email-as-key. |
| E6 | Same Google identity signs in again / email changed | Same user row (matched by `sub`); display email updated. |
| E7 | Malicious `returnTo` (absolute/`//evil.com`) | Rejected at start; fallback to `/`. |
| E8 | Session fixation (attacker plants cookie pre-login) | New token issued at sign-in; pre-login sessions are guest-only/none and invalidated. |
| E9 | User tries another user's migration/account ID (guessed UUID) | Scoped query → `404`; audit-logged by FR17. |
| E10 | Disabled user, or user deleted | Existing sessions rejected at middleware; `401`. |
| E11 | Multiple tabs/devices | Independent sessions allowed; logout in one kills only that session. "Log out everywhere" = future enhancement. |
| E12 | Clock skew on token/JWT expiry checks | Small leeway (≤60 s) when validating expiry; idle/absolute session expiry is server-clock only. |
| E13 | Local dev over plain HTTP | `Secure` cookie flag from env; default secure in every non-dev profile; never downgrade silently in production config. |
| E14 | Sign-in identity differs from connected Drive accounts | By design (§1): e.g. sign in with Google A → `USER001`; connect B (source) and C (destination) — both connected accounts belong to `USER001`. Another DriveShift user signing in with Google D may connect the **same Google B** and gets a **separate** connected-account row under their user (FR2 §3.4). **Connecting a Google Drive account associates its credentials with the currently authenticated DriveShift user; it does not create another DriveShift user or change the authenticated identity.** |
| E15 | Cross-site forged state-changing request carrying the session cookie | Rejected by Origin validation (§3.2 rule 10) before the handler — `SameSite=Lax` is only a backstop. Forged OAuth callback is rejected by one-time `state` validation. |

## 5. Acceptance criteria

- [ ] Unauthenticated request to any protected endpoint → `401`; owned-resource
      requests succeed only with a valid session.
- [ ] Full sign-in round-trip creates exactly one user per Google `sub`, survives
      email changes, and lands the browser on the allowlisted `returnTo`.
- [ ] Replayed state/code, expired state, and denied consent all produce **no**
      session.
- [ ] Google access/refresh tokens and client secret never appear in frontend
      responses, URLs, or logs (grep-verifiable).
- [ ] Logout immediately invalidates the session (next call → `401`) while
      connected Drive accounts remain intact.
- [ ] Another user's resource ID (account/migration) returns `404`, not data.
- [ ] Repeated sign-ins with the same Google `sub` (including after an email
      change) reuse one DriveShift user; connecting Drive accounts never
      creates/changes the authenticated user (E14 scenario), and the same Google
      account connected by a second DriveShift user gets its own FR2 row.
- [ ] Session activity writes are throttled: a burst of polling requests within
      5 minutes causes at most one session-row update, while an expired session
      is still rejected on the very next request.
- [ ] A state-changing request with a missing/unexpected `Origin` is rejected
      before its handler; forged/replayed OAuth callbacks fail state validation.

## 6. Deferred to later documents

- `users` / sessions / OAuth-state table columns, indexes → `databaseDesign.md`.
- Exact endpoints, status codes, error envelope → `apiDesign.md`
  (`GET /api/v1/auth/login`, `GET /api/v1/auth/google/callback`, `GET /api/v1/me`,
  `POST /api/v1/auth/logout`).
- Email/password or non-Google sign-in, MFA, "log out everywhere" → future.

---

*FR1 finalized.*

---
---

# FR2 — Connect multiple Google accounts

**Traces to:** B-FR2 (connect complete accounts via OAuth 2.0, encrypt both tokens
in PostgreSQL, refresh on expiry, AES-256-GCM + AAD bound to user), B-frontend
("add more accounts", "account already exists"), A FR-02/FR-03.
**Depends on:** FR1 (authenticated DriveShift user; state bound to that user).
**Needed by:** FR3–FR15 (every Drive operation acts as a connected account).

## 1. Requirement

One DriveShift user can connect **multiple Google identities** and later pick any
of them as a migration's source or destination. Connections are long-lived
(worker runs unattended after the browser closes), so each connection stores
Google credentials encrypted server-side and refreshes access tokens itself.
No Google token ever reaches the browser (D-07).

## 2. Corrections / refinements to B-FR2 (decided)

| B-FR2 says | We implement | Why |
|---|---|---|
| "We connect complete accounts… we use OAuth 2.0… encrypt both tokens and store in PostgreSQL" | ✅ Kept, plus **initial scope sets by connect intent** (§3.2): source intent requests read-only Drive scope; destination intent requests the write scope the Phase-0 spike proves. Scopes belong to the OAuth authorization, so **effective permission always = scopes actually granted** (union after upgrades) — the app's source/destination label does not sandbox a token. | Least privilege *at connect time* (a source-intent token starts read-only), and an honest verification/security story (D-06). |
| "When the access token expires we take the refresh token & receive the new access token" | ✅ Kept, done centrally by a shared credential service (§3.5) with single-flight refresh per account. | API and worker must refresh identically and must not stampede Google with parallel refreshes. |
| AES-256-GCM "using Associated Data (AAD) to bind a Google token to a specific userId" | ✅ Kept and strengthened: AAD = `driveShift:v1:<user_id>:<account_id>` for every encrypted token. | Ciphertext copied to another user/account row (DB tamper/migration bug) fails decryption instead of silently working. |
| (Frontend) "If account already exists (return account exists)" | ✅ Kept, scoped per DriveShift user: reconnecting the same Google identity **for the same user** updates that user's row and reports "account exists — reconnected". Uniqueness is **`UNIQUE(user_id, provider, provider_subject)`** — the same Google account connected by two DriveShift users creates two independent rows (§3.4). | No duplicate rows/cards for one user; different DriveShift users never share/overwrite each other's tokens. |

## 3. How it is implemented

### 3.1 Components

- **Next.js accounts page** — list of connected accounts ("add more accounts"
  button per B), per-account status/role badges, connect/reconnect, validate,
  disconnect actions. The page never receives tokens — only safe metadata.
- **Go API** — connect start/callback, account list/get/validate/disconnect.
- **Credential service** (shared Go package used by API *and* worker) —
  decrypt-on-demand, access-token refresh, encrypt-on-store. The Google Drive
  adapter (FR4+) only ever asks this service for a currently-valid access token;
  it never handles refresh tokens or raw client secrets.
- **PostgreSQL** — one row per (**DriveShift user × Google identity**)
  connection; the same Google account connected by two DriveShift users is two
  independent rows with independent tokens (schema in `databaseDesign.md`):
  owner user, provider subject, email/display name,
  encrypted access + refresh tokens, token expiry, granted scopes, status,
  last-refresh/last-validated timestamps.

### 3.2 Scopes: connect intent vs granted authorization (D-06, spike-gated)

**Key distinction.** Google OAuth scopes are granted to an **OAuth authorization
(the token)**, not to our app's "source"/"destination" labels. The role chosen
in our UI is only a *connect intent* that decides which scopes we **initially
request**. From then on:

- **Effective permission = the scopes actually granted to that authorization**
  (stored per account row from the token response). After a scope upgrade the
  granted set is the **union** of old + new scopes — e.g. an identity first
  connected with source intent (`drive.readonly`) and later upgraded with
  destination intent **no longer has a read-only token**; its effective
  permission now includes the write scope too. Docs/UI must never describe an
  upgraded token as "read-only source token".
- **`canSource` / `canDestination` are application-level policy checks**
  computed from granted scopes (`canSource = has(drive.readonly) ∨ has(drive)`;
  `canDestination = has(<destination scope>) ∨ has(drive)`). They are **not a
  security boundary of the token itself**: while our server holds a token it
  could technically exercise any granted scope. Our controls are therefore:
  tokens stay server-side only (D-07), each code path uses only the capability
  the current job role needs, and least-privilege *initial* scope requests keep
  most connections narrow.

Initial scope sets by connect intent (server-config, spike-gated — §3.2 gate):

| Connect intent (app label) | Scopes initially requested | Effective permission at that point |
|---|---|---|
| Sign-in (FR1, identity only) | `openid email profile` | No Drive access (not a Drive connection) |
| **Source intent** | `openid email profile` + `https://www.googleapis.com/auth/drive` (full Drive scope — see gate resolution below) | Full Drive access; capability checks read it as both source- and destination-capable. Browse/list/search/preview (FR4), preflight reads (FR9), storage quota (FR3) |
| **Destination intent** | `openid email profile` + `https://www.googleapis.com/auth/drive` (same full scope) | Full Drive access: create/copy/verify in destination root (FR11–FR13), destination-authenticated lookups. The original candidate `drive.file` was **not adopted** (gate resolution below) |

**Destination-scope decision gate (Phase-0 spike — blocks finalizing this scope):**
`drive.file` only covers files the app itself created/opened, so sufficiency
must be *proven*, including the cross-account copy under the chosen scope:

| # | Spike scenario (as destination Account B) | `drive.file` expected | Action if it fails |
|---|---|---|---|
| S1 | Create a folder at B's root with `appProperties` markers | Should pass (app-created) | Fall back to full `drive` |
| S2 | `files.copy` a source file **shared with B** (D-01) into B's root / into an app-created folder | Must prove — **unverified until spiked** | Fall back to full `drive` |
| S3 | `files.get` + `appProperties` search to verify/recover S1/S2 items | Must prove (FR13/FR14 recovery depends on it) | Fall back to full `drive` |
| S4 | Copy into a **pre-existing** B folder the user made in Drive UI (e.g. "Migrated Files") — not app-created | **Expected to fail under `drive.file`** (proves the limitation) | N/A for MVP (root-only, D-04). The future destination-folder feature must re-decide: upgrade destination intent to full `drive`, or a picker-granted-access design — never assume `drive.file` covers it. |
| S5 | Repeat S1–S3 with full `drive` | Should pass | If S5 also fails, approach-1 copy model itself is revisited |

Decision rule: MVP may adopt `drive.file` **only if S1–S3 pass**; otherwise the
destination intent requests full `drive`. Scope sets live in server config

> **Gate resolution (2026-12-29, live verification — supersedes the spike
> plan above):** the spike was never run as a formality because production
> behaviour proved decisive first: with `drive.readonly`+`drive.file` tokens,
> `about.get` returns HTTP 200 with `storageQuota` **silently omitted**,
> rejects `rootFolderId`/`quotaLimit` selections with 400
> `invalidParameter`, and v3 quota fields are named
> `limit`/`usage`/`usageInDrive`/`usageInTrash` (not the v2 `quota*` names).
> Both intents therefore request the full `drive` scope (single-connect
> model: one consent, account usable as both roles). The spike table above
> is retained as the historical record of the gate. S4's warning still
> stands for the future destination-folder feature under any narrower
> scope.
(`GOOGLE_SOURCE_SCOPES`, `GOOGLE_DESTINATION_SCOPES`) so the outcome is a config
change, not a redesign. The same identity wanted in both roles (A→B today, B→A
tomorrow) is a **scope upgrade** on the same row: reconnect with the other
intent's scopes + `include_granted_scopes=true`; granted scopes union in the
token response and become the row's effective permission (both capability
checks may then be true).

### 3.3 Connect flow

```mermaid
sequenceDiagram
    participant U as Browser (Next.js accounts page)
    participant API as Go API
    participant G as Google OAuth / userinfo
    participant DB as PostgreSQL
    U->>API: POST /api/v1/accounts/google/connect {role, returnTo, reconnectAccountId?, forceConsent?}
    API->>DB: store CONNECT state bound to (user_id, session, role), PKCE, 10 min
    API-->>U: 302 → Google (offline, intent scopes, include_granted_scopes, prompt=consent ONLY if needed (rule 2 below))
    U->>G: user picks Google account & consents
    G-->>API: GET /api/v1/accounts/google/callback?code&state
    API->>DB: validate + consume state; check state.user_id == session user
    API->>G: exchange code (server-side) → access + refresh tokens, granted scopes
    API->>G: userinfo → provider subject (sub), email, name
    API->>DB: upsert account (§3.4), encrypt tokens (AES-256-GCM, AAD=user+account)
    API-->>U: 302 → returnTo (accounts page shows new/updated card)
```

1. **Start — `POST /api/v1/accounts/google/connect`** (session required; body:
   `{role: "source"|"destination", returnTo?, reconnectAccountId?, forceConsent?}`).
   Initiating a connection **creates server-side state** and starts an
   authorization flow, so it is a POST, not a GET. The server stores the
   `state`+PKCE record (purpose `CONNECT`, `user_id`, session id, requested
   intent, 10-minute single-use expiry — same hardening as FR1 §3.2) and
   responds with a redirect to Google; the frontend triggers this as a
   top-level browser navigation/form submit, not an XHR `fetch` (exact response
   mechanics in `apiDesign.md`).
2. **Google consent:** `access_type=offline` (required to receive a refresh
   token), scopes for the requested intent (§3.2),
   `include_granted_scopes=true` (upgrades keep previously granted scopes).
   **`prompt=consent` is conditional, not automatic** — forcing Google's consent
   screen on every reconnect is needless friction, and without it Google may
   simply omit a new refresh token (handled by E4). Add `prompt=consent` only
   when we actually need Google to (re)issue authorization:

   | Situation | `prompt=consent`? |
   |---|---|
   | First-ever connection of this identity **for this user** (no stored refresh token can exist yet) | ✅ Yes — a refresh token must be issued |
   | Scope upgrade (requested scopes exceed the reconnecting row's granted scopes) | ✅ Yes — new grant must be approved |
   | Reconnect because the row is `REAUTH_REQUIRED` (refresh rejected/missing) | ✅ Yes — a fresh refresh token is the point |
   | User explicitly chose "approve access again" (`forceConsent=true`) | ✅ Yes |
   | Routine reconnect, same scopes, stored refresh token present | ❌ Omit — no forced consent screen; if Google returns no new refresh token we keep the stored one (E4) |
3. **Callback:** validate+consume state; **state's `user_id` must equal the
   current session user** — a connect flow started by user U cannot complete
   under user V's session. Exchange the code server-side; fetch `userinfo`.
4. **Persist** per §3.4, then redirect to the allowlisted `returnTo`
   (default `/accounts`). The frontend re-fetches the account list; no token,
   code, or scope detail beyond safe metadata is ever sent to it.

### 3.4 Account identity & upsert rules

- Keyed **per DriveShift user**: `UNIQUE(user_id, provider, provider_subject)`
  — **never by email** (emails change; subjects don't). The same Google account
  connected by two DriveShift users therefore gets **two independent rows**
  (separate authorizations, tokens, scopes, status). This supersedes typed
  spec A's global-unique suggestion; `databaseDesign.md` must use the composite.
- **First connect for this user:** generate the account UUID first, then encrypt
  tokens with AAD bound to `(user_id, account_id)`; insert a row owned by the
  current user.
- **Same identity, same user (reconnect/upgrade):** update **only that user's
  row** — email/display name, granted scopes (union = new effective permission,
  §3.2), encrypted tokens, expiry, status → `ACTIVE`, `last_token_refresh_at` —
  and surface "account exists — reconnected" to the UI (B-frontend). Empty
  refresh token in the response **must not** overwrite the stored one (E4).
- **Same identity, different DriveShift user:** create that user's **own** row
  from their own authorization; never read, reuse, or overwrite the other
  user's row/tokens. Example:

  | connected_accounts.id | user_id | provider | provider_subject | email |
  |---|---|---|---|---|
  | ACC001 | USER001 | GOOGLE | `google_sub_123` | user@gmail.com |
  | ACC002 | USER002 | GOOGLE | `google_sub_123` | user@gmail.com |

  (Rows are DB-independent; note a provider-side revocation by the Google user
  could still kill both grants at Google — status is then learned per row on
  next refresh/validate.)
- **New row for this user, no refresh token returned:** do not store a
  half-usable account; return a "reconnect and approve access" result (retry
  with `forceConsent=true`, §3.3 rule 2). Existing row + omitted refresh token
  is the E4 keep-stored-token case instead.

### 3.5 Token lifecycle (credential service)

- **On use:** Drive adapter requests a valid access token for an account.
  If `token_expires_at` is safely in the future → decrypt + return.
  If expired/expiring (<60 s leeway) → refresh with the stored refresh token,
  encrypt + persist the new access token/expiry, update
  `last_token_refresh_at`, return it.
- **Single-flight per account:** concurrent API/worker refreshes for the same
  account serialize (in-process mutex + DB row lock/CAS on
  `lease_version`-style update in `databaseDesign.md`) so Google sees one
  refresh, and a rotated token is never clobbered by a stale writer.
- **Refresh rejected (`invalid_grant` — revoked, password changed, or Testing-mode
  ~7-day expiry, D-06):** mark account `REAUTH_REQUIRED`; callers surface
  "reconnect this account" (FR16). Never retry-loop a dead refresh token.
- **Decryption failure (wrong key/AAD — tampered or migrated ciphertext):**
  treat as `REAUTH_REQUIRED`, alert via logs/metrics (FR17), **never** fall
  back to plaintext or to another row's token.

Persisted `status` vocabulary (MVP; `databaseDesign.md` finalises columns):

| Status | Meaning | Set when |
|---|---|---|
| `ACTIVE` | Refresh token believed valid; role usability is then decided by the capability checks over granted scopes (§3.2) | Connect, reconnect, successful validate/refresh |
| `REAUTH_REQUIRED` | No usable refresh path (rejected/empty/decrypt-failed) | Refresh `invalid_grant`, decryption failure |
| `DISCONNECTED` | User disconnected; tokens cleared (§3.7) | Disconnect action |

Access-token expiry alone does **not** change persisted status — refresh is
transparent on next use. (Typed spec A also listed `EXPIRED`/`REVOKED`; MVP
collapses them into the table above — flagged for `databaseDesign.md` review.)

### 3.6 List / get / validate a connection

- `GET /api/v1/accounts` — caller's accounts only, safe metadata: internal UUID,
  email, display name, provider, status, **derived capabilities**
  (`canSource`/`canDestination`), granted scopes, `lastValidatedAt`,
  `lastTokenRefreshAt`. Frontend sends these **UUIDs** (never emails) when
  creating migrations (FR9).
- `GET /api/v1/accounts/{accountId}` — same shape for one owned account;
  another user's ID → `404` (FR1 rule).
- `POST /api/v1/accounts/{accountId}/validate` — server-side health check:
  ensure a valid access token (refreshing if needed), then a minimal Drive call
  (`about.get` for user/storage, FR3). Success → `ACTIVE` +
  `last_validated_at`. Refresh failure → `REAUTH_REQUIRED` with a user-actionable
  "reconnect" result. Validate never returns tokens.

### 3.7 Disconnect

`DELETE /api/v1/accounts/{accountId}` (contract in `apiDesign.md`), session +
ownership required, explicit confirm from the UI:

1. **Active-migration guard:** if any non-terminal migration references this
   account (as source or destination), reject and tell the user to finish,
   pause, or cancel those jobs first. Terminal history does not block.
2. **Revoke at Google (best effort):** call Google's token-revoke endpoint with
   the refresh (or access) token. Failure (e.g. offline) does not block step 3;
   it is logged.
3. **Soft-disconnect locally:** clear both encrypted tokens + expiry, set
   `DISCONNECTED`. The row is kept (migration history/FKs stay intact; the
   account disappears from pickers and cannot be used for new jobs).
   Reconnecting the same identity later reactivates this same row/UUID (§3.4).
4. Disconnecting is **not** FR1 logout and does not affect the session or other
   accounts.

### 3.8 Using accounts as source/destination (validation seam)

FR9 (migration creation) enforces, using FR2 data: both accounts exist, belong
to the caller, are `ACTIVE`, pass the required **application-level** capability
check (`canSource` / `canDestination`, computed from granted scopes — §3.2;
these checks are our policy layer, not a token-level sandbox), and are
**different Google identities** (different provider subjects). FR2's job ends at
providing trustworthy status/capability/email (the email is also what the user
shares source items *with*, per D-01).

## 4. Edge cases

| # | Case | Handling |
|---|---|---|
| E1 | Same Google identity connected twice by same user | Single row updated; UI told "account exists — reconnected" (B). No duplicate card. |
| E2 | Same Google identity connected by a different DriveShift user | Independent row created for that user from their own authorization (§3.4 example); neither user's row/tokens affect the other. |
| E3 | User denies consent, or picks no account | No row created/changed; state expires. Distinct error page/route, no partial account. |
| E4 | Google omits `refresh_token` (possible when `prompt=consent` was not sent) | Existing row: keep stored refresh token, update access token/scopes only. New row for this user: no usable credential → fail with "reconnect and approve access", i.e. retry start with `forceConsent=true` (§3.3). |
| E5 | Granted scopes ⊂ requested (user/admin unchecked a scope, Workspace policy) | Store *actual* granted scopes; capability flags reflect reality; if the requested role's capability is still missing, account is saved but shown unusable for that role with a reconnect message — never silently "ACTIVE for destination" without write scope. |
| E6 | Refresh token revoked / Testing-mode 7-day expiry | Next use or validate → `REAUTH_REQUIRED`; UI prompts reconnect; running migrations needing that account → `ACTION_REQUIRED` path (FR14/FR16), not blind retries. |
| E7 | Many concurrent refreshes (worker parallelism) | Single-flight per account (§3.5); one Google refresh, consistent stored token. |
| E8 | Encryption key missing/wrong, or ciphertext moved between rows | Decrypt fails (GCM auth / AAD mismatch) → `REAUTH_REQUIRED` + alert; fail closed, no plaintext fallback. |
| E9 | Email changes on the Google account | Matched by `sub`; email/display name updated on reconnect/validate. |
| E10 | Disconnect while migrations are queued/running on that account | Blocked (§3.7.1) until jobs finish/cancel. |
| E11 | Google revoke call fails during disconnect | Local disconnect still completes (tokens cleared); failure logged. |
| E12 | Disconnect called twice / on already-disconnected account | Idempotent: `DISCONNECTED` stays, tokens already empty, success response. |
| E13 | Connect flow started, then session expires (or different user signs in) | Callback state binds `(user_id, session)` → mismatch fails closed; user signs in and restarts connect. |
| E14 | Callback replayed (double submit, back-button) | State consumed on first callback → replay fails; account from the first success remains. |
| E15 | Account used in opposite role later | Capability check fails → guided scope-upgrade reconnect (§3.2), same row/UUID. After upgrade the **union** is effective: both capability checks may pass and the token is no longer read-only — never describe it as an independently read-only token. |
| E17 | Destination scope `drive.file` cannot access a pre-existing destination folder (spike S4) | Expected limitation, contained by MVP root-only destinations (D-04). Future destination-folder selection must first re-decide scope (full `drive` upgrade or picker-granted access) — see §3.2 gate. |
| E16 | `userinfo`/token exchange succeeds but Drive validate fails (scope/policy) | Account saved with actual scopes/status from §3.6; UI shows the specific problem; no fake "ready" state. |

## 5. Acceptance criteria

- [ ] A signed-in user can connect ≥2 Google accounts; both appear on the
      accounts page with email, status, and source/destination capability.
- [ ] Reconnecting an existing identity (same user) updates only that user's row
      and reports "account exists"; the same Google identity connected by a
      second DriveShift user creates a separate row with its own tokens
      (§3.4 example), and neither row overwrites the other.
- [ ] Connect initiation is `POST /api/v1/accounts/google/connect` (creates
      server-side state, redirects to Google); the callback remains
      `GET /api/v1/accounts/google/callback`.
- [ ] `prompt=consent` is sent only for first-connect-for-user, scope upgrades,
      `REAUTH_REQUIRED` reconnects, or explicit `forceConsent` — a routine
      same-scope reconnect with a stored refresh token does not force it
      (asserted on the generated authorization URL in tests).
- [ ] Capability semantics are honest: a source-intent account upgraded to
      destination intent shows granted scopes as the union (write included) and
      both capability checks true; no surface calls it "read-only" afterwards.
- [ ] Destination scope is marked finalized **only after** spike S1–S3 pass
      under it (§3.2 gate); S4's pre-existing-folder limitation under
      `drive.file` is documented, not assumed away.
- [ ] No access/refresh token, client secret, or auth code appears in any API
      response or log; DB holds only AES-256-GCM ciphertext (verified by
      inspection + a tamper test: flipping ciphertext bytes → `REAUTH_REQUIRED`).
- [ ] After forcing access-token expiry, the next Drive call transparently
      refreshes and succeeds; after simulating `invalid_grant`, the account
      shows `REAUTH_REQUIRED` and no retry loop occurs.
- [ ] Validate reports truthfully for healthy, expired-refreshable, and
      revoked accounts.
- [ ] Disconnect is blocked during active migrations, succeeds after they
      finish, clears tokens, and the account can no longer be picked for a new
      migration; reconnect reactivates the same UUID.
- [ ] A destination-only-scope account cannot be selected as source (and vice
      versa) at migration creation; the UI offers the upgrade-reconnect path.

## 6. Deferred to later documents

- `connected_accounts` columns/constraints — including
  `UNIQUE(user_id, provider, provider_subject)` (supersedes A's global unique),
  final status vocabulary, encryption-key versioning/rotation storage →
  `databaseDesign.md`.
- Exact endpoints, payloads, status codes → `apiDesign.md`
  (`POST /api/v1/accounts/google/connect`,
  `GET /api/v1/accounts/google/callback`, `GET /api/v1/accounts`,
  `GET /api/v1/accounts/{accountId}`,
  `POST /api/v1/accounts/{accountId}/validate`,
  `DELETE /api/v1/accounts/{accountId}`).
- Automatic sharing of source items with the destination account (vs manual
  share in MVP, D-01), per-user account caps, token-key rotation procedure →
  future enhancements (spike/FR9/FR17).

---

*FR2 finalized (including review corrections).*

---
---

# FR3 — Storage analysis

**Traces to:** B-FR3 ("get the storage of each drive account using the
`(about.get)` API"), B basic-flow steps 2–3 (calculate total required storage →
check destination capacity), A §6.4 (`GET /accounts/{accountId}/storage`),
A FR-10 (preflight storage check is *advisory*).
**Depends on:** FR1 (session), FR2 (connected account + credential service).
**Needed by:** FR9 (migration preflight), accounts-page UI. FR3 only *reports*
storage — it never blocks, copies, or deletes anything.

## 1. Requirement

For any connected account owned by the signed-in user, return that Drive
account's storage picture — total quota, usage, usage-in-Drive, trash usage —
**live from Google** at request time, in a normalised shape the frontend and
preflight can consume. This answers "how full is this account, and how much
room is plausibly free?" — the input to the basic-flow capacity check.

## 2. Corrections / refinements to B-FR3 (decided)

| B-FR3 / basic flow implies | We implement | Why |
|---|---|---|
| "We get the storage of each drive account using `about.get`" | ✅ Kept, server-side via the Google Drive adapter, authenticated as that connected account (FR2 credential service). | Tokens never reach the browser (D-07); one adapter path serves API + worker. |
| Flow step 3 "Check destination acc[t] capacity" as a hard gate before copying | **Advisory only** (A FR-10): preflight (FR9) *warns/compares* using FR3 data + manifest sizes, but quota can change between check and copy (other apps, shared pooled storage, Workspace policy) and Google may still reject a copy with quota errors mid-job. | A hard gate would give false certainty; mid-job quota failures are classified and reported per file in FR12/FR14 instead. |
| Storage numbers used directly for arithmetic/display | Normalised + annotated: Google returns strings; `limit = "-1"`/absent means unlimited/unknown → `null + unlimited` flag, never `-1` bytes shown to users. | Avoids negative/overflow display bugs and false "over quota" alarms. |

## 3. How it is implemented

### 3.1 Components

- **Google Drive adapter** (shared package, FR4+) — new method
  `GetStorage(ctx, accountID)`: ensure a valid access token via the FR2
  credential service (transparent refresh; `invalid_grant` → account
  `REAUTH_REQUIRED`, surfaced to caller), then
  `GET drive/v3/about?fields=storageQuota`.
- **Storage service** (application layer) — calls the adapter, normalises the
  Google `storageQuota` object, computes derived values, stamps `retrievedAt`.
  No provider types leak past this boundary.
- **Go API** — `GET /api/v1/accounts/{accountId}/storage` (session + ownership
  required; another user's account → `404` per FR1).
- **Next.js** — accounts page usage bar per connected account; destination
  picker in the migration wizard shows free space next to the destination
  account (FR7/FR9 consume this). Formatting (GB/TB, %, locale) is frontend-only.

### 3.2 Normalisation rules

Google `about.get` → `storageQuota` (all values are **strings** in the API):

| Google field | Normalised output | Rule |
|---|---|---|
| `limit` | `quotaBytesTotal` | `"-1"` or absent → `null` with `unlimited: true` (real/Google Workspace pooled quotas may not expose a usable limit). **v3 field names are `limit`/`usage`/… — the v2 `quotaLimit`/`quotaUsage` names never appear in v3 responses** (verified live 2026-12-29) |
| `usage` | `quotaBytesUsed` | Used across Drive + Trash + (for Google One/Workspace) other Google storage the API counts; treat as the headline "used" |
| `usageInDrive` | `quotaBytesUsedInDrive` | Drive-only portion (excludes trash/other) |
| `usageInTrash` | `quotaBytesUsedTrash` | Trash portion — informational; emptying trash is *not* something DriveShift offers |
| — (derived) | `quotaBytesFree` | `limit − usage` when limit known, else `null`; **clamp at 0** and flag `overQuota` if usage > limit (transient Google-side states happen) |
| — (derived) | `retrievedAt` | Server time of the Google call — every consumer must treat the snapshot as *advisory and point-in-time* |

Exact wire representation (string vs number for >2⁵³ safety in JS) is fixed in
`apiDesign.md`; values are byte counts (int64-range) end-to-end in Go.

**No caching/persistence in MVP:** quota changes outside DriveShift (user
uploads from phone, other apps, Google One changes), so we fetch live per
request and never store quota on the account row. (FR2's validate endpoint
already performs a minimal `about.get`; FR3's full `storageQuota` fetch is the
same call with storage fields — validate may reuse it, but validate must not
depend on quota fields being present.)

### 3.3 Who consumes it (and how)

- **Accounts page (FR2 UI):** usage bar + "X GB free of Y GB" (or "unlimited /
  usage not reported by Google"), `REAUTH_REQUIRED` accounts show reconnect
  instead of stale numbers.
- **Migration preflight (FR9, later):** after scan, compares
  `Σ manifest source_size_bytes` (binary items; native Workspace files report
  no meaningful size — see E5) against destination `quotaBytesFree`. Outcomes:
  fits → proceed silently; doesn't fit → clear warning/block per FR9 rules;
  unknown limit → "Google did not report a limit; capacity can't be checked" —
  never a fabricated pass/fail.

### 3.4 Scope dependency (spike note)

`about.get` needs a metadata-capable scope. **Resolved by live verification
(2026-12-29):** `storageQuota` data is returned only to full-`drive`-scope
tokens — `drive.readonly`/`drive.file`-only tokens get HTTP 200 with the
object silently omitted. Both connect intents therefore request the full
`drive` scope (FR2 §3.2 gate resolution), so storage works for every
connected account. The degraded path below still applies to any legacy
narrowed grant (e.g. an account connected before the scope change and not
yet reconnected): a denied/omitted storage call degrades to "storage
unavailable for this account", never a broken accounts page.

## 4. Edge cases

| # | Case | Handling |
|---|---|---|
| E1 | `limit` is `"-1"` or absent (unlimited/Google One/Workspace pooled) | `quotaBytesTotal: null, unlimited: true, quotaBytesFree: null`; UI shows usage only; preflight says capacity unknown, not "infinite space confirmed". |
| E2 | Usage > limit, or limit `0` transiently | Clamp free at `0`, set `overQuota`; preflight warns strongly; copying may still be attempted only per FR9 decision — FR3 itself never blocks. |
| E3 | Workspace pooled storage / Shared Drives | `storageQuota` reflects the *user/My Drive* quota the API reports; Shared Drive quotas and org pooled limits are **not** represented — surfaced as a caveat in preflight text (FR9), not invented numbers. MVP does not migrate Shared Drives (D-08). |
| E4 | Account `REAUTH_REQUIRED`/disconnected, token refresh fails | Return the standard account-unusable result (no quota numbers, no stale cache — there is none); UI prompts reconnect (FR2). |
| E5 | Preflight size math vs Google-native files | Docs/Sheets/Slides report size `0`/absent and copies consume real destination quota opaquely; FR9's estimate is therefore a **lower bound** — FR3 data cannot fix this, preflight wording must say so. |
| E6 | Scope denied (`403 insufficientPermissions`) e.g. `drive.file` destination (§3.4) | Normalised "storage unavailable" result for that account (distinct from `0` usage); account remains usable for FR12 copy paths the spike approved. |
| E7 | Transient Google `429`/`5xx`/network error | Classified by the adapter (FR14 taxonomy): short bounded retry inside the adapter for this read-only call, then a retryable error to the caller — never infinite retry on a user-facing GET. |
| E8 | Huge quotas (>2⁵³ bytes, PB-scale Workspace) | int64 in Go; wire format chosen in `apiDesign.md` to avoid JS precision loss; frontend formatting must not round-trip through `Number` unsafely. |
| E9 | Simultaneous storage checks for many accounts (accounts page) | Frontend fetches per account as cards render; backend calls are independent and parallelisable; a failure on one card does not fail the page. |

## 5. Acceptance criteria

- [ ] `GET /api/v1/accounts/{accountId}/storage` for an owned account returns
      total/used/in-drive/trash/free + `retrievedAt`, matching Google's
      `about.get` at call time; another user's account → `404`.
- [ ] `limit = "-1"`/absent renders as unlimited-unknown (`null` total/free),
      never negative bytes; usage-over-limit clamps free to `0` with `overQuota`.
- [ ] Expired access token → transparent refresh → success; dead refresh token
      → account marked `REAUTH_REQUIRED`, endpoint returns no fabricated numbers.
- [ ] Scope-denied storage (E6) degrades to "unavailable" for that account only;
      the accounts page and other accounts still render.
- [ ] No quota values are persisted as authoritative state (live fetch only);
      preflight (FR9) treats FR3 output as advisory point-in-time data.

## 6. Deferred to later documents

- Response field names/types, error codes for E4/E6/E7 → `apiDesign.md`
  (`GET /api/v1/accounts/{accountId}/storage`).
- Drive adapter interface shape (`GetStorage`) → FR10/FR4 adapter contract;
  error taxonomy → FR14.
- Preflight fit/block/warn rules using these numbers → FR9.

---

*FR3 finalized.*

---
---

# FR4 — Drive browser, search, preview & metadata

**Traces to:** B-frontend notes ("display as displayed in the google drive
application [Pagination]", select file/folder, migrate button), A FR-04
(browse), A FR-05 (search), A FR-06 (preview ≠ selection).
**Depends on:** FR1 (session), FR2 (source-intent account + credential service).
**Needed by:** FR5 (selection), FR9 (backend re-validation of selected IDs).

## 1. Requirement

A Drive-like browser over **one chosen connected (source) account**: root and
folder navigation with breadcrumbs, paginated listing, metadata lookup, name
search, and authorised preview — **without ever loading the whole Drive** and
without preview/open implying selection. Destination-account browsing is *not*
needed in MVP (destination root only, D-04); the same endpoints are account-
generic, and the future destination-folder picker (D-04) will reuse them.

## User scenarios (read this first)

**Scenario 1 — Browse a folder**
- *Given* the user has connected a Google Drive account, *when* they open the
  Drive browser, *then* the system displays the root-level files and folders.
- *When* the user clicks a folder, its contents are displayed and the
  breadcrumb updates to reflect the current location.

**Scenario 2 — Navigate through a large folder**
- *Given* a folder contains 500 files, *when* the user opens it, *then* the
  frontend initially displays only the first 50 items.
- *When* the user clicks **Load More**, the next page is fetched and appended;
  previously loaded items remain visible (no full refresh, no whole-folder load).

**Scenario 3 — Preview without selecting**
- *Given* the user is browsing files, *when* they open a PDF to preview it,
  *then* the PDF is displayed — and the file does **not** automatically enter
  the migration selection. Only the checkbox selects (FR5).

**Scenario 4 — Search, then act on a result**
- *Given* the user types a search term, *when* results return, *then* each hit
  shows its location (parent) so the user can tell same-named files apart, and
  selecting/previewing behaves exactly as in normal browsing (Scenarios 1/3).

### Concurrency & consistency behaviour (frontend discipline)

| Situation | Expected behaviour |
|---|---|
| User changes folders while an earlier list request is still running | **Ignore the stale response** — the in-flight request is cancelled (`AbortController`) and/or tagged with a navigation generation number; only the newest folder's results are ever displayed. |
| User changes search text while an earlier search is running | Debounce input, cancel/supersede the old request, **ignore the old search response** when it eventually returns. |
| User clicks **Load More** multiple times | **Prevent duplicate concurrent page requests** per listing/search context: the button is disabled (or the call de-duplicated) while a page fetch is in flight, so pages append exactly once and in order. |
| User switches source accounts | **Clear the previous account's results, pagination cursor, and selection state** for the browser view; nothing from account A can render or be carried into account B's view. |
| User navigates back to a previously visited folder | **Refetch page 1 from the server** — no persistent client cache of listings in MVP, so the view is never silently stale; the breadcrumb stack itself is retained for navigation. |

## 2. Corrections / refinements to B-frontend notes (decided)

| B notes say | We implement | Why |
|---|---|---|
| "Fetch all the files & folders & display as displayed in the google drive application [Pagination]" | **Paginated only** (~50/page, backend-capped): each folder view is one `files.list` page; the full tree is *never* recursively loaded for browsing. Recursive traversal exists only in the FR6 scanner, server-side, after a migration is created. | Whole-Drive loads are slow, quota-burning, and crash-prone on large accounts (A FR-04). |
| "After selecting a folder can't go inside" | **Superseded (D-08):** users may navigate *into* a selected folder; its descendants simply render already-selected (checkboxes locked/disabled per FR5 rules) and can be inspected/previewed. | Locking navigation would make it impossible to verify what a folder selection includes. |
| Opening/previewing an item in the Drive app | **Preview ≠ selection** (A FR-06): open/preview is a pure read; only the explicit checkbox/"Select to migrate" adds to the selection sent in FR5/FR9. | Prevents accidental migration of everything a user merely looked at. |

## 3. How it is implemented

### 3.1 Components

- **Next.js browser UI** — account picker (source-intent accounts only in MVP),
  breadcrumb stack, list view with name/type/size/modified columns, folder-open
  action, per-row checkbox, search box, "load more" via next-page cursor, and a
  preview pane/modal. Selection state lives in the frontend (FR5) and survives
  navigation/page loads within the wizard session. The UI enforces the
  concurrency rules above: every folder/search/account change bumps a request
  generation, aborts the previous in-flight request, and discards late
  responses; **Load More** is single-flight per listing context.
- **Go API** — browser endpoints (§3.6), owns all Google calls; the browser
  holds no Google token (D-07).
- **Google Drive adapter** — `ListChildren`, `GetFileMetadata`, `SearchFiles`,
  `OpenPreviewStream` (metadata + media/export streams), all via the FR2
  credential service with FR14 error classification.

### 3.2 Listing a folder

`GET /api/v1/accounts/{accountId}/files?parentId=&pageSize=&pageToken=&orderBy=`
(session + ownership; account must pass the app-level source-capability check
from granted scopes, FR2 §3.2):

- Root: no `parentId` → Google query `'root' in parents and trashed = false`.
  Folder: `'<parentId>' in parents and trashed = false`. Parent ID is quoted/
  escaped server-side — never interpolated raw from the client.
- `pageSize`: default **50**, clamped to max **100** (≤0 → validation error).
- `orderBy`: **allowlist only** (`name`, `modifiedTime`, and Google's
  folder-first variants as finalised in `apiDesign.md`); anything else is
  rejected, never passed through to Google's query string.
- Requested Google fields (selective, for latency/quota):
  `id,name,mimeType,size,modifiedTime,parents,thumbnailLink,webViewLink,iconLink,shortcutDetails,shared,trashed,nextPageToken`.
- MVP scope of corpus: My Drive only (`supportsAllDrives=false`,
  `includeItemsFromAllDrives=false` — Shared Drives are deferred, D-08).

### 3.3 Pagination cursor (opaque, encrypted, user-bound)

Google's `pageToken` is **never** exposed raw. The API returns one opaque cursor
string: `base64url(nonce ‖ AES-256-GCM ciphertext)` of a unified JSON payload
(same shape for **LIST** and **SEARCH**, so a cursor can never cross operations):

```json
{
  "userId": "…uuid…",
  "accountId": "…uuid…",
  "operation": "LIST",
  "parentId": "folder-id-or-null-for-root",
  "query": null,
  "orderBy": "name",
  "pageSize": 50,
  "googlePageToken": "…",
  "expiresAt": "2026-…Z"
}
```

- **Encrypted, not merely signed:** an HMAC gives integrity only — a
  Base64-JSON+HMAC cursor would still let the client *read* the embedded Google
  page token (and context). **AES-256-GCM authenticated encryption** (fresh
  random nonce per cursor, key `CURSOR_ENCRYPTION_KEY` from env, separate from
  the token-storage key) gives confidentiality *and* integrity while staying
  **stateless** (no Redis/PostgreSQL cursor store to maintain). AAD binds
  `userId + operation + accountId`, so tampering with any of them fails decryption.
- **Bound to the authenticated user:** on use, the payload's `userId` must equal
  the session user; `operation` must match the endpoint (LIST vs SEARCH);
  `accountId` must match the path account; and `parentId` / `query` /
  `orderBy` / `pageSize` must equal the current request context (`query` is the
  **normalised** search term — trimmed `q` — for SEARCH, `null` for LIST;
  `parentId: null` means root for LIST). `expiresAt` is 15 minutes from issuance
  (each freshly issued page cursor gets its own expiry). Any mismatch, decryption
  failure, or expiry → `PAGE_TOKEN_INVALID`, and the frontend **resets to page 1**.
- Google may still invalidate its own token when the underlying folder changes
  concurrently — that maps to the same reset behaviour (E2). Browser cursors
  are **separate from FR6 scanner checkpoints** (different lifecycles, A FR-05).
  Rotating the cursor key intentionally invalidates outstanding cursors (users
  simply restart at page 1). **Length guard:** cursor inputs longer than
  **4,096 characters** are rejected as `PAGE_TOKEN_INVALID` *before* any
  Base64/GCM decoding (cheap abuse bound; legitimate cursors are far shorter).

### 3.4 Item shape & type derivation

Normalised per item (wire format in `apiDesign.md`): `id`, `name`, `mimeType`,
`type`, `sizeBytes` (absent for native Workspace files/folders), `modifiedTime`,
`parents[]`, `thumbnailUrl`, `webViewLink`, `iconLink`, `shared`.

`type` is derived server-side from `mimeType` — never trusted from the client:

| Google mimeType | `type` | Browser behaviour |
|---|---|---|
| `application/vnd.google-apps.folder` | `FOLDER` | Navigable (open action), selectable (FR5) |
| `application/vnd.google-apps.shortcut` | `SHORTCUT` | Shown with shortcut badge; target info from `shortcutDetails` if present; not navigable/selectable as a normal file in MVP (FR5 reports skipped shortcuts, D-08) |
| anything else | `FILE` | Previewable/selectable per type |

Metadata endpoint `GET /api/v1/accounts/{accountId}/files/{fileId}` returns the
same shape for one item (breadcrumb repair, preview header, FR9's backend
re-validation reuses this adapter call — the *client-supplied* name/type/size in
a migration request is never trusted, A FR-07). The metadata request explicitly
includes the **`trashed`** field: a direct ID lookup can return a trashed item
(listing already filters `trashed = false`), and `trashed = true` is **rejected
as not-found** — for metadata, preview authorisation (§3.6), and any later
selection validation. Trashed items are never previewed or selectable.

### 3.5 Search

`GET /api/v1/accounts/{accountId}/search?q=&pageSize=&pageToken=`:

- Scoped to the one chosen account; `q` required (non-empty after trim,
  length-capped). Matching is **by file name only** — a name-contains query
  against the item's name/title, *not* content/full-text or metadata search:
  `name contains '<q>' and trashed = false`.
- **Escaping (Google Drive query syntax, applied in this order):** reject
  control characters/newlines in `q`; escape backslashes first
  (`\` → `\\`), then apostrophes (`'` → `\'`); wrap the result in single quotes.
  User input is never raw-interpolated into the query.
- **Ordering is fixed:** search has no client `orderBy` in MVP — the effective
  ordering is **`name`** (alphabetical by file name), which is the `orderBy`
  recorded in the cursor payload (§3.3).
- Same fields, page size, and encrypted-cursor rules as listing, with the
  unified payload in SEARCH form (`operation: "SEARCH"`, `parentId: null`,
  `query` = normalised/trimmed term, `orderBy` = the effective ordering used).
  Editing the search text changes `query`, which invalidates the old cursor and
  resets pagination (§3.3).
- Results include `parents[]` so the UI can show location. Resolving full
  ancestor *names* for arbitrary search hits is best-effort (known breadcrumb
  stack/cache, else parent ID only) — search does not fan out extra metadata
  calls per hit in MVP.

### 3.6 Preview

`GET /api/v1/accounts/{accountId}/files/{fileId}/preview` (optional
`exportMimeType` for native files). Authorisation *and* metadata lookup happen
server-side first (owned account + existing, non-trashed file); no token or
private direct URL ever reaches the client. Preview streams through the backend
**for viewing only** — migration copy bytes never flow this way (D-01).

| Content | Preview strategy |
|---|---|
| Images | Bounded stream (configurable cap `PREVIEW_MAX_BYTES`, default 25 MB) with the Drive-provided `Content-Type`; thumbnail used as poster/fallback |
| PDF | Streaming via Drive media download (range-capable), cap default 100 MB |
| Video / audio | Range-capable streaming — `Range` honoured/proxied, no whole-file buffering; exaggerate neither: caps + rate limits apply (E8) |
| Text (`text/*`, JSON-best-effort) | Read at most cap+1 bytes; over-cap → truncated preview with `X-Preview-Truncated` semantics for the UI |
| Google Docs/Sheets/Slides | Backend **export** stream per the allowlist below (default `application/pdf`), capped; UI also offers "Open in Google Drive" (`webViewLink`) |
| Office docs (docx/xlsx/pptx), ZIP/archives, others | **No universal rendering promised:** metadata card + controlled download (attachment disposition, capped) |

**Export allowlist (MVP)** — `exportMimeType` is validated against the source
file's native type *before* any upstream call; unsupported combinations are
rejected (`PREVIEW_EXPORT_UNSUPPORTED`, below), never passed through. Supplying
`exportMimeType` for a non-native file is likewise rejected. Other Google-native
types (Drawings, Forms, …) are metadata + `webViewLink` only in MVP.

| Source native type | Supported `exportMimeType` values |
|---|---|
| `application/vnd.google-apps.document` | `application/pdf` (default), `text/plain`, `application/vnd.openxmlformats-officedocument.wordprocessingml.document` |
| `application/vnd.google-apps.spreadsheet` | `application/pdf` (default), `text/csv`, `application/vnd.openxmlformats-officedocument.spreadsheetml.sheet` |
| `application/vnd.google-apps.presentation` | `application/pdf` (default), `text/plain`, `application/vnd.openxmlformats-officedocument.presentationml.presentation` |

**Preview errors** (final codes/payloads in `apiDesign.md`; names fixed here so
the frontend can switch on them): unsupported preview type →
`PREVIEW_UNSUPPORTED` (UI shows the metadata/download path); content over the
cap → `PREVIEW_TOO_LARGE` (no unbounded partial stream); invalid/out-of-cap
`Range` → `RANGE_NOT_SATISFIABLE` (HTTP 416 semantics); upstream Google
`429`/`5xx`/timeout → normalised upstream error, retryable per FR14 taxonomy
(adapter-level, bounded — §3.6 streaming rules below still apply).

Response/streaming safety for every preview (all rules mandatory):

- **Validate file access before streaming anything:** ownership + metadata
  lookup (existing, non-trashed file in an owned account) completes *before*
  any media/export request to Google; on failure, zero content bytes are sent.
- **Never trust the file extension** (or file name): `Content-Type` and the
  preview strategy come from Drive `mimeType` metadata only;
  `X-Content-Type-Options: nosniff` on every response; inline disposition only
  for the safe types above, everything else `attachment`.
- **Sanitise filenames in `Content-Disposition`:** strip CR/LF, quotes,
  backslashes, path separators, and control characters; cap length; emit a safe
  ASCII fallback `filename=` plus RFC 5987 `filename*` for Unicode names — a
  hostile name can never inject headers or suggest a path. If sanitisation
  leaves the name **empty** (or only dots), the fallback is `download` (plus a
  safe extension derived from the Drive MIME type when one is known) — the
  header never carries an empty or `.`/`..` filename.
- **Byte limits hold even with custom `Range` headers:** the requested range is
  intersected with the server-side cap for that content type (a `Range` cannot
  widen the limit), enforced with a limited reader regardless of what the
  client asks for; exhausted/invalid ranges follow Google `416` semantics.
- **Client disconnect cancels upstream work:** the browser request context is
  propagated to the Google media/export call and the copy loop stops on
  cancellation/write error — an abandoned preview never leaves an orphan
  server-side download running.
- **No whole-file buffering:** media and export responses are streamed
  (bounded copy from the Google response to the client); the only in-memory
  read is the text preview, capped at cap+1 bytes (§3.6 table).
- Per-endpoint rate limiting (FR17). Preview does not create selection state (§2).

### 3.7 Endpoint summary (behaviour only; contract in `apiDesign.md`)

`GET /api/v1/accounts/{accountId}/files` · `GET /api/v1/accounts/{accountId}/files/{fileId}` ·
`GET /api/v1/accounts/{accountId}/search` · `GET /api/v1/accounts/{accountId}/files/{fileId}/preview`
(all under the `/api/v1/` prefix, D-09; FR3's `.../storage` is separate).

## 4. Edge cases

| # | Case | Handling |
|---|---|---|
| E1 | Empty folder / no search hits | `items: []`, `nextPageToken: null` — UI shows an explicit empty state, not an error. |
| E2 | Folder changes while paginating (items added/removed by another client) | Google cursor may skip/dup or invalidate → `PAGE_TOKEN_INVALID` → frontend resets to page 1. Browsing is a snapshot-best-effort view; FR6's scanner is the authoritative inventory. |
| E3 | Tampered, cross-user, cross-account, or cross-operation cursor replay | AES-GCM decryption/AAD or context mismatch (`userId`, operation, account, parent, query, order, page size, expiry) → `PAGE_TOKEN_INVALID`; the embedded Google token is unreadable to clients, and a cursor never works for a different user/operation/context (§3.3). |
| E4 | Folder deleted/trashed while open, or stale breadcrumb | Metadata/list → not-found → UI pops to nearest surviving breadcrumb and refetches. |
| E5 | Duplicate names in one folder | Identity is the Drive **ID**, never the name (all selection/migration keys are IDs, FR5); UI shows both rows normally. |
| E6 | File with multiple parents (search hits, shared items) | `parents[]` returned as-is; location display best-effort (§3.5). FR6/FR8 define the single `source_parent_id` recorded for migration. |
| E7 | Shortcut to a folder/file | Shown as `SHORTCUT` with badge; not navigated into and not selectable in MVP (D-08) — no silent target substitution. |
| E8 | Oversized/range-abusing preview request, or client disconnects mid-stream | Caps (§3.6) + rate limits; `Range` is intersected with the cap (never widens it), invalid `Range` follows Google `416` semantics; over-cap media → metadata/download response instead of an unbounded stream. Client disconnect cancels the upstream Google request (§3.6). |
| E9 | Search text with quotes/backslashes/very long input | Escaped before query construction; length-capped with validation error — never a malformed Google query or injection. |
| E10 | `pageSize`/`orderBy` abuse (0, negative, 100000, arbitrary string) | ≤0 rejected; >100 clamped to 100; `orderBy` allowlist-rejected (§3.2). |
| E11 | Item inaccessible to the account (403), trashed item by ID, or shared-removed-between-list-and-preview | Normalised provider errors (FR14 taxonomy): not-found for trashed/gone, permission result for 403 — UI says so plainly; preview never falls back to a public/direct URL. |
| E12 | Native Workspace file (no `size`, no MD5) | `sizeBytes` absent (not `0` bytes of content); preview via export (§3.6); FR13 verification knows not to expect a checksum. |
| E13 | Account lost `drive.readonly` scope / `REAUTH_REQUIRED` mid-browse | Listing/search/preview return the account-unusable result (FR2); UI routes to reconnect — already-loaded rows are not treated as live. |
| E14 | MIME spoofing/confusion (file named `x.pdf` with executable type) | Type/disposition decisions use Drive `mimeType`, never the name; `nosniff` set (§3.6). |

## 5. Acceptance criteria

- [ ] Browsing root + nested folders works Drive-like (breadcrumbs, open,
      back) at 50/page with load-more cursors; no request ever recursively
      loads the whole Drive for browsing.
- [ ] Cursors are AES-256-GCM-encrypted (client cannot read the embedded Google
      token) and bound to user + operation + account + parent/query/order/page-size:
      replay across any of those contexts, tampering, or expiry → reset to page 1;
      a Google-side invalidated token behaves the same.
- [ ] Concurrency rules hold (User scenarios): stale folder/search responses are
      ignored after a context change, **Load More** never runs duplicate
      concurrent page fetches, switching accounts clears results/cursor/selection,
      and back-navigation refetches page 1 (no stale listing cache).
- [ ] Search finds items by name in the chosen account only, escapes special
      characters, and paginates independently of browse cursors.
- [ ] Preview renders/streams the §3.6 types within caps (incl. Range video),
      downloads others safely, and exposes no Google token/direct media URL.
- [ ] Preview streaming rules verified: access validated before first byte,
      type from Drive MIME (never extension), `Content-Disposition` filename
      sanitised, byte cap enforced even for custom `Range`, client disconnect
      cancels the upstream Google request, and media/export are streamed
      without whole-file buffering.
- [ ] Preview/open creates **zero** selection state; only FR5 checkboxes do.
- [ ] Shortcuts render as `SHORTCUT` and are neither navigable nor selectable
      in MVP; deleted/trashed/inaccessible items produce the §4 results, not
      crashes or empty-success ambiguity.
- [ ] Search is name-only with Drive-syntax escaping (`\` then `'`), fixed
      `name` ordering, and cursors >4,096 chars rejected before decoding.
- [ ] Direct metadata/preview lookup of a trashed item (`trashed = true`) is
      rejected as not-found; export requests outside the §3.6 allowlist are
      rejected pre-upstream; a filename that sanitises to empty falls back to
      `download` in `Content-Disposition`.

## 6. Deferred to later documents

- Wire shapes, `orderBy` enum, error codes/payloads (`PAGE_TOKEN_INVALID`,
  `PREVIEW_UNSUPPORTED`, `PREVIEW_TOO_LARGE`, `PREVIEW_EXPORT_UNSUPPORTED`,
  `RANGE_NOT_SATISFIABLE`, upstream-error mapping) → `apiDesign.md`. (Cursor
  max length 4,096 chars and the export allowlist are fixed in §3.3/§3.6 above.)
- Adapter method signatures → FR10-adjacent adapter contract (shared with FR6).
- Selection checkbox behaviour inside selected folders, dedupe → FR5.
- Destination-folder browsing (reuse of these endpoints) → future (D-04).

---

*FR4 finalized.*

---
---

# FR5 — Selection semantics

**Traces to:** B-FR6 (migrate only files / only folders / combination),
B-frontend ("user selects a file → complete file; selects a folder → complete
folder"), A FR-07.
**Depends on:** FR4 (browser state). **Needed by:** FR6 (scanner expands the
selection), FR9 (migration creation payload + backend re-validation).

## 1. Requirement

The user explicitly selects individual files, folders, or a mix in the source
account. Selection must be **exact**: selecting a file migrates that file only
(never its siblings or parent folder's contents); selecting a folder migrates
the folder and *all* its eligible descendants; overlapping selections never
double-migrate. The frontend sends only the selected root IDs and their
declared types — the backend re-fetches and re-derives everything (A FR-07).

## User scenarios

- **Scenario 1 — One file only:** *Given* `A/B/file.pdf` visible while browsing
  `A/B`, *when* the user checks only that file, *then* exactly that file is
  selected — siblings in `B` and the rest of `A` are not.
- **Scenario 2 — Whole folder:** *When* the user checks folder `A`, *then* `A`
  and everything under it (nested folders/files) is in scope, shown as locked
  selected descendants while browsing inside `A`.
- **Scenario 3 — Mixed:** *When* the user checks a loose file *and* a folder,
  *then* the file plus all descendants of the folder are in scope — de-duplicated
  if they overlap.
- **Scenario 4 — Change of mind inside a folder:** *Given* folder `A` is
  selected, *when* the user browses into `A` and wants one file excluded,
  *then* they must uncheck `A` first and then check the wanted items
  individually — there is no per-child exclusion inside a folder selection.

## 2. Corrections / refinements to B notes (decided)

| B says | We implement | Why |
|---|---|---|
| "User selects a folder → select complete folder" | ✅ Kept literally: folder selection = the folder root only in the payload; **descendants are discovered by the FR6 scanner**, not enumerated by the frontend. | The browser only ever loaded paginated views (FR4) — it cannot know the full subtree. Enumeration is a server-side, resumable job. |
| (implied) selection = whatever is checked on screen | Selection state is a structured store (§3.1) with **ancestor-subsumes-descendant** collapsing, identical rules in browse and search, and cleared on source-account switch. | Screen-state.selection would break under pagination/search/account switches and double-count overlaps. |

## 3. How it is implemented

### 3.1 Frontend selection store

Keyed by `(sourceAccountId, driveItemId)` → `{id, declaredType, displayName}`.
`displayName` is a UI hint only (uploads counts/labels) — never sent as truth.
Rules:

1. **Check file** → add that file entry. **Uncheck** → remove it.
2. **Check folder** → add the folder entry and **remove any existing entries
   beneath it** (individually checked descendants are subsumed; no resurrection
   on later uncheck of the folder — Scenario 4).
3. **While an ancestor folder is selected**, descendants render checked+locked:
   their checkboxes are disabled, preview/navigation still work (FR4). There is
   **no per-child deselect** inside a selected folder.
4. **Selecting an descendant of an already-selected folder is impossible in the
   UI** (locked, rule 3) — but the backend still de-duplicates defensively (§3.2).
5. **Shortcuts** render badged and are **not selectable** (FR4 §3.4, D-08);
   the store never contains a shortcut entry from the UI.
6. **Switching the source account clears the store** (FR4 concurrency rules);
   search and browse share the one store, so an item checked in search shows
   checked in its folder and vice versa.
7. The selection bar shows **explicit root count**, labelled honestly, e.g.
   "2 folders + 1 file selected — folders include all their contents". Total
   discovered file counts are **unknown until FR6 scan completes** and are never
   guessed in the UI. State is in-memory for the wizard session (page refresh
   resets it; the user re-checks — acceptable MVP, no stale-ID ghosts).

### 3.2 Payload & backend normalisation (contract seam to FR6/FR9)

Migration creation (FR9) receives only:

```json
{ "selectedItems": [ {"id": "drive-file-id", "type": "FILE"},
                     {"id": "drive-folder-id", "type": "FOLDER"} ] }
```

The backend **never trusts** client-supplied name, MIME type, size, or parents.
Before scanning (FR9 preflight, FR6 scanner):

1. **Re-fetch every selected ID** as the source account (FR4 metadata call):
   must exist, `trashed = false`, and be accessible. Actual server-derived type
   (`FILE`/`FOLDER`) is authoritative; a declared/actual mismatch is a
   validation failure for that request (stale or tampered UI), not a silent
   reinterpretation.
2. **De-duplicate by source Drive ID** (repeated entries collapse to one).
3. **Ancestor subsumption:** any selected item that is a descendant of another
   selected folder is dropped as a separate root — the scanner's visited-set
   (FR6, `UNIQUE(migration_id, source_entry_id)`) guarantees one manifest row
   per source item regardless.
4. **Caps & emptiness:** empty `selectedItems` → validation error; explicit-root
   count capped (configurable, default **1,000**) to bound payload/preflight work.
5. **Source parent is retained:** a selected file keeps its real
   `source_parent_id` for audit/path reconstruction (FR8) — it is *not* nulled
   just because the parent folder wasn't selected (corrects B Option-b
   manifest shorthand; placement still follows the chosen mode).

Manifest `selection_type` outcomes (columns in `databaseDesign.md`): explicit
roots → `SELECTED`; folder descendants found by FR6 → `DISCOVERED`; ancestor
folders created only for an individual file's PRESERVE path (FR8) →
`STRUCTURAL` (never selectable, never user-chosen).

### 3.3 Resulting scope by selection kind

| Selection | Files in scope | Folders in scope |
|---|---|---|
| One file in `A/B/` | That file only | None selected; `A`,`B` may become `STRUCTURAL` in PRESERVE (FR8) |
| One folder `A` | All eligible descendants recursively | `A` `SELECTED`; nested folders `DISCOVERED` (empty folder → empty destination folder in PRESERVE; summary-only in FLATTEN) |
| Files + folders (mixed) | Explicit files + all folder descendants, de-duplicated | As above per root |
| Folder + its descendant also sent (overlap) | Descendant subsumed by the folder root; migrated once | Migrated once |

Eligibility: trashed items excluded everywhere (FR4/FR6); shortcuts are not
selected and not traversed — if a shortcut ID nevertheless arrives in a payload,
FR9 records it as **skipped/unsupported with a visible report entry**, never
silently copied as its target (D-08).

Sharing note (D-01): a selected **folder** needs one share (with the destination
account) to cover its subtree; individually selected files scattered across
folders each need source access for the destination — FR9 preflight verifies
destination access per root and reports precisely which roots lack it.

## 4. Edge cases

| # | Case | Handling |
|---|---|---|
| E1 | Same ID sent twice / file + ancestor folder both sent | De-duplicated (§3.2 rules 2–3); migrated exactly once. |
| E2 | User checks folder, browses inside, unchecks folder | Branch clears entirely (subsumed individual checks are not resurrected — Scenario 4); user can re-check items individually afterwards. |
| E3 | Item selected, then deleted/trashed/moved before migration creation | Backend re-fetch (§3.2 rule 1) fails validation for that request — no scan starts on a phantom root. Changes *during* scan are FR6's domain. |
| E4 | Permission on a selected root revoked between browse and submit | Re-fetch/access check fails → validation result naming the root; nothing is queued. (Revocation *after* creation surfaces via FR9 preflight/FR14.) |
| E5 | File with **multiple parents** selected individually | Still one selection entry; FR8 records one `source_parent_id` (primary parent as returned by Drive) for path reconstruction — the other locations are not migrated. |
| E6 | Same-named files/folders in different paths | All selectable independently — identity is Drive ID everywhere (§3.1 key). |
| E7 | Empty folder selected | Valid root: PRESERVE creates the empty folder; FLATTEN records it in the summary with no file output (FR8). |
| E8 | Shortcut ID forced into the payload (tampered/stale client) | Not traversed, not copied as target; reported skipped/unsupported (FR9 report), other roots unaffected. |
| E9 | Selection from search, then navigating to its folder | Same store by ID — the item shows checked in its folder; folder-locking (rule 3) applies identically. |
| E10 | >1,000 explicit roots, or empty selection submitted | Rejected at validation with a clear message (§3.2 rule 4); UI counters prevent the common case, backend is the authority. |
| E11 | Contents change between selection and scan (files added/removed inside a selected folder) | The FR6 scan snapshot is authoritative — the UI never promised a fixed descendant list/count (§3.1 rule 7). |
| E12 | Declared type ≠ actual type (stale UI after Drive-side change, or tampering) | Server-derived type wins for validation; mismatch → request validation failure naming the item (§3.2 rule 1). Names/sizes from the client are ignored entirely. |

## 5. Acceptance criteria

- [ ] File-only selection migrates exactly that file (no siblings, no parent folder contents) in both modes (FR8 verifies placement).
- [ ] Folder selection migrates the folder + all descendants recursively; mixed selections behave as the union, de-duplicated.
- [ ] Overlapping/duplicate payloads (file + ancestor, repeated IDs) produce one manifest entry and one copy per source item.
- [ ] Inside a selected folder, descendants are locked-checked with no per-child exclusion; unchecking the folder clears the branch (no resurrection).
- [ ] Switching source account, or selecting via search vs browse, keeps store behaviour consistent (cleared on switch; shared across views).
- [ ] Backend re-validation rejects trashed/gone/inaccessible/type-mismatched roots before any scan; shortcuts are reported skipped, never silently migrated.

## 6. Deferred to later documents

- Exact create-migration payload/error shapes → `apiDesign.md` (FR9).
- Scanner expansion/checkpoints/visited-set mechanics → FR6.
- `selection_type` storage and manifest columns → `databaseDesign.md`.
- Persisting selection across page refreshes, per-child exclusion inside a
  folder selection → future enhancements (explicitly out of MVP semantics).

---

*FR5 finalized.*

---
---

# FR6 — Discovery / manifest (durable BFS scanner)

**Traces to:** B-FR4 (manifest of selected things; worker never re-discovers),
B-FR5 ("use BFS to determine all files… stored in an array"), A FR-11.
**Depends on:** FR2 (source credential), FR5 (normalised roots).
**Needed by:** FR8 (placement), FR11/FR12 (folder/file phases work *only* from
the manifest), FR9 (size totals), FR16 (progress counts).

## 1. Requirement

Before anything is copied, the system must **discover the complete logical item
set** for the selection — every selected file/folder and every descendant of
selected folders — and persist it as a **durable manifest** in PostgreSQL.
Later phases read only the manifest; they never call Drive to re-discover what
to migrate (B-FR4's core rationale). Discovery must survive worker crashes
mid-scan and must never hold a huge Drive tree in memory.

## 2. Corrections to B-FR5 "store it in an array" (decided)

| B-FR5 says | We implement | Why |
|---|---|---|
| "We can use BFS… and store it in an array" | **BFS order, durable storage:** traversal is breadth-first (parents before children, folder tasks queued level by level), but each discovered page is committed to PostgreSQL (`migration_items` + scan tasks) with its pagination checkpoint in the *same transaction*. Nothing lives only in worker memory. | An in-memory array loses everything on crash, cannot resume a 100k-file scan, cannot report progress (FR16), and cannot be audited/retried per item. BFS *ordering* is kept; array *storage* is replaced. |
| (FR4) manifest example rows `F001…F006` with parent links | ✅ Kept: every manifest row carries source ID, name, type, and **both** `source_parent_id` (Drive parent) and `parent_item_id` (manifest parent row) — distinct fields, never conflated (FR8 needs both). | Placement and reporting need the Drive parent; tree operations need the manifest parent. |

## User scenarios

- **Scenario 1 — Folder selection becomes a manifest:** *Given* the user
  selects folder `College`, *when* the job runs, *then* the manifest contains
  `College` (`SELECTED`), its subfolder `Projects` (`DISCOVERED`), and every
  file under both — before any folder is created at the destination.
- **Scenario 2 — Crash mid-scan:** *Given* a scan of 10,000 files crashes the
  worker halfway, *when* a worker restarts, *then* the scan resumes from the
  last committed page checkpoint per folder — already-persisted rows are not
  duplicated and no folder is rescanned from page 1 (unless its token died, E3).
- **Scenario 3 — Loose file:** *Given* only `A/B/file.pdf` is selected, *when*
  discovery runs, *then* the manifest holds the file (`SELECTED`) plus — in
  PRESERVE mode — `A` and `B` as `STRUCTURAL` ancestors; FLATTEN records no
  structural rows (placement is FR8).

## 3. How it is implemented

### 3.1 Components

- **Scanner** (worker, FR10) — claims scan tasks, pages through Drive, persists
  manifest pages. Runs entirely server-side; browser lifetime is irrelevant.
- **Google Drive adapter** — `ListChildren` (source account; page size 100 for
  scanning) and `GetFileMetadata` (ancestor walk), selective fields incl.
  `md5Checksum`/`size` for FR9/FR13.
- **PostgreSQL** — manifest items (`UNIQUE(migration_id, source_entry_id)`),
  one scan task per folder to enumerate (`UNIQUE(migration_id, source_folder_id)`)
  with `page_token`, status, attempts, lease fields; migration `scan_status`
  + aggregate counters. Exact columns in `databaseDesign.md`.

### 3.2 Initialisation (roots → tasks + selected rows)

In one transaction when the worker first claims the migration (FR10). First the
scanner resolves the **source root ID** (`source_root_id` value) once via
`files.get("root")` as the source account (Drive v3 `about.get` rejects the
`rootFolderId` field selection — verified live 2026-12-29): **top-level items store that
concrete ID in `source_parent_id` (never NULL)** — if Drive omits `parents` for
a My Drive root child, it is normalised to the source root ID. Then:

1. For each normalised **selected folder** (FR5 §3.2): manifest row
   (`SELECTED`, depth 0, `source_parent_id` = real parent or source root ID) +
   a scan task for that folder.
2. For each **selected file**: manifest row (`SELECTED`) with its real
   `source_parent_id` (source root ID if it sits at root). In **PRESERVE mode
   only**, also walk its parent chain *upward* (`files.get` on `parents[0]`,
   repeatedly until the parent **is the source root ID** — collecting folders
   root-first, then inserting them as `STRUCTURAL` rows with correct
   `parent_item_id` chain and depths, the topmost structural row's
   `source_parent_id` = source root ID, the file last). Depth cap 100 and cycle
   detection (visited source IDs) guard pathological graphs; a broken chain
   (deleted/inaccessible ancestor) fails that file's path resolution (E6) —
   FLATTEN needs no chain and is unaffected.
3. Destination placement is **not** decided here (FR8); discovery is identical
   for both modes except structural rows (PRESERVE only). Same logical file set.

### 3.3 Breadth-first scan loop

Tasks are claimed parent-before-child (order by depth, then creation) — folder
tasks discovered from a page are enqueued for later levels. Per task:

```
claim task (lease, commit)                      # FR10 claim protocol
loop while task.page_token != DONE:
    page = Drive.files.list(parent=task.folder,
                            pageToken=task.page_token, pageSize=100)
    BEGIN TX:
        for each item in page: upsert manifest row (dedupe by source ID;
            never downgrade SELECTED→DISCOVERED; set parent_item_id to the
            task folder's manifest row when present)
        for each *folder* item: insert scan task if absent (depth+1)
        for each *shortcut* item: upsert row with copy_status=SKIPPED
            (never traversed — E5); count it in the task's skipped tally
        task.page_token = page.nextPageToken   # checkpoint, same TX
        task.pages_processed++, items_discovered += newly inserted rows
        update migration counters (items/files/folders)  # same TX
    COMMIT                                      # rows + checkpoint together
    if no nextPageToken: mark task COMPLETED (same TX as last page)
release lease
```

Shortcuts get a manifest row (`entry_type` from mime derivation, FR4) marked
`SKIPPED` so they are visible in item reports (FR16) — the folder/file
processors ignore `SKIPPED` rows entirely. Empty folders complete with zero
children (their row is the deliverable, FR5).

### 3.4 Completion & phase handoff

Scan is complete **only when**: every task is `COMPLETED` (no
PENDING/RUNNING/RETRY_WAIT remains), all selected files are initialised, and
PRESERVE structural chains resolved. A coordinator transaction then locks the
migration row, sets `scan_status=COMPLETED`, and transitions phase:
`PRESERVE → FOLDER_CREATE` (FR11), `FLATTEN → FILE_COPY` (FR12, folder phase
skipped). If any task exhausts retries (FR14 classification): task `FAILED`,
`scan_status=INCOMPLETE`, migration → `ACTION_REQUIRED` — **the job never
proceeds on a partial inventory**; other branches keep scanning to maximise the
known manifest, and a manual scan-retry (FR14) resumes failed tasks from their
last committed page token.

### 3.5 Consistency notes

- **No Drive snapshot exists:** files added/removed/renamed mid-scan are seen
  or missed per page timing; a stale row that 404s later fails cleanly in
  FR11/FR12 (permanent, reported), never silently "succeeds". The manifest is
  the job's frozen scope *as discovered* — that is the contract.
- **Counters are derived honestly:** totals count *inserted* rows only
  (upserts of already-known IDs — overlaps, page replays — don't inflate).
  `Σ source_size_bytes` over the manifest feeds FR9's advisory estimate (FR3
  caveat: native files contribute 0/absent, so it is a lower bound).
- **Parent pointers:** `source_parent_id` = Drive's first listed parent
  (files can have several — E4), normalised to the concrete **source root ID**
  for top-level items (never NULL); `parent_item_id` links the manifest row of
  that parent when it is in the manifest (BFS guarantees parents processed
  before children for folder descendants; root-level rows have no manifest
  parent, so `parent_item_id` is NULL while `source_parent_id` carries the
  root ID).

## 4. Edge cases

| # | Case | Handling |
|---|---|---|
| E1 | Worker crashes between Google page fetch and DB commit | No checkpoint advance without rows (same-TX rule) → lease expires, task re-claimed, page refetched and upserted idempotently. Zero loss, zero duplicates. |
| E2 | Crash after commit, before next claim | Resume from stored `page_token`; completed folders are skipped. |
| E3 | Google invalidates a page token mid-task (folder churned) | Restart *that task* from page 1 (`page_token=null`, counts as a classified retry, FR14); upserts dedupe already-persisted rows. Other tasks unaffected. |
| E4 | Item with multiple parents / folder reachable two ways | One manifest row (unique key); first BFS-encountered parent becomes `parent_item_id`, first Drive parent is `source_parent_id`. The alternate path is not separately migrated (FR5 E5). |
| E5 | Shortcut to a folder or file | Recorded `SKIPPED`, **never traversed** (also prevents shortcut cycles); visible in reports (D-08). |
| E6 | Selected file's ancestor chain broken (deleted/inaccessible/non-folder parent) in PRESERVE | That file's structural resolution fails → task/file error recorded, scan `INCOMPLETE` for the job (no partial-inventory migration); FLATTEN unaffected (no chain needed). |
| E7 | Child folder inaccessible (403) or deleted mid-scan | Task classified per FR14 (permission → permanent; 404 → permanent): task `FAILED`, siblings continue, scan ends `INCOMPLETE` → `ACTION_REQUIRED` with resumable retry (FR14). |
| E8 | Overlapping roots (selected folder is ancestor of another selected folder/file) | Task/row uniqueness collapses them; file keeps `SELECTED` where explicitly chosen (FR5 §3.2 rule 3). |
| E9 | Huge folder / deep nesting | 100/page, per-page commit (bounded memory); depth cap 100 → task failure `INCOMPLETE` rather than runaway recursion. |
| E10 | Duplicate IDs within one page, or page replayed after E3 restart | Upsert by `(migration_id, source_entry_id)`; counters count insertions only. |
| E11 | Drive returns `trashed` items despite query | Query always excludes trashed; any trashed row seen defensively is skipped from manifest scope (never migrated) — belt and braces with FR4's `trashed` rejection. |
| E12 | Renames/moves during scan | Manifest freezes name/parent as first observed; later phases verify against destination expectations (FR11/FR13), and 404s classify permanently — no silent re-reading of Drive to "fix" the manifest mid-job. |

## 5. Acceptance criteria

- [ ] Folder/mixed/file selections produce exactly the FR5 scope in the manifest
      (one row per source ID), with `SELECTED`/`DISCOVERED`/`STRUCTURAL`
      classification correct per mode (structural rows PRESERVE-only).
- [ ] Killing the worker mid-scan (between pages and mid-page) resumes from the
      last committed checkpoint with zero duplicates and zero lost pages.
- [ ] Folder/file phases consume only the manifest — a test scan with Drive
      access revoked *after* discovery still creates/copies from stored rows
      (copy itself needs destination access per D-01, discovery does not recur).
- [ ] A permanently failing folder leaves `scan_status=INCOMPLETE` and blocks
      phase transition, while sibling branches still finish scanning.
- [ ] Shortcuts appear as `SKIPPED` rows and are never traversed; trashed items
      never enter the manifest.
- [ ] Counters/totals match actual inserted rows (overlaps and page replays do
      not inflate), and scan completion is transitioned atomically under the
      migration row lock (no racing phase starts).

## 6. Deferred to later documents

- Manifest/scan-task tables, lease columns, indexes → `databaseDesign.md`.
- Claim/lease/heartbeat mechanics, task scheduling, manual scan-retry API →
  FR10/FR14 + `apiDesign.md` (behavioural hooks defined here only).
- Folder creation from structural rows, placement maths → FR8/FR11.

---

*FR6 finalized.*

---
---

# FR7 — Destination selection (MVP: account + root)

**Traces to:** B-FR8 (user selects destination mail from connected accounts;
frontend sends source/destination account IDs), A FR-08 (destination folder —
**deferred**, D-04), A FR-03 (account choice rules).
**Depends on:** FR2 (accounts, capabilities, statuses), FR3 (free-space display).
**Needed by:** FR8 (placement resolves parents against the destination root),
FR9 (creation payload + preflight).

## 1. Requirement

The user picks **which connected account receives the migration**. In MVP the
destination is that account's **My Drive root** — there is no destination-folder
picker yet (D-04 future enhancement; the data model keeps the column for it).
Selection is by internal account **UUID**, never by email (B-FR8 sends IDs;
emails are display/share strings only).

## User scenarios

- **Scenario 1 — Choose destination:** *Given* two destination-ready accounts,
  *when* the user picks one in the wizard, *then* that account (and its root)
  becomes the migration destination, with its free space (FR3) shown.
- **Scenario 2 — Same account both sides:** *When* the account already chosen
  as source is offered as destination, *then* it is not selectable — source and
  destination must be different Google identities.
- **Scenario 3 — Share guidance:** *After* choosing the destination, *then* the
  wizard shows that account's email with the instruction to share the selected
  source roots with it (D-01) before copying can succeed.

## 2. Corrections / refinements to B-FR8 (decided)

| B-FR8 says | We implement | Why |
|---|---|---|
| "User selects a drive mail from list of [2 or 3 destination drive mails]… from frontend we will send the source AccID… we send the destination AccID" | ✅ Kept, hardened: picker lists only the caller's accounts that are `ACTIVE` **and** pass the FR2 destination-capability check; IDs (UUIDs) travel in requests, emails never do. Backend re-validates ownership/status/capability/distinctness at creation (FR9) — the picker is a convenience, not the enforcement. | A tampered/stale client must not be able to aim a migration at another user's account or a read-only token (FR1/FR2). |
| (destination = account only) | ✅ MVP keeps this (D-04): destination = account **root**, stored as the concrete destination root folder ID (not NULL). Clients still cannot *supply* a folder in MVP — any client-provided `destinationFolderId` is rejected; the server resolves and stores the root ID itself (§3.2). | Root-only is exactly what the FR2 spike gate (S1–S3) can validate under candidate `drive.file`; pre-existing-folder access (S4) needs its own scope decision later. |

## 3. How it is implemented

### 3.1 Picker UX (wizard step)

- Lists the caller's **destination-ready** accounts as cards: email, display
  name, status, granted destination capability (FR2), and free space from FR3
  (`GET /api/v1/accounts/{id}/storage`, fetched for listed cards; a storage
  failure on one card degrades to "capacity unknown" — FR3 E6/E9 — and never
  blocks picking).
- The currently chosen **source account is excluded/disabled** in this list
  (Scenario 2). If no destination-ready account exists, the wizard routes to
  FR2 connect (destination intent) instead of showing an empty dead end.
- After a pick, the share-guidance panel (Scenario 3) shows the destination
  email verbatim for the user's manual share step (D-01). Sharing is *not*
  performed by DriveShift by default — but the wizard offers an explicit
  opt-in toggle ("Share selected items with the destination automatically",
  FR9 §3.1 step 4) that performs the share via `permissions.create` as the
  source account, after the user has been told exactly what will be shared.

### 3.2 Root semantics (concrete root IDs, never NULL)

- **Resolved server-side:** at migration creation (FR9) the backend resolves
  the destination account's root folder ID (`destination_root_id` value) via
  `files.get("root")` (v3 `about.get` rejects `rootFolderId` selections —
  verified live 2026-12-29) and stores it in `migrations.destination_folder_id`.
  The client never supplies it (absent/`null` in the request means "use root" —
  an instruction to the server, not a stored value). Symmetrically the scanner
  resolves the **source root ID** into top-level rows' `source_parent_id` (FR6).
- **Per-item:** expected destination parent for top-level PRESERVE folders/files
  and for *every* FLATTEN file is that concrete destination root ID in
  `destination_parent_id` (`expected_destination_parent_id`) — no NULL, no
  sentinel value, no `"root"` string anywhere in stored data.
- **Worker execution:** placement (FR8) just compares concrete IDs —
  `expectedParent == destinationRootId` *is* the root test, so folder/file
  processors need no NULL-root special cases.
- **At the adapter (only place root is translated):** when the target parent
  equals the destination root ID, `files.create`/`files.copy` **omit `parents`**
  (Google/My Drive default root creation; the alias string `"root"` is never
  sent as a parent ID). Verification (FR13) likewise normalises a Google
  response with absent `parents` *or* `parents = [destinationRootId]` as
  "at root".

### 3.3 Validation rules (enforced at FR9 creation, defined here)

1. Destination account exists, belongs to the caller, status `ACTIVE`.
2. Passes `canDestination` over **granted** scopes (FR2 §3.2 — spike-decided
   scope set in config). A source-only (read-only) token fails here with a
   guided "reconnect this account with destination access" (scope upgrade).
3. Provider subject ≠ source account's provider subject (different Google
   identities, FR2 §3.8) — same-row or same-identity picks are rejected.
4. Client-supplied `destinationFolderId` absent or `null` in MVP (meaning
   "use root"); any client-supplied concrete folder ID → validation error
   ("destination folder selection is not available yet"). The server then
   resolves and stores the destination root ID (§3.2).
5. Root resolution: `files.get("root")` must yield the root folder ID for the
   destination (and, at scan time, the source — FR6). If it cannot be resolved,
   creation/scan fails as a retryable upstream error — there is **no NULL fallback**.
6. Destination **access to source roots** (the D-01 shares) is *not* part of
   account selection — it is verified per-root in FR9 preflight (destination
   `files.get` on each selected root) and reported root-by-root. Selecting an
   account is allowed before sharing; creating/copying is what needs the share.

### 3.4 Future seam (deferred, D-04)

When destination-folder selection lands: picker reuses FR4 browser endpoints
against the destination account; the FR2 §3.2 gate (S4) decides whether that
requires upgrading destination intent to full `drive` (pre-existing folders are
outside candidate `drive.file`). The column already stores a concrete folder ID
(the root ID in MVP); the future feature just stores the chosen folder's ID
there instead — no schema or sentinel change needed.

## 4. Edge cases

| # | Case | Handling |
|---|---|---|
| E1 | Destination chosen, then disconnected/`REAUTH_REQUIRED` before creation | FR9 creation re-validates status (rule 1) and rejects with reconnect guidance; picker state is never trusted. |
| E2 | Tampered request: another user's account UUID, source==destination, or any client-supplied folder ID | Rejected at creation (rules 1/3/4); another user's UUID → `404` first (FR1 anti-enumeration), then capability errors only for own accounts. Client-supplied root/folder IDs are never stored — root IDs are resolved server-side only. |
| E3 | Destination account has full `drive` via upgrade (both capabilities true) | Selectable as destination; effective permission is the granted union (FR2 §3.2) — capability checks remain app-level policy. |
| E4 | Same Google identity connected independently by two DriveShift users (FR2 §3.4) | Each user can only ever pick **their own** row; the other user's row/UUID is invisible (`404`). |
| E5 | User shares source roots with the wrong email (typo, personal instead of destination) | Selection still succeeds; FR9 preflight destination-access check fails per root with the *expected* destination email shown — the fix is re-sharing, no migration is queued on a false premise. |
| E6 | Destination storage full/unknown at pick time | Picker shows FR3 numbers/warning; selection is not blocked by FR7 — FR9 preflight gives the advisory fit verdict (FR3 §2). |
| E7 | Only one connected account exists (the source) | Wizard offers FR2 destination-connect instead of a one-item picker (Scenario 2 makes the single account unpickable as destination). |
| E8 | Root resolution (`files.get("root")`) returns no ID for source or destination | No NULL-root fallback: creation (destination) or scan initialisation (source) fails as a retryable upstream/`ACTION_REQUIRED` error naming root resolution — with concrete IDs everywhere, an unresolved root must be loud, never guessed. |

## 5. Acceptance criteria

- [ ] Picker lists only the caller's `ACTIVE`, destination-capable accounts
      (with FR3 free space or an honest "unknown"), excluding the source identity.
- [ ] Picking a destination and creating a migration stores the **concrete
      destination root ID** (resolved server-side via `files.get("root")`) in
      `destination_folder_id` and in top-level items' `destination_parent_id`
      (source root ID likewise in top-level `source_parent_id`) — no NULL-root
      storage anywhere; the adapter omits `parents` exactly when the expected
      parent equals the destination root ID (FR11/FR12 tests).
- [ ] Creation rejects (FR9): non-owned/`404` destination, non-ACTIVE,
      lacking destination capability, source==destination identity, and any
      client-supplied `destinationFolderId` in MVP.
- [ ] After picking, the wizard displays the destination email + share
      instruction; unshared roots are caught in FR9 preflight, not by FR7.

## 6. Deferred to later documents

- Creation payload fields/errors → `apiDesign.md` via FR9.
- Placement resolution against root/structural folders → FR8.
- Destination-folder picker + scope re-decision (S4) → future (D-04).

---

*FR7 finalized.*

---
---

# FR8 — Automatic placement (PRESERVE / FLATTEN resolution)

**Traces to:** B-FR9 (automatic placement once source/destination/files/mode are
chosen), B Option (a) PRESERVE cases 1–3, B Option (b) FLATTEN cases 1–3,
A FR-09.
**Depends on:** FR6 (manifest incl. structural rows + concrete source root ID),
FR7 (concrete destination root ID).
**Needed by:** FR11 (folder creation order/mappings), FR12 (copy parents),
FR13 (verification expectations).

## 1. Requirement

Given the frozen manifest and the chosen mode, **automatically compute where
every item belongs at the destination** — before any Google write call:
`PRESERVE` recreates the source hierarchy under the destination root;
`FLATTEN` puts every file directly under the destination root and creates no
folders. Placement is a pure function of manifest + root IDs (no Google
calls); FR11/FR12 then execute exactly this plan.

## User scenarios

- **Scenario 1 — PRESERVE folder:** *Given* selected folder `College` containing
  `Projects/Project1.pdf` and `resume.pdf`, *when* placement runs, *then*
  `College` maps under the destination root, `Projects` under mapped `College`,
  and both PDFs under mapped parents — B Option (a) Case 2/3.
- **Scenario 2 — PRESERVE loose nested file:** *Given* only `A/B/file.pdf`
  selected (`A`,`B` structural, FR6), *when* placement runs, *then* `A` maps
  under the destination root, `B` under mapped `A`, and the file under mapped
  `B` — reconstructing the full path (D-02).
- **Scenario 3 — FLATTEN:** *Given* the same selections, *when* mode is
  FLATTEN, *then* no folder mappings exist and every file's expected parent is
  the destination root ID (B Option (b)).

## 2. Corrections / refinements to B Option (a)/(b) (decided)

| B says | We implement | Why |
|---|---|---|
| PRESERVE Case 1 (files): root files have `parent_id as NULL`; folder files need "parent folders discovered" | Root is a **concrete ID, never NULL**: root-level items' `source_parent_id`/`destination_parent_id` hold the source/destination root IDs (FR6/FR7). Folder files resolve through the structural-folder mapping. | Worker placement/comparison logic stays uniform (single ID-equality test for root); NULL-root branches are the bug farm the root-ID decision removed. |
| FLATTEN: "No folder in Manifest… parent_id as NULL… we don't even need to create the Migration Table" | Manifest still records folders + true source parents (FR6); FLATTEN simply creates **no destination folders/mappings** and overrides every *file's* expected parent to the destination root ID. Folder rows are placement-`SKIP`. | Source lineage stays auditable/reportable (FR16) and cleanup scope (FR15) stays computable; skipping the manifest would blind reporting. |
| (implied) selected folder's ancestors matter in PRESERVE | **Only individual files** get structural ancestors (D-02). A *selected folder* is itself a placement root: it maps directly under the destination root, its unselected ancestors are **not** recreated. | The user selected that folder as the unit to migrate; recreating its whole ancestry would surprise (and differs from file-only semantics, which need the path to exist). |

## 3. How it is implemented

### 3.1 Placement resolution (pure function over the manifest)

Inputs per item: `source_parent_id` (concrete; source root ID at top level),
`parent_item_id`, `selection_type`, entry type, mode; plus the two root IDs.
Resolution of any item's expected destination parent:

```
resolve(item):
  if item is SKIPPED shortcut:            → NONE (never placed)
  if mode == FLATTEN:
      file  → destinationRootId
      folder→ NONE (not created; summary only)
  else PRESERVE:
      if item.source_parent_id == sourceRootId:
          → destinationRootId                       # top-level anything
      else:
          → folderMapping[item.source_parent_id].destination_folder_id
            (must exist and be VERIFIED before use — FR11 barrier)
```

One rule covers every B case: subsumed/overlapping selections (FR5) need no
special-casing because resolution keys off the **recorded source parent**, not
off how the item was selected. A selected file inside a selected folder thus
resolves via its parent folder's mapping, exactly like a discovered file.

### 3.2 What gets a folder mapping (PRESERVE only)

One mapping per manifest **FOLDER** row — `SELECTED`, `DISCOVERED`, and
`STRUCTURAL` alike (columns in `databaseDesign.md`; creation execution is
FR11): `source_folder_id`, `source_parent_folder_id`, `expected_destination_parent_id`
(resolved per §3.1 once the parent mapping is verified; root-level folders get
the destination root ID immediately), `destination_folder_id` (filled by FR11).
FLATTEN creates zero mappings. Empty folders are mappings like any other
(that is their deliverable in PRESERVE).

### 3.3 When expected parents are materialised

Two moments, keeping "pending" distinct from "root" (pending = parent mapping
not yet created, a transient folder-phase state — never stored at file phase):

1. **Post-scan planning (both modes):** root-level items and all FLATTEN files
   get `expected_destination_parent_id` = destination root ID / per-mode value
   immediately; non-root PRESERVE items referencing a not-yet-created parent
   folder stay *pending resolution*.
2. **Folder phase (FR11) / file-phase gate:** each folder's expected parent is
   set when its parent mapping verifies; after the FR11 barrier, a single
   bulk resolution stamps every remaining item's concrete expected parent from
   the verified mappings. From the file phase onward, **every** placed item's
   expected parent is a concrete ID (root or mapped folder) — the FR13
   verification target.

### 3.4 Worked examples (destination root = `DROOT`, source root = `SROOT`)

| Manifest item | PRESERVE expected parent | FLATTEN expected parent |
|---|---|---|
| Folder `College` (`SELECTED`, parent `SROOT`) | `DROOT` (mapping created) | — not created |
| Folder `College/Projects` (`DISCOVERED`) | mapping(`College`).destination | — not created |
| File `Projects/Project1.pdf` | mapping(`Projects`).destination | `DROOT` |
| File `College/resume.pdf` | mapping(`College`).destination | `DROOT` |
| Loose file `A/B/file.pdf` (`SELECTED`) | mapping(`B`).destination | `DROOT` |
| Structural `A` / `B` | `DROOT` / mapping(`A`).destination | — (row only exists in PRESERVE) |
| Nested selected folder `X/B` (parent `X` unselected) | `DROOT` (placement root — §2) | — not created |
| File at source root | `DROOT` | `DROOT` |

## 4. Edge cases

| # | Case | Handling |
|---|---|---|
| E1 | Item's `source_parent_id` is neither the source root ID nor a manifest folder (shouldn't happen — FR6 invariants) | Placement unresolvable → item `BLOCKED` with a scan-integrity error (FR13/FR14 reporting); never guessed to root. |
| E2 | Parent folder mapping failed/blocked (FR11) | Descendants stay pending→`BLOCKED_BY_PARENT_FAILURE` (FR14); independent branches unaffected; file phase per FR11 barrier rules. |
| E3 | Multi-parent source file | Placement follows the single recorded `source_parent_id` (FR6 §3.5) — other locations ignored, by design. |
| E4 | Duplicate names under one destination parent | Allowed — placement keys on IDs, Google permits same-name siblings; no renaming/deduping by name anywhere. |
| E5 | Selected folder nested under unselected ancestors vs loose file inside it | Folder maps to `DROOT` (§2); the loose file *inside that same folder*, if also individually selected, resolves via the folder's mapping (overlap rule §3.1) — no double path. Quartet covered in §3.4. |
| E6 | FLATTEN with name collisions (same filename from different source folders) | All land in `DROOT` possibly with identical names — Google allows it; FR13 verifies by **destination ID + parent**, not name uniqueness. (Renaming is out of scope.) |
| E7 | Empty selected folder | PRESERVE: mapping created, zero file placements. FLATTEN: `SKIP`, reported in summary (FR16). |
| E8 | Shortcuts (`SKIPPED` rows) | Placement `NONE` in both modes; processors ignore them (FR6). |

## 5. Acceptance criteria

- [ ] For every B Option (a)/(b) case (files-only root/nested, folders-only,
      combined; PRESERVE vs FLATTEN), resolved expected parents match §3.4 —
      asserted by unit tests over fixture manifests with concrete root IDs.
- [ ] No placed item ever stores a NULL/`"root"`/sentinel parent at or after
      the file phase; pending resolution exists only transiently in the folder
      phase and is never mistaken for root.
- [ ] FLATTEN produces zero folder mappings and every file's expected parent ==
      destination root ID; PRESERVE produces exactly one mapping per
      non-skipped folder row (incl. structural and empty).
- [ ] Unresolvable-parent items (E1) and blocked subtrees (E2) surface as
      blocked with reasons — placement never falls back to root silently.

## 6. Deferred to later documents

- Mapping-table write mechanics, post-barrier bulk stamp → FR11/FR12 + `databaseDesign.md`.
- FR13 verification comparisons against these expectations.
- Destination-folder placement (non-root) → future (D-04); §3.1's root legs
  are the only place it would change.

---

*FR8 finalized.*

---
---

# FR9 — Migration creation & preflight

**Traces to:** A FR-10 (create = durable record + outbox in one transaction,
`202 Accepted`, no scanning/copying in the request), A FR-07 (backend never
trusts client item metadata), FR3/FR5/FR7 seams defined earlier.
**Depends on:** FR2 (accounts/capabilities), FR3 (storage), FR5 (selection
payload), FR7 (destination root resolution).
**Needed by:** FR10 (outbox/worker handoff), FR6 (scanner consumes the root
rows created here).

## 1. Requirement

`POST /api/v1/migrations` accepts the user's *intent* — source account,
destination account (root), mode, selected root IDs — validates it thoroughly
(including live Drive checks on the selected roots), and **atomically** creates
a durable `QUEUED` migration plus its first outbox event, returning `202`.
After commit, the job belongs to the worker (FR10); the browser may close.

## User scenarios

- **Scenario 1 — Happy path:** *Given* a valid selection and both accounts
  ready, *when* the user confirms, *then* the API returns `202` with the
  migration ID within ~a second for typical root counts, and the job appears
  in migration history as `QUEUED / SCAN`.
- **Scenario 2 — Unshared source:** *Given* the destination cannot yet access a
  selected root (D-01 share missing), *when* the user confirms, *then* creation
  is rejected naming that root and the destination email to share with — no
  migration row is created.
- **Scenario 3 — Double-click / retry:** *Given* the same create request is
  submitted twice with the same idempotency key (double-click, network retry
  after a lost response), *then* exactly one migration exists and both calls
  return it.

## 2. How it is implemented

### 3.1 Request & validation (synchronous, before any write)

Headers: session auth (FR1), `Content-Type: application/json`,
**`Idempotency-Key: <client-generated UUID>` (required)**. Body (wire contract
in `apiDesign.md`):

```json
{ "sourceAccountId": "…uuid…", "destinationAccountId": "…uuid…",
  "destinationFolderId": null, "folderStructure": "PRESERVE",
  "selectedItems": [ {"id": "drive-file-id", "type": "FILE"} ],
  "options": { "verifyChecksumsWhenAvailable": true,
               "includeShortcuts": false, "sourceCleanup": "KEEP_SOURCE",
               "autoShareWithDestination": false } }
```

Checks, in order — all failures create **nothing** (no migration, no
idempotency record, so a fixed retry with the same key can succeed):

1. **Shape:** mode ∈ {PRESERVE, FLATTEN}; 1..1,000 selected items
   (configurable cap, FR5); each `id` non-empty, each declared `type` ∈
   {FILE, FOLDER}; `destinationFolderId` absent/null only (FR7 rule 4);
   `includeShortcuts`, if sent, must be `false` in MVP (D-08);
   `sourceCleanup` ∈ {KEEP_SOURCE (default), TRASH_SOURCE} recorded as
   *intent only* — execution still requires the separate FR15 approval;
   `autoShareWithDestination` (default false, step 4 below).
2. **Accounts:** source & destination exist for this user (`404` otherwise),
   `ACTIVE`, source passes `canSource`, destination passes `canDestination`,
   provider subjects differ (FR7 §3.3 rules 1–3).
3. **Root re-validation (live, bounded):** de-duplicate IDs, then fetch each
   root's metadata **as the source account** with bounded concurrency (5) and
   an overall deadline (~15 s): must exist, `trashed=false` (FR4), accessible.
   Server-derived type must match declared (`FILE`/`FOLDER`); a shortcut root
   is the one exception — accepted as a future `SKIPPED` row (FR6), not a
   rejection, unless *all* roots are shortcuts (then: no eligible roots →
   reject). All invalid roots are collected and reported together (not
   fail-on-first). Google `429/5xx/timeout` during validation → **retryable
   error, nothing created** (safe to retry with the same idempotency key).
4. **Destination access (D-01):** fetch each root **as the destination
   account** (`files.get`): every root must be readable by the destination
   (selected folder shares cover their subtree; loose files need their own
   access). Any inaccessible root → reject the whole request, naming each
   failing root and the destination email to share with (Scenario 2).
   **Opt-in auto-share** (`options.autoShareWithDestination: true`): before
   this check, grant the destination account `reader` access to each
   **owned** root via `permissions.create` as the source account
   (`sendNotification=false`; folder shares cover contents). Best-effort
   per root — the destination fetch remains authoritative, so unowned
   roots still fail with the same named detail. The permission persists
   after creation until the user revokes it in Drive.
5. **Root resolution:** resolve the destination root ID via
   `files.get("root")` as destination (FR7 §3.3 rule 5; failure → retryable
   error, nothing created).

### 3.2 Atomic creation transaction

One PostgreSQL transaction — either everything lands or nothing does:

1. Lock/insert the **idempotency record** scoped `(user_id, key)` with a
   SHA-256 fingerprint of the canonicalised request (normalised: sorted unique
   selected IDs, applied option defaults). Same key + same fingerprint → return
   the existing migration (idempotent replay, Scenario 3, incl. two truly
   concurrent duplicates — the unique key serialises them). Same key +
   different fingerprint → `409` (contract in `apiDesign.md`).
2. Insert the **migration row**: `QUEUED`, phase `SCAN`, `scan_status=PENDING`,
   mode, source/destination account IDs, `destination_folder_id` = resolved
   destination root ID (concrete, FR7), counters zero.
3. Insert **root manifest rows** from the step-3 validation fetches (no extra
   Google calls): `SELECTED` files/folders with name/mime/size/md5/modified/
   parents/webViewLink (depth provisional 0; FR6 refines depths/chains), and
   `SKIPPED` rows for shortcut roots. Client-supplied metadata is never stored
   as truth — only the re-fetched values.
4. Insert the **outbox event** (`migration.created`, payload = IDs only, D-10).

Commit → respond `202 {migrationId, status: QUEUED, currentPhase: SCAN, createdAt}`.
The FR10 outbox publisher then delivers to RabbitMQ; the worker (FR6) creates
scan tasks from the `SELECTED` folder rows and structural chains for files.
No scanning, folder creation, or copying ever happens inside this request.

### 3.3 Post-scan preflight (advisory, worker-side)

After FR6 completes the manifest, the worker computes and stores migration
**warnings** (surfaced by FR16; never silently dropped, never hard-blocking
except where FR6 already blocked the phase):

- **Capacity estimate:** `Σ source_size_bytes` (lower bound — native files
  report 0/absent, FR6 §3.5) vs destination free space from a *fresh* FR3
  snapshot: fits → no warning; exceeds → `CAPACITY_MAY_BE_INSUFFICIENT`
  warning quoting both numbers; limit unknown → `CAPACITY_UNKNOWN` warning.
  Advisory only (FR3 §2): the job still proceeds; quota failures during copy
  are classified per item in FR12/FR14.
- **Skipped inventory:** shortcut count (whole job, incl. discovered) summarised
  for the final report (FR16).

Writable-state note: creation-time checks (3.1) are the *gate*; post-scan
preflight (3.3) is *information*. Permission revocations between them surface
again as FR12 copy errors — preflight is never treated as a guarantee (A FR-10).

## 4. Edge cases

| # | Case | Handling |
|---|---|---|
| E1 | Double-submit / lost response / concurrent duplicate creates | Idempotency record (§3.2 rule 1): one migration, identical `202` for replays; different body under same key → `409`. |
| E2 | Validation passes, DB transaction fails | Full rollback — no migration, no root rows, no outbox; Google was only read, so retry is clean. |
| E3 | Google 429/5xx/timeout during root validation or root resolution | Retryable error, nothing created (checks happen pre-transaction). Client retries with same key. |
| E4 | One root deleted/trashed/type-changed since browsing | Collected with all other invalid roots in one `422`-style validation response (§3.1 rule 3) — user fixes selection and resubmits; no partial migration. |
| E5 | Destination access missing for *some* roots | Whole request rejected, every unshared root named with the destination email (Scenario 2). Partial-scope migrations are never silently created. |
| E6 | All selected roots are shortcuts | Rejected ("no eligible items") — a migration consisting only of `SKIPPED` rows is not queued. |
| E7 | Account disconnected/`REAUTH_REQUIRED` between picker and POST | §3.1 rule 2 re-checks live status from DB (and token usability surfaces at first Google call) → rejected with reconnect guidance. |
| E8 | 1,000-root selection (at cap) | Validation fan-out is bounded-concurrency with a deadline; exceeding the deadline → retryable error rather than a half-validated queue (E3). Typical selections are single-digit roots. |
| E9 | `Idempotency-Key` missing/malformed | Rejected (`400`-class, `apiDesign.md`) — creates are never accepted unkeyed, because a lost-response retry could double-queue a migration. |
| E10 | Client sends `destinationFolderId` of a real folder (future-feature anticipation) | Rejected per FR7 rule 4 — root ID is server-resolved (§3.1 rule 5), never client-supplied. |

## 5. Acceptance criteria

- [ ] Valid request → `202` + `QUEUED/SCAN` migration; root rows + outbox event
      exist in the same commit or not at all (kill-DB-mid-transaction test).
- [ ] Replay with same key+body returns the same migration and creates no
      duplicate; same key+different body → `409`; missing key → rejected.
- [ ] Unshared/inaccessible/deleted/type-mismatched roots → nothing created,
      all offending roots named in one response, destination email shown for
      share failures.
- [ ] Shortcut roots become `SKIPPED` rows and don't block other roots; an
      all-shortcut selection is rejected with no migration.
- [ ] Stored metadata on root rows equals re-fetched Drive values (tampered
      client name/size/type has no effect); `destination_folder_id` equals the
      server-resolved root ID.
- [ ] Post-scan capacity warning appears when the size estimate exceeds known
      free space, and the job still proceeds (advisory), with quota failures
      surfacing per-item later (FR12/FR14).

## 6. Deferred to later documents

- Exact payloads, error envelope/codes, deadline/concurrency config values →
  `apiDesign.md`; idempotency/migration/outbox columns → `databaseDesign.md`.
- Outbox publishing, worker claiming, phase transitions → FR10.
- Migration list/detail/items/audit read endpoints → FR16.

---

*FR9 finalized.*

---
---

# FR10 — Background processing (outbox, RabbitMQ, worker)

**Traces to:** B-FR10 (background processing: folders first, then files from the
manifest), A FR-18 (transactional outbox + RabbitMQ), A FR-19 (phases/
concurrency), A FR-17 (leases/recovery — mechanics here, policy in FR14).
**Depends on:** FR9 (migration + outbox event in one transaction).
**Needed by:** FR6/FR11/FR12 (all execution), FR14 (retries/recovery loops),
FR16 (progress derives from the state this FR maintains).

## 1. Requirement

All long-running work (scan, folder creation, file copy, verification) executes
in a **separate worker process**, triggered reliably from the database —
never inside HTTP requests, never dependent on browser/laptop lifetime.
PostgreSQL is the sole authority on job state; RabbitMQ only *wakes* workers.
Losing a message, duplicating a message, or crashing any process must never
lose or double-execute work (at-least-once delivery + idempotent claiming).

## User scenarios

- **Scenario 1 — Browser closes:** *Given* a `202` from FR9, *when* the user
  closes the browser, *then* the worker still scans/copies/verifies to
  completion server-side.
- **Scenario 2 — Worker crash/restart:** *Given* the worker dies mid-job,
  *when* any worker (re)starts, *then* it resumes from PostgreSQL state —
  verified items are skipped, in-flight items are reconciled per FR14.
- **Scenario 3 — RabbitMQ outage:** *Given* the broker is briefly unavailable,
  *when* it returns, *then* queued wakeups deliver and no migration is lost
  (outbox rows + DB recovery scan, §3.4).

## 2. How it is implemented

### 3.1 Topology & components

```mermaid
flowchart LR
    API[Go API process<br/>+ outbox publisher loop] -->|commit migration+outbox| PG[(PostgreSQL<br/>source of truth)]
    API -->|durable msg, publisher confirms| MQ[(RabbitMQ<br/>migration.jobs + DLQ)]
    MQ --> W[Go worker process<br/>consume → claim from PG → Drive calls]
    W -->|state updates| PG
    W -->|files.list/create/copy/get| G[Google Drive API]
    W -.->|recovery scan: due retries, expired leases, orphans| PG
```

- **Outbox publisher** runs as a loop inside the API process (no extra binary
  in MVP; separable later). Poll `OUTBOX_POLL_INTERVAL` (default 1 s): claim a
  batch of due `PENDING` outbox rows (`FOR UPDATE SKIP LOCKED`, mark
  `PUBLISHING` with a short lease owner), publish each with **publisher
  confirms** as a **persistent** message (delivery mode 2) to the durable queue
  `migration.jobs`, then mark `PUBLISHED` (+`published_at`). Publish failure →
  back to `PENDING` with `attempt_count++`, exponential `next_attempt_at`
  (FR14 helper; after a large cap, `FAILED` + alert — the DB recovery scan in
  §3.4 still finds the migration, so `FAILED` here can never lose the job).
- **Message format (IDs only, D-10):**
  `{eventId, eventType: "migration.work_requested", migrationId}` — no file
  data, no tokens, no item payloads. Event ID = outbox row ID, carried so
  duplicate deliveries are recognisable in logs (dedupe itself is by DB state).
- **Queue:** durable `migration.jobs` with dead-letter exchange to durable
  `migration.jobs.dlq`. Prefetch bounded by worker concurrency (below).

### 3.2 Worker consumption & acknowledgement

1. Consume manually-acked messages. Malformed payload (bad JSON/missing IDs)
   → **reject to DLQ immediately** (poison; nothing in DB can fix it).
2. Valid wakeup → load the migration from PostgreSQL:
   - Terminal (`COMPLETED/PARTIALLY_COMPLETED/FAILED/CANCELLED`) → **ack & discard** (duplicate/no-op wakeups are expected, D-10 duplicate-delivery safety).
   - `PAUSED`/`ACTION_REQUIRED` → ack & discard (resume/retry publishes a fresh wakeup, FR14/FR16).
   - Otherwise enter the **drain loop** (§3.3) for this migration until no work
     is currently claimable (phase done, waiting on retries, or blocked).
3. **Ack only after** every state change this wakeup caused is committed to
   PostgreSQL. Crash before ack → redelivery → drain loop re-enters from DB
   state (idempotent by construction). Retryable per-item failures are
   persisted as `RETRY_WAIT` + `next_retry_at` (FR14) and then acked — the
   message is *not* nack-looped; the recovery scheduler (§3.4) re-wakes the
   migration when retries come due.
4. Graceful shutdown (`SIGTERM`): stop consuming and stop claiming; let
   in-flight Google calls finish within a bounded grace window and persist
   their outcomes; anything not yet remotely started loses its lease and
   returns to claimable (FR14 uncertain-outcome rules cover calls that *were*
   started).

### 3.3 Claim protocol & phase dispatch (the drain loop)

All work units — scan tasks (FR6), folder mappings (FR11), manifest items
(FR12) — use one claiming discipline:

```
BEGIN;
SELECT … WHERE migration_id=$1 AND status IN (claimable)
  AND (next_retry_at IS NULL OR next_retry_at<=now())
  AND (locked_until IS NULL OR locked_until<now())
ORDER BY depth, created_at LIMIT $batch
FOR UPDATE SKIP LOCKED;
UPDATE … SET status=IN_PROGRESS, locked_by=$workerId,
             locked_until=now()+30s, lease_version=lease_version+1;
COMMIT;   -- never hold a transaction across a Google call
… call Google outside any DB transaction …
BEGIN; UPDATE … SET <outcome> WHERE id=$id AND lease_version=$v
  AND locked_by=$workerId; COMMIT;   -- stale owners cannot overwrite (CAS)
```

- **Lease heartbeat:** while a claimed unit's Google call runs longer than the
  lease (30 s, configurable), the worker extends `locked_until` (10 s interval,
  conditional on `lease_version`+owner). Lease expiry does not prove the call
  failed — FR14 treats expired-lease `IN_PROGRESS` units as *uncertain* and
  reconciles before re-calling Google.
- **Dispatch by migration `current_phase`:** `SCAN` → claim scan tasks (FR6);
  `FOLDER_CREATE`/`FOLDER_VERIFY` → folder processor (FR11);
  `FILE_COPY`/`FILE_VERIFY` → file processor (FR12/FR13);
  `FINALIZE`/`SOURCE_CLEANUP` → FR15/FR16 finalisers.
- **Phase coordinator (only transition owner):** after a drain pass, a single
  transaction locks the migration row and checks the FR6/FR11/FR12 transition
  conditions (scan complete; all required folders verified; files terminal).
  Individual item workers never transition phases. FLATTEN never enters folder
  phases (FR6 §3.4).
- **Concurrency:** bounded by config — global in-flight items per worker
  (`WORKER_CONCURRENCY`, default 10) **and** a per-Google-account limiter
  (default 4, FR14) shared across that worker's goroutines; pause/cancel flags
  are checked before every claim (FR16). Multi-worker deployments divide work
  naturally via `SKIP LOCKED` (a lease is per-unit, not per-migration).

### 3.4 Recovery scheduler (PostgreSQL is the authority)

A loop in every worker (default every 5 s, configurable) finds migrations whose
`updated_at`/work is stalled and ensures a wakeup exists, covering every loss
mode: unpublished/failed outbox rows, lost RabbitMQ messages, workers that
crashed mid-drain, and retries that became due with no message:

- Migrations in non-terminal, non-paused phases with (a) claimable work,
  (b) a `RETRY_WAIT` unit whose `next_retry_at` passed, or (c) an
  `IN_PROGRESS` unit whose lease expired (→ FR14 uncertain handling on claim).
- For each, publish a fresh `migration.work_requested` (new event ID is fine —
  delivery is a hint; DB state decides). Stalled-detection uses a threshold
  (e.g. no progress for >30 s while work is claimable) to avoid wakeup spam
  during healthy long Google calls.
- This scheduler is also what makes §3.2's ack semantics safe: acking early
  can never strand work, because due work in PostgreSQL always gets re-woken.

### 3.5 Health & observability hooks

Worker exposes its own tiny HTTP listener (`WORKER_HTTP_ADDR`): `/health/live`
(process up) and `/health/ready` (PostgreSQL + RabbitMQ reachable), plus the
FR17 metrics surface (queue depth consumed here; item/lease metrics in FR14/17).
Worker identity = `hostname + boot UUID`, stamped on leases/audit.

## 4. Edge cases

| # | Case | Handling |
|---|---|---|
| E1 | Publisher crashes after RabbitMQ confirms but before marking `PUBLISHED` | Duplicate wakeup on next publish — worker dedupes by DB state (§3.2 rule 2). Expected, safe. |
| E2 | RabbitMQ down at creation/publish time | Outbox rows stay `PENDING` (bounded backoff); API creation still succeeded (DB-first). Recovery follows §3.4 once broker returns. |
| E3 | Two workers claim the same migration concurrently | `SKIP LOCKED` gives each unit to exactly one owner; phase transitions serialise on the migration row lock. |
| E4 | Worker killed mid-Google-call (lease expires while call may have landed) | Unit returns claimable after expiry as FR14 *uncertain* → reconcile via `appProperties`/destination-ID before any repeat create/copy. Never blind-retry. |
| E5 | Slow/stalled worker holds lease past expiry, then writes late | CAS on `(lease_version, locked_by)` rejects the stale write; the newer owner's state stands. Heartbeat (30 s lease/10 s beat) makes this rare, not impossible — hence CAS. |
| E6 | Poison message (malformed JSON, unknown fields, nonexistent migration ID) | Malformed → DLQ. Nonexistent/terminal migration → ack & discard (log at warn). Processing errors never DLQ the wakeup — item state in DB drives FR14 retries. |
| E7 | Message arrives for a phase whose prerequisites aren't met (e.g. FILE_COPY wakeup during scan) | Drain loop dispatches by *current* DB phase only; out-of-phase wakeups degenerate to a no-op pass + coordinator re-check. DB order, not message order, governs. |
| E8 | Clock skew across processes affecting leases/`next_retry_at` | All timestamps are DB-server `now()`-based (`timestamptz`); app clocks only stamp audit/display times. |
| E9 | API scaled to multiple replicas (future) | Publishers race safely via `SKIP LOCKED` outbox claiming; duplicate publishes remain possible-but-harmless (E1). No sticky routing assumed. |
| E10 | Graceful shutdown during a big copy call that exceeds grace window | Process exits after grace; lease expires; FR14 reconciliation adopts or retries the remote result — shutdown never marks it failed blindly. |

## 5. Acceptance criteria

- [ ] Migration created via FR9 is picked up with no client connection held;
      killing the browser/client mid-job has zero effect on completion.
- [ ] Killing the worker at arbitrary points (between claim, mid-Google-call,
      post-commit pre-ack) resumes correctly: no lost units, no double execution
      beyond FR14-reconciled uncertain ops, stale writes CAS-rejected.
- [ ] Stopping RabbitMQ stalls wakeups but loses nothing: on recovery, jobs
      complete via outbox/DB state (E2/E1 tested).
- [ ] Duplicate and out-of-phase wakeups are no-ops; malformed messages land in
      the DLQ and nothing else is affected.
- [ ] Phase transitions occur only via the coordinator transaction (concurrent
      workers cannot skip the FR11 folder barrier or finalize early).
- [ ] `SIGTERM` drains gracefully: no new claims, in-flight outcomes persisted
      or left for FR14 reconciliation, process exits within the grace window.

## 6. Deferred to later documents

- Outbox/lease columns, indexes (due-retry/expired-lease partial indexes) →
  `databaseDesign.md`; queue/exchange names + env config → `apiDesign.md`/FR17-ops.
- Uncertain-outcome reconciliation details, backoff/classification → FR14.
- Pause/cancel flag semantics → FR16 (checked here at claim time).
- Publisher-as-separate-binary, quorum queues, multi-region workers → future scale-out.

---

*FR10 finalized.*

---
---

# FR11 — Folder creation phase & barrier (PRESERVE only)

**Traces to:** B-FR11 (folder creation via `file.create()`, response fields,
verify returned parent vs destination parent from mapping table),
B complete-process Phase 1 (create all → verify all → retry failures),
A FR-12/FR-13.
**Depends on:** FR6 (manifest folders), FR8 (placement/mappings), FR10 (claim/lease).
**Needed by:** FR12 (file phase cannot start until the barrier passes).

## 1. Requirement

In PRESERVE mode, create **every required destination folder** (selected,
discovered, structural — FR8 §3.2), parent-before-child, each tagged with
recovery markers, then verify each one. **Phase barrier:** no file copy begins
until scan is complete and every required folder mapping is `VERIFIED`
(FLATTEN skips this FR entirely — FR6 hands straight to FR12).

## User scenarios

- **Scenario 1 — Tree recreation:** *Given* `College/Projects/*.pdf` selected,
  *when* the folder phase runs, *then* destination `College` is created under
  the destination root first, `Projects` inside it — and only then may any
  file copy start.
- **Scenario 2 — Lost response:** *Given* a create call timed out after Google
  created the folder, *when* the lease expires, *then* the worker finds the
  folder by its `appProperties` markers and adopts it instead of creating a
  duplicate.
- **Scenario 3 — One branch fails:** *Given* folder `A` permanently fails,
  *then* folders/files under `A` become `BLOCKED`, folder `B` still completes,
  and the migration ends partial — never "completed" (FR14).

## 3. How it is implemented

### 3.1 Marker contract (recovery identity)

Every destination folder create carries `appProperties`:
`driveshift_migration_id`, `driveshift_source_folder_id`. Identical marking
convention for files in FR12 (`driveshift_source_entry_id`). Markers are
private to our OAuth client identity; all recovery searches run **as the
destination account under the same app identity** that created them.

### 3.2 Create step (per mapping, claimed per FR10)

Claimable only when its expected parent is resolvable *now*: parent is the
destination root ID, or the parent mapping is already `VERIFIED` (its
`destination_folder_id` known). Then, as the destination account:

1. **Uncertain check first if `remote_operation_started_at` is set and no
   destination ID is stored** (a previous attempt may have landed — FR14):
   search destination by both markers. Exactly one match → validate (§3.3) and
   adopt. None → proceed to create. Multiple → reconciliation conflict (FR14).
2. `files.create` with `{name, mimeType: application/vnd.google-apps.folder,
   parents: [expectedParent]}` — omitting `parents` iff expected parent is the
   destination root ID (FR7 §3.2). Record `remote_operation_started_at` first.
3. On success, **immediately persist** `destination_folder_id` + status
   `CREATED` (CAS lease tx). A crash after this line never re-creates.

### 3.3 Verify step (per mapping; the `FOLDER_VERIFY` sub-phase)

Claimable from `CREATED` (and directly after an adoption). Verification uses
the create response when it contains all required fields (efficient path,
D-10); otherwise a targeted `files.get`. Checks — all must pass:

- `id` present (and matches the stored destination ID); not `trashed`.
- `name` == manifest folder name; `mimeType` == folder MIME.
- `parents` == expected parent, with absent `parents` ≡ destination root ID
  (FR7 §3.2 normalisation); `appProperties` markers match when returned.

Pass → `VERIFIED` (+ `verified_at`), stamp this folder's children's expected
parents (now resolvable) and unblock dependent mappings/files. Fail → per
FR14 classification (transient → `RETRY_WAIT` with backoff; permanent →
`FAILED_PERMANENT`, descendants `BLOCKED`, independent branches continue).

### 3.4 Phase barrier (coordinator, FR10 §3.3)

Transition `FOLDER_CREATE/FOLDER_VERIFY → FILE_COPY` in one transaction locking
the migration row, only when **all** hold: scan `COMPLETED`; every required
mapping `VERIFIED`; zero mappings in pending/creating/created/verifying/
retry-wait/failed/blocked. Zero required mappings (e.g. loose root files only)
satisfies the barrier vacuously *after* scan completion. A failed folder does
not open the barrier for its subtree — FR12 claims only items whose parent
mapping is `VERIFIED`, so unaffected branches still copy while the barrier
for the failed branch holds (final outcome per FR14/FR16 partial rules).

## 4. Edge cases

| # | Case | Handling |
|---|---|---|
| E1 | Create response lost / worker crash post-create | §3.2 step 1 adoption by markers — no duplicate folder (Scenario 2). |
| E2 | Two folders with the same name under one parent | Legal in Drive; markers + IDs distinguish them. Never dedupe/lookup by name. |
| E3 | Parent folder deleted at destination mid-phase | Child verify/create gets 404/permission → classified (FR14); parent re-verification fails → subtree blocked, siblings continue. |
| E4 | Marker search returns eventually-consistent zero hits right after a timeout | FR14 uncertain protocol waits/retries the *search* before any re-create; a fresh create is issued only on a confirmed none. |
| E5 | Multiple marker matches (earlier bug/race created duplicates) | Stop that mapping as reconciliation-conflict (permanent, reported); never pick one arbitrarily, never create a third. |
| E6 | Destination quota/permission denied on create | FR14: quota → action-required class; permission → permanent for that subtree. Other branches proceed. |
| E7 | Source folder renamed/deleted after scan | Manifest snapshot is authoritative (FR6 §3.5): the planned folder is still created from snapshot data; its files' later 404s classify in FR12. |
| E8 | Empty folder | Mapping created + verified like any other (its content is the folder itself). |

## 5. Acceptance criteria

- [ ] Parent-before-child order holds under concurrent workers (child create
      never precedes parent `VERIFIED`); roots' creates omit `parents`.
- [ ] Kill-worker-after-create-before-commit test: recovery adopts the folder
      by markers; destination contains exactly one folder per mapping.
- [ ] Barrier test: with any required mapping unverified (pending/retrying/
      failed/blocked), `FILE_COPY` never starts for its dependent items.
- [ ] Permanent parent failure blocks exactly its subtree; sibling branches
      reach `VERIFIED`; migration cannot end `COMPLETED` (FR14/FR16).
- [ ] Verification rejects wrong name/MIME/parent/trashed responses (mocked
      adapter tests) and accepts absent-`parents` ≡ root.

## 6. Deferred to later documents

- Mapping-table columns/status transitions → `databaseDesign.md`; create/search
  request fields → adapter contract (`apiDesign.md` for user-facing retry/manual ops).
- Retry classification/backoff/attempt budgets → FR14. File-phase execution → FR12.

---

*FR11 written — awaiting bulk review.*

---
---

# FR12 — File copy phase (destination-authenticated, server-side)

**Traces to:** B-FR11 (2) (`file.copy()` into destination parent, atomic
success/fail + response verification), B complete-process Phase 2,
A FR-14 + App-level decision D-01 (approach 1).
**Depends on:** FR11 barrier (PRESERVE) or FR6 completion (FLATTEN), FR8
(expected parents), FR10 (claim/lease/limiters).
**Needed by:** FR13 (verification of copied items), FR15 (cleanup eligibility).

## 1. Requirement

Copy every required manifest **file** to its FR8-planned destination parent,
using Google's own server-side copy — authenticated as the **destination**
account, which the user has granted source access (D-01). File bytes never
pass through DriveShift (D-10). Folders are never copied this way (FR11
creates them); native Workspace files and binaries copy identically.

## User scenarios

- **Scenario 1 — PRESERVE copy:** *Given* verified destination folders, *when*
  the file phase runs, *then* each file is copied under its mapped destination
  parent with migration/source markers attached.
- **Scenario 2 — FLATTEN copy:** *Given* mode FLATTEN, *when* the file phase
  runs, *then* every file copies straight into the destination root.
- **Scenario 3 — Access revoked mid-job:** *Given* a source share is revoked
  after creation, *when* its copy is attempted, *then* that item fails with a
  clear permission result while unrelated files continue (FR14).

## 3. How it is implemented

### 3.1 Copy step (per manifest file item, claimed per FR10)

Claimable only when: entry is a non-skipped `FILE`, its expected parent is
concrete (FR8 §3.3 — root ID or a `VERIFIED` parent mapping), and the worker
slot + per-account limiter allow (§FR10/FR14). Then, as **destination**:

1. **Uncertain check first** if `remote_operation_started_at` is set and no
   `destination_entry_id` is stored: marker search (`driveshift_migration_id`
   + `driveshift_source_entry_id`) — exactly one match → validate & adopt
   (FR13 checks); none → copy; multiple → reconciliation conflict (FR14).
2. Record `remote_operation_started_at`, increment attempt (FR14), then call
   `files.copy(sourceFileId)` with resource `{name: <manifest name>,
   appProperties: markers}` and `parents: [expectedParent]` — **omitting
   `parents` when expected parent is the destination root ID** (FR7 §3.2).
   `supportsAllDrives` follows the Phase-0 spike outcome (default false for
   My-Drive items; enabled only if shared-with-destination copies require it).
   Client timeout is long (configurable, default 10 min — large server-side
   copies are slow); the FR10 heartbeat keeps the lease alive meanwhile.
3. On response, **immediately persist** `destination_entry_id` + status
   `COPIED` (CAS tx, before any verification call).

The copy uses the file's *current* Google-side content at copy time — there is
no source-content snapshot in DriveShift (FR13 edge case covers the fallout).

### 3.2 Phase completion (coordinator)

When every required file item is in a terminal copy outcome — `COPIED`,
`FAILED_PERMANENT`, `BLOCKED`, or `SKIPPED` (shortcuts) — the coordinator
transitions to `FILE_VERIFY` (FR13); `FILE_COPY` work for items whose parent
folder failed never starts (`BLOCKED`, FR11 §3.4). Copy and verification
outcomes are tracked **separately** on the item (`copy_status` vs
`verification_status`) — `COPIED` never implies `VERIFIED`.

## 4. Edge cases

| # | Case | Handling |
|---|---|---|
| E1 | Timeout/crash after Google copies but before DB commit | Uncertain protocol (§3.1 step 1): marker adoption instead of a duplicate copy (Scenario via FR14). |
| E2 | Source deleted/trashed between scan and copy | `404` → permanent item failure (`SOURCE_NOT_FOUND`), reported; siblings continue; migration partial (FR14/FR16). |
| E3 | Destination loses source access (unshare/revoke) | `403 insufficientPermissions` → permanent permission failure for affected items only (FR14); FR9 preflight having passed earlier changes nothing. |
| E4 | Destination quota exceeded mid-copy | Quota class (FR14): item fails action-required; already-copied files stay; user frees space → manual retry (FR16) resumes the rest. |
| E5 | Very large file, copy exceeds client timeout | Treated as uncertain (E1), never as failed: heartbeat + marker search on recovery; the server-side copy itself is Google-bound. |
| E6 | Name collision at destination (same name, same folder) | Legal in Drive; markers/IDs distinguish copies. No renaming, no dedupe-by-name. |
| E7 | Google-native file (Docs/Sheets/Slides) | Same `files.copy`; no byte-stream, no MD5 expectation downstream (FR13). Permissions/ACLs/comments/revisions are **not** transferred (D-08) — only content + our markers. |
| E8 | Source file mutated after scan (size/content changed) | Copy still succeeds with current content; FR13 may flag size/md5 mismatch against the FR6 snapshot (its E6) — copying itself does not fail. |

## 5. Acceptance criteria

- [ ] PRESERVE and FLATTEN fixture jobs land every file under its FR8-planned
      parent with markers present (mocked adapter + one live-spike account pair).
- [ ] Kill-after-copy-before-commit test: recovery adopts by markers; exactly
      one destination copy exists per source item.
- [ ] No copy starts before the FR11 barrier (PRESERVE) or scan completion
      (FLATTEN); blocked-subtree items never issue a copy call.
- [ ] Destination identity is provably the caller on every create/copy
      (adapter unit tests assert credential account = destination, never source).
- [ ] `COPIED` is persisted before verification; a verification failure never
      triggers an automatic re-copy without FR13/FR14 rules.

## 6. Deferred to later documents

- Verification checks → FR13. Error taxonomy/backoff/attempts → FR14.
- Adapter request-field minutiae (`supportsAllDrives` final) → spike record (`apiDesign.md` notes).

---

*FR12 written — awaiting bulk review.*

---
---

# FR13 — Verification (folders & files)

**Traces to:** B-FR11 (verify returned `id/name/mimeType/Parent` against the
destination parent from the mapping table; re-check unverified leftovers),
A FR-15.
**Depends on:** FR11 (folder verify step), FR12 (`COPIED` items).
**Needed by:** FR14 (verification failures feed retry policy), FR15 (only
`VERIFIED` items are cleanup-eligible), FR16 (verified counts/progress).

## 1. Requirement

Independently **verify** what Google reports back for every created folder and
copied file: the destination object exists, is not trashed, and matches the
manifest + FR8 plan (name, type, parent, markers, and integrity fields when
Google provides them). Copy/create success (HTTP 200) is *evidence*, never the
verdict — verification is a separate, recorded outcome (`verification_status`).

## 3. How it is implemented

### 3.1 When verification runs

- **Folders:** FR11 §3.3 (immediately after create/adopt, as the
  `FOLDER_VERIFY` step gating children and the barrier).
- **Files:** after `COPIED`, in the `FILE_VERIFY` phase (coordinator enters it
  per FR12 §3.2; already-verified items are skipped on resume). The drain loop
  claims `COPIED` + `verification_status=PENDING` items the same FR10 way.
- **Efficient path (D-10):** if the create/copy *response* already contains
  every required field and all checks pass, verify from it — no extra call.
  Otherwise (or on adoption) do one targeted `files.get` by destination ID.
  Full destination-tree scans are never used; `appProperties` search exists
  only for FR14 uncertain recovery.

### 3.2 Checks — files

`files.get` (or response) fields: `id, name, mimeType, size, md5Checksum,
parents, appProperties, trashed`. Pass requires:

- `id` == stored `destination_entry_id`; `trashed` != true.
- `name` == manifest name; `mimeType` == manifest source MIME.
- `parents` == `[expected_destination_parent_id]`, with absent `parents` ≡
  destination root ID (FR7 §3.2); recorded as `actual_destination_parent_id`.
- Markers match when returned (`driveshift_migration_id` + source entry ID).
- **Integrity when Google provides it:** if both snapshot and destination carry
  `md5Checksum` (binary files), they must be equal; else if both carry `size`,
  sizes must be equal. Google-native files typically expose neither — that is
  **not** a failure: they verify on metadata alone (method recorded, below).

### 3.3 Checks — folders

As FR11 §3.3: identity, not trashed, name, folder MIME, expected parent
(root-normalised), markers when returned. A folder is `VERIFIED` only through
this step — creates alone never open the barrier.

### 3.4 Outcomes & recording

| Outcome | `verification_status` | `verification_method` | Effect |
|---|---|---|---|
| All checks pass (incl. md5/size where available) | `VERIFIED` | `METADATA_CHECKSUM` or `METADATA` | Counts toward progress/completion; cleanup-eligible (FR15) |
| Recovered via marker search after uncertainty, then checks pass | `VERIFIED` | `RECONCILED` | As above; audit-logged (FR17) |
| Any check fails | `FAILED` (after FR14 retries for transient causes) | — | Item incomplete → migration cannot be `COMPLETED` (FR16); copy outcome preserved separately |

Eventual-consistency grace: a just-created object whose `files.get` 404s or
returns stale parents is **retryable** (FR14 short backoff), not failed — only
repeated mismatch after retries becomes `FAILED`.

### 3.5 Phase completion (coordinator)

`FILE_VERIFY` completes when every required item is `VERIFIED`,
`FAILED_PERMANENT`, `BLOCKED`, or `SKIPPED` — then `FINALIZE` (FR16 outcome
derivation; FR15 cleanup approval gate). Folder verification completion is
subsumed by the FR11 barrier.

## 4. Edge cases

| # | Case | Handling |
|---|---|---|
| E1 | Create/copy response omits fields (partial representation) | Fall through to targeted `files.get`; never verify on hope. |
| E2 | Destination object deleted/trashed externally after copy | `files.get` 404/`trashed=true` → verification retryable-then-failed (FR14); a manual retry re-copies (fresh destination ID), never resurrects the dead one. |
| E3 | Parent mismatch (object landed elsewhere — e.g. manual move by user mid-job) | Verification `FAILED` with actual parent recorded; no automatic move-back (DriveShift doesn't silently rearrange user-visible state). |
| E4 | Name/MIME mismatch (Google-side rename race, marker collision) | `FAILED` after retries; reported with expected vs actual in the item detail (FR16). |
| E5 | Multiple marker matches during adoption | Reconciliation conflict (FR11 E5/FR14): item stays unverified, surfaced for manual resolution — never picks one silently. |
| E6 | **Source mutated after scan** (size/md5 at destination ≠ FR6 snapshot, because `files.copy` copies *current* content) | Binary integrity mismatch fails verification honestly (reason `SOURCE_CHANGED_OR_COPY_MISMATCH`); retries cannot fix it (no content snapshot exists) → permanent after budget, migration partial. Metadata-only mismatches of *content* are never claimed as byte-verified. |
| E7 | Native Workspace file with no size/md5 on either side | Metadata-method verification (§3.2) — the UI/report must not claim checksum parity for native files. |
| E8 | `files.get` rate-limited (429) during verify | FR14 transient retry; verification attempts share the item attempt budget policy (FR14 §3.2). |

## 5. Acceptance criteria

- [ ] Every `VERIFIED` item provably passed name/MIME/parent/marker checks
      (and md5/size where both sides provide them) — mocked-adapter tests per
      check, including absent-parents≡root.
- [ ] `COPIED`/`CREATED` alone never count as verified in progress or outcomes.
- [ ] Adopted-after-uncertainty items verify via the same checks and record
      method `RECONCILED`.
- [ ] A tampered/wrong-parent/wrong-name destination response fails
      verification and blocks `COMPLETED` (migration ends partial, FR16).
- [ ] Native files verify by metadata with method recorded; no report claims
      byte-level verification for them.

## 6. Deferred to later documents

- `verification_method` enum/columns → `databaseDesign.md`; per-item error
  payloads → `apiDesign.md` (FR16 read shapes).
- Retry budgets/backoff for verification failures → FR14.

---

*FR13 written — awaiting bulk review.*

---
---

# FR14 — Retry, failure classification, crash recovery & resumability

**Traces to:** B Retry ("when/how to retry, how many times — 3"?; Cases 1–3:
API error→retry, success-but-crashed→check destination exists→update DB,
crashed-nothing-created→check→retry&create; `appProperties` procedure;
max-retry folder→children `BLOCKED`, file→permanent, migration
`partially_completed`), A FR-16/FR-17/FR-20.
**Depends on:** FR10 (leases/scheduler), FR11–FR13 (operation outcomes).
**Needed by:** FR15 (cleanup retry), FR16 (manual retry endpoint semantics).

## 1. Requirement

Transient Google failures retry automatically with bounded backoff; permanent
failures fail precisely (item/subtree, never the whole job by default);
crashes at *any* point resume without duplicating destination objects.
The browser closing is irrelevant (FR10); the worker dying is routine.

## 2. Decisions (resolving B vs A where they differed)

| Question (B) | Decision |
|---|---|
| How many retries? (B: 3 / A: 5) | **`max_attempts = 5`, configurable per operation type** (scan tasks, folder creates, copies, verifications share the mechanism; value stored per unit, default 5). |
| When to retry? | Only for classes marked *retryable* in §3.1 — never blind-retry permission/not-found/invalid-request failures. |
| How (uncertain outcomes)? | B Cases 2–3 unified into the §3.3 protocol: **search by markers before any repeat create/copy**; adopt exactly-one, retry-create on none, stop-and-report on multiple. |

## 3. How it is implemented

### 3.1 Failure classification (adapter-normalised, applied everywhere)

| Class | Google signals | Handling |
|---|---|---|
| `TRANSIENT_SERVER` / network reset / DNS | 500/502/503/504, connection errors | Retryable (backoff §3.2) |
| `RATE_LIMIT` | 429; 403 with reason `userRateLimitExceeded`/`rateLimitExceeded` | Retryable, honoring `Retry-After` |
| `AUTH_EXPIRED` | 401 | Refresh token once (FR2), retry the call **without consuming an attempt**; if refresh fails → account `REAUTH_REQUIRED`, units park `RETRY_WAIT` (no hot loop) |
| `PERMISSION_DENIED` | 403 `insufficientPermissions`/`doesNotHavePrivilege`/sharing revoked | **Permanent** for that item/subtree; reported with the likely fix (share/scope) |
| `QUOTA_EXCEEDED` | 403 `storageQuotaExceeded` (destination) | Action-required: item `FAILED_PERMANENT` (quota class) — *not* auto-retried into a wall; manual retry after freeing space (FR16) is the path |
| `NOT_FOUND` | 404 (source gone / destination parent gone) | Permanent for that unit (subtree effects per FR11) |
| `INVALID_REQUEST` | 400 (bad parent/metadata) | Permanent until the *plan/request* is corrected — effectively a bug/quarantine class, surfaced loudly |
| `NETWORK_UNCERTAIN` | Timeout/crash after request sent, lease expired mid-call | §3.3 protocol — never classified as plain failure |
| `RECONCILIATION_CONFLICT` | >1 marker match (§3.3) | Permanent, manual resolution only |

Classification keys off HTTP status **and** Google error `reason` where present
(403 rate-limit vs permission is the load-bearing distinction).

### 3.2 Retry scheduling (no worker sleeping)

Per failed attempt: `attempt_count++`, `last_error_code/message`, and if
retryable and attempts remain → status `RETRY_WAIT`,
`next_retry_at = now + delay` where
`delay = min(1s × 2^(attempt−1), 120s) + jitter`, raised to any
`Retry-After` hint. The worker **never sleeps holding a slot** — it acks and
the FR10 recovery scheduler re-wakes the migration when due. Attempts
exhausted → `FAILED_PERMANENT` (+ subtree `BLOCKED` for folders, §3.4).
`attempt_count` increments per *external operation attempt* (create/copy/get/
list page), not per internal auth refresh (§3.1 `AUTH_EXPIRED`).

### 3.3 Uncertain-outcome protocol (B Cases 2–3, generalised)

Applies whenever a create/copy may have landed remotely but no destination ID
is stored (`remote_operation_started_at` set, worker crashed/timed out, or
lease expired mid-call — FR10):

1. **Search first** (destination account, our app identity) by
   `driveshift_migration_id` + source marker. For very recent uncertainties
   a first search may miss an eventually-consistent object — schedule one
   `RETRY_WAIT` re-search (~30 s) before concluding "none".
2. **Exactly one match** → run FR13 checks against it; pass → adopt its ID,
   mark verified path; fail checks → treat as that item's verification failure.
3. **None** → safe to issue the create/copy again (next attempt).
4. **Multiple** → `RECONCILIATION_CONFLICT`: stop, report every candidate ID;
   a human/manual retry (FR16) decides — the system never guesses and never
   creates a third copy.

### 3.4 Consequences & resumability

- **Folder permanent failure:** mapping + its manifest folder item →
  `FAILED_PERMANENT`; all dependent descendant folders/files → `BLOCKED`
  (recorded reason `BLOCKED_BY_PARENT_FAILURE`); independent branches continue.
  Manual retry of the folder (FR16) re-runs it; on verification, blocked
  descendants auto-unblock (statuses reset to claimable by the coordinator).
- **File permanent failure:** item only; everything else continues.
- **Scan task failure:** FR6 `INCOMPLETE` semantics (job cannot proceed on a
  partial inventory; retry resumes from the last committed page checkpoint —
  token-invalid restart-from-page-1 is the one classified retry that resets a
  *checkpoint*, never counts).
- **Crash recovery:** FR10 leases expire → units return claimable; units with
  `remote_operation_started_at` set and no destination ID enter §3.3 *before*
  any repeat call; `COPIED`/`VERIFIED` units are skipped forever.
- **Account-level auth death** (`REAUTH_REQUIRED`): claiming pauses for units
  needing that account (they stay pending, not failed); reconnect (FR2)
  re-wakes via the FR10 scheduler's stalled-work scan.
- **Manual retry (endpoint in FR16):** resets *selected* units (or all
  retryable/failed units of a migration) — uncertain units always go through
  §3.3 first; folder retries run parent-first and only then unblock children;
  nothing is reset indiscriminately.

### 3.5 Final outcomes (feeds FR16)

`COMPLETED` = all required items verified. `PARTIALLY_COMPLETED` = processing
finished (no claimable work remains) with ≥1 required item
failed/blocked/unverified. `FAILED` = job-level catastrophe (e.g. scan never
completable, account unusable from the start). `AWAITING_APPROVAL` /
`ACTION_REQUIRED` / `PAUSED` are non-terminal states along the way (FR15/FR16).
A job with unresolved required items is **never** labelled `COMPLETED`.

## 4. Edge cases

| # | Case | Handling |
|---|---|---|
| E1 | Crash between Google success and DB commit (B Case 2) | §3.3 adoption — destination exists once, DB catches up. |
| E2 | Crash before the Google call is even sent (B Case 3) | No remote marker → §3.3 search returns none → clean retry. |
| E3 | Lease expires during a slow-but-healthy copy | Heartbeat (FR10) normally prevents this; if another worker claims, CAS + marker search prevent duplicates (§3.3). Slow ≠ failed, ever. |
| E4 | 403 that is actually rate-limiting | Reason-based classification (§3.1) retries it; misclassifying as permanent would fail healthy jobs — reason parsing is unit-tested with fixtures. |
| E5 | `Retry-After` larger than backoff (or HTTP-date form) | Delay = max(backoff+jitter, hint); absurd hints capped at a config ceiling (default 10 min) with the cap logged. |
| E6 | Refresh rotates while another worker refreshes same account | FR2 single-flight + CAS token store; a losing refresh re-reads the stored token instead of overwriting. |
| E7 | Manual retry clicked while background retries are pending | Idempotent reset under the migration lock; already-claimable units simply become claimable — no double-claim (FR10 protocol). |
| E8 | Folder manually retried but parent still failed | Validation refuses (parent must verify first, FR11) — retry requests are dependency-checked, not blindly honoured. |
| E9 | Destination quota freed mid-job | `QUOTA_EXCEEDED` items stay failed until manual retry (FR16) — deliberate: auto-retrying into a full quota burns attempts pointlessly. |

## 5. Acceptance criteria

- [ ] Fault-injection tests (mocked adapter): each §3.1 class yields the table's
      handling — esp. 403-reason split (rate-limit retries, permission doesn't).
- [ ] Crash-at-every-point matrix (before call / mid-call / post-success
      pre-commit / post-commit pre-ack) resumes with **zero** duplicate
      destination folders/files and zero lost units.
- [ ] Uncertain protocol: exactly-one adopts, none re-creates (after re-search),
      multiple stops as conflict with all candidate IDs reported.
- [ ] Backoff never sleeps a worker slot; `RETRY_WAIT` units execute only after
      `next_retry_at` (scheduler-driven), attempts cap at 5 (configurable).
- [ ] Folder permanent failure blocks exactly its subtree; manual retry path
      unblocks children only after the parent verifies; partial outcomes are
      never reported `COMPLETED`.

## 6. Deferred to later documents

- Manual-retry/pause/cancel endpoint shapes → FR16 + `apiDesign.md`; attempt/
  lease/`next_retry_at` columns & indexes → `databaseDesign.md`.
- Circuit-breakers / adaptive concurrency / multi-worker fairness → future scale-out.

---

*FR14 written — awaiting bulk review.*

---
---

# FR15 — Source cleanup (approval-gated trash)

**Traces to:** B-FR12 (cleanup over `selection_type = SELECTED` items;
false/true/verified per item), B feature 1 ("with user consent delete the
source file"), A FR-23.
**Depends on:** FR13 (`VERIFIED` + destination IDs), FR2 (source credential —
see scope note §3.3).
**Runs:** after FR13 completion, via the `SOURCE_CLEANUP` phase (FR10).

## 1. Requirement

Optionally **trash** (never permanently delete) source items *after* their
destination copies are verified — only with explicit, recorded user approval,
only for eligible items, and never automatically. Default is `KEEP_SOURCE`:
if the user does nothing, nothing is ever removed from the source.

## User scenarios

- **Scenario 1 — Keep (default):** *Given* a completed migration, *when* the
  user closes the result page without acting, *then* source items remain
  untouched indefinitely.
- **Scenario 2 — Trash selected roots:** *Given* verified copies, *when* the
  user approves "trash source" for the migration, *then* the selected source
  files/folders are trashed (recoverable from Drive trash), bottom-up, and each
  item's cleanup state is reported.
- **Scenario 3 — Ineligible item:** *Given* a selected file owned by someone
  else, *when* cleanup runs, *then* that file is kept and reported
  `NOT_OWNED` — cleanup never trashes other people's content.

## 3. How it is implemented

### 3.1 Approval gate (before any trash call)

On reaching the end of verification the migration enters `AWAITING_APPROVAL`
(FR16 derives this state) with cleanup intent from creation (`KEEP_SOURCE`
default). The approval action (endpoint in `apiDesign.md`, semantics here):

1. Validates the caller owns the migration and the migration is in a
   cleanup-eligible state (`COMPLETED`, or `PARTIALLY_COMPLETED` — partial
   jobs may still clean up their *verified* subset, explicitly scoped).
2. Records **one immutable approval** per migration: actor (`user_id`),
   action (`KEEP_SOURCE`/`TRASH_SOURCE`), timestamp, and the **item-ID scope
   snapshot** (eligible IDs computed at approval time, §3.2 — later manifest
   changes cannot widen it). `KEEP_SOURCE` is terminal for cleanup purposes.
3. `TRASH_SOURCE` transitions the migration to `SOURCE_CLEANUP` and wakes the
   worker (FR10 outbox). No approval ⇒ no cleanup, ever — including on
   retries/resumes of the migration itself.

### 3.2 Eligibility (per item, re-validated immediately before execution)

An item is trash-eligible **iff all** hold — checked live at cleanup time,
not trusted from scan-time metadata:

- It is within an approved **selected root's** scope (the root itself, or a
  descendant of a selected folder). **Structural ancestor folders** of
  eligible items are also in scope as *shells* (added 2026-12-29): they may
  be trashed only after the live emptiness check in §3.3 proves no
  unmigrated siblings remain — a shell holding other content is kept;
- `verification_status = VERIFIED` with a `destination_entry_id` (FR13);
- Live source check (`files.get` as source): not already trashed, **`ownedByMe`**
  (or `capabilities.canTrash`/`canDelete` permits), and still the same item ID.

Cleanup operates on the approved scope *bottom-up* (deepest files/folders
first, selected roots last) — see §3.3 folder rule. Per-item tri-state is
recorded on the manifest row (`cleanup_status`): the B-FR12 false/true/verified
idea made precise as `NOT_STARTED → PENDING → COMPLETED | FAILED | SKIPPED`
(with `SKIPPED` + reason: `NOT_OWNED`, `NOT_VERIFIED`, `STRUCTURAL`, …).

### 3.3 Execution

For each eligible item, deepest-first, as the **source** account:
`files.update(trashing: trashed=true)` (trash, not delete — Drive retains it
in the source trash, restorable by the user in Drive UI). Then confirm via the
update response/`files.get` (`trashed=true`) before marking `COMPLETED`.
**Folder rule:** a folder (selected or structural shell) is trashed only
when every non-skipped descendant in scope has been cleaned or was already
ineligible-owned-by-others *and* is reported as remaining — if any
descendant remains unverified or not-cleaned, the folder itself is
`SKIPPED` (`FOLDER_NOT_EMPTY_AFTER_CLEANUP`) rather than cascading a trash
over content DriveShift didn't verify. **Live emptiness check (added
2026-12-29):** immediately before trashing any folder, the worker lists its
children in Drive (`trashed = false`): any remaining child — including
files never selected for migration — keeps the folder (`SKIPPED` /
`FOLDER_NOT_EMPTY_AFTER_CLEANUP`); a genuinely empty folder is trashed.
Structural folders outside the approval scope are recorded
`SKIPPED`/`STRUCTURAL` once scope work finishes. Failures
(per-item FR14 classification) mark that item `FAILED` and continue with
independents; the migration's final outcome stays as FR16 derived it, with
cleanup results reported alongside.

### 3.4 Scope requirement (source write access)

Trashing needs a write-capable source token. Connections now request the
full `drive` scope (FR2 amendment), so this normally passes; the gate
remains for legacy narrowed grants (e.g. a `drive.readonly`-only connection
made before the scope change). So before execution the worker checks the
source account's **granted** scopes: lacking trash capability ⇒ cleanup parks
in `ACTION_REQUIRED` ("reconnect source account with write access to enable
cleanup") with **zero** trash calls made; the user either upgrades scopes
(FR2 reconnect — note the *effective-token* consequence in FR2 §3.2) or leaves
sources kept. Approval intent is preserved either way.

## 4. Edge cases

| # | Case | Handling |
|---|---|---|
| E1 | User never approves / approves KEEP | No source mutation of any kind; migration remains readable in history (FR16). |
| E2 | Item deleted from source between verification and cleanup | Live check sees 404/already-trashed → `SKIPPED (ALREADY_GONE)`, counted as done-enough, not a failure. |
| E3 | Partial migration (some items failed) | Only the verified subset within approved scope is eligible; failed/blocked items are kept and reported — cleanup never expands to "clean everything". |
| E4 | Selected folder contains a file owned by someone else | That file: `SKIPPED (NOT_OWNED)` and remains; per §3.3 the folder root is also kept if it still contains it (`FOLDER_NOT_EMPTY_AFTER_CLEANUP`) — user can finish manually in Drive. |
| E5 | Approval recorded, then user disconnects source account | Execution parks `ACTION_REQUIRED` (FR2/FR14 auth-death semantics); nothing trashed until reconnect + resume. |
| E6 | Double approval / approval after cleanup started | One immutable approval per migration: second POST is a conflict/no-op returning the recorded decision; execution scope never changes mid-run. |
| E7 | Trash call succeeds remotely but response lost | FR14 uncertain pattern: re-`get` by ID (trash is idempotent — already-trashed reads as success), never blind-repeat into a different op. |
| E8 | Structural ancestor of a loose file | Never eligible (§3.2) even though its migrated descendant is cleaned — unselected siblings in that folder stay untouched by construction. |

## 5. Acceptance criteria

- [ ] Without an explicit recorded `TRASH_SOURCE` approval, zero source
      mutations occur under any retry/resume path (test: full job + restarts).
- [ ] Approved cleanup trashes exactly the eligible set (§3.2), bottom-up,
      each confirmed `trashed=true`, per-item states visible in FR16 reports.
- [ ] Not-owned, unverified, structural, and non-empty-folder cases are kept
      and reported with the §3.2/§3.3 reasons — never trashed.
- [ ] Sources connected read-only park cleanup in `ACTION_REQUIRED` with zero
      trash calls until a scope upgrade; upgrade then completes the *same*
      approved scope.
- [ ] Nothing is permanently deleted anywhere in this flow (trash-only; no
      `files.delete` call exists in the cleanup code path).

## 6. Deferred to later documents

- Approval/outbox-cleanup columns, scope snapshot format → `databaseDesign.md`;
  approval endpoint payload/errors → `apiDesign.md` (FR16 surface).
- Permanent-delete option, auto-revoke of shares after cleanup → future (out of MVP by design).

---

*FR15 written — awaiting bulk review.*

---
---

# FR16 — Progress, history, controls (pause/resume/cancel/retry) & audit read

**Traces to:** B-FR14 (progress tracking), B-FR15 (history), B features 4–5
(resume after interruption; cancel keeps destination uploads & source intact),
A FR-21/FR-22 + read endpoints (A §6.5/§6.6).
**Depends on:** FR9–FR15 (all state writers). **Consumes:** FR17 audit writes.

## 1. Requirement

Everything the user needs to *see and steer* a migration: its durable progress
(derived from PostgreSQL counts, never worker memory), history, per-item
results with safe error detail, audit timeline, and the cooperative controls
pause / resume / cancel / manual-retry / cleanup-approval (FR15 writes the
approval; the endpoint mechanics live here).

## User scenarios

- **Scenario 1 — Progress:** *Given* a running job, *when* the user opens its
  detail page, *then* phase, verified/total counts, failures, and warnings
  refresh every few seconds without a page reload.
- **Scenario 2 — Cancel:** *Given* a running job, *when* the user cancels,
  *then* no new items are claimed; what already reached the destination stays,
  the source is untouched, and the job ends `CANCELLED` once in-flight work
  settles (B feature 5).
- **Scenario 3 — Fix and retry:** *Given* a partial job whose folder failed on
  permissions, *when* the user fixes sharing and retries that item, *then*
  only the failed subtree re-runs (parent-first) — verified items are untouched.

## 3. How it is implemented

### 3.1 Read model (all ownership-scoped; shapes in `apiDesign.md`)

| Surface | Behaviour |
|---|---|
| `GET /api/v1/migrations` | Caller's history, newest first; filter by status + date range; paginated. Terminal and active jobs alike. |
| `GET /api/v1/migrations/{id}` | Summary: status/phase/scan status, mode, accounts (IDs + emails), **progress block** (§3.2), warnings (FR9 §3.3), timestamps, cleanup state. Another user's ID → `404`. |
| `GET /api/v1/migrations/{id}/items` | Paginated manifest items: source name/path hints, type, copy/verification/cleanup statuses, attempts, destination ID, safe error `{code, message}` (provider detail normalised — never raw Google payloads/tokens). Filters: type, status, text search. |
| `GET /api/v1/migrations/{id}/audit` | Paginated audit timeline (§3.4/FR17). |

Endpoints are pure reads of PostgreSQL (no Google calls): they work during
Google outages and after worker death, showing the last durable truth.

### 3.2 Progress derivation

Counts are computed from manifest rows (`COUNT/SUM` grouped by statuses) at
read time — workers maintain denormalised counters transactionally (FR6) for
cheap summaries, but reads never *trust* a counter over the rows.

- **During scan:** percent is not shown as a misleading single number — the UI
  shows "discovering… N items found" from live counts (denominator unknown).
- **After scan:** `percent = verified_required / total_required_required` where
  required = non-`SKIPPED` folder+file items, broken out as
  files-verified/files-total and folders-verified/folders-total, plus
  failed/blocked/pending counts. Denominator changes once (scan completion)
  and is then fixed — the response marks `scanComplete` so the UI can explain.
- Frontend polls the detail endpoint every **3–5 s** only while the job is
  non-terminal and the tab is visible; polling aborts stale responses
  (FR4 concurrency discipline), stops at terminal states. SSE is deferred.

### 3.3 Controls (all POST, session+ownership, state-validated)

Mechanism for every control: one transaction locks the migration row,
validates the transition, writes flags/audit (FR17), inserts an outbox wakeup;
the FR10 worker observes flags **before each claim**.

- **Pause** (`POST …/pause`, non-terminal only): sets `PAUSED`+`paused_at`.
  Workers stop claiming new units; in-flight calls finish and persist (or go
  through FR14 uncertain handling), then the job idles. Resume later continues
  exactly from durable state.
- **Resume** (`POST …/resume`, from `PAUSED`/`ACTION_REQUIRED`): clears the
  pause/blocker state back to a claimable status (`QUEUED`→worker picks current
  phase) and publishes a wakeup. Blocked-by-auth resumes only succeed once FR2
  status is `ACTIVE` again. **Seed-failure case (added 2026-12-29):** if the
  scan failed during seeding (`SCAN`/`INCOMPLETE` with zero scan tasks),
  resume resets `scan_status` to `PENDING` and status to `QUEUED` so seeding
  actually re-runs — resuming into `SCANNING` wedged the job forever because
  seeding only claims `QUEUED`+`PENDING`. (`INCOMPLETE` *with* tasks is
  recovered via Retry, not re-seeding.)
- **Cancel** (`POST …/cancel`, non-terminal only): sets `cancel_requested_at`.
  Workers stop claiming; an in-flight Google call is allowed to settle and its
  outcome persisted/reconciled (FR14 — cancel never manufactures an uncertain
  unit); the coordinator then finalises `CANCELLED` (phase `DONE`) once no
  leases are live. **Already-copied destination items stay** (no auto-delete),
  **source is untouched**, cleanup never runs. Completed jobs → conflict error.
- **Manual retry** (`POST …/retry`): body selects item IDs or "all retryable"
  (FR14 §3.4 semantics): uncertain units reconcile first, failed folders run
  parent-first, blocked descendants unblock only on parent verification, and
  the server re-checks each unit's current status/dependencies before resetting
  it — retry is never a blanket reset. (FR15 cleanup retries reuse the same
  endpoint pattern scoped to cleanup-failed items after approval.)
- **Cleanup approval:** `POST …/approval` — semantics in FR15 §3.1; this FR
  owns its place among the controls (same lock/validate/audit/wakeup pattern).

Invalid transitions (pause a completed job, resume a running one, retry a
verified item) → conflict responses with the current state named (`apiDesign.md`).

### 3.4 Audit read side

`GET …/audit` returns the append-only event stream written by FR17
(`migration.created`, scan/folder/file events summarised per unit, retries,
permanent failures, pause/resume/cancel, manual retries, approvals, cleanup
actions) — actor (`user`/`system`), timestamps, safe details (IDs, counts,
error codes; never tokens/content). Retention/purge is FR17's concern; reads
here are paginated newest-first with an action filter.

## 4. Edge cases

| # | Case | Handling |
|---|---|---|
| E1 | Poll response arrives out of order (slow network) | Frontend sequence-guards (FR4 discipline): only the newest poll renders; terminal state stops polling permanently. |
| E2 | Pause clicked while a copy is mid-flight | The call settles and persists (or reconciles via FR14), *then* the job idles — no half-claimed limbo. |
| E3 | Cancel clicked while leases are live on other workers | Coordinator waits for lease expiry/reconciliation before `CANCELLED`; meanwhile status reads `cancel requested` (derived from `cancel_requested_at`) so the UI is honest. |
| E4 | Resume a job whose account was disconnected meanwhile | Rejected with reconnect guidance (FR2); job stays parked, nothing is claimed against a dead credential. |
| E5 | Manual retry of a `BLOCKED` child whose parent is still failed | Refused with the parent named (§3.3); retrying the parent is the offered path. |
| E6 | Progress read during FR6 scan (denominator unknown) | Scan-phase presentation (§3.2) — never a percentage over a partial total. |
| E7 | Item error messages containing provider internals | Normalised `{code, message}` only (FR14 classes + plain-language fix hint); raw Google error bodies never reach the client. |
| E8 | Control POSTs racing each other (pause+cancel double-click) | Row-lock serialisation: first valid transition wins, later ones get conflict responses naming current state — idempotent double-clicks of the *same* control are safe no-ops. |

## 5. Acceptance criteria

- [ ] Detail/history/item/audit reads are accurate after worker death, browser
      closure, and Google outages (DB-only); cross-user IDs → `404`.
- [ ] Progress numbers always equal manifest-row truth (chaos test: kill worker,
      counters == row counts); no percent shown before scan completes.
- [ ] Pause→resume and cancel behave per §3.3 incl. in-flight settle; cancel
      leaves destination as-is and source untouched; completed jobs refuse controls.
- [ ] Manual retry re-runs exactly the selected eligible units (parent-first,
      dependency-checked); verified items are never reset by retry.
- [ ] Polling stops at terminal states and never renders stale responses.

## 6. Deferred to later documents

- Wire shapes, filter params, error codes → `apiDesign.md`.
- Outcome derivation details (status from counts) → coordinator rules in FR14 §3.5/FR15; columns → `databaseDesign.md`.
- SSE/live push, progress webhooks → future.

---

*FR16 written — awaiting bulk review.*

---
---

# FR17 — Audit, observability, security & operations

**Traces to:** A FR-24 (audit/observability), A §9 (security), A §11
(deployment/operations), B (implicit: tokens in PostgreSQL must be encrypted;
retry/verification history must be inspectable).
**Cross-cutting:** applies to FR1–FR16; this FR is the consolidating contract
(indexed here so nothing is "someone else's problem").

## 1. Requirement

Every meaningful action is **auditable**, every subsystem is **observable**,
secrets are **protected**, and the system is **operable** (deployable, healthy,
recoverable) — with the MVP footprint kept lean per D-10 (no extra infra
beyond PostgreSQL + RabbitMQ).

## 3. How it is implemented

### 3.1 Audit log (append-only)

One `audit_logs` writer used by API + worker (columns in `databaseDesign.md`;
read surface FR16 §3.4). Events: sign-in/sign-out (FR1), account
connect/reconnect/validate/disconnect + auth failures (FR2), migration
created, scan completed/incomplete, folder/file verified milestones (batched
where per-item would explode volume — *summaries* with counts, plus per-item
rows only for failures/retries), permanent failures, manual retries,
pause/resume/cancel, cleanup approval + per-item cleanup outcomes, and
idempotency conflicts. Each row: actor (`user:<id>` / `system:<component>`),
action, migration/item/account IDs where relevant, `request_id`, safe `details`
JSON (counts, error codes, statuses). **Never** logged: access/refresh tokens,
auth codes, OAuth `state`/cursor secrets, file contents/preview bytes, raw
provider error bodies. Rows are insert-only (no update/delete paths in app code).

### 3.2 Structured logging

Single-line JSON logs (Go `log/slog`) from API and worker with correlation
fields on every line where applicable: `request_id`, `user_id` (hashed in
error paths if needed), `migration_id`, `item_id`, `account_id` (UUID, never
email in metrics labels — logs may carry email only in auth events at debug),
`operation`, `attempt`, `provider_status`, `error_code` (FR14 class).
Redaction helper strips `Authorization`, token/code/state params, and signed
cursor values from any URL/error string before logging. Levels: `ERROR` =
job/item permanent failures, auth deaths, DLQ arrivals; `WARN` = retries,
lease expiries, conflicts; `INFO` = lifecycle transitions; `DEBUG` = adapter
call timing (off in production by default).

### 3.3 Metrics (Prometheus, bounded cardinality)

Exposed at `GET /metrics` on the API (network/token-protected in production)
and the worker health listener (FR10 §3.5). Labels only from small enums —
**never** user/migration/item IDs, file names, or emails:

| Metric | Why |
|---|---|
| `driveshift_migration_jobs_inflight{phase,status}` / terminal counters by outcome | Derive health + FR16 outcomes |
| `driveshift_outbox_pending` | Publisher/broker stalls (FR10 E2) |
| `driveshift_queue_depth` (sampled) / DLQ arrivals | RabbitMQ pressure, poison (FR10 E6) |
| `driveshift_drive_api_requests_total{operation,status,reason}` + duration histogram | Google quota/latency truth (FR14 classes) |
| `driveshift_item_attempts_total{operation,error_code}`, `…_permanent_failures_total`, `…_retries_total` | Failure patterns per FR14 |
| `driveshift_lease_expired_total`, `driveshift_uncertain_reconciled_total{outcome}` | Crash/recovery behaviour (FR10/FR14) |
| `driveshift_worker_up`, process/go runtime defaults | Liveness of the long-running binary |

Alertable thresholds (runbook §3.6): outbox pending age, DLQ growth, lease-expiry
spike, drive 429/5xx rate, `REAUTH_REQUIRED` account count.

### 3.4 Security controls (consolidated checklist)

- **Transport:** HTTPS everywhere (dev loopback exception per FR1 E13);
  HSTS at the deployment edge in production; strict CORS to the known frontend
  origin(s) only.
- **Secrets:** OAuth client secret, `TOKEN_ENCRYPTION_KEY`, session/cursor keys,
  DB/RabbitMQ credentials come from env/secret manager — never in code, images,
  or the frontend bundle (FR1 §3.4, FR2 §3.1). Token encryption at rest is
  AES-256-GCM + AAD (FR2); key rotation = re-encrypt job (future procedure,
  schema carries versions — `databaseDesign.md`).
- **Authorisation:** every endpoint session-scoped (FR1); every handler query
  ownership-filtered; cross-user IDs → `404` (FR16). OAuth `state`+PKCE on all
  Google flows (FR1/FR2); callbacks validate single-use state (FR2 connect also
  binds user/session).
- **CSRF:** Origin validation on state-changing requests + cookie flags
  (FR1 §3.2 rule 10) — SameSite is a backstop, never the whole defence.
- **Rate limiting:** per-IP/user limits on auth-adjacent and abuse-prone
  endpoints — sign-in start, account connect, preview, search, migration
  create, manual retry (values in `apiDesign.md`). Google-side limiting is
  FR14's job; this is *our* abuse surface.
- **Preview/SSRF:** upstream is only the fixed Google Drive API host;
  `webViewLink` values are returned as data, never fetched server-side;
  preview caps/Range rules (FR4 §3.6) bound bandwidth/memory.
- **Data minimisation:** logs/metrics carry no file contents or tokens (§3.1/3.3);
  DB stores IDs + selective metadata only (D-10).

### 3.5 Deployment & configuration (MVP)

| Piece | MVP choice |
|---|---|
| Local dev | `docker compose`: PostgreSQL + RabbitMQ (+ Mailpit-like nothing — no mail in MVP); Go API/worker and Next.js run on host for hot reload (bind env `DATABASE_URL`/`RABBITMQ_URL` to compose ports) |
| Frontend | Next.js (Vercel or any static/SSR host later); requires **no** secrets |
| Go API | Stateless HTTP process; multiple replicas safe (FR10 E9) |
| Go worker | Long-running consumer + scheduler process; **never** serverless/Vercel functions (FR10) |
| PostgreSQL | Managed in production with automated backups/PITR; local volume is disposable dev state |
| RabbitMQ | Managed or containerised; durable queues/messages, publisher confirms (FR10) |

Config is env-only (full key list in `apiDesign.md`/ops runbook): app env +
bind addresses, public/frontend base URLs, `DATABASE_URL`, `RABBITMQ_URL` +
queue names, Google client ID/secret + redirect URIs + scope sets (FR2 §3.2
spike outcome), `TOKEN_ENCRYPTION_KEY`, `SESSION_SECRET`/cursor key, worker
concurrency + per-account limiter, lease/heartbeat durations, retry base/max/
attempts, preview caps, poll/recovery intervals, log level, retention days.
Health: API `/health/live` (process) vs `/health/ready` (DB reachable);
worker equivalents per FR10 §3.5 — liveness must not fail on Google/RabbitMQ
outages that readiness would already report.

### 3.6 Retention, backup & runbook triggers

- **Retention:** terminal migrations' manifest/outbox rows and audit details
  are purgeable by a config-driven sweeper (`RETENTION_DAYS`, **default off in
  local MVP**; production recommended 90 days) — purge deletes *our* records,
  never Drive/Gdrive objects, and never rows for non-terminal jobs, approvals
  under dispute, or accounts still connected. Disconnected accounts' rows
  follow FR2 soft-disconnect (kept for history FKs until retention purge).
- **Backups:** PostgreSQL PITR is the recovery story (it is the source of
  truth — FR10); RabbitMQ needs no backup (durable + outbox + DB re-wake).
  Restore drills = restore DB, start API+worker, confirm stalled jobs resume.
- **Runbook triggers:** outbox pending age > 5 min (broker/publisher), DLQ
  arrivals > 0 (inspect poison, FR10 E6), lease-expiry spike (worker health),
  Drive 429 rate (concurrency config), mass `REAUTH_REQUIRED` (Testing-mode
  7-day expiry, D-06 — expected weekly in dev; user-comms, not an outage).

## 4. Edge cases

| # | Case | Handling |
|---|---|---|
| E1 | Log line would contain a token (provider error echoing headers/URL) | Redaction helper (§3.2) is applied at the adapter boundary; acceptance grep tests feed poisoned errors through log capture. |
| E2 | Metrics cardinality explosion (per-file labels) | Label allowlist (§3.3) enforced in code review + metric definitions; names/IDs/emails are structurally unlabelable. |
| E3 | RabbitMQ/Postgres down at boot | Readiness fails, liveness stays up; processes retry with backoff (FR10 E2) rather than crash-looping the orchestrator. |
| E4 | Clock skew on token/JWT expiry checks | Small leeway (FR1 E12); all durable scheduling uses DB-server time (FR10 E8). |
| E5 | Retention sweeper races a manual retry on an old job | Sweeper only purges *terminal, past-retention* rows under the migration lock; manual retry takes the same lock (FR16) — one of them wins, the other sees a clean conflict. |
| E6 | `/metrics` exposed publicly | Bind protection is deployment config (network policy or bearer env); documented as required-in-production in the runbook, not optional. |
| E7 | Encryption-key rotation mid-flight | Versioned keys (§3.4): decrypt tries the row's version, new writes use current; rotation job re-encrypts (FR2 future procedure) — leases/retries unaffected. |

## 5. Acceptance criteria

- [ ] A full lifecycle (sign-in → connect → migrate → partial failure → retry →
      approve cleanup) produces a complete, token-free audit trail retrievable
      via FR16; poisoned-secret grep tests pass on logs.
- [ ] Dashboards/alerts can be built from §3.3 metrics alone (outbox age, DLQ,
      lease expiries, Drive error rates) with no per-user/per-file series.
- [ ] `docker compose up` brings Postgres+RabbitMQ; API+worker boot against
      them, pass live/ready checks, and a stock job completes end-to-end locally.
- [ ] Killing Postgres/RabbitMQ/Google-simulated outages degrade per FR10/FR14
      (no data loss, no crash-loops, readiness reflects reality).
- [ ] No secret appears in frontend bundles, images, logs, metrics, or audit
      details (release checklist grep); retention-off default confirmed locally.

## 6. Deferred to later documents

- Audit/metrics/config *schemas and key lists* → `databaseDesign.md` / `apiDesign.md` + ops runbook.
- OpenTelemetry tracing, alertmanager rules, multi-region — future scale-out (FR10 §6).
- KMS-backed keys, audit archival to object storage — future hardening.

---

*FR17 written — awaiting bulk review. All 17 FRs now drafted (FR1–FR10 finalized, FR11–FR17 awaiting review). Next after review: complete end-to-end flow, then `databaseDesign.md` and `apiDesign.md`.*

---

## Appendix A — Post-implementation amendments (2026-12-29)

All 17 FRs are implemented. The following amendments record where live
verification against real Google accounts (and the first real end-to-end
runs) changed details from the FR texts above. Inline sections have been
updated at the points of decision; this appendix is the single index.

1. **Connect scopes: full `drive` for both intents (D-06, FR2 §3.2, FR3 §3.4).**
   The spike-gated split (`drive.readonly` source / candidate `drive.file`
   destination) is superseded. Verified live: `about.get` silently omits
   `storageQuota` for readonly/file-only tokens. Config:
   `GOOGLE_SOURCE_SCOPES`/`GOOGLE_DESTINATION_SCOPES` both default to
   `openid,profile,email,https://www.googleapis.com/auth/drive`. Existing
   accounts gain the scope on their next Connect consent (union in place).
2. **Root folder resolution via `files.get("root")` (D-04, FR6 §3.2, FR7
   §3.2/§3.3, FR9 §3.1).** Drive v3 `about.get` rejects the `rootFolderId`
   field selection (400 `invalidParameter`, full-scope tokens included).
   `Client.RootFolderID` resolves via the file resource; `About()` requests
   only accepted selections (`user`, whole-object `storageQuota`).
3. **Storage field names are v3 (`limit`/`usage`/`usageInDrive`/
   `usageInTrash`) (FR3 §3.2).** The v2 `quota*` names never appear in v3
   responses; the adapter struct now tags the v3 names.
4. **Claim-query CTE discipline (FR10 processors).** Claim CTEs must select
   `migration_id` and join the outer UPDATE on `claimed.migration_id` —
   referencing the UPDATE target alias inside the FROM join is a Postgres
   error (42P01). Found live in folder/file/verify/cleanup processors (the
   scanner had the same bug class, fixed earlier).
5. **Outbox `updated_at` (FR9/FR10, `database.md`).** Migration
   `002_outbox_updated_at.sql` adds the column the publisher's
   claim/stale-recovery SQL stamps.
6. **Audit row ID is a UUID string (FR16).** `audit_logs.id` is `UUID`;
   the API's audit-row DTO carries it as a string (was `int64`, which made
   every audit read fail at scan time → 502).
7. **Migration list summary enriched (FR16, `apiDesign.md`).**
   `GET /migrations` items now include `sourceAccountId`,
   `destinationAccountId`, `sourceEmail`, `destinationEmail`, `totalFiles`,
   `totalFolders` (row-derived, like the other counts); account objects
   include `createdAt`.
8. **Resume re-seeds after seed failure (FR16 §3.3).** Resume on a
   `SCAN`/`INCOMPLETE` migration with zero scan tasks resets
   `scan_status='PENDING'`, status `QUEUED` (previously wedged in
   `SCANNING` forever).
9. **Opt-in auto-share (FR9 §3.1 step 4, new option
   `autoShareWithDestination`).** When enabled, creation grants the
   destination `reader` access to owned roots via `permissions.create`
   before the D-01 access check (best-effort; the check stays
   authoritative). Default off; wizard toggle on the Review step.
10. **Cleanup folder shells + live emptiness check (FR15 §3.2/§3.3).**
    Structural ancestor folders of eligible items enter the approval scope;
    any folder is trashed only after a live Drive check confirms no
    non-trashed children remain (unselected content keeps the folder,
    `SKIPPED/FOLDER_NOT_EMPTY_AFTER_CLEANUP`).
11. **Frontend liveness (not an FR change):** History list and migration
    detail items/audit poll while non-terminal; root `/` redirects via
    middleware (Next 16 `cacheComponents` prerender rules); dashboard
    data loads in parallel instead of a sequential waterfall.

*End of amendments.*

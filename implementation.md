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
| Status | **FR1 Authentication — FINALIZED.** FR2 onward not yet written. |

---

## 1. Locked decisions (apply to all FRs)

| # | Decision | Consequence |
|---|---|---|
| D-01 | Copy model = **approach 1**: user shares selected source items with the destination account; worker calls `files.create`/`files.copy` **authenticated as destination**, server-to-server with Google. File bytes never pass through DriveShift. | Destination must actually have access to source items; preflight verifies this; inaccessible items = reported failure, never fake success. Google tokens are only ever sent **worker/API → Google**, never to the browser. |
| D-02 | **PRESERVE** recreates the full path from My Drive root for individually selected files (structural ancestor folders). | Scanner must walk *up* a selected file's parent chain as well as *down* selected folders. |
| D-03 | **FLATTEN** copies every discovered file to the destination root; no destination folders created. | Folder phase skipped entirely in FLATTEN. |
| D-04 | **Destination folder selection is a future enhancement.** MVP destination = destination account **root only**. DB keeps a nullable destination-folder column for the future. | No destination-folder browser in MVP. |
| D-05 | **Google Photos transfer is a future enhancement**, not MVP. | MVP = Google Drive files/folders only. |
| D-06 | Restricted scopes handled in two tracks: **(1) now** — Google Cloud project in *Testing* mode with test users, role-split scopes (source `drive.readonly`, destination `drive.file` first, fallback full `drive` — proven by Phase-0 spike); **(2) later** — publish + Google verification + security assessment before any public launch. | Multi-day token expiry/reconnect must be handled gracefully from day one. |
| D-07 | Google OAuth tokens are **never sent to the client** and never logged. Encrypted at rest, AES-256-GCM with AAD bound to the account. Handwritten note B-FR1 ("send access token to client") is **superseded**. | Frontend only ever holds the DriveShift app session cookie. |
| D-08 | Defaults assumed (object in review): max retries **5, configurable**; browsing *into* folders always allowed (checkbox = selection, preview ≠ selection); shortcuts/Shared Drives/permission-transfer **deferred** in MVP (shortcuts recorded + reported, not silently copied). | Revisitable per-FR. |
| D-09 | **All API endpoints are version-prefixed `/api/v1/`** — e.g. `/api/v1/auth/login`, `/api/v1/auth/logout`, `/api/v1/me`, and every future resource (`accounts`, `migrations`, …) continues under the same prefix. Breaking contract changes bump to `/api/v2/`; no unversioned API endpoints. (Only infra probes `/health/*` and `/metrics` live outside the prefix.) | Every FR's endpoint references use the `/api/v1/` prefix. |

---

## 2. FR index & traceability

| Impl FR | Requirement | Handwritten (B) | Typed spec (A) | Status |
|---|---|---|---|---|
| FR1 | Authentication | B-FR1 | A FR-01, FR-02 (part) | ✅ **Finalized** |
| FR2 | Connect multiple Google accounts | B-FR2 | A FR-02, FR-03 | ⏳ Pending |
| FR3 | Storage analysis | B-FR3 | A FR-10 (part), §6.4 | ⏳ Pending |
| FR4 | Drive browser (+ search, preview) | Frontend notes | A FR-04, FR-05, FR-06 | ⏳ Pending |
| FR5 | Selection semantics | B-FR6 cases | A FR-07 | ⏳ Pending |
| FR6 | Discovery / manifest (BFS, durable) | B-FR4, B-FR5 | A FR-11 | ⏳ Pending |
| FR7 | Destination selection (MVP: account + root) | B-FR8 | A FR-08 (deferred part) | ⏳ Pending |
| FR8 | Automatic placement (PRESERVE/FLATTEN resolution) | B-FR9, B Option a/b | A FR-09 | ⏳ Pending |
| FR9 | Migration creation + preflight | — | A FR-10 | ⏳ Pending |
| FR10 | Background processing (outbox, RabbitMQ, worker) | B-FR10 | A FR-18, FR-19 | ⏳ Pending |
| FR11 | Folder creation phase + barrier (PRESERVE) | B-FR11 (1) | A FR-12, FR-13 | ⏳ Pending |
| FR12 | File copy phase (destination-authenticated) | B-FR11 (2) | A FR-14 | ⏳ Pending |
| FR13 | Verification | B-FR11 | A FR-15 | ⏳ Pending |
| FR14 | Retry, recovery, resumability | B Retry cases 1–3, max-retry cases | A FR-16, FR-17, FR-20 | ⏳ Pending |
| FR15 | Source cleanup (approval-gated) | B-FR12 | A FR-23 | ⏳ Pending |
| FR16 | Progress, history, pause/resume/cancel | B-FR14, B-FR15, feature 4–5 | A FR-21, FR-22 | ⏳ Pending |
| FR17 | Audit, observability, security | — | A FR-24, §9 | ⏳ Pending |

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
    API->>DB: store state (+PKCE verifier, nonce, user-bind, expiry 10 min)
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
   stored server-side keyed by `state`, expiry **10 minutes**, single-use.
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
5. **Upsert user** by `(provider='GOOGLE', provider_subject)`: create on first
   sign-in; on later sign-ins update `email`/`display_name` only. A `DISABLED`
   user (status column) gets no session.
6. **Session issue:** generate opaque session token (≥32 random bytes, prefixed
   e.g. `ds_sess_`), store only its **SHA-256 hash** server-side with
   `created_at`, idle expiry **24 h** (sliding), absolute expiry **7 days**.
   Set cookie `driveshift_session`: `HttpOnly`, `SameSite=Lax`,
   `Path=/`, `Secure` in production (in local docker dev, `Secure=false` behind
   an explicit env flag only). Rotate (new token + invalidate old) after sign-in
   to prevent session fixation, and on sensitive actions (connect/disconnect
   account, approve cleanup — FR2/FR15).
7. **Every request:** auth middleware loads the session by token hash, checks
   idle/absolute expiry and user status, slides idle expiry, injects `user_id`.
   No/invalid/expired session → `401`. Handler scoping: all account/migration/
   preview queries filter by `user_id`; an ID belonging to another user → `404`
   (not `403`, to avoid ID enumeration — final codes fixed in `apiDesign.md`).
8. **Bootstrap:** frontend calls `GET /api/v1/me` on load; `401` → show sign-in screen.
9. **Callback replay / double-submit protection:** code and state are both
   single-use; a second identical callback fails at state validation.

### 3.3 Logout

`POST /api/v1/auth/logout`: server deletes/revokes the session row (immediate, all
devices/tabs using that token lose access), clears the cookie, returns `204`.
Logout does **not** disconnect connected Drive accounts and does **not** revoke
Google tokens — that is FR2's separate, explicit disconnect action. Logout is a
POST (not GET) and CSRF-protected like all state-changing calls (SameSite cookie
+ state/origin check per `apiDesign.md`).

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
| E14 | Sign-in account ≠ connected Drive accounts | By design (§1). Connecting the *same* Google identity later (FR2) reuses the subject match — no duplicate user, token stored under that user. |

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

## 6. Deferred to later documents

- `users` / sessions / OAuth-state table columns, indexes → `databaseDesign.md`.
- Exact endpoints, status codes, error envelope → `apiDesign.md`
  (`GET /api/v1/auth/login`, `GET /api/v1/auth/google/callback`, `GET /api/v1/me`,
  `POST /api/v1/auth/logout`).
- Email/password or non-Google sign-in, MFA, "log out everywhere" → future.

---

*FR1 finalized. Next: FR2 — Connect multiple Google accounts.*

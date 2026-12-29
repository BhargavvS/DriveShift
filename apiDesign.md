# DriveShift — API Design

> Companion to `implementation.md` (behaviour/rules) and `database.md` (storage).
> This document is the complete HTTP contract: every endpoint's method, auth,
> request payload, success response, and error handling.

| Field | Value |
|---|---|
| Base path | `/api/v1` for **all** API endpoints (D-09); only `/health/*` and `/metrics` live outside it |
| Auth | DriveShift session cookie (`driveshift_session`, FR1) on everything except the login start/callback pair; Google tokens **never** travel to the client (D-07) |
| Format | JSON (`application/json`), except preview (binary stream) and OAuth redirects (302) |

---

## 1. Conventions

### 1.1 Common headers

| Header | Direction | Notes |
|---|---|---|
| `Authorization: Bearer …` | optional | Accepted as an alternative to the session cookie for non-browser clients; browser uses the cookie. Never a Google token. |
| `Idempotency-Key: <uuid>` | request (create only) | **Required** on `POST /migrations` (FR9). |
| `X-Request-ID` | request/response | Client may supply; server always returns one and echoes it in error bodies + logs. |
| `RateLimit-*` / `Retry-After` | response on `429` | See §1.5. |

### 1.2 Success envelopes

Resource-specific JSON on `200`/`201`; **`202 Accepted`** for durable async
operations (create migration, pause/resume/cancel/retry/approval) whose
*effect* completes in the worker; **`204 No Content`** for logout. Redirects
(`302`) for OAuth start/callbacks; binary stream for preview (§5).

### 1.3 Error envelope & codes

```json
{ "error": { "code": "VALIDATION_ERROR", "message": "The request is invalid.",
             "details": [ { "field": "folderStructure", "reason": "must be PRESERVE or FLATTEN" } ],
             "requestId": "req_…" } }
```

| HTTP | `code` examples | When |
|---|---|---|
| 400 | `VALIDATION_ERROR`, `PAGE_TOKEN_INVALID` | Malformed JSON/shape, enum violations, bad/expired cursor (FR4) |
| 401 | `UNAUTHENTICATED` | Missing/invalid/expired session (FR1) |
| 403 | `FORBIDDEN_ORIGIN`, `FORBIDDEN` | CSRF Origin check failed (FR1 rule 10); authenticated but not permitted |
| 404 | `NOT_FOUND` | Resource not found **within the caller's scope** (cross-user IDs look identical to missing ones — FR1) |
| 409 | `STATE_CONFLICT`, `IDEMPOTENCY_CONFLICT` | Invalid state transition; idempotency key reused with a different body (FR9) |
| 413 | `PREVIEW_TOO_LARGE` | Preview over cap (FR4 §3.6) — also returned as a typed JSON error *instead of* a truncated stream |
| 416 | `RANGE_NOT_SATISFIABLE` | Invalid/out-of-cap `Range` on preview |
| 422 | `VALIDATION_ERROR` (business), `PREVIEW_EXPORT_UNSUPPORTED`, `UNPROCESSABLE_SELECTION` | Semantically invalid but well-formed: unshared roots, type mismatches, unsupported export combo (FR9/FR4) |
| 429 | `RATE_LIMITED` | Our per-endpoint limits (§1.5); always with `Retry-After` |
| 502/503 | `UPSTREAM_UNAVAILABLE` | Google/provider failure during a synchronous check (FR9) — retryable; nothing was created |

`details[]` entries are `{field?, itemId?, reason}` — creation validation
collects **all** offending roots (FR9 §3.1), never fail-on-first.

### 1.4 Pagination

- **Offset style** (lists/history/items/audit): `?page=1&pageSize=20`
  (defaults 1/20, max `pageSize` 100) →
  `{ "items": […], "pagination": { "page", "pageSize", "total" } }`.
- **Cursor style** (Drive browser/search only, FR4): `?cursor=<opaque>` →
  `{ "items": […], "nextCursor": "…" | null }`. Cursors are encrypted,
  user/operation/context-bound (FR4 §3.3); invalid → `400 PAGE_TOKEN_INVALID`
  and the client restarts at page 1. `pageSize` default 50, max 100.

### 1.5 Rate limits (our abuse surface, FR17)

Defaults per user (IP for unauthenticated auth endpoints): general reads
300/min; search 60/min; preview 60/min; sign-in/connect starts 10/min;
migration create 10/min; control POSTs (pause/resume/cancel/retry/approval)
30/min. Exceeding → `429 RATE_LIMITED` + `Retry-After`. Values are config;
contract here is only the shape.

### 1.6 CSRF & auth rules on every endpoint below

Cookie-authenticated **state-changing** requests (POST/DELETE) require an
allowlisted `Origin` header (FR1 rule 10) → mismatch is `403 FORBIDDEN_ORIGIN`.
Safe methods (GET) are Origin-exempt. Every non-auth endpoint requires a valid
session → `401` otherwise. Every resource ID is ownership-scoped → `404`.

---

## 2. Authentication & session

### `GET /api/v1/auth/login` — start Google sign-in
- **Auth:** none. **Query:** `returnTo` (optional; allowlisted relative path only, default `/`).
- **Success:** `302` → Google authorization URL (`openid email profile`, PKCE S256, one-time state, 10-min expiry; FR1 §3.2).
- **Errors:** invalid `returnTo` is ignored (falls back to `/`), never an open redirect.

### `GET /api/v1/auth/google/callback` — sign-in callback
- **Auth:** none (validated by one-time `state`). **Query:** `code`, `state`, or `error`.
- **Success:** `302` → `returnTo` with `Set-Cookie: driveshift_session=…; HttpOnly; SameSite=Lax; Secure (prod); Path=/`.
- **Errors:** any failure (bad/expired/replayed state, `error=access_denied`, exchange/userinfo failure) → `302` → frontend safe-error route `?error=auth_failed`. No session is ever issued on failure; no codes/tokens in the redirect.

### `GET /api/v1/me` — current user
- **Auth:** session. **Success `200`:**
  ```json
  { "id": "7f7d…uuid", "email": "user@example.com", "displayName": "DriveShift User" }
  ```
- **Errors:** `401 UNAUTHENTICATED`.

### `POST /api/v1/auth/logout` — revoke session
- **Auth:** session (+Origin check). **Body:** none.
- **Success:** `204 No Content`, cookie cleared server-side revoked (FR1 §3.3). Does **not** disconnect Google accounts.
- **Errors:** `401`; `403 FORBIDDEN_ORIGIN`.

## 3. Connected accounts

### `POST /api/v1/accounts/google/connect` — start Drive connection
- **Auth:** session (+Origin). **Body:**
  ```json
  { "role": "source", "returnTo": "/accounts", "reconnectAccountId": null, "forceConsent": false }
  ```
  `role` ∈ `source|destination` (required); `reconnectAccountId` optional UUID (must be caller's — scope-upgrade/reconnect path, FR2); `forceConsent` optional bool (§FR2 conditional `prompt=consent`).
- **Success:** `302` → Google (`access_type=offline`, intent scopes, `include_granted_scopes=true`, PKCE; state bound to user+session+role).
  Frontend triggers via top-level navigation/form, not XHR fetch (FR2 §3.3).
- **Errors:** `400 VALIDATION_ERROR` (bad role/body), `401`, `403`, `404` (reconnectAccountId not owned), `429`.

### `GET /api/v1/accounts/google/callback` — connect callback
- **Auth:** session matching the state-bound user (FR2). **Query:** `code`, `state`, or `error`.
- **Success:** account upserted/updated (FR2 §3.4) → `302` → `returnTo` (default `/accounts`); frontend re-fetches the list and shows “account exists — reconnected” when applicable.
- **Errors:** state/user mismatch or scope outcome → `302` to frontend error route with a safe `?error=` code (`oauth_denied`, `oauth_state_invalid`, `reauth_required`). Cross-user claim prevention is per-user rows now (FR2 §3.4) — no hard failure for a Google identity another DriveShift user also connected.

### `GET /api/v1/accounts` — list connected accounts
- **Auth:** session. **Query:** `status` (optional filter).
- **Success `200`:** `{ "items": [ { "id", "provider": "GOOGLE", "email", "displayName", "status", "grantedScopes": […], "canSource": bool, "canDestination": bool, "lastValidatedAt", "lastTokenRefreshAt", "createdAt" } ] }` — never any token material.
- **Errors:** `401`.

### `GET /api/v1/accounts/{accountId}` — one account
- **Auth:** session+ownership. **Success `200`:** same item shape as list. **Errors:** `401`, `404`.

### `POST /api/v1/accounts/{accountId}/validate` — health-check a connection
- **Auth:** session+ownership+Origin. **Body:** `{}`.
- **Success `200`:** `{ "accountId", "status": "ACTIVE", "validatedAt" }` — or truthfully `{ "status": "REAUTH_REQUIRED", "reason": "…" }` with `200` (the check itself succeeded in *evaluating*; the account needs reconnect, FR2 §3.6).
- **Errors:** `401`, `404`, `429`; provider outage → `502 UPSTREAM_UNAVAILABLE`.

### `DELETE /api/v1/accounts/{accountId}` — disconnect (soft)
- **Auth:** session+ownership+Origin. **Body:** `{ "confirm": true }` (required).
- **Success `200`:** updated account representation with `status: "DISCONNECTED"` (tokens cleared, row retained — FR2 §3.7). Re-disconnecting is idempotent `200`.
- **Errors:** `400` (missing confirm), `401`, `404`, `409 STATE_CONFLICT` (active migrations reference this account — finish/cancel them first).

### `GET /api/v1/accounts/{accountId}/storage` — storage snapshot (FR3)
- **Auth:** session+ownership. **Success `200`:**
  ```json
  { "quotaBytesTotal": "15000000000", "quotaBytesUsed": "8200000000",
    "quotaBytesUsedInDrive": "7900000000", "quotaBytesUsedTrash": "300000000",
    "quotaBytesFree": "6800000000", "unlimited": false, "overQuota": false,
    "retrievedAt": "2026-12-20T10:00:00Z" }
  ```
  Byte fields are **strings** (int64-safe in JS); unknown limit → `quotaBytesTotal: null, quotaBytesFree: null, unlimited: true`.
- **Errors:** `401`, `404`; account unusable → `409 STATE_CONFLICT` code `ACCOUNT_REAUTH_REQUIRED` (no fabricated numbers, FR3 E4); scope-denied storage → `200` degraded `{ …, "storageAvailable": false }` is **not** used — instead `502`? No: returns `200` with all quota fields `null` + `"storageAvailable": false` (FR3 E6 degradation that keeps the accounts page alive). Provider transient → `502 UPSTREAM_UNAVAILABLE`.

## 4. Drive browser (source account)

### `GET /api/v1/accounts/{accountId}/files` — list children (FR4)
- **Auth:** session+ownership; account must pass source-capability (FR2).
- **Query:** `parentId` (optional; absent = root), `pageSize` (default 50, max 100), `cursor` (optional, opaque), `orderBy` ∈ allowlist (`name`, `modifiedTime`, folder-first variants — final enum in implementation; default `name`).
- **Success `200`:**
  ```json
  { "items": [ { "id": "drv-id", "name": "Resume.pdf", "mimeType": "application/pdf",
                 "type": "FILE", "sizeBytes": "204800", "modifiedTime": "2026-12-18T12:00:00Z",
                 "parents": ["folder123"], "thumbnailUrl": null,
                 "webViewLink": "https://drive.google.com/file/d/…", "shared": false } ],
    "nextCursor": "opaque-or-null" }
  ```
  `type` ∈ `FILE|FOLDER|SHORTCUT` (server-derived, FR4 §3.4); `sizeBytes` string-or-null (native files).
- **Errors:** `400 PAGE_TOKEN_INVALID` (cursor tampered/expired/cross-context → restart at page 1), `401`, `403 FORBIDDEN` (lacking source capability), `404` (account, or parent folder gone/trashed), `409 ACCOUNT_REAUTH_REQUIRED`, `502 UPSTREAM_UNAVAILABLE`.

### `GET /api/v1/accounts/{accountId}/files/{fileId}` — metadata
- **Auth:** session+ownership. **Success `200`:** single item in the §4 list shape (incl. `trashed: false` — trashed items are rejected as `404`, FR4).
- **Errors:** `401`, `404` (missing/trashed/not-owned account), `409 ACCOUNT_REAUTH_REQUIRED`, `502`.

### `GET /api/v1/accounts/{accountId}/search` — name search (FR4)
- **Auth:** session+ownership+source capability. **Query:** `q` (required, trimmed, length-capped), `pageSize`, `cursor`. Fixed `orderBy=name`; name-contains only.
- **Success `200`:** same list envelope as files (items carry `parents[]` for location display).
- **Errors:** `400 VALIDATION_ERROR` (empty `q`), `400 PAGE_TOKEN_INVALID`, `401`, `403`, `404`, `409`, `502`.

### `GET /api/v1/accounts/{accountId}/files/{fileId}/preview` — preview stream (FR4 §3.6)
- **Auth:** session+ownership. **Query:** `exportMimeType` (optional; native files only, allowlist-validated pre-upstream).
- **Success:** binary stream (`200` full, `206` ranged) with `Content-Type` (from Drive MIME), `Content-Length`/`Content-Range` when applicable, `Accept-Ranges: bytes`, `X-Content-Type-Options: nosniff`, sanitised `Content-Disposition`. Text previews add `X-Preview-Truncated: true` when truncated.
- **Errors (JSON envelope):** `401`; `404` (missing/trashed); `409 ACCOUNT_REAUTH_REQUIRED`; `413 PREVIEW_TOO_LARGE`; `416 RANGE_NOT_SATISFIABLE`; `422 PREVIEW_EXPORT_UNSUPPORTED` (combo outside allowlist, or param on a non-native file); `422 PREVIEW_UNSUPPORTED` for inline-unsupported types where the client asked for inline (download disposition is the success path for those, FR4); `429 RATE_LIMITED`; `502 UPSTREAM_UNAVAILABLE` (Google read/export failed; bounded internal retry already exhausted).

## 5. Migrations

### `POST /api/v1/migrations` — create (FR9)
- **Auth:** session+Origin. **Headers:** `Idempotency-Key: <uuid>` (**required**).
- **Body:**
  ```json
  { "sourceAccountId": "uuid", "destinationAccountId": "uuid",
    "destinationFolderId": null, "folderStructure": "PRESERVE",
    "selectedItems": [ {"id": "drv-file", "type": "FILE"}, {"id": "drv-folder", "type": "FOLDER"} ],
    "options": { "verifyChecksumsWhenAvailable": true, "includeShortcuts": false, "sourceCleanup": "KEEP_SOURCE", "autoShareWithDestination": false } }
  ```
  `destinationFolderId` must be absent/null in MVP (server resolves destination root ID — FR7). `options` optional; defaults shown. `autoShareWithDestination: true` opts into granting the destination account `reader` access to owned roots (`permissions.create` as source, no notification) before the destination-access check — best-effort; unshared/unowned roots still fail that check with per-item details.
- **Success `202`:**
  ```json
  { "migrationId": "uuid", "status": "QUEUED", "currentPhase": "SCAN", "createdAt": "2026-12-20T10:00:00Z" }
  ```
  Idempotent replay (same key+body) returns the **same** `202` body for the existing migration.
- **Errors:** `400 VALIDATION_ERROR` (shape/enum/missing key), `401`, `403`, `404` (account not owned), `409 IDEMPOTENCY_CONFLICT` (key reused with different body), `422 UNPROCESSABLE_SELECTION` (roots deleted/trashed/type-mismatched/unshared — `details[]` names **every** offending root; all-shortcut selection), `429`, `502 UPSTREAM_UNAVAILABLE` (root validation/root resolution hit Google failure — nothing created, safe to retry with same key).

### `GET /api/v1/migrations` — history list (FR16)
- **Auth:** session. **Query:** `page`, `pageSize`, `status`, `from`, `to` (ISO timestamps).
- **Success `200`:** `{ "items": [ { "id", "status", "currentPhase", "folderStructure", "sourceAccountId", "destinationAccountId", "sourceEmail", "destinationEmail", "totalItems", "totalFiles", "totalFolders", "verifiedFiles", "verifiedFolders", "failedItems", "createdAt" } ], "pagination": {…} }` (newest first; counts row-derived, emails from the connected-account rows).

### `GET /api/v1/migrations/{migrationId}` — detail & progress (FR16 §3.2)
- **Auth:** session+ownership. **Success `200`:**
  ```json
  { "id", "status", "currentPhase", "folderStructure", "scanStatus",
    "sourceAccountId", "destinationAccountId", "destinationFolderId",
    "progress": { "scanComplete": bool, "totalItems", "totalFiles", "totalFolders",
                  "verifiedFiles", "verifiedFolders", "failedItems", "blockedItems", "pendingItems" },
    "warnings": [ { "code": "CAPACITY_MAY_BE_INSUFFICIENT", "message": "…" } ],
    "createdAt", "startedAt", "completedAt" }
  ```
  `destinationFolderId` echoes the stored concrete root ID (FR7).
- **Errors:** `401`, `404`.

### `GET /api/v1/migrations/{migrationId}/items` — item results (FR16)
- **Auth:** session+ownership. **Query:** `page`, `pageSize`, `entryType`, `copyStatus`, `verificationStatus`, `q` (name search).
- **Success `200`:** `{ "items": [ { "id", "sourceEntryId", "name", "type", "selectionType", "copyStatus", "verificationStatus", "cleanupStatus", "destinationEntryId", "attemptCount", "nextRetryAt", "lastError": {"code","message"} | null } ], "pagination": {…} }`.
- **Errors:** `401`, `404`.

### `GET /api/v1/migrations/{migrationId}/audit` — audit timeline (FR16/FR17)
- **Auth:** session+ownership. **Query:** `page`, `pageSize`, `action` (optional prefix filter).
- **Success `200`:** `{ "items": [ { "id" (UUID string), "actor", "action", "details", "createdAt" } ], "pagination": {…} }` (details already secret-free per FR17).

### Controls (all `POST`, session+ownership+Origin; transitions per FR16 §3.3)

| Endpoint | Body | Success | Errors |
|---|---|---|---|
| `…/migrations/{id}/pause` | `{ "reason"?: string }` | `202 {migrationId, status:"PAUSED"}` | `409 STATE_CONFLICT` (terminal/already paused) |
| `…/migrations/{id}/resume` | `{}` | `202 {migrationId, status:"QUEUED"}` (worker re-dispatches current phase; a seed-failed scan with zero tasks resets to `QUEUED`/`PENDING` and re-seeds) | `409` (not paused/blocked), `409` (account still `REAUTH_REQUIRED`) |
| `…/migrations/{id}/cancel` | `{ "reason"?: string }` | `202 {migrationId, status:"CANCEL_REQUESTED"}` — *reported* status until the coordinator finalises `CANCELLED` once in-flight work settles (FR16 E3) | `409` (already terminal) |
| `…/migrations/{id}/retry` | `{ "itemIds": ["uuid"] , "includeBlockedDependents": true }` **or** `{ "retryAllEligible": true }` | `202 {migrationId, status:"QUEUED", scheduledItems: n}` — exactly the eligible units reset (FR14 §3.4; verified items refused/listed under `details`) | `400` (empty selection), `404`, `409` (unit ineligible — e.g. blocked child of failed parent, details name the blocker) |
| `…/migrations/{id}/approval` | `{ "action": "TRASH_SOURCE", "scope": { "verifiedOnly": true }, "confirm": true }` | `202 {migrationId, approvalStatus:"RECORDED", cleanupStatus:"QUEUED"}` (`KEEP_SOURCE` → `"cleanupStatus":"NOT_STARTED"`, terminal) | `400` (missing `confirm:true`), `409` (already approved / wrong state), `422` (no eligible verified items for TRASH) — semantics FR15 §3.1 |

All control successes are `202`: the *request* is durably recorded synchronously;
the effect completes asynchronously in the worker (FR10). Poll the detail endpoint.

## 6. Operations (outside `/api/v1`, D-09 exception)

| Endpoint | Auth | Success | Notes |
|---|---|---|---|
| `GET /health/live` | none | `200 {"status":"alive"}` | Process up only (FR17 §3.5) |
| `GET /health/ready` | none | `200 {"status":"ready"}` / `503 {"status":"not_ready","checks":{…}}` | API: DB reachable. Worker listener (FR10): DB + RabbitMQ reachable |
| `GET /metrics` | network/bearer-protected in prod | `200 text/plain` Prometheus exposition | Metric set FR17 §3.3; labels bounded |

## 7. Frontend handling guide (success-path expectations)

- `401` anywhere → redirect to sign-in preserving `returnTo`; background jobs
  are unaffected (server-side, FR10).
- `409` on controls → refetch detail and show current state (double-clicks are
  safe no-ops by design, FR16 E8).
- `202` → show optimistic “queued/running” and poll detail (3–5 s, FR16 §3.2);
  stop at terminal statuses; ignore stale poll responses (FR4 discipline).
- Browser pagination: on `PAGE_TOKEN_INVALID`, drop cursor, refetch page 1,
  show a transient “folder changed — refreshed” notice.
- Preview errors are typed (§4): render unsupported/too-large states from the
  `code`, never guess from HTTP status alone.

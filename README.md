# DriveShift

DriveShift is a web application for migrating files and folders between Google Drive accounts — for example, when one account fills up, moving its contents to another account while preserving folder structure. Copies happen server-side using Google's own Drive copy (authenticated as the destination account), so files move account-to-account without passing through your machine, and every copied item is verified at the destination before the job reports success. Jobs run in the background with durable state at every step: they survive crashes and restarts, resume where they left off, never silently duplicate files, and only trash source originals after verified copies exist and you explicitly approve it.

## How to Run

### Prerequisites

- **Go** 1.25+
- **Node.js** 20+
- **Docker** (for PostgreSQL and RabbitMQ), or your own instances of both

### 1. Start the infrastructure

```bash
docker compose up -d   # PostgreSQL :5432, RabbitMQ :5672 (management UI :15672)
```

### 2. Configure environment

```bash
cp .env.example .env
```

Generate the token-encryption key and fill it in:

```bash
python -c "import os,base64; print(base64.b64encode(os.urandom(32)).decode())"
# → TOKEN_ENCRYPTION_KEY=<generated>
```

Then create a **Google OAuth client** in [Google Cloud Console](https://console.cloud.google.com/):

1. Enable the **Google Drive API** for the project.
2. Configure the OAuth consent screen (Testing mode is fine — add your own Google accounts as **test users**).
3. Create an OAuth client (Web application) and set `GOOGLE_CLIENT_ID` / `GOOGLE_CLIENT_SECRET` in `.env`.
4. Add both redirect URIs (derived from `PUBLIC_API_BASE_URL=http://localhost:8081` by default):
   - `http://localhost:8081/api/v1/auth/google/callback`
   - `http://localhost:8081/api/v1/accounts/google/callback`

The defaults in `.env.example` already match local dev: API on `:8081`, worker health on `:8082`, frontend on `http://localhost:3000`.

### 3. Run the backend (two terminals)

```bash
go run ./cmd/api       # API server  → http://localhost:8081
go run ./cmd/worker    # background job worker (health on :8082)
```

> Note: `go run` snapshots code at launch — restart **both** processes after pulling/building new code. (The worker can also run without RabbitMQ by polling the database; RabbitMQ just makes wakeups instant.)

### 4. Run the frontend

```bash
cd web
cp .env.example .env.local   # NEXT_PUBLIC_API_BASE_URL=http://localhost:8081
npm install
npm run dev                  # → http://localhost:3000
```

Open `http://localhost:3000`, sign in with Google, connect your Drive accounts, and start a migration from **Migrate**.

### Tests

```bash
go test ./...                                   # unit tests (no infra needed)
go vet ./...                                    # static checks

# Integration tests need a real, throwaway PostgreSQL (they truncate tables):
DRIVESHIFT_TEST_DATABASE_URL=postgres://driveshift:driveshift@localhost:5432/driveshift_test go test ./internal/integration/ -count=1

cd web && npm test                              # frontend Vitest integration tests
cd web && npm run lint && npm run build
```

## Features in Detail

### Accounts, sign-in & security

- **Google sign-in** (OAuth + PKCE, single-use state) issuing an HttpOnly session cookie; tokens never reach the browser. CSRF protection via allowlisted `Origin`, security headers (HSTS when cookies are Secure), and per-endpoint rate limits (`429 RATE_LIMITED` + `Retry-After`).
- **Connect multiple Google accounts** per user in one flow. Each connection requests the full Drive scope, so every account is immediately usable as both a migration **source and destination** (capabilities are derived from the scopes actually granted). Tokens are stored AES-256-GCM encrypted (per-account AAD) and refreshed transparently (single-flight, so a stampede costs one Google call).
- **Validate / disconnect:** health-check an account against Google (`ACTIVE` vs `REAUTH_REQUIRED` with a truthful reason), or disconnect it — tokens are wiped, history is kept, and active migrations block disconnect with a clear conflict.
- **Storage analysis:** live quota per account (total/used/in-drive/trash/free as exact byte strings), with unlimited and over-quota states handled honestly — never fabricated numbers.

### Drive browser, search & preview

- Folder browsing and name search with encrypted, context-bound pagination cursors (tampered/cross-context cursors are rejected cleanly).
- File metadata, plus **preview**: inline text/media streaming with `Range` support capped by size limits, download-only handling for archives/Office/SVG, and native Google Docs/Sheets/Slides export (PDF/text/CSV/Office formats) with an allowlist. Filenames are sanitized against header injection.

### The migration engine

A migration is a durable, resumable pipeline — every stage persists state in PostgreSQL, so killing the worker at any point resumes cleanly:

1. **Selection & preflight:** overlapping selections are de-duplicated (a folder includes its contents), shortcuts are recorded and safely skipped, and every root is re-validated live (exists, not trashed, type matches). Destination access is checked per root — Google copies run *as the destination*, so items must be shared with it; an opt-in **"share selected items automatically"** toggle grants Viewer access for you. Creation is idempotent (`Idempotency-Key` + request fingerprint) and atomic: one transaction creates the migration, its manifest roots, and its outbox event — or nothing at all.
2. **Discovery scan:** a breadth-first scanner builds the full manifest (files, folders, and structural ancestors for preserving paths) with claim/lease/page-token durability — crash-resumable, duplicate-free, and tolerant of Google invalidating page tokens mid-scan.
3. **Placement:** `PRESERVE` recreates the folder tree at the destination; `FLATTEN` puts every file in the destination root. Unresolvable parents are blocked and reported, never guessed to root.
4. **Folder creation:** destination folders are created parent-first behind a barrier — file copy for a subtree never starts until its folders verified. Every created folder carries app markers (`driveshift_migration_id`, `driveshift_source_folder_id`); if a create response is lost, the folder is **adopted** by marker search instead of duplicated.
5. **File copy:** destination-authenticated server-side `files.copy` with the same marker/adoption protocol. Your bandwidth is never involved, no matter the file size.
6. **Verification:** each destination object is re-read and checked (name, MIME type, parent, size/MD5 where Google provides them). **Copied ≠ verified** — statuses are tracked separately, and a job can never end `COMPLETED` with unresolved required items (it ends `PARTIALLY_COMPLETED`/`FAILED` honestly instead).
7. **Failure handling (FR14):** an 8-class error taxonomy (auth-expired, permission, not-found, rate-limit with `Retry-After`, quota, invalid request, transient upstream, …) drives per-item decisions: exponential backoff with jitter, bounded attempt budgets, re-auth parking instead of burning retries, and marker-based reconciliation for uncertain outcomes — never blind re-creation.

The pipeline runs on a transactional **outbox + RabbitMQ wakeups** with a database-polling fallback: losing the broker stalls wakeups but can never lose work, and poison/duplicate/out-of-phase messages are handled safely.

### Source cleanup (optional, approval-gated)

Choosing *"Trash source after verified copy"* only records intent. After verification, the migration parks in **AWAITING_APPROVAL** until you explicitly approve **Keep source** or **Trash source**. Cleanup then trashes (never permanently deletes) bottom-up — deepest files first — re-validating each item live (same ID, owned by the source, not already trashed). Empty folder shells are removed too, but only after a live check proves no unselected files remain inside; anything unverified, unowned, or still present is kept and reported item-by-item. Partial failures are resumable.

### Progress, history & controls

- **Dashboard:** account/storage overview, live migration hero with phase pipeline (Scan → Folders → Copy → Verify), storage distribution, a **Needs attention** panel (approvals, action-required migrations, accounts needing reconnect), and recent migrations.
- **History:** filterable migration list with progress; detail page with verified/failed counts, per-item results with error details, preflight warnings, and a secret-free **audit timeline**.
- **Controls:** pause/resume, cancel (finalizes once in-flight work settles; already-copied files stay), and retry of exactly the eligible failed units — all with state-conflict errors that name the current state.

### Operations (FR17)

- Structured audit logging for every state-changing action (actor + request ID, secrets redacted everywhere — including Drive error bodies).
- Prometheus `GET /metrics` (Google API latency/errors, job outcomes, queue depth, DB collectors).
- Health endpoints (`/health/live`, `/health/ready`) for API and worker; config-driven retention purge of terminal migrations (off by default locally; 90 days recommended in production).

## Tech Stack

| Layer | Technology |
|---|---|
| Backend | Go 1.25, stdlib HTTP routing |
| Database | PostgreSQL (embedded migrations, row-derived progress counts) |
| Queue | RabbitMQ via transactional outbox (Postgres polling fallback) |
| Google | Drive API v3 + OAuth 2.0 (full `drive` scope) |
| Frontend | Next.js 16, React 19, TypeScript, Tailwind CSS 4, shadcn/ui |

## Current Limitations

- **Google Photos libraries are not migrated as Photos.** The Photos Library API scopes that could enumerate a library were removed for new apps in March 2025; photos that are backed up to Drive *are* migrated as Drive files by the flow above (albums are not preserved).
- Destination is the account **root only** (folder picking is a future enhancement; the schema already stores a concrete folder ID).
- Shared Drives are out of scope for MVP; shortcuts are recorded and skipped, never traversed.

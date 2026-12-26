CREATE EXTENSION IF NOT EXISTS pgcrypto;

-- ─── Identity (FR1) ─────────────────────────────────────────────────────────
CREATE TABLE users (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    provider            VARCHAR(20) NOT NULL DEFAULT 'GOOGLE'
                        CHECK (provider = 'GOOGLE'),
    provider_subject    TEXT NOT NULL,             -- Google `sub`; 1 identity = 1 user
    email               TEXT NOT NULL,
    display_name        TEXT,
    status              VARCHAR(20) NOT NULL DEFAULT 'ACTIVE'
                        CHECK (status IN ('ACTIVE', 'DISABLED')),
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (provider, provider_subject)
);

CREATE TABLE sessions (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id             UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash          TEXT NOT NULL UNIQUE,      -- SHA-256 of opaque cookie token
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_activity_at    TIMESTAMPTZ NOT NULL DEFAULT now(),  -- throttled writes (FR1)
    idle_expires_at     TIMESTAMPTZ NOT NULL,
    absolute_expires_at TIMESTAMPTZ NOT NULL,
    revoked_at          TIMESTAMPTZ
);
CREATE INDEX idx_sessions_user ON sessions(user_id) WHERE revoked_at IS NULL;
CREATE INDEX idx_sessions_expiry ON sessions(idle_expires_at, absolute_expires_at)
    WHERE revoked_at IS NULL;

CREATE TABLE oauth_states (
    state_hash          TEXT PRIMARY KEY,          -- SHA-256 of the state value
    purpose             VARCHAR(20) NOT NULL CHECK (purpose IN ('SIGNIN', 'CONNECT')),
    user_id             UUID REFERENCES users(id) ON DELETE CASCADE, -- NULL for SIGNIN (FR1)
    session_id          UUID REFERENCES sessions(id) ON DELETE CASCADE,
    role                VARCHAR(20) CHECK (role IN ('source', 'destination')), -- CONNECT only
    code_verifier       TEXT NOT NULL,             -- PKCE, short-lived (10 min)
    nonce               TEXT NOT NULL,
    return_to           TEXT NOT NULL DEFAULT '/',
    requested_scopes    TEXT[] NOT NULL DEFAULT '{}',
    force_consent       BOOLEAN NOT NULL DEFAULT false,
    expires_at          TIMESTAMPTZ NOT NULL,
    consumed_at         TIMESTAMPTZ,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_oauth_states_expiry ON oauth_states(expires_at) WHERE consumed_at IS NULL;

-- ─── Connected Google accounts (FR2) ────────────────────────────────────────
CREATE TABLE connected_accounts (
    id                      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id                 UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    provider                VARCHAR(20) NOT NULL DEFAULT 'GOOGLE'
                            CHECK (provider = 'GOOGLE'),
    provider_subject        TEXT NOT NULL,          -- Google `sub` of the Drive identity
    email                   TEXT NOT NULL,
    display_name            TEXT,
    encrypted_access_token  BYTEA,                  -- AES-256-GCM, AAD='driveShift:v1:<user_id>:<id>'
    encrypted_refresh_token BYTEA,
    token_expires_at        TIMESTAMPTZ,
    token_key_version       SMALLINT NOT NULL DEFAULT 1,
    granted_scopes          TEXT[] NOT NULL DEFAULT '{}',
    status                  VARCHAR(20) NOT NULL DEFAULT 'ACTIVE'
                            CHECK (status IN ('ACTIVE', 'REAUTH_REQUIRED', 'DISCONNECTED')),
    last_token_refresh_at   TIMESTAMPTZ,
    last_validated_at       TIMESTAMPTZ,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- Same Google account may be connected by DIFFERENT users (separate rows);
    -- one user reconnecting updates only their own row (FR2 §3.4).
    UNIQUE (user_id, provider, provider_subject),
    UNIQUE (id, user_id)                            -- enables composite FKs below
);
CREATE INDEX idx_accounts_user_status ON connected_accounts(user_id, status);

-- ─── Migrations (FR9/FR10) ──────────────────────────────────────────────────
CREATE TABLE migrations (
    id                      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id                 UUID NOT NULL REFERENCES users(id),
    source_account_id       UUID NOT NULL,
    destination_account_id  UUID NOT NULL,
    -- Concrete destination folder ID. MVP: the destination ROOT folder ID,
    -- resolved server-side via about.get rootFolderId at creation (FR7) —
    -- never NULL-as-root. Future folder selection stores that folder's ID here.
    destination_folder_id   TEXT NOT NULL,
    folder_structure        VARCHAR(10) NOT NULL
                            CHECK (folder_structure IN ('PRESERVE', 'FLATTEN')),
    options                 JSONB NOT NULL DEFAULT '{}'::jsonb,
        -- {verifyChecksumsWhenAvailable, includeShortcuts, sourceCleanup intent}
    status                  VARCHAR(30) NOT NULL DEFAULT 'QUEUED'
                            CHECK (status IN ('QUEUED', 'SCANNING', 'IN_PROGRESS',
                                'PAUSED', 'ACTION_REQUIRED', 'AWAITING_APPROVAL',
                                'CLEANING_UP', 'COMPLETED', 'PARTIALLY_COMPLETED',
                                'FAILED', 'CANCELLED')),
    current_phase           VARCHAR(30) NOT NULL DEFAULT 'SCAN'
                            CHECK (current_phase IN ('SCAN', 'FOLDER_CREATE',
                                'FOLDER_VERIFY', 'FILE_COPY', 'FILE_VERIFY',
                                'FINALIZE', 'SOURCE_CLEANUP', 'DONE')),
    scan_status             VARCHAR(20) NOT NULL DEFAULT 'PENDING'
                            CHECK (scan_status IN ('PENDING', 'RUNNING',
                                'COMPLETED', 'INCOMPLETE', 'FAILED')),
    -- Denormalised counters maintained transactionally by writers (FR6/FR10);
    -- FR16 reads derive truth from rows and can cross-check these.
    total_items             BIGINT NOT NULL DEFAULT 0,
    total_files             BIGINT NOT NULL DEFAULT 0,
    total_folders           BIGINT NOT NULL DEFAULT 0,
    verified_files          BIGINT NOT NULL DEFAULT 0,
    verified_folders        BIGINT NOT NULL DEFAULT 0,
    failed_items            BIGINT NOT NULL DEFAULT 0,
    blocked_items           BIGINT NOT NULL DEFAULT 0,
    preflight_warnings      JSONB NOT NULL DEFAULT '[]'::jsonb,  -- FR9 §3.3
    cancel_requested_at     TIMESTAMPTZ,
    paused_at               TIMESTAMPTZ,
    started_at              TIMESTAMPTZ,
    completed_at            TIMESTAMPTZ,
    last_error_code         TEXT,
    last_error_message      TEXT,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (source_account_id, user_id)
        REFERENCES connected_accounts(id, user_id),
    FOREIGN KEY (destination_account_id, user_id)
        REFERENCES connected_accounts(id, user_id),
    CHECK (source_account_id <> destination_account_id)
);
CREATE INDEX idx_migrations_user_created ON migrations(user_id, created_at DESC);
CREATE INDEX idx_migrations_status_phase ON migrations(status, current_phase);
CREATE INDEX idx_migrations_stalled ON migrations(updated_at)
    WHERE status IN ('QUEUED', 'SCANNING', 'IN_PROGRESS');

-- ─── Manifest items (FR5/FR6/FR8/FR12/FR13/FR15) ───────────────────────────
CREATE TABLE migration_items (
    id                          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    migration_id                UUID NOT NULL REFERENCES migrations(id) ON DELETE CASCADE,
    source_entry_id             TEXT NOT NULL,        -- Google Drive file/folder ID
    source_parent_id            TEXT NOT NULL,        -- Drive parent ID; source ROOT ID at top level
    parent_item_id              UUID REFERENCES migration_items(id),
    entry_type                  VARCHAR(10) NOT NULL
                                CHECK (entry_type IN ('FILE', 'FOLDER', 'SHORTCUT')),
    selection_type              VARCHAR(12) NOT NULL
                                CHECK (selection_type IN ('SELECTED', 'DISCOVERED', 'STRUCTURAL')),
    name                        TEXT NOT NULL,
    mime_type                   TEXT,
    source_size_bytes           BIGINT,               -- NULL for native Workspace files
    source_md5_checksum         TEXT,                 -- NULL when Google provides none
    source_modified_time        TIMESTAMPTZ,
    source_web_view_link        TEXT,
    depth                       INTEGER NOT NULL DEFAULT 0 CHECK (depth >= 0),
    copy_status                 VARCHAR(30) NOT NULL DEFAULT 'PENDING'
                                CHECK (copy_status IN ('PENDING', 'IN_PROGRESS', 'COPIED',
                                    'COMPLETED', 'RETRY_WAIT', 'FAILED_PERMANENT',
                                    'BLOCKED', 'SKIPPED')),
    verification_status         VARCHAR(20) NOT NULL DEFAULT 'PENDING'
                                CHECK (verification_status IN ('PENDING', 'VERIFIED',
                                    'FAILED', 'NOT_REQUIRED')),
    verification_method         VARCHAR(24)
                                CHECK (verification_method IS NULL OR verification_method IN
                                    ('METADATA', 'METADATA_CHECKSUM', 'RECONCILED')),
    cleanup_status              VARCHAR(20) NOT NULL DEFAULT 'NOT_STARTED'
                                CHECK (cleanup_status IN ('NOT_STARTED', 'PENDING',
                                    'COMPLETED', 'FAILED', 'SKIPPED')),
    cleanup_skip_reason         TEXT,                 -- e.g. NOT_OWNED, STRUCTURAL (FR15)
    destination_entry_id        TEXT,
    expected_destination_parent_id TEXT,              -- concrete once resolved; NULL = pending (folder phase) or N/A (skipped/flatten folders)
    actual_destination_parent_id   TEXT,              -- observed at verification (FR13)
    skip_reason                 TEXT,                 -- e.g. SHORTCUT_SKIPPED
    attempt_count               INTEGER NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    max_attempts                INTEGER NOT NULL DEFAULT 5 CHECK (max_attempts > 0),
    next_retry_at               TIMESTAMPTZ,
    last_error_code             TEXT,
    last_error_message          TEXT,
    last_error_retryable        BOOLEAN,
    locked_by                   TEXT,
    locked_until                TIMESTAMPTZ,
    lease_version               BIGINT NOT NULL DEFAULT 0,
    remote_operation_started_at TIMESTAMPTZ,          -- FR14 uncertain-outcome marker
    verified_at                 TIMESTAMPTZ,
    created_at                  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at                  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (migration_id, source_entry_id)
);
CREATE INDEX idx_items_migration_status
    ON migration_items(migration_id, copy_status, verification_status);
CREATE INDEX idx_items_due_retry ON migration_items(next_retry_at)
    WHERE copy_status = 'RETRY_WAIT';
CREATE INDEX idx_items_expired_lease ON migration_items(locked_until)
    WHERE copy_status = 'IN_PROGRESS';
CREATE INDEX idx_items_parent ON migration_items(migration_id, parent_item_id);
CREATE INDEX idx_items_claimable ON migration_items(migration_id, depth, created_at)
    WHERE copy_status IN ('PENDING', 'RETRY_WAIT');

-- ─── Folder mappings (FR8/FR11) ─────────────────────────────────────────────
CREATE TABLE migration_folder_mappings (
    id                              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    migration_id                    UUID NOT NULL REFERENCES migrations(id) ON DELETE CASCADE,
    source_folder_id                TEXT NOT NULL,
    source_parent_folder_id         TEXT NOT NULL,    -- source root ID for top-level folders
    destination_folder_id           TEXT,             -- NULL until created/adopted
    expected_destination_parent_id  TEXT,             -- destination root ID or parent dest ID once resolved
    folder_name                     TEXT NOT NULL,
    status                          VARCHAR(24) NOT NULL DEFAULT 'PENDING'
                                    CHECK (status IN ('PENDING', 'CREATING', 'CREATED',
                                        'VERIFYING', 'VERIFIED', 'RETRY_WAIT',
                                        'FAILED_PERMANENT', 'BLOCKED')),
    attempt_count                   INTEGER NOT NULL DEFAULT 0,
    max_attempts                    INTEGER NOT NULL DEFAULT 5,
    next_retry_at                   TIMESTAMPTZ,
    last_error_code                 TEXT,
    last_error_message              TEXT,
    locked_by                       TEXT,
    locked_until                    TIMESTAMPTZ,
    lease_version                   BIGINT NOT NULL DEFAULT 0,
    remote_operation_started_at     TIMESTAMPTZ,      -- FR14 uncertain marker
    verified_at                     TIMESTAMPTZ,
    created_at                      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at                      TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (migration_id, source_folder_id)
);
CREATE INDEX idx_folder_mapping_status
    ON migration_folder_mappings(migration_id, status);
CREATE INDEX idx_folder_mapping_due_retry ON migration_folder_mappings(next_retry_at)
    WHERE status = 'RETRY_WAIT';

-- ─── Scan tasks (FR6) ───────────────────────────────────────────────────────
CREATE TABLE migration_scan_tasks (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    migration_id        UUID NOT NULL REFERENCES migrations(id) ON DELETE CASCADE,
    source_folder_id    TEXT NOT NULL,
    parent_task_id      UUID REFERENCES migration_scan_tasks(id),
    depth               INTEGER NOT NULL DEFAULT 0 CHECK (depth >= 0),
    page_token          TEXT,                       -- opaque Google checkpoint; NULL at start
    status              VARCHAR(20) NOT NULL DEFAULT 'PENDING'
                        CHECK (status IN ('PENDING', 'RUNNING', 'RETRY_WAIT',
                            'COMPLETED', 'FAILED')),
    pages_processed     BIGINT NOT NULL DEFAULT 0,
    items_discovered    BIGINT NOT NULL DEFAULT 0,
    shortcuts_skipped   BIGINT NOT NULL DEFAULT 0,
    attempt_count       INTEGER NOT NULL DEFAULT 0,
    max_attempts        INTEGER NOT NULL DEFAULT 5,
    next_retry_at       TIMESTAMPTZ,
    last_error_code     TEXT,
    last_error_message  TEXT,
    locked_by           TEXT,
    locked_until        TIMESTAMPTZ,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (migration_id, source_folder_id)
);
CREATE INDEX idx_scan_tasks_ready ON migration_scan_tasks(status, next_retry_at, depth);
CREATE INDEX idx_scan_tasks_migration ON migration_scan_tasks(migration_id, status);

-- ─── Transactional outbox (FR9/FR10) ────────────────────────────────────────
CREATE TABLE migration_outbox (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    aggregate_type  VARCHAR(40) NOT NULL,           -- e.g. 'migration'
    aggregate_id    UUID NOT NULL,                  -- migration.id
    event_type      VARCHAR(80) NOT NULL,           -- e.g. 'migration.work_requested'
    payload         JSONB NOT NULL,                 -- IDs only (D-10)
    status          VARCHAR(20) NOT NULL DEFAULT 'PENDING'
                    CHECK (status IN ('PENDING', 'PUBLISHING', 'PUBLISHED', 'FAILED')),
    attempt_count   INTEGER NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    published_at    TIMESTAMPTZ,
    last_error      TEXT,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_outbox_pending
    ON migration_outbox(status, next_attempt_at, created_at);

-- ─── Idempotency (FR9) ──────────────────────────────────────────────────────
CREATE TABLE migration_idempotency_keys (
    user_id             UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    idempotency_key     TEXT NOT NULL,
    request_fingerprint TEXT NOT NULL,              -- SHA-256 of canonicalised request
    migration_id        UUID NOT NULL REFERENCES migrations(id) ON DELETE CASCADE,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, idempotency_key)
);

-- ─── Cleanup approvals (FR15) ───────────────────────────────────────────────
CREATE TABLE migration_approvals (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    migration_id    UUID NOT NULL UNIQUE REFERENCES migrations(id) ON DELETE CASCADE,
    user_id         UUID NOT NULL REFERENCES users(id),
    action          VARCHAR(20) NOT NULL
                    CHECK (action IN ('KEEP_SOURCE', 'TRASH_SOURCE')),
    scope           JSONB NOT NULL DEFAULT '{}'::jsonb,
        -- snapshot: {rootItemIds:[…], eligibleItemIds:[…], evaluatedAt}
    approved_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ─── Audit (FR16/FR17) ──────────────────────────────────────────────────────
CREATE TABLE audit_logs (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id             UUID REFERENCES users(id) ON DELETE SET NULL,
    migration_id        UUID REFERENCES migrations(id) ON DELETE SET NULL,
    migration_item_id   UUID REFERENCES migration_items(id) ON DELETE SET NULL,
    actor               TEXT NOT NULL,              -- 'user:<uuid>' | 'system:<component>'
    action              VARCHAR(80) NOT NULL,
    details             JSONB NOT NULL DEFAULT '{}'::jsonb,  -- safe fields only (FR17)
    request_id          TEXT,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_audit_migration_created ON audit_logs(migration_id, created_at DESC);
CREATE INDEX idx_audit_user_created ON audit_logs(user_id, created_at DESC);

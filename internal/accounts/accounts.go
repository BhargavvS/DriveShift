package accounts

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"driveshift/internal/adapters/googledrive"
	"driveshift/internal/crypto"
)

var (
	ErrNotFound         = errors.New("account not found")
	ErrReauthRequired   = errors.New("account requires reconnect")
	ErrActiveMigrations = errors.New("account is used by active migrations")
)

type Account struct {
	ID                 string     `json:"id"`
	Provider           string     `json:"provider"`
	ProviderSubject    string     `json:"-"`
	Email              string     `json:"email"`
	DisplayName        string     `json:"displayName"`
	Status             string     `json:"status"`
	GrantedScopes      []string   `json:"grantedScopes"`
	CanSource          bool       `json:"canSource"`
	CanDestination     bool       `json:"canDestination"`
	LastValidatedAt    *time.Time `json:"lastValidatedAt"`
	LastTokenRefreshAt *time.Time `json:"lastTokenRefreshAt"`
	CreatedAt          *time.Time `json:"createdAt,omitempty"`
}

type row struct {
	Account
	encAccess  []byte
	encRefresh []byte
	expiresAt  *time.Time
}

type Service struct {
	Pool   *pgxpool.Pool
	Box    *crypto.Box
	Google *googledrive.Client
	locks  sync.Map // accountID -> *sync.Mutex (single-flight refresh)

	// FR4 browser surface: cursor encryption uses a key separate from the
	// token-storage key; preview caps default when zero (see caps helpers).
	CursorBox          *crypto.Box
	PreviewMaxBytes    int64
	PreviewPDFMaxBytes int64
}

func randomUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

func capabilities(scopes []string) (canSource, canDestination bool) {
	has := map[string]bool{}
	for _, s := range scopes {
		has[s] = true
	}
	const drive = "https://www.googleapis.com/auth/drive"
	canSource = has["https://www.googleapis.com/auth/drive.readonly"] || has[drive]
	canDestination = has["https://www.googleapis.com/auth/drive.file"] || has[drive]
	return canSource, canDestination
}

func mergeScopes(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range append(append([]string{}, a...), b...) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

const accountCols = `id::text, provider, provider_subject, email, COALESCE(display_name,''), status,
	granted_scopes, last_validated_at, last_token_refresh_at, created_at,
	encrypted_access_token, encrypted_refresh_token, token_expires_at`

func scanRow(sc func(dest ...any) error) (*row, error) {
	var r row
	var scopes []string
	err := sc(&r.ID, &r.Provider, &r.ProviderSubject, &r.Email, &r.DisplayName,
		&r.Status, &scopes, &r.LastValidatedAt, &r.LastTokenRefreshAt, &r.CreatedAt,
		&r.encAccess, &r.encRefresh, &r.expiresAt)
	if err != nil {
		return nil, err
	}
	r.GrantedScopes = scopes
	r.CanSource, r.CanDestination = capabilities(scopes)
	return &r, nil
}

func (s *Service) getByPK(ctx context.Context, id, userID string) (*row, error) {
	r, err := scanRow(s.Pool.QueryRow(ctx,
		`SELECT `+accountCols+` FROM connected_accounts WHERE id=$1 AND user_id=$2`, id, userID).Scan)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return r, nil
}

// UpsertConnected implements FR2 §3.4 (per-user uniqueness since correction).
// An omitted refresh token never overwrites a stored one (E4).
func (s *Service) UpsertConnected(ctx context.Context, userID, sub, email, name string, tok *googledrive.TokenResponse) (*Account, error) {
	var existingID string
	var existingRefresh []byte
	var existingScopes []string
	err := s.Pool.QueryRow(ctx, `
		SELECT id::text, encrypted_refresh_token, granted_scopes
		FROM connected_accounts
		WHERE user_id=$1 AND provider='GOOGLE' AND provider_subject=$2`,
		userID, sub).Scan(&existingID, &existingRefresh, &existingScopes)

	accountID := existingID
	if errors.Is(err, pgx.ErrNoRows) {
		accountID, err = randomUUID()
		if err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	aad := crypto.AAD(userID, accountID)

	encAccess, err := s.Box.Encrypt(tok.AccessToken, aad)
	if err != nil {
		return nil, err
	}
	encRefresh := existingRefresh
	if tok.RefreshToken != "" {
		encRefresh, err = s.Box.Encrypt(tok.RefreshToken, aad)
		if err != nil {
			return nil, err
		}
	} else if len(encRefresh) == 0 {
		return nil, fmt.Errorf("google did not return a refresh token")
	}
	granted := mergeScopes(existingScopes, strings.Fields(tok.Scope))
	expiresAt := time.Now().UTC().Add(time.Duration(tok.ExpiresIn) * time.Second)

	if existingID != "" {
		_, err = s.Pool.Exec(ctx, `
			UPDATE connected_accounts
			SET email=$1, display_name=$2, encrypted_access_token=$3,
			    encrypted_refresh_token=$4, token_expires_at=$5,
			    granted_scopes=$6, status='ACTIVE', last_token_refresh_at=now(),
			    updated_at=now()
			WHERE id=$7 AND user_id=$8`,
			email, name, encAccess, encRefresh, expiresAt, granted, accountID, userID)
	} else {
		_, err = s.Pool.Exec(ctx, `
			INSERT INTO connected_accounts(id, user_id, provider, provider_subject, email,
				display_name, encrypted_access_token, encrypted_refresh_token,
				token_expires_at, granted_scopes, status, last_token_refresh_at)
			VALUES($1,$2,'GOOGLE',$3,$4,$5,$6,$7,$8,$9,'ACTIVE',now())`,
			accountID, userID, sub, email, name, encAccess, encRefresh, expiresAt, granted)
	}
	if err != nil {
		return nil, err
	}
	r, err := s.getByPK(ctx, accountID, userID)
	if err != nil {
		return nil, err
	}
	return &r.Account, nil
}

func (s *Service) List(ctx context.Context, userID string) ([]Account, error) {
	rows, err := s.Pool.Query(ctx,
		`SELECT `+accountCols+` FROM connected_accounts WHERE user_id=$1 ORDER BY created_at`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Account
	for rows.Next() {
		r, err := scanRow(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, r.Account)
	}
	if out == nil {
		out = []Account{}
	}
	return out, rows.Err()
}

func (s *Service) Get(ctx context.Context, userID, accountID string) (*Account, error) {
	r, err := s.getByPK(ctx, accountID, userID)
	if err != nil {
		return nil, err
	}
	return &r.Account, nil
}

func (s *Service) lockFor(accountID string) *sync.Mutex {
	m, _ := s.locks.LoadOrStore(accountID, &sync.Mutex{})
	return m.(*sync.Mutex)
}

// EnsureAccessToken returns a valid access token, refreshing transparently
// (single-flight per account). Dead refresh ⇒ REAUTH_REQUIRED (FR2 §3.5).
func (s *Service) EnsureAccessToken(ctx context.Context, userID, accountID string) (string, error) {
	mu := s.lockFor(accountID)
	mu.Lock()
	defer mu.Unlock()

	r, err := s.getByPK(ctx, accountID, userID)
	if err != nil {
		return "", err
	}
	if r.Status == "DISCONNECTED" {
		return "", ErrReauthRequired
	}
	if r.expiresAt != nil && time.Until(*r.expiresAt) > 60*time.Second {
		tok, err := s.Box.Decrypt(r.encAccess, crypto.AAD(userID, accountID))
		if err != nil {
			_ = s.markReauth(ctx, accountID)
			return "", ErrReauthRequired
		}
		return tok, nil
	}
	if len(r.encRefresh) == 0 {
		_ = s.markReauth(ctx, accountID)
		return "", ErrReauthRequired
	}
	refresh, err := s.Box.Decrypt(r.encRefresh, crypto.AAD(userID, accountID))
	if err != nil {
		_ = s.markReauth(ctx, accountID)
		return "", ErrReauthRequired
	}
	tr, err := s.Google.Refresh(ctx, refresh)
	if err != nil {
		_ = s.markReauth(ctx, accountID)
		return "", ErrReauthRequired
	}
	aad := crypto.AAD(userID, accountID)
	encAccess, err := s.Box.Encrypt(tr.AccessToken, aad)
	if err != nil {
		return "", err
	}
	encRefresh := r.encRefresh
	if tr.RefreshToken != "" {
		encRefresh, err = s.Box.Encrypt(tr.RefreshToken, aad)
		if err != nil {
			return "", err
		}
	}
	expiresAt := time.Now().UTC().Add(time.Duration(tr.ExpiresIn) * time.Second)
	granted := r.GrantedScopes
	if tr.Scope != "" {
		granted = mergeScopes(granted, strings.Fields(tr.Scope))
	}
	_, err = s.Pool.Exec(ctx, `
		UPDATE connected_accounts
		SET encrypted_access_token=$1, encrypted_refresh_token=$2, token_expires_at=$3,
		    granted_scopes=$4, status='ACTIVE', last_token_refresh_at=now(), updated_at=now()
		WHERE id=$5 AND user_id=$6`, encAccess, encRefresh, expiresAt, granted, accountID, userID)
	if err != nil {
		return "", err
	}
	return tr.AccessToken, nil
}

func (s *Service) markReauth(ctx context.Context, accountID string) error {
	_, err := s.Pool.Exec(ctx,
		`UPDATE connected_accounts SET status='REAUTH_REQUIRED', updated_at=now() WHERE id=$1`, accountID)
	return err
}

// Validate refreshes if needed and calls Drive about.get (FR2 §3.6).
func (s *Service) Validate(ctx context.Context, userID, accountID string) (*Account, error) {
	tok, err := s.EnsureAccessToken(ctx, userID, accountID)
	if err != nil {
		return s.Get(ctx, userID, accountID)
	}
	if _, err := s.Google.RootFolderID(ctx, tok); err != nil {
		_ = s.markReauth(ctx, accountID)
		return s.Get(ctx, userID, accountID)
	}
	_, _ = s.Pool.Exec(ctx,
		`UPDATE connected_accounts SET last_validated_at=now(), updated_at=now() WHERE id=$1`, accountID)
	return s.Get(ctx, userID, accountID)
}

// Disconnect soft-disconnects (FR2 §3.7): blocked by active migrations,
// best-effort Google revoke, tokens cleared, row retained.
func (s *Service) Disconnect(ctx context.Context, userID, accountID string) (*Account, error) {
	r, err := s.getByPK(ctx, accountID, userID)
	if err != nil {
		return nil, err
	}
	if r.Status == "DISCONNECTED" {
		return &r.Account, nil
	}
	var active bool
	err = s.Pool.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM migrations
			WHERE (source_account_id=$1 OR destination_account_id=$1) AND user_id=$2
			  AND status NOT IN ('COMPLETED','PARTIALLY_COMPLETED','FAILED','CANCELLED'))`,
		accountID, userID).Scan(&active)
	if err != nil {
		return nil, err
	}
	if active {
		return nil, ErrActiveMigrations
	}
	// Best-effort revoke (failure does not block local disconnect).
	if len(r.encRefresh) > 0 {
		if tok, err := s.Box.Decrypt(r.encRefresh, crypto.AAD(userID, accountID)); err == nil {
			_ = s.Google.Revoke(ctx, tok)
		}
	}
	_, err = s.Pool.Exec(ctx, `
		UPDATE connected_accounts
		SET encrypted_access_token=NULL, encrypted_refresh_token=NULL,
		    token_expires_at=NULL, status='DISCONNECTED', updated_at=now()
		WHERE id=$1 AND user_id=$2`, accountID, userID)
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, userID, accountID)
}

package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"driveshift/internal/adapters/googledrive"
)

var ErrStateInvalid = errors.New("oauth state invalid, expired, or already used")
var ErrSessionInvalid = errors.New("session invalid or expired")

type Store struct {
	Pool *pgxpool.Pool
}

type User struct {
	ID          string
	Email       string
	DisplayName string
	Status      string
}

// UpsertUser implements FR1 step 5: one Google subject = exactly one user.
func (s *Store) UpsertUser(ctx context.Context, sub, email, name string) (*User, error) {
	var u User
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO users(provider, provider_subject, email, display_name)
		VALUES('GOOGLE', $1, $2, $3)
		ON CONFLICT (provider, provider_subject) DO UPDATE
			SET email = EXCLUDED.email, display_name = EXCLUDED.display_name,
			    updated_at = now()
		RETURNING id::text, email, COALESCE(display_name,''), status`,
		sub, email, name).Scan(&u.ID, &u.Email, &u.DisplayName, &u.Status)
	if err != nil {
		return nil, err
	}
	return &u, nil
}

type State struct {
	Purpose      string
	UserID       *string
	SessionID    *string
	Role         string
	Verifier     string
	Nonce        string
	ReturnTo     string
	Scopes       []string
	ForceConsent bool
}

func hashOf(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// CreateState stores a one-time OAuth state (hash only) with PKCE material.
// For SIGNIN, userID/sessionID are nil (no prior authenticated user — FR1).
func (s *Store) CreateState(ctx context.Context, purpose string, userID, sessionID *string, role, verifier, nonce, returnTo string, scopes []string, forceConsent bool) (string, error) {
	if scopes == nil {
		scopes = []string{} // requested_scopes is NOT NULL; SIGNIN passes nil
	}
	var roleArg *string // role CHECK allows source/destination/NULL only; SIGNIN passes ""
	if role != "" {
		roleArg = &role
	}
	raw, err := googledrive.RandomToken(32)
	if err != nil {
		return "", err
	}
	// Opportunistic sweep of long-expired states.
	_, _ = s.Pool.Exec(ctx, `DELETE FROM oauth_states WHERE expires_at < now() - interval '1 hour'`)
	_, err = s.Pool.Exec(ctx, `
		INSERT INTO oauth_states(state_hash, purpose, user_id, session_id, role,
			code_verifier, nonce, return_to, requested_scopes, force_consent, expires_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10, now() + interval '10 minutes')`,
		hashOf(raw), purpose, userID, sessionID, roleArg, verifier, nonce, returnTo, scopes, forceConsent)
	if err != nil {
		return "", err
	}
	return raw, nil
}

// ConsumeState validates and consumes a state exactly once (FR1 step 3).
func (s *Store) ConsumeState(ctx context.Context, raw, purpose string) (*State, error) {
	if raw == "" {
		return nil, ErrStateInvalid
	}
	var st State
	err := s.Pool.QueryRow(ctx, `
		UPDATE oauth_states SET consumed_at = now()
		WHERE state_hash = $1 AND purpose = $2 AND consumed_at IS NULL
		  AND expires_at > now()
		RETURNING purpose, user_id::text, session_id::text, COALESCE(role,''),
		          code_verifier, nonce, return_to, requested_scopes, force_consent`,
		hashOf(raw), purpose).Scan(
		&st.Purpose, &st.UserID, &st.SessionID, &st.Role,
		&st.Verifier, &st.Nonce, &st.ReturnTo, &st.Scopes, &st.ForceConsent)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrStateInvalid
		}
		return nil, err
	}
	return &st, nil
}

// CreateSession issues an opaque session token; only its SHA-256 hash is stored.
func (s *Store) CreateSession(ctx context.Context, userID string) (raw string, err error) {
	rawPart, err := googledrive.RandomToken(32)
	if err != nil {
		return "", err
	}
	raw = "ds_sess_" + rawPart
	_, err = s.Pool.Exec(ctx, `
		INSERT INTO sessions(user_id, token_hash, idle_expires_at, absolute_expires_at)
		VALUES($1, $2, now() + interval '24 hours', now() + interval '7 days')`,
		userID, hashOf(raw))
	if err != nil {
		return "", err
	}
	return raw, nil
}

// LookupSession validates a session token on every request. Idle expiry slides
// with writes throttled to once per 5 minutes per session (FR1 step 6/7).
func (s *Store) LookupSession(ctx context.Context, raw string) (userID, sessionID string, err error) {
	if raw == "" {
		return "", "", ErrSessionInvalid
	}
	var lastActivity, idleExp, absExp time.Time
	var status string
	err = s.Pool.QueryRow(ctx, `
		SELECT s.user_id::text, s.id::text, s.last_activity_at, s.idle_expires_at,
		       s.absolute_expires_at, u.status
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.revoked_at IS NULL`, hashOf(raw)).
		Scan(&userID, &sessionID, &lastActivity, &idleExp, &absExp, &status)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", ErrSessionInvalid
		}
		return "", "", fmt.Errorf("lookup session: %w", err)
	}
	now := time.Now().UTC()
	if status != "ACTIVE" || now.After(absExp) || now.After(idleExp) {
		return "", "", ErrSessionInvalid
	}
	if now.Sub(lastActivity) >= 5*time.Minute {
		newIdle := now.Add(24 * time.Hour)
		if newIdle.After(absExp) {
			newIdle = absExp
		}
		_, _ = s.Pool.Exec(ctx,
			`UPDATE sessions SET last_activity_at=$1, idle_expires_at=$2 WHERE id=$3`,
			now, newIdle, sessionID)
	}
	return userID, sessionID, nil
}

func (s *Store) RevokeSession(ctx context.Context, raw string) error {
	_, err := s.Pool.Exec(ctx,
		`UPDATE sessions SET revoked_at = now() WHERE token_hash = $1 AND revoked_at IS NULL`,
		hashOf(raw))
	return err
}

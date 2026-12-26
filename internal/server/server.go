package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"driveshift/internal/accounts"
	"driveshift/internal/adapters/googledrive"
	"driveshift/internal/auth"
	"driveshift/internal/config"
)

type Server struct {
	Cfg      *config.Config
	Auth     *auth.Store
	Accounts *accounts.Service
	Google   *googledrive.Client
}

type ctxKey string

const (
	ctxUserID    ctxKey = "userID"
	ctxSessionID ctxKey = "sessionID"
	ctxRequestID ctxKey = "requestID"
)

type errBody struct {
	Error struct {
		Code      string      `json:"code"`
		Message   string      `json:"message"`
		Details   []errDetail `json:"details,omitempty"`
		RequestID string      `json:"requestId"`
	} `json:"error"`
}

type errDetail struct {
	Field  string `json:"field,omitempty"`
	Reason string `json:"reason"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, r *http.Request, status int, code, msg string, details ...errDetail) {
	var b errBody
	b.Error.Code = code
	b.Error.Message = msg
	b.Error.Details = details
	if rid, ok := r.Context().Value(ctxRequestID).(string); ok {
		b.Error.RequestID = rid
		w.Header().Set("X-Request-ID", rid)
	}
	writeJSON(w, status, b)
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "alive"})
	})
	mux.HandleFunc("GET /health/ready", s.ready)
	mux.HandleFunc("GET /api/v1/auth/login", s.loginStart)
	mux.HandleFunc("GET /api/v1/auth/google/callback", s.loginCallback)
	mux.HandleFunc("GET /api/v1/accounts/google/callback", s.withAuth(s.connectCallback))

	mux.HandleFunc("GET /api/v1/me", s.withAuth(s.me))
	mux.HandleFunc("POST /api/v1/auth/logout", s.withAuth(s.logout))
	mux.HandleFunc("POST /api/v1/accounts/google/connect", s.withAuth(s.connectStart))
	mux.HandleFunc("GET /api/v1/accounts", s.withAuth(s.listAccounts))
	mux.HandleFunc("GET /api/v1/accounts/{accountId}", s.withAuth(s.getAccount))
	mux.HandleFunc("POST /api/v1/accounts/{accountId}/validate", s.withAuth(s.validateAccount))
	mux.HandleFunc("GET /api/v1/accounts/{accountId}/storage", s.withAuth(s.accountStorage))
	mux.HandleFunc("DELETE /api/v1/accounts/{accountId}", s.withAuth(s.disconnectAccount))
	mux.HandleFunc("GET /api/v1/accounts/{accountId}/files", s.withAuth(s.listFiles))
	mux.HandleFunc("GET /api/v1/accounts/{accountId}/files/{fileId}", s.withAuth(s.fileMetadata))
	mux.HandleFunc("GET /api/v1/accounts/{accountId}/files/{fileId}/preview", s.withAuth(s.filePreview))
	mux.HandleFunc("GET /api/v1/accounts/{accountId}/search", s.withAuth(s.searchFiles))

	return s.requestID(mux)
}

func (s *Server) requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rid := r.Header.Get("X-Request-ID")
		if rid == "" {
			tok, err := googledrive.RandomToken(12)
			if err == nil {
				rid = "req_" + tok
			}
		}
		ctx := context.WithValue(r.Context(), ctxRequestID, rid)
		w.Header().Set("X-Request-ID", rid)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	// Pool ping via a trivial query through the auth store's pool is avoided;
	// health here only checks the process can reach Postgres through accounts svc pool.
	err := s.Accounts.Pool.Ping(ctx)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status": "not_ready",
			"checks": map[string]string{"database": "down"},
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ready",
		"checks": map[string]string{"database": "up"},
	})
}

func sessionToken(r *http.Request) string {
	if c, err := r.Cookie("driveshift_session"); err == nil && c.Value != "" {
		return c.Value
	}
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
	}
	return ""
}

func (s *Server) withAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw := sessionToken(r)
		userID, sessionID, err := s.Auth.LookupSession(r.Context(), raw)
		if err != nil {
			writeErr(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "A valid DriveShift session is required.")
			return
		}
		// CSRF: validate Origin on state-changing requests when present (FR1 rule 10).
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if origin := r.Header.Get("Origin"); origin != "" {
				front, _ := url.Parse(s.Cfg.FrontendURL)
				want := front.Scheme + "://" + front.Host
				if origin != want {
					writeErr(w, r, http.StatusForbidden, "FORBIDDEN_ORIGIN", "Request origin is not allowed.")
					return
				}
			}
		}
		ctx := context.WithValue(r.Context(), ctxUserID, userID)
		ctx = context.WithValue(ctx, ctxSessionID, sessionID)
		next(w, r.WithContext(ctx))
	}
}

func userIDOf(r *http.Request) string {
	v, _ := r.Context().Value(ctxUserID).(string)
	return v
}

func sessionIDOf(r *http.Request) string {
	v, _ := r.Context().Value(ctxSessionID).(string)
	return v
}

func safeReturnTo(v string) string {
	if v == "" || !strings.HasPrefix(v, "/") || strings.HasPrefix(v, "//") {
		return "/dashboard"
	}
	return v
}

func (s *Server) frontendURL(path string) string {
	return s.Cfg.FrontendURL + path
}

func (s *Server) googleReady(w http.ResponseWriter, r *http.Request) bool {
	if s.Cfg.GoogleClientID == "" || s.Cfg.GoogleClientSecret == "" {
		writeErr(w, r, http.StatusServiceUnavailable, "UPSTREAM_UNAVAILABLE", "Google OAuth is not configured on this server.")
		return false
	}
	return true
}

func (s *Server) loginStart(w http.ResponseWriter, r *http.Request) {
	if !s.googleReady(w, r) {
		return
	}
	verifier, challenge, err := googledrive.PKCEPair()
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not start sign-in.")
		return
	}
	nonce, _ := googledrive.RandomToken(16)
	state, err := s.Auth.CreateState(r.Context(), "SIGNIN", nil, nil, "", verifier, nonce,
		safeReturnTo(r.URL.Query().Get("returnTo")), nil, false)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not start sign-in.")
		return
	}
	scopes := []string{"openid", "profile", "email"}
	http.Redirect(w, r, s.Google.AuthURL(s.Cfg.SigninRedirectURL, scopes, state, challenge, nil), http.StatusFound)
}

func (s *Server) loginCallback(w http.ResponseWriter, r *http.Request) {
	fail := func(code string) {
		http.Redirect(w, r, s.frontendURL("/login?error="+code), http.StatusFound)
	}
	if errCode := r.URL.Query().Get("error"); errCode != "" {
		fail("auth_failed")
		return
	}
	st, err := s.Auth.ConsumeState(r.Context(), r.URL.Query().Get("state"), "SIGNIN")
	if err != nil {
		fail("auth_state_invalid")
		return
	}
	tok, err := s.Google.Exchange(r.Context(), r.URL.Query().Get("code"), s.Cfg.SigninRedirectURL, st.Verifier)
	if err != nil {
		fail("auth_failed")
		return
	}
	ui, err := s.Google.UserInfo(r.Context(), tok.AccessToken)
	if err != nil {
		fail("auth_failed")
		return
	}
	user, err := s.Auth.UpsertUser(r.Context(), ui.Sub, ui.Email, ui.Name)
	if err != nil {
		fail("auth_failed")
		return
	}
	if user.Status != "ACTIVE" {
		fail("account_disabled")
		return
	}
	raw, err := s.Auth.CreateSession(r.Context(), user.ID)
	if err != nil {
		fail("auth_failed")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: "driveshift_session", Value: raw, Path: "/",
		HttpOnly: true, Secure: s.Cfg.SessionCookieSecure,
		SameSite: http.SameSiteLaxMode, MaxAge: 7 * 24 * 3600,
	})
	http.Redirect(w, r, s.frontendURL(st.ReturnTo), http.StatusFound)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	// Minimal profile from users table via accounts pool query reuse in auth store is
	// avoided; query through Accounts pool directly for this slice.
	var email, name string
	err := s.Accounts.Pool.QueryRow(r.Context(),
		`SELECT email, COALESCE(display_name,'') FROM users WHERE id=$1`, userIDOf(r)).Scan(&email, &name)
	if err != nil {
		writeErr(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "A valid DriveShift session is required.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": userIDOf(r), "email": email, "displayName": name})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	_ = s.Auth.RevokeSession(r.Context(), sessionToken(r))
	http.SetCookie(w, &http.Cookie{
		Name: "driveshift_session", Value: "", Path: "/",
		HttpOnly: true, Secure: s.Cfg.SessionCookieSecure,
		SameSite: http.SameSiteLaxMode, MaxAge: -1,
	})
	w.WriteHeader(http.StatusNoContent)
}

type connectReq struct {
	Role               string  `json:"role"`
	ReturnTo           string  `json:"returnTo"`
	ReconnectAccountID *string `json:"reconnectAccountId"`
	ForceConsent       bool    `json:"forceConsent"`
}

func (s *Server) connectStart(w http.ResponseWriter, r *http.Request) {
	if !s.googleReady(w, r) {
		return
	}
	var req connectReq
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err := json.Unmarshal(body, &req); err != nil || (req.Role != "source" && req.Role != "destination") {
		writeErr(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "role must be source or destination.",
			errDetail{Field: "role", Reason: "must be source or destination"})
		return
	}
	userID := userIDOf(r)
	force := req.ForceConsent
	var scopes []string
	if req.Role == "source" {
		scopes = s.Cfg.SourceScopes
	} else {
		scopes = s.Cfg.DestinationScopes
	}
	if req.ReconnectAccountID != nil && *req.ReconnectAccountID != "" {
		acc, err := s.Accounts.Get(r.Context(), userID, *req.ReconnectAccountID)
		if err != nil {
			writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "Account not found.")
			return
		}
		if acc.Status == "REAUTH_REQUIRED" {
			force = true
		}
		// Upgrade if requested scopes exceed granted.
		granted := map[string]bool{}
		for _, g := range acc.GrantedScopes {
			granted[g] = true
		}
		for _, sc := range scopes {
			if !granted[sc] {
				force = true
			}
		}
	} else {
		force = true // first connect for this user+identity needs a refresh token
	}
	verifier, challenge, err := googledrive.PKCEPair()
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not start connection.")
		return
	}
	nonce, _ := googledrive.RandomToken(16)
	returnTo := req.ReturnTo
	if returnTo == "" {
		returnTo = "/dashboard#accounts"
	} else {
		returnTo = safeReturnTo(returnTo)
	}
	uid, sid := userID, sessionIDOf(r)
	state, err := s.Auth.CreateState(r.Context(), "CONNECT", &uid, &sid, req.Role, verifier, nonce, returnTo, scopes, force)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not start connection.")
		return
	}
	extra := url.Values{
		"access_type":            {"offline"},
		"include_granted_scopes": {"true"},
	}
	if force {
		extra.Set("prompt", "consent")
	}
	http.Redirect(w, r, s.Google.AuthURL(s.Cfg.ConnectRedirectURL, scopes, state, challenge, extra), http.StatusFound)
}

func (s *Server) connectCallback(w http.ResponseWriter, r *http.Request) {
	fail := func(code string) {
		http.Redirect(w, r, s.frontendURL("/login?error="+code), http.StatusFound)
	}
	if r.URL.Query().Get("error") != "" {
		fail("oauth_denied")
		return
	}
	st, err := s.Auth.ConsumeState(r.Context(), r.URL.Query().Get("state"), "CONNECT")
	if err != nil {
		fail("oauth_state_invalid")
		return
	}
	if st.UserID == nil || *st.UserID != userIDOf(r) {
		fail("oauth_state_invalid")
		return
	}
	tok, err := s.Google.Exchange(r.Context(), r.URL.Query().Get("code"), s.Cfg.ConnectRedirectURL, st.Verifier)
	if err != nil {
		fail("oauth_failed")
		return
	}
	ui, err := s.Google.UserInfo(r.Context(), tok.AccessToken)
	if err != nil {
		fail("oauth_failed")
		return
	}
	if _, err := s.Accounts.UpsertConnected(r.Context(), userIDOf(r), ui.Sub, ui.Email, ui.Name, tok); err != nil {
		slog.Error("connect upsert failed", "error", err)
		fail("oauth_failed")
		return
	}
	http.Redirect(w, r, s.frontendURL(st.ReturnTo), http.StatusFound)
}

func (s *Server) listAccounts(w http.ResponseWriter, r *http.Request) {
	items, err := s.Accounts.List(r.Context(), userIDOf(r))
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not list accounts.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) getAccount(w http.ResponseWriter, r *http.Request) {
	acc, err := s.Accounts.Get(r.Context(), userIDOf(r), r.PathValue("accountId"))
	if err != nil {
		if errors.Is(err, accounts.ErrNotFound) {
			writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "Account not found.")
			return
		}
		writeErr(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not load account.")
		return
	}
	writeJSON(w, http.StatusOK, acc)
}

func (s *Server) validateAccount(w http.ResponseWriter, r *http.Request) {
	acc, err := s.Accounts.Validate(r.Context(), userIDOf(r), r.PathValue("accountId"))
	if err != nil {
		if errors.Is(err, accounts.ErrNotFound) {
			writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "Account not found.")
			return
		}
		writeErr(w, r, http.StatusBadGateway, "UPSTREAM_UNAVAILABLE", "Could not validate account with Google.")
		return
	}
	status := acc.Status
	resp := map[string]any{"accountId": acc.ID, "status": status}
	if acc.LastValidatedAt != nil {
		resp["validatedAt"] = acc.LastValidatedAt.Format(time.RFC3339)
	}
	if status == "REAUTH_REQUIRED" {
		resp["reason"] = "Google rejected the stored credentials. Reconnect this account."
	}
	writeJSON(w, http.StatusOK, resp)
}

// accountStorage serves FR3: live Google storageQuota, normalised.
// Scope-denied accounts degrade to 200 storageAvailable=false (E6);
// unusable accounts get 409 ACCOUNT_REAUTH_REQUIRED (E4).
func (s *Server) accountStorage(w http.ResponseWriter, r *http.Request) {
	snap, err := s.Accounts.Storage(r.Context(), userIDOf(r), r.PathValue("accountId"))
	if err != nil {
		switch {
		case errors.Is(err, accounts.ErrNotFound):
			writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "Account not found.")
		case errors.Is(err, accounts.ErrReauthRequired):
			writeErr(w, r, http.StatusConflict, "ACCOUNT_REAUTH_REQUIRED", "This account needs to be reconnected before its storage can be read.")
		default:
			writeErr(w, r, http.StatusBadGateway, "UPSTREAM_UNAVAILABLE", "Could not read storage from Google.")
		}
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

// mapBrowseErr writes the FR4 error envelope for a browse/preview failure.
// Returns true when the error was handled.
func (s *Server) mapBrowseErr(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case errors.Is(err, accounts.ErrBrowseValidation):
		writeErr(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "The request parameters are invalid.")
	case errors.Is(err, accounts.ErrPageTokenInvalid):
		writeErr(w, r, http.StatusBadRequest, "PAGE_TOKEN_INVALID", "Pagination cursor is invalid or expired; restart at page 1.")
	case errors.Is(err, accounts.ErrNotFound):
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "Not found.")
	case errors.Is(err, accounts.ErrNotSourceCapable):
		writeErr(w, r, http.StatusForbidden, "FORBIDDEN", "This account cannot be used as a source.")
	case errors.Is(err, accounts.ErrUpstreamForbidden):
		writeErr(w, r, http.StatusForbidden, "FORBIDDEN", "Google denied access to this item.")
	case errors.Is(err, accounts.ErrReauthRequired):
		writeErr(w, r, http.StatusConflict, "ACCOUNT_REAUTH_REQUIRED", "This account needs to be reconnected.")
	case errors.Is(err, accounts.ErrPreviewTooLarge):
		writeErr(w, r, http.StatusRequestEntityTooLarge, "PREVIEW_TOO_LARGE", "Preview exceeds the size limit.")
	case errors.Is(err, accounts.ErrRangeNotSatisfiable):
		writeErr(w, r, http.StatusRequestedRangeNotSatisfiable, "RANGE_NOT_SATISFIABLE", "Requested range is invalid or outside the preview limit.")
	case errors.Is(err, accounts.ErrExportUnsupported):
		writeErr(w, r, http.StatusUnprocessableEntity, "PREVIEW_EXPORT_UNSUPPORTED", "That export format is not supported for this file type.")
	case errors.Is(err, accounts.ErrPreviewUnsupported):
		writeErr(w, r, http.StatusUnprocessableEntity, "PREVIEW_UNSUPPORTED", "This file type cannot be previewed inline.")
	default:
		return false
	}
	return true
}

// parsePageSizeParam: absent → 50 (service validates ≤0 and clamps >100).
func parsePageSizeParam(r *http.Request) int {
	v := r.URL.Query().Get("pageSize")
	if v == "" {
		return 50
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return -1
	}
	return n
}

func (s *Server) listFiles(w http.ResponseWriter, r *http.Request) {
	pageSize := parsePageSizeParam(r)
	if pageSize < 0 {
		writeErr(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "pageSize must be an integer.",
			errDetail{Field: "pageSize", Reason: "must be an integer"})
		return
	}
	var parentID *string
	if v := r.URL.Query().Get("parentId"); v != "" {
		parentID = &v
	}
	page, err := s.Accounts.ListFiles(r.Context(), userIDOf(r), r.PathValue("accountId"),
		parentID, pageSize, r.URL.Query().Get("cursor"), r.URL.Query().Get("orderBy"))
	if err != nil {
		if !s.mapBrowseErr(w, r, err) {
			writeErr(w, r, http.StatusBadGateway, "UPSTREAM_UNAVAILABLE", "Could not list files from Google.")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": page.Items, "nextCursor": page.NextCursor})
}

func (s *Server) searchFiles(w http.ResponseWriter, r *http.Request) {
	pageSize := parsePageSizeParam(r)
	if pageSize < 0 {
		writeErr(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "pageSize must be an integer.",
			errDetail{Field: "pageSize", Reason: "must be an integer"})
		return
	}
	page, err := s.Accounts.SearchFiles(r.Context(), userIDOf(r), r.PathValue("accountId"),
		r.URL.Query().Get("q"), pageSize, r.URL.Query().Get("cursor"))
	if err != nil {
		if !s.mapBrowseErr(w, r, err) {
			writeErr(w, r, http.StatusBadGateway, "UPSTREAM_UNAVAILABLE", "Could not search Google Drive.")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": page.Items, "nextCursor": page.NextCursor})
}

func (s *Server) fileMetadata(w http.ResponseWriter, r *http.Request) {
	item, err := s.Accounts.FileMetadata(r.Context(), userIDOf(r), r.PathValue("accountId"), r.PathValue("fileId"))
	if err != nil {
		if !s.mapBrowseErr(w, r, err) {
			writeErr(w, r, http.StatusBadGateway, "UPSTREAM_UNAVAILABLE", "Could not load file metadata from Google.")
		}
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) filePreview(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	stream, err := s.Accounts.Preview(r.Context(), userIDOf(r), r.PathValue("accountId"), r.PathValue("fileId"),
		q.Get("exportMimeType"), q.Get("disposition"), r.Header.Get("Range"))
	if err != nil {
		if !s.mapBrowseErr(w, r, err) {
			writeErr(w, r, http.StatusBadGateway, "UPSTREAM_UNAVAILABLE", "Could not load preview from Google.")
		}
		return
	}
	defer stream.Body.Close()
	h := w.Header()
	h.Set("Content-Type", stream.ContentType)
	h.Set("X-Content-Type-Options", "nosniff")
	if stream.AcceptRanges {
		h.Set("Accept-Ranges", "bytes")
	}
	if stream.ContentLength >= 0 {
		h.Set("Content-Length", strconv.FormatInt(stream.ContentLength, 10))
	}
	if stream.ContentRange != "" {
		h.Set("Content-Range", stream.ContentRange)
	}
	if stream.Truncated {
		h.Set("X-Preview-Truncated", "true")
	}
	disp := "attachment"
	if stream.Inline {
		disp = "inline"
	}
	h.Set("Content-Disposition", contentDisposition(disp, stream.Filename, stream.MimeType))
	w.WriteHeader(stream.StatusCode)
	// Streamed with no whole-file buffering; the upstream request context is
	// the browser request's, so a disconnect cancels the Google download.
	_, _ = io.Copy(w, stream.Body)
}

// contentDisposition builds a sanitised Content-Disposition (FR4 §3.6):
// CR/LF, quotes, backslashes, path separators, and control characters are
// stripped; length is capped; a safe ASCII filename= fallback is emitted
// alongside RFC 5987 filename*. A name that sanitises to empty (or only
// dots) falls back to "download" plus a safe extension from the MIME type.
func contentDisposition(disp, filename, mime string) string {
	asciiName, utf8Name := sanitizeFilename(filename, mime)
	return disp + "; filename=\"" + asciiName + "\"; filename*=UTF-8''" + rfc5987Encode(utf8Name)
}

func sanitizeFilename(name, mime string) (ascii string, utf8Name string) {
	var cleaned []rune
	for _, r := range name {
		if r == '/' || r == '\\' || r == '"' || r < 0x20 || r == 0x7f {
			continue
		}
		cleaned = append(cleaned, r)
	}
	s := strings.TrimSpace(string(cleaned))
	s = strings.TrimRight(s, ". ")
	if utf8.RuneCountInString(s) > 100 {
		s = string([]rune(s)[:100])
		s = strings.TrimRight(s, ". ")
	}
	if s == "" || strings.Trim(s, ".") == "" {
		fallback := "download" + safeExtension(mime)
		return fallback, fallback
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' || r == ' '):
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	ascii = strings.TrimSpace(b.String())
	if strings.Trim(ascii, ".") == "" {
		fallback := "download" + safeExtension(mime)
		return fallback, s
	}
	return ascii, s
}

func safeExtension(mime string) string {
	switch mime {
	case "application/pdf":
		return ".pdf"
	case "text/plain":
		return ".txt"
	case "text/csv":
		return ".csv"
	case "application/vnd.openxmlformats-officedocument.wordprocessingml.document":
		return ".docx"
	case "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":
		return ".xlsx"
	case "application/vnd.openxmlformats-officedocument.presentationml.presentation":
		return ".pptx"
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "application/zip":
		return ".zip"
	}
	return ""
}

// rfc5987Encode percent-encodes s for a filename* value (attr-char set).
func rfc5987Encode(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
			b.WriteByte(c)
		default:
			switch c {
			case '!', '#', '$', '&', '+', '-', '.', '^', '_', '`', '|', '~':
				b.WriteByte(c)
			default:
				const hex = "0123456789ABCDEF"
				b.WriteByte('%')
				b.WriteByte(hex[c>>4])
				b.WriteByte(hex[c&0x0f])
			}
		}
	}
	return b.String()
}

func (s *Server) disconnectAccount(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Confirm bool `json:"confirm"`
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	_ = json.Unmarshal(body, &req)
	if !req.Confirm {
		writeErr(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Confirmation is required.",
			errDetail{Field: "confirm", Reason: "must be true"})
		return
	}
	acc, err := s.Accounts.Disconnect(r.Context(), userIDOf(r), r.PathValue("accountId"))
	if err != nil {
		switch {
		case errors.Is(err, accounts.ErrNotFound):
			writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "Account not found.")
		case errors.Is(err, accounts.ErrActiveMigrations):
			writeErr(w, r, http.StatusConflict, "STATE_CONFLICT", "Account is used by active migrations. Finish or cancel them first.")
		default:
			writeErr(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not disconnect account.")
		}
		return
	}
	writeJSON(w, http.StatusOK, acc)
}

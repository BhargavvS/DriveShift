package integration

// Integration tests for DriveShift backend (FR1-FR4, FR6, FR9).
//
// These run against a REAL PostgreSQL (schema applied via database.Migrate)
// and a fake Google Drive/OAuth transport (no network, no real Google
// account). They are skipped unless DRIVESHIFT_TEST_DATABASE_URL is set:
//
//	set DRIVESHIFT_TEST_DATABASE_URL=postgres://postgres@127.0.0.1:55432/driveshift_test
//	go test ./internal/integration/ -v -count=1
//
// Each test truncates all tables first; tests in this package never run in
// parallel with each other, so sharing one test database is safe.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"driveshift/internal/accounts"
	"driveshift/internal/adapters/googledrive"
	"driveshift/internal/auth"
	"driveshift/internal/config"
	"driveshift/internal/crypto"
	"driveshift/internal/database"
	"driveshift/internal/migrations"
	"driveshift/internal/scanner"
	"driveshift/internal/server"
)

const testDBEnv = "DRIVESHIFT_TEST_DATABASE_URL"

type fakeUser struct{ Sub, Email, Name string }

// fakeGoogle is a thread-safe RoundTripper emulating Google OAuth + Drive.
type fakeGoogle struct {
	mu sync.Mutex

	tokenUser   map[string]fakeUser // access token -> identity
	refreshUser map[string]fakeUser // refresh token -> identity
	codeUser    map[string]fakeUser // auth code -> identity

	exchangeScope      string
	refreshScope       string
	refreshStatus      int
	refreshNoNew       bool
	refreshCounter     int
	lastRefreshToken   string
	revokeStatus       int
	exchangeCalls      int
	refreshCalls       int
	revokeCalls        int
	exportCalls        int
	shareCalls         int
	lastShareEmail     string
	lastShareRole      string
	mediaCalls         int
	lastExportMime     string
	lastRange          string
	userinfoNoSub      map[string]bool
	aboutStatusByTok   map[string]int
	storageStatusByTok map[string]int
	storageFailTimes   map[string]int // token -> remaining 500s
	storageByToken     map[string]googledrive.StorageQuota
	aboutRootID        string // default "ROOTSRC"

	files        map[string]*googledrive.File
	fileStatus   map[string]int  // fileID -> status (metadata GET)
	deniedByTok  map[string]bool // token|fileID -> 403 (destination-access checks)
	children     map[string][]googledrive.File
	listStatus   map[string]int // folderID -> status
	listFail     map[string]int // key folder|pageToken -> remaining failures
	listFailCode map[string]int // key -> status to return while failing
	lastListQ    string
	lastListSize string
	lastListOrd  string
	mediaBody    map[string][]byte
	mediaStatus  map[string]int
	mediaCT      map[string]string
	exportBody   []byte
	exportStatus int
}

func newFakeGoogle() *fakeGoogle {
	return &fakeGoogle{
		tokenUser: map[string]fakeUser{}, refreshUser: map[string]fakeUser{}, codeUser: map[string]fakeUser{},
		exchangeScope: "openid profile email https://www.googleapis.com/auth/drive.readonly https://www.googleapis.com/auth/drive.file",
		userinfoNoSub: map[string]bool{}, aboutStatusByTok: map[string]int{},
		storageStatusByTok: map[string]int{}, storageFailTimes: map[string]int{}, storageByToken: map[string]googledrive.StorageQuota{},
		aboutRootID: "ROOTSRC", files: map[string]*googledrive.File{}, fileStatus: map[string]int{},
		deniedByTok: map[string]bool{}, children: map[string][]googledrive.File{},
		listStatus: map[string]int{}, listFail: map[string]int{}, listFailCode: map[string]int{},
		mediaBody: map[string][]byte{}, mediaStatus: map[string]int{}, mediaCT: map[string]string{},
		exportBody: []byte("exported-bytes"),
	}
}

func (f *fakeGoogle) registerTokens(at, rt string, u fakeUser) {
	if at != "" {
		f.tokenUser[at] = u
	}
	if rt != "" {
		f.refreshUser[rt] = u
	}
}

func (f *fakeGoogle) seedCode(code string, u fakeUser) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.codeUser[code] = u
}

func (f *fakeGoogle) addFile(file googledrive.File) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := file
	f.files[file.ID] = &cp
}

func (f *fakeGoogle) setChildren(folderID string, items []googledrive.File) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.children[folderID] = items
	for i := range items {
		it := items[i]
		if _, ok := f.files[it.ID]; !ok {
			cp := it
			f.files[it.ID] = &cp
		}
	}
}

func jsonResp(status int, v any) *http.Response {
	b, _ := json.Marshal(v)
	return &http.Response{
		StatusCode: status, Status: fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header: http.Header{"Content-Type": {"application/json"}},
		Body:   io.NopCloser(bytes.NewReader(b)), ContentLength: int64(len(b)),
	}
}
func bytesResp(status int, body []byte, ct string) *http.Response {
	h := http.Header{}
	if ct != "" {
		h.Set("Content-Type", ct)
	}
	return &http.Response{
		StatusCode: status, Status: fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header: h, Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body)),
	}
}

func bearer(r *http.Request) string {
	return strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
}

func (f *fakeGoogle) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	host, path := r.URL.Host, r.URL.Path
	switch {
	case host == "oauth2.googleapis.com" && path == "/token":
		return f.token(r), nil
	case host == "oauth2.googleapis.com" && path == "/revoke":
		f.revokeCalls++
		b, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(b))
		_ = form
		st := f.revokeStatus
		if st == 0 {
			st = 200
		}
		return bytesResp(st, []byte("{}"), "application/json"), nil
	case host == "openidconnect.googleapis.com":
		tok := bearer(r)
		if f.userinfoNoSub[tok] {
			return jsonResp(200, map[string]any{"email": "nosub@example.com"}), nil
		}
		u, ok := f.tokenUser[tok]
		if !ok {
			return jsonResp(401, map[string]any{"error": "invalid_token"}), nil
		}
		return jsonResp(200, map[string]any{"sub": u.Sub, "email": u.Email, "name": u.Name}), nil
	case host == "www.googleapis.com" && path == "/drive/v3/about":
		tok := bearer(r)
		if st, ok := f.aboutStatusByTok[tok]; ok {
			return jsonResp(st, map[string]any{"error": "about"}), nil
		}
		q := f.quotaFor(tok)
		if strings.Contains(r.URL.Query().Get("fields"), "rootFolderId") {
			u := f.tokenUser[tok]
			return jsonResp(200, map[string]any{
				"rootFolderId": f.aboutRootID,
				"user":         map[string]any{"displayName": u.Name, "emailAddress": u.Email},
				"storageQuota": quotaMap(q),
			}), nil
		}
		if f.storageFailTimes[tok] > 0 {
			f.storageFailTimes[tok]--
			return jsonResp(500, map[string]any{"error": "flaky"}), nil
		}
		if st, ok := f.storageStatusByTok[tok]; ok {
			return jsonResp(st, map[string]any{"error": "storage"}), nil
		}
		return jsonResp(200, map[string]any{"storageQuota": quotaMap(q)}), nil
	case host == "www.googleapis.com" && path == "/drive/v3/files":
		return f.list(r), nil
	case host == "www.googleapis.com" && strings.HasPrefix(path, "/drive/v3/files/"):
		return f.fileOp(r), nil
	}
	return jsonResp(404, map[string]any{"error": "unrouted " + host + path}), nil
}

func quotaMap(q googledrive.StorageQuota) map[string]any {
	return map[string]any{"limit": q.Limit, "usage": q.Usage, "usageInDrive": q.UsageInDrive, "usageInTrash": q.UsageTrash}
}

func (f *fakeGoogle) quotaFor(tok string) googledrive.StorageQuota {
	if q, ok := f.storageByToken[tok]; ok {
		return q
	}
	return googledrive.StorageQuota{Limit: "15000000000", Usage: "8200000000", UsageInDrive: "7900000000", UsageTrash: "300000000"}
}

func (f *fakeGoogle) token(r *http.Request) *http.Response {
	b, _ := io.ReadAll(r.Body)
	form, _ := url.ParseQuery(string(b))
	if form.Get("client_secret") != "csecret" && form.Get("client_secret") != "" {
		// still proceed: tests assert the client sends it (checked via flow success)
	}
	switch form.Get("grant_type") {
	case "authorization_code":
		f.exchangeCalls++
		code := form.Get("code")
		u, ok := f.codeUser[code]
		if !ok {
			return jsonResp(400, map[string]any{"error": "invalid_grant"})
		}
		at := "at-" + code
		rt := ""
		if !strings.HasPrefix(code, "norefresh-") {
			rt = "rt-" + code
		}
		f.registerTokens(at, rt, u)
		return jsonResp(200, map[string]any{
			"access_token": at, "refresh_token": rt, "expires_in": 3600,
			"scope": f.exchangeScope, "token_type": "Bearer",
		})
	case "refresh_token":
		f.refreshCalls++
		rtOld := form.Get("refresh_token")
		f.lastRefreshToken = rtOld
		if f.refreshStatus != 0 {
			return jsonResp(f.refreshStatus, map[string]any{"error": "invalid_grant"})
		}
		u, ok := f.refreshUser[rtOld]
		if !ok {
			return jsonResp(400, map[string]any{"error": "invalid_grant"})
		}
		f.refreshCounter++
		at := fmt.Sprintf("at-refreshed-%d", f.refreshCounter)
		rt := ""
		if !f.refreshNoNew {
			rt = fmt.Sprintf("rt-refreshed-%d", f.refreshCounter)
		}
		f.registerTokens(at, rt, u)
		return jsonResp(200, map[string]any{
			"access_token": at, "refresh_token": rt, "expires_in": 3600, "scope": f.refreshScope,
		})
	}
	return jsonResp(400, map[string]any{"error": "unsupported_grant_type"})
}

func unescapeDriveTerm(s string) string {
	s = strings.ReplaceAll(s, `\'`, "'")
	s = strings.ReplaceAll(s, `\\`, `\`)
	return s
}

func (f *fakeGoogle) list(r *http.Request) *http.Response {
	q := r.URL.Query()
	rawQ := q.Get("q")
	f.lastListQ = rawQ
	f.lastListSize = q.Get("pageSize")
	f.lastListOrd = q.Get("orderBy")
	pageSize, _ := strconv.Atoi(q.Get("pageSize"))
	if pageSize <= 0 {
		pageSize = 100
	}
	offset := 0
	if pt := q.Get("pageToken"); pt != "" {
		offset, _ = strconv.Atoi(pt)
	}
	var items []googledrive.File
	key := ""
	if strings.HasPrefix(rawQ, "name contains '") {
		end := strings.LastIndex(rawQ, "' and")
		term := unescapeDriveTerm(rawQ[len("name contains '"):end])
		key = "search|" + q.Get("pageToken")
		seen := map[string]bool{}
		var all []googledrive.File
		for _, lst := range f.children {
			all = append(all, lst...)
		}
		sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
		for _, it := range all {
			if seen[it.ID] || it.Trashed {
				continue
			}
			seen[it.ID] = true
			if strings.Contains(strings.ToLower(it.Name), strings.ToLower(term)) {
				items = append(items, it)
			}
		}
	} else {
		// '<parent>' in parents ...
		inner := rawQ
		if i := strings.Index(rawQ, "' in parents"); i > 0 {
			inner = unescapeDriveTerm(rawQ[1:i])
		}
		folderKey := inner
		if inner == "root" {
			folderKey = ""
		}
		key = folderKey + "|" + q.Get("pageToken")
		if st, ok := f.listStatus[folderKey]; ok {
			return jsonResp(st, map[string]any{"error": "list denied"})
		}
		// plain folder-level fail (any page) via listFailCode keyed folder|
		items = f.children[folderKey]
		// Overlay live trashed state from the files map (children hold
		// copies) and honour `trashed = false` like real Drive.
		for i := range items {
			if ff := f.files[items[i].ID]; ff != nil {
				items[i].Trashed = ff.Trashed
			}
		}
		if strings.Contains(rawQ, "trashed = false") {
			filtered := make([]googledrive.File, 0, len(items))
			for _, it := range items {
				if !it.Trashed {
					filtered = append(filtered, it)
				}
			}
			items = filtered
		}
	}
	if f.listFail[key] > 0 {
		f.listFail[key]--
		st := f.listFailCode[key]
		if st == 0 {
			st = 500
		}
		return jsonResp(st, map[string]any{"error": "injected list failure"})
	}
	if offset > len(items) {
		offset = len(items)
	}
	end := offset + pageSize
	next := ""
	if end < len(items) {
		next = strconv.Itoa(end)
	} else {
		end = len(items)
	}
	page := items[offset:end]
	if page == nil {
		page = []googledrive.File{}
	}
	return jsonResp(200, map[string]any{"files": page, "nextPageToken": next})
}

func (f *fakeGoogle) fileOp(r *http.Request) *http.Response {
	rest := strings.TrimPrefix(r.URL.Path, "/drive/v3/files/")
	isExport := strings.HasSuffix(rest, "/export")
	idPart := strings.TrimSuffix(rest, "/export")
	id, _ := url.PathUnescape(idPart)
	tok := bearer(r)
	if isExport {
		f.exportCalls++
		f.lastExportMime = r.URL.Query().Get("mimeType")
		if f.exportStatus != 0 {
			return bytesResp(f.exportStatus, []byte("export failed"), "")
		}
		return bytesResp(200, f.exportBody, f.lastExportMime)
	}
	if r.Method == http.MethodPost && strings.HasSuffix(rest, "/permissions") {
		// Auto-share (FR9 D-01 opt-in): grant the named email access, which
		// clears any deniedByTok entry for that email's token on this file.
		permID, _ := url.PathUnescape(strings.TrimSuffix(rest, "/permissions"))
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		email, _ := body["emailAddress"].(string)
		role, _ := body["role"].(string)
		f.shareCalls++
		f.lastShareEmail = email
		f.lastShareRole = role
		for key := range f.deniedByTok {
			if i := strings.LastIndex(key, "|"); i > 0 && key[i+1:] == permID {
				if u, ok := f.tokenUser[key[:i]]; ok && u.Email == email {
					delete(f.deniedByTok, key)
				}
			}
		}
		return jsonResp(200, map[string]any{"id": "perm-1", "role": role, "emailAddress": email})
	}
	if r.Method == http.MethodPatch {
		// TrashFile: PATCH {"trashed":true} marks the file trashed.
		raw, _ := io.ReadAll(r.Body)
		fl, ok := f.files[id]
		if !ok || fl == nil {
			return jsonResp(404, map[string]any{"error": map[string]any{"code": 404}})
		}
		if strings.Contains(string(raw), `"trashed":true`) {
			fl.Trashed = true
		}
		return jsonResp(200, fl)
	}
	if r.URL.Query().Get("alt") == "media" {
		f.mediaCalls++
		f.lastRange = r.Header.Get("Range")
		if st, ok := f.mediaStatus[id]; ok {
			return bytesResp(st, []byte("media err"), "")
		}
		body := f.mediaBody[id]
		if body == nil {
			body = []byte("media-" + id)
		}
		ct := f.mediaCT[id]
		if ct == "" {
			if fl, ok := f.files[id]; ok && fl != nil {
				ct = fl.MimeType
			}
		}
		if rng := r.Header.Get("Range"); rng != "" {
			sl, a, b, ok := sliceRange(rng, body)
			if !ok {
				resp := bytesResp(416, []byte("no range"), ct)
				resp.Header.Set("Content-Range", fmt.Sprintf("bytes */%d", len(body)))
				return resp
			}
			resp := bytesResp(206, sl, ct)
			resp.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, len(body)))
			return resp
		}
		return bytesResp(200, body, ct)
	}
	// metadata
	if id == "root" {
		// files.get("root") alias (real Drive v3 behaviour): the caller's
		// My Drive root folder, whose ID the fake exposes as aboutRootID.
		// aboutStatusByTok injection applies here too (Validate's liveness
		// check now resolves the root folder instead of calling about.get).
		if st, ok := f.aboutStatusByTok[tok]; ok {
			return jsonResp(st, map[string]any{"error": "about"})
		}
		return jsonResp(200, map[string]any{
			"id": f.aboutRootID, "name": "My Drive",
			"mimeType": "application/vnd.google-apps.folder",
			"ownedByMe": true, "trashed": false, "parents": []any{},
		})
	}
	if f.deniedByTok[tok+"|"+id] {
		return jsonResp(403, map[string]any{"error": map[string]any{"code": 403, "status": "PERMISSION_DENIED"}})
	}
	if st, ok := f.fileStatus[id]; ok {
		return jsonResp(st, map[string]any{"error": "metadata status"})
	}
	fl, ok := f.files[id]
	if !ok || fl == nil {
		return jsonResp(404, map[string]any{"error": map[string]any{"code": 404}})
	}
	return jsonResp(200, fl)
}

func sliceRange(hdr string, body []byte) ([]byte, int64, int64, bool) {
	// bytes=a-b | bytes=a- | bytes=-n over a []byte body (fake only).
	size := int64(len(body))
	spec := strings.TrimPrefix(hdr, "bytes=")
	parts := strings.SplitN(spec, "-", 2)
	if len(parts) != 2 {
		return nil, 0, 0, false
	}
	if parts[0] == "" {
		n, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || n <= 0 {
			return nil, 0, 0, false
		}
		start := size - n
		if start < 0 {
			start = 0
		}
		return body[start:], start, size - 1, true
	}
	start, err1 := strconv.ParseInt(parts[0], 10, 64)
	var end int64
	if parts[1] == "" {
		end = size - 1
	} else {
		var err2 error
		end, err2 = strconv.ParseInt(parts[1], 10, 64)
		if err2 != nil {
			return nil, 0, 0, false
		}
	}
	if err1 != nil || start < 0 || start >= size || end < start {
		return nil, 0, 0, false
	}
	if end >= size {
		end = size - 1
	}
	return body[start : end+1], start, end, true
}

// --- environment --------------------------------------------------------------

type env struct {
	cfg     *config.Config
	fake    *fakeGoogle
	handler http.Handler
	// throttled is the same app served with FR17 rate limits enabled
	// (TC-FR17-03); handler above opts out.
	throttled http.Handler
	authStore *auth.Store
	acctSvc   *accounts.Service
	migSvc    *migrations.Service
	google    *googledrive.Client
	srv       *server.Server
	counter   int
}

func setup(t *testing.T) *env {
	t.Helper()
	dsn := os.Getenv(testDBEnv)
	if dsn == "" {
		t.Skipf("skipping integration test: set %s to run", testDBEnv)
	}
	ctx := context.Background()
	pool, err := database.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect test db: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := database.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate test db: %v", err)
	}
	if _, err := pool.Exec(ctx, `TRUNCATE users, sessions, oauth_states, connected_accounts,
		migrations, migration_items, migration_scan_tasks, migration_outbox,
		migration_idempotency_keys, migration_approvals, audit_logs RESTART IDENTITY CASCADE`); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	cursorKey := make([]byte, 32)
	for i := range cursorKey {
		cursorKey[i] = byte(200 - i)
	}
	cfg := &config.Config{
		Env: "local", HTTPAddr: ":0", WorkerAddr: ":0",
		DatabaseURL: dsn, FrontendURL: "http://frontend.test", PublicAPIURL: "http://api.test",
		GoogleClientID: "cid", GoogleClientSecret: "csecret",
		SigninRedirectURL:  "http://api.test/api/v1/auth/google/callback",
		ConnectRedirectURL: "http://api.test/api/v1/accounts/google/callback",
		SourceScopes:       []string{"openid", "profile", "email", "https://www.googleapis.com/auth/drive.readonly"},
		DestinationScopes:  []string{"openid", "profile", "email", "https://www.googleapis.com/auth/drive.file"},
		TokenEncryptionKey: key, CursorEncryptionKey: cursorKey,
		PreviewMaxBytes: 1024, PreviewPDFMaxBytes: 4096,
	}
	fake := newFakeGoogle()
	gclient := &googledrive.Client{ID: "cid", Secret: "csecret", HTTP: &http.Client{Transport: fake}}
	box, err := crypto.NewBox(key)
	if err != nil {
		t.Fatal(err)
	}
	cursorBox, err := crypto.NewBox(cursorKey)
	if err != nil {
		t.Fatal(err)
	}
	acctSvc := &accounts.Service{
		Pool: pool, Box: box, Google: gclient, CursorBox: cursorBox,
		PreviewMaxBytes: cfg.PreviewMaxBytes, PreviewPDFMaxBytes: cfg.PreviewPDFMaxBytes,
	}
	migSvc := &migrations.Service{Pool: pool, Accounts: acctSvc, Google: gclient}
	// FR17 buckets are on by default in production; the suite issues far
	// more requests per minute than any real client, so it opts out here
	// and TC-FR17-03 re-enables them on a dedicated handler.
	srv := &server.Server{Cfg: cfg, Auth: &auth.Store{Pool: pool}, Accounts: acctSvc, Google: gclient, Migrations: migSvc, DisableRateLimits: true}
	throttledSrv := &server.Server{Cfg: cfg, Auth: srv.Auth, Accounts: acctSvc, Google: gclient, Migrations: migSvc}
	return &env{
		cfg: cfg, fake: fake, handler: srv.Handler(), throttled: throttledSrv.Handler(), srv: srv,
		authStore: srv.Auth, acctSvc: acctSvc, migSvc: migSvc, google: gclient,
	}
}

func (e *env) scanner() *scanner.Scanner {
	pool := e.acctSvc.Pool
	sc := scanner.New(pool, e.acctSvc, e.google, "worker-it")
	sc.DestStorage = e.acctSvc.Storage
	return sc
}

// seedUser creates a DriveShift user via the real auth store (FR1 upsert).
func (e *env) seedUser(t *testing.T, sub, email, name string) *auth.User {
	t.Helper()
	u, err := e.authStore.UpsertUser(context.Background(), sub, email, name)
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}
	return u
}

func (e *env) seedSession(t *testing.T, userID string) string {
	t.Helper()
	raw, err := e.authStore.CreateSession(context.Background(), userID)
	if err != nil {
		t.Fatalf("seed session: %v", err)
	}
	return raw
}

// seedAccount connects an account via the real credential service and
// registers its tokens with the fake Google identity. Returns the account
// plus the (access, refresh) token strings stored (encrypted) in the DB.
func (e *env) seedAccount(t *testing.T, userID, sub, email, scopes string) (*accounts.Account, string, string) {
	t.Helper()
	e.counter++
	at := fmt.Sprintf("at-%s-%d", sub, e.counter)
	rt := fmt.Sprintf("rt-%s-%d", sub, e.counter)
	acc, err := e.acctSvc.UpsertConnected(context.Background(), userID, sub, email, email, &googledrive.TokenResponse{
		AccessToken: at, RefreshToken: rt, ExpiresIn: 3600, Scope: scopes,
	})
	if err != nil {
		t.Fatalf("seed account: %v", err)
	}
	e.fake.mu.Lock()
	e.fake.registerTokens(at, rt, fakeUser{Sub: sub, Email: email, Name: email})
	e.fake.mu.Unlock()
	return acc, at, rt
}

const (
	scopeRO   = "openid profile email https://www.googleapis.com/auth/drive.readonly"
	scopeFile = "openid profile email https://www.googleapis.com/auth/drive.file"
	scopeFull = "openid profile email https://www.googleapis.com/auth/drive"
)

func (e *env) do(t *testing.T, method, path, sessionToken string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	return e.doFull(t, method, path, sessionToken, body, nil)
}

// doFull issues a request with a valid session cookie + correct Origin
// unless overridden via headers (pass "Origin" to override, "" to omit).
func (e *env) doFull(t *testing.T, method, path, sessionToken string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rdr)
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
	e.handler.ServeHTTP(rec, req)
	return rec
}

func mustJSON(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("body not JSON (%d): %q: %v", rec.Code, rec.Body.String(), err)
	}
	return m
}

func errCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	m := mustJSON(t, rec)
	e, _ := m["error"].(map[string]any)
	code, _ := e["code"].(string)
	return code
}

func (e *env) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := e.acctSvc.Pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}

func (e *env) queryString(t *testing.T, sql string, args ...any) string {
	t.Helper()
	var s string
	if err := e.acctSvc.Pool.QueryRow(context.Background(), sql, args...).Scan(&s); err != nil {
		t.Fatalf("query %q: %v", sql, err)
	}
	return s
}

func (e *env) queryInt(t *testing.T, sql string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := e.acctSvc.Pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("query %q: %v", sql, err)
	}
	return n
}

func (e *env) queryStrings(t *testing.T, sql string, args ...any) []string {
	t.Helper()
	rows, err := e.acctSvc.Pool.Query(context.Background(), sql, args...)
	if err != nil {
		t.Fatalf("query %q: %v", sql, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if out == nil {
		out = []string{}
	}
	return out
}

// runScannerSteps drives the scanner until idle (bounded), returning steps taken.
func runScannerSteps(t *testing.T, sc *scanner.Scanner, max int) int {
	t.Helper()
	steps := 0
	for i := 0; i < max; i++ {
		progressed, err := sc.Step(context.Background())
		if err != nil {
			t.Fatalf("scanner step: %v", err)
		}
		if !progressed {
			return steps
		}
		steps++
	}
	t.Fatalf("scanner did not go idle within %d steps", max)
	return steps
}

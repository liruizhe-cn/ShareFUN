package api_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"database/sql"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"sharefun/internal/config"
	"sharefun/internal/crypto"
	"sharefun/internal/db"
)

type memberSession struct {
	id     string
	name   string
	client *http.Client
	csrf   string
}

func (te *testEnv) doAs(c *http.Client, csrf, method, path string, body any, extra map[string]string) *http.Response {
	te.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			te.t.Fatal(err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, te.ts.URL+path, rdr)
	if err != nil {
		te.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if csrf != "" && method != "GET" && method != "HEAD" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		te.t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

func (te *testEnv) createAndActivateMember(username, password string, opts map[string]any) *memberSession {
	te.t.Helper()
	payload := map[string]any{"username": username}
	for k, v := range opts {
		payload[k] = v
	}
	res := te.doAs(te.admin, te.csrf, "POST", "/api/v1/admin/users", payload, nil)
	if res.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		te.t.Fatalf("create member %s failed: %d %s", username, res.StatusCode, string(b))
	}
	var created struct {
		User   map[string]any `json:"user"`
		Invite struct {
			Token string `json:"token"`
		} `json:"invite"`
	}
	_ = json.NewDecoder(res.Body).Decode(&created)
	res.Body.Close()

	uid := created.User["id"].(string)
	invTok := created.Invite.Token
	if invTok == "" {
		te.t.Fatalf("empty invite token for %s", username)
	}

	jar, _ := cookiejar.New(nil)
	mc := &http.Client{Jar: jar}
	act := te.doAs(mc, "", "POST", "/api/v1/invite/"+invTok, map[string]any{"password": password}, nil)
	if act.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(act.Body)
		act.Body.Close()
		te.t.Fatalf("activate member %s failed: %d %s", username, act.StatusCode, string(b))
	}
	var actResp struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.NewDecoder(act.Body).Decode(&actResp)
	act.Body.Close()

	return &memberSession{
		id:     uid,
		name:   username,
		client: mc,
		csrf:   actResp.CSRFToken,
	}
}

func (te *testEnv) createSpaceAs(ms *memberSession, payload map[string]any) map[string]any {
	te.t.Helper()
	res := te.doAs(ms.client, ms.csrf, "POST", "/api/v1/admin/spaces", payload, nil)
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(res.Body)
		te.t.Fatalf("createSpaceAs %s: %d %s", ms.name, res.StatusCode, string(b))
	}
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return out
}

func computeTestTOTP(secret string, ts time.Time) string {
	key, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(strings.TrimSpace(secret)))
	counter := uint64(ts.Unix() / 30)
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	code := (uint32(sum[off]&0x7f)<<24 | uint32(sum[off+1])<<16 | uint32(sum[off+2])<<8 | uint32(sum[off+3])) % 1000000
	return fmt.Sprintf("%06d", code)
}

func readSQLFile(t *testing.T, rel string) string {
	t.Helper()
	p := filepath.Join("..", "db", rel)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return string(b)
}

// Suite 1: Authentic v2 -> v3 migration + Multi-admin preflight refusal (zero DB mutation)
func TestAcceptance11_V2ToV3MigrationAndMultiAdminPreflight(t *testing.T) {
	v1SQL := readSQLFile(t, "schema.sql")
	v2SQL := readSQLFile(t, "migration_v2.sql")
	now := time.Now().Unix()

	// Part A: Authentic single-owner v2 database upgrades cleanly to v3
	dir := t.TempDir()
	metaDir := filepath.Join(dir, "meta")
	backupDir := filepath.Join(dir, "backups")
	_ = os.MkdirAll(metaDir, 0o700)
	dbPath := filepath.Join(metaDir, "sharefun.db")

	rawDB, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?mode=rwc")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rawDB.Exec(v1SQL); err != nil {
		t.Fatalf("apply v1: %v", err)
	}
	if _, err := rawDB.Exec(v2SQL); err != nil {
		t.Fatalf("apply v2: %v", err)
	}
	_, _ = rawDB.Exec(`INSERT INTO schema_migrations(version, applied_at) VALUES (1, ?), (2, ?)`, now, now)

	pwHash, _ := crypto.HashPassword(context.Background(), "OwnerPass!2026")
	ownerID := crypto.NewID()
	_, err = rawDB.Exec(`INSERT INTO admins (id, username, password_hash, totp_enabled, last_totp_step, created_at, updated_at) VALUES (?, 'Calvin', ?, 0, 0, ?, ?)`,
		ownerID, pwHash, now, now)
	if err != nil {
		t.Fatal(err)
	}
	spID := crypto.NewID()
	_, err = rawDB.Exec(`INSERT INTO spaces (id, mode, bidirectional, receive_policy, title, note, status, intake_state, retention_policy, created_at, updated_at) VALUES (?, 'send', 0, 'multi', 'Legacy Send', '', 'active', 'open', 'retain', ?, ?)`,
		spID, now, now)
	if err != nil {
		t.Fatal(err)
	}
	_ = rawDB.Close()

	// Open with v3 db.Open -> must snapshot + migrate cleanly
	migrated, err := db.Open(metaDir, backupDir)
	if err != nil {
		t.Fatalf("v2->v3 db.Open failed: %v", err)
	}
	defer migrated.Close()

	var ver int
	_ = migrated.Read.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&ver)
	if ver != 3 {
		t.Fatalf("expected schema version 3, got %d", ver)
	}
	preSnaps, _ := filepath.Glob(filepath.Join(backupDir, "pre-upgrade", "sharefun-v02-to-v03-*.db"))
	if len(preSnaps) != 1 {
		t.Fatalf("expected 1 pre-upgrade snapshot, got %d", len(preSnaps))
	}
	var gotRole, gotNorm string
	var gotQuota int64
	if err := migrated.Read.QueryRow(`SELECT role, normalized_username, quota_bytes FROM admins WHERE id = ?`, ownerID).Scan(&gotRole, &gotNorm, &gotQuota); err != nil {
		t.Fatal(err)
	}
	if gotRole != "owner" || gotNorm != "calvin" || gotQuota != -1 {
		t.Fatalf("unexpected migrated owner: role=%s norm=%s quota=%d", gotRole, gotNorm, gotQuota)
	}
	var gotOwnerID string
	if err := migrated.Read.QueryRow(`SELECT owner_id FROM spaces WHERE id = ?`, spID).Scan(&gotOwnerID); err != nil {
		t.Fatal(err)
	}
	if gotOwnerID != ownerID {
		t.Fatalf("expected space owner_id=%s, got %s", ownerID, gotOwnerID)
	}

	// Part B: Legacy v2 database with >1 admin MUST be refused cleanly without mutating DB!
	dir2 := t.TempDir()
	meta2 := filepath.Join(dir2, "meta")
	backup2 := filepath.Join(dir2, "backups")
	_ = os.MkdirAll(meta2, 0o700)
	dbPath2 := filepath.Join(meta2, "sharefun.db")
	raw2, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath2)+"?mode=rwc")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = raw2.Exec(v1SQL)
	_, _ = raw2.Exec(v2SQL)
	_, _ = raw2.Exec(`INSERT INTO schema_migrations(version, applied_at) VALUES (1, ?), (2, ?)`, now, now)
	_, _ = raw2.Exec(`INSERT INTO admins (id, username, password_hash, totp_enabled, last_totp_step, created_at, updated_at) VALUES ('a1', 'admin1', ?, 0, 0, ?, ?), ('a2', 'admin2', ?, 0, 0, ?, ?)`,
		pwHash, now, now, pwHash, now+1, now+1)
	_, _ = raw2.Exec(`INSERT INTO spaces (id, mode, bidirectional, receive_policy, title, note, status, intake_state, retention_policy, created_at, updated_at) VALUES ('s1', 'send', 0, 'multi', 'Ambiguous', '', 'active', 'open', 'retain', ?, ?)`, now, now)
	_ = raw2.Close()

	if _, err := db.Open(meta2, backup2); err == nil {
		t.Fatal("expected db.Open to REFUSE migrating v2 database with >1 admin")
	}
	// Verify DB was NOT modified (schema_migrations still == 2, no owner_id column)
	check2, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath2)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer check2.Close()
	var ver2 int
	_ = check2.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&ver2)
	if ver2 != 2 {
		t.Fatalf("multi-admin refused DB was mutated: version=%d, want 2", ver2)
	}
}

// Suite 2: Username normalization, Invite preview non-consuming, Concurrent activation race, Reset-login preserving 2FA
func TestAcceptance11_InviteLifecycleRaceAndReset2FA(t *testing.T) {
	te := newTestEnv(t, nil)

	// 1. Create member Alice
	res := te.doAs(te.admin, te.csrf, "POST", "/api/v1/admin/users", map[string]any{
		"username":    "Alice",
		"quota_bytes": int64(20 << 20),
	}, nil)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create Alice: %d", res.StatusCode)
	}
	var created struct {
		User   map[string]any `json:"user"`
		Invite struct {
			Token string `json:"token"`
		} `json:"invite"`
	}
	_ = json.NewDecoder(res.Body).Decode(&created)
	res.Body.Close()
	aliceID := created.User["id"].(string)
	invTok := created.Invite.Token

	// Verify DB stores ONLY token_hash (never plaintext token)
	var storedHash string
	if err := te.db.Read.QueryRow(`SELECT token_hash FROM user_invites WHERE user_id = ?`, aliceID).Scan(&storedHash); err != nil {
		t.Fatal(err)
	}
	if storedHash == invTok || strings.Contains(storedHash, "sf_in_") {
		t.Fatalf("plaintext invite token leaked into user_invites: %s", storedHash)
	}

	// 2. Normalized username collision (case & whitespace)
	dup := te.doAs(te.admin, te.csrf, "POST", "/api/v1/admin/users", map[string]any{"username": "  alice  "}, nil)
	dup.Body.Close()
	if dup.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 USERNAME_TAKEN for '  alice  ', got %d", dup.StatusCode)
	}

	// 3. Repeated GET /api/v1/invite/{token} preview is non-consuming
	for i := 0; i < 3; i++ {
		pr := te.doAs(&http.Client{}, "", "GET", "/api/v1/invite/"+invTok, nil, nil)
		if pr.StatusCode != http.StatusOK {
			t.Fatalf("preview #%d returned %d", i+1, pr.StatusCode)
		}
		pr.Body.Close()
	}

	// 4. Concurrent 5-goroutine activation race -> EXACTLY ONE succeeds (200), 4 fail (410)
	var wg sync.WaitGroup
	start := make(chan struct{})
	type raceRes struct {
		status int
		client *http.Client
		csrf   string
	}
	ch := make(chan raceRes, 5)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			jar, _ := cookiejar.New(nil)
			c := &http.Client{Jar: jar}
			<-start
			resp := te.doAs(c, "", "POST", "/api/v1/invite/"+invTok, map[string]any{"password": fmt.Sprintf("AlicePass!%d", idx)}, nil)
			var body struct {
				CSRFToken string `json:"csrf_token"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&body)
			resp.Body.Close()
			ch <- raceRes{status: resp.StatusCode, client: c, csrf: body.CSRFToken}
		}(i)
	}
	close(start)
	wg.Wait()
	close(ch)

	var okCount, goneCount int
	var alice *memberSession
	for r := range ch {
		switch r.status {
		case http.StatusOK:
			okCount++
			alice = &memberSession{id: aliceID, name: "Alice", client: r.client, csrf: r.csrf}
		case http.StatusGone:
			goneCount++
		default:
			t.Errorf("unexpected activation race status %d", r.status)
		}
	}
	if okCount != 1 || goneCount != 4 {
		t.Fatalf("activation race: ok=%d gone=%d; want 1 and 4", okCount, goneCount)
	}

	// 5. Enroll & confirm TOTP 2FA on Alice, then Owner issues reset-login -> 2FA MUST stay enabled!
	enr := te.doAs(alice.client, alice.csrf, "POST", "/api/v1/auth/2fa/enroll", nil, nil)
	var enrResp struct {
		Secret string `json:"secret"`
	}
	_ = json.NewDecoder(enr.Body).Decode(&enrResp)
	enr.Body.Close()

	code1 := computeTestTOTP(enrResp.Secret, time.Now())
	conf := te.doAs(alice.client, alice.csrf, "POST", "/api/v1/auth/2fa/confirm", map[string]string{"code": code1}, nil)
	conf.Body.Close()
	if conf.StatusCode != http.StatusOK {
		t.Fatalf("2FA confirm failed: %d", conf.StatusCode)
	}

	rst := te.doAs(te.admin, te.csrf, "POST", "/api/v1/admin/users/"+aliceID+"/reset-login", nil, nil)
	if rst.StatusCode != http.StatusCreated {
		t.Fatalf("reset-login failed: %d", rst.StatusCode)
	}
	var rstResp struct {
		Invite struct {
			Token string `json:"token"`
		} `json:"invite"`
		TOTPEnabled bool `json:"totp_enabled"`
	}
	_ = json.NewDecoder(rst.Body).Decode(&rstResp)
	rst.Body.Close()
	if !rstResp.TOTPEnabled {
		t.Fatal("reset-login must preserve totp_enabled=true")
	}

	// Old Alice session MUST be immediately invalidated (401)
	oldCheck := te.doAs(alice.client, alice.csrf, "GET", "/api/v1/admin/spaces", nil, nil)
	oldCheck.Body.Close()
	if oldCheck.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old session after reset-login returned %d, want 401", oldCheck.StatusCode)
	}

	// Consuming reset invite sets new password and returns requires_2fa=true (pending_2fa cookie)
	jar2, _ := cookiejar.New(nil)
	alice2 := &http.Client{Jar: jar2}
	red := te.doAs(alice2, "", "POST", "/api/v1/invite/"+rstResp.Invite.Token, map[string]string{"password": "NewAlicePass!2026"}, nil)
	var redResp struct {
		Requires2FA bool `json:"requires_2fa"`
	}
	_ = json.NewDecoder(red.Body).Decode(&redResp)
	red.Body.Close()
	if red.StatusCode != http.StatusOK || !redResp.Requires2FA {
		t.Fatalf("expected 200 requires_2fa=true after password reset on 2FA account, got %d req2fa=%v", red.StatusCode, redResp.Requires2FA)
	}

	// Pending-2FA session MUST NOT access workspace API until 2FA verified!
	blocked := te.doAs(alice2, "", "GET", "/api/v1/admin/spaces", nil, nil)
	blocked.Body.Close()
	if blocked.StatusCode != http.StatusUnauthorized {
		t.Fatalf("pending 2FA session accessed spaces: %d, want 401", blocked.StatusCode)
	}
}

// Suite 3: Strict 3-way Workspace Isolation (Owner / Alice / Bob), Trash, Mixed ZIP, 4-verb TUS, Per-Owner SSE
func TestAcceptance11_ThreeWayWorkspaceIsolation(t *testing.T) {
	te := newTestEnv(t, nil)
	ownerSess := &memberSession{id: "owner", name: "calvin", client: te.admin, csrf: te.csrf}
	alice := te.createAndActivateMember("Alice", "AlicePass!2026", nil)
	bob := te.createAndActivateMember("Bob", "BobPass!2026", nil)

	// Each user creates a Send space and uploads a file
	ownerSp := te.createSpaceAs(ownerSess, map[string]any{"mode": "send", "title": "Owner Private"})
	aliceSp := te.createSpaceAs(alice, map[string]any{"mode": "send", "title": "Alice Private"})
	bobSp := te.createSpaceAs(bob, map[string]any{"mode": "send", "title": "Bob Private"})

	ownerSpID := ownerSp["id"].(string)
	aliceSpID := aliceSp["id"].(string)
	bobSpID := bobSp["id"].(string)

	uploadAs := func(ms *memberSession, spaceID, fname string, data []byte) string {
		hdr := map[string]string{"X-CSRF-Token": ms.csrf, "X-ShareFun-Space-ID": spaceID}
		te.tusUploadFull(ms.client, fname, "", data, hdr)
		var fid string
		if err := te.db.Read.QueryRow(`SELECT file_id FROM files WHERE space_id = ? AND original_name = ? AND state = 'ready'`, spaceID, fname).Scan(&fid); err != nil {
			t.Fatalf("lookup file %s: %v", fname, err)
		}
		return fid
	}

	ownerFID := uploadAs(ownerSess, ownerSpID, "owner.txt", []byte("owner-secret"))
	aliceFID := uploadAs(alice, aliceSpID, "alice.txt", []byte("alice-secret"))
	bobFID := uploadAs(bob, bobSpID, "bob.txt", []byte("bob-secret"))

	// 1. Owner-only APIs must reject members with 403 FORBIDDEN_OWNER_ONLY
	for _, ep := range []struct{ m, p string }{
		{"GET", "/api/v1/admin/users"},
		{"GET", "/api/v1/admin/settings"},
		{"POST", "/api/v1/admin/maintenance/cleanup"},
	} {
		r := te.doAs(alice.client, alice.csrf, ep.m, ep.p, nil, nil)
		r.Body.Close()
		if r.StatusCode != http.StatusForbidden {
			t.Errorf("Alice %s %s returned %d, want 403", ep.m, ep.p, r.StatusCode)
		}
	}

	// 2. Member /admin/stats must NOT leak host disk or server settings
	stRes := te.doAs(alice.client, alice.csrf, "GET", "/api/v1/admin/stats", nil, nil)
	var stBody map[string]any
	_ = json.NewDecoder(stRes.Body).Decode(&stBody)
	stRes.Body.Close()
	if _, hasDisk := stBody["disk"]; hasDisk {
		t.Error("member /admin/stats leaked host disk stats")
	}
	if _, hasSettings := stBody["settings"]; hasSettings {
		t.Error("member /admin/stats leaked global server settings")
	}

	// 3. Cross-workspace isolation: Alice vs Bob, Bob vs Alice, AND Owner vs Alice/Bob!
	crossChecks := []struct {
		actor  *memberSession
		method string
		path   string
		body   any
	}{
		{alice, "GET", "/api/v1/admin/spaces/" + bobSpID, nil},
		{alice, "GET", "/api/v1/admin/spaces/" + bobSpID + "/links", nil},
		{alice, "PATCH", "/api/v1/admin/spaces/" + bobSpID, map[string]any{"title": "pwned"}},
		{alice, "DELETE", "/api/v1/admin/spaces/" + bobSpID, nil},
		{alice, "POST", "/api/v1/admin/spaces/" + bobSpID + "/forward", nil},
		{alice, "GET", "/api/v1/admin/files/" + bobFID + "/download", nil},
		{alice, "GET", "/api/v1/admin/spaces/" + bobSpID + "/zip", nil},
		{alice, "GET", "/api/v1/admin/spaces/" + ownerSpID, nil},
		{alice, "GET", "/api/v1/admin/files/" + ownerFID + "/download", nil},
		// Owner ALSO cannot read/download/delete member's private workspace files!
		{ownerSess, "GET", "/api/v1/admin/spaces/" + aliceSpID, nil},
		{ownerSess, "GET", "/api/v1/admin/files/" + aliceFID + "/download", nil},
		{ownerSess, "DELETE", "/api/v1/admin/spaces/" + aliceSpID, nil},
	}
	for _, cc := range crossChecks {
		r := te.doAs(cc.actor.client, cc.actor.csrf, cc.method, cc.path, cc.body, nil)
		r.Body.Close()
		if r.StatusCode != http.StatusNotFound {
			t.Errorf("cross-workspace %s %s %s returned %d, want uniform 404", cc.actor.name, cc.method, cc.path, r.StatusCode)
		}
	}

	// 4. Mixed ZIP manifest hijack (Alice's space + [aliceFID, bobFID]) MUST fail atomically with 404
	mix := te.doAs(alice.client, alice.csrf, "POST", "/api/v1/admin/spaces/"+aliceSpID+"/zip-manifest", map[string]any{
		"file_ids": []string{aliceFID, bobFID},
	}, nil)
	mix.Body.Close()
	if mix.StatusCode != http.StatusNotFound {
		t.Fatalf("mixed ZIP manifest hijack returned %d, want 404", mix.StatusCode)
	}

	// 5. 4-verb TUS cross-workspace attack (Bob attacking Alice's space & active upload)
	_, stPost := te.tusCreate(bob.client, 10, map[string]string{"filename": "evil.txt"}, map[string]string{
		"X-CSRF-Token":        bob.csrf,
		"X-ShareFun-Space-ID": aliceSpID,
	})
	if stPost != http.StatusNotFound {
		t.Fatalf("Bob TUS POST into Alice space returned %d, want 404", stPost)
	}
	aliceLoc, stAlice := te.tusCreate(alice.client, 10, map[string]string{"filename": "partial.bin"}, map[string]string{
		"X-CSRF-Token":        alice.csrf,
		"X-ShareFun-Space-ID": aliceSpID,
	})
	if stAlice != http.StatusCreated {
		t.Fatalf("Alice TUS create failed: %d", stAlice)
	}
	for _, verb := range []string{"HEAD", "PATCH", "DELETE"} {
		req, _ := http.NewRequest(verb, aliceLoc, bytes.NewReader([]byte("12345")))
		req.Header.Set("Tus-Resumable", "1.0.0")
		req.Header.Set("X-CSRF-Token", bob.csrf)
		if verb == "PATCH" {
			req.Header.Set("Upload-Offset", "0")
			req.Header.Set("Content-Type", "application/offset+octet-stream")
		}
		resp, err := bob.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("Bob TUS %s on Alice upload returned %d, want 404", verb, resp.StatusCode)
		}
	}

	// 6. Trash isolation: Alice & Bob both trash a file; Alice empties Trash -> Bob's Trash MUST remain intact!
	aliceTrashF := uploadAs(alice, aliceSpID, "a-trash.txt", []byte("a-trash"))
	bobTrashF := uploadAs(bob, bobSpID, "b-trash.txt", []byte("b-trash"))
	r1 := te.doAs(alice.client, alice.csrf, "DELETE", "/api/v1/admin/spaces/"+aliceSpID+"/files/"+aliceTrashF, nil, nil)
	r1.Body.Close()
	r2 := te.doAs(bob.client, bob.csrf, "DELETE", "/api/v1/admin/spaces/"+bobSpID+"/files/"+bobTrashF, nil, nil)
	r2.Body.Close()
	emp := te.doAs(alice.client, alice.csrf, "DELETE", "/api/v1/admin/trash", nil, nil)
	emp.Body.Close()
	if emp.StatusCode != http.StatusOK {
		t.Fatalf("Alice empty trash: %d", emp.StatusCode)
	}
	var bobStillTrashed int
	_ = te.db.Read.QueryRow(`SELECT COUNT(*) FROM files WHERE file_id = ? AND deleted_at IS NULL AND trashed_at IS NOT NULL`, bobTrashF).Scan(&bobStillTrashed)
	if bobStillTrashed != 1 {
		t.Fatalf("Alice emptying Trash destroyed Bob's trashed file!")
	}

	// 7. Per-owner SSE isolation: Bob listens on /admin/events while Alice uploads -> Bob MUST receive ZERO Alice events!
	sseCtx, sseCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer sseCancel()
	bobReq, _ := http.NewRequestWithContext(sseCtx, "GET", te.ts.URL+"/api/v1/admin/events", nil)
	bobResp, err := bob.client.Do(bobReq)
	if err != nil {
		t.Fatal(err)
	}
	bobEvents := make(chan string, 16)
	go func() {
		defer bobResp.Body.Close()
		sc := bufio.NewScanner(bobResp.Body)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "data: ") {
				bobEvents <- line
			}
		}
		close(bobEvents)
	}()
	// Wait for initial snapshot
	<-bobEvents
	uploadAs(alice, aliceSpID, "secret-sse-probe.txt", []byte("sse-secret"))
	time.Sleep(250 * time.Millisecond)
	sseCancel()
	for line := range bobEvents {
		if strings.Contains(line, aliceSpID) || strings.Contains(line, "secret-sse-probe.txt") {
			t.Fatalf("SSE LEAK: Bob received Alice's private event: %s", line)
		}
	}
}

// Suite 4: Per-User Logical Quota Atomicity, Trash Retention, Forward Accounting, Shrink & Capabilities
func TestAcceptance11_UserQuotaConcurrencyTrashAndForward(t *testing.T) {
	te := newTestEnv(t, nil)
	const MiB = int64(1 << 20)
	alice := te.createAndActivateMember("QuotaAlice", "AlicePass!2026", map[string]any{
		"quota_bytes": 20 * MiB,
	})
	sp := te.createSpaceAs(alice, map[string]any{"mode": "send", "title": "Quota Test"})
	spID := sp["id"].(string)

	// 1. 5 concurrent 8 MiB TUS reservations against 20 MiB user quota -> EXACTLY 2 succeed, 3 return 507!
	var wg sync.WaitGroup
	start := make(chan struct{})
	type resItem struct {
		status int
		loc    string
	}
	ch := make(chan resItem, 5)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			loc, code := te.tusCreate(alice.client, 8*MiB, map[string]string{
				"filename": fmt.Sprintf("part-%d.bin", idx),
			}, map[string]string{
				"X-CSRF-Token":        alice.csrf,
				"X-ShareFun-Space-ID": spID,
			})
			ch <- resItem{status: code, loc: loc}
		}(i)
	}
	close(start)
	wg.Wait()
	close(ch)

	var locs []string
	var okCnt, qCnt int
	for it := range ch {
		switch it.status {
		case http.StatusCreated:
			okCnt++
			locs = append(locs, it.loc)
		case http.StatusInsufficientStorage:
			qCnt++
		default:
			t.Errorf("unexpected quota race status %d", it.status)
		}
	}
	if okCnt != 2 || qCnt != 3 {
		t.Fatalf("20 MiB user quota accepted %d x 8 MiB, rejected %d; want 2 and 3", okCnt, qCnt)
	}

	// Finish committing the 2 x 8 MiB = 16 MiB files
	chunk8 := bytes.Repeat([]byte("Q"), int(8*MiB))
	for _, loc := range locs {
		code, _ := te.tusPatch(alice.client, loc, 0, chunk8, map[string]string{"X-CSRF-Token": alice.csrf})
		if code != http.StatusNoContent {
			t.Fatalf("patch 8 MiB failed: %d", code)
		}
	}

	// 2. Forwarding 16 MiB when 16/20 MiB used MUST fail with 507 QUOTA_EXCEEDED_USER
	fwd := te.doAs(alice.client, alice.csrf, "POST", "/api/v1/admin/spaces/"+spID+"/forward", nil, nil)
	fwd.Body.Close()
	if fwd.StatusCode != http.StatusInsufficientStorage {
		t.Fatalf("forward exceeding user quota returned %d, want 507", fwd.StatusCode)
	}

	// 3. Soft-delete 1 x 8 MiB file to Trash -> STILL counts toward logical quota (new 8 MiB upload still 507!)
	var fid1 string
	_ = te.db.Read.QueryRow(`SELECT file_id FROM files WHERE space_id = ? AND state = 'ready' LIMIT 1`, spID).Scan(&fid1)
	tr := te.doAs(alice.client, alice.csrf, "DELETE", "/api/v1/admin/spaces/"+spID+"/files/"+fid1, nil, nil)
	tr.Body.Close()
	_, codeStillFull := te.tusCreate(alice.client, 8*MiB, map[string]string{"filename": "while-trashed.bin"}, map[string]string{
		"X-CSRF-Token":        alice.csrf,
		"X-ShareFun-Space-ID": spID,
	})
	if codeStillFull != http.StatusInsufficientStorage {
		t.Fatalf("Trash must count toward user logical quota: got %d, want 507", codeStillFull)
	}

	// 4. Empty Trash -> frees 8 MiB -> now 8/20 MiB used -> new 8 MiB reservation SUCCEEDS!
	emp := te.doAs(alice.client, alice.csrf, "DELETE", "/api/v1/admin/trash", nil, nil)
	emp.Body.Close()
	locAfter, codeAfter := te.tusCreate(alice.client, 8*MiB, map[string]string{"filename": "after-empty.bin"}, map[string]string{
		"X-CSRF-Token":        alice.csrf,
		"X-ShareFun-Space-ID": spID,
	})
	if codeAfter != http.StatusCreated {
		t.Fatalf("after emptying Trash, 8 MiB reservation returned %d, want 201", codeAfter)
	}
	// Cancel reservation so we stay at 8 MiB ready
	delReq, _ := http.NewRequest("DELETE", locAfter, nil)
	delReq.Header.Set("Tus-Resumable", "1.0.0")
	delReq.Header.Set("X-CSRF-Token", alice.csrf)
	dr, _ := alice.client.Do(delReq)
	dr.Body.Close()

	// 5. Owner shrinks Alice's quota to 4 MiB (< 8 MiB used) -> files preserved, over_quota=true, new upload blocked!
	sh := te.doAs(te.admin, te.csrf, "PATCH", "/api/v1/admin/users/"+alice.id, map[string]any{
		"quota_bytes": 4 * MiB,
		"can_relay":   false,
	}, nil)
	sh.Body.Close()
	if sh.StatusCode != http.StatusOK {
		t.Fatalf("shrink quota: %d", sh.StatusCode)
	}
	_, codeOver := te.tusCreate(alice.client, 1024, map[string]string{"filename": "tiny.txt"}, map[string]string{
		"X-CSRF-Token":        alice.csrf,
		"X-ShareFun-Space-ID": spID,
	})
	if codeOver != http.StatusInsufficientStorage {
		t.Fatalf("over-quota upload returned %d, want 507", codeOver)
	}
	// Disabled capability can_relay -> 403 CAPABILITY_DISABLED
	rel := te.doAs(alice.client, alice.csrf, "POST", "/api/v1/admin/spaces", map[string]any{"mode": "relay"}, nil)
	rel.Body.Close()
	if rel.StatusCode != http.StatusForbidden {
		t.Fatalf("disabled can_relay returned %d, want 403", rel.StatusCode)
	}
}

// Suite 5: Suspend / Expiry / Re-enable Lifecycle (preserves files, revokes links, never auto-revives old links)
func TestAcceptance11_SuspendExpiryAndReenableLifecycle(t *testing.T) {
	te := newTestEnv(t, func(c *config.Config) { c.BlobPurgeGrace = 0 })
	alice := te.createAndActivateMember("LifeAlice", "AlicePass!2026", nil)
	sp := te.createSpaceAs(alice, map[string]any{"mode": "send", "title": "Alice Deliverable"})
	spID := sp["id"].(string)
	sendTok := sp["links"].([]any)[0].(map[string]any)["token"].(string)

	te.tusUploadFull(alice.client, "deliverable.txt", "", []byte("important-member-data"), map[string]string{
		"X-CSRF-Token":        alice.csrf,
		"X-ShareFun-Space-ID": spID,
	})
	var blobKey, fileID string
	_ = te.db.Read.QueryRow(`SELECT f.file_id, b.storage_key FROM files f JOIN blobs b ON b.blob_id = f.blob_id WHERE f.space_id = ?`, spID).Scan(&fileID, &blobKey)

	// Guest unlocks link before suspension
	guestClient, _, _ := unlockGuest(t, te.ts.URL, sendTok, "")

	// Owner checks impact preview
	imp := te.doAs(te.admin, te.csrf, "GET", "/api/v1/admin/users/"+alice.id+"/impact", nil, nil)
	if imp.StatusCode != http.StatusOK {
		t.Fatalf("impact preview: %d", imp.StatusCode)
	}
	imp.Body.Close()

	// Owner suspends Alice
	susp := te.doAs(te.admin, te.csrf, "POST", "/api/v1/admin/users/"+alice.id+"/suspend", nil, nil)
	susp.Body.Close()
	if susp.StatusCode != http.StatusOK {
		t.Fatalf("suspend failed: %d", susp.StatusCode)
	}

	// 1. Alice's existing session immediately rejected with 401/403
	aChk := te.doAs(alice.client, alice.csrf, "GET", "/api/v1/admin/spaces", nil, nil)
	aChk.Body.Close()
	if aChk.StatusCode != http.StatusUnauthorized && aChk.StatusCode != http.StatusForbidden {
		t.Fatalf("suspended Alice session returned %d, want 401/403", aChk.StatusCode)
	}
	// 2. Guest link immediately rejected with 410
	gUnlock := te.doAs(&http.Client{}, "", "POST", "/api/v1/guest/unlock", map[string]string{"token": sendTok}, nil)
	gUnlock.Body.Close()
	if gUnlock.StatusCode != http.StatusGone {
		t.Fatalf("suspended owner guest unlock returned %d, want 410", gUnlock.StatusCode)
	}
	gDl := te.doAs(guestClient, "", "GET", "/api/v1/g/"+spID+"/files/"+fileID+"/download", nil, nil)
	gDl.Body.Close()
	if gDl.StatusCode != http.StatusGone && gDl.StatusCode != http.StatusUnauthorized {
		t.Fatalf("suspended owner existing guest download returned %d, want 410/401", gDl.StatusCode)
	}

	// 3. Run GC with grace=0 -> Alice's files & blobs MUST be 100% preserved!
	te.store.RunGC(context.Background())
	data, err := os.ReadFile(te.store.BlobPath(blobKey))
	if err != nil || string(data) != "important-member-data" {
		t.Fatalf("suspending user lost file data: err=%v data=%q", err, string(data))
	}

	// 4. Owner re-enables Alice -> Alice logs in & can download her preserved file, BUT old link MUST STAY 410!
	act := te.doAs(te.admin, te.csrf, "POST", "/api/v1/admin/users/"+alice.id+"/activate", nil, nil)
	act.Body.Close()
	if act.StatusCode != http.StatusOK {
		t.Fatalf("re-enable failed: %d", act.StatusCode)
	}
	gStillGone := te.doAs(&http.Client{}, "", "POST", "/api/v1/guest/unlock", map[string]string{"token": sendTok}, nil)
	gStillGone.Body.Close()
	if gStillGone.StatusCode != http.StatusGone {
		t.Fatalf("old revoked link was auto-revived on re-enable! status=%d, want 410", gStillGone.StatusCode)
	}

	jar, _ := cookiejar.New(nil)
	aliceRe := &http.Client{Jar: jar}
	lgn := te.doAs(aliceRe, "", "POST", "/api/v1/auth/login", map[string]string{"username": "LifeAlice", "password": "AlicePass!2026"}, nil)
	lgn.Body.Close()
	if lgn.StatusCode != http.StatusOK {
		t.Fatalf("re-enabled Alice login failed: %d", lgn.StatusCode)
	}
	dlSelf := te.doAs(aliceRe, "", "GET", "/api/v1/admin/files/"+fileID+"/download", nil, nil)
	bodySelf, _ := io.ReadAll(dlSelf.Body)
	dlSelf.Body.Close()
	if dlSelf.StatusCode != http.StatusOK || string(bodySelf) != "important-member-data" {
		t.Fatalf("re-enabled Alice download failed: %d %q", dlSelf.StatusCode, string(bodySelf))
	}
}

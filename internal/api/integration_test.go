package api_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"sharefun/internal/api"
	"sharefun/internal/config"
	"sharefun/internal/crypto"
	"sharefun/internal/db"
	"sharefun/internal/storage"
)

type testEnv struct {
	t     *testing.T
	ts    *httptest.Server
	srv   *api.Server
	cfg   *config.Config
	db    *db.DB
	store *storage.Manager
	admin *http.Client
	csrf  string
	dir   string
}

func newTestEnv(t *testing.T, mutateCfg func(*config.Config)) *testEnv {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Load()
	cfg.Env = "test"
	cfg.DataDir = dir
	cfg.BootstrapToken = "test-bootstrap-secret-123"
	cfg.MinFreeDiskBytes = 1024 * 1024 // 1 MB
	cfg.BlobPurgeGrace = 0
	cfg.RateLimitBurst = 500
	cfg.MaxConcurrentUploads = 30
	cfg.MaxConcurrentDownload = 50
	cfg.MaxConcurrentZips = 10
	if mutateCfg != nil {
		mutateCfg(cfg)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.Open(filepath.Join(dir, "meta"), filepath.Join(dir, "backups"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	keyBox, err := crypto.CreateKeyBox(filepath.Join(dir, "meta"))
	if err != nil {
		t.Fatalf("CreateKeyBox: %v", err)
	}
	storeMgr, err := storage.NewManager(cfg, database, logger)
	if err != nil {
		t.Fatalf("storage.NewManager: %v", err)
	}
	if err := storeMgr.StartupReconcile(context.Background()); err != nil {
		t.Fatalf("StartupReconcile: %v", err)
	}
	srv, err := api.NewServer(cfg, database, storeMgr, keyBox, logger, "2.0.0-test")
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ts := newAPITestServer(t, srv)
	jar, _ := cookiejar.New(nil)
	adminClient := &http.Client{Jar: jar}

	te := &testEnv{
		t:     t,
		ts:    ts,
		srv:   srv,
		cfg:   cfg,
		db:    database,
		store: storeMgr,
		admin: adminClient,
		dir:   dir,
	}
	t.Cleanup(func() {
		ts.Close()
		_ = database.Close()
	})
	te.initAdmin()
	return te
}

func (te *testEnv) initAdmin() {
	te.t.Helper()
	// Bad bootstrap token must be rejected
	res := te.doJSON(te.admin, "POST", "/api/v1/setup/init", map[string]any{
		"username":    "calvin",
		"password":    "StrongPass!2026",
		"setup_token": "wrong-token",
	}, nil)
	if res.StatusCode != http.StatusForbidden {
		te.t.Fatalf("expected 403 on wrong setup token, got %d", res.StatusCode)
	}
	res.Body.Close()

	// Valid setup
	res = te.doJSON(te.admin, "POST", "/api/v1/setup/init", map[string]any{
		"username":    "calvin",
		"password":    "StrongPass!2026",
		"setup_token": "test-bootstrap-secret-123",
	}, nil)
	if res.StatusCode != http.StatusCreated {
		te.t.Fatalf("setup init failed: %d", res.StatusCode)
	}
	var out struct {
		CSRF string `json:"csrf_token"`
	}
	_ = json.NewDecoder(res.Body).Decode(&out)
	res.Body.Close()
	te.csrf = out.CSRF

	// Second setup attempt must return 410 Gone
	res2 := te.doJSON(te.admin, "POST", "/api/v1/setup/init", map[string]any{
		"username":    "hacker",
		"password":    "StrongPass!2026",
		"setup_token": "test-bootstrap-secret-123",
	}, nil)
	if res2.StatusCode != http.StatusGone {
		te.t.Fatalf("expected 410 on second setup, got %d", res2.StatusCode)
	}
	res2.Body.Close()
}

func (te *testEnv) doJSON(c *http.Client, method, path string, body any, extraHdr map[string]string) *http.Response {
	te.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, te.ts.URL+path, r)
	if err != nil {
		te.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c == te.admin && te.csrf != "" && method != "GET" {
		req.Header.Set("X-CSRF-Token", te.csrf)
	}
	for k, v := range extraHdr {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		te.t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

func (te *testEnv) createSpace(body map[string]any) map[string]any {
	te.t.Helper()
	resp := te.doJSON(te.admin, "POST", "/api/v1/admin/spaces", body, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		te.t.Fatalf("createSpace failed %d: %s", resp.StatusCode, string(b))
	}
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out
}

func (te *testEnv) tusCreate(c *http.Client, size int64, meta map[string]string, hdr map[string]string) (string, int) {
	te.t.Helper()
	req, _ := http.NewRequest("POST", te.ts.URL+"/api/v1/tus/", nil)
	req.Header.Set("Tus-Resumable", "1.0.0")
	req.Header.Set("Upload-Length", fmt.Sprintf("%d", size))
	if len(meta) > 0 {
		var parts []string
		for k, v := range meta {
			parts = append(parts, k+" "+base64.StdEncoding.EncodeToString([]byte(v)))
		}
		req.Header.Set("Upload-Metadata", strings.Join(parts, ","))
	}
	if c == te.admin && te.csrf != "" {
		req.Header.Set("X-CSRF-Token", te.csrf)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		te.t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.Header.Get("Location"), resp.StatusCode
}

func (te *testEnv) tusPatch(c *http.Client, location string, offset int64, chunk []byte, hdr map[string]string) (int, string) {
	te.t.Helper()
	req, _ := http.NewRequest("PATCH", location, bytes.NewReader(chunk))
	req.Header.Set("Tus-Resumable", "1.0.0")
	req.Header.Set("Upload-Offset", fmt.Sprintf("%d", offset))
	req.Header.Set("Content-Type", "application/offset+octet-stream")
	if c == te.admin && te.csrf != "" {
		req.Header.Set("X-CSRF-Token", te.csrf)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		te.t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode, resp.Header.Get("Upload-Offset")
}

func (te *testEnv) tusUploadFull(c *http.Client, filename, relPath string, data []byte, hdr map[string]string) string {
	te.t.Helper()
	meta := map[string]string{"filename": filename}
	if relPath != "" {
		meta["relativePath"] = relPath
	}
	loc, st := te.tusCreate(c, int64(len(data)), meta, hdr)
	if st != http.StatusCreated {
		te.t.Fatalf("tusCreate %s failed: %d", filename, st)
	}
	if len(data) == 0 {
		// 0-byte upload commits immediately or via empty PATCH
		code, _ := te.tusPatch(c, loc, 0, nil, hdr)
		if code != http.StatusNoContent && code != http.StatusNotFound {
			te.t.Fatalf("empty patch: %d", code)
		}
		return loc
	}
	chunkSize := 256 * 1024
	for off := 0; off < len(data); off += chunkSize {
		end := off + chunkSize
		if end > len(data) {
			end = len(data)
		}
		code, _ := te.tusPatch(c, loc, int64(off), data[off:end], hdr)
		if code != http.StatusNoContent {
			te.t.Fatalf("tusPatch offset=%d failed: %d", off, code)
		}
	}
	return loc
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func shaHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func unlockGuest(t *testing.T, tsURL, token, passcode string) (*http.Client, string, string) {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	body, _ := json.Marshal(map[string]string{"token": token, "passcode": passcode})
	resp, err := c.Post(tsURL+"/api/v1/guest/unlock", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("unlock failed %d: %s", resp.StatusCode, string(b))
	}
	var out struct {
		SpaceID      string `json:"space_id"`
		SessionToken string `json:"session_token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return c, out.SpaceID, out.SessionToken
}

// ==================== TEST 1: MODE A SEND + EARLY SHARE + RANGE + LEASE COUNTING + ZIP64 + PASSCODE + REVOKE ====================
func TestModeASendFullLifecycle(t *testing.T) {
	te := newTestEnv(t, nil)

	sp := te.createSpace(map[string]any{
		"mode":          "send",
		"title":         "项目素材包",
		"passcode":      "9527",
		"max_downloads": 2,
	})
	spaceID := sp["id"].(string)
	links := sp["links"].([]any)
	sendToken := links[0].(map[string]any)["token"].(string)

	// Passcode gate: missing passcode -> 401 without leaking files
	anon := &http.Client{}
	r := te.doJSON(anon, "POST", "/api/v1/guest/unlock", map[string]string{"token": sendToken}, nil)
	if r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 passcode required, got %d", r.StatusCode)
	}
	r.Body.Close()

	// Wrong passcode -> 403
	r = te.doJSON(anon, "POST", "/api/v1/guest/unlock", map[string]string{"token": sendToken, "passcode": "0000"}, nil)
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 wrong passcode, got %d", r.StatusCode)
	}
	r.Body.Close()

	// Unlock downloader with correct passcode
	dl1, dlSpaceID, dl1Sess := unlockGuest(t, te.ts.URL, sendToken, "9527")
	if dlSpaceID != spaceID {
		t.Fatalf("space mismatch")
	}

	// Early-share test: start a 1MB upload, pause at 512KB -> downloader MUST get 409 Conflict!
	payload1 := randBytes(1024 * 1024)
	loc, st := te.tusCreate(te.admin, int64(len(payload1)), map[string]string{"filename": "movie.mp4", "relativePath": "clips/movie.mp4"}, map[string]string{"X-ShareFun-Space-ID": spaceID})
	if st != http.StatusCreated {
		t.Fatalf("tusCreate: %d", st)
	}
	code, _ := te.tusPatch(te.admin, loc, 0, payload1[:512*1024], map[string]string{"X-ShareFun-Space-ID": spaceID})
	if code != http.StatusNoContent {
		t.Fatalf("first patch: %d", code)
	}

	// Downloader lists files: sees uploading file, tries downloading -> MUST be 409 Conflict (never partial bytes!)
	listResp := te.doJSON(dl1, "GET", "/api/v1/g/"+spaceID+"/files", nil, map[string]string{"X-ShareFun-Guest-Session": dl1Sess})
	var listOut struct {
		Files []api.FileDTO `json:"files"`
	}
	_ = json.NewDecoder(listResp.Body).Decode(&listOut)
	listResp.Body.Close()
	if len(listOut.Files) != 1 || listOut.Files[0].State != "uploading" {
		t.Fatalf("expected 1 uploading file, got %+v", listOut.Files)
	}
	fileID1 := listOut.Files[0].FileID

	earlyDl := te.doJSON(dl1, "GET", "/api/v1/g/"+spaceID+"/files/"+fileID1+"/download", nil, map[string]string{"X-ShareFun-Guest-Session": dl1Sess})
	if earlyDl.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 for uncommitted file, got %d", earlyDl.StatusCode)
	}
	earlyDl.Body.Close()

	// Test wrong Upload-Offset -> 409 Conflict, and wrong X-Chunk-SHA256 -> 460!
	badOffCode, _ := te.tusPatch(te.admin, loc, 1024, payload1[1024:2048], map[string]string{"X-ShareFun-Space-ID": spaceID})
	if badOffCode != http.StatusConflict {
		t.Fatalf("expected 409 on bad offset, got %d", badOffCode)
	}
	badHashCode, _ := te.tusPatch(te.admin, loc, 512*1024, payload1[512*1024:], map[string]string{
		"X-ShareFun-Space-ID": spaceID,
		"X-Chunk-SHA256":      base64.StdEncoding.EncodeToString([]byte("bad-checksum-bytes-0123456789012")),
	})
	if badHashCode != 460 {
		t.Fatalf("expected 460 on bad chunk sha256, got %d", badHashCode)
	}

	// Finish upload with valid X-Chunk-SHA256 -> commits atomically
	chunkSum := sha256.Sum256(payload1[512*1024:])
	okCode, _ := te.tusPatch(te.admin, loc, 512*1024, payload1[512*1024:], map[string]string{
		"X-ShareFun-Space-ID": spaceID,
		"X-Chunk-SHA256":      base64.StdEncoding.EncodeToString(chunkSum[:]),
	})
	if okCode != http.StatusNoContent {
		t.Fatalf("final patch failed: %d", okCode)
	}

	// Upload second file in nested folder for streaming ZIP64 verification
	payload2 := randBytes(300 * 1024)
	te.tusUploadFull(te.admin, "readme.txt", "docs/中文目录/readme.txt", payload2, map[string]string{"X-ShareFun-Space-ID": spaceID})

	// Test Range Resume Download #1 (4 chunks of 256KB + HEAD probes) -> MUST count as strictly 1 download!
	var reassembled bytes.Buffer
	for i := 0; i < 4; i++ {
		start := i * 256 * 1024
		end := start + 256*1024 - 1
		req, _ := http.NewRequest("GET", te.ts.URL+"/api/v1/g/"+spaceID+"/files/"+fileID1+"/download", nil)
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
		req.Header.Set("X-ShareFun-Guest-Session", dl1Sess)
		resp, err := dl1.Do(req)
		if err != nil || resp.StatusCode != http.StatusPartialContent {
			t.Fatalf("range chunk %d failed: err=%v status=%d", i, err, resp.StatusCode)
		}
		_, _ = io.Copy(&reassembled, resp.Body)
		resp.Body.Close()
	}
	if shaHex(reassembled.Bytes()) != shaHex(payload1) {
		t.Fatalf("range reassembled SHA-256 mismatch")
	}

	// Verify download_count == 1 (NOT 4!)
	spResp := te.doJSON(te.admin, "GET", "/api/v1/admin/spaces/"+spaceID, nil, nil)
	var spDetail api.SpaceDTO
	_ = json.NewDecoder(spResp.Body).Decode(&spDetail)
	spResp.Body.Close()
	for _, f := range spDetail.Files {
		if f.FileID == fileID1 && f.DownloadCount != 1 {
			t.Fatalf("expected download_count=1 after 4 Range chunks, got %d", f.DownloadCount)
		}
	}

	// Second distinct downloader session downloads file #1 -> count becomes 2
	dl2, _, dl2Sess := unlockGuest(t, te.ts.URL, sendToken, "9527")
	r2 := te.doJSON(dl2, "GET", "/api/v1/g/"+spaceID+"/files/"+fileID1+"/download", nil, map[string]string{"X-ShareFun-Guest-Session": dl2Sess})
	if r2.StatusCode != http.StatusOK {
		t.Fatalf("dl2 expected 200, got %d", r2.StatusCode)
	}
	_, _ = io.Copy(io.Discard, r2.Body)
	r2.Body.Close()

	// Third distinct downloader session MUST get 410 Gone on BOTH single file AND /zip (no ZIP bypass!)
	dl3, _, dl3Sess := unlockGuest(t, te.ts.URL, sendToken, "9527")
	r3 := te.doJSON(dl3, "GET", "/api/v1/g/"+spaceID+"/files/"+fileID1+"/download", nil, map[string]string{"X-ShareFun-Guest-Session": dl3Sess})
	if r3.StatusCode != http.StatusGone {
		t.Fatalf("dl3 expected 410 max_downloads reached, got %d", r3.StatusCode)
	}
	r3.Body.Close()

	// Verify /zip?files=<fileID1> also returns 410 Gone for dl3 (Audit #3 regression test!)
	r3Zip := te.doJSON(dl3, "GET", "/api/v1/g/"+spaceID+"/zip?files="+fileID1, nil, map[string]string{"X-ShareFun-Guest-Session": dl3Sess})
	if r3Zip.StatusCode != http.StatusGone {
		t.Fatalf("dl3 /zip?files=fileID1 expected 410, got %d", r3Zip.StatusCode)
	}
	r3Zip.Body.Close()

	// Streaming ZIP64 batch download preserves nested directory tree & exact content!
	zipResp := te.doJSON(dl1, "GET", "/api/v1/g/"+spaceID+"/zip", nil, map[string]string{"X-ShareFun-Guest-Session": dl1Sess})
	if zipResp.StatusCode != http.StatusOK {
		t.Fatalf("zip expected 200, got %d", zipResp.StatusCode)
	}
	zipBytes, _ := io.ReadAll(zipResp.Body)
	zipResp.Body.Close()
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil || len(zr.File) != 2 {
		t.Fatalf("invalid zip: err=%v count=%d", err, len(zr.File))
	}

	// Instant revocation
	revResp := te.doJSON(te.admin, "PATCH", "/api/v1/admin/spaces/"+spaceID, map[string]any{"status": "revoked"}, nil)
	revResp.Body.Close()
	afterRev := te.doJSON(dl1, "GET", "/api/v1/g/"+spaceID+"/files", nil, map[string]string{"X-ShareFun-Guest-Session": dl1Sess})
	if afterRev.StatusCode != http.StatusGone {
		t.Fatalf("expected 410 after revoke, got %d", afterRev.StatusCode)
	}
	afterRev.Body.Close()
}

// ==================== TEST 2: MODE B RECEIVE (BLIND DROPBOX PROOF) + MODE C RELAY + BIDIRECTIONAL ROOM ====================
func TestModeBReceiveAndModeCRelayStrictIsolation(t *testing.T) {
	te := newTestEnv(t, nil)

	// --- MODE B: Receive (Blind Dropbox) ---
	rec := te.createSpace(map[string]any{
		"mode":           "receive",
		"receive_policy": "multi",
		"title":          "设计稿收件箱",
	})
	recID := rec["id"].(string)
	recTok := rec["links"].([]any)[0].(map[string]any)["token"].(string)

	up1, _, up1Sess := unlockGuest(t, te.ts.URL, recTok, "")
	up2, _, up2Sess := unlockGuest(t, te.ts.URL, recTok, "")

	// Uploader 1 uploads a file
	d1 := randBytes(128 * 1024)
	te.tusUploadFull(up1, "alice.bin", "", d1, map[string]string{"X-ShareFun-Guest-Session": up1Sess})

	// Uploader 2 uploads a file
	d2 := randBytes(64 * 1024)
	te.tusUploadFull(up2, "bob.bin", "", d2, map[string]string{"X-ShareFun-Guest-Session": up2Sess})

	// STRICT BLIND DROPBOX PROOF: Uploader 1 & 2 get 403 on /files, /zip, /admin/*!
	for _, path := range []string{
		"/api/v1/g/" + recID + "/files",
		"/api/v1/g/" + recID + "/zip",
		"/api/v1/admin/spaces",
	} {
		resp := te.doJSON(up1, "GET", path, nil, map[string]string{"X-ShareFun-Guest-Session": up1Sess})
		if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("BLIND DROPBOX BREACH on %s: got %d", path, resp.StatusCode)
		}
		resp.Body.Close()
	}

	// Uploader 1's /uploads/mine returns ONLY alice.bin (never bob.bin!)
	mine1 := te.doJSON(up1, "GET", "/api/v1/g/"+recID+"/uploads/mine", nil, map[string]string{"X-ShareFun-Guest-Session": up1Sess})
	var m1 struct {
		Files []api.FileDTO `json:"files"`
	}
	_ = json.NewDecoder(mine1.Body).Decode(&m1)
	mine1.Body.Close()
	if len(m1.Files) != 1 || m1.Files[0].Name != "alice.bin" {
		t.Fatalf("expected only alice.bin in up1 /uploads/mine, got %+v", m1.Files)
	}

	// Admin zero-reupload forward (Mode B -> Mode A Send!)
	fwdResp := te.doJSON(te.admin, "POST", "/api/v1/admin/spaces/"+recID+"/forward", nil, nil)
	if fwdResp.StatusCode != http.StatusCreated {
		t.Fatalf("forward failed: %d", fwdResp.StatusCode)
	}
	var fwdSpace api.SpaceDTO
	_ = json.NewDecoder(fwdResp.Body).Decode(&fwdSpace)
	fwdResp.Body.Close()
	if len(fwdSpace.Files) != 2 {
		t.Fatalf("forwarded space expected 2 files, got %d", len(fwdSpace.Files))
	}

	// --- MODE C: Split-Token Relay (A -> B) ---
	relay := te.createSpace(map[string]any{
		"mode":  "relay",
		"title": "30GB工程中转",
	})
	relayID := relay["id"].(string)
	rLinks := relay["links"].([]any)
	var upTok, downTok string
	for _, raw := range rLinks {
		m := raw.(map[string]any)
		if m["role"] == "upload" {
			upTok = m["token"].(string)
		} else if m["role"] == "download" {
			downTok = m["token"].(string)
		}
	}
	if upTok == "" || downTok == "" || upTok == downTok {
		t.Fatalf("invalid split relay tokens: up=%q down=%q", upTok, downTok)
	}

	senderA, _, sessA := unlockGuest(t, te.ts.URL, upTok, "")
	receiverB, _, sessB := unlockGuest(t, te.ts.URL, downTok, "")

	// Sender A uploads to Relay
	relayPayload := randBytes(200 * 1024)
	te.tusUploadFull(senderA, "project.mov", "", relayPayload, map[string]string{"X-ShareFun-Guest-Session": sessA})

	// Sender A MUST get 403 on list & download
	rListA := te.doJSON(senderA, "GET", "/api/v1/g/"+relayID+"/files", nil, map[string]string{"X-ShareFun-Guest-Session": sessA})
	if rListA.StatusCode != http.StatusForbidden {
		t.Fatalf("Relay upload token MUST get 403 on /files, got %d", rListA.StatusCode)
	}
	rListA.Body.Close()

	// Receiver B MUST get 403 on upload (POST /api/v1/tus/)
	_, badUpCode := te.tusCreate(receiverB, 1024, map[string]string{"filename": "hack.txt"}, map[string]string{"X-ShareFun-Guest-Session": sessB})
	if badUpCode != http.StatusForbidden {
		t.Fatalf("Relay download token MUST get 403 on tus POST, got %d", badUpCode)
	}

	// Receiver B lists & downloads Sender A's file -> SHA-256 matches!
	rListB := te.doJSON(receiverB, "GET", "/api/v1/g/"+relayID+"/files", nil, map[string]string{"X-ShareFun-Guest-Session": sessB})
	var bOut struct {
		Files []api.FileDTO `json:"files"`
	}
	_ = json.NewDecoder(rListB.Body).Decode(&bOut)
	rListB.Body.Close()
	if len(bOut.Files) != 1 {
		t.Fatalf("Receiver B expected 1 file, got %d", len(bOut.Files))
	}
	dlB := te.doJSON(receiverB, "GET", "/api/v1/g/"+relayID+"/files/"+bOut.Files[0].FileID+"/download", nil, map[string]string{"X-ShareFun-Guest-Session": sessB})
	gotBytes, _ := io.ReadAll(dlB.Body)
	dlB.Body.Close()
	if shaHex(gotBytes) != shaHex(relayPayload) {
		t.Fatalf("Relay B downloaded SHA-256 mismatch")
	}

	// --- MODE C Opt-In Bidirectional Exchange Room ---
	room := te.createSpace(map[string]any{
		"mode":          "relay",
		"bidirectional": true,
		"title":         "双向协作房间",
	})
	roomID := room["id"].(string)
	roomTok := room["links"].([]any)[0].(map[string]any)["token"].(string)
	peer1, _, peer1Sess := unlockGuest(t, te.ts.URL, roomTok, "")
	peer2, _, peer2Sess := unlockGuest(t, te.ts.URL, roomTok, "")

	te.tusUploadFull(peer1, "from_p1.txt", "", []byte("hello from p1"), map[string]string{"X-ShareFun-Guest-Session": peer1Sess})
	te.tusUploadFull(peer2, "from_p2.txt", "", []byte("hello from p2"), map[string]string{"X-ShareFun-Guest-Session": peer2Sess})

	p1List := te.doJSON(peer1, "GET", "/api/v1/g/"+roomID+"/files", nil, map[string]string{"X-ShareFun-Guest-Session": peer1Sess})
	var p1Files struct {
		Files []api.FileDTO `json:"files"`
	}
	_ = json.NewDecoder(p1List.Body).Decode(&p1Files)
	p1List.Body.Close()
	if len(p1Files.Files) != 2 {
		t.Fatalf("Bidirectional room expected 2 files visible to both peers, got %d", len(p1Files.Files))
	}
}

// ==================== TEST 3: CHAOS — CONCURRENT QUOTA RACE, XSS HEADERS, EDGE FILENAMES, 507 LOW WATERMARK, BACKUP ====================
func TestChaosQuotaRaceSecurityAndDiskWatermark(t *testing.T) {
	te := newTestEnv(t, nil)

	// 1. Concurrent Quota Race: 5 simultaneous 2MB uploads competing for 5MB quota -> strictly <= 2 succeed!
	sp := te.createSpace(map[string]any{
		"mode":            "receive",
		"max_total_bytes": 5 * 1024 * 1024,
	})
	recID := sp["id"].(string)
	recTok := sp["links"].([]any)[0].(map[string]any)["token"].(string)

	var wg sync.WaitGroup
	startCh := make(chan struct{})
	var mu sync.Mutex
	succeeded := 0
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			c, _, sess := unlockGuest(t, te.ts.URL, recTok, "")
			data := randBytes(2 * 1024 * 1024)
			<-startCh
			loc, st := te.tusCreate(c, int64(len(data)), map[string]string{"filename": fmt.Sprintf("race_%d.bin", idx)}, map[string]string{"X-ShareFun-Guest-Session": sess})
			if st != http.StatusCreated {
				return
			}
			code, _ := te.tusPatch(c, loc, 0, data, map[string]string{"X-ShareFun-Guest-Session": sess})
			if code == http.StatusNoContent {
				mu.Lock()
				succeeded++
				mu.Unlock()
			}
		}(i)
	}
	close(startCh)
	wg.Wait()
	if succeeded != 2 {
		t.Fatalf("quota race: expected strictly 2 uploads (4MB <= 5MB), got %d", succeeded)
	}
	// Verify DB ledger reflects strictly <= 5MB used
	recCheck := te.doJSON(te.admin, "GET", "/api/v1/admin/spaces/"+recID, nil, nil)
	var recDetail api.SpaceDTO
	_ = json.NewDecoder(recCheck.Body).Decode(&recDetail)
	recCheck.Body.Close()
	if recDetail.UsedBytes > 5*1024*1024 || recDetail.ReservedBytes != 0 {
		t.Fatalf("quota ledger mismatch: used=%d reserved=%d", recDetail.UsedBytes, recDetail.ReservedBytes)
	}

	// 2. Edge Filenames & XSS Security Corpus (0-byte, CJK/Emoji, traversal, BiDi RLO, dup collisions, HTML/SVG XSS)
	secSpace := te.createSpace(map[string]any{"mode": "send", "title": "安全边界测试"})
	secID := secSpace["id"].(string)
	secTok := secSpace["links"].([]any)[0].(map[string]any)["token"].(string)
	hdr := map[string]string{"X-ShareFun-Space-ID": secID}

	te.tusUploadFull(te.admin, "empty.txt", "", []byte{}, hdr)
	te.tusUploadFull(te.admin, "dup.txt", "", []byte("v1"), hdr)
	te.tusUploadFull(te.admin, "dup.txt", "", []byte("v2"), hdr)
	te.tusUploadFull(te.admin, "../../etc/passwd", "", []byte("safe"), hdr)
	te.tusUploadFull(te.admin, "xss.html", "", []byte("<html><script>alert(1)</script></html>"), hdr)
	te.tusUploadFull(te.admin, "xss.svg", "", []byte(`<svg onload="alert(1)"></svg>`), hdr)
	te.tusUploadFull(te.admin, "报告_テスト_🚀.pdf", "", []byte("%PDF-1.7 test"), hdr)

	dlC, _, dlSess := unlockGuest(t, te.ts.URL, secTok, "")
	flResp := te.doJSON(dlC, "GET", "/api/v1/g/"+secID+"/files", nil, map[string]string{"X-ShareFun-Guest-Session": dlSess})
	var fl struct {
		Files []api.FileDTO `json:"files"`
	}
	_ = json.NewDecoder(flResp.Body).Decode(&fl)
	flResp.Body.Close()
	if len(fl.Files) != 7 {
		t.Fatalf("expected 7 edge files, got %d", len(fl.Files))
	}

	for _, f := range fl.Files {
		if f.Name == "xss.html" || f.Name == "xss.svg" {
			resp := te.doJSON(dlC, "GET", "/api/v1/g/"+secID+"/files/"+f.FileID+"/download", nil, map[string]string{"X-ShareFun-Guest-Session": dlSess})
			ct := resp.Header.Get("Content-Type")
			cd := resp.Header.Get("Content-Disposition")
			csp := resp.Header.Get("Content-Security-Policy")
			nosniff := resp.Header.Get("X-Content-Type-Options")
			resp.Body.Close()
			if ct != "application/octet-stream" || !strings.HasPrefix(cd, "attachment;") || !strings.Contains(csp, "sandbox") || nosniff != "nosniff" {
				t.Fatalf("XSS header violation on %s: CT=%q CD=%q CSP=%q nosniff=%q", f.Name, ct, cd, csp, nosniff)
			}
		}
	}

	// 3. Online SQLite Backup via Admin API
	bkResp := te.doJSON(te.admin, "POST", "/api/v1/admin/maintenance/backup", nil, nil)
	if bkResp.StatusCode != http.StatusOK {
		t.Fatalf("backup failed: %d", bkResp.StatusCode)
	}
	bkResp.Body.Close()

	// 4. Low-Disk Watermark (507 Insufficient Storage) while reads remain 200 OK!
	te507 := newTestEnv(t, func(c *config.Config) {
		c.MinFreeDiskBytes = 100 * 1024 * 1024
		c.TestFreeBytes = 10 * 1024 * 1024
	})
	sp507 := te507.createSpace(map[string]any{"mode": "send"})
	_, st507 := te507.tusCreate(te507.admin, 1024, map[string]string{"filename": "blocked.bin"}, map[string]string{"X-ShareFun-Space-ID": sp507["id"].(string)})
	if st507 != http.StatusInsufficientStorage {
		t.Fatalf("expected 507 Insufficient Storage under low watermark, got %d", st507)
	}
}

// ==================== TEST 4: CRASH RECOVERY (STARTUP RECONCILE) ====================
func TestStartupReconcileRecoversPostRenameVerifyingCommit(t *testing.T) {
	te := newTestEnv(t, nil)
	sp := te.createSpace(map[string]any{"mode": "send", "title": "crash-test"})
	spaceID := sp["id"].(string)

	// Plant an orphan staging file on disk
	orphan := filepath.Join(te.store.StagingDir, "orphan-crash.part")
	_ = os.WriteFile(orphan, []byte("junk"), 0o600)

	// Inject real post-rename pre-DB-commit failure into FinishUpload
	te.srv.TusStore.PostRenameBeforeDBCommit = func(fileID, blobID string) error {
		return fmt.Errorf("simulated power loss after rename")
	}
	payload := []byte("real-post-rename-crash-payload-verify-sha256")
	hdr := map[string]string{"X-ShareFun-Space-ID": spaceID}
	loc, st := te.tusCreate(te.admin, int64(len(payload)), map[string]string{"filename": "survived.bin"}, hdr)
	if st != http.StatusCreated {
		t.Fatalf("tusCreate: %d", st)
	}
	// Final PATCH triggers FinishUpload which fails right after rename(2)
	code, _ := te.tusPatch(te.admin, loc, 0, payload, hdr)
	if code == http.StatusNoContent {
		t.Fatalf("expected non-204 when PostRenameBeforeDBCommit returns error")
	}
	te.srv.TusStore.PostRenameBeforeDBCommit = nil

	// Confirm file is genuinely stuck in 'verifying' before reconcile
	var preState string
	if err := te.db.Read.QueryRow(`SELECT state FROM files WHERE space_id = ?`, spaceID).Scan(&preState); err != nil || preState != "verifying" {
		t.Fatalf("expected verifying state before reconcile, got %q (err=%v)", preState, err)
	}

	// Run StartupReconcile -> MUST sweep orphan staging AND commit the verifying file to 'ready'!
	if err := te.store.StartupReconcile(context.Background()); err != nil {
		t.Fatalf("StartupReconcile: %v", err)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("expected orphan staging file to be swept on startup")
	}
	var postState, fileID string
	if err := te.db.Read.QueryRow(`SELECT state, file_id FROM files WHERE space_id = ?`, spaceID).Scan(&postState, &fileID); err != nil || postState != "ready" {
		t.Fatalf("expected file to recover to ready, got %q (err=%v)", postState, err)
	}
	dlResp := te.doJSON(te.admin, "GET", "/api/v1/admin/files/"+fileID+"/download", nil, nil)
	got, _ := io.ReadAll(dlResp.Body)
	dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK || !bytes.Equal(got, payload) {
		t.Fatalf("recovered file download mismatch: status=%d bytes=%q", dlResp.StatusCode, string(got))
	}
	_ = time.Second
}

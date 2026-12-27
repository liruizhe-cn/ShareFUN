// ShareFUN 1.0 acceptance tests. Put beside internal/api/integration_test.go.
// Uses only this project's httptest instance and its temporary directory.
// These tests intentionally assert target behavior. Red on the reviewed baseline.
package api_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"os"
	"sharefun/internal/config"
	"sync"
	"testing"
	"time"
)

func TestReleaseRevokeKeepsFile(t *testing.T) {
	te := newTestEnv(t, func(c *config.Config) { c.BlobPurgeGrace = 60 * time.Second })
	rec := te.createSpace(map[string]any{"mode": "receive", "title": "测试收件"})
	id := rec["id"].(string)
	token := rec["links"].([]any)[0].(map[string]any)["token"].(string)
	up, _, sess := unlockGuest(t, te.ts.URL, token, "")
	te.tusUploadFull(up, "甲.txt", "", []byte("hello"), map[string]string{"X-ShareFun-Guest-Session": sess})
	var key string
	if err := te.db.Read.QueryRow("SELECT storage_key FROM blobs WHERE state='ready' LIMIT 1").Scan(&key); err != nil {
		t.Fatal(err)
	}
	r := te.doJSON(te.admin, "PATCH", "/api/v1/admin/spaces/"+id, map[string]string{"status": "revoked"}, nil)
	r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatalf("revoke %d", r.StatusCode)
	}
	denied := te.doJSON(&http.Client{}, "POST", "/api/v1/guest/unlock", map[string]string{"token": token}, nil)
	denied.Body.Close()
	if denied.StatusCode != 410 {
		t.Errorf("old link returned %d, want 410", denied.StatusCode)
	}
	te.store.RunGC(context.Background())
	// Advance the deletion deadline for this test's only blob, without sleeping.
	if _, err := te.db.Write.Exec("UPDATE blobs SET delete_after=0 WHERE state='deleting' AND storage_key=?", key); err != nil {
		t.Fatal(err)
	}
	te.store.RunGC(context.Background())
	var count int
	if err := te.db.Read.QueryRow("SELECT count(*) FROM files WHERE space_id=? and state='ready' and deleted_at IS NULL", id).Scan(&count); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(te.store.BlobPath(key))
	if count != 1 || err != nil || string(data) != "hello" {
		t.Errorf("revoking access must retain owner data: ready=%d blob_error=%v", count, err)
	}
}

// Proposed product contract: a single batch belongs to the first uploader
// who reserves a file, even if another visitor has already opened the link.
func TestReleaseSingleBatch(t *testing.T) {
	te := newTestEnv(t, nil)
	rec := te.createSpace(map[string]any{"mode": "receive", "receive_policy": "one_time", "title": "一次收件"})
	token := rec["links"].([]any)[0].(map[string]any)["token"].(string)
	a, _, sa := unlockGuest(t, te.ts.URL, token, "")
	b, _, sb := unlockGuest(t, te.ts.URL, token, "")
	for _, name := range []string{"甲.txt", "乙.txt"} {
		te.tusUploadFull(a, name, "", []byte("data"), map[string]string{"X-ShareFun-Guest-Session": sa})
	}
	_, status := te.tusCreate(b, 5, map[string]string{"filename": "丙.txt"}, map[string]string{"X-ShareFun-Guest-Session": sb})
	if status != 409 && status != 410 && status != 403 && status != 423 {
		t.Errorf("second visitor reservation status %d; require an explicit rejection", status)
	}
}

// Repeat to exercise the read/reserve interleaving. Complement with a
// deterministic transaction test in the storage package after refactoring.
func TestReleaseGlobalQuota(t *testing.T) {
	te := newTestEnv(t, func(c *config.Config) { c.MaxStorageBytes = 5 << 20 })
	var wg sync.WaitGroup
	start := make(chan struct{})
	result := make(chan int, 8)
	for i := 0; i < 8; i++ {
		rec := te.createSpace(map[string]any{"mode": "receive", "title": "测试收件"})
		token := rec["links"].([]any)[0].(map[string]any)["token"].(string)
		up, _, sess := unlockGuest(t, te.ts.URL, token, "")
		req, err := http.NewRequest("POST", te.ts.URL+"/api/v1/tus/", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Tus-Resumable", "1.0.0")
		req.Header.Set("Upload-Length", "2097152")
		req.Header.Set("Upload-Metadata", "filename "+base64.StdEncoding.EncodeToString([]byte("test.bin")))
		req.Header.Set("X-ShareFun-Guest-Session", sess)
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			resp, e := up.Do(req)
			if e != nil {
				t.Error(e)
				return
			}
			resp.Body.Close()
			result <- resp.StatusCode
		}()
	}
	close(start)
	wg.Wait()
	close(result)
	var success int
	for status := range result {
		switch status {
		case 201:
			success++
		case 507, 413:
		default:
			t.Errorf("unexpected status %d", status)
		}
	}
	var reserved int64
	if err := te.db.Read.QueryRow("SELECT COALESCE(SUM(reserved_bytes),0) FROM upload_sessions").Scan(&reserved); err != nil {
		t.Fatal(err)
	}
	if success != 2 || reserved != 4<<20 {
		t.Errorf("5 MiB budget accepted %d x 2 MiB, reserved %d; want 2 and 4194304", success, reserved)
	}
}
func TestReleaseRelayResumeAndRoleTabs(t *testing.T) {
	te := newTestEnv(t, nil)
	sp := te.createSpace(map[string]any{"mode": "relay"})
	tokens := map[string]string{}
	for _, v := range sp["links"].([]any) {
		l := v.(map[string]any)
		tokens[l["role"].(string)] = l["token"].(string)
	}
	up, id, s := unlockGuest(t, te.ts.URL, tokens["upload"], "")
	dl, _, _ := unlockGuest(t, te.ts.URL, tokens["download"], "")
	hdr := map[string]string{"X-ShareFun-Guest-Session": s}
	const chunk = 4 * 1024 * 1024
	loc, status := te.tusCreate(up, 16*chunk, map[string]string{"filename": "晚会原片.mov", "uploaderName": "小李"}, hdr)
	if status != 201 {
		t.Fatal(status)
	}
	hs := sha256.New()
	for i := 0; i < 16; i++ {
		if i == 6 {
			up = &http.Client{}
			r, _ := http.NewRequest("HEAD", loc, nil)
			r.Header.Set("Tus-Resumable", "1.0.0")
			r.Header.Set("X-ShareFun-Guest-Session", s)
			resp, e := up.Do(r)
			if e != nil {
				t.Fatal(e)
			}
			off := resp.Header.Get("Upload-Offset")
			resp.Body.Close()
			t.Log("HEAD offset", off)
			if off != fmt.Sprint(6*chunk) {
				t.Fatal(off)
			}
		}
		data := randBytes(chunk)
		hs.Write(data)
		code, _ := te.tusPatch(up, loc, int64(i*chunk), data, hdr)
		if code != 204 {
			t.Fatal(code)
		}
	}
	var fid string
	if err := te.db.Read.QueryRow("SELECT file_id FROM files WHERE space_id=? and state='ready'", id).Scan(&fid); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/g/" + id + "/files/" + fid + "/download"
	get := func(c *http.Client) int {
		res := te.doJSON(c, "GET", path, nil, nil)
		defer res.Body.Close()
		if res.StatusCode == 200 {
			h := sha256.New()
			n, e := io.Copy(h, res.Body)
			if e != nil || n != chunk*16 || string(h.Sum(nil)) != string(hs.Sum(nil)) {
				t.Fatal("mismatch")
			}
			t.Log("64MiB match")
		}
		return res.StatusCode
	}
	if status := get(dl); status != 200 {
		t.Fatal(status)
	}
	for _, role := range []string{"download", "upload"} {
		res := te.doJSON(dl, "POST", "/api/v1/guest/unlock", map[string]string{"token": tokens[role]}, nil)
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatal(res.StatusCode)
		}
		if status := get(dl); status != 200 {
			t.Errorf("after opening %s link, previous download returned %d", role, status)
		}
	}
}

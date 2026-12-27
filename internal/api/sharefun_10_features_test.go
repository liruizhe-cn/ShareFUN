package api_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"sharefun/internal/api"
)

func TestShareFUN10TrashRestoreAndForwardRefCount(t *testing.T) {
	te := newTestEnv(t, nil)

	// Upload a file in Mode B receive
	rec := te.createSpace(map[string]any{"mode": "receive", "title": "客户素材"})
	recID := rec["id"].(string)
	recTok := rec["links"].([]any)[0].(map[string]any)["token"].(string)
	up, _, upSess := unlockGuest(t, te.ts.URL, recTok, "")
	payload := []byte("important-master-clip-content")
	te.tusUploadFull(up, "master.mov", "", payload, map[string]string{"X-ShareFun-Guest-Session": upSess})

	// Forward into Mode A Send (same blob now has ref_count == 2)
	fwdResp := te.doJSON(te.admin, "POST", "/api/v1/admin/spaces/"+recID+"/forward", nil, nil)
	if fwdResp.StatusCode != http.StatusCreated {
		t.Fatalf("forward failed: %d", fwdResp.StatusCode)
	}
	var fwd api.SpaceDTO
	_ = json.NewDecoder(fwdResp.Body).Decode(&fwd)
	fwdResp.Body.Close()

	// Soft-delete source space -> goes to Trash, NOT purged; forwarded link MUST still download!
	delSoft := te.doJSON(te.admin, "DELETE", "/api/v1/admin/spaces/"+recID, nil, nil)
	delSoft.Body.Close()
	if delSoft.StatusCode != http.StatusOK {
		t.Fatalf("soft delete failed: %d", delSoft.StatusCode)
	}

	// Verify space appears in trashed=1 list and can be restored
	trList := te.doJSON(te.admin, "GET", "/api/v1/admin/spaces?trashed=1", nil, nil)
	var trOut struct{ Spaces []api.SpaceDTO `json:"spaces"` }
	_ = json.NewDecoder(trList.Body).Decode(&trOut)
	trList.Body.Close()
	if len(trOut.Spaces) != 1 || trOut.Spaces[0].ID != recID {
		t.Fatalf("expected trashed space %s, got %+v", recID, trOut.Spaces)
	}

	restResp := te.doJSON(te.admin, "POST", "/api/v1/admin/spaces/"+recID+"/restore", nil, nil)
	restResp.Body.Close()
	if restResp.StatusCode != http.StatusOK {
		t.Fatalf("restore failed: %d", restResp.StatusCode)
	}

	// Now permanently delete source space -> blob ref_count drops 2 -> 1, MUST survive GC and download via forwarded link!
	delPerm := te.doJSON(te.admin, "DELETE", "/api/v1/admin/spaces/"+recID+"?permanent=true", nil, nil)
	delPerm.Body.Close()
	if delPerm.StatusCode != http.StatusOK {
		t.Fatalf("permanent delete failed: %d", delPerm.StatusCode)
	}
	te.store.RunGC(context.Background())

	dlClient, fwdSpaceID, dlSess := unlockGuest(t, te.ts.URL, fwd.Links[0].Token, "")
	dlResp := te.doJSON(dlClient, "GET", "/api/v1/g/"+fwdSpaceID+"/files/"+fwd.Files[0].FileID+"/download", nil, map[string]string{"X-ShareFun-Guest-Session": dlSess})
	got, _ := io.ReadAll(dlResp.Body)
	dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK || !bytes.Equal(got, payload) {
		t.Fatalf("forwarded file corrupted or missing after deleting source: status=%d match=%v", dlResp.StatusCode, bytes.Equal(got, payload))
	}
}

func TestShareFUN10SingleTokenPauseRevokeRotate(t *testing.T) {
	te := newTestEnv(t, nil)
	relay := te.createSpace(map[string]any{"mode": "relay", "title": "独立权限中转"})
	relayID := relay["id"].(string)

	var upTokID, upTok, dlTok string
	for _, raw := range relay["links"].([]any) {
		m := raw.(map[string]any)
		if m["role"] == "upload" {
			upTokID = m["id"].(string)
			upTok = m["token"].(string)
		} else {
			dlTok = m["token"].(string)
		}
	}

	sender, _, sSess := unlockGuest(t, te.ts.URL, upTok, "")
	receiver, _, rSess := unlockGuest(t, te.ts.URL, dlTok, "")
	te.tusUploadFull(sender, "clip.bin", "", []byte("video-bytes"), map[string]string{"X-ShareFun-Guest-Session": sSess})

	// Pause ONLY the upload token -> sender gets 423 Locked, receiver STILL downloads 200 OK!
	pResp := te.doJSON(te.admin, "PATCH", "/api/v1/admin/spaces/"+relayID+"/tokens/"+upTokID, map[string]string{"action": "pause"}, nil)
	pResp.Body.Close()
	if pResp.StatusCode != http.StatusOK {
		t.Fatalf("pause upload token failed: %d", pResp.StatusCode)
	}
	_, blockedSt := te.tusCreate(sender, 10, map[string]string{"filename": "second.bin"}, map[string]string{"X-ShareFun-Guest-Session": sSess})
	if blockedSt != http.StatusLocked {
		t.Fatalf("expected 423 on paused upload token, got %d", blockedSt)
	}

	// Receiver still lists and downloads cleanly
	rList := te.doJSON(receiver, "GET", "/api/v1/g/"+relayID+"/files", nil, map[string]string{"X-ShareFun-Guest-Session": rSess})
	if rList.StatusCode != http.StatusOK {
		t.Fatalf("receiver list blocked by upload pause: %d", rList.StatusCode)
	}
	rList.Body.Close()

	// Rotate upload token -> old token returns 410, new token works 201!
	rotResp := te.doJSON(te.admin, "POST", "/api/v1/admin/spaces/"+relayID+"/tokens/"+upTokID+"/rotate", nil, nil)
	var updated api.SpaceDTO
	_ = json.NewDecoder(rotResp.Body).Decode(&updated)
	rotResp.Body.Close()
	if rotResp.StatusCode != http.StatusOK {
		t.Fatalf("rotate failed: %d", rotResp.StatusCode)
	}
	oldUnlock := te.doJSON(&http.Client{}, "POST", "/api/v1/guest/unlock", map[string]string{"token": upTok}, nil)
	oldUnlock.Body.Close()
	if oldUnlock.StatusCode != http.StatusGone {
		t.Fatalf("old rotated token expected 410, got %d", oldUnlock.StatusCode)
	}
	var newUpTok string
	for _, l := range updated.Links {
		if l.Role == "upload" && !l.Revoked {
			newUpTok = l.Token
		}
	}
	if newUpTok == "" || newUpTok == upTok {
		t.Fatalf("expected fresh upload token after rotate")
	}
	sender2, _, s2Sess := unlockGuest(t, te.ts.URL, newUpTok, "")
	te.tusUploadFull(sender2, "after_rotate.bin", "", []byte("ok"), map[string]string{"X-ShareFun-Guest-Session": s2Sess})
}

func TestShareFUN10UnicodeMultilineNoteAndZipManifest(t *testing.T) {
	te := newTestEnv(t, nil)
	sp := te.createSpace(map[string]any{"mode": "relay", "bidirectional": true, "title": "中文备注与打包清单"})
	spaceID := sp["id"].(string)
	tok := sp["links"].([]any)[0].(map[string]any)["token"].(string)
	guest, _, gSess := unlockGuest(t, te.ts.URL, tok, "")

	// Long Chinese name (>80 runes) + multiline note (>500 runes) MUST stay valid UTF-8 and never break TUS!
	longName := strings.Repeat("张伟", 50) // 100 runes
	longNote := "第一行：成片已校色\n第二行：" + strings.Repeat("素材", 260)
	noteResp := te.doJSON(guest, "POST", "/api/v1/g/"+spaceID+"/note", map[string]string{
		"uploader_name": longName,
		"uploader_note": longNote,
	}, map[string]string{"X-ShareFun-Guest-Session": gSess})
	var noteOut struct {
		UploaderName string `json:"uploader_name"`
		UploaderNote string `json:"uploader_note"`
	}
	_ = json.NewDecoder(noteResp.Body).Decode(&noteOut)
	noteResp.Body.Close()
	if noteResp.StatusCode != http.StatusOK {
		t.Fatalf("note update failed: %d", noteResp.StatusCode)
	}
	if !utf8.ValidString(noteOut.UploaderName) || !utf8.ValidString(noteOut.UploaderNote) {
		t.Fatalf("invalid UTF-8 after rune truncation")
	}
	if len([]rune(noteOut.UploaderName)) != 80 || len([]rune(noteOut.UploaderNote)) != 500 || !strings.Contains(noteOut.UploaderNote, "\n") {
		t.Fatalf("unexpected rune length or missing newline: name=%d note=%d", len([]rune(noteOut.UploaderName)), len([]rune(noteOut.UploaderNote)))
	}

	// Upload 3 files and download 2 via POST /zip-manifest
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		te.tusUploadFull(guest, name, "", []byte("content-"+name), map[string]string{"X-ShareFun-Guest-Session": gSess})
	}
	lResp := te.doJSON(guest, "GET", "/api/v1/g/"+spaceID+"/files", nil, map[string]string{"X-ShareFun-Guest-Session": gSess})
	var fl struct{ Files []api.FileDTO `json:"files"` }
	_ = json.NewDecoder(lResp.Body).Decode(&fl)
	lResp.Body.Close()
	if len(fl.Files) != 3 {
		t.Fatalf("expected 3 files, got %d", len(fl.Files))
	}

	mResp := te.doJSON(guest, "POST", "/api/v1/g/"+spaceID+"/zip-manifest", map[string]any{
		"file_ids": []string{fl.Files[0].FileID, fl.Files[2].FileID},
	}, map[string]string{"X-ShareFun-Guest-Session": gSess})
	var mOut struct{ ManifestID string `json:"manifest_id"` }
	_ = json.NewDecoder(mResp.Body).Decode(&mOut)
	mResp.Body.Close()
	if mResp.StatusCode != http.StatusCreated || mOut.ManifestID == "" {
		t.Fatalf("zip-manifest create failed: %d", mResp.StatusCode)
	}

	zResp := te.doJSON(guest, "GET", "/api/v1/g/"+spaceID+"/zip?manifest="+mOut.ManifestID, nil, map[string]string{"X-ShareFun-Guest-Session": gSess})
	zBytes, _ := io.ReadAll(zResp.Body)
	zResp.Body.Close()
	if zResp.StatusCode != http.StatusOK {
		t.Fatalf("manifest zip download failed: %d", zResp.StatusCode)
	}
	zr, err := zip.NewReader(bytes.NewReader(zBytes), int64(len(zBytes)))
	if err != nil || len(zr.File) != 2 {
		t.Fatalf("expected 2 files in manifest zip, got err=%v len=%d", err, len(zr.File))
	}
}

func TestShareFUN10OneTimeEmptyReleaseAndReopen(t *testing.T) {
	te := newTestEnv(t, nil)
	rec := te.createSpace(map[string]any{"mode": "receive", "receive_policy": "one_time", "title": "一次收件测试"})
	id := rec["id"].(string)
	tok := rec["links"].([]any)[0].(map[string]any)["token"].(string)

	a, _, sa := unlockGuest(t, te.ts.URL, tok, "")
	b, _, sb := unlockGuest(t, te.ts.URL, tok, "")

	// A reserves an upload (claiming the batch), then aborts before committing anything -> claim MUST release!
	loc, st := te.tusCreate(a, 1024, map[string]string{"filename": "aborted.bin"}, map[string]string{"X-ShareFun-Guest-Session": sa})
	if st != http.StatusCreated {
		t.Fatalf("tusCreate A: %d", st)
	}
	delReq, _ := http.NewRequest("DELETE", loc, nil)
	delReq.Header.Set("Tus-Resumable", "1.0.0")
	delReq.Header.Set("X-ShareFun-Guest-Session", sa)
	delResp, err := a.Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	delResp.Body.Close()

	// Now B can claim and complete the batch cleanly!
	te.tusUploadFull(b, "final.bin", "", []byte("real-submission"), map[string]string{"X-ShareFun-Guest-Session": sb})
	comp := te.doJSON(b, "POST", "/api/v1/g/"+id+"/complete", nil, map[string]string{"X-ShareFun-Guest-Session": sb})
	comp.Body.Close()
	if comp.StatusCode != http.StatusOK {
		t.Fatalf("complete batch failed: %d", comp.StatusCode)
	}

	// Admin reopens one_time link -> A can now submit a new batch!
	reopen := te.doJSON(te.admin, "POST", "/api/v1/admin/spaces/"+id+"/reopen", nil, nil)
	reopen.Body.Close()
	if reopen.StatusCode != http.StatusOK {
		t.Fatalf("reopen failed: %d", reopen.StatusCode)
	}
	a2, _, sa2 := unlockGuest(t, te.ts.URL, tok, "")
	te.tusUploadFull(a2, "reopened.bin", "", []byte("second-batch"), map[string]string{"X-ShareFun-Guest-Session": sa2})
}

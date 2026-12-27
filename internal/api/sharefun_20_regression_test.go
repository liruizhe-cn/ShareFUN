package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"sharefun/internal/api"
)

func requireStatus(t *testing.T, resp *http.Response, want int) []byte {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != want {
		t.Fatalf("%s %s: got %d, want %d, err=%v body=%q", resp.Request.Method, resp.Request.URL.Path, resp.StatusCode, want, err, b[:min(200, len(b))])
	}
	return b
}

func (te *testEnv) space20(id string) api.SpaceDTO {
	te.t.Helper()
	var sp api.SpaceDTO
	b := requireStatus(te.t, te.doJSON(te.admin, "GET", "/api/v1/admin/spaces/"+id, nil, nil), 200)
	if err := json.Unmarshal(b, &sp); err != nil {
		te.t.Fatal(err)
	}
	return sp
}

func TestShareFUN20RepeatedTrashKeepsFileAndReleasesEmptyBatch(t *testing.T) {
	te := newTestEnv(t, nil)
	sp := te.createSpace(map[string]any{"mode": "receive", "receive_policy": "one_time"})
	tok := sp["links"].([]any)[0].(map[string]any)["token"].(string)
	a, id, sa := unlockGuest(t, te.ts.URL, tok, "")
	b, _, sb := unlockGuest(t, te.ts.URL, tok, "")
	te.tusUploadFull(a, "原片.jpg", "", []byte("master"), map[string]string{"X-ShareFun-Guest-Session": sa})
	fid := te.space20(id).Files[0].FileID
	base := "/api/v1/admin/spaces/" + id
	file := base + "/files/" + fid
	requireStatus(t, te.doJSON(te.admin, "DELETE", file, nil, nil), 200)
	if got := te.space20(id); got.ClaimedBySessionID != "" || got.UsedBytes != 0 || got.FileCount != 0 {
		t.Errorf("empty batch is still held or accounted for: claim=%q used=%d files=%d", got.ClaimedBySessionID, got.UsedBytes, got.FileCount)
	}
	// A retry of an ordinary delete must never turn into a permanent deletion.
	requireStatus(t, te.doJSON(te.admin, "DELETE", file, nil, nil), 200)
	list := func(want int) {
		var out struct {
			Files []api.FileDTO `json:"files"`
		}
		data := requireStatus(t, te.doJSON(te.admin, "GET", "/api/v1/admin/files?trashed=1&standalone=1", nil, nil), 200)
		if err := json.Unmarshal(data, &out); err != nil || len(out.Files) != want {
			t.Fatalf("standalone trash: got %d, want %d, err=%v", len(out.Files), want, err)
		}
	}
	list(1)
	te.tusUploadFull(b, "新投稿.jpg", "", []byte("new"), map[string]string{"X-ShareFun-Guest-Session": sb})
	requireStatus(t, te.doJSON(te.admin, "POST", file+"/restore", nil, nil), 200)
	if got := te.space20(id); got.FileCount != 2 || got.UsedBytes != 9 {
		t.Errorf("restored totals: %d files, %d bytes", got.FileCount, got.UsedBytes)
	}
	list(0)
	download := requireStatus(t, te.doJSON(te.admin, "GET", "/api/v1/admin/files/"+fid+"/download", nil, nil), 200)
	if string(download) != "master" {
		t.Fatal("restored file did not retain its content")
	}
	requireStatus(t, te.doJSON(te.admin, "DELETE", base, nil, nil), 200)
	list(0) // Files in a trashed space are restored with their parent.
}

func TestShareFUN20ReopenNeedsFreshBatch(t *testing.T) {
	te := newTestEnv(t, nil)
	sp := te.createSpace(map[string]any{"mode": "receive", "receive_policy": "one_time"})
	tok := sp["links"].([]any)[0].(map[string]any)["token"].(string)
	a, id, sa := unlockGuest(t, te.ts.URL, tok, "")
	h := map[string]string{"X-ShareFun-Guest-Session": sa}
	ad := "/api/v1/admin/spaces/" + id + "/reopen"
	complete := "/api/v1/g/" + id + "/complete"
	loc, st := te.tusCreate(a, 3, map[string]string{"filename": "take.txt"}, h)
	if st != 201 {
		t.Fatal(st)
	}
	requireStatus(t, te.doJSON(te.admin, "POST", ad, nil, nil), 409)
	if st, _ = te.tusPatch(a, loc, 0, []byte("one"), h); st != 204 {
		t.Fatal(st)
	}
	requireStatus(t, te.doJSON(a, "POST", complete, nil, h), 200)
	requireStatus(t, te.doJSON(te.admin, "POST", ad, nil, nil), 200)
	requireStatus(t, te.doJSON(a, "POST", complete, nil, h), 400)
	body := requireStatus(t, te.doJSON(a, "GET", "/api/v1/g/"+id+"/uploads/mine", nil, h), 200)
	var own struct {
		Files []api.FileDTO `json:"files"`
	}
	if err := json.Unmarshal(body, &own); err != nil || len(own.Files) != 0 {
		t.Fatal("new batch unexpectedly includes the previous submission")
	}
	te.tusUploadFull(a, "take2.txt", "", []byte("two"), h)
	requireStatus(t, te.doJSON(a, "POST", complete, nil, h), 200)
}

func TestShareFUN20ZIPIsAllOrNothing(t *testing.T) {
	te := newTestEnv(t, nil)
	sp := te.createSpace(map[string]any{"mode": "send", "max_downloads": 1})
	tok := sp["links"].([]any)[0].(map[string]any)["token"].(string)
	a, id, _ := unlockGuest(t, te.ts.URL, tok, "")
	b, _, _ := unlockGuest(t, te.ts.URL, tok, "")
	for _, name := range []string{"one.txt", "two.txt"} {
		te.tusUploadFull(te.admin, name, "", []byte(name), map[string]string{"X-ShareFun-Space-ID": id})
	}
	files := te.space20(id).Files
	apiBase := "/api/v1/g/" + id
	manifest := map[string][]string{"file_ids": {files[0].FileID, files[1].FileID}}
	path := apiBase + "/files/" + files[0].FileID + "/download"
	// Prepare before another visitor exhausts the limit.
	var m struct {
		ID string `json:"manifest_id"`
	}
	if err := json.Unmarshal(requireStatus(t, te.doJSON(b, "POST", apiBase+"/zip-manifest", manifest, nil), 201), &m); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, te.doJSON(a, "GET", path, nil, nil), 200)
	requireStatus(t, te.doJSON(b, "GET", apiBase+"/zip?manifest="+m.ID, nil, nil), 410)
	requireStatus(t, te.doJSON(b, "HEAD", path, nil, nil), 410)
	requireStatus(t, te.doJSON(b, "POST", apiBase+"/zip-manifest", manifest, nil), 410)
	requireStatus(t, te.doJSON(b, "GET", apiBase+"/zip", nil, nil), 410)
	for _, f := range te.space20(id).Files {
		if f.FileID != files[0].FileID && f.DownloadCount != 0 {
			t.Fatal("a failed ZIP consumed the remaining download")
		}
	}
	// The first visitor can still use their existing lease to resume.
	requireStatus(t, te.doJSON(a, "GET", apiBase+"/zip", nil, nil), 200)
	requireStatus(t, te.doJSON(te.admin, "DELETE", "/api/v1/admin/spaces/"+id+"/files/"+files[0].FileID, nil, nil), 200)
	requireStatus(t, te.doJSON(b, "GET", apiBase+"/zip?manifest="+m.ID, nil, nil), 409)
}

func TestShareFUN20UnservedDownloadsAreFree(t *testing.T) {
	te := newTestEnv(t, nil)
	sp := te.createSpace(map[string]any{"mode": "send", "max_downloads": 1})
	tok := sp["links"].([]any)[0].(map[string]any)["token"].(string)
	a, id, _ := unlockGuest(t, te.ts.URL, tok, "")
	te.tusUploadFull(te.admin, "a.txt", "", []byte("one"), map[string]string{"X-ShareFun-Space-ID": id})
	prefix := "/api/v1/g/" + id
	for _, path := range []string{prefix + "/files/" + te.space20(id).Files[0].FileID + "/download", prefix + "/zip"} {
		requireStatus(t, te.doJSON(a, "HEAD", path, nil, nil), 200)
		requireStatus(t, te.doJSON(a, "GET", path, nil, map[string]string{"Range": "bytes=9000000-"}), 416)
		requireStatus(t, te.doJSON(a, "GET", path, nil, map[string]string{"If-None-Match": "*"}), 304)
		if count := te.space20(id).Files[0].DownloadCount; count != 0 {
			t.Fatalf("HEAD/416/304 debited %d downloads", count)
		}
	}
}

func TestShareFUN20ExpiryFiltersAndRenewal(t *testing.T) {
	te := newTestEnv(t, nil)
	sp := te.createSpace(map[string]any{"mode": "send"})
	id := sp["id"].(string)
	if _, err := te.db.Write.Exec("UPDATE spaces SET expires_at=? WHERE id=?", time.Now().Unix()-5, id); err != nil {
		t.Fatal(err)
	}
	for _, query := range []struct {
		suffix string
		want   int
	}{{"?expiring=1", 0}, {"?status=active", 0}, {"?status=expired", 1}} {
		var list struct {
			Spaces []api.SpaceDTO `json:"spaces"`
		}
		data := requireStatus(t, te.doJSON(te.admin, "GET", "/api/v1/admin/spaces"+query.suffix, nil, nil), 200)
		if err := json.Unmarshal(data, &list); err != nil || len(list.Spaces) != query.want {
			t.Errorf("%s: got %d, want %d, err=%v", query.suffix, len(list.Spaces), query.want, err)
		}
	}
	te.store.RunGC(context.Background())
	requireStatus(t, te.doJSON(te.admin, "PATCH", "/api/v1/admin/spaces/"+id, map[string]int{"expires_in_seconds": 3600}, nil), 200)
	if got := te.space20(id); got.Status != "active" || got.IntakeState != "open" {
		t.Errorf("renewal did not restore expired link: %v/%v", got.Status, got.IntakeState)
	}
}

func TestShareFUN20RenewingExpiredMemberDoesNotReactivateOldLinks(t *testing.T) {
	te := newTestEnv(t, nil)
	for _, method := range []string{"PATCH", "POST"} {
		member := te.createAndActivateMember("Renew"+method, "ThreeSeas!2026", nil)
		sp := te.createSpaceAs(member, map[string]any{"mode": "send"})
		token := sp["links"].([]any)[0].(map[string]any)["token"].(string)
		// Elapsed wall time with no guest traffic and no GC sweep yet.
		if _, err := te.db.Write.Exec("UPDATE admins SET expires_at=? WHERE id=?", time.Now().Unix()-10, member.id); err != nil {
			t.Fatal(err)
		}
		path := "/api/v1/admin/users/" + member.id
		if method == "POST" {
			path += "/activate"
		}
		requireStatus(t, te.doJSON(te.admin, method, path, map[string]bool{"clear_expires_at": true}, nil), 200)
		requireStatus(t, te.doJSON(&http.Client{}, "POST", "/api/v1/guest/unlock", map[string]string{"token": token}, nil), 410)
		requireStatus(t, te.doAs(member.client, member.csrf, "GET", "/api/v1/admin/spaces", nil, nil), 401)
	}
}

func TestShareFUN20RoomRemovalGoesToTrash(t *testing.T) {
	te := newTestEnv(t, nil)
	sp := te.createSpace(map[string]any{"mode": "relay", "bidirectional": true})
	tok := sp["links"].([]any)[0].(map[string]any)["token"].(string)
	c, id, session := unlockGuest(t, te.ts.URL, tok, "")
	h := map[string]string{"X-ShareFun-Guest-Session": session}
	te.tusUploadFull(c, "first.txt", "", []byte("music"), h)
	fid := te.space20(id).Files[0].FileID
	path := "/api/v1/g/" + id + "/files/" + fid
	requireStatus(t, te.doJSON(c, "DELETE", path, nil, h), 200)
	requireStatus(t, te.doJSON(c, "GET", path+"/download", nil, h), 410)
	requireStatus(t, te.doJSON(te.admin, "POST", "/api/v1/admin/spaces/"+id+"/files/"+fid+"/restore", nil, nil), 200)
	requireStatus(t, te.doJSON(c, "GET", path+"/download", nil, h), 200)
}

func TestShareFUN20RotateIsSingleUse(t *testing.T) {
	te := newTestEnv(t, nil)
	sp := te.createSpace(map[string]any{"mode": "send"})
	id := sp["id"].(string)
	tid := sp["links"].([]any)[0].(map[string]any)["id"].(string)
	path := "/api/v1/admin/spaces/" + id + "/tokens/" + tid + "/rotate"
	requireStatus(t, te.doJSON(te.admin, "POST", path, nil, nil), 200)
	requireStatus(t, te.doJSON(te.admin, "POST", path, nil, nil), 409)
	if n := te.space20(id).ActiveLinkCount; n != 1 {
		t.Fatalf("duplicate rotation left %d active links", n)
	}
}

func TestShareFUN20PausedAndRevokedLinkCounts(t *testing.T) {
	te := newTestEnv(t, nil)
	sp := te.createSpace(map[string]any{"mode": "send"})
	token := sp["links"].([]any)[0].(map[string]any)
	c, id, _ := unlockGuest(t, te.ts.URL, token["token"].(string), "")
	te.tusUploadFull(te.admin, "a.txt", "", []byte("one"), map[string]string{"X-ShareFun-Space-ID": id})
	path := "/api/v1/admin/spaces/" + id + "/tokens/" + token["id"].(string)
	fid := te.space20(id).Files[0].FileID
	for _, step := range []struct {
		action      string
		want, count int
	}{{"pause", 423, 0}, {"resume", 200, 1}, {"revoke", 410, 0}} {
		requireStatus(t, te.doJSON(te.admin, "PATCH", path, map[string]string{"action": step.action}, nil), 200)
		if n := te.space20(id).ActiveLinkCount; n != step.count {
			t.Fatalf("%s: got %d active links, want %d", step.action, n, step.count)
		}
		requireStatus(t, te.doJSON(c, "GET", "/api/v1/g/"+id+"/files/"+fid+"/download", nil, nil), step.want)
	}
}

func TestShareFUN20MemberPagesPinOwnerOnce(t *testing.T) {
	te := newTestEnv(t, nil)
	for _, name := range []string{"Cobalt", "Indigo"} {
		requireStatus(t, te.doJSON(te.admin, "POST", "/api/v1/admin/users", map[string]string{"username": name}, nil), 201)
	}
	seen := make(map[string]bool)
	cursor := ""
	for i := 0; i < 3; i++ {
		var page struct {
			Items []api.UserDTO `json:"items"`
			Next  string        `json:"next_cursor"`
			More  bool          `json:"has_more"`
		}
		b := requireStatus(t, te.doJSON(te.admin, "GET", "/api/v1/admin/users?limit=1&cursor="+cursor, nil, nil), 200)
		if err := json.Unmarshal(b, &page); err != nil {
			t.Fatal(err)
		}
		if len(page.Items) != 1 || page.More != (i < 2) {
			t.Fatalf("unexpected member page %d", i)
		}
		item := page.Items[0]
		if seen[item.ID] || (i == 0) != (item.Role == "owner") {
			t.Fatalf("bad user order at page %d", i)
		}
		seen[item.ID] = true
		cursor = page.Next
	}
}

func TestShareFUN20RoomSwitchNeedsConfirmation(t *testing.T) {
	te := newTestEnv(t, nil)
	sp := te.createSpace(map[string]any{"mode": "relay"})
	target := "/api/v1/admin/spaces/" + sp["id"].(string)
	requireStatus(t, te.doJSON(te.admin, "PATCH", target, map[string]bool{"bidirectional": true}, nil), 409)
	requireStatus(t, te.doJSON(te.admin, "PATCH", target, map[string]bool{"bidirectional": true, "confirm_bidirectional": true}, nil), 200)
}

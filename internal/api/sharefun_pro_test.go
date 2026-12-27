package api_test

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"strings"
	"testing"
	"time"

	"sharefun/internal/api"
	"sharefun/internal/storage"
)

func TestProInFlightAndSharedPreviewLease(t *testing.T) {
	te := newTestEnv(t, nil)
	sp := te.createSpace(map[string]any{"mode": "send", "max_downloads": 1})
	token := sp["links"].([]any)[0].(map[string]any)["token"].(string)
	a, id, session := unlockGuest(t, te.ts.URL, token, "")
	b, _, _ := unlockGuest(t, te.ts.URL, token, "")
	h := map[string]string{"X-ShareFun-Space-ID": id}
	data := []byte("实验室记录 · 上午")
	location, status := te.tusCreate(te.admin, int64(len(data)), map[string]string{"filename": "中文记录.txt"}, h)
	if status != 201 {
		t.Fatal(status)
	}
	// Regression: the list used to count an empty reservation as downloadable.
	var page struct {
		Spaces []api.SpaceDTO `json:"spaces"`
	}
	if err := json.Unmarshal(requireStatus(t, te.doJSON(te.admin, "GET", "/api/v1/admin/spaces", nil, nil), 200), &page); err != nil || len(page.Spaces) != 1 {
		t.Fatal("bad page", err)
	}
	inflight := page.Spaces[0]
	if inflight.FileCount != 1 || inflight.ReadyCount != 0 || inflight.UploadingCount != 1 || inflight.DownloadableCount != 0 {
		t.Fatal("reserved upload represented as ready")
	}
	fid := te.space20(id).Files[0].FileID
	path := "/api/v1/g/" + id + "/files/" + fid
	requireStatus(t, te.doJSON(a, "GET", path+"/preview", nil, nil), 409)
	if status, _ = te.tusPatch(te.admin, location, 0, data, h); status != 204 {
		t.Fatal(status)
	}
	if r := te.space20(id); r.ReadyCount != 1 || r.UploadingCount+r.VerifyingCount != 0 || r.DownloadableCount != 1 {
		t.Fatal("commit not reflected")
	}
	resp := te.doJSON(a, "GET", path+"/preview", nil, map[string]string{"X-ShareFun-Guest-Session": session})
	if !bytes.Equal(requireStatus(t, resp, 200), data) || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/plain") || !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") {
		t.Fatal("unexpected preview")
	}
	requireStatus(t, te.doJSON(a, "GET", path+"/download", nil, nil), 200)
	requireStatus(t, te.doJSON(b, "GET", path+"/preview", nil, nil), 410)
	if r := te.space20(id); r.ReadyCount != 1 || r.DownloadableCount != 0 || r.DownloadCount != 1 {
		t.Fatal("preview and save must share a lease")
	}
	var feed struct {
		Events []struct{ Action, Filename string } `json:"events"`
	}
	raw := requireStatus(t, te.doJSON(te.admin, "GET", "/api/v1/admin/activity?space_id="+id, nil, nil), 200)
	if err := json.Unmarshal(raw, &feed); err != nil {
		t.Fatal(err)
	}
	if len(feed.Events) != 4 || bytes.Contains(raw, []byte(token)) || bytes.Contains(raw, []byte(session)) {
		t.Fatal("unexpected activity or exposed credential")
	}
	for i, action := range []string{"download", "preview", "file_ready", "space_create"} {
		if feed.Events[i].Action != action || (i < 3 && feed.Events[i].Filename != "中文记录.txt") {
			t.Errorf("unexpected event %#v", feed.Events[i])
		}
	}
}

func TestProRelayAvailabilityAndRoleBoundaries(t *testing.T) {
	te := newTestEnv(t, nil)
	id := te.createSpace(map[string]any{"mode": "relay"})["id"].(string)
	var up, down api.SpaceLinkDTO
	for _, l := range te.space20(id).Links {
		if l.Role == "upload" {
			up = l
		} else if l.Role == "download" {
			down = l
		}
	}
	a, _, sa := unlockGuest(t, te.ts.URL, up.Token, "")
	b, _, _ := unlockGuest(t, te.ts.URL, down.Token, "")
	base := "/api/v1/g/" + id
	for _, step := range []struct {
		action         string
		closed, paused bool
	}{{"pause", false, true}, {"resume", false, false}, {"revoke", true, false}} {
		if step.action == "revoke" {
			te.tusUploadFull(a, "note.txt", "", []byte("ready"), map[string]string{"X-ShareFun-Guest-Session": sa})
			path := base + "/files/" + te.space20(id).Files[0].FileID + "/preview"
			requireStatus(t, te.doJSON(a, "GET", path, nil, nil), 403)
		}
		requireStatus(t, te.doJSON(te.admin, "PATCH", "/api/v1/admin/spaces/"+id+"/tokens/"+up.ID, map[string]string{"action": step.action}, nil), 200)
		var meta map[string]any
		raw := requireStatus(t, te.doJSON(b, "GET", base+"/meta", nil, nil), 200)
		if err := json.Unmarshal(raw, &meta); err != nil || meta["upload_closed"] != step.closed || meta["upload_paused"] != step.paused || bytes.Contains(raw, []byte(up.Token)) {
			t.Fatalf("bad intake state after %s", step.action)
		}
	}
	file := te.space20(id).Files[0]
	requireStatus(t, te.doJSON(b, "GET", base+"/files/"+file.FileID+"/preview", nil, nil), 200)
}

func TestProStoragePreviewAndWorkspacePrivacy(t *testing.T) {
	te := newTestEnv(t, nil)
	member := te.createAndActivateMember("Aspen", "AspenPass!2026", nil)
	rec := te.createSpaceAs(member, map[string]any{"mode": "receive", "title": "Private Inbox"})
	a, id, sa := unlockGuest(t, te.ts.URL, rec["links"].([]any)[0].(map[string]any)["token"].(string), "")
	h := map[string]string{"X-ShareFun-Guest-Session": sa}
	var pixel bytes.Buffer
	if err := png.Encode(&pixel, image.NewRGBA(image.Rect(0, 0, 3, 3))); err != nil {
		t.Fatal(err)
	}
	te.tusUploadFull(a, "pixel.png", "", pixel.Bytes(), h)
	bad := []byte("<html>Not an image</html>")
	te.tusUploadFull(a, "note.jpg", "", bad, h)
	te.tusUploadFull(a, "large.txt", "", bytes.Repeat([]byte("a"), (1<<20)+1), h)
	asMember := func(method, path string, want int) []byte {
		t.Helper()
		return requireStatus(t, te.doAs(member.client, member.csrf, method, path, nil, nil), want)
	}
	var space api.SpaceDTO
	if err := json.Unmarshal(asMember("GET", "/api/v1/admin/spaces/"+id, 200), &space); err != nil || len(space.Files) != 3 {
		t.Fatalf("space %v", err)
	}
	for _, file := range space.Files {
		path := "/api/v1/admin/files/" + file.FileID + "/preview"
		requireStatus(t, te.doJSON(te.admin, "GET", path, nil, nil), 404)
		switch file.Name {
		case "pixel.png":
			if !bytes.Equal(asMember("GET", path, 200), pixel.Bytes()) {
				t.Fatal("wrong image")
			}
		case "note.jpg":
			asMember("GET", path, 415)
		case "large.txt":
			asMember("GET", path, 413)
			asMember("DELETE", "/api/v1/admin/spaces/"+id+"/files/"+file.FileID, 200)
		default:
			t.Fatal(file.Name)
		}
	}
	var stats struct {
		Storage storage.StorageBreakdown `json:"storage_by_mode"`
	}
	if err := json.Unmarshal(asMember("GET", "/api/v1/admin/stats", 200), &stats); err != nil || stats.Storage != (storage.StorageBreakdown{Receive: int64(pixel.Len() + len(bad)), Trash: (1 << 20) + 1}) {
		t.Fatalf("wrong storage split: %+v %v", stats, err)
	}
	if !bytes.Contains(asMember("GET", "/api/v1/admin/activity", 200), []byte("Private Inbox")) {
		t.Fatal("member feed empty")
	}
	all := requireStatus(t, te.doJSON(te.admin, "GET", "/api/v1/admin/activity?space_id="+id, nil, nil), 200)
	if strings.TrimSpace(string(all)) != "{\"events\":[]}" {
		t.Fatal("workspace activity crossed accounts")
	}
	requireStatus(t, te.doJSON(&http.Client{}, "GET", "/api/v1/admin/activity", nil, nil), 401)
}

func TestProFixedInboxAndAtomicPatch(t *testing.T) {
	te := newTestEnv(t, nil)
	te.createSpace(map[string]any{"mode": "receive", "receive_policy": "multi"})
	sp := te.createSpace(map[string]any{"mode": "receive", "receive_policy": "permanent", "title": "固定投递"})
	id := sp["id"].(string)
	path := "/api/v1/admin/spaces/" + id
	token := path + "/tokens/" + sp["links"].([]any)[0].(map[string]any)["id"].(string)
	list := func(want int) {
		t.Helper()
		var page struct {
			Spaces []api.SpaceDTO `json:"spaces"`
		}
		err := json.Unmarshal(requireStatus(t, te.doJSON(te.admin, "GET", "/api/v1/admin/spaces?fixed_inbox=1", nil, nil), 200), &page)
		if err != nil || len(page.Spaces) != want || want == 1 && page.Spaces[0].ID != id {
			t.Fatalf("wrong fixed inbox results: %d %v", len(page.Spaces), err)
		}
	}
	list(1)
	requireStatus(t, te.doJSON(te.admin, "PATCH", token, map[string]string{"action": "pause"}, nil), 200)
	list(1)
	// Fail the second field of a multi-field edit. The title must roll back too.
	if _, err := te.db.Write.Exec(`CREATE TRIGGER reject_note BEFORE UPDATE OF note ON spaces BEGIN SELECT RAISE(ABORT,'test'); END`); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, te.doJSON(te.admin, "PATCH", path, map[string]string{"title": "不应保存", "note": "测试回滚"}, nil), 500)
	if te.space20(id).Title != "固定投递" {
		t.Fatal("partial patch committed")
	}
	requireStatus(t, te.doJSON(te.admin, "PATCH", token, map[string]string{"action": "revoke"}, nil), 200)
	list(0)
}

func TestProAccountChangesRequireConfirmation(t *testing.T) {
	te := newTestEnv(t, nil)
	post := func(path string, body any, status int) []byte {
		t.Helper()
		return requireStatus(t, te.doJSON(te.admin, "POST", "/api/v1/auth/"+path, body, nil), status)
	}
	var enrolled struct{ Secret string }
	if err := json.Unmarshal(post("2fa/enroll", nil, 200), &enrolled); err != nil {
		t.Fatal(err)
	}
	post("2fa/confirm", map[string]string{"code": computeTestTOTP(enrolled.Secret, time.Now())}, 200)
	post("2fa/enroll", nil, 409)
	post("2fa/disable", nil, 400)
	post("2fa/disable", map[string]string{"current_password": "wrong"}, 401)
	post("password", map[string]string{"current_password": "StrongPass!2026", "new_password": "ProAccount!2026"}, 200)
	post("2fa/disable", map[string]string{"current_password": "ProAccount!2026"}, 200)
}

func TestProGuestAvailabilityPerLease(t *testing.T) {
	te := newTestEnv(t, nil)
	sp := te.createSpace(map[string]any{"mode": "send", "max_downloads": 1})
	token := sp["links"].([]any)[0].(map[string]any)["token"].(string)
	a, id, _ := unlockGuest(t, te.ts.URL, token, "")
	b, _, _ := unlockGuest(t, te.ts.URL, token, "")
	for _, name := range []string{"first.txt", "second.txt"} {
		te.tusUploadFull(te.admin, name, "", []byte("hi"), map[string]string{"X-ShareFun-Space-ID": id})
	}
	base := "/api/v1/g/" + id + "/files"
	fid := te.space20(id).Files[0].FileID
	requireStatus(t, te.doJSON(a, "GET", base+"/"+fid+"/preview", nil, nil), 200)
	for _, c := range []*http.Client{a, b} {
		var list struct {
			Files []api.FileDTO `json:"files"`
		}
		if err := json.Unmarshal(requireStatus(t, te.doJSON(c, "GET", base, nil, nil), 200), &list); err != nil || len(list.Files) != 2 {
			t.Fatal("missing file", err)
		}
		for _, f := range list.Files {
			if f.DownloadExhausted != (c == b && f.FileID == fid) {
				t.Fatal("incorrect session-scoped availability")
			}
		}
	}
}

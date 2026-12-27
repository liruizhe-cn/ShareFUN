package zipstream

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type mockLeases struct {
	active map[string]int
}

func (m *mockLeases) Acquire(id string) { m.active[id]++ }
func (m *mockLeases) Release(id string) { m.active[id]-- }

func TestVirtualZipReadSeekerValidAndSeekable(t *testing.T) {
	dir := t.TempDir()
	files := []struct {
		name    string
		rel     string
		content []byte
	}{
		{"hello.txt", "", []byte("Hello ShareFUN 2.0!")},
		{"hello.txt", "", []byte("Duplicate filename different content!")},
		{"empty.txt", "nested/dir", []byte{}},
		{"测试_日本語_🚀.bin", "nested/dir", bytes.Repeat([]byte("ShareFUN-ZIP64-"), 5000)},
	}

	var entries []Entry
	for i, f := range files {
		p := filepath.Join(dir, f.name+string(rune('a'+i)))
		if err := os.WriteFile(p, f.content, 0o600); err != nil {
			t.Fatal(err)
		}
		sh := sha256.Sum256(f.content)
		entries = append(entries, Entry{
			FileID:   string(rune('1' + i)),
			BlobID:   "blob-" + string(rune('a'+i)),
			DiskPath: p,
			RelPath:  f.rel,
			Name:     f.name,
			Size:     uint64(len(f.content)),
			CRC32:    crc32.ChecksumIEEE(f.content),
			SHA256:   hex.EncodeToString(sh[:]),
			ModTime:  time.Now(),
		})
	}

	leases := &mockLeases{active: map[string]int{}}
	zr, err := New(entries, leases)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if len(leases.active) != 4 {
		t.Fatalf("expected 4 leases acquired, got %d", len(leases.active))
	}

	// Read full archive
	full, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if int64(len(full)) != zr.Size() {
		t.Fatalf("len %d != Size() %d", len(full), zr.Size())
	}

	// Test random-access HTTP Range Seek + Read
	if _, err := zr.Seek(128, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	slice := make([]byte, 512)
	n, err := io.ReadFull(zr, slice)
	if err != nil || n != 512 {
		t.Fatalf("ReadFull after seek: %d, %v", n, err)
	}
	if !bytes.Equal(slice, full[128:640]) {
		t.Fatal("seeked range bytes do not match full archive bytes")
	}

	if err := zr.Close(); err != nil {
		t.Fatal(err)
	}
	for id, cnt := range leases.active {
		if cnt != 0 {
			t.Fatalf("lease leak on %s: %d", id, cnt)
		}
	}

	// Verify with Go's standard archive/zip reader (validates headers, CRCs, UTF-8, offsets)
	ar, err := zip.NewReader(bytes.NewReader(full), int64(len(full)))
	if err != nil {
		t.Fatalf("zip.NewReader: %v", err)
	}
	if len(ar.File) != 4 {
		t.Fatalf("expected 4 zip entries, got %d", len(ar.File))
	}
	seenNames := map[string]bool{}
	for _, zf := range ar.File {
		if seenNames[zf.Name] {
			t.Fatalf("duplicate zip entry name: %s", zf.Name)
		}
		seenNames[zf.Name] = true
		rc, err := zf.Open()
		if err != nil {
			t.Fatalf("open %s: %v", zf.Name, err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read %s: %v", zf.Name, err)
		}
		if uint64(len(data)) != zf.UncompressedSize64 {
			t.Fatalf("size mismatch for %s", zf.Name)
		}
	}
}

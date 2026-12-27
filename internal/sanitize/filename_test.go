package sanitize

import (
	"strings"
	"testing"
)

func TestSanitizeFilename(t *testing.T) {
	cases := []struct {
		in      string
		wantSub string
		forbid  string
	}{
		{"../../etc/passwd", "passwd", ".."},
		{"..\\..\\win.ini", "win.ini", ".."},
		{"safe_\u202Egpj.exe", "safe_gpj.exe", "\u202E"},
		{"CON.txt", "_CON.txt", ""},
		{"nul", "_nul", ""},
		{".htaccess", "_.htaccess", ""},
		{"file\r\nSet-Cookie: evil=1", "fileSet-Cookie_ evil=1", "\r"},
		{"报告_テスト_🚀.pdf", "报告_テスト_🚀.pdf", ""},
	}
	for _, tc := range cases {
		got := SanitizeFilename(tc.in)
		if tc.forbid != "" && strings.Contains(got, tc.forbid) {
			t.Errorf("SanitizeFilename(%q) = %q contains forbidden %q", tc.in, got, tc.forbid)
		}
		if tc.wantSub != "" && got != tc.wantSub {
			t.Errorf("SanitizeFilename(%q) = %q, want %q", tc.in, got, tc.wantSub)
		}
	}

	// Ultra-long UTF-8 filename must stay <= 200 bytes and preserve extension
	longName := strings.Repeat("汉", 100) + ".tar.gz"
	got := SanitizeFilename(longName)
	if len(got) > 200 {
		t.Errorf("expected len <= 200, got %d", len(got))
	}
	if !strings.HasSuffix(got, ".tar.gz") {
		t.Errorf("expected .tar.gz preserved, got %q", got)
	}
}

func TestSafeDownloadContentType(t *testing.T) {
	if ct := SafeDownloadContentType("xss.html", []byte("<html><script>alert(1)</script></html>")); ct != "application/octet-stream" {
		t.Fatalf("html must be octet-stream, got %s", ct)
	}
	if ct := SafeDownloadContentType("xss.svg", []byte(`<svg onload="alert(1)"></svg>`)); ct != "application/octet-stream" {
		t.Fatalf("svg must be octet-stream, got %s", ct)
	}
	if ct := SafeDownloadContentType("poly.jpg", []byte("<html><script>1</script></html>")); ct != "application/octet-stream" {
		t.Fatalf("polyglot html-in-jpg must be octet-stream, got %s", ct)
	}
	if ct := SafeDownloadContentType("photo.jpg", []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10}); ct != "image/jpeg" {
		t.Fatalf("real jpeg should be image/jpeg, got %s", ct)
	}
}

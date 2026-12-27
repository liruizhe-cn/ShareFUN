package sanitize

import (
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

var windowsReserved = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {}, "COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {}, "LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

// Safe download MIME allowlist (Agent 12 R1: preserves mobile photo/video/PDF UX while forcing octet-stream for HTML/SVG/JS/XML).
var safeDownloadMIME = map[string]string{
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".webp": "image/webp",
	".gif":  "image/gif",
	".mp4":  "video/mp4",
	".webm": "video/webm",
	".mov":  "video/quicktime",
	".mp3":  "audio/mpeg",
	".wav":  "audio/wav",
	".pdf":  "application/pdf",
	".zip":  "application/zip",
}

func isDangerousRune(r rune) bool {
	if r <= 0x1F || r == 0x7F {
		return true
	}
	if r >= 0x80 && r <= 0x9F {
		return true
	}
	// Unicode BiDi overrides, isolates, invisible spoofing marks (incl. RLO U+202E)
	switch {
	case r >= 0x202A && r <= 0x202E:
		return true
	case r >= 0x2066 && r <= 0x2069:
		return true
	case r == 0x200E || r == 0x200F || r == 0x061C:
		return true
	case r == 0x200B || r == 0x200C || r == 0x200D || r == 0xFEFF:
		return true
	}
	return false
}

// CleanUTF8Field sanitizes user-provided text (uploader name, note, space title/note) safely by Unicode rune count,
// stripping dangerous control/BiDi runes without ever splitting multi-byte UTF-8 characters.
func CleanUTF8Field(raw string, maxRunes int, allowNewlines bool) string {
	if raw == "" {
		return ""
	}
	if !utf8.ValidString(raw) {
		raw = strings.ToValidUTF8(raw, "")
	}
	raw = norm.NFC.String(raw)
	if allowNewlines {
		raw = strings.ReplaceAll(raw, "\r\n", "\n")
		raw = strings.ReplaceAll(raw, "\r", "\n")
	}

	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if allowNewlines && r == '\n' {
			b.WriteRune('\n')
			continue
		}
		if r == '\t' {
			b.WriteByte(' ')
			continue
		}
		if isDangerousRune(r) {
			continue
		}
		b.WriteRune(r)
	}
	s := strings.TrimSpace(b.String())
	if maxRunes <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) > maxRunes {
		return strings.TrimSpace(string(runes[:maxRunes]))
	}
	return s
}

// SanitizeFilename produces a safe, NFC-normalized display filename (max 200 UTF-8 bytes).
func SanitizeFilename(raw string) string {
	if !utf8.ValidString(raw) {
		raw = strings.ToValidUTF8(raw, "_")
	}
	raw = norm.NFC.String(raw)

	// Extract basename across both / and \
	raw = strings.ReplaceAll(raw, "\\", "/")
	if idx := strings.LastIndex(raw, "/"); idx >= 0 {
		raw = raw[idx+1:]
	}

	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if isDangerousRune(r) {
			continue
		}
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	name := strings.TrimSpace(b.String())
	name = strings.TrimRight(name, ". ")

	if name == "" || name == "." || name == ".." {
		return "unnamed_file"
	}
	if strings.HasPrefix(name, ".") {
		name = "_" + name
	}

	// Guard Windows reserved device names
	stem := name
	if dot := strings.IndexByte(name, '.'); dot >= 0 {
		stem = name[:dot]
	}
	if _, reserved := windowsReserved[strings.ToUpper(stem)]; reserved {
		name = "_" + name
	}

	name = truncateUTF8PreserveExt(name, 200)
	if name == "" {
		return "unnamed_file"
	}
	return name
}

// SanitizeRelPath sanitizes a relative directory path (e.g., "proj/src/utils"), stripping traversal segments.
// Returns "" for root-level files.
func SanitizeRelPath(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	if !utf8.ValidString(raw) {
		raw = strings.ToValidUTF8(raw, "_")
	}
	raw = norm.NFC.String(raw)
	raw = strings.ReplaceAll(raw, "\\", "/")
	parts := strings.Split(raw, "/")

	var clean []string
	totalBytes := 0
	for _, seg := range parts {
		if len(clean) >= 16 {
			break
		}
		s := strings.TrimSpace(seg)
		if s == "" || s == "." || s == ".." {
			continue
		}
		// Strip drive prefixes like C:
		if len(s) == 2 && s[1] == ':' && unicode.IsLetter(rune(s[0])) {
			continue
		}
		s = SanitizeFilename(s)
		if s == "unnamed_file" {
			continue
		}
		if totalBytes+len(s)+1 > 512 {
			break
		}
		clean = append(clean, s)
		totalBytes += len(s) + 1
	}
	return strings.Join(clean, "/")
}

// SplitRelPathAndName accepts either a full relative path ("dir/sub/file.txt") or filename.
func SplitRelPathAndName(rawPath, fallbackName string) (relDir, filename string) {
	if strings.TrimSpace(rawPath) != "" {
		p := strings.ReplaceAll(rawPath, "\\", "/")
		p = strings.TrimLeft(p, "/")
		if idx := strings.LastIndex(p, "/"); idx >= 0 {
			relDir = SanitizeRelPath(p[:idx])
			filename = SanitizeFilename(p[idx+1:])
			return relDir, filename
		}
		return "", SanitizeFilename(p)
	}
	return "", SanitizeFilename(fallbackName)
}

// CanonicalKey computes casefolded NFC key for cross-OS collision detection.
func CanonicalKey(relPath, filename string) string {
	full := filename
	if relPath != "" {
		full = relPath + "/" + filename
	}
	return cases.Fold().String(norm.NFC.String(full))
}

// SplitCompoundExt splits filename into stem and extension, preserving compound extensions like .tar.gz.
func SplitCompoundExt(name string) (stem, ext string) {
	lower := strings.ToLower(name)
	for _, compound := range []string{".tar.gz", ".tar.bz2", ".tar.xz", ".tar.zst"} {
		if strings.HasSuffix(lower, compound) && len(name) > len(compound) {
			return name[:len(name)-len(compound)], name[len(name)-len(compound):]
		}
	}
	e := path.Ext(name)
	if e != "" && len(e) <= 12 && len(e) < len(name) {
		return name[:len(name)-len(e)], e
	}
	return name, ""
}

// DisambiguateName appends " (n)" before the file extension.
func DisambiguateName(name string, n int) string {
	stem, ext := SplitCompoundExt(name)
	suffix := fmt.Sprintf(" (%d)", n)
	maxStemBytes := 200 - len(ext) - len(suffix)
	if maxStemBytes < 8 {
		maxStemBytes = 8
	}
	stem = truncateUTF8Bytes(stem, maxStemBytes)
	return stem + suffix + ext
}

// ContentDispositionAttachment builds an RFC 6266 + RFC 5987 UTF-8 safe attachment header.
func ContentDispositionAttachment(filename string) string {
	safe := SanitizeFilename(filename)
	var ascii strings.Builder
	for _, r := range safe {
		if r >= 0x20 && r <= 0x7E && r != '"' && r != '\\' && r != ';' {
			ascii.WriteRune(r)
		} else {
			ascii.WriteByte('_')
		}
	}
	fallback := ascii.String()
	if strings.Trim(fallback, "_") == "" {
		_, ext := SplitCompoundExt(safe)
		fallback = "download" + ext
	}
	encoded := strings.ReplaceAll(url.QueryEscape(safe), "+", "%20")
	return fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, fallback, encoded)
}

// SafeDownloadContentType returns a strictly allowlisted MIME type (verified against sniffed bytes)
// or falls back to application/octet-stream so active content (HTML/SVG/JS/XML) can never execute.
func SafeDownloadContentType(filename string, headBytes []byte) string {
	ext := strings.ToLower(path.Ext(filename))
	allowed, ok := safeDownloadMIME[ext]
	if !ok {
		return "application/octet-stream"
	}
	if len(headBytes) > 0 {
		sniffed := http.DetectContentType(headBytes)
		baseSniffed, _, _ := mime.ParseMediaType(sniffed)
		// Never trust extension if content sniffs as HTML, XML, SVG, or script
		if strings.Contains(baseSniffed, "html") || strings.Contains(baseSniffed, "xml") || strings.Contains(baseSniffed, "svg") || strings.Contains(baseSniffed, "javascript") {
			return "application/octet-stream"
		}
	}
	return allowed
}

func truncateUTF8PreserveExt(name string, maxBytes int) string {
	if len(name) <= maxBytes {
		return name
	}
	stem, ext := SplitCompoundExt(name)
	if len(ext) >= maxBytes-8 {
		return truncateUTF8Bytes(name, maxBytes)
	}
	return truncateUTF8Bytes(stem, maxBytes-len(ext)) + ext
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		n = i
	}
	return strings.TrimRight(s[:n], ". ")
}

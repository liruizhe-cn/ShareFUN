package api

import (
	"bytes"
	"encoding/binary"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
	"unicode/utf8"
)

// Previews use the *same* auth, visibility, storage leases, quota, rate limits
// and attachment/CSP headers as /download. The client fetches on demand and
// renders only an inert text node or a typed media blob. Never serve HTML/SVG,
// a user-supplied MIME type or rich text as inline documents on this origin.
func previewType(w http.ResponseWriter, f *os.File, name string, size int64, head []byte) string {
	ext := strings.ToLower(path.Ext(name))
	kind := http.DetectContentType(head)
	unsupported := func() string {
		writeError(w, http.StatusUnsupportedMediaType, "PREVIEW_UNSUPPORTED", "此文件无法安全预览，请下载后打开")
		return ""
	}
	tooLarge := func() string {
		writeError(w, http.StatusRequestEntityTooLarge, "PREVIEW_TOO_LARGE", "文件过大，请下载后打开")
		return ""
	}
	switch ext {
	case ".txt", ".md", ".csv", ".log", ".json":
		if size > 1<<20 {
			return tooLarge()
		}
		if !strings.HasPrefix(kind, "text/plain") {
			return unsupported()
		}
		buf := make([]byte, size)
		if _, err := f.ReadAt(buf, 0); err != nil || !utf8.Valid(buf) || bytes.IndexByte(buf, 0) >= 0 {
			return unsupported()
		}
		return "text/plain; charset=utf-8"
	case ".jpg", ".jpeg", ".png", ".webp":
		if size > 12<<20 {
			return tooLarge()
		}
		// Bound the decoded surface too. Compressed size alone does not place
		// a useful upper bound on browser memory when opening unknown uploads.
		reader := io.NewSectionReader(f, 0, 1<<20)
		var width, height int
		switch {
		case ext == ".png" && kind == "image/png":
			cfg, err := png.DecodeConfig(reader)
			if err != nil {
				return unsupported()
			}
			width, height = cfg.Width, cfg.Height
		case (ext == ".jpg" || ext == ".jpeg") && kind == "image/jpeg":
			cfg, err := jpeg.DecodeConfig(reader)
			if err != nil {
				return unsupported()
			}
			width, height = cfg.Width, cfg.Height
		case ext == ".webp" && kind == "image/webp":
			width, height = webpPreviewSize(head)
		default:
			return unsupported()
		}
		if width <= 0 || height <= 0 {
			return unsupported()
		}
		if width > 16384 || height > 16384 || width*height > 24_000_000 {
			return tooLarge()
		}
		return kind
	case ".mp3", ".mp4", ".webm":
		if size > 32<<20 {
			return tooLarge()
		}
		if (ext == ".mp4" && kind == "video/mp4") || (ext == ".webm" && kind == "video/webm") ||
			(ext == ".mp3" && kind == "audio/mpeg") {
			return kind
		}
		// Tagless MP3 can begin at a Layer III frame instead of an ID3 header.
		if ext == ".mp3" && len(head) >= 4 && head[0] == 0xff && head[1]&0xe6 == 0xe2 &&
			head[1]&0x18 != 8 && head[2]&0xf0 != 0xf0 && head[2]&0x0c != 0x0c {
			return "audio/mpeg"
		}
	}
	return unsupported()
}

// The three WebP header layouts store dimensions differently. Animated WebP
// may have unbounded frame counts, so it is left to the download path.
func webpPreviewSize(h []byte) (int, int) {
	if len(h) < 30 {
		return 0, 0
	}
	switch string(h[12:16]) {
	case "VP8 ":
		if string(h[23:26]) == "\x9d\x01\x2a" {
			return int(binary.LittleEndian.Uint16(h[26:]) & 0x3fff), int(binary.LittleEndian.Uint16(h[28:]) & 0x3fff)
		}
	case "VP8L":
		if h[20] == 0x2f {
			v := binary.LittleEndian.Uint32(h[21:])
			return int(v&0x3fff) + 1, int((v>>14)&0x3fff) + 1
		}
	case "VP8X":
		if h[20]&2 == 0 {
			u24 := func(v []byte) int { return int(v[0]) | int(v[1])<<8 | int(v[2])<<16 }
			return u24(h[24:]) + 1, u24(h[27:]) + 1
		}
	}
	return 0, 0
}

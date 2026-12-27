package zipstream

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"sharefun/internal/sanitize"
)

const (
	localFileHeaderSig   = 0x04034b50
	centralDirHeaderSig  = 0x02014b50
	zip64EndOfCDSig      = 0x06064b50
	zip64EndOfCDLocSig   = 0x07064b50
	endOfCDSig           = 0x06054b50
	zip64ExtraID         = 0x0001
	zipMethodStore       = 0
	zipFlagUTF8          = 1 << 11 // General Purpose Bit 11 for UTF-8 filenames
	uint32Max            = 0xFFFFFFFF
	uint16Max            = 0xFFFF
)

// Entry describes one committed immutable file to include in the deterministic ZIP64 archive.
type Entry struct {
	FileID   string
	BlobID   string
	DiskPath string
	RelPath  string
	Name     string
	Size     uint64
	CRC32    uint32
	SHA256   string
	ModTime  time.Time
}

type LeaseTracker interface {
	Acquire(blobID string)
	Release(blobID string)
}

type span struct {
	start    int64
	end      int64 // exclusive
	mem      []byte
	diskPath string
}

// VirtualZipReadSeeker is a deterministic, zero-temp-disk, O(1)-FD, O(1)-RAM ZIP64 Store io.ReadSeeker.
// Supports exact Content-Length, manifest ETag, full HTTP Range resume, and macOS Finder/ditto compatibility.
type VirtualZipReadSeeker struct {
	spans       []span
	totalSize   int64
	etag        string
	pos         int64
	curSpanIdx  int
	curFile     *os.File
	leases      LeaseTracker
	leasedBlobs []string
	closed      bool
}

// New builds a deterministic ZIP64 Store archive span table and acquires blob leases.
func New(entries []Entry, leases LeaseTracker) (*VirtualZipReadSeeker, error) {
	if len(entries) == 0 {
		return nil, errors.New("no files to archive")
	}

	// Deterministic order + collision deduplication (case-insensitive for macOS/Windows safety)
	ordered := make([]Entry, len(entries))
	copy(ordered, entries)
	sort.Slice(ordered, func(i, j int) bool {
		pi := buildZipPath(ordered[i].RelPath, ordered[i].Name)
		pj := buildZipPath(ordered[j].RelPath, ordered[j].Name)
		if pi != pj {
			return pi < pj
		}
		return ordered[i].FileID < ordered[j].FileID
	})

	usedPaths := make(map[string]int, len(ordered))
	finalNames := make([]string, len(ordered))
	etagHash := sha256.New()

	for i, e := range ordered {
		zp := buildZipPath(e.RelPath, e.Name)
		zp = deduplicateZipPath(zp, usedPaths)
		finalNames[i] = zp
		_, _ = fmt.Fprintf(etagHash, "%s|%s|%d|%08x\n", zp, e.SHA256, e.Size, e.CRC32)
	}

	// Acquire blob leases before serving bytes so mid-download deletion never breaks open streams
	leased := make([]string, 0, len(ordered))
	if leases != nil {
		seen := make(map[string]struct{}, len(ordered))
		for _, e := range ordered {
			if _, dup := seen[e.BlobID]; !dup {
				leases.Acquire(e.BlobID)
				seen[e.BlobID] = struct{}{}
				leased = append(leased, e.BlobID)
			}
		}
	}

	spans := make([]span, 0, len(ordered)*2+1)
	cdBuf := bytes.NewBuffer(make([]byte, 0, len(ordered)*96))
	var offset uint64

	for i, e := range ordered {
		nameBytes := []byte(finalNames[i])
		dosTime, dosDate := toDOSTimeDate(e.ModTime)
		localOffset := offset

		needZip64Size := e.Size >= uint32Max
		needZip64Offset := localOffset >= uint32Max

		// Build Local File Header (LFH)
		var lfhExtra []byte
		lfhVersion := uint16(20)
		lfhCompSize := uint32(e.Size)
		lfhUncompSize := uint32(e.Size)
		if needZip64Size {
			lfhVersion = 45
			lfhCompSize = uint32Max
			lfhUncompSize = uint32Max
			lfhExtra = make([]byte, 4+16)
			binary.LittleEndian.PutUint16(lfhExtra[0:2], zip64ExtraID)
			binary.LittleEndian.PutUint16(lfhExtra[2:4], 16)
			binary.LittleEndian.PutUint64(lfhExtra[4:12], e.Size)
			binary.LittleEndian.PutUint64(lfhExtra[12:20], e.Size)
		}

		lfh := make([]byte, 30+len(nameBytes)+len(lfhExtra))
		binary.LittleEndian.PutUint32(lfh[0:4], localFileHeaderSig)
		binary.LittleEndian.PutUint16(lfh[4:6], lfhVersion)
		binary.LittleEndian.PutUint16(lfh[6:8], zipFlagUTF8)
		binary.LittleEndian.PutUint16(lfh[8:10], zipMethodStore)
		binary.LittleEndian.PutUint16(lfh[10:12], dosTime)
		binary.LittleEndian.PutUint16(lfh[12:14], dosDate)
		binary.LittleEndian.PutUint32(lfh[14:18], e.CRC32)
		binary.LittleEndian.PutUint32(lfh[18:22], lfhCompSize)
		binary.LittleEndian.PutUint32(lfh[22:26], lfhUncompSize)
		binary.LittleEndian.PutUint16(lfh[26:28], uint16(len(nameBytes)))
		binary.LittleEndian.PutUint16(lfh[28:30], uint16(len(lfhExtra)))
		copy(lfh[30:], nameBytes)
		copy(lfh[30+len(nameBytes):], lfhExtra)

		spans = append(spans, span{
			start: int64(offset),
			end:   int64(offset + uint64(len(lfh))),
			mem:   lfh,
		})
		offset += uint64(len(lfh))

		if e.Size > 0 {
			spans = append(spans, span{
				start:    int64(offset),
				end:      int64(offset + e.Size),
				diskPath: e.DiskPath,
			})
			offset += e.Size
		}

		// Build Central Directory Header (CDH)
		var cdExtra bytes.Buffer
		cdVersionExtract := uint16(20)
		cdCompSize := uint32(e.Size)
		cdUncompSize := uint32(e.Size)
		cdRelOffset := uint32(localOffset)
		if needZip64Size || needZip64Offset {
			cdVersionExtract = 45
			var payload bytes.Buffer
			if needZip64Size {
				cdUncompSize = uint32Max
				cdCompSize = uint32Max
				_ = binary.Write(&payload, binary.LittleEndian, e.Size)
				_ = binary.Write(&payload, binary.LittleEndian, e.Size)
			}
			if needZip64Offset {
				cdRelOffset = uint32Max
				_ = binary.Write(&payload, binary.LittleEndian, localOffset)
			}
			_ = binary.Write(&cdExtra, binary.LittleEndian, uint16(zip64ExtraID))
			_ = binary.Write(&cdExtra, binary.LittleEndian, uint16(payload.Len()))
			cdExtra.Write(payload.Bytes())
		}

		cdExtraBytes := cdExtra.Bytes()
		cdh := make([]byte, 46+len(nameBytes)+len(cdExtraBytes))
		binary.LittleEndian.PutUint32(cdh[0:4], centralDirHeaderSig)
		binary.LittleEndian.PutUint16(cdh[4:6], (3<<8)|cdVersionExtract) // UNIX made-by + version
		binary.LittleEndian.PutUint16(cdh[6:8], cdVersionExtract)
		binary.LittleEndian.PutUint16(cdh[8:10], zipFlagUTF8)
		binary.LittleEndian.PutUint16(cdh[10:12], zipMethodStore)
		binary.LittleEndian.PutUint16(cdh[12:14], dosTime)
		binary.LittleEndian.PutUint16(cdh[14:16], dosDate)
		binary.LittleEndian.PutUint32(cdh[16:20], e.CRC32)
		binary.LittleEndian.PutUint32(cdh[20:24], cdCompSize)
		binary.LittleEndian.PutUint32(cdh[24:28], cdUncompSize)
		binary.LittleEndian.PutUint16(cdh[28:30], uint16(len(nameBytes)))
		binary.LittleEndian.PutUint16(cdh[30:32], uint16(len(cdExtraBytes)))
		binary.LittleEndian.PutUint16(cdh[32:34], 0)          // comment len
		binary.LittleEndian.PutUint16(cdh[34:36], 0)          // disk start
		binary.LittleEndian.PutUint16(cdh[36:38], 0)          // internal attrs
		binary.LittleEndian.PutUint32(cdh[38:42], 0100644<<16) // regular file mode
		binary.LittleEndian.PutUint32(cdh[42:46], cdRelOffset)
		copy(cdh[46:], nameBytes)
		copy(cdh[46+len(nameBytes):], cdExtraBytes)
		cdBuf.Write(cdh)
	}

	cdOffset := offset
	cdSize := uint64(cdBuf.Len())
	numEntries := uint64(len(ordered))
	needZip64EOCD := numEntries >= uint16Max || cdSize >= uint32Max || cdOffset >= uint32Max

	if needZip64EOCD {
		z64EOCDOffset := cdOffset + cdSize
		var z64 [56]byte
		binary.LittleEndian.PutUint32(z64[0:4], zip64EndOfCDSig)
		binary.LittleEndian.PutUint64(z64[4:12], 44) // remaining record bytes
		binary.LittleEndian.PutUint16(z64[12:14], (3<<8)|45)
		binary.LittleEndian.PutUint16(z64[14:16], 45)
		binary.LittleEndian.PutUint32(z64[16:20], 0)
		binary.LittleEndian.PutUint32(z64[20:24], 0)
		binary.LittleEndian.PutUint64(z64[24:32], numEntries)
		binary.LittleEndian.PutUint64(z64[32:40], numEntries)
		binary.LittleEndian.PutUint64(z64[40:48], cdSize)
		binary.LittleEndian.PutUint64(z64[48:56], cdOffset)
		cdBuf.Write(z64[:])

		var loc [20]byte
		binary.LittleEndian.PutUint32(loc[0:4], zip64EndOfCDLocSig)
		binary.LittleEndian.PutUint32(loc[4:8], 0)
		binary.LittleEndian.PutUint64(loc[8:16], z64EOCDOffset)
		binary.LittleEndian.PutUint32(loc[16:20], 1)
		cdBuf.Write(loc[:])
	}

	eocdEntries := uint16(numEntries)
	if numEntries >= uint16Max {
		eocdEntries = uint16Max
	}
	eocdCDSize := uint32(cdSize)
	if cdSize >= uint32Max {
		eocdCDSize = uint32Max
	}
	eocdCDOffset := uint32(cdOffset)
	if cdOffset >= uint32Max {
		eocdCDOffset = uint32Max
	}

	var eocd [22]byte
	binary.LittleEndian.PutUint32(eocd[0:4], endOfCDSig)
	binary.LittleEndian.PutUint16(eocd[4:6], 0)
	binary.LittleEndian.PutUint16(eocd[6:8], 0)
	binary.LittleEndian.PutUint16(eocd[8:10], eocdEntries)
	binary.LittleEndian.PutUint16(eocd[10:12], eocdEntries)
	binary.LittleEndian.PutUint32(eocd[12:16], eocdCDSize)
	binary.LittleEndian.PutUint32(eocd[16:20], eocdCDOffset)
	binary.LittleEndian.PutUint16(eocd[20:22], 0)
	cdBuf.Write(eocd[:])

	tail := cdBuf.Bytes()
	spans = append(spans, span{
		start: int64(offset),
		end:   int64(offset + uint64(len(tail))),
		mem:   tail,
	})
	offset += uint64(len(tail))

	return &VirtualZipReadSeeker{
		spans:       spans,
		totalSize:   int64(offset),
		etag:        `"zip-` + hex.EncodeToString(etagHash.Sum(nil))[:24] + `"`,
		curSpanIdx:  -1,
		leases:      leases,
		leasedBlobs: leased,
	}, nil
}

func (z *VirtualZipReadSeeker) Size() int64  { return z.totalSize }
func (z *VirtualZipReadSeeker) ETag() string { return z.etag }

func (z *VirtualZipReadSeeker) Seek(offset int64, whence int) (int64, error) {
	var target int64
	switch whence {
	case io.SeekStart:
		target = offset
	case io.SeekCurrent:
		target = z.pos + offset
	case io.SeekEnd:
		target = z.totalSize + offset
	default:
		return 0, errors.New("invalid whence")
	}
	if target < 0 {
		return 0, errors.New("negative seek offset")
	}
	z.pos = target
	return z.pos, nil
}

func (z *VirtualZipReadSeeker) Read(p []byte) (int, error) {
	if z.pos >= z.totalSize {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}

	idx := z.findSpan(z.pos)
	if idx < 0 {
		return 0, io.EOF
	}
	sp := z.spans[idx]
	rel := z.pos - sp.start
	avail := sp.end - z.pos
	toRead := int64(len(p))
	if toRead > avail {
		toRead = avail
	}

	if sp.mem != nil {
		n := copy(p[:toRead], sp.mem[rel:rel+toRead])
		z.pos += int64(n)
		return n, nil
	}

	// Lazily open at most 1 file descriptor at a time
	if z.curSpanIdx != idx || z.curFile == nil {
		z.closeCurFile()
		f, err := os.Open(sp.diskPath)
		if err != nil {
			return 0, err
		}
		z.curFile = f
		z.curSpanIdx = idx
	}
	n, err := z.curFile.ReadAt(p[:toRead], rel)
	z.pos += int64(n)
	if z.pos >= sp.end {
		z.closeCurFile()
	}
	if err == io.EOF && z.pos < z.totalSize {
		err = nil
	}
	return n, err
}

func (z *VirtualZipReadSeeker) Close() error {
	if z.closed {
		return nil
	}
	z.closed = true
	z.closeCurFile()
	if z.leases != nil {
		for _, id := range z.leasedBlobs {
			z.leases.Release(id)
		}
	}
	return nil
}

func (z *VirtualZipReadSeeker) closeCurFile() {
	if z.curFile != nil {
		_ = z.curFile.Close()
		z.curFile = nil
		z.curSpanIdx = -1
	}
}

func (z *VirtualZipReadSeeker) findSpan(pos int64) int {
	lo, hi := 0, len(z.spans)-1
	for lo <= hi {
		mid := (lo + hi) / 2
		sp := z.spans[mid]
		if pos < sp.start {
			hi = mid - 1
		} else if pos >= sp.end {
			lo = mid + 1
		} else {
			return mid
		}
	}
	return -1
}

func buildZipPath(relPath, name string) string {
	cleanDir := sanitize.SanitizeRelPath(relPath)
	cleanName := sanitize.SanitizeFilename(name)
	if cleanDir == "" {
		return cleanName
	}
	return cleanDir + "/" + cleanName
}

func deduplicateZipPath(zp string, used map[string]int) string {
	key := strings.ToLower(zp)
	if _, exists := used[key]; !exists {
		used[key] = 1
		return zp
	}
	dir := ""
	base := zp
	if idx := strings.LastIndex(zp, "/"); idx >= 0 {
		dir = zp[:idx+1]
		base = zp[idx+1:]
	}
	for n := used[key]; ; n++ {
		candidate := dir + sanitize.DisambiguateName(base, n)
		ckey := strings.ToLower(candidate)
		if _, exists := used[ckey]; !exists {
			used[key] = n + 1
			used[ckey] = 1
			return candidate
		}
	}
}

func toDOSTimeDate(t time.Time) (uint16, uint16) {
	if t.IsZero() {
		t = time.Now()
	}
	t = t.Local()
	year := t.Year()
	if year < 1980 {
		year = 1980
	} else if year > 2107 {
		year = 2107
	}
	dosDate := uint16(((year - 1980) << 9) | (int(t.Month()) << 5) | t.Day())
	dosTime := uint16((t.Hour() << 11) | (t.Minute() << 5) | (t.Second() / 2))
	return dosTime, dosDate
}

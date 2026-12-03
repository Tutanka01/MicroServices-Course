package task

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

// Limits of a package (implementation plan §7). They are the limits of
// file-service for the kinds package and asset.
const (
	// MaxPackageBytes bounds the ZIP file.
	MaxPackageBytes = 200 << 20
	// MaxPackageAssetBytes bounds one asset in the ZIP.
	MaxPackageAssetBytes = 100 << 20
	// maxZipEntries is every asset of a task plus the manifest.
	maxZipEntries = domain.MaxPackageAssets + 1
	// maxEntryNameBytes bounds an entry name ("instagram/video_script_12.webp" is 30).
	maxEntryNameBytes = 128
)

// zipTempPattern names the temporary files of the ZIP builder (os.CreateTemp).
const zipTempPattern = "gw-package-*.zip"

// Errors of the ZIP builder.
var (
	// ErrUnsafeEntryName marks an entry name refused by safeEntryName: a bug,
	// since names are built from enums only.
	ErrUnsafeEntryName = errors.New("unsafe zip entry name")
	errArchiveTooLarge = errors.New("zip archive over its size limit")
	errEntryTooLarge   = errors.New("zip entry over its size limit")
	errTooManyEntries  = errors.New("too many zip entries")
	errZipClosed       = errors.New("zip archive already finished or removed")
)

// EntryMethod is the compression of an entry of this content type: Deflate
// for text, Store for media (already compressed: deflating them again only
// costs CPU).
func EntryMethod(contentType string) uint16 {
	if strings.HasPrefix(contentType, "text/") || contentType == "application/json" {
		return zip.Deflate
	}
	return zip.Store
}

// ZipBuilder writes a ZIP archive into a temporary file, one entry at a time:
// nothing is held in memory but the current copy buffer. The archive, its
// entries and their number are size-limited, and entry names are checked by
// safeEntryName.
//
// Call Remove when done (defer it right after NewZipBuilder): it deletes the
// temporary file, whatever happened.
type ZipBuilder struct {
	file     *os.File
	out      *limitedHashWriter
	zw       *zip.Writer
	modified time.Time
	names    map[string]bool
	done     bool // Finish or Remove called
	removed  bool
}

// NewZipBuilder creates the temporary file in dir (os.TempDir() when "") for
// an archive of at most maxBytes. Entries are dated modified.
func NewZipBuilder(dir string, maxBytes int64, modified time.Time) (*ZipBuilder, error) {
	f, err := os.CreateTemp(dir, zipTempPattern)
	if err != nil {
		return nil, internalError(fmt.Errorf("create temporary zip file: %w", err))
	}
	out := &limitedHashWriter{w: f, h: sha256.New(), max: maxBytes}
	return &ZipBuilder{
		file:     f,
		out:      out,
		zw:       zip.NewWriter(out),
		modified: modified.UTC(),
		names:    map[string]bool{},
	}, nil
}

// Add writes an entry named name with the bytes of r, at most limit of them,
// compressed with method (EntryMethod). It returns the number of bytes read
// from r.
//
// Errors: INPUT_TOO_LARGE *domain.TaskError when r holds more than limit
// bytes or the archive goes over its limit; INTERNAL_ERROR for a refused
// name (ErrUnsafeEntryName, not retryable) or a local write failure. A read
// error of r is returned wrapped, unchanged (errors.Is / errors.As work). The
// archive must not be used after an error: an entry may be half written.
func (z *ZipBuilder) Add(name string, method uint16, r io.Reader, limit int64) (int64, error) {
	switch {
	case z.done:
		return 0, internalError(errZipClosed)
	case len(z.names) >= maxZipEntries:
		return 0, domain.NewError(domain.CodeInputTooLarge, fmt.Errorf("%w: limit is %d", errTooManyEntries, maxZipEntries))
	case method != zip.Store && method != zip.Deflate:
		return 0, programError("unknown zip method %d", method)
	}
	if err := safeEntryName(name); err != nil {
		return 0, err
	}
	key := strings.ToLower(name) // also unique on case-insensitive file systems
	if z.names[key] {
		return 0, unsafeName("duplicate entry %q", name)
	}
	z.names[key] = true

	hdr := &zip.FileHeader{Name: name, Method: method, Modified: z.modified}
	hdr.SetMode(0o644)
	w, err := z.zw.CreateHeader(hdr)
	if err != nil {
		return 0, z.writeError(err)
	}
	src := &limitedReader{r: r, max: limit}
	n, err := io.Copy(w, src)
	switch {
	case errors.Is(err, errEntryTooLarge):
		return n, domain.NewError(domain.CodeInputTooLarge, fmt.Errorf("zip entry %q: %w: limit is %d", name, err, limit))
	case err != nil && src.err != nil:
		return n, fmt.Errorf("zip entry %q: read: %w", name, err) // the source failed
	case err != nil:
		return n, z.writeError(err)
	}
	// zip.Writer buffers its output: flush it, so that the archive limit is
	// checked at each entry, not only at Finish.
	if err := z.zw.Flush(); err != nil {
		return n, z.writeError(err)
	}
	return n, nil
}

// Archive is a finished ZIP.
type Archive struct {
	// Body reads the archive from its first byte; it is valid until Remove.
	// It is a plain file reader, never a pipe: an upload can be timed out
	// while it reads.
	Body *io.SectionReader
	Size int64
	// SHA256 is the lowercase hex SHA-256 of the archive.
	SHA256 string
}

// Finish writes the central directory and returns the archive. The error of
// zip.Writer.Close is checked: without the central directory the ZIP is
// unreadable.
func (z *ZipBuilder) Finish() (Archive, error) {
	if z.done {
		return Archive{}, internalError(errZipClosed)
	}
	z.done = true
	if err := z.zw.Close(); err != nil {
		return Archive{}, z.writeError(err)
	}
	return Archive{
		Body:   io.NewSectionReader(z.file, 0, z.out.n),
		Size:   z.out.n,
		SHA256: hex.EncodeToString(z.out.h.Sum(nil)),
	}, nil
}

// Remove closes and deletes the temporary file. It may be called more than
// once, and after a failure.
func (z *ZipBuilder) Remove() {
	if z.removed {
		return
	}
	z.done, z.removed = true, true
	_ = z.file.Close()
	_ = os.Remove(z.file.Name())
}

// writeError maps an error of the archive writer.
func (z *ZipBuilder) writeError(err error) error {
	if errors.Is(err, errArchiveTooLarge) {
		return domain.NewError(domain.CodeInputTooLarge, fmt.Errorf("%w: limit is %d", err, z.out.max))
	}
	return internalError(fmt.Errorf("write zip: %w", err))
}

// safeEntryName refuses any name that could escape the archive root or
// clash with another entry once extracted: only lower-case letters, digits,
// "_", "-", "." and "/" separators; no leading "/", no empty, "." or ".."
// segment (path.Clean(name) == name), no "\", no NUL. Names are built from
// enums, so a refusal is a bug.
func safeEntryName(name string) error {
	switch {
	case name == "" || len(name) > maxEntryNameBytes:
		return unsafeName("entry name of %d bytes", len(name))
	case strings.HasPrefix(name, "/"):
		return unsafeName("absolute entry name %q", name)
	case strings.ContainsAny(name, "\\\x00"):
		return unsafeName("entry name %q holds a backslash or NUL", name)
	case path.Clean(name) != name:
		return unsafeName("entry name %q is not clean", name)
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "." || seg == ".." {
			return unsafeName("entry name %q has a dot segment", name)
		}
	}
	if strings.IndexFunc(name, notEntryRune) >= 0 {
		return unsafeName("entry name %q has a character outside [a-z0-9_./-]", name)
	}
	return nil
}

// notEntryRune reports whether r may not appear in an entry name.
func notEntryRune(r rune) bool {
	return !strings.ContainsRune(entryRunes, r)
}

const entryRunes = "abcdefghijklmnopqrstuvwxyz0123456789_-./"

func unsafeName(format string, args ...any) error {
	return programError("%w: %s", ErrUnsafeEntryName, fmt.Sprintf(format, args...))
}

// programError is an error of the worker itself (a bug): it is not retried.
func programError(format string, args ...any) *domain.TaskError {
	te := domain.NewError(domain.CodeInternalError, fmt.Errorf(format, args...))
	te.Retryable = false
	return te
}

// internalError is a local failure (disk full…): retried within the budget.
func internalError(err error) *domain.TaskError {
	return domain.NewError(domain.CodeInternalError, err)
}

// limitedHashWriter counts and hashes what it writes, and refuses to write
// past max bytes.
type limitedHashWriter struct {
	w   io.Writer
	h   hash.Hash
	n   int64
	max int64
}

func (l *limitedHashWriter) Write(p []byte) (int, error) {
	if l.n+int64(len(p)) > l.max {
		return 0, errArchiveTooLarge
	}
	n, err := l.w.Write(p)
	l.h.Write(p[:n])
	l.n += int64(n)
	return n, err
}

// limitedReader reads at most max bytes of r: one more byte fails with
// errEntryTooLarge. err keeps the error of r itself.
type limitedReader struct {
	r    io.Reader
	max  int64
	read int64
	err  error
}

func (l *limitedReader) Read(p []byte) (int, error) {
	if room := l.max + 1 - l.read; int64(len(p)) > room {
		p = p[:room]
	}
	n, err := l.r.Read(p)
	l.read += int64(n)
	if l.read > l.max {
		return n, errEntryTooLarge
	}
	if err != nil && !errors.Is(err, io.EOF) {
		l.err = err
	}
	return n, err
}

// SweepTempPackages removes the temporary ZIP files of dir (os.TempDir() when
// "") older than age: those left behind by a crashed worker. Younger files may
// belong to a running worker that shares the directory. It returns the
// number of files removed.
func SweepTempPackages(dir string, age time.Duration, now time.Time) (int, error) {
	if dir == "" {
		dir = os.TempDir()
	}
	matches, err := filepath.Glob(filepath.Join(dir, zipTempPattern))
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, m := range matches {
		info, err := os.Lstat(m)
		if err != nil || !info.Mode().IsRegular() || now.Sub(info.ModTime()) < age {
			continue
		}
		if os.Remove(m) == nil {
			removed++
		}
	}
	return removed, nil
}

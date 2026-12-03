package task_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/task"
)

// newZip returns a builder writing in a test directory, removed at the end.
func newZip(t *testing.T, maxBytes int64) (*task.ZipBuilder, string) {
	t.Helper()
	dir := t.TempDir()
	z, err := task.NewZipBuilder(dir, maxBytes, fixedNow)
	require.NoError(t, err)
	t.Cleanup(z.Remove)
	return z, dir
}

// openZip reads a finished archive back.
func openZip(t *testing.T, a task.Archive) (*zip.Reader, []byte) {
	t.Helper()
	data, err := io.ReadAll(io.NewSectionReader(a.Body, 0, a.Size))
	require.NoError(t, err)
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	return r, data
}

func entryContent(t *testing.T, f *zip.File) []byte {
	t.Helper()
	rc, err := f.Open()
	require.NoError(t, err)
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(rc)
	require.NoError(t, err)
	return data
}

func tempFiles(t *testing.T, dir string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "*"))
	require.NoError(t, err)
	return matches
}

func TestZipBuilderWritesAReadableArchive(t *testing.T) {
	z, dir := newZip(t, task.MaxPackageBytes)
	text := []byte(strings.Repeat("# Title\n\nSome text. ", 200))
	media := bytes.Repeat([]byte{0x89, 'P', 'N', 'G', 1, 2, 3}, 300)

	n, err := z.Add("linkedin/post.md", task.EntryMethod("text/markdown"), bytes.NewReader(text), task.MaxPackageAssetBytes)
	require.NoError(t, err)
	assert.Equal(t, int64(len(text)), n)
	n, err = z.Add("linkedin/image.png", task.EntryMethod("image/png"), bytes.NewReader(media), task.MaxPackageAssetBytes)
	require.NoError(t, err)
	assert.Equal(t, int64(len(media)), n)
	_, err = z.Add(task.ManifestName, task.EntryMethod("application/json"), strings.NewReader(`{"ok":true}`), 1<<20)
	require.NoError(t, err)

	a, err := z.Finish()
	require.NoError(t, err)
	r, data := openZip(t, a)
	sum := sha256.Sum256(data)
	assert.Equal(t, hex.EncodeToString(sum[:]), a.SHA256)
	assert.Equal(t, int64(len(data)), a.Size)
	info, err := os.Stat(tempFiles(t, dir)[0])
	require.NoError(t, err)
	assert.Equal(t, a.Size, info.Size(), "the temporary file is the archive")

	require.Len(t, r.File, 3)
	want := []struct {
		name   string
		method uint16
		data   []byte
	}{
		{"linkedin/post.md", zip.Deflate, text},
		{"linkedin/image.png", zip.Store, media},
		{"manifest.json", zip.Deflate, []byte(`{"ok":true}`)},
	}
	for i, w := range want {
		f := r.File[i]
		assert.Equal(t, w.name, f.Name)
		assert.Equal(t, w.method, f.Method, w.name)
		assert.Equal(t, w.data, entryContent(t, f), w.name)
		assert.WithinDuration(t, fixedNow, f.Modified, time.Second, "entries are dated")
		assert.Equal(t, os.FileMode(0o644), f.Mode().Perm())
	}
	assert.Less(t, int(r.File[0].CompressedSize64), len(text), "text is deflated")
}

func TestZipBuilderManifestOnly(t *testing.T) {
	z, _ := newZip(t, task.MaxPackageBytes)
	_, err := z.Add(task.ManifestName, zip.Deflate, strings.NewReader("{}\n"), 1<<20)
	require.NoError(t, err)
	a, err := z.Finish()
	require.NoError(t, err)
	r, _ := openZip(t, a)
	require.Len(t, r.File, 1)
	assert.Equal(t, task.ManifestName, r.File[0].Name)
}

func TestZipBuilderRefusesUnsafeNames(t *testing.T) {
	names := []string{
		"", "../evil.md", "linkedin/../../evil.md", "/etc/passwd", "a\\b.md", "a\x00b.md", "a//b.md", "./a.md",
		"a/", "a/./b.md", "..", ".", "Linkedin/Post.md", "a b.md", "linkedin/post.md\n", "é.md", "c:/x.md",
		strings.Repeat("a", 129),
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			z, _ := newZip(t, task.MaxPackageBytes)
			_, err := z.Add(name, zip.Store, strings.NewReader("x"), 10)
			require.ErrorIs(t, err, task.ErrUnsafeEntryName)
			te := taskErr(t, err)
			assert.Equal(t, domain.CodeInternalError, te.Code)
			assert.False(t, te.Retryable, "a refused name is a bug: not retried")
		})
	}
}

func TestZipBuilderRefusesDuplicates(t *testing.T) {
	z, _ := newZip(t, task.MaxPackageBytes)
	_, err := z.Add("web/image.png", zip.Store, strings.NewReader("x"), 10)
	require.NoError(t, err)
	_, err = z.Add("web/image.png", zip.Store, strings.NewReader("y"), 10)
	require.ErrorIs(t, err, task.ErrUnsafeEntryName)
}

func TestZipBuilderLimits(t *testing.T) {
	t.Run("entry at its limit", func(t *testing.T) {
		z, _ := newZip(t, task.MaxPackageBytes)
		n, err := z.Add("web/image.png", zip.Store, bytes.NewReader(make([]byte, 100)), 100)
		require.NoError(t, err)
		assert.Equal(t, int64(100), n)
	})
	t.Run("entry over its limit", func(t *testing.T) {
		z, _ := newZip(t, task.MaxPackageBytes)
		_, err := z.Add("web/image.png", zip.Store, bytes.NewReader(make([]byte, 101)), 100)
		te := taskErr(t, err)
		assert.Equal(t, domain.CodeInputTooLarge, te.Code)
		assert.False(t, te.Retryable)
	})
	t.Run("archive over its limit", func(t *testing.T) {
		z, _ := newZip(t, 1000)
		_, err := z.Add("web/image.png", zip.Store, bytes.NewReader(make([]byte, 600)), 1<<20)
		require.NoError(t, err)
		_, err = z.Add("web/video.mp4", zip.Store, bytes.NewReader(make([]byte, 600)), 1<<20)
		assert.Equal(t, domain.CodeInputTooLarge, taskErr(t, err).Code)
	})
	t.Run("central directory over the limit", func(t *testing.T) {
		z, _ := newZip(t, 700)
		_, err := z.Add("web/image.png", zip.Store, bytes.NewReader(make([]byte, 600)), 1<<20)
		require.NoError(t, err)
		_, err = z.Finish()
		assert.Equal(t, domain.CodeInputTooLarge, taskErr(t, err).Code, "the error of zip.Writer.Close is checked")
	})
	t.Run("too many entries", func(t *testing.T) {
		z, _ := newZip(t, task.MaxPackageBytes)
		for i := range domain.MaxPackageAssets + 1 {
			_, err := z.Add("web/f"+strings.Repeat("x", i)+".md", zip.Deflate, strings.NewReader("x"), 10)
			require.NoError(t, err)
		}
		_, err := z.Add("web/last.md", zip.Deflate, strings.NewReader("x"), 10)
		assert.Equal(t, domain.CodeInputTooLarge, taskErr(t, err).Code)
	})
}

// failingReader returns some bytes, then err.
type failingReader struct {
	err  error
	done bool
}

func (r *failingReader) Read(p []byte) (int, error) {
	if !r.done {
		r.done = true
		return copy(p, "partial"), nil
	}
	return 0, r.err
}

func TestZipBuilderKeepsSourceErrors(t *testing.T) {
	upstream := domain.NewError(domain.CodeDependencyUnavailable, errors.New("download broke"))
	for name, src := range map[string]error{"task error": upstream, "cancelled": context.Canceled} {
		t.Run(name, func(t *testing.T) {
			z, _ := newZip(t, task.MaxPackageBytes)
			_, err := z.Add("web/image.png", zip.Store, &failingReader{err: src}, 1<<20)
			require.ErrorIs(t, err, src)
		})
	}
}

func TestZipBuilderRemove(t *testing.T) {
	dir := t.TempDir()
	z, err := task.NewZipBuilder(dir, task.MaxPackageBytes, fixedNow)
	require.NoError(t, err)
	require.Len(t, tempFiles(t, dir), 1)
	assert.True(t, strings.HasPrefix(filepath.Base(tempFiles(t, dir)[0]), "gw-package-"))

	_, err = z.Add("web/image.png", zip.Store, strings.NewReader("x"), 10)
	require.NoError(t, err)
	_, err = z.Finish()
	require.NoError(t, err)
	_, err = z.Add("web/late.png", zip.Store, strings.NewReader("x"), 10)
	require.Error(t, err, "no entry after Finish")
	_, err = z.Finish()
	require.Error(t, err, "Finish once")

	z.Remove()
	z.Remove() // twice is fine
	assert.Empty(t, tempFiles(t, dir), "temporary file deleted")
}

func TestZipBuilderRemoveAfterFailure(t *testing.T) {
	dir := t.TempDir()
	z, err := task.NewZipBuilder(dir, 10, fixedNow)
	require.NoError(t, err)
	_, err = z.Add("web/image.png", zip.Store, bytes.NewReader(make([]byte, 100)), 1<<20)
	require.Error(t, err)
	z.Remove()
	assert.Empty(t, tempFiles(t, dir))
}

func TestZipMatchesManifest(t *testing.T) {
	pt := packageTask(t,
		delivered("task_789_linkedin_post", domain.ChannelLinkedIn, domain.KindPost, "file_1", "text/markdown"),
		failed("task_789_tiktok_video", domain.ChannelTikTok, "VIDEO", timeoutError()),
		delivered("task_789_web_hero", domain.ChannelWeb, "IMAGE", "file_2", "image/jpeg"),
	)
	plan, err := task.PlanPackage(pt)
	require.NoError(t, err)
	z, _ := newZip(t, task.MaxPackageBytes)
	b := task.NewManifestBuilder(pt, fixedNow)
	contents := map[string][]byte{}
	for _, p := range plan {
		if p.Missing != nil {
			b.Miss(*p.Missing)
			continue
		}
		body := []byte("content of " + p.Asset.FileID)
		n, err := z.Add(p.Path, task.EntryMethod(p.ContentType), bytes.NewReader(body), task.MaxPackageAssetBytes)
		require.NoError(t, err)
		b.Deliver(p, n)
		contents[p.Path] = body
	}
	manifest, err := b.Manifest().Encode()
	require.NoError(t, err)
	_, err = z.Add(task.ManifestName, zip.Deflate, bytes.NewReader(manifest), 1<<20)
	require.NoError(t, err)
	a, err := z.Finish()
	require.NoError(t, err)

	r, _ := openZip(t, a)
	var m task.Manifest
	files := map[string]*zip.File{}
	for _, f := range r.File {
		files[f.Name] = f
	}
	require.Contains(t, files, task.ManifestName)
	require.NoError(t, json.Unmarshal(entryContent(t, files[task.ManifestName]), &m))
	require.Len(t, files, len(m.Delivered)+1, "one entry per delivered asset, plus the manifest")
	for _, d := range m.Delivered {
		require.Contains(t, files, d.Path)
		got := entryContent(t, files[d.Path])
		assert.Equal(t, contents[d.Path], got)
		assert.Equal(t, int64(len(got)), d.SizeBytes)
	}
	assert.Equal(t, task.PackagePartiallySucceeded, m.Status)
	assert.Len(t, m.Missing, 1)
}

func TestSweepTempPackages(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	write := func(name string, age time.Duration) string {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte("x"), 0o600))
		require.NoError(t, os.Chtimes(p, now.Add(-age), now.Add(-age)))
		return p
	}
	old := write("gw-package-123.zip", 2*time.Hour)
	young := write("gw-package-456.zip", time.Minute)
	other := write("other-123.zip", 2*time.Hour)

	n, err := task.SweepTempPackages(dir, time.Hour, now)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.NoFileExists(t, old)
	assert.FileExists(t, young, "may belong to a running worker")
	assert.FileExists(t, other, "not ours")
}

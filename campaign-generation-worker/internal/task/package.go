package task

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/logging"
)

// ContentTypeZip is the content type of a campaign package.
const ContentTypeZip = "application/zip"

// Size reserved in the archive for the manifest and the ZIP headers: the
// assets get MaxPackageBytes minus this.
const (
	maxManifestBytes = 1 << 20
	packageReserve   = 2 << 20
)

// PackageObserver is told about each package stored (metrics).
type PackageObserver interface {
	PackageStored(sizeBytes int64)
}

// PackageHandler builds the campaign package of a PACKAGING task: it
// downloads every delivered asset from file-service, writes them into a ZIP
// with manifest.json, stores the ZIP in file-service and returns it as the
// PACKAGE asset (docs/design.md §4.2).
//
// The ZIP is streamed into a temporary file, never held in memory, and the
// file is deleted when Handle returns. Entry names come from the channel, the
// asset kind and the content type only (PlanPackage).
//
// Each file must belong to the task's company, campaign and asset task
// (ownership headers of file-service): the campaign and task labels stand
// for job membership, which file-service does not record. A delivered asset
// that is gone (404), belongs to another owner, is over its size limit or is
// served with another content type than declared is left out and listed in
// missing[]: the package still succeeds (BR10). Any other download failure
// fails the attempt, which is retried with a new ZIP.
//
// Neither the campaign name nor the reported asset errors are logged.
type PackageHandler struct {
	Files  Files
	Source FileSource
	// TempDir holds the temporary ZIP files; "" means os.TempDir().
	TempDir string
	// Now dates the manifest and the ZIP entries; nil means time.Now.
	Now func() time.Time
	// Observer is told about each package stored; nil means none.
	Observer PackageObserver
}

var _ Handler = PackageHandler{}

// Handle implements Handler.
func (h PackageHandler) Handle(ctx context.Context, body []byte) ([]domain.ResultAsset, error) {
	t, err := domain.DecodePackageTask(body)
	if err != nil {
		return nil, err
	}
	plan, err := PlanPackage(t)
	if err != nil {
		return nil, err
	}
	log := logging.FromContext(ctx)
	now := time.Now
	if h.Now != nil {
		now = h.Now
	}
	at := now()

	zb, err := NewZipBuilder(h.TempDir, MaxPackageBytes, at)
	if err != nil {
		return nil, err
	}
	defer zb.Remove()

	manifest := NewManifestBuilder(t, at)
	budget := int64(MaxPackageBytes - packageReserve)
	for _, p := range plan {
		if p.Missing != nil {
			manifest.Miss(*p.Missing)
			continue
		}
		n, missing, err := h.addAsset(ctx, zb, t, p, min(MaxPackageAssetBytes, budget))
		if err != nil {
			return nil, err
		}
		if missing != nil {
			log.Warn("delivered asset left out of the package", slog.String("assetTaskId", p.Asset.TaskID),
				slog.String("fileId", p.Asset.FileID), slog.String("code", missing.Error.Code))
			manifest.Miss(*missing)
			continue
		}
		budget -= n
		manifest.Deliver(p, n)
	}

	m := manifest.Manifest()
	data, err := m.Encode()
	if err != nil {
		return nil, internalError(err)
	}
	if _, err := zb.Add(ManifestName, zip.Deflate, bytes.NewReader(data), maxManifestBytes); err != nil {
		return nil, stepError("write manifest", err, internalCodes)
	}
	archive, err := zb.Finish()
	if err != nil {
		return nil, stepError("finish package", err, internalCodes)
	}

	stored, err := h.Files.Upload(ctx, Upload{
		CompanyID:   t.CompanyID,
		CampaignID:  t.CampaignID,
		TaskID:      t.TaskID,
		Run:         t.Run,
		Kind:        FileKindPackage,
		Filename:    "package_" + t.CampaignID + "_" + t.JobID + ".zip",
		ContentType: ContentTypeZip,
		Body:        archive.Body,
		Size:        archive.Size,
		SHA256:      archive.SHA256,
	})
	if err != nil {
		return nil, stepError("upload package", err, dependencyCodes)
	}
	if stored.CompanyID != t.CompanyID {
		return nil, tenantMismatch(log, "stored_file")
	}
	if !domain.ValidID(stored.FileID) || stored.SizeBytes <= 0 {
		return nil, domain.NewError(domain.CodeInternalError,
			errors.New("file-service answered without a valid fileId or size"))
	}
	if stored.SHA256 != "" && stored.SHA256 != archive.SHA256 {
		// Idempotent replay: this run's package was stored by an earlier delivery.
		log.Info("package already stored for this run, first file kept", slog.String("fileId", stored.FileID))
	}
	if h.Observer != nil {
		h.Observer.PackageStored(stored.SizeBytes)
	}
	contentType := stored.ContentType
	if contentType == "" {
		contentType = ContentTypeZip
	}

	log.Info("package built and stored",
		slog.String("fileId", stored.FileID),
		slog.Int64("sizeBytes", stored.SizeBytes),
		slog.String("packageStatus", string(m.Status)),
		slog.Int("delivered", len(m.Delivered)),
		slog.Int("missing", len(m.Missing)),
	)
	return []domain.ResultAsset{{
		FileID:      stored.FileID,
		Kind:        domain.KindPackage,
		ContentType: contentType,
		SizeBytes:   stored.SizeBytes,
	}}, nil
}

// addAsset downloads the file of p and writes it as the entry p.Path, at most
// limit bytes. It returns the bytes written, or the missing entry of an asset
// left out of the package (nothing written), or the error that fails the
// attempt (the archive may then be half written).
func (h PackageHandler) addAsset(ctx context.Context, zb *ZipBuilder, t domain.PackageTask, p PlannedAsset, limit int64) (int64, *MissingAsset, error) {
	a := p.Asset
	if limit <= 0 {
		m := DemotedAsset(a, domain.CodeInputTooLarge)
		return 0, &m, nil
	}
	content, err := h.Source.Download(ctx, a.FileID, FileOwner{
		CompanyID:  t.CompanyID,
		CampaignID: t.CampaignID,
		TaskID:     a.TaskID,
	}, limit)
	if err != nil {
		if code, ok := leftOut(err); ok {
			m := DemotedAsset(a, code)
			return 0, &m, nil
		}
		return 0, nil, stepError("download asset", err, dependencyCodes)
	}
	defer func() { _ = content.Body.Close() }()

	if ct, _, ok := entryType(content.ContentType); !ok || ct != p.ContentType {
		// The task declared another type than the one file-service stored:
		// the entry name would lie about the content.
		m := DemotedAsset(a, domain.CodeInvalidMessage)
		return 0, &m, nil
	}

	var src io.Reader = content.Body
	var sum hash.Hash
	if content.SHA256 != "" {
		sum = sha256.New()
		src = io.TeeReader(src, sum)
	}
	n, err := zb.Add(p.Path, EntryMethod(p.ContentType), src, limit)
	if err != nil {
		return n, nil, stepError("copy asset", err, dependencyCodes)
	}
	if sum != nil && !strings.EqualFold(hex.EncodeToString(sum.Sum(nil)), content.SHA256) {
		// Damaged on the way: a new attempt downloads it again.
		return n, nil, domain.NewError(domain.CodeDependencyUnavailable,
			errors.New("copy asset failed: downloaded bytes do not match X-Content-SHA256"))
	}
	return n, nil, nil
}

// leftOut returns the code of a download error that leaves the asset out of
// the package instead of failing the attempt: the file is gone or not the
// task's, or announced over its limit (nothing was read yet).
func leftOut(err error) (domain.Code, bool) {
	if errors.Is(err, context.Canceled) {
		return "", false
	}
	te, ok := errors.AsType[*domain.TaskError](err)
	if !ok {
		return "", false
	}
	switch te.Code {
	case domain.CodeInputNotFound, domain.CodeTenantMismatch, domain.CodeInputTooLarge:
		return te.Code, true
	}
	return "", false
}

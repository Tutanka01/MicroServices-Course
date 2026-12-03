package files_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/files"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/storage"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/store"
)

// The handler tests (internal/httpapi) cover the upload through HTTP. The tests
// here cover the failures that need a fault injected between two steps.

const (
	companyA = "cmp_a"
	taskID   = "task_1"
)

var (
	t0  = time.Date(2026, 12, 2, 10, 15, 0, 0, time.UTC)
	doc = []byte("# Post\n\nHello.\n")
)

type fixture struct {
	service *files.Service
	store   *store.Store
	objects *storage.Memory
}

// newFixture builds a service on a temporary database and the in-memory object
// store. wrap, if given, replaces the repository or the object store seen by
// the service.
func newFixture(t *testing.T, wrap func(*files.Options)) fixture {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "file.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	objects := storage.NewMemory()
	opts := files.Options{
		Repository:     db,
		Objects:        objects,
		Limits:         domain.DefaultLimits(),
		PendingTimeout: 15 * time.Minute,
		Now:            func() time.Time { return t0 },
	}
	if wrap != nil {
		wrap(&opts)
	}
	service, err := files.New(opts)
	if err != nil {
		t.Fatalf("files.New: %v", err)
	}
	return fixture{service: service, store: db, objects: objects}
}

func assetInput() files.UploadInput {
	return files.UploadInput{
		CompanyID:   companyA,
		Kind:        domain.KindAsset,
		Labels:      domain.Labels{CampaignID: "cmp_1", TaskID: taskID, Run: 1},
		ContentType: domain.TypeMarkdown,
		Size:        int64(len(doc)),
		Body:        bytes.NewReader(doc),
	}
}

func TestNewRequiresItsOptions(t *testing.T) {
	valid := func() files.Options {
		return files.Options{
			Repository:     &store.Store{},
			Objects:        storage.NewMemory(),
			Limits:         domain.DefaultLimits(),
			PendingTimeout: time.Minute,
		}
	}
	if _, err := files.New(valid()); err != nil {
		t.Fatalf("valid options: %v", err)
	}
	tests := map[string]func(*files.Options){
		"no repository":      func(o *files.Options) { o.Repository = nil },
		"no object store":    func(o *files.Options) { o.Objects = nil },
		"no pending timeout": func(o *files.Options) { o.PendingTimeout = 0 },
		"no limit":           func(o *files.Options) { o.Limits.Logo = 0 },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			opts := valid()
			mutate(&opts)
			if _, err := files.New(opts); err == nil {
				t.Error("New accepted invalid options")
			}
		})
	}
}

// hookedObjects runs a hook around Put, while the row of the upload is still
// PENDING: the moment where another replica, a deletion or the janitor can
// change it. beforePut runs before the object exists, afterPut once it is
// stored and before Put returns.
type hookedObjects struct {
	storage.ObjectStore
	beforePut func(key string)
	afterPut  func(key string)
}

func (h hookedObjects) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	if h.beforePut != nil {
		h.beforePut(key)
	}
	if err := h.ObjectStore.Put(ctx, key, r, size, contentType); err != nil {
		return err
	}
	if h.afterPut != nil {
		h.afterPut(key)
	}
	return nil
}

// The janitor abandoned the row while the bytes were coming in (the upload was
// slower than the pending timeout): the attempt lost, and its object must not
// stay behind once the janitor has finished with the row.
func TestUploadSupersededWhileReceiving(t *testing.T) {
	var fx fixture
	fx = newFixture(t, func(o *files.Options) {
		o.Objects = hookedObjects{ObjectStore: o.Objects, afterPut: func(string) {
			abandoned, err := fx.store.MarkAbandoned(context.Background(), t0.Add(time.Second), t0, 10)
			if err != nil || len(abandoned) != 1 {
				t.Errorf("MarkAbandoned = %v, err = %v", abandoned, err)
			}
		}}
	})

	_, err := fx.service.Upload(context.Background(), assetInput())

	if !errors.Is(err, domain.ErrUploadInProgress) {
		t.Fatalf("Upload error = %v, want a retryable conflict", err)
	}
	if keys := fx.objects.Keys(); len(keys) != 0 {
		t.Errorf("objects left behind: %v", keys)
	}
	if _, found, err := fx.store.FindLiveByTaskKey(context.Background(), companyA, taskID, 1, domain.KindAsset); err != nil || found {
		t.Errorf("task key still used: found=%v err=%v", found, err)
	}
}

// failingRepo fails MarkAvailable, as a database that goes away at the last step.
type failingRepo struct {
	files.Repository
	err error
}

func (r failingRepo) MarkAvailable(context.Context, domain.File, time.Time) (bool, error) {
	return false, r.err
}

// The database fails at the very last step. The outcome is unknown (the row
// may be AVAILABLE), so the object is kept: removing it could break a file
// that the next read would find.
func TestUploadKeepsObjectWhenLastStepIsUnknown(t *testing.T) {
	fx := newFixture(t, func(o *files.Options) {
		o.Repository = failingRepo{Repository: o.Repository, err: errors.New("disk I/O error")}
	})

	_, err := fx.service.Upload(context.Background(), assetInput())

	if !errors.Is(err, domain.ErrServiceUnavailable) {
		t.Fatalf("Upload error = %v, want SERVICE_UNAVAILABLE", err)
	}
	if keys := fx.objects.Keys(); len(keys) != 1 {
		t.Errorf("objects = %v, want the object kept", keys)
	}
	live, found, err := fx.store.FindLiveByTaskKey(context.Background(), companyA, taskID, 1, domain.KindAsset)
	if err != nil || !found || live.Status != domain.StatusPending {
		t.Errorf("row = %+v found=%v err=%v, want it still PENDING for the janitor", live, found, err)
	}
}

// The client goes away once every byte is stored: the upload is completed
// anyway, so its retry is a plain replay.
func TestUploadCompletesWhenClientLeavesAtTheEnd(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	fx := newFixture(t, func(o *files.Options) {
		o.Objects = hookedObjects{ObjectStore: o.Objects, afterPut: func(string) { cancel() }}
	})

	stored, err := fx.service.Upload(ctx, assetInput())

	if err != nil || !stored.Created {
		t.Fatalf("Upload = %+v, err = %v", stored, err)
	}
	if _, err := fx.store.Get(context.Background(), companyA, stored.File.ID); err != nil {
		t.Errorf("file not available: %v", err)
	}

	again, err := fx.service.Upload(context.Background(), assetInput())
	if err != nil || again.Created || again.File.ID != stored.File.ID {
		t.Errorf("retry = %+v, err = %v, want a replay of %s", again, err, stored.File.ID)
	}
}

// Upload reads Size bytes and no more.
func TestUploadReadsExactlySize(t *testing.T) {
	fx := newFixture(t, nil)
	in := assetInput()
	in.Body = bytes.NewReader(append(bytes.Clone(doc), "trailing bytes of another request"...))

	stored, err := fx.service.Upload(context.Background(), in)

	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	data, _ := fx.objects.Bytes(stored.File.ObjectKey)
	if !bytes.Equal(data, doc) || stored.File.SizeBytes != int64(len(doc)) {
		t.Errorf("stored %d bytes, want the %d declared", len(data), len(doc))
	}
}

// The returned file is the stored one: AVAILABLE, with its checksum and times.
func TestUploadReturnsTheAvailableFile(t *testing.T) {
	fx := newFixture(t, nil)

	stored, err := fx.service.Upload(context.Background(), assetInput())
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}

	want, err := fx.store.Get(context.Background(), companyA, stored.File.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	got := stored.File
	if got.Status != domain.StatusAvailable || got.SHA256 != want.SHA256 || got.AvailableAt == nil ||
		!got.AvailableAt.Equal(*want.AvailableAt) || !got.CreatedAt.Equal(want.CreatedAt) || got.ObjectKey != want.ObjectKey {
		t.Errorf("returned %+v\nstored   %+v", got, want)
	}
}

// A compensation arrives while the bytes of the same run are coming in (the
// worker is slower than the campaign-manager's decision). The upload loses:
// nothing is visible and nothing is left in the storage.
func TestUploadDeletedWhileReceiving(t *testing.T) {
	var fx fixture
	fx = newFixture(t, func(o *files.Options) {
		o.Objects = hookedObjects{ObjectStore: o.Objects, afterPut: func(string) {
			if n, err := fx.service.DeleteByTask(context.Background(), companyA, taskID, 1); err != nil || n != 1 {
				t.Errorf("DeleteByTask = %d, %v; want 1 file", n, err)
			}
		}}
	})

	_, err := fx.service.Upload(context.Background(), assetInput())

	if !errors.Is(err, domain.ErrUploadInProgress) {
		t.Fatalf("Upload error = %v, want a conflict", err)
	}
	if keys := fx.objects.Keys(); len(keys) != 0 {
		t.Errorf("objects left behind: %v", keys)
	}
	if _, found, err := fx.store.FindLiveByTaskKey(context.Background(), companyA, taskID, 1, domain.KindAsset); err != nil || found {
		t.Errorf("a compensated file is live: found=%v err=%v", found, err)
	}
}

// Same race, and the object storage fails just when the losing upload removes
// its object. The row was already DELETED (the deletion found no object yet):
// it must go back to DELETING, or nothing would ever remove these bytes.
func TestUploadDeletedWhileReceivingAndObjectNotRemovable(t *testing.T) {
	var fx fixture
	fx = newFixture(t, func(o *files.Options) {
		// The deletion runs before the object exists: it has nothing to remove
		// and marks the row DELETED.
		o.Objects = hookedObjects{ObjectStore: o.Objects, beforePut: func(string) {
			if _, err := fx.service.DeleteByTask(context.Background(), companyA, taskID, 1); err != nil {
				t.Errorf("DeleteByTask: %v", err)
			}
			fx.objects.FailNext(storage.OpRemove, nil) // the upload's own removal
		}}
	})

	_, err := fx.service.Upload(context.Background(), assetInput())

	if !errors.Is(err, domain.ErrUploadInProgress) {
		t.Fatalf("Upload error = %v, want a conflict", err)
	}
	deleting, err := fx.store.ListDeleting(context.Background(), t0.Add(time.Second), 10)
	if err != nil || len(deleting) != 1 {
		t.Fatalf("DELETING rows = %d, err = %v; want the row back for the janitor", len(deleting), err)
	}
	if len(fx.objects.Keys()) != 1 {
		t.Fatalf("objects = %v, want the one that could not be removed", fx.objects.Keys())
	}
	// The janitor's next pass removes it.
	if err := fx.service.Purge(context.Background(), deleting[0]); err != nil {
		t.Fatalf("Purge: %v", err)
	}
	if len(fx.objects.Keys()) != 0 {
		t.Errorf("objects left after the purge: %v", fx.objects.Keys())
	}
}

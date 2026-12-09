package janitor_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/files"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/janitor"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/storage"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/store"
)

const (
	companyA       = "cmp_a"
	retention      = 30 * 24 * time.Hour
	pendingTimeout = 15 * time.Minute
)

var t0 = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

// The service logs through the default logger: keep the test output quiet.
func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.DiscardHandler))
	os.Exit(m.Run())
}

// clock is the fake clock shared by the service and the janitor.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

type fixture struct {
	t       *testing.T
	path    string
	store   *store.Store
	objects *storage.Memory
	service *files.Service
	clock   *clock
	logs    *bytes.Buffer
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	fx := &fixture{
		t: t, path: filepath.Join(t.TempDir(), "file.db"),
		objects: storage.NewMemory(), clock: &clock{now: t0}, logs: &bytes.Buffer{},
	}
	fx.store = fx.openStore()
	fx.service = fx.newService(fx.store)
	return fx
}

// openStore opens the shared database file again, as another replica does.
func (fx *fixture) openStore() *store.Store {
	fx.t.Helper()
	s, err := store.Open(context.Background(), fx.path)
	if err != nil {
		fx.t.Fatalf("store.Open: %v", err)
	}
	fx.t.Cleanup(func() { _ = s.Close() })
	return s
}

func (fx *fixture) newService(s *store.Store) *files.Service {
	fx.t.Helper()
	service, err := files.New(files.Options{
		Repository: s, Objects: fx.objects, Limits: domain.DefaultLimits(),
		PendingTimeout: pendingTimeout, Now: fx.clock.Now,
	})
	if err != nil {
		fx.t.Fatalf("files.New: %v", err)
	}
	return service
}

// janitor returns a janitor without purge grace, unless mutate says otherwise.
func (fx *fixture) janitor(mutate ...func(*janitor.Options)) *janitor.Janitor {
	fx.t.Helper()
	opts := janitor.Options{
		Repository: fx.store, Purger: fx.service,
		Retention: retention, PendingTimeout: pendingTimeout, Interval: time.Hour,
		PurgeGrace: -1, Now: fx.clock.Now,
		Logger: slog.New(slog.NewJSONHandler(fx.logs, nil)),
	}
	for _, m := range mutate {
		m(&opts)
	}
	j, err := janitor.New(opts)
	if err != nil {
		fx.t.Fatalf("janitor.New: %v", err)
	}
	return j
}

// upload stores a file of the given kind at the current time of the clock.
func (fx *fixture) upload(kind domain.Kind, taskID string) domain.File {
	fx.t.Helper()
	in := files.UploadInput{CompanyID: companyA, Kind: kind}
	var body []byte
	switch kind {
	case domain.KindBrief:
		in.Labels, in.ContentType, body = domain.Labels{CampaignID: "cmp_1"}, domain.TypeText, []byte("Our brief.")
	case domain.KindAsset:
		in.Labels, in.ContentType, body = domain.Labels{CampaignID: "cmp_1", TaskID: taskID, Run: 1}, domain.TypeMarkdown, []byte("# Post\n")
	case domain.KindPackage:
		in.Labels, in.ContentType, body = domain.Labels{CampaignID: "cmp_1", TaskID: taskID, Run: 1}, domain.TypeZIP, []byte("PK\x03\x04zip")
	case domain.KindLogo:
		in.ContentType, body = domain.TypePNG, []byte("\x89PNG\r\n\x1a\nlogo")
	}
	in.Size, in.Body = int64(len(body)), bytes.NewReader(body)
	stored, err := fx.service.Upload(context.Background(), in)
	if err != nil {
		fx.t.Fatalf("Upload %s: %v", kind, err)
	}
	return stored.File
}

// pending inserts the row of an upload that started at the current time and
// never finished, with an object already half-way in the storage.
func (fx *fixture) pending(taskID string) domain.File {
	fx.t.Helper()
	id := domain.NewFileID()
	f, err := fx.store.InsertPending(context.Background(), domain.File{
		ID: id, CompanyID: companyA, Kind: domain.KindAsset, Status: domain.StatusPending,
		ObjectKey: domain.ObjectKey(companyA, domain.KindAsset, id), ContentType: domain.TypeMarkdown, SizeBytes: 7,
		Labels: domain.Labels{CampaignID: "cmp_1", TaskID: taskID, Run: 1}, CreatedAt: fx.clock.Now(),
	})
	if err != nil {
		fx.t.Fatalf("InsertPending: %v", err)
	}
	if err := fx.objects.Put(context.Background(), f.ObjectKey, strings.NewReader("# Post\n"), 7, domain.TypeMarkdown); err != nil {
		fx.t.Fatalf("Put: %v", err)
	}
	return f
}

// closeCompany marks every file of companyA DELETING, as a request did one
// second ago: the objects are left for the janitor.
func (fx *fixture) closeCompany() {
	fx.t.Helper()
	if _, err := fx.service.DeleteByCompany(context.Background(), companyA); err != nil {
		fx.t.Fatalf("DeleteByCompany: %v", err)
	}
	fx.clock.Set(fx.clock.Now().Add(time.Second))
}

func (fx *fixture) visible(f domain.File) bool {
	fx.t.Helper()
	_, err := fx.store.Get(context.Background(), f.CompanyID, f.ID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		fx.t.Fatalf("Get: %v", err)
	}
	return err == nil
}

func (fx *fixture) hasObject(f domain.File) bool {
	_, ok := fx.objects.Bytes(f.ObjectKey)
	return ok
}

func (fx *fixture) deleting() []domain.File {
	fx.t.Helper()
	list, err := fx.store.ListDeleting(context.Background(), fx.clock.Now().Add(time.Hour), 1000)
	if err != nil {
		fx.t.Fatalf("ListDeleting: %v", err)
	}
	return list
}

// BR8: briefs, assets and packages go after the retention period; logos stay.
func TestRetention(t *testing.T) {
	fx := newFixture(t)
	old := []domain.File{
		fx.upload(domain.KindBrief, ""),
		fx.upload(domain.KindAsset, "task_old"),
		fx.upload(domain.KindPackage, "task_old_pkg"),
	}
	logo := fx.upload(domain.KindLogo, "")
	fx.clock.Set(t0.Add(24 * time.Hour))
	recent := fx.upload(domain.KindAsset, "task_recent")

	// One second before the 30 days of the old files: nothing moves.
	fx.clock.Set(t0.Add(retention - time.Second))
	if r := fx.janitor().RunOnce(context.Background()); r != (janitor.Report{}) {
		t.Fatalf("report before the retention period = %+v, want nothing done", r)
	}

	fx.clock.Set(t0.Add(retention + time.Second))
	r := fx.janitor().RunOnce(context.Background())

	if r.Expired != 3 || r.Purged != 3 || r.PurgeFailed != 0 || r.Err != nil {
		t.Errorf("report = %+v, want 3 expired and purged", r)
	}
	for _, f := range old {
		if fx.visible(f) || fx.hasObject(f) {
			t.Errorf("%s %s: visible=%v object=%v, want it gone", f.Kind, f.ID, fx.visible(f), fx.hasObject(f))
		}
	}
	for _, f := range []domain.File{logo, recent} {
		if !fx.visible(f) || !fx.hasObject(f) {
			t.Errorf("%s %s was deleted, want it kept", f.Kind, f.ID)
		}
	}
	if left := fx.deleting(); len(left) != 0 {
		t.Errorf("%d rows still DELETING, want tombstones only", len(left))
	}
}

// An upload that crashed is cleaned once it is older than the pending timeout,
// object included, and its task key can be used again.
func TestAbandonedUploads(t *testing.T) {
	fx := newFixture(t)
	crashed := fx.pending("task_crashed")
	fx.clock.Set(t0.Add(pendingTimeout - time.Minute))
	running := fx.pending("task_running")

	fx.clock.Set(t0.Add(pendingTimeout + time.Second))
	r := fx.janitor().RunOnce(context.Background())

	if r.Abandoned != 1 || r.Purged != 1 || r.Err != nil {
		t.Errorf("report = %+v, want 1 abandoned and purged", r)
	}
	if fx.hasObject(crashed) {
		t.Error("the object of the crashed upload is still stored")
	}
	if _, found, err := fx.store.FindLiveByTaskKey(context.Background(), companyA, "task_crashed", 1, domain.KindAsset); err != nil || found {
		t.Errorf("task key of the crashed upload: found=%v err=%v, want it free", found, err)
	}
	live, found, err := fx.store.FindLiveByTaskKey(context.Background(), companyA, "task_running", 1, domain.KindAsset)
	if err != nil || !found || live.ID != running.ID || !fx.hasObject(running) {
		t.Errorf("the running upload was disturbed: found=%v err=%v", found, err)
	}
}

// MinIO is down: the rows stay DELETING and the next run finishes the work.
func TestPurgeIsRetriedAfterAStorageError(t *testing.T) {
	fx := newFixture(t)
	var deleted []domain.File
	for _, task := range []string{"task_1", "task_2", "task_3", "task_4", "task_5"} {
		deleted = append(deleted, fx.upload(domain.KindAsset, task))
	}
	fx.closeCompany()
	fx.objects.SetUnavailable(true)

	r := fx.janitor().RunOnce(context.Background())

	// It gives up after three failures in a row instead of timing out on each file.
	if r.Purged != 0 || r.PurgeFailed != 3 || r.Err != nil {
		t.Errorf("report with the storage down = %+v, want 3 failures and no purge", r)
	}
	if left := fx.deleting(); len(left) != 5 {
		t.Fatalf("%d rows DELETING, want all 5 kept for the next run", len(left))
	}
	for _, f := range deleted {
		if fx.visible(f) {
			t.Errorf("file %s is visible again", f.ID)
		}
	}

	fx.objects.SetUnavailable(false)
	r = fx.janitor().RunOnce(context.Background())
	if r.Purged != 5 || r.PurgeFailed != 0 {
		t.Errorf("report once the storage is back = %+v, want 5 purged", r)
	}
	if len(fx.objects.Keys()) != 0 || len(fx.deleting()) != 0 {
		t.Errorf("left: %d objects, %d DELETING rows", len(fx.objects.Keys()), len(fx.deleting()))
	}
}

// One file that cannot be removed does not block the others.
func TestPurgeGoesOnAfterOneFailure(t *testing.T) {
	fx := newFixture(t)
	for _, task := range []string{"task_1", "task_2", "task_3"} {
		fx.upload(domain.KindAsset, task)
	}
	fx.closeCompany()
	fx.objects.FailNext(storage.OpRemove, nil)

	r := fx.janitor().RunOnce(context.Background())

	if r.Purged != 2 || r.PurgeFailed != 1 {
		t.Errorf("report = %+v, want 2 purged and 1 failed", r)
	}
	if left := fx.deleting(); len(left) != 1 {
		t.Errorf("%d rows DELETING, want the failed one", len(left))
	}
}

// Files deleted a moment ago are left to the request that is removing them.
func TestPurgeGrace(t *testing.T) {
	fx := newFixture(t)
	f := fx.upload(domain.KindAsset, "task_1")
	fx.closeCompany()
	j := fx.janitor(func(o *janitor.Options) { o.PurgeGrace = 30 * time.Second })

	fx.clock.Set(t0.Add(29 * time.Second)) // deleted at t0
	if r := j.RunOnce(context.Background()); r.Purged != 0 || !fx.hasObject(f) {
		t.Errorf("within the grace period: report = %+v, object present = %v", r, fx.hasObject(f))
	}
	fx.clock.Set(t0.Add(31 * time.Second))
	if r := j.RunOnce(context.Background()); r.Purged != 1 || fx.hasObject(f) {
		t.Errorf("after the grace period: report = %+v, object present = %v", r, fx.hasObject(f))
	}
}

// More files than one batch are handled in the same run.
func TestSeveralBatchesInOneRun(t *testing.T) {
	fx := newFixture(t)
	const n = 25
	for i := range n {
		fx.upload(domain.KindAsset, fmt.Sprintf("task_%d", i))
	}
	fx.clock.Set(t0.Add(retention + time.Hour))

	r := fx.janitor(func(o *janitor.Options) { o.BatchSize = 10 }).RunOnce(context.Background())

	if r.Expired != n || r.Purged != n || r.Err != nil {
		t.Errorf("report = %+v, want %d expired and purged", r, n)
	}
	if len(fx.objects.Keys()) != 0 {
		t.Errorf("%d objects left", len(fx.objects.Keys()))
	}
}

// D15: the janitors of two replicas run at the same time on the same database
// without error, and every file is deleted.
func TestTwoJanitorsOnTheSameDatabase(t *testing.T) {
	fx := newFixture(t)
	const n = 40
	for i := range n {
		fx.upload(domain.KindAsset, fmt.Sprintf("task_%d", i))
	}
	fx.pending("task_crashed")
	fx.clock.Set(t0.Add(retention + time.Hour))

	other := fx.openStore() // the second replica has its own connection pool
	replicas := []*janitor.Janitor{
		fx.janitor(func(o *janitor.Options) { o.BatchSize = 7 }),
		fx.janitor(func(o *janitor.Options) {
			o.BatchSize = 7
			o.Repository, o.Purger = other, fx.newService(other)
		}),
	}
	reports := make([]janitor.Report, len(replicas))
	var wg sync.WaitGroup
	for i, j := range replicas {
		wg.Go(func() { reports[i] = j.RunOnce(context.Background()) })
	}
	wg.Wait()

	marked := 0
	for i, r := range reports {
		if r.Err != nil || r.PurgeFailed != 0 {
			t.Errorf("replica %d: report = %+v", i, r)
		}
		marked += r.Expired + r.Abandoned
	}
	// Each row is marked by exactly one replica.
	if marked != n+1 {
		t.Errorf("rows marked by both replicas = %d, want %d", marked, n+1)
	}
	// A last pass purges what one replica marked after the other had listed.
	replicas[0].RunOnce(context.Background())
	if len(fx.objects.Keys()) != 0 || len(fx.deleting()) != 0 {
		t.Errorf("left: %d objects, %d DELETING rows", len(fx.objects.Keys()), len(fx.deleting()))
	}
}

// A database error is reported and does not stop the other phases.
func TestDatabaseErrorIsReported(t *testing.T) {
	fx := newFixture(t)
	f := fx.upload(domain.KindAsset, "task_1")
	fx.closeCompany()
	broken := errors.New("database is locked")
	j := fx.janitor(func(o *janitor.Options) { o.Repository = failingExpiry{Repository: o.Repository, err: broken} })

	r := j.RunOnce(context.Background())

	if !errors.Is(r.Err, broken) {
		t.Errorf("report error = %v, want the database error", r.Err)
	}
	if r.Purged != 1 || fx.hasObject(f) {
		t.Errorf("report = %+v: the purge phase must still run", r)
	}
	if !strings.Contains(fx.logs.String(), `"level":"ERROR"`) {
		t.Errorf("the failed run is not logged as an error: %s", fx.logs)
	}
}

type failingExpiry struct {
	janitor.Repository
	err error
}

func (f failingExpiry) MarkExpired(context.Context, time.Time, time.Time, int) ([]domain.File, error) {
	return nil, f.err
}

// Run does passes until its context is cancelled, and survives a panic.
func TestRunLoop(t *testing.T) {
	fx := newFixture(t)
	fx.upload(domain.KindAsset, "task_1")
	fx.clock.Set(t0.Add(retention + time.Hour))
	runs := make(chan janitor.Report, 16)
	first := true
	j := fx.janitor(func(o *janitor.Options) {
		o.Interval = 20 * time.Millisecond
		o.OnRun = func(r janitor.Report) {
			runs <- r
			if first {
				first = false
				panic("boom in the metrics hook")
			}
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		j.Run(ctx)
	}()

	wait := func() janitor.Report {
		select {
		case r := <-runs:
			return r
		case <-time.After(5 * time.Second):
			t.Fatal("the janitor did not run")
			return janitor.Report{}
		}
	}
	if r := wait(); r.Expired != 1 || r.Purged != 1 {
		t.Errorf("first run = %+v, want the expired file deleted", r)
	}
	wait() // a second pass happens despite the panic of the first one

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop when its context was cancelled")
	}
	if !strings.Contains(fx.logs.String(), "janitor panic recovered") {
		t.Error("the panic is not logged")
	}
}

func TestNewValidation(t *testing.T) {
	fx := newFixture(t)
	valid := janitor.Options{
		Repository: fx.store, Purger: fx.service,
		Retention: time.Hour, PendingTimeout: time.Minute, Interval: time.Minute,
	}
	if _, err := janitor.New(valid); err != nil {
		t.Fatalf("valid options: %v", err)
	}
	for name, mutate := range map[string]func(*janitor.Options){
		"no repository":       func(o *janitor.Options) { o.Repository = nil },
		"no purger":           func(o *janitor.Options) { o.Purger = nil },
		"no retention":        func(o *janitor.Options) { o.Retention = 0 },
		"no pending timeout":  func(o *janitor.Options) { o.PendingTimeout = 0 },
		"no interval":         func(o *janitor.Options) { o.Interval = 0 },
		"negative batch size": func(o *janitor.Options) { o.BatchSize = -1 },
	} {
		t.Run(name, func(t *testing.T) {
			opts := valid
			mutate(&opts)
			if _, err := janitor.New(opts); err == nil {
				t.Error("New accepted invalid options")
			}
		})
	}
}

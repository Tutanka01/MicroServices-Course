package store_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/store"
)

// --- Fixtures ---

func newFile(companyID string, kind domain.Kind, labels domain.Labels, at time.Time) domain.File {
	id := domain.NewFileID()
	return domain.File{
		ID: id, CompanyID: companyID, Kind: kind, Status: domain.StatusPending,
		ObjectKey: domain.ObjectKey(companyID, kind, id), ContentType: domain.TypeMarkdown,
		SizeBytes: 10, Labels: labels, CreatedAt: at,
	}
}

func newAsset(companyID, taskID string, run int, at time.Time) domain.File {
	return newFile(companyID, domain.KindAsset, domain.Labels{CampaignID: "cmp_1", TaskID: taskID, Run: run}, at)
}

func newBrief(companyID, campaignID string, at time.Time) domain.File {
	return newFile(companyID, domain.KindBrief, domain.Labels{CampaignID: campaignID}, at)
}

func newLogo(companyID string, at time.Time) domain.File {
	f := newFile(companyID, domain.KindLogo, domain.Labels{}, at)
	f.ContentType = domain.TypePNG
	return f
}

func insert(t *testing.T, s *store.Store, f domain.File) domain.File {
	t.Helper()
	got, err := s.InsertPending(context.Background(), f)
	if err != nil {
		t.Fatalf("InsertPending: %v", err)
	}
	return got
}

func makeAvailable(t *testing.T, s *store.Store, f domain.File) domain.File {
	t.Helper()
	f = insert(t, s, f)
	f.SHA256 = "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
	ok, err := s.MarkAvailable(context.Background(), f, f.CreatedAt.Add(time.Second))
	if err != nil || !ok {
		t.Fatalf("MarkAvailable: ok=%v err=%v", ok, err)
	}
	return mustGetAny(t, s, f)
}

func mustGetAny(t *testing.T, s *store.Store, f domain.File) domain.File {
	t.Helper()
	got, found, err := s.GetAny(context.Background(), f.CompanyID, f.ID)
	if err != nil || !found {
		t.Fatalf("GetAny(%s): found=%v err=%v", f.ID, found, err)
	}
	return got
}

func wantStatus(t *testing.T, s *store.Store, f domain.File, want domain.Status) {
	t.Helper()
	if got := mustGetAny(t, s, f).Status; got != want {
		t.Errorf("file %s: status %s, want %s", f.ID, got, want)
	}
}

func ids(files []domain.File) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, f.ID)
	}
	slices.Sort(out)
	return out
}

func sameIDs(t *testing.T, what string, got []domain.File, want ...domain.File) {
	t.Helper()
	if g, w := ids(got), ids(want); !slices.Equal(g, w) {
		t.Errorf("%s: got %v, want %v", what, g, w)
	}
}

// --- Upload ---

func TestInsertPendingAndGetRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)

	in := newLogo("cmp_a", t0.Add(123456789*time.Nanosecond))
	in.Filename, in.UploadedBy, in.SizeBytes = "logo.png", "user_1", 2048
	pending := insert(t, s, in)
	if want := t0.Add(123 * time.Millisecond); !pending.CreatedAt.Equal(want) {
		t.Errorf("CreatedAt = %v, want %v (UTC, millisecond precision)", pending.CreatedAt, want)
	}
	if got := mustGetAny(t, s, pending); got != pending {
		t.Errorf("stored PENDING row:\n got %+v\nwant %+v", got, pending)
	}

	avail := pending
	avail.SizeBytes, avail.SHA256 = 2000, "abc123"
	at := t0.Add(2 * time.Second)
	if ok, err := s.MarkAvailable(ctx, avail, at); err != nil || !ok {
		t.Fatalf("MarkAvailable: ok=%v err=%v", ok, err)
	}
	got, err := s.Get(ctx, "cmp_a", pending.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Status != domain.StatusAvailable || got.SizeBytes != 2000 || got.SHA256 != "abc123" ||
		got.AvailableAt == nil || !got.AvailableAt.Equal(at) ||
		got.Filename != "logo.png" || got.UploadedBy != "user_1" || got.Labels != (domain.Labels{}) ||
		got.ObjectKey != pending.ObjectKey || got.ContentType != domain.TypePNG || got.DeletedAt != nil {
		t.Errorf("Get returned %+v", got)
	}

	// Labels of a task file survive the round trip.
	a := makeAvailable(t, s, newAsset("cmp_a", "task_1", 3, t0))
	if want := (domain.Labels{CampaignID: "cmp_1", TaskID: "task_1", Run: 3}); a.Labels != want {
		t.Errorf("labels = %+v, want %+v", a.Labels, want)
	}
}

func TestInsertPendingRejectsBadInput(t *testing.T) {
	ok := newAsset("cmp_a", "task_1", 1, t0)
	tests := map[string]func(f *domain.File){
		"status not PENDING": func(f *domain.File) { f.Status = domain.StatusAvailable },
		"unknown kind":       func(f *domain.File) { f.Kind = "video" },
		"foreign object key": func(f *domain.File) { f.ObjectKey = domain.ObjectKey("cmp_b", f.Kind, f.ID) },
		"missing company":    func(f *domain.File) { f.CompanyID = "" },
		"missing created at": func(f *domain.File) { f.CreatedAt = time.Time{} },
		"asset without run":  func(f *domain.File) { f.Labels.Run = 0 },
		"logo with campaign": func(f *domain.File) { // only the campaign label is wrong
			f.Kind = domain.KindLogo
			f.Labels = domain.Labels{CampaignID: "cmp_1"}
			f.ObjectKey = domain.ObjectKey(f.CompanyID, f.Kind, f.ID)
		},
		"company id with a path": func(f *domain.File) {
			f.CompanyID = "a/../cmp_b"
			f.ObjectKey = domain.ObjectKey(f.CompanyID, f.Kind, f.ID)
		},
		"malformed file id": func(f *domain.File) {
			f.ID = "file_1"
			f.ObjectKey = domain.ObjectKey(f.CompanyID, f.Kind, f.ID)
		},
		"negative size bytes": func(f *domain.File) { f.SizeBytes = -1 },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			f := ok
			mutate(&f)
			_, err := newStore(t).InsertPending(context.Background(), f)
			if err == nil || errors.Is(err, store.ErrDuplicateTaskKey) {
				t.Errorf("err = %v, want a validation error", err)
			}
		})
	}

	// The valid counterpart of "logo with campaign": a logo without labels.
	logo := newFile("cmp_a", domain.KindLogo, domain.Labels{}, t0)
	if _, err := newStore(t).InsertPending(context.Background(), logo); err != nil {
		t.Errorf("logo without labels: %v", err)
	}
}

func TestDuplicateTaskKey(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	first := insert(t, s, newAsset("cmp_a", "task_1", 1, t0))

	_, err := s.InsertPending(ctx, newAsset("cmp_a", "task_1", 1, t0))
	if !errors.Is(err, store.ErrDuplicateTaskKey) {
		t.Fatalf("second insert: err = %v, want ErrDuplicateTaskKey", err)
	}
	live, found, err := s.FindLiveByTaskKey(ctx, "cmp_a", "task_1", 1, domain.KindAsset)
	if err != nil || !found || live.ID != first.ID {
		t.Fatalf("FindLiveByTaskKey: found=%v err=%v id=%s, want %s", found, err, live.ID, first.ID)
	}

	// Another run, kind or company is another key.
	insert(t, s, newAsset("cmp_a", "task_1", 2, t0))
	insert(t, s, newAsset("cmp_b", "task_1", 1, t0))
	pkg := newFile("cmp_a", domain.KindPackage, domain.Labels{CampaignID: "cmp_1", TaskID: "task_1", Run: 1}, t0)
	insert(t, s, pkg)
	// Files without a task key never conflict.
	brief := insert(t, s, newBrief("cmp_a", "cmp_1", t0))
	insert(t, s, newBrief("cmp_a", "cmp_1", t0))

	// ON CONFLICT only covers the task key: a reused file ID is a real error.
	_, err = s.InsertPending(ctx, brief)
	if err == nil || errors.Is(err, store.ErrDuplicateTaskKey) {
		t.Errorf("insert with an existing ID: err = %v, want a constraint error", err)
	}
}

func TestTaskKeyFreedAfterDeletion(t *testing.T) {
	ctx := context.Background()
	tests := map[string]func(t *testing.T, s *store.Store, f domain.File){
		"pending row deleted": func(t *testing.T, s *store.Store, f domain.File) {
			if ok, err := s.DeletePending(ctx, f); err != nil || !ok {
				t.Fatalf("DeletePending: ok=%v err=%v", ok, err)
			}
		},
		"file DELETING": func(t *testing.T, s *store.Store, f domain.File) {
			if _, err := s.MarkDeletingByTask(ctx, f.CompanyID, f.Labels.TaskID, f.Labels.Run, t0); err != nil {
				t.Fatal(err)
			}
		},
		"file DELETED": func(t *testing.T, s *store.Store, f domain.File) {
			if _, err := s.MarkDeletingByTask(ctx, f.CompanyID, f.Labels.TaskID, f.Labels.Run, t0); err != nil {
				t.Fatal(err)
			}
			if ok, err := s.MarkDeleted(ctx, f.CompanyID, f.ID); err != nil || !ok {
				t.Fatalf("MarkDeleted: ok=%v err=%v", ok, err)
			}
		},
	}
	for name, remove := range tests {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			first := insert(t, s, newAsset("cmp_a", "task_1", 1, t0))
			remove(t, s, first)

			second := insert(t, s, newAsset("cmp_a", "task_1", 1, t0))
			live, found, err := s.FindLiveByTaskKey(ctx, "cmp_a", "task_1", 1, domain.KindAsset)
			if err != nil || !found || live.ID != second.ID {
				t.Errorf("live file = %s (found=%v err=%v), want the new %s", live.ID, found, err, second.ID)
			}
		})
	}
}

// Many uploads of the same task on two replicas: exactly one row wins.
func TestConcurrentInsertSameKey(t *testing.T) {
	ctx := context.Background()
	path := dbPath(t)
	replicas := []*store.Store{openStore(t, path), openStore(t, path)}

	const perReplica = 20
	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		winner []string
	)
	for _, s := range replicas {
		for range perReplica {
			wg.Go(func() {
				f, err := s.InsertPending(ctx, newAsset("cmp_a", "task_1", 1, t0))
				switch {
				case err == nil:
					mu.Lock()
					winner = append(winner, f.ID)
					mu.Unlock()
				case !errors.Is(err, store.ErrDuplicateTaskKey):
					t.Errorf("InsertPending: %v", err)
				}
			})
		}
	}
	wg.Wait()

	if len(winner) != 1 {
		t.Fatalf("%d inserts won, want exactly 1", len(winner))
	}
	live, found, err := replicas[1].FindLiveByTaskKey(ctx, "cmp_a", "task_1", 1, domain.KindAsset)
	if err != nil || !found || live.ID != winner[0] {
		t.Errorf("live file = %s (found=%v err=%v), want %s", live.ID, found, err, winner[0])
	}
}

func TestTakeOverPending(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	old := insert(t, s, newAsset("cmp_a", "task_1", 1, t0))

	staleBefore := t0.Add(time.Minute) // the old attempt started before: it is stale
	now := t0.Add(20 * time.Minute)
	next := newAsset("cmp_a", "task_1", 1, now) // a new attempt: its own ID and object key
	next.ContentType, next.SizeBytes = domain.TypePNG, 99

	// Not stale yet for this cut-off.
	if _, ok, err := s.TakeOverPending(ctx, next, t0, now); err != nil || ok {
		t.Fatalf("take over of a fresh row: ok=%v err=%v, want false", ok, err)
	}
	// Other company: nothing to take over.
	foreign := newAsset("cmp_b", "task_1", 1, now)
	if _, ok, err := s.TakeOverPending(ctx, foreign, staleBefore, now); err != nil || ok {
		t.Fatalf("take over from another company: ok=%v err=%v, want false", ok, err)
	}
	// A new attempt that is itself stale is a programming error.
	if _, _, err := s.TakeOverPending(ctx, newAsset("cmp_a", "task_1", 1, t0), staleBefore, now); err == nil {
		t.Fatal("take over with a stale CreatedAt: want an error")
	}
	// A failed take over inserts nothing.
	if live, _, _ := s.FindLiveByTaskKey(ctx, "cmp_a", "task_1", 1, domain.KindAsset); live.ID != old.ID {
		t.Fatalf("live row before take over: %s, want the old attempt %s", live.ID, old.ID)
	}

	got, ok, err := s.TakeOverPending(ctx, next, staleBefore, now)
	if err != nil || !ok {
		t.Fatalf("TakeOverPending: ok=%v err=%v", ok, err)
	}
	if got.ID != next.ID || got.ID == old.ID || got.ObjectKey == old.ObjectKey {
		t.Errorf("the new attempt must have its own ID and object key: %+v", got)
	}
	live, _, _ := s.FindLiveByTaskKey(ctx, "cmp_a", "task_1", 1, domain.KindAsset)
	if live.ID != next.ID || live.Status != domain.StatusPending || live.ContentType != domain.TypePNG ||
		live.SizeBytes != 99 || !live.CreatedAt.Equal(now) {
		t.Errorf("live row after take over: %+v", live)
	}
	// The old row is left to the janitor, which removes its object.
	stale, found, err := s.GetAny(ctx, "cmp_a", old.ID)
	if err != nil || !found || stale.Status != domain.StatusDeleting || stale.DeleteReason != domain.ReasonAbandoned ||
		stale.DeletedAt == nil || !stale.DeletedAt.Equal(now) {
		t.Errorf("old row after take over: %+v (found %v, err %v)", stale, found, err)
	}
	deleting, err := s.ListDeleting(ctx, now.Add(time.Second), 10)
	if err != nil || len(deleting) != 1 || deleting[0].ObjectKey != old.ObjectKey {
		t.Errorf("ListDeleting = %+v (err %v), want the old attempt", deleting, err)
	}

	// A second replica with the same cut-off loses: the live row is fresh.
	if _, ok, err := s.TakeOverPending(ctx, newAsset("cmp_a", "task_1", 1, now), staleBefore, now); err != nil || ok {
		t.Errorf("second take over: ok=%v err=%v, want false", ok, err)
	}

	// The old attempt can neither complete nor delete anything.
	old.SHA256 = "old"
	if ok, err := s.MarkAvailable(ctx, old, t0.Add(21*time.Minute)); err != nil || ok {
		t.Errorf("old attempt MarkAvailable: ok=%v err=%v, want false", ok, err)
	}
	if ok, err := s.DeletePending(ctx, old); err != nil || ok {
		t.Errorf("old attempt DeletePending: ok=%v err=%v, want false", ok, err)
	}

	got.SHA256 = "new"
	if ok, err := s.MarkAvailable(ctx, got, t0.Add(21*time.Minute)); err != nil || !ok {
		t.Fatalf("new attempt MarkAvailable: ok=%v err=%v", ok, err)
	}
	// An AVAILABLE file is never taken over.
	later := newAsset("cmp_a", "task_1", 1, t0.Add(time.Hour))
	if _, ok, err := s.TakeOverPending(ctx, later, t0.Add(59*time.Minute), t0.Add(time.Hour)); err != nil || ok {
		t.Errorf("take over of an AVAILABLE row: ok=%v err=%v, want false", ok, err)
	}
}

// --- Reads ---

func TestCompanyScoping(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	a := makeAvailable(t, s, newAsset("cmp_a", "task_1", 1, t0))
	p := insert(t, s, newAsset("cmp_a", "task_2", 1, t0))

	if _, err := s.Get(ctx, "cmp_b", a.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Get from another company: err = %v, want ErrNotFound", err)
	}
	if _, found, err := s.FindLiveByTaskKey(ctx, "cmp_b", "task_1", 1, domain.KindAsset); err != nil || found {
		t.Errorf("FindLiveByTaskKey from another company: found=%v err=%v", found, err)
	}

	pb := p
	pb.CompanyID, pb.SHA256 = "cmp_b", "x"
	if ok, err := s.MarkAvailable(ctx, pb, t0); err != nil || ok {
		t.Errorf("MarkAvailable from another company: ok=%v err=%v", ok, err)
	}
	if ok, err := s.DeletePending(ctx, pb); err != nil || ok {
		t.Errorf("DeletePending from another company: ok=%v err=%v", ok, err)
	}
	for name, mark := range map[string]func() ([]domain.File, error){
		"task":     func() ([]domain.File, error) { return s.MarkDeletingByTask(ctx, "cmp_b", "task_1", 0, t0) },
		"campaign": func() ([]domain.File, error) { return s.MarkDeletingByCampaign(ctx, "cmp_b", "cmp_1", t0) },
		"company":  func() ([]domain.File, error) { return s.MarkDeletingByCompany(ctx, "cmp_b", t0) },
	} {
		if files, err := mark(); err != nil || len(files) != 0 {
			t.Errorf("MarkDeleting by %s from another company: %d files, err=%v", name, len(files), err)
		}
	}
	wantStatus(t, s, a, domain.StatusAvailable)
	wantStatus(t, s, p, domain.StatusPending)

	if _, err := s.MarkDeletingByTask(ctx, "cmp_a", "task_1", 1, t0); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.MarkDeleted(ctx, "cmp_b", a.ID); err != nil || ok {
		t.Errorf("MarkDeleted from another company: ok=%v err=%v", ok, err)
	}
	wantStatus(t, s, a, domain.StatusDeleting)
}

func TestGetOnlyReturnsAvailableFiles(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	byTask := func(f domain.File) {
		if _, err := s.MarkDeletingByTask(ctx, f.CompanyID, f.Labels.TaskID, 0, t0); err != nil {
			t.Fatal(err)
		}
	}

	available := makeAvailable(t, s, newAsset("cmp_a", "task_1", 1, t0))
	pending := insert(t, s, newAsset("cmp_a", "task_2", 1, t0))
	deleting := makeAvailable(t, s, newAsset("cmp_a", "task_3", 1, t0))
	byTask(deleting)
	deleted := makeAvailable(t, s, newAsset("cmp_a", "task_4", 1, t0))
	byTask(deleted)
	if ok, err := s.MarkDeleted(ctx, "cmp_a", deleted.ID); err != nil || !ok {
		t.Fatal(ok, err)
	}

	tests := []struct {
		name      string
		companyID string
		fileID    string
		wantErr   error
	}{
		{"available", "cmp_a", available.ID, nil},
		{"other company", "cmp_b", available.ID, domain.ErrNotFound},
		{"pending", "cmp_a", pending.ID, domain.ErrNotFound},
		{"deleting", "cmp_a", deleting.ID, domain.ErrNotFound},
		{"deleted", "cmp_a", deleted.ID, domain.ErrNotFound},
		{"unknown", "cmp_a", domain.NewFileID(), domain.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, err := s.Get(ctx, tt.companyID, tt.fileID)
			if !errors.Is(err, tt.wantErr) || (err == nil) != (tt.wantErr == nil) {
				t.Fatalf("Get: err = %v, want %v", err, tt.wantErr)
			}
			if err == nil && f.ID != tt.fileID {
				t.Errorf("Get returned %s", f.ID)
			}
		})
	}
}

// --- Transitions ---

// fileIn returns a new file driven to the given state.
func fileIn(t *testing.T, s *store.Store, status domain.Status) domain.File {
	t.Helper()
	ctx := context.Background()
	f := newAsset("cmp_a", "task_"+string(status), 1, t0)
	if status == domain.StatusPending {
		return insert(t, s, f)
	}
	f = makeAvailable(t, s, f)
	if status == domain.StatusAvailable {
		return f
	}
	if _, err := s.MarkDeletingByTask(ctx, f.CompanyID, f.Labels.TaskID, 1, t0); err != nil {
		t.Fatal(err)
	}
	if status == domain.StatusDeleted {
		if ok, err := s.MarkDeleted(ctx, f.CompanyID, f.ID); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	got := mustGetAny(t, s, f)
	if got.Status != status {
		t.Fatalf("fixture in %s, want %s", got.Status, status)
	}
	return got
}

func TestConditionalTransitions(t *testing.T) {
	ctx := context.Background()
	all := []domain.Status{domain.StatusPending, domain.StatusAvailable, domain.StatusDeleting, domain.StatusDeleted}

	tests := []struct {
		name  string
		from  domain.Status // the only state the transition applies to
		to    domain.Status // "" when the row is removed
		apply func(s *store.Store, f domain.File) (bool, error)
	}{
		{"MarkAvailable", domain.StatusPending, domain.StatusAvailable, func(s *store.Store, f domain.File) (bool, error) {
			f.SHA256 = "abc"
			return s.MarkAvailable(ctx, f, t0)
		}},
		{"DeletePending", domain.StatusPending, "", func(s *store.Store, f domain.File) (bool, error) {
			return s.DeletePending(ctx, f)
		}},
		{"AbandonPending", domain.StatusPending, domain.StatusDeleting, func(s *store.Store, f domain.File) (bool, error) {
			return s.AbandonPending(ctx, f, t0)
		}},
		{"ReopenDeletion", domain.StatusDeleted, domain.StatusDeleting, func(s *store.Store, f domain.File) (bool, error) {
			return s.ReopenDeletion(ctx, f.CompanyID, f.ID, t0)
		}},
		{"MarkDeleted", domain.StatusDeleting, domain.StatusDeleted, func(s *store.Store, f domain.File) (bool, error) {
			return s.MarkDeleted(ctx, f.CompanyID, f.ID)
		}},
	}
	for _, tt := range tests {
		for _, from := range all {
			t.Run(tt.name+"/from "+string(from), func(t *testing.T) {
				s := newStore(t)
				f := fileIn(t, s, from)

				changed, err := tt.apply(s, f)
				if err != nil {
					t.Fatalf("%s: %v", tt.name, err)
				}
				if want := from == tt.from; changed != want {
					t.Fatalf("changed = %v, want %v", changed, want)
				}
				_, found, err := s.GetAny(ctx, f.CompanyID, f.ID)
				if err != nil {
					t.Fatal(err)
				}
				switch {
				case !changed:
					wantStatus(t, s, f, from)
				case tt.to == "":
					if found {
						t.Error("row still present")
					}
				default:
					wantStatus(t, s, f, tt.to)
				}

				// Doing it again changes nothing.
				if again, err := tt.apply(s, f); err != nil || again {
					t.Errorf("second call: changed=%v err=%v, want false", again, err)
				}
			})
		}
	}
}

func TestMarkAvailableIsFencedByCreatedAt(t *testing.T) {
	s := newStore(t)
	f := insert(t, s, newAsset("cmp_a", "task_1", 1, t0))
	f.SHA256 = "abc"
	other := f
	other.CreatedAt = f.CreatedAt.Add(time.Millisecond)
	if ok, err := s.MarkAvailable(context.Background(), other, t0); err != nil || ok {
		t.Errorf("MarkAvailable of another attempt: ok=%v err=%v, want false", ok, err)
	}
	if ok, err := s.DeletePending(context.Background(), other); err != nil || ok {
		t.Errorf("DeletePending of another attempt: ok=%v err=%v, want false", ok, err)
	}
	if ok, err := s.AbandonPending(context.Background(), other, t0); err != nil || ok {
		t.Errorf("AbandonPending of another attempt: ok=%v err=%v, want false", ok, err)
	}
	wantStatus(t, s, f, domain.StatusPending)
}

// An abandoned attempt frees its task key at once and is left to the janitor.
func TestAbandonPending(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	f := insert(t, s, newAsset("cmp_a", "task_1", 1, t0))
	at := t0.Add(time.Minute)

	if ok, err := s.AbandonPending(ctx, f, at); err != nil || !ok {
		t.Fatalf("AbandonPending: ok=%v err=%v", ok, err)
	}

	got := mustGetAny(t, s, f)
	checkDeleting(t, []domain.File{got}, domain.ReasonAbandoned, at)
	if _, found, err := s.FindLiveByTaskKey(ctx, "cmp_a", "task_1", 1, domain.KindAsset); err != nil || found {
		t.Errorf("task key still live: found=%v err=%v", found, err)
	}
	listed, err := s.ListDeleting(ctx, at.Add(time.Second), 10)
	if err != nil || len(listed) != 1 || listed[0].ID != f.ID {
		t.Errorf("ListDeleting = %v, err=%v, want the abandoned file", ids(listed), err)
	}
	insert(t, s, newAsset("cmp_a", "task_1", 1, at)) // the key can be used again
}

// --- Deletion ---

func checkDeleting(t *testing.T, files []domain.File, reason domain.DeleteReason, at time.Time) {
	t.Helper()
	for _, f := range files {
		if f.Status != domain.StatusDeleting || f.DeleteReason != reason || f.DeletedAt == nil || !f.DeletedAt.Equal(at) {
			t.Errorf("file %s: status=%s reason=%s deletedAt=%v, want DELETING %s at %v",
				f.ID, f.Status, f.DeleteReason, f.DeletedAt, reason, at)
		}
		if f.ObjectKey != domain.ObjectKey(f.CompanyID, f.Kind, f.ID) {
			t.Errorf("file %s: object key %q", f.ID, f.ObjectKey)
		}
	}
}

func TestMarkDeletingByTask(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	now := t0.Add(time.Hour)

	run1 := makeAvailable(t, s, newAsset("cmp_a", "task_1", 1, t0))
	run1Pkg := insert(t, s, newFile("cmp_a", domain.KindPackage, domain.Labels{CampaignID: "cmp_1", TaskID: "task_1", Run: 1}, t0))
	run2 := makeAvailable(t, s, newAsset("cmp_a", "task_1", 2, t0))
	otherTask := makeAvailable(t, s, newAsset("cmp_a", "task_2", 1, t0))
	otherCompany := makeAvailable(t, s, newAsset("cmp_b", "task_1", 1, t0))

	got, err := s.MarkDeletingByTask(ctx, "cmp_a", "task_1", 1, now)
	if err != nil {
		t.Fatal(err)
	}
	sameIDs(t, "run 1", got, run1, run1Pkg)
	checkDeleting(t, got, domain.ReasonCompensation, now)
	wantStatus(t, s, run2, domain.StatusAvailable)
	wantStatus(t, s, otherTask, domain.StatusAvailable)
	wantStatus(t, s, otherCompany, domain.StatusAvailable)

	if again, err := s.MarkDeletingByTask(ctx, "cmp_a", "task_1", 1, now); err != nil || len(again) != 0 {
		t.Errorf("second call: %d files, err=%v, want 0", len(again), err)
	}

	// Without run: every run left.
	got, err = s.MarkDeletingByTask(ctx, "cmp_a", "task_1", 0, now)
	if err != nil {
		t.Fatal(err)
	}
	sameIDs(t, "all runs", got, run2)
	wantStatus(t, s, otherTask, domain.StatusAvailable)

	if _, err := s.MarkDeletingByTask(ctx, "cmp_a", "task_1", -1, now); err == nil {
		t.Error("negative run: want an error")
	}
}

func TestMarkDeletingByCampaign(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	now := t0.Add(time.Hour)

	brief := makeAvailable(t, s, newBrief("cmp_a", "cmp_1", t0))
	asset := insert(t, s, newAsset("cmp_a", "task_1", 1, t0)) // campaign cmp_1, PENDING
	otherCampaign := makeAvailable(t, s, newBrief("cmp_a", "cmp_2", t0))
	otherCompany := makeAvailable(t, s, newBrief("cmp_b", "cmp_1", t0))
	logo := makeAvailable(t, s, newLogo("cmp_a", t0))

	got, err := s.MarkDeletingByCampaign(ctx, "cmp_a", "cmp_1", now)
	if err != nil {
		t.Fatal(err)
	}
	sameIDs(t, "campaign", got, brief, asset)
	checkDeleting(t, got, domain.ReasonCampaign, now)
	for _, f := range []domain.File{otherCampaign, otherCompany, logo} {
		wantStatus(t, s, f, domain.StatusAvailable)
	}
	if again, err := s.MarkDeletingByCampaign(ctx, "cmp_a", "cmp_1", now); err != nil || len(again) != 0 {
		t.Errorf("second call: %d files, err=%v, want 0", len(again), err)
	}
}

func TestMarkDeletingByCompany(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	now := t0.Add(time.Hour)

	logo := makeAvailable(t, s, newLogo("cmp_a", t0))
	brief := makeAvailable(t, s, newBrief("cmp_a", "cmp_1", t0))
	pending := insert(t, s, newAsset("cmp_a", "task_1", 1, t0))
	tombstone := makeAvailable(t, s, newAsset("cmp_a", "task_2", 1, t0))
	if _, err := s.MarkDeletingByTask(ctx, "cmp_a", "task_2", 1, t0); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.MarkDeleted(ctx, "cmp_a", tombstone.ID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	otherCompany := makeAvailable(t, s, newLogo("cmp_b", t0))

	got, err := s.MarkDeletingByCompany(ctx, "cmp_a", now)
	if err != nil {
		t.Fatal(err)
	}
	sameIDs(t, "company", got, logo, brief, pending)
	checkDeleting(t, got, domain.ReasonCompanyClosed, now)
	wantStatus(t, s, tombstone, domain.StatusDeleted)
	wantStatus(t, s, otherCompany, domain.StatusAvailable)
	if again, err := s.MarkDeletingByCompany(ctx, "cmp_a", now); err != nil || len(again) != 0 {
		t.Errorf("second call: %d files, err=%v, want 0", len(again), err)
	}
}

// --- Janitor ---

func TestMarkExpired(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	now := t0.Add(31 * 24 * time.Hour)
	cutoff := t0.Add(time.Hour)

	oldBrief := makeAvailable(t, s, newBrief("cmp_a", "cmp_1", t0))
	oldAsset := makeAvailable(t, s, newAsset("cmp_b", "task_1", 1, t0.Add(time.Minute)))
	oldPkg := makeAvailable(t, s, newFile("cmp_a", domain.KindPackage, domain.Labels{CampaignID: "cmp_1", TaskID: "task_1", Run: 1}, t0.Add(2*time.Minute)))
	oldLogo := makeAvailable(t, s, newLogo("cmp_a", t0))
	oldPending := insert(t, s, newAsset("cmp_a", "task_2", 1, t0))
	atCutoff := makeAvailable(t, s, newBrief("cmp_a", "cmp_1", cutoff))
	recent := makeAvailable(t, s, newBrief("cmp_a", "cmp_1", cutoff.Add(time.Minute)))

	got, err := s.MarkExpired(ctx, cutoff, now, 2)
	if err != nil {
		t.Fatal(err)
	}
	sameIDs(t, "first batch (oldest first)", got, oldBrief, oldAsset)
	checkDeleting(t, got, domain.ReasonRetention, now)

	got, err = s.MarkExpired(ctx, cutoff, now, 2)
	if err != nil {
		t.Fatal(err)
	}
	sameIDs(t, "second batch", got, oldPkg)

	if got, err = s.MarkExpired(ctx, cutoff, now, 2); err != nil || len(got) != 0 {
		t.Errorf("third batch: %d files, err=%v, want 0", len(got), err)
	}
	wantStatus(t, s, oldLogo, domain.StatusAvailable)
	wantStatus(t, s, oldPending, domain.StatusPending)
	wantStatus(t, s, atCutoff, domain.StatusAvailable)
	wantStatus(t, s, recent, domain.StatusAvailable)

	if _, err := s.MarkExpired(ctx, cutoff, now, 0); err == nil {
		t.Error("limit 0: want an error")
	}
}

func TestMarkAbandoned(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	now := t0.Add(time.Hour)
	cutoff := t0.Add(30 * time.Minute)

	stale1 := insert(t, s, newAsset("cmp_a", "task_1", 1, t0))
	stale2 := insert(t, s, newLogo("cmp_b", t0.Add(time.Minute)))
	stale3 := insert(t, s, newBrief("cmp_a", "cmp_1", t0.Add(2*time.Minute)))
	fresh := insert(t, s, newAsset("cmp_a", "task_2", 1, cutoff))
	oldAvailable := makeAvailable(t, s, newAsset("cmp_a", "task_3", 1, t0))

	got, err := s.MarkAbandoned(ctx, cutoff, now, 2)
	if err != nil {
		t.Fatal(err)
	}
	sameIDs(t, "first batch (oldest first)", got, stale1, stale2)
	checkDeleting(t, got, domain.ReasonAbandoned, now)

	got, err = s.MarkAbandoned(ctx, cutoff, now, 2)
	if err != nil {
		t.Fatal(err)
	}
	sameIDs(t, "second batch", got, stale3)
	wantStatus(t, s, fresh, domain.StatusPending)
	wantStatus(t, s, oldAvailable, domain.StatusAvailable)

	// The task key is free again for a new upload.
	insert(t, s, newAsset("cmp_a", "task_1", 1, now))
	if _, err := s.MarkAbandoned(ctx, cutoff, now, 0); err == nil {
		t.Error("limit 0: want an error")
	}
}

func TestListDeleting(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)

	mark := func(taskID string, at time.Time) domain.File {
		f := makeAvailable(t, s, newAsset("cmp_a", taskID, 1, t0))
		if _, err := s.MarkDeletingByTask(ctx, "cmp_a", taskID, 1, at); err != nil {
			t.Fatal(err)
		}
		return f
	}
	second := mark("task_2", t0.Add(2*time.Minute))
	first := mark("task_1", t0.Add(time.Minute))
	third := mark("task_3", t0.Add(3*time.Minute))
	recent := mark("task_4", t0.Add(10*time.Minute))
	done := mark("task_5", t0)
	if ok, err := s.MarkDeleted(ctx, "cmp_a", done.ID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	makeAvailable(t, s, newAsset("cmp_a", "task_6", 1, t0))

	cutoff := t0.Add(5 * time.Minute)
	got, err := s.ListDeleting(ctx, cutoff, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != first.ID || got[1].ID != second.ID {
		t.Errorf("first page = %v, want [%s %s] in this order", ids(got), first.ID, second.ID)
	}
	got, err = s.ListDeleting(ctx, cutoff, 10)
	if err != nil {
		t.Fatal(err)
	}
	sameIDs(t, "before the cut-off", got, first, second, third)
	got, err = s.ListDeleting(ctx, t0.Add(time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	sameIDs(t, "everything", got, first, second, third, recent)
	if _, err := s.ListDeleting(ctx, cutoff, 0); err == nil {
		t.Error("limit 0: want an error")
	}
}

// Both replicas run the janitor at the same time (D15): every file is taken
// by exactly one of them.
func TestJanitorOnTwoReplicas(t *testing.T) {
	ctx := context.Background()
	path := dbPath(t)
	replicas := []*store.Store{openStore(t, path), openStore(t, path)}

	const files = 60
	for i := range files {
		makeAvailable(t, replicas[0], newBrief("cmp_a", "cmp_1", t0.Add(time.Duration(i)*time.Second)))
	}

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		seen = map[string]int{}
	)
	for _, s := range replicas {
		wg.Go(func() {
			for {
				got, err := s.MarkExpired(ctx, t0.Add(time.Hour), t0.Add(time.Hour), 7)
				if err != nil {
					t.Errorf("MarkExpired: %v", err)
					return
				}
				if len(got) == 0 {
					return
				}
				mu.Lock()
				for _, f := range got {
					seen[f.ID]++
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()

	if len(seen) != files {
		t.Errorf("%d files expired, want %d", len(seen), files)
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("file %s returned %d times", id, n)
		}
	}
}

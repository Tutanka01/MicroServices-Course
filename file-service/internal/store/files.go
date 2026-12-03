package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
)

// fileColumns is the column list read by scanFile, in its order.
const fileColumns = `id, company_id, kind, status, object_key, content_type, size_bytes, sha256,
	filename, campaign_id, task_id, run, uploaded_by, created_at, available_at, delete_reason, deleted_at`

// --- Upload (§5.1) ---

// InsertPending inserts f as a new PENDING file and returns it as stored
// (CreatedAt in UTC, millisecond precision). f.Status must be PENDING; its
// SHA256, AvailableAt and deletion fields are ignored.
//
// If f has a task key that a PENDING or AVAILABLE file already uses, nothing is
// inserted and the error is ErrDuplicateTaskKey (two replicas raced on the
// same task): read the winner with FindLiveByTaskKey.
func (s *Store) InsertPending(ctx context.Context, f domain.File) (domain.File, error) {
	if err := checkAttempt(f); err != nil {
		return domain.File{}, fmt.Errorf("insert pending: %w", err)
	}
	f = pendingFile(f)
	inserted, err := insertPending(ctx, s.db, f)
	if err != nil {
		return domain.File{}, fmt.Errorf("insert pending: %w", err)
	}
	if !inserted {
		return domain.File{}, ErrDuplicateTaskKey
	}
	return f, nil
}

// execer is the part of *sql.DB and *sql.Tx used by insertPending.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// insertPending inserts the PENDING row f. It reports false when a live file
// already has the task key of f.
func insertPending(ctx context.Context, db execer, f domain.File) (bool, error) {
	// The conflict target repeats the WHERE of ux_files_task_run_kind word for
	// word: SQLite only matches a partial index when it can prove it from the text.
	n, err := rowsAffected(db.ExecContext(ctx, `INSERT INTO files
		(id, company_id, kind, status, object_key, content_type, size_bytes,
		 filename, campaign_id, task_id, run, uploaded_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (company_id, task_id, run, kind)
			WHERE task_id IS NOT NULL AND status IN ('PENDING', 'AVAILABLE')
		DO NOTHING`,
		f.ID, f.CompanyID, string(f.Kind), string(f.Status), f.ObjectKey, f.ContentType, f.SizeBytes,
		nullString(f.Filename), nullString(f.Labels.CampaignID), nullString(f.Labels.TaskID),
		sql.NullInt64{Int64: int64(f.Labels.Run), Valid: f.Labels.TaskID != ""},
		nullString(f.UploadedBy), formatTime(f.CreatedAt)))
	return n > 0, err
}

// FindLiveByTaskKey returns the PENDING or AVAILABLE file of a task run and
// kind, if any. This is the only read that returns PENDING files: the upload
// needs them to answer 409 or to take a stale one over.
func (s *Store) FindLiveByTaskKey(ctx context.Context, companyID, taskID string, run int, kind domain.Kind) (domain.File, bool, error) {
	// Literal statuses, so the planner can use the partial unique index.
	f, err := scanFile(s.db.QueryRowContext(ctx, `SELECT `+fileColumns+` FROM files
		WHERE company_id = ? AND task_id = ? AND run = ? AND kind = ?
		  AND task_id IS NOT NULL AND status IN ('PENDING', 'AVAILABLE')`,
		companyID, taskID, run, string(kind)))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.File{}, false, nil
	}
	if err != nil {
		return domain.File{}, false, fmt.Errorf("find live file: %w", err)
	}
	return f, true, nil
}

// TakeOverPending replaces the PENDING file of f's task key, when it was
// created before staleBefore (its upload crashed, §5.1), by the new attempt f.
// In one transaction, the stale row moves to DELETING (reason ABANDONED,
// DeletedAt = now) and f is inserted as a new PENDING row.
//
// f is a complete new attempt, with its own ID and object key: the two
// attempts never write the same object, so a slow old upload that wakes up can
// neither overwrite nor remove the bytes of the new one. The object of the old
// attempt, if any, is removed by the janitor like any other DELETING file.
//
// It returns f as stored, and false when there is no stale PENDING file for
// the key (another replica took it over first, the janitor abandoned it, or
// the upload finished): read the key again with FindLiveByTaskKey.
func (s *Store) TakeOverPending(ctx context.Context, f domain.File, staleBefore, now time.Time) (domain.File, bool, error) {
	if err := checkAttempt(f); err != nil {
		return domain.File{}, false, fmt.Errorf("take over pending: %w", err)
	}
	if f.Labels.TaskID == "" {
		return domain.File{}, false, errors.New("take over pending: only a file with a task key can be taken over")
	}
	if f.CreatedAt.Before(staleBefore) {
		return domain.File{}, false, errors.New("take over pending: the new CreatedAt must not be stale itself")
	}
	f = pendingFile(f)

	tx, err := s.db.BeginTx(ctx, nil) // IMMEDIATE (DSN): the write lock is held from here
	if err != nil {
		return domain.File{}, false, fmt.Errorf("take over pending: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // no-op after Commit

	abandoned, err := rowsAffected(tx.ExecContext(ctx, `UPDATE files
		SET status = ?, delete_reason = ?, deleted_at = ?
		WHERE company_id = ? AND task_id = ? AND run = ? AND kind = ?
		  AND status = ? AND created_at < ?`,
		string(domain.StatusDeleting), string(domain.ReasonAbandoned), formatTime(now),
		f.CompanyID, f.Labels.TaskID, f.Labels.Run, string(f.Kind),
		string(domain.StatusPending), formatTime(staleBefore)))
	if err != nil {
		return domain.File{}, false, fmt.Errorf("take over pending: %w", err)
	}
	if abandoned == 0 {
		return domain.File{}, false, nil
	}
	// The stale row left the unique index, so the key is free for f.
	inserted, err := insertPending(ctx, tx, f)
	if err != nil {
		return domain.File{}, false, fmt.Errorf("take over pending: %w", err)
	}
	if !inserted {
		return domain.File{}, false, errors.New("take over pending: the task key is still in use")
	}
	if err := tx.Commit(); err != nil {
		return domain.File{}, false, fmt.Errorf("take over pending: %w", err)
	}
	return f, true, nil
}

// MarkAvailable moves the upload attempt f from PENDING to AVAILABLE with its
// actual SizeBytes and SHA256. It reports false if the row is no longer the
// PENDING row of this attempt (deleted, abandoned or taken over): the caller
// must then treat the upload as failed and remove its own object.
func (s *Store) MarkAvailable(ctx context.Context, f domain.File, now time.Time) (bool, error) {
	if f.SHA256 == "" || f.SizeBytes < 0 {
		return false, errors.New("mark available: SHA256 and a size are required")
	}
	return s.change(ctx, "mark available", `UPDATE files
		SET status = ?, size_bytes = ?, sha256 = ?, available_at = ?
		WHERE id = ? AND company_id = ? AND status = ? AND created_at = ?`,
		string(domain.StatusAvailable), f.SizeBytes, f.SHA256, formatTime(now),
		f.ID, f.CompanyID, string(domain.StatusPending), formatTime(f.CreatedAt))
}

// DeletePending deletes the PENDING row of the upload attempt f, after a failed
// upload (§5.1). It reports false if the row is no longer the PENDING row of
// this attempt; it never deletes an AVAILABLE file or the row of another attempt.
func (s *Store) DeletePending(ctx context.Context, f domain.File) (bool, error) {
	return s.change(ctx, "delete pending", `DELETE FROM files
		WHERE id = ? AND company_id = ? AND status = ? AND created_at = ?`,
		f.ID, f.CompanyID, string(domain.StatusPending), formatTime(f.CreatedAt))
}

// AbandonPending moves the PENDING row of the upload attempt f to DELETING
// (reason ABANDONED, DeletedAt = now). The upload uses it instead of
// DeletePending when it could not remove its own object: the task key is free
// at once, and the janitor removes the object later like any other DELETING
// file. It reports false if the row is no longer the PENDING row of this attempt.
func (s *Store) AbandonPending(ctx context.Context, f domain.File, now time.Time) (bool, error) {
	return s.change(ctx, "abandon pending", `UPDATE files
		SET status = ?, delete_reason = ?, deleted_at = ?
		WHERE id = ? AND company_id = ? AND status = ? AND created_at = ?`,
		string(domain.StatusDeleting), string(domain.ReasonAbandoned), formatTime(now),
		f.ID, f.CompanyID, string(domain.StatusPending), formatTime(f.CreatedAt))
}

// --- Reads ---

// Get returns the AVAILABLE file fileID of companyID. Any other case (unknown
// file, other company, PENDING, DELETING, DELETED) is domain.ErrNotFound.
func (s *Store) Get(ctx context.Context, companyID, fileID string) (domain.File, error) {
	f, err := scanFile(s.db.QueryRowContext(ctx, `SELECT `+fileColumns+` FROM files
		WHERE id = ? AND company_id = ? AND status = ?`,
		fileID, companyID, string(domain.StatusAvailable)))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.File{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.File{}, fmt.Errorf("get file: %w", err)
	}
	return f, nil
}

// --- Deletion (§5.3, BR8) ---
//
// The MarkDeleting* methods move the PENDING and AVAILABLE files they select to
// DELETING, with a reason and DeletedAt = now, and return them (as stored after
// the change, in no particular order) so the caller can remove their objects
// and then call MarkDeleted. Files already DELETING or DELETED are not
// returned: a second call returns nothing (idempotent).

// MarkDeletingByTask marks the files of a task (reason COMPENSATION). With
// run > 0 only that run is selected, so a later successful run is kept; with
// run == 0 every run is.
func (s *Store) MarkDeletingByTask(ctx context.Context, companyID, taskID string, run int, now time.Time) ([]domain.File, error) {
	if run < 0 {
		return nil, errors.New("mark deleting by task: run must be >= 0")
	}
	return s.queryFiles(ctx, "mark deleting by task", `UPDATE files
		SET status = ?, delete_reason = ?, deleted_at = ?
		WHERE company_id = ? AND task_id = ? AND (? = 0 OR run = ?) AND status IN (?, ?)
		RETURNING `+fileColumns,
		string(domain.StatusDeleting), string(domain.ReasonCompensation), formatTime(now),
		companyID, taskID, run, run, string(domain.StatusPending), string(domain.StatusAvailable))
}

// MarkDeletingByCampaign marks the files of a campaign (reason CAMPAIGN).
func (s *Store) MarkDeletingByCampaign(ctx context.Context, companyID, campaignID string, now time.Time) ([]domain.File, error) {
	return s.queryFiles(ctx, "mark deleting by campaign", `UPDATE files
		SET status = ?, delete_reason = ?, deleted_at = ?
		WHERE company_id = ? AND campaign_id = ? AND status IN (?, ?)
		RETURNING `+fileColumns,
		string(domain.StatusDeleting), string(domain.ReasonCampaign), formatTime(now),
		companyID, campaignID, string(domain.StatusPending), string(domain.StatusAvailable))
}

// MarkDeletingByCompany marks every file of a closed company, logos included
// (reason COMPANY_CLOSED).
func (s *Store) MarkDeletingByCompany(ctx context.Context, companyID string, now time.Time) ([]domain.File, error) {
	return s.queryFiles(ctx, "mark deleting by company", `UPDATE files
		SET status = ?, delete_reason = ?, deleted_at = ?
		WHERE company_id = ? AND status IN (?, ?)
		RETURNING `+fileColumns,
		string(domain.StatusDeleting), string(domain.ReasonCompanyClosed), formatTime(now),
		companyID, string(domain.StatusPending), string(domain.StatusAvailable))
}

// MarkDeleted moves a DELETING file to DELETED once its object is removed. The
// row stays as a tombstone. It reports false if the file is not DELETING.
func (s *Store) MarkDeleted(ctx context.Context, companyID, fileID string) (bool, error) {
	return s.change(ctx, "mark deleted", `UPDATE files SET status = ?
		WHERE id = ? AND company_id = ? AND status = ?`,
		string(domain.StatusDeleted), fileID, companyID, string(domain.StatusDeleting))
}

// ReopenDeletion moves a DELETED file back to DELETING (DeletedAt = now), so
// that the janitor removes its object again. An upload uses it when it finds
// that its row was deleted while its bytes were coming in, and it could not
// remove the object it has just written: without it, nothing would ever lead
// to that object. It reports false if the file is not DELETED.
func (s *Store) ReopenDeletion(ctx context.Context, companyID, fileID string, now time.Time) (bool, error) {
	return s.change(ctx, "reopen deletion", `UPDATE files SET status = ?, deleted_at = ?
		WHERE id = ? AND company_id = ? AND status = ?`,
		string(domain.StatusDeleting), formatTime(now), fileID, companyID, string(domain.StatusDeleted))
}

// --- Janitor (§5.4) ---
//
// The janitor methods work across companies, on at most limit rows (oldest
// first), and are safe to run from both replicas at the same time: each row is
// moved by one conditional statement, so a row is returned to one caller only.

// MarkExpired moves at most limit AVAILABLE files created before createdBefore
// to DELETING (reason RETENTION, BR8) and returns them. Logos are kept until the
// company is closed.
func (s *Store) MarkExpired(ctx context.Context, createdBefore, now time.Time, limit int) ([]domain.File, error) {
	if limit < 1 {
		return nil, errors.New("mark expired: limit must be >= 1")
	}
	return s.queryFiles(ctx, "mark expired", `UPDATE files
		SET status = ?, delete_reason = ?, deleted_at = ?
		WHERE status = ? AND id IN (
			SELECT id FROM files
			WHERE status = ? AND kind <> ? AND created_at < ?
			ORDER BY created_at, id LIMIT ?)
		RETURNING `+fileColumns,
		string(domain.StatusDeleting), string(domain.ReasonRetention), formatTime(now),
		string(domain.StatusAvailable),
		string(domain.StatusAvailable), string(domain.KindLogo), formatTime(createdBefore), limit)
}

// MarkAbandoned moves at most limit PENDING files created before createdBefore
// (their upload never finished) to DELETING (reason ABANDONED) and returns
// them. This frees their task key; their objects, if any, are removed by the
// DELETING pass like any other deletion.
func (s *Store) MarkAbandoned(ctx context.Context, createdBefore, now time.Time, limit int) ([]domain.File, error) {
	if limit < 1 {
		return nil, errors.New("mark abandoned: limit must be >= 1")
	}
	return s.queryFiles(ctx, "mark abandoned", `UPDATE files
		SET status = ?, delete_reason = ?, deleted_at = ?
		WHERE status = ? AND created_at < ? AND id IN (
			SELECT id FROM files
			WHERE status = ? AND created_at < ?
			ORDER BY created_at, id LIMIT ?)
		RETURNING `+fileColumns,
		string(domain.StatusDeleting), string(domain.ReasonAbandoned), formatTime(now),
		string(domain.StatusPending), formatTime(createdBefore),
		string(domain.StatusPending), formatTime(createdBefore), limit)
}

// ListDeleting returns at most limit DELETING files marked before
// deletedBefore, oldest first, whose objects must be removed. Pass now to take
// them all, or now minus a grace period to leave the most recent ones to the
// request that is removing them.
func (s *Store) ListDeleting(ctx context.Context, deletedBefore time.Time, limit int) ([]domain.File, error) {
	if limit < 1 {
		return nil, errors.New("list deleting: limit must be >= 1")
	}
	return s.queryFiles(ctx, "list deleting", `SELECT `+fileColumns+` FROM files
		WHERE status = ? AND deleted_at < ?
		ORDER BY deleted_at, id LIMIT ?`,
		string(domain.StatusDeleting), formatTime(deletedBefore), limit)
}

// --- Helpers ---

// checkAttempt checks the fields of a new upload attempt. The use case has
// validated them already; this catches programming errors before they reach
// the database (notably an object key outside the company prefix).
func checkAttempt(f domain.File) error {
	if _, err := domain.ParseKind(string(f.Kind)); err != nil {
		return err
	}
	switch {
	case f.Status != domain.StatusPending:
		return fmt.Errorf("status must be %s, not %q", domain.StatusPending, f.Status)
	case !domain.ValidFileID(f.ID) || !domain.ValidID(f.CompanyID):
		return errors.New("ID and CompanyID must be valid identifiers")
	case f.ContentType == "":
		return errors.New("ContentType is required")
	case f.ObjectKey != domain.ObjectKey(f.CompanyID, f.Kind, f.ID):
		return errors.New("ObjectKey does not match the company, kind and ID")
	case f.SizeBytes < 0:
		return errors.New("SizeBytes must be >= 0")
	case f.CreatedAt.IsZero():
		return errors.New("CreatedAt is required")
	}
	return f.Labels.Validate(f.Kind)
}

// pendingFile returns the upload attempt f as it is stored: PENDING, CreatedAt
// in UTC with millisecond precision, no checksum and no deletion fields.
func pendingFile(f domain.File) domain.File {
	return domain.File{
		ID: f.ID, CompanyID: f.CompanyID, Kind: f.Kind, Status: domain.StatusPending,
		ObjectKey: f.ObjectKey, ContentType: f.ContentType, SizeBytes: f.SizeBytes,
		Filename: f.Filename, Labels: f.Labels, UploadedBy: f.UploadedBy,
		CreatedAt: normalize(f.CreatedAt),
	}
}

// change runs a conditional write and reports whether a row changed.
func (s *Store) change(ctx context.Context, op, query string, args ...any) (bool, error) {
	n, err := rowsAffected(s.db.ExecContext(ctx, query, args...))
	if err != nil {
		return false, fmt.Errorf("%s: %w", op, err)
	}
	return n > 0, nil
}

func rowsAffected(res sql.Result, err error) (int64, error) {
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// queryFiles runs a SELECT, or an UPDATE ... RETURNING, and scans the files.
func (s *Store) queryFiles(ctx context.Context, op, query string, args ...any) ([]domain.File, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()

	var files []domain.File
	for rows.Next() {
		f, err := scanFile(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		files = append(files, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return files, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanFile(sc scanner) (domain.File, error) {
	var (
		f                               domain.File
		kind, status, createdAt         string
		sha, filename, campaign, task   sql.NullString
		uploadedBy, availableAt, reason sql.NullString
		deletedAt                       sql.NullString
		run                             sql.NullInt64
	)
	err := sc.Scan(&f.ID, &f.CompanyID, &kind, &status, &f.ObjectKey, &f.ContentType, &f.SizeBytes, &sha,
		&filename, &campaign, &task, &run, &uploadedBy, &createdAt, &availableAt, &reason, &deletedAt)
	if err != nil {
		return domain.File{}, err
	}
	f.Kind, f.Status, f.DeleteReason = domain.Kind(kind), domain.Status(status), domain.DeleteReason(reason.String)
	f.SHA256, f.Filename, f.UploadedBy = sha.String, filename.String, uploadedBy.String
	f.Labels = domain.Labels{CampaignID: campaign.String, TaskID: task.String, Run: int(run.Int64)}
	if f.CreatedAt, err = parseTime(createdAt); err != nil {
		return domain.File{}, err
	}
	if f.AvailableAt, err = parseOptionalTime(availableAt); err != nil {
		return domain.File{}, err
	}
	if f.DeletedAt, err = parseOptionalTime(deletedAt); err != nil {
		return domain.File{}, err
	}
	return f, nil
}

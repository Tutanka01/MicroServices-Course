package files

import (
	"context"
	"log/slog"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/logging"
)

// Deletion works in two moves (D5, §5.3):
//
//  1. the rows go to DELETING in one statement. From that instant the files
//     are invisible on every read route, whatever happens next;
//  2. the objects are removed, then each row goes to DELETED (Purge).
//
// Move 2 is tried at once for a task or a campaign, so that a compensation
// leaves nothing behind when MinIO is up. If it fails, the rows simply stay
// DELETING and the janitor finishes the work. The answer to the caller is the
// number of files of move 1: it does not depend on MinIO.
//
// An upload still running for a deleted key is not interrupted: when it
// finishes it finds its row gone from PENDING, removes its own object and
// answers 409 (see receive).

// DeleteByTask deletes the files of a task (deleteObjects, compensation of a
// failed task, SAD Figure 8). With run >= 1 only that run is deleted, so a
// later successful run of the same task is kept; with run == 0 every run is.
// It returns how many files were deleted; calling it again returns 0.
func (s *Service) DeleteByTask(ctx context.Context, companyID, taskID string, run int) (int, error) {
	switch {
	case companyID == "":
		return 0, domain.Invalid("companyId is required.")
	case !domain.ValidID(companyID):
		return 0, domain.Invalid("companyId is malformed.")
	case !domain.ValidID(taskID):
		return 0, domain.Invalid("taskId is malformed.")
	case run < 0:
		return 0, domain.Invalid("run must be an integer >= 1.")
	}
	marked, err := s.repo.MarkDeletingByTask(ctx, companyID, taskID, run, s.now())
	if err != nil {
		return 0, unavailable("mark files of the task deleting", err)
	}
	logging.FromContext(ctx).InfoContext(ctx, "files of a task deleted",
		logging.Event("files_deleted"), slog.String("reason", string(domain.ReasonCompensation)),
		slog.String(logging.KeyCompanyID, companyID), slog.String(logging.KeyTaskID, taskID),
		slog.Int("run", run), slog.Int("deleted", len(marked)))
	s.purgeNow(ctx, marked)
	return len(marked), nil
}

// DeleteByCampaign deletes every file of a campaign, its brief included.
func (s *Service) DeleteByCampaign(ctx context.Context, companyID, campaignID string) (int, error) {
	switch {
	case companyID == "":
		return 0, domain.Invalid("companyId is required.")
	case !domain.ValidID(companyID):
		return 0, domain.Invalid("companyId is malformed.")
	case !domain.ValidID(campaignID):
		return 0, domain.Invalid("campaignId is malformed.")
	}
	marked, err := s.repo.MarkDeletingByCampaign(ctx, companyID, campaignID, s.now())
	if err != nil {
		return 0, unavailable("mark files of the campaign deleting", err)
	}
	logging.FromContext(ctx).InfoContext(ctx, "files of a campaign deleted",
		logging.Event("files_deleted"), slog.String("reason", string(domain.ReasonCampaign)),
		slog.String(logging.KeyCompanyID, companyID), slog.String("campaignId", campaignID),
		slog.Int("deleted", len(marked)))
	s.purgeNow(ctx, marked)
	return len(marked), nil
}

// DeleteByCompany deletes every file of a closed company, logos included
// (BR8). A company can hold many files, so the objects are left to the
// janitor: the call only marks the rows and returns at once.
func (s *Service) DeleteByCompany(ctx context.Context, companyID string) (int, error) {
	switch {
	case companyID == "":
		return 0, domain.Invalid("companyId is required.")
	case !domain.ValidID(companyID):
		return 0, domain.Invalid("companyId is malformed.")
	}
	marked, err := s.repo.MarkDeletingByCompany(ctx, companyID, s.now())
	if err != nil {
		return 0, unavailable("mark files of the company deleting", err)
	}
	logging.FromContext(ctx).InfoContext(ctx, "files of a closed company deleted",
		logging.Event("files_deleted"), slog.String("reason", string(domain.ReasonCompanyClosed)),
		slog.String(logging.KeyCompanyID, companyID), slog.Int("deleted", len(marked)))
	return len(marked), nil
}

// Purge finishes the deletion of a DELETING file: it removes the object, then
// marks the row DELETED. The order matters: a row is never DELETED while its
// object may still exist. It is safe to call twice, and from two replicas at
// once (removing a missing object is not an error, and the second MarkDeleted
// changes nothing).
func (s *Service) Purge(ctx context.Context, f domain.File) error {
	if err := s.objects.Remove(ctx, f.ObjectKey); err != nil {
		return unavailable("remove object", err)
	}
	if _, err := s.repo.MarkDeleted(ctx, f.CompanyID, f.ID); err != nil {
		return unavailable("mark file deleted", err)
	}
	return nil
}

// purgeNow purges the files just marked DELETING, in the request. It stops at
// the first failure: if MinIO is down, the next removals would only add their
// timeouts to the request. What is left is purged by the janitor.
func (s *Service) purgeNow(ctx context.Context, marked []domain.File) {
	for i, f := range marked {
		if err := s.Purge(ctx, f); err != nil {
			logging.FromContext(ctx).WarnContext(ctx, "objects not removed yet, left to the janitor",
				slog.Int("left", len(marked)-i), logging.Err(err))
			return
		}
	}
}

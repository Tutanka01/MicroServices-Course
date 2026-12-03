package httpapi

import (
	"net/http"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
)

// deletedCount is the answer of the deletion routes.
type deletedCount struct {
	// Deleted is the number of files that left the visible state with this call.
	Deleted int `json:"deleted"`
}

// deleteFiles handles DELETE /internal/v1/files (deleteObjects): the files of
// one task (compensation, SAD Figure 8) or of one campaign. Idempotent: a
// second call, or unknown identifiers, answer {"deleted": 0}.
func (a *api) deleteFiles(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	companyID, taskID, campaignID := q.Get("companyId"), q.Get("taskId"), q.Get("campaignId")

	var (
		deleted int
		reason  = domain.ReasonCompensation
		err     error
	)
	switch {
	case taskID != "" && campaignID != "":
		err = domain.Invalid("Give taskId or campaignId, not both.")
	case taskID == "" && campaignID == "":
		err = domain.Invalid("taskId or campaignId is required.")
	case campaignID != "" && q.Has("run"):
		err = domain.Invalid("run is only allowed with taskId.")
	case campaignID != "":
		reason = domain.ReasonCampaign
		deleted, err = a.opts.Files.DeleteByCampaign(r.Context(), companyID, campaignID)
	default:
		run := 0 // every run of the task
		if q.Has("run") {
			run, err = parseRun(q.Get("run"))
		}
		if err == nil {
			deleted, err = a.opts.Files.DeleteByTask(r.Context(), companyID, taskID, run)
		}
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.opts.Metrics.FilesDeleted(string(reason), deleted)
	writeJSON(w, http.StatusOK, deletedCount{Deleted: deleted})
}

// deleteCompanyFiles handles DELETE /internal/v1/companies/{companyId}/files
// (BR8, account closed). 202: the files are hidden at once, their objects are
// removed by the janitor.
func (a *api) deleteCompanyFiles(w http.ResponseWriter, r *http.Request) {
	deleted, err := a.opts.Files.DeleteByCompany(r.Context(), r.PathValue("companyId"))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.opts.Metrics.FilesDeleted(string(domain.ReasonCompanyClosed), deleted)
	writeJSON(w, http.StatusAccepted, deletedCount{Deleted: deleted})
}

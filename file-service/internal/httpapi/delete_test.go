package httpapi

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
)

// deleteCount sends a DELETE on an internal route and returns the count.
func (a *testAPI) deleteCount(t *testing.T, path string, wantStatus int) int {
	t.Helper()
	w := a.get(t, http.MethodDelete, path, nil)
	if w.Code != wantStatus {
		t.Fatalf("DELETE %s: status = %d, want %d; body: %s", path, w.Code, wantStatus, w.Body)
	}
	return decodeJSON[deletedCount](t, w).Deleted
}

func deletePath(q url.Values) string { return "/internal/v1/files?" + q.Encode() }

// wantGone checks that a file answers 404 on every read route.
func (a *testAPI) wantGone(t *testing.T, fileID, companyID string) {
	t.Helper()
	for name, path := range map[string]string{
		"reference": referencePath(fileID, companyID),
		"content":   contentPath(fileID, companyID),
	} {
		if w := a.get(t, http.MethodGet, path, nil); w.Code != http.StatusNotFound {
			t.Errorf("%s of deleted file %s: status = %d, want 404", name, fileID, w.Code)
		}
	}
	link := a.createLinkRequest(t, fileID, `{"companyId":"`+companyID+`","userId":"`+userA+`"}`)
	if link.Code != http.StatusNotFound {
		t.Errorf("link to deleted file %s: status = %d, want 404", fileID, link.Code)
	}
}

// wantReadable checks that a file is still served.
func (a *testAPI) wantReadable(t *testing.T, fileID, companyID string) {
	t.Helper()
	if w := a.get(t, http.MethodGet, contentPath(fileID, companyID), nil); w.Code != http.StatusOK {
		t.Errorf("content of file %s: status = %d, want 200", fileID, w.Code)
	}
}

func objectKey(f storedFile) string { return domain.ObjectKey(f.CompanyID, f.Kind, f.FileID) }

// wantObject checks whether the bytes of a file are still in the object store.
func (a *testAPI) wantObject(t *testing.T, f storedFile, want bool) {
	t.Helper()
	if _, ok := a.objects.Bytes(objectKey(f)); ok != want {
		t.Errorf("object of %s present = %v, want %v", f.FileID, ok, want)
	}
}

// Compensation of a failed task (SAD Figure 8): only the run named is deleted.
func TestDeleteFilesByTaskRun(t *testing.T) {
	api := newTestAPI(t)
	run1 := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)
	run2 := api.upload(t, assetQuery("2"), "text/markdown", markdownDoc)
	otherTask := assetQuery("1")
	otherTask.Set("taskId", "task_other")
	other := api.upload(t, otherTask, "text/markdown", markdownDoc)
	link := api.link(t, run1.FileID)
	q := url.Values{"companyId": {companyA}, "taskId": {taskPost}, "run": {"1"}}

	if n := api.deleteCount(t, deletePath(q), http.StatusOK); n != 1 {
		t.Fatalf("deleted = %d, want 1", n)
	}

	api.wantGone(t, run1.FileID, companyA)
	api.wantObject(t, run1, false)
	if w := api.get(t, http.MethodGet, link, nil); w.Code != http.StatusNotFound {
		t.Errorf("download link of the deleted file: status = %d, want 404", w.Code)
	}
	for _, kept := range []storedFile{run2, other} {
		api.wantReadable(t, kept.FileID, companyA)
		api.wantObject(t, kept, true)
	}
	if !strings.Contains(api.logs.String(), `"event":"files_deleted"`) {
		t.Error("the deletion is not logged")
	}

	// Idempotent: the campaign-manager may retry on a timeout.
	if n := api.deleteCount(t, deletePath(q), http.StatusOK); n != 0 {
		t.Errorf("second call: deleted = %d, want 0", n)
	}

	// The key is free again: the task can be relaunched with the same run.
	again := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)
	if again.FileID == run1.FileID {
		t.Error("the new upload reused the deleted file")
	}
}

// Without run, every run of the task is deleted.
func TestDeleteFilesByTaskAllRuns(t *testing.T) {
	api := newTestAPI(t)
	run1 := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)
	run2 := api.upload(t, assetQuery("2"), "text/markdown", markdownDoc)

	n := api.deleteCount(t, deletePath(url.Values{"companyId": {companyA}, "taskId": {taskPost}}), http.StatusOK)

	if n != 2 {
		t.Errorf("deleted = %d, want 2", n)
	}
	api.wantGone(t, run1.FileID, companyA)
	api.wantGone(t, run2.FileID, companyA)
}

func TestDeleteFilesByCampaign(t *testing.T) {
	api := newTestAPI(t)
	brief := api.upload(t, url.Values{"companyId": {companyA}, "kind": {"brief"}, "campaignId": {campaign}}, "text/plain", []byte("Our brief."))
	asset := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)
	pkg := api.upload(t, packageQuery("campaign.zip"), "application/zip", zipArchive)
	otherCampaign := assetQuery("1")
	otherCampaign.Set("campaignId", "cmp_other")
	otherCampaign.Set("taskId", "task_other")
	kept := api.upload(t, otherCampaign, "text/markdown", markdownDoc)
	logo := api.upload(t, url.Values{"companyId": {companyA}, "kind": {"logo"}}, "image/png", pngImage)
	q := url.Values{"companyId": {companyA}, "campaignId": {campaign}}

	if n := api.deleteCount(t, deletePath(q), http.StatusOK); n != 3 {
		t.Fatalf("deleted = %d, want 3 (brief, asset, package)", n)
	}

	for _, f := range []storedFile{brief, asset, pkg} {
		api.wantGone(t, f.FileID, companyA)
		api.wantObject(t, f, false)
	}
	for _, f := range []storedFile{kept, logo} {
		api.wantReadable(t, f.FileID, companyA)
	}
	if n := api.deleteCount(t, deletePath(q), http.StatusOK); n != 0 {
		t.Errorf("second call: deleted = %d, want 0", n)
	}
}

// S1: a deletion never reaches the files of another company, even with the
// same task and campaign identifiers.
func TestDeleteFilesIsScopedToTheCompany(t *testing.T) {
	api := newTestAPI(t)
	qB := assetQuery("1")
	qB.Set("companyId", companyB)
	ofB := api.upload(t, qB, "text/markdown", markdownDoc)
	logoB := api.upload(t, url.Values{"companyId": {companyB}, "kind": {"logo"}}, "image/png", pngImage)

	for _, q := range []url.Values{
		{"companyId": {companyA}, "taskId": {taskPost}},
		{"companyId": {companyA}, "campaignId": {campaign}},
	} {
		if n := api.deleteCount(t, deletePath(q), http.StatusOK); n != 0 {
			t.Errorf("DELETE %v as company A: deleted = %d, want 0", q, n)
		}
	}
	if n := api.deleteCount(t, "/internal/v1/companies/"+companyA+"/files", http.StatusAccepted); n != 0 {
		t.Errorf("closing company A: deleted = %d, want 0", n)
	}

	api.wantReadable(t, ofB.FileID, companyB)
	api.wantReadable(t, logoB.FileID, companyB)
}

// BR8: a closed company loses everything, logos included. The objects are
// removed by the janitor, but nothing is readable from the first instant.
func TestDeleteCompanyFiles(t *testing.T) {
	api := newTestAPI(t)
	asset := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)
	logo := api.upload(t, url.Values{"companyId": {companyA}, "kind": {"logo"}}, "image/png", pngImage)
	path := "/internal/v1/companies/" + companyA + "/files"

	if n := api.deleteCount(t, path, http.StatusAccepted); n != 2 {
		t.Fatalf("deleted = %d, want 2", n)
	}

	api.wantGone(t, asset.FileID, companyA)
	api.wantGone(t, logo.FileID, companyA)
	deleting, err := api.store.ListDeleting(context.Background(), api.clock.Now().Add(time.Second), 10)
	if err != nil || len(deleting) != 2 {
		t.Fatalf("deleting = %d rows, err = %v, want 2 left to the janitor", len(deleting), err)
	}
	for _, f := range deleting {
		if f.DeleteReason != domain.ReasonCompanyClosed {
			t.Errorf("file %s: reason %s", f.ID, f.DeleteReason)
		}
	}
	if n := api.deleteCount(t, path, http.StatusAccepted); n != 0 {
		t.Errorf("second call: deleted = %d, want 0", n)
	}
}

// MinIO is down during a compensation: the files are hidden anyway, the answer
// is the same, and the rows wait for the janitor.
func TestDeleteFilesWithStorageDown(t *testing.T) {
	api := newTestAPI(t)
	run1 := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)
	api.objects.SetUnavailable(true)

	n := api.deleteCount(t, deletePath(url.Values{"companyId": {companyA}, "taskId": {taskPost}, "run": {"1"}}), http.StatusOK)

	if n != 1 {
		t.Errorf("deleted = %d, want 1", n)
	}
	api.objects.SetUnavailable(false)
	api.wantGone(t, run1.FileID, companyA)
	api.wantObject(t, run1, true) // not removed yet
	deleting, err := api.store.ListDeleting(context.Background(), api.clock.Now().Add(time.Second), 10)
	if err != nil || len(deleting) != 1 || deleting[0].ID != run1.FileID || deleting[0].DeleteReason != domain.ReasonCompensation {
		t.Errorf("deleting = %+v, err = %v, want the file left to the janitor", deleting, err)
	}
}

// The PENDING row of an upload is deleted too, and its key is free at once.
// (What happens to an upload that is really running at that moment is tested
// in internal/files: TestUploadDeletedWhileReceiving.)
func TestDeleteFilesIncludesPendingRows(t *testing.T) {
	api := newTestAPI(t)
	api.pendingAsset(t, api.clock.Now())

	n := api.deleteCount(t, deletePath(url.Values{"companyId": {companyA}, "taskId": {taskPost}, "run": {"1"}}), http.StatusOK)

	if n != 1 {
		t.Errorf("deleted = %d, want 1", n)
	}
	api.wantNothingStored(t)
}

func TestDeleteFilesValidation(t *testing.T) {
	api := newTestAPI(t)
	stored := api.upload(t, assetQuery("1"), "text/markdown", markdownDoc)

	tests := []struct {
		name string
		path string
	}{
		{"no companyId", deletePath(url.Values{"taskId": {taskPost}})},
		{"malformed companyId", deletePath(url.Values{"companyId": {"a b"}, "taskId": {taskPost}})},
		{"neither taskId nor campaignId", deletePath(url.Values{"companyId": {companyA}})},
		{"both taskId and campaignId", deletePath(url.Values{"companyId": {companyA}, "taskId": {taskPost}, "campaignId": {campaign}})},
		{"run without taskId", deletePath(url.Values{"companyId": {companyA}, "campaignId": {campaign}, "run": {"1"}})},
		{"run zero", deletePath(url.Values{"companyId": {companyA}, "taskId": {taskPost}, "run": {"0"}})},
		{"run not a number", deletePath(url.Values{"companyId": {companyA}, "taskId": {taskPost}, "run": {"all"}})},
		{"malformed taskId", deletePath(url.Values{"companyId": {companyA}, "taskId": {"task/1"}})},
		{"malformed campaignId", deletePath(url.Values{"companyId": {companyA}, "campaignId": {"cmp 1"}})},
		{"malformed company in the path", "/internal/v1/companies/a%20b/files"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantError(t, api.get(t, http.MethodDelete, tt.path, nil), http.StatusBadRequest, domain.CodeValidation)
		})
	}

	t.Run("forwarded request", func(t *testing.T) {
		header := http.Header{"X-Forwarded-For": {"203.0.113.7"}}
		for _, path := range []string{
			deletePath(url.Values{"companyId": {companyA}, "taskId": {taskPost}}),
			"/internal/v1/companies/" + companyA + "/files",
		} {
			wantError(t, api.get(t, http.MethodDelete, path, header), http.StatusNotFound, domain.CodeNotFound)
		}
	})

	api.wantReadable(t, stored.FileID, companyA) // nothing above deleted anything
}

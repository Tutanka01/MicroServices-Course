package domain

import "time"

// Status is the lifecycle state of a file (D5):
//
//	PENDING -> AVAILABLE -> DELETING -> DELETED
//
// Only AVAILABLE files can be read or downloaded.
type Status string

// File states.
const (
	StatusPending   Status = "PENDING"
	StatusAvailable Status = "AVAILABLE"
	StatusDeleting  Status = "DELETING"
	StatusDeleted   Status = "DELETED"
)

// DeleteReason records why a file was deleted.
type DeleteReason string

// Delete reasons.
const (
	ReasonCompensation  DeleteReason = "COMPENSATION"   // failed task (SAD Figure 8)
	ReasonCampaign      DeleteReason = "CAMPAIGN"       // deleteObjects by campaignId
	ReasonRetention     DeleteReason = "RETENTION"      // older than the retention period (BR8)
	ReasonCompanyClosed DeleteReason = "COMPANY_CLOSED" // account closed (BR8)
	ReasonAbandoned     DeleteReason = "ABANDONED"      // upload never finished (janitor)
)

// Labels link a file to the campaign-manager resources. The File Service only
// stores them, to be able to delete by task or campaign.
type Labels struct {
	CampaignID string
	TaskID     string
	Run        int // run of the task (CM-D3), >= 1 when TaskID is set
}

// Validate checks the labels against the rule of the kind: required labels are
// present and well formed, the others are absent.
func (l Labels) Validate(k Kind) error {
	r := RuleOf(k)

	switch {
	case r.NeedsCampaign && l.CampaignID == "":
		return Invalid("campaignId is required for kind " + string(k) + ".")
	case !r.NeedsCampaign && l.CampaignID != "":
		return Invalid("campaignId is not allowed for kind " + string(k) + ".")
	case l.CampaignID != "" && !ValidID(l.CampaignID):
		return Invalid("campaignId is malformed.")
	}

	switch {
	case r.NeedsTask && (l.TaskID == "" || l.Run < 1):
		return Invalid("taskId and run (>= 1) are required for kind " + string(k) + ".")
	case !r.NeedsTask && (l.TaskID != "" || l.Run != 0):
		return Invalid("taskId and run are not allowed for kind " + string(k) + ".")
	case l.TaskID != "" && !ValidID(l.TaskID):
		return Invalid("taskId is malformed.")
	}
	return nil
}

// File is the metadata of one stored file. The bytes live in the object storage
// under ObjectKey.
type File struct {
	ID          string
	CompanyID   string
	Kind        Kind
	Status      Status
	ObjectKey   string
	ContentType string
	SizeBytes   int64
	SHA256      string // hex, set once AVAILABLE
	Filename    string // sanitised original name, display only
	Labels      Labels
	UploadedBy  string // userId for public uploads, empty for internal ones
	CreatedAt   time.Time
	AvailableAt *time.Time
	// DeleteReason and DeletedAt are set when the file leaves AVAILABLE.
	DeleteReason DeleteReason
	DeletedAt    *time.Time
}

// Visible reports whether the file can be read or downloaded.
func (f File) Visible() bool { return f.Status == StatusAvailable }

// ObjectKey returns where the bytes of a file are stored (D7):
// companies/{companyId}/{kind}/{fileId}. It never contains a user-provided name.
// Both identifiers must have been validated with ValidID and ValidFileID.
func ObjectKey(companyID string, k Kind, fileID string) string {
	return "companies/" + companyID + "/" + string(k) + "/" + fileID
}

package domain

import (
	"errors"
	"testing"
)

func TestLabelsValidate(t *testing.T) {
	tests := []struct {
		name    string
		kind    Kind
		labels  Labels
		wantErr bool
	}{
		{"brief ok", KindBrief, Labels{CampaignID: "cmp_123"}, false},
		{"brief without campaign", KindBrief, Labels{}, true},
		{"brief with task", KindBrief, Labels{CampaignID: "cmp_123", TaskID: "task_1", Run: 1}, true},
		{"brief with run only", KindBrief, Labels{CampaignID: "cmp_123", Run: 1}, true},
		{"brief with bad campaign", KindBrief, Labels{CampaignID: "../x"}, true},

		{"asset ok", KindAsset, Labels{CampaignID: "cmp_123", TaskID: "task_789_linkedin_post", Run: 2}, false},
		{"asset without task", KindAsset, Labels{CampaignID: "cmp_123", Run: 1}, true},
		{"asset with run 0", KindAsset, Labels{CampaignID: "cmp_123", TaskID: "task_1"}, true},
		{"asset with negative run", KindAsset, Labels{CampaignID: "cmp_123", TaskID: "task_1", Run: -1}, true},
		{"asset with bad task", KindAsset, Labels{CampaignID: "cmp_123", TaskID: "task 1", Run: 1}, true},
		{"asset without campaign", KindAsset, Labels{TaskID: "task_1", Run: 1}, true},

		{"package ok", KindPackage, Labels{CampaignID: "cmp_123", TaskID: "task_pkg", Run: 1}, false},

		{"logo ok", KindLogo, Labels{}, false},
		{"logo with campaign", KindLogo, Labels{CampaignID: "cmp_123"}, true},
		{"logo with task", KindLogo, Labels{TaskID: "task_1", Run: 1}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.labels.Validate(tt.kind)
			if tt.wantErr != (err != nil) {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && !errors.Is(err, ErrInvalid) {
				t.Errorf("Validate() error = %v, want a validation error", err)
			}
		})
	}
}

func TestObjectKey(t *testing.T) {
	got := ObjectKey("a7d4e2b1", KindPackage, "file_mfrggzdfmztwq2lknnwg23tpoa")
	want := "companies/a7d4e2b1/package/file_mfrggzdfmztwq2lknnwg23tpoa"
	if got != want {
		t.Errorf("ObjectKey() = %q, want %q", got, want)
	}
}

func TestVisible(t *testing.T) {
	for _, s := range []Status{StatusPending, StatusAvailable, StatusDeleting, StatusDeleted} {
		if got, want := (File{Status: s}).Visible(), s == StatusAvailable; got != want {
			t.Errorf("Visible() with status %s = %v, want %v", s, got, want)
		}
	}
}

package domain

import (
	"strings"
	"testing"
)

func TestNewFileID(t *testing.T) {
	seen := make(map[string]bool)
	for range 1000 {
		id := NewFileID()
		if !ValidFileID(id) {
			t.Fatalf("NewFileID() = %q, not a valid file ID", id)
		}
		if !ValidID(id) {
			t.Fatalf("NewFileID() = %q, not a safe external ID", id)
		}
		if seen[id] {
			t.Fatalf("NewFileID() returned %q twice", id)
		}
		seen[id] = true
	}
}

func TestValidFileID(t *testing.T) {
	tests := map[string]bool{
		"file_mfrggzdfmztwq2lknnwg23tpoa":   true,
		"file_MFRGGZDFMZTWQ2LKNNWG23TPOA":   false, // upper case
		"file_mfrggzdfmztwq2lknnwg23tpo":    false, // too short
		"file_mfrggzdfmztwq2lknnwg23tpoa1":  false, // 1 is not base32
		"mfrggzdfmztwq2lknnwg23tpoa":        false, // no prefix
		"file_../../companies/x/brief/file": false,
		"":                                  false,
	}
	for id, want := range tests {
		if got := ValidFileID(id); got != want {
			t.Errorf("ValidFileID(%q) = %v, want %v", id, got, want)
		}
	}
}

func TestValidID(t *testing.T) {
	tests := map[string]bool{
		"a7d4e2b1-1c3f-4b5a-8e9d-2f6c0b1a3d45": true,
		"cmp_123":                              true,
		"task_789_linkedin_post":               true,
		strings.Repeat("a", 64):                true,
		strings.Repeat("a", 65):                false,
		"":                                     false,
		"../etc":                               false,
		"a/b":                                  false,
		"a b":                                  false,
		"a\nb":                                 false,
		"é":                                    false,
	}
	for id, want := range tests {
		if got := ValidID(id); got != want {
			t.Errorf("ValidID(%q) = %v, want %v", id, got, want)
		}
	}
}

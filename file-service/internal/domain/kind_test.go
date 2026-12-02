package domain

import (
	"errors"
	"testing"
)

func TestParseKind(t *testing.T) {
	for _, k := range Kinds {
		got, err := ParseKind(string(k))
		if err != nil || got != k {
			t.Errorf("ParseKind(%q) = %q, %v; want %q, nil", k, got, err, k)
		}
	}
	for _, bad := range []string{"", "BRIEF", "assets", "zip"} {
		if _, err := ParseKind(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("ParseKind(%q) error = %v, want a validation error", bad, err)
		}
	}
}

func TestEveryKindHasRuleAndLimit(t *testing.T) {
	limits := DefaultLimits()
	for _, k := range Kinds {
		r := RuleOf(k)
		if len(r.AllowedTypes) == 0 {
			t.Errorf("kind %q accepts no content type", k)
		}
		if limits.For(k) <= 0 {
			t.Errorf("kind %q has no size limit", k)
		}
	}
}

func TestRuleAllows(t *testing.T) {
	tests := []struct {
		kind        Kind
		contentType string
		want        bool
	}{
		{KindBrief, TypePDF, true},
		{KindBrief, TypeDOCX, true},
		{KindBrief, TypeMarkdown, true},
		{KindBrief, TypeZIP, false},
		{KindBrief, TypePNG, false},
		{KindAsset, TypeMarkdown, true},
		{KindAsset, TypeMP4, true},
		{KindAsset, TypePDF, false},
		{KindPackage, TypeZIP, true},
		{KindPackage, TypeMarkdown, false},
		{KindLogo, TypePNG, true},
		{KindLogo, "image/svg+xml", false},
		{KindLogo, "image/gif", false},
	}
	for _, tt := range tests {
		if got := RuleOf(tt.kind).Allows(tt.contentType); got != tt.want {
			t.Errorf("RuleOf(%q).Allows(%q) = %v, want %v", tt.kind, tt.contentType, got, tt.want)
		}
	}
}

func TestOnlyLogosEscapeRetention(t *testing.T) {
	for _, k := range Kinds {
		if got, want := RuleOf(k).Retained, k != KindLogo; got != want {
			t.Errorf("RuleOf(%q).Retained = %v, want %v", k, got, want)
		}
	}
}

func TestDefaultLimits(t *testing.T) {
	l := DefaultLimits()
	if l.For(KindBrief) != 20*MiB {
		t.Errorf("brief limit = %d, want 20 MiB (BR2)", l.For(KindBrief))
	}
}

func TestRuleOfUnknownKindPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("RuleOf(unknown) did not panic")
		}
	}()
	RuleOf("unknown")
}

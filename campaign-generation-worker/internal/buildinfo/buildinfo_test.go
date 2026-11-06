package buildinfo

import (
	"runtime"
	"strings"
	"testing"
)

func TestGetUsesInjectedValues(t *testing.T) {
	t.Cleanup(restore(Version, Commit))
	Version, Commit = "v1.2.3", "abc1234"

	got := Get()

	if got.Service != ServiceName {
		t.Errorf("Service = %q, want %q", got.Service, ServiceName)
	}
	if got.Version != "v1.2.3" {
		t.Errorf("Version = %q, want %q", got.Version, "v1.2.3")
	}
	if got.Commit != "abc1234" {
		t.Errorf("Commit = %q, want %q", got.Commit, "abc1234")
	}
	if got.GoVersion != runtime.Version() {
		t.Errorf("GoVersion = %q, want %q", got.GoVersion, runtime.Version())
	}
}

func TestGetNeverReturnsEmptyCommit(t *testing.T) {
	t.Cleanup(restore(Version, Commit))
	Commit = ""

	if got := Get().Commit; got == "" {
		t.Fatal("Commit is empty, want a VCS revision or \"unknown\"")
	}
}

func TestInfoString(t *testing.T) {
	info := Info{Service: "generation-worker", Version: "v0.1.0", Commit: "abc1234", GoVersion: "go1.27.3"}

	got := info.String()

	for _, want := range []string{"generation-worker", "v0.1.0", "abc1234", "go1.27.3"} {
		if !strings.Contains(got, want) {
			t.Errorf("String() = %q, missing %q", got, want)
		}
	}
}

func restore(version, commit string) func() {
	return func() { Version, Commit = version, commit }
}

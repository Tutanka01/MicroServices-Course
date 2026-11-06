// Package buildinfo exposes the version metadata of the running binary.
//
// Version and Commit are injected at build time with -ldflags, for example:
//
//	go build -ldflags "-X github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/buildinfo.Version=v0.1.0"
//
// When they are not injected (plain `go run` or `go test`), Get falls back to the
// VCS information recorded by the Go toolchain, if any.
package buildinfo

import (
	"fmt"
	"runtime"
	"runtime/debug"
)

// ServiceName is the logical name of this service, used in logs and metrics.
const ServiceName = "generation-worker"

// Injected at build time via -ldflags "-X ...". Keep them as variables.
var (
	Version = "dev"
	Commit  = ""
)

// Info describes the running binary.
type Info struct {
	Service   string
	Version   string
	Commit    string
	GoVersion string
}

// Get returns the build information of the running binary.
func Get() Info {
	info := Info{
		Service:   ServiceName,
		Version:   Version,
		Commit:    Commit,
		GoVersion: runtime.Version(),
	}
	if info.Commit == "" {
		info.Commit = vcsRevision()
	}
	if info.Commit == "" {
		info.Commit = "unknown"
	}
	return info
}

// String renders the info on one line, e.g. "generation-worker dev (commit abc1234, go1.27.3)".
func (i Info) String() string {
	return fmt.Sprintf("%s %s (commit %s, %s)", i.Service, i.Version, i.Commit, i.GoVersion)
}

func vcsRevision() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	var revision string
	var modified bool
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			revision = s.Value
		case "vcs.modified":
			modified = s.Value == "true"
		}
	}
	if len(revision) > 12 {
		revision = revision[:12]
	}
	if revision != "" && modified {
		revision += "-dirty"
	}
	return revision
}

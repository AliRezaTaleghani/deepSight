// Package buildinfo says what is running: version, commit, HVO environment,
// and whether traces and browser telemetry are switched on.
package buildinfo

import (
	"net/url"
	"os"
	"regexp"
	"runtime"
	"runtime/debug"
	"strings"
)

// Overridable with -ldflags "-X github.com/alirezataleghani/deepsight/internal/buildinfo.Version=...".
var (
	Version = "dev"
	Commit  = ""
)

var pseudoVersionCommit = regexp.MustCompile(`-([0-9a-f]{7,40})$`)

// Info is served at /api/build and shown on the dashboard.
type Info struct {
	Version       string `json:"version"`
	Commit        string `json:"commit,omitempty"`
	CommitShort   string `json:"commit_short,omitempty"`
	CommitTime    string `json:"commit_time,omitempty"`
	GoVersion     string `json:"go_version"`
	Module        string `json:"module,omitempty"`
	ModuleVersion string `json:"module_version,omitempty"`
	Dirty         bool   `json:"dirty"`
	Environment   string `json:"environment,omitempty"`
	Tracing       bool   `json:"tracing"`
	RUM           bool   `json:"rum"`
	Store         string `json:"store,omitempty"`
	StartTime     string `json:"start_time,omitempty"`
	Uptime        string `json:"uptime,omitempty"`
	TestEndpoints bool   `json:"test_endpoints"`
	Chaos         bool   `json:"chaos"`
}

// Current reads the build and deploy metadata of this process.
func Current() Info {
	b := Info{Version: Version, Commit: Commit}
	if bi, ok := debug.ReadBuildInfo(); ok && bi != nil {
		b.Module = bi.Main.Path
		b.ModuleVersion = bi.Main.Version
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				if b.Commit == "" {
					b.Commit = s.Value
				}
			case "vcs.time":
				b.CommitTime = s.Value
			case "vcs.modified":
				b.Dirty = s.Value == "true"
			}
		}
	}
	// A build from a module archive has no .git; only a pseudo-version such
	// as v0.0.0-20261128173050-192ed7b74297 remains.
	if b.Commit == "" && b.ModuleVersion != "" {
		if m := pseudoVersionCommit.FindStringSubmatch(b.ModuleVersion); m != nil {
			b.Commit = m[1]
		}
	}
	if v := FirstEnv("DEEPSIGHT_COMMIT", "SOURCE_COMMIT", "GIT_COMMIT", "HVO_COMMIT"); v != "" {
		b.Commit = v
	}
	if v := FirstEnv("DEEPSIGHT_VERSION", "VERSION"); v != "" {
		b.Version = v
	} else if b.Version == "dev" && b.ModuleVersion != "" && b.ModuleVersion != "(devel)" {
		b.Version = b.ModuleVersion
	}
	b.CommitShort = b.Commit
	if len(b.Commit) >= 7 {
		b.CommitShort = b.Commit[:7]
	}
	b.GoVersion = runtime.Version()
	b.Environment = FirstEnv("DEEPSIGHT_ENV", "HVO_ENVIRONMENT", "HVO_ENV")
	if b.Environment == "" {
		b.Environment = resourceAttribute("deployment.environment.name")
	}
	if b.Environment == "" {
		b.Environment = resourceAttribute("deployment.environment")
	}
	b.Tracing = os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != ""
	b.RUM = os.Getenv("HVO_RUM_TOKEN") != "" && os.Getenv("HVO_RUM_COLLECT_URL") != "" &&
		strings.HasPrefix(os.Getenv("HVO_RUM_SCRIPT_URL"), "https://")
	return b
}

// FirstEnv returns the first non-empty variable among keys.
func FirstEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

// resourceAttribute reads one key from OTEL_RESOURCE_ATTRIBUTES ("k=v,k=v",
// values percent-encoded per the OpenTelemetry spec).
func resourceAttribute(key string) string {
	for _, pair := range strings.Split(os.Getenv("OTEL_RESOURCE_ATTRIBUTES"), ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(pair), "=")
		if !ok || k != key {
			continue
		}
		if u, err := url.QueryUnescape(v); err == nil {
			return u
		}
		return v
	}
	return ""
}

// Managed reports whether HVO deployed this process.
func Managed() bool {
	return os.Getenv("HVO_RUM_TOKEN") != "" || os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != ""
}

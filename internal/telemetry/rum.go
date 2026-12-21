package telemetry

import (
	"encoding/json"
	"net/url"
	"os"
	"strings"
)

// RUM is HVO's browser telemetry (page timings, errors, session replay, and
// the trace header on the page's own requests). It is on only when HVO
// injected the app's public key, its relay URL and an https script URL.
type RUM struct {
	Token     string
	CollectTo string
	Script    string
}

// RUMFromEnv reads the HVO_RUM_* variables.
func RUMFromEnv() RUM {
	return RUM{Token: os.Getenv("HVO_RUM_TOKEN"), CollectTo: os.Getenv("HVO_RUM_COLLECT_URL"), Script: os.Getenv("HVO_RUM_SCRIPT_URL")}
}

// On reports whether browser telemetry is configured.
func (r RUM) On() bool {
	return r.Token != "" && r.CollectTo != "" && strings.HasPrefix(r.Script, "https://")
}

// ConfigJS is the script that hands the config to HVO's snippet. It is served
// as a file, so the page needs no inline script. encoding/json escapes <, >
// and &.
func (r RUM) ConfigJS() []byte {
	if !r.On() {
		return []byte("/* HVO browser telemetry is off */\n")
	}
	b, _ := json.Marshal(map[string]string{"token": r.Token, "endpoint": r.CollectTo})
	return append(append([]byte("window.HVO_RUM = "), b...), ";\n"...)
}

// ScriptOrigin and CollectOrigin are added to the page's security policy.
func (r RUM) ScriptOrigin() string  { return origin(r.Script) }
func (r RUM) CollectOrigin() string { return origin(r.CollectTo) }

func origin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

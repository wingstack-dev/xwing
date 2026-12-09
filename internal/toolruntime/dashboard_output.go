package toolruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type serviceEndpoint struct {
	Role  string `json:"role"`
	Scope string `json:"scope"`
	URL   string `json:"url"`
}

type serviceArtifact struct {
	SHA256 string `json:"sha256,omitempty"`
	Path   string `json:"path,omitempty"`
}

type serviceBuild struct {
	Status    string          `json:"status"`
	Running   serviceArtifact `json:"running"`
	Installed serviceArtifact `json:"installed"`
}

type candidateServiceResult struct {
	DashboardStatus
	Kind      string            `json:"kind"`
	Tool      string            `json:"tool"`
	Service   string            `json:"service"`
	Action    string            `json:"action"`
	Outcome   string            `json:"outcome"`
	Ownership string            `json:"ownership"`
	Bind      string            `json:"bind,omitempty"`
	Endpoints []serviceEndpoint `json:"endpoints"`
	Readiness string            `json:"readiness"`
	Build     serviceBuild      `json:"build"`
	ReadOnly  *bool             `json:"read_only,omitempty"`
}

type serviceExit struct {
	code    int
	message string
}

func (e serviceExit) Error() string { return e.message }
func (e serviceExit) ExitCode() int { return e.code }

func artifactHash(path string) string {
	f, err := openServiceArtifact(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	return hashServiceArtifact(f)
}

func hashServiceArtifact(f *os.File) string {
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return ""
	}
	after, err := f.Stat()
	if err != nil || info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

func dashboardResult(s Spec, action, outcome string) candidateServiceResult {
	status := describeDashboard(s)
	r := candidateServiceResult{DashboardStatus: status, Kind: "service", Tool: "sparkwing", Service: "dashboard", Action: action, Outcome: outcome, Ownership: "unknown", Endpoints: []serviceEndpoint{}, Readiness: "unknown", Build: serviceBuild{Status: "unknown", Installed: serviceArtifact{Path: s.Binary, SHA256: artifactHash(s.Binary)}}}
	if status.State == "stopped" {
		r.Readiness = "not_ready"
		return r
	}
	receipt, err := readDashboard(s)
	if err != nil {
		return r
	}
	r.Bind = receipt.Address
	r.ReadOnly = &receipt.ReadOnly
	if status.PID == 0 {
		r.State = "unknown"
		return r
	}
	if alive, err := ownedServiceAlive(receipt.Daemon); err != nil || !alive {
		r.State = "unknown"
		return r
	}
	r.State = "running"
	r.Ownership = "owned"
	r.Endpoints = []serviceEndpoint{{Role: "ui", Scope: "loopback", URL: status.URL}, {Role: "api", Scope: "loopback", URL: status.URL + "/api/v1"}}
	r.Readiness = "not_ready"
	if status.DaemonPID > 0 && dashboardReady(s, receipt) {
		r.Readiness = "ready"
	}
	r.Build.Running.SHA256 = runningArtifactHash(receipt.Daemon)
	if r.Build.Running.SHA256 != "" && r.Build.Installed.SHA256 != "" {
		r.Build.Status = "different"
		if r.Build.Running.SHA256 == r.Build.Installed.SHA256 {
			r.Build.Status = "match"
		}
	}
	return r
}

func renderDashboardResult(s Spec, action, outcome string, stdout, stderr io.Writer, mode string, failure error) error {
	r := dashboardResult(s, action, outcome)
	if failure != nil {
		r.Reason = failure.Error()
	}
	if outcome == "already_running" {
		fmt.Fprintf(stderr, "sparkwing: already running; left unchanged (PID %d, readiness %s, build %s). Use serve restart to replace it.\n", r.PID, r.Readiness, r.Build.Status)
	}
	var err error
	switch mode {
	case "json":
		err = json.NewEncoder(stdout).Encode(r)
	case "plain":
		_, err = fmt.Fprintln(stdout, r.State)
	default:
		var text strings.Builder
		for _, endpoint := range r.Endpoints {
			fmt.Fprintf(&text, "%s: %s\n", endpoint.Role, endpoint.URL)
		}
		fmt.Fprintf(&text, "Dashboard: %s (%s)\n  PID: %d\n  Ownership: %s\n  Readiness: %s\n  Build: %s\n  Log: %s\n", r.State, r.Outcome, r.PID, r.Ownership, r.Readiness, r.Build.Status, r.Log)
		if r.Reason != "" {
			fmt.Fprintln(&text, "  Reason: "+r.Reason)
		}
		_, err = io.WriteString(stdout, text.String())
	}
	if err != nil {
		return err
	}
	if failure != nil {
		return serviceExit{2, failure.Error()}
	}
	if outcome == "already_running" && r.State == "running" {
		return nil
	}
	if r.State == "unknown" {
		return serviceExit{2, "candidate service ownership is unverified"}
	}
	if action == "status" && r.State == "stopped" {
		return serviceExit{1, "candidate dashboard is stopped"}
	}
	if r.State == "running" && r.Readiness != "ready" {
		return serviceExit{2, "candidate dashboard is not ready"}
	}
	return nil
}

func dashboardLogPath(s Spec) string { return filepath.Join(s.RuntimeRoot, "dashboard.log") }

func dashboardLogs(ctx context.Context, s Spec, options dashboardArgs, out io.Writer) error {
	return streamServiceLog(ctx, dashboardLogPath(s), options.limit, options.follow, func(line serviceLogRecord) error {
		if options.output == "json" {
			return json.NewEncoder(out).Encode(struct {
				Kind      string `json:"kind"`
				Tool      string `json:"tool"`
				Service   string `json:"service"`
				Line      string `json:"line"`
				Truncated bool   `json:"truncated,omitempty"`
			}{"log", "sparkwing", "dashboard", line.Line, line.Truncated})
		}
		_, err := fmt.Fprintln(out, line.Line+serviceLogTruncation(line.Truncated))
		return err
	})
}

func serviceLogTruncation(truncated bool) string {
	if truncated {
		return " … [line truncated]"
	}
	return ""
}

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/projectenv"
	"github.com/wingstack-dev/xwing/internal/toolruntime"
)

const (
	installerHintLimit       = 10
	candidateDiscoveryBudget = 8 * 1024
)

type candidateInstaller struct {
	Repository string   `json:"repository"`
	Tool       string   `json:"tool"`
	Runtime    string   `json:"runtime"`
	Install    []string `json:"install,omitempty"`
	Problem    string   `json:"problem,omitempty"`
	Inspect    []string `json:"inspect,omitempty"`
	Run        []string `json:"run,omitempty"`
	Launcher   string   `json:"launcher_after_install,omitempty"`
}

type candidateDiscovery struct {
	Installers      []candidateInstaller `json:"installers"`
	Inspect         []string             `json:"inspect"`
	Warnings        []string             `json:"warnings,omitempty"`
	Omitted         int                  `json:"omitted,omitempty"`
	WarningsOmitted int                  `json:"warnings_omitted,omitempty"`
}

func discoverCandidateInstallers(s env.Session) candidateDiscovery {
	ref := s.ID
	if s.Number > 0 {
		ref = strconv.Itoa(s.Number)
	}
	d := candidateDiscovery{Installers: []candidateInstaller{}, Inspect: []string{"xwing", "tool", "list", "--session", ref}}
	if !d.fits() {
		d.Inspect = nil
		d.warn("Environment identity is too large for automatic commands; inspect its project declarations.")
	}
	repositories := append([]env.RepositoryState{}, s.Repositories...)
	sort.Slice(repositories, func(i, j int) bool { return repositories[i].Path < repositories[j].Path })
	for _, repo := range repositories {
		present, err := projectenv.ManifestPresent(repo.Path)
		if err != nil {
			d.warn(fmt.Sprintf("%s: project declaration is unavailable; inspect details with %s", repo.Name, discoveryCommand(manifestInspectCommand(repo.Path))))
			continue
		}
		if !present {
			continue
		}
		project, err := projectenv.Open(repo.Path, "", "")
		if err != nil {
			d.warn(fmt.Sprintf("%s: invalid %s; inspect details with %s", repo.Name, projectenv.ManifestName, discoveryCommand(manifestInspectCommand(repo.Path))))
			continue
		}
		names := make([]string, 0, len(project.Manifest.Tools))
		for name := range project.Manifest.Tools {
			names = append(names, name)
		}
		sort.Strings(names)
		warnedSize := false
		for _, name := range names {
			if len(d.Installers) >= installerHintLimit {
				d.Omitted++
				continue
			}
			tool := project.Manifest.Tools[name]
			hint := candidateInstaller{Repository: repo.Path, Tool: name, Runtime: tool.Runtime, Install: []string{"xwing", "tool", "install", "--session", ref, "--repo", repo.Path, "--tool", name}}
			if toolruntime.ExecutionSupported(name, tool.Runtime) {
				hint.Run = []string{"xwing", "tool", "run", "--session", ref, "--tool", name, "--"}
				if s.Number > 0 {
					hint.Launcher = fmt.Sprintf("x-%s-%d", name, s.Number)
				}
			} else if tool.Runtime != "build-only" {
				hint.Runtime = "unsupported"
				hint.Install = nil
				hint.Problem = "runtime profile does not support this tool; correct the profile before installing"
				hint.Inspect = manifestInspectCommand(repo.Path)
			}
			proposed := d
			proposed.Installers = append(d.Installers, hint)
			if !proposed.fits() {
				d.Omitted++
				if !warnedSize {
					d.warn("Installer metadata exceeded the automatic output budget; inspect attached project declarations.")
					warnedSize = true
				}
				continue
			}
			d.Installers = proposed.Installers
		}
	}
	return d
}

func manifestInspectCommand(path string) []string {
	return []string{"xwing", "config", "env", "inspect", "--path", path, "--output", "json"}
}

func (d *candidateDiscovery) warn(message string) {
	if len(d.Warnings) < installerHintLimit {
		proposed := *d
		proposed.Warnings = append(d.Warnings, message)
		if proposed.fits() {
			d.Warnings = proposed.Warnings
			return
		}
	}
	d.WarningsOmitted++
}

func (d candidateDiscovery) fits() bool {
	data, err := json.Marshal(d)
	return err == nil && len(data) <= candidateDiscoveryBudget-256
}

func printCandidateDiscovery(w, diagnostics io.Writer, d candidateDiscovery) {
	for _, hint := range d.Installers {
		if hint.Problem != "" {
			fmt.Fprintf(diagnostics, "Candidate warning: %s: %s; inspect with %s\n", hint.Tool, hint.Problem, discoveryCommand(hint.Inspect))
			continue
		}
		fmt.Fprintf(w, "Candidate installer %s (%s): %s\n", hint.Tool, hint.Runtime, discoveryCommand(hint.Install))
		if hint.Launcher != "" {
			fmt.Fprintf(w, "  After install: %s <arguments>\n", hint.Launcher)
		} else if len(hint.Run) > 0 {
			fmt.Fprintf(w, "  After install: %s <arguments>\n", discoveryCommand(hint.Run))
		} else {
			fmt.Fprintln(w, "  Build-only: inspect the artifact; no runtime is configured.")
		}
	}
	if len(d.Installers) > 0 && len(d.Inspect) > 0 {
		fmt.Fprintf(w, "Inspect candidates: %s\n", discoveryCommand(d.Inspect))
	}
	if d.Omitted > 0 {
		fmt.Fprintf(w, "%d more installer declarations; inspect attached repositories' %s files.\n", d.Omitted, projectenv.ManifestName)
	}
	for _, warning := range d.Warnings {
		fmt.Fprintf(diagnostics, "Candidate warning: %s\n", warning)
	}
	if d.WarningsOmitted > 0 {
		fmt.Fprintf(diagnostics, "%d more installer warnings omitted; inspect attached project declarations.\n", d.WarningsOmitted)
	}
}

func discoveryCommand(args []string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		if strings.ContainsAny(arg, " \t\r\n'\"\\$`;&|()<>*?![]{}") {
			quoted[i] = "'" + strings.ReplaceAll(arg, "'", "'\\''") + "'"
		} else {
			quoted[i] = arg
		}
	}
	return strings.Join(quoted, " ")
}

package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/wingstack-dev/xwing/internal/projectenv"
)

const projectEnvHelp = `Project application profiles, independent of Xwing repository-selection profiles.

Usage:
  xwing config env init --path <checkout> --profiles local,prod [--dry-run] [--force]
  xwing config env list [--path <checkout>]
  xwing config env inspect [--path <checkout>] [--profile local]
  xwing config env link [--path <checkout>] [--dry-run]
  xwing config env adopt --file .env-local [--path <checkout>] [--dry-run]
  xwing config env exec [--path <checkout>] [--profile local] -- <command> [args...]
  xwing config env shell [--path <checkout>] [--profile local] -o plain
  xwing config env audit

--path defaults to the current directory. --repo sets the stable central store
name at setup; otherwise the manifest or Git common directory identifies it.
--profile defaults to the first declared application profile. --profiles is for init.
-o, --output pretty|json|plain overrides pretty on TTY and NDJSON when piped.
Shell emits a JSON script artifact unless plain is explicit. Source .env-load
[profile] for Bash/zsh; it always requests plain and restores prior managed values.
Scripts/functions with positional arguments must pass a profile explicitly.
Exec streams records in JSON mode, renders pretty events when piped, and passes
child streams through on a terminal or with explicit plain output.

Track .xwing-env.yaml and .env-load. Central .env-local and profile overrides stay
under ~/.config/<project>, honoring XDG_CONFIG_HOME. Links never copy credentials
between machines. Inspect is read-only and redacts undeclared/secret variables.
Audit is read-only and emits config-perms findings for an external ledger adapter.
Read the project-config docs page for precedence, literal file syntax and migration.
`

func printProjectEnvHelp(out string) error {
	if wantJSON(out) {
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"kind": "help", "text": projectEnvHelp})
	}
	_, err := io.WriteString(os.Stdout, projectEnvHelp)
	return err
}

func projectEnvGroupHelp(args []string) error {
	var out string
	var help bool
	rest, err := extractFlags(args, map[string]*string{"o": &out}, map[string]*bool{"h": &help, "help": &help})
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return fmt.Errorf("unexpected help argument %q", rest[0])
	}
	return printProjectEnvHelp(out)
}

func cmdProjectEnv(args []string) error {
	if len(args) == 0 {
		return printProjectEnvHelp("")
	}
	if args[0] == "help" {
		return projectEnvGroupHelp(args[1:])
	}
	if strings.HasPrefix(args[0], "-") {
		return projectEnvGroupHelp(args)
	}
	verb := args[0]
	args = args[1:]
	switch verb {
	case "init", "list", "inspect", "link", "adopt", "exec", "shell", "audit":
	default:
		return fmt.Errorf("unknown config env command %q; try init|list|inspect|link|adopt|exec|shell|audit", verb)
	}
	var child []string
	for i, a := range args {
		if a == "--" {
			child = args[i+1:]
			args = args[:i]
			break
		}
	}
	var path, repo, profile, profiles, file, out string
	var dry, force, help bool
	rest, err := extractFlags(args, map[string]*string{"path": &path, "repo": &repo, "profile": &profile, "profiles": &profiles, "file": &file, "o": &out}, map[string]*bool{"dry-run": &dry, "force": &force, "help": &help, "h": &help})
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return fmt.Errorf("config env takes flags; unexpected argument %q", rest[0])
	}
	if help {
		return printProjectEnvHelp(out)
	}
	if verb != "exec" && len(child) > 0 {
		return fmt.Errorf("-- command is only valid with config env exec")
	}
	if verb != "init" && (profiles != "" || force) {
		return fmt.Errorf("--profiles and --force are only valid with init")
	}
	if dry && verb != "init" && verb != "link" && verb != "adopt" {
		return fmt.Errorf("--dry-run is only valid with init, link or adopt")
	}
	if file != "" && verb != "adopt" {
		return fmt.Errorf("--file is only valid with adopt")
	}
	mode := outMode(out)
	encoder := json.NewEncoder(os.Stdout)
	emit := func(v any, plain, pretty string) error {
		switch mode {
		case "json":
			return encoder.Encode(v)
		case "plain":
			if plain != "" {
				fmt.Println(plain)
			}
		default:
			if pretty != "" {
				fmt.Println(pretty)
			}
		}
		return nil
	}
	if verb == "audit" {
		if path != "" || repo != "" || profile != "" {
			return fmt.Errorf("audit scans XDG_CONFIG_HOME; no project flags apply")
		}
		report, e := projectenv.AuditConfigPerms()
		if e != nil {
			return e
		}
		if e = emit(map[string]any{"kind": "summary", "source": "config-perms", "root": report.Root, "checked": report.Checked, "issues": len(report.Issues)}, "", fmt.Sprintf("%d files checked, %d permission findings", report.Checked, len(report.Issues))); e != nil {
			return e
		}
		for _, issue := range report.Issues {
			severity := "medium"
			if issue.HoldsValues {
				severity = "critical"
			}
			record := map[string]any{"kind": "finding", "source": "config-perms", "fingerprint": "config-perms:" + issue.Path, "path": issue.Path, "mode": issue.Mode, "holds_values": issue.HoldsValues, "severity": severity, "title": fmt.Sprintf("%s is mode %s, not owner-only", issue.Path, issue.Mode), "detail": "Restore owner-only permissions: chmod 600 " + filepath.Join(report.Root, issue.Path)}
			if e = emit(record, issue.Path, fmt.Sprintf("%s  %s", issue.Mode, issue.Path)); e != nil {
				return e
			}
		}
		return nil
	}
	p, err := projectenv.Open(path, repo, profile)
	if err != nil {
		return err
	}
	if profiles != "" {
		if _, e := os.Stat(filepath.Join(p.Path, projectenv.ManifestName)); e == nil && strings.Join(p.Manifest.Profiles, ",") != strings.Join(projectenv.SplitProfiles(profiles), ",") {
			return fmt.Errorf("edit %s to change existing profiles", projectenv.ManifestName)
		}
		p.Manifest.Profiles = projectenv.SplitProfiles(profiles)
		if err = projectenv.Validate(p.Manifest); err != nil {
			return err
		}
	}
	switch verb {
	case "init", "link":
		var files []projectenv.File
		if verb == "init" {
			files, err = p.Init(dry, force)
		} else {
			files, err = p.Link(dry)
		}
		if err != nil {
			return err
		}
		for _, f := range files {
			if err = emit(f, f.Path, f.Status+"  "+f.Path); err != nil {
				return err
			}
		}
		return nil
	case "adopt":
		f, e := p.Adopt(file, dry)
		if e != nil {
			return e
		}
		return emit(f, f.Path, f.Status+"  "+f.Path)
	case "list":
		for _, name := range projectenv.Profiles(p.Manifest) {
			if err = emit(map[string]any{"kind": "profile", "project": p.Manifest.Project, "profile": name, "base": filepath.Join(p.Dir, ".env-local"), "override": filepath.Join(p.Dir, ".env-"+name+"-overrides")}, name, name); err != nil {
				return err
			}
		}
		return nil
	}
	ambient := projectenv.Environment(os.Environ())
	resolved, err := p.Resolve(ambient)
	if err != nil {
		return err
	}
	switch verb {
	case "inspect":
		host, _ := os.Hostname()
		if err = emit(map[string]any{"kind": "project", "project": p.Manifest.Project, "path": p.Path, "profile": p.Profile, "machine": host, "store": p.Dir, "missing_files": p.MissingFiles()}, p.Path, fmt.Sprintf("%s / %s  %s\nstore: %s", p.Manifest.Project, p.Profile, p.Path, p.Dir)); err != nil {
			return err
		}
		for _, v := range resolved.Variables {
			state := "unset"
			if v.Set {
				state = "set"
			}
			if v.Missing {
				state = "required missing"
			}
			detail := ""
			if v.Value != nil {
				detail = " = " + *v.Value
			}
			if err = emit(v, v.Name, fmt.Sprintf("%s  %s  %s%s", v.Name, state, v.Source, detail)); err != nil {
				return err
			}
		}
		files, e := p.Files()
		if e != nil {
			return e
		}
		for _, f := range files {
			if err = emit(f, f.Path, f.Status+"  "+f.Path); err != nil {
				return err
			}
		}
		names := []string{}
		for name := range p.Manifest.Services {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			s := p.Manifest.Services[name]
			port := ""
			if s.PortEnv != "" {
				port = resolved.Values[s.PortEnv]
			}
			if err = emit(map[string]any{"kind": "service", "name": name, "url": s.URL, "port": port, "audience": s.Audience}, name, fmt.Sprintf("%s  %s  port=%s", name, s.URL, port)); err != nil {
				return err
			}
		}
		return nil
	case "shell":
		script, e := resolved.Shell(ambient)
		if e != nil {
			return e
		}
		if out == "plain" {
			_, err = io.WriteString(os.Stdout, script)
			return err
		}
		if mode != "json" {
			return fmt.Errorf("shell is a source artifact; request --output plain or json")
		}
		return encoder.Encode(map[string]string{"kind": "script", "shell": "bash,zsh", "script": script})
	case "exec":
		if len(child) == 0 {
			return fmt.Errorf("exec requires -- <command> [args...]")
		}
		if err = resolved.Check(); err != nil {
			return err
		}
		return runProjectCommand(p.Path, resolved.Environ(), child, mode)
	}
	return nil
}

var projectCommandContext = context.Background()

func projectExecutable(directory string, environment []string, name string) (string, error) {
	if strings.ContainsRune(name, '/') {
		if !filepath.IsAbs(name) {
			name = filepath.Join(directory, name)
		}
		return name, nil
	}
	search := ""
	for _, item := range environment {
		if strings.HasPrefix(item, "PATH=") {
			search = strings.TrimPrefix(item, "PATH=")
		}
	}
	for _, entry := range filepath.SplitList(search) {
		if !filepath.IsAbs(entry) {
			entry = filepath.Join(directory, entry)
		}
		candidate := filepath.Join(entry, name)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("executable %q not found in resolved PATH", name)
}

func projectExitCode(exit *exec.ExitError) int {
	if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 128 + int(status.Signal())
	}
	return exit.ExitCode()
}

// safety: cancellation owns the whole child group, including inherited output pipes.
func watchProjectCommand(ctx context.Context, cmd *exec.Cmd) func() {
	done, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		select {
		case <-ctx.Done():
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
			time.Sleep(300 * time.Millisecond)
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		case <-done:
		}
	}()
	return func() { close(done); <-stopped }
}

func runProjectCommand(path string, environment, args []string, mode string) error {
	selection := projectSelection{}
	session, managed, err := selection.commandSession(path)
	if err != nil {
		return err
	}
	if managed {
		release, err := projectSessionLease(session)
		if err != nil {
			return err
		}
		defer release()
		if _, _, err := selection.commandSession(path); err != nil {
			return err
		}
	}
	return executeProjectCommand(projectCommandContext, path, environment, args, mode, !managed)
}

type projectCommandExitError int

func (e projectCommandExitError) Error() string {
	return fmt.Sprintf("command exited with status %d", e)
}

func projectCommandInput(cmd *exec.Cmd) (func(), error) {
	cmd.Stdin = os.Stdin
	if !isTerminal(os.Stdin) {
		return func() {}, nil
	}
	// safety: the foreground parent reads the terminal for its background child group.
	input, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdin = input
	go func() { _, _ = io.Copy(writer, os.Stdin); _ = writer.Close() }()
	return func() { _ = input.Close(); _ = writer.Close() }, nil
}

func executeProjectCommand(ctx context.Context, path string, environment, args []string, mode string, replaceForeground bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	executable, err := projectExecutable(path, environment, args[0])
	if err != nil {
		return err
	}
	// safety: replacing the foreground process preserves terminal job control.
	if replaceForeground && (mode == "plain" || mode == "pretty") && isTerminal(os.Stdout) && isTerminal(os.Stdin) {
		if err := os.Chdir(path); err != nil {
			return err
		}
		return syscall.Exec(executable, args, environment)
	}
	cmd := exec.Command(executable, args[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Dir = path
	cmd.Env = environment
	closeInput, err := projectCommandInput(cmd)
	if err != nil {
		return err
	}
	defer closeInput()
	if mode == "plain" || mode == "pretty" && isTerminal(os.Stdout) {
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			return err
		}
		stop := watchProjectCommand(ctx, cmd)
		err := cmd.Wait()
		stop()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return projectCommandExitError(projectExitCode(exit))
		}
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	stop := watchProjectCommand(ctx, cmd)
	var mu sync.Mutex
	var wg sync.WaitGroup
	var streamErr error
	encoder := json.NewEncoder(os.Stdout)
	for channel, r := range map[string]io.Reader{"stdout": stdout, "stderr": stderr} {
		wg.Add(1)
		go func(channel string, r io.Reader) {
			defer wg.Done()
			reader := bufio.NewReader(r)
			var pending []byte
			for {
				chunk, e := reader.ReadSlice('\n')
				chunk = append(pending, chunk...)
				pending = nil
				if errors.Is(e, bufio.ErrBufferFull) {
					end := len(chunk)
					for start := max(0, end-utf8.UTFMax+1); start < end; start++ {
						if utf8.RuneStart(chunk[start]) && !utf8.FullRune(chunk[start:]) {
							pending = append([]byte(nil), chunk[start:]...)
							chunk = chunk[:start]
							break
						}
					}
				}
				line := string(chunk)
				if line != "" {
					mu.Lock()
					var err error
					if mode == "json" {
						record := map[string]string{"kind": "output", "stream": channel, "text": line}
						if !utf8.ValidString(line) {
							delete(record, "text")
							record["encoding"] = "base64"
							record["data"] = base64.StdEncoding.EncodeToString(chunk)
						}
						err = encoder.Encode(record)
					} else {
						_, err = fmt.Fprintf(os.Stdout, "%s  %s\n", channel, strings.TrimSuffix(line, "\n"))
					}
					if err != nil && streamErr == nil {
						streamErr = err
					}
					mu.Unlock()
				}
				if errors.Is(e, bufio.ErrBufferFull) {
					continue
				}
				if e != nil {
					if e != io.EOF {
						mu.Lock()
						streamErr = e
						mu.Unlock()
					}
					return
				}
			}
		}(channel, r)
	}
	wg.Wait()
	err = cmd.Wait()
	stop()
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = projectExitCode(exit)
	} else if err != nil {
		return err
	}
	if streamErr != nil {
		return streamErr
	}
	if mode == "json" {
		err = encoder.Encode(map[string]any{"kind": "exit", "code": code})
	} else {
		_, err = fmt.Fprintf(os.Stdout, "exit  %d\n", code)
	}
	if err != nil {
		return err
	}
	if code != 0 {
		return projectCommandExitError(code)
	}
	return nil
}

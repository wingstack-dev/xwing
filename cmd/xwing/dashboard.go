package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/wingstack-dev/xwing/internal/docs"
	"github.com/wingstack-dev/xwing/internal/env"
)

//go:embed dashboard.html
var dashboardHTML string

type dashboardJob struct {
	ID        string   `json:"id"`
	Action    string   `json:"action"`
	State     string   `json:"state"`
	Output    string   `json:"output"`
	ReturnURL string   `json:"return_url"`
	Warnings  []string `json:"warnings,omitempty"`
}

type dashboardServer struct {
	template      *template.Template
	csrf          string
	nonce         string
	read          func(context.Context, url.Values) (dashboardPage, error)
	run           func(context.Context, []string) (string, error)
	mu            sync.Mutex
	jobs          map[string]dashboardJob
	order         []string
	busy          bool
	closing       bool
	jobDone       chan struct{}
	state         chan struct{}
	previewBinary string
}

type dashboardView struct {
	Data    dashboardPage
	CSRF    string
	Nonce   string
	Job     *dashboardJob
	Working bool
}

func newDashboardHandler() (http.Handler, error) {
	s := &dashboardServer{csrf: dashboardRandom(), nonce: dashboardRandom(), read: dashboardRead, run: dashboardExecute, jobs: make(map[string]dashboardJob), state: make(chan struct{}, 1)}
	t, err := template.New("dashboard").Funcs(template.FuncMap{
		"link":     dashboardLink,
		"contains": dashboardContains,
		"envForm": func(v dashboardView, id string) map[string]string {
			return map[string]string{"CSRF": v.CSRF, "ID": id, "Return": v.Data.CatalogURL}
		},
		"actionTitle": func(action string) string {
			if label, ok := map[string]string{"close": "Archive environment", "stop-apps": "Stop apps", "delete": "Delete permanently", "add-links": "Add links or note", "refresh-links": "Refresh titles and find pull requests", "gc": "Clean up environments", "keep-active": "Keep environment active"}[action]; ok {
				return label
			}
			return strings.ReplaceAll(action, "-", " ")
		},
		"sum": func(a, b int) int { return a + b },
		"catalog": func(base, key, value string) string {
			u, _ := url.Parse(base)
			if u == nil {
				u = &url.URL{}
			}
			return dashboardCatalogURL(u.Query(), key, value)
		},
		"ago":       dashboardAgo,
		"linkTitle": linkTitle,
		"resume":    agentResumeCommand,
		"tickets":   dashboardTicketKeys,
		"unnamed":   func(s env.Session) bool { return s.Name == "" || s.Name == s.ID },
		"until":     dashboardUntil,
		"join":      strings.Join,
		"dueSoon": func(l env.Lifecycle) bool {
			return dashboardDueWithinWindow(l, time.Now())
		},
		"activityAt": func(s env.Session) string {
			latest := env.ManifestActivity(s)
			if latest.IsZero() {
				return ""
			}
			return latest.UTC().Format(time.RFC3339Nano)
		},
		"calendar": func(value string) string {
			at, err := time.Parse(time.RFC3339Nano, value)
			if err != nil {
				return "Not recorded"
			}
			return at.UTC().Format("Jan 2, 2006 · 15:04 MST")
		},
		"exact": func(v any) string {
			if t, ok := v.(time.Time); ok {
				return t.Format(time.RFC3339)
			}
			return fmt.Sprint(v)
		},
		"json":   func(v any) string { b, _ := json.MarshalIndent(v, "", "  "); return string(b) },
		"states": func() []string { return []string{"ready", "attention", "missing", "pending", "archived"} },
		"tabs":   func() []string { return []string{"overview", "repositories", "apps", "tools", "activity"} },
		"stateLabel": func(state string) string {
			if label, ok := map[string]string{dashboardCleanupBlocked: "Cleanup blocked", dashboardDueSoon: "Due soon"}[state]; ok {
				return label
			}
			return strings.ToUpper(state[:1]) + state[1:]
		},
		"title": func(s string) string {
			if s == "" {
				return s
			}
			return strings.ToUpper(s[:1]) + s[1:]
		},
	}).Parse(dashboardHTML)
	if err != nil {
		return nil, err
	}
	s.template = t
	return s, nil
}

func dashboardRandom() string {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func dashboardLink(session, tab string, base ...string) string {
	v := url.Values{}
	if len(base) > 0 {
		if u, err := url.Parse(base[0]); err == nil {
			v = u.Query()
		}
	}
	if session != "" {
		v.Set("session", session)
	}
	if tab != "" {
		v.Set("tab", tab)
	}
	return "/?" + v.Encode()
}

func dashboardAgo(value any) string {
	var t time.Time
	switch v := value.(type) {
	case time.Time:
		t = v
	case string:
		t, _ = time.Parse(time.RFC3339, v)
	}
	if t.IsZero() {
		return "not recorded"
	}
	d := time.Since(t)
	if d < time.Minute {
		return "just now"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

func (s *dashboardServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		http.Error(w, "Use the dashboard's loopback address.", http.StatusForbidden)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// bug: browsers send Origin: null for form posts under no-referrer.
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'nonce-"+s.nonce+"'; script-src 'nonce-"+s.nonce+"'; connect-src 'self'; img-src data:; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	switch {
	case r.URL.Path == "/delete-preview" && r.Method == http.MethodGet:
		s.deletePreview(w, r)
	case r.URL.Path == "/gc-preview" && r.Method == http.MethodGet:
		s.gcPreview(w, r)
	case r.URL.Path == "/docs" && r.Method == http.MethodGet:
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; frame-ancestors 'none'")
		docs.Handler().ServeHTTP(w, r)
	case r.URL.Path == "/" && r.Method == http.MethodGet:
		s.page(w, r)
	case r.URL.Path == "/actions" && r.Method == http.MethodPost:
		s.action(w, r)
	case strings.HasPrefix(r.URL.Path, "/jobs/") && r.Method == http.MethodGet:
		s.mu.Lock()
		job, ok := s.jobs[strings.TrimPrefix(r.URL.Path, "/jobs/")]
		s.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(job)
	default:
		http.NotFound(w, r)
	}
}

func (s *dashboardServer) page(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	view := dashboardView{CSRF: s.csrf, Nonce: s.nonce}
	s.mu.Lock()
	id := r.URL.Query().Get("job")
	if s.busy {
		id = s.order[len(s.order)-1]
		view.Working = true
	}
	if id != "" {
		job, ok := s.jobs[id]
		if ok {
			view.Job = &job
		}
	}
	s.mu.Unlock()
	if !view.Working {
		select {
		case s.state <- struct{}{}:
		case <-ctx.Done():
			http.Error(w, "An action is still running. Reload to view its result.", http.StatusServiceUnavailable)
			return
		}
		data, err := s.read(ctx, r.URL.Query())
		<-s.state
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		view.Data = data
	}
	var body bytes.Buffer
	if err := s.template.Execute(&body, view); err != nil {
		http.Error(w, "Render dashboard: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = body.WriteTo(w)
}

func (s *dashboardServer) action(w http.ResponseWriter, r *http.Request) {
	if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
		http.Error(w, "Cross-origin action refused.", http.StatusForbidden)
		return
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		http.Error(w, "Cross-origin action refused.", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form.", http.StatusBadRequest)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.PostForm.Get("csrf")), []byte(s.csrf)) != 1 {
		http.Error(w, "Reload the page before submitting this action.", http.StatusForbidden)
		return
	}
	task, err := s.task(r.PostForm)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	back, err := dashboardActionReturn(r.PostForm.Get("return"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	returnURL := dashboardLink(r.PostForm.Get("session"), r.PostForm.Get("tab"), back)
	if action := r.PostForm.Get("action"); action == "remove" || action == "archive" || action == "restore" || action == "close" || action == "delete" || action == "stop-apps" || action == "gc" {
		returnURL = back
	}
	job := dashboardJob{ID: dashboardRandom(), Action: r.PostForm.Get("action"), State: "running", ReturnURL: returnURL}
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		http.Error(w, "The dashboard is stopping. Reload after it starts again.", http.StatusServiceUnavailable)
		return
	}
	if s.busy {
		s.mu.Unlock()
		http.Error(w, "Another action is running. Wait for it to finish, then retry.", http.StatusConflict)
		return
	}
	s.busy = true
	s.jobDone = make(chan struct{})
	jobDone := s.jobDone
	for len(s.order) >= 20 {
		delete(s.jobs, s.order[0])
		s.order = s.order[1:]
	}
	s.order = append(s.order, job.ID)
	s.jobs[job.ID] = job
	s.mu.Unlock()
	go func() {
		defer close(jobDone)
		ctx, cancel := context.WithTimeout(projectCommandContext, 30*time.Minute)
		defer cancel()
		var output string
		var err error
		select {
		case s.state <- struct{}{}:
			output, job.Warnings, err = task(ctx)
			<-s.state
		case <-ctx.Done():
			err = ctx.Err()
		}
		job.State = "succeeded"
		job.Output = output
		if err != nil {
			job.State = "failed"
			job.Output += "\n" + err.Error()
		}
		s.mu.Lock()
		s.jobs[job.ID] = job
		s.busy = false
		s.mu.Unlock()
	}()
	u, _ := url.Parse(returnURL)
	q := u.Query()
	q.Set("job", job.ID)
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusSeeOther)
}

func (s *dashboardServer) task(values url.Values) (dashboardTask, error) {
	if task, err := dashboardLinkTask(values); task != nil || err != nil {
		return task, err
	}
	if task, err := dashboardKeepActiveTask(values); task != nil || err != nil {
		return task, err
	}
	args, err := dashboardActionArgs(values)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) (string, []string, error) {
		output, err := s.run(ctx, args)
		return output, nil, err
	}, nil
}

func (s *dashboardServer) gcPreview(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	if !s.holdState(ctx, w) {
		return
	}
	defer func() { <-s.state }()
	preview, err := dashboardPreviewGC(ctx, s.previewBinary)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(preview)
}

// holdState waits for exclusive use of environment state and reports whether
// it was acquired; the caller releases it by receiving from s.state.
func (s *dashboardServer) holdState(ctx context.Context, w http.ResponseWriter) bool {
	select {
	case s.state <- struct{}{}:
		return true
	case <-ctx.Done():
		http.Error(w, "Another action is running. Retry after it finishes.", http.StatusServiceUnavailable)
		return false
	}
}

func (s *dashboardServer) deletePreview(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if !s.holdState(ctx, w) {
		return
	}
	defer func() { <-s.state }()
	id := r.URL.Query().Get("session")
	if id == "" || strings.ContainsAny(id, "/\\\x00") {
		http.Error(w, "Select an environment.", http.StatusBadRequest)
		return
	}
	report, err := dashboardPreviewDelete(ctx, s.previewBinary, strings.TrimPrefix(id, "id:"), r.URL.Query().Get("discard") == "true")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(report)
}

func dashboardActionReturn(value string) (string, error) {
	if value == "" {
		return "/", nil
	}
	u, err := url.Parse(value)
	if err != nil || u.IsAbs() || u.Host != "" || u.Path != "/" || u.Fragment != "" {
		return "", fmt.Errorf("action return must be a dashboard catalog URL")
	}
	allowed := map[string]bool{"q": true, "status": true, "repo": true, "branch": true, "ticket": true, "updated": true, "sort": true, "view": true, "exclude": true, "exclude_state": true, "page": true}
	for key := range u.Query() {
		if !allowed[key] {
			return "", fmt.Errorf("unknown catalog return parameter %q", key)
		}
	}
	return u.String(), nil
}

func (s *dashboardServer) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	s.closing = true
	done := s.jobDone
	s.mu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type dashboardOutput struct {
	buffer    bytes.Buffer
	truncated bool
}

func (b *dashboardOutput) Len() int       { return b.buffer.Len() }
func (b *dashboardOutput) String() string { return b.buffer.String() }

func (b *dashboardOutput) Write(p []byte) (int, error) {
	n := len(p)
	left := (64 << 10) - b.Len()
	if len(p) > left {
		p = p[:left]
		b.truncated = true
	}
	_, _ = b.buffer.Write(p)
	return n, nil
}

func dashboardExecute(ctx context.Context, args []string) (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "linux" {
		executable = "/proc/self/exe"
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	var output dashboardOutput
	cmd.Stdout = &output
	cmd.Stderr = &output
	cmd.Stdin = strings.NewReader("")
	err = cmd.Run()
	if output.truncated {
		_, _ = io.WriteString(&output.buffer, "\nOutput truncated at 64 KiB. Inspect the CLI or retained build logs for more.")
	}
	return output.String(), err
}

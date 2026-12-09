package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/docs"
)

// intentPage is the one page allowed to name a verb the binary does not dispatch.
const intentPage = "roadmap"

// Text between these markers describes intent; text outside describes shipped
// behavior.
const (
	designRegionOpen  = "<!-- design:begin -->"
	designRegionClose = "<!-- design:end -->"
)

// A command name in README.md is as much a promise as one on an embedded page.
var repoDocs = []string{"../../README.md"}

// docCommand runs over code spans and fenced blocks only: that is where a page
// presents something as runnable, and prose like "the xwing home" is a noun.
var docCommand = regexp.MustCompile(`\bxwing ([a-z][a-z-]*)\b`)

func TestReferencePagesNameOnlyDispatchedCommands(t *testing.T) {
	dispatch := dispatchedCommands(t)
	for _, p := range docs.Pages() {
		if p.Slug == intentPage {
			continue
		}
		for _, name := range namedCommands(codeText(p.Body)) {
			if !dispatch[name] {
				t.Errorf("docs page %q names `xwing %s`, which main.go does not dispatch",
					p.Slug, name)
			}
		}
	}
}

func TestRepoDocsNameOnlyDispatchedCommandsOutsideTheirDesignRegions(t *testing.T) {
	dispatch := dispatchedCommands(t)
	for _, path := range repoDocs {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		shipped, err := shippedProse(string(body))
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		named := namedCommands(codeText(shipped))
		if len(named) == 0 {
			t.Fatalf("%s: no invocations outside its design regions, so this check reads nothing", path)
		}
		for _, name := range named {
			if !dispatch[name] {
				t.Errorf("%s invokes `xwing %s` outside a design region, which main.go does not dispatch",
					path, name)
			}
		}
	}
}

func TestSessionDocsNameTheCanonicalCurrentPathAndActiveEnvSurface(t *testing.T) {
	environments, ok := docs.Find("environments")
	if !ok {
		t.Fatal("embedded environments page is missing")
	}
	overview, ok := docs.Find("overview")
	if !ok {
		t.Fatal("embedded overview page is missing")
	}
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}

	for name, body := range map[string]string{
		"embedded environments": environments.Body,
		"embedded overview":     overview.Body,
		"README":                string(readme),
	} {
		if !strings.Contains(body, "~/.xwing/envs/<number>") {
			t.Errorf("%s omits the canonical current session path", name)
		}
	}
	for _, older := range []string{"~/.xwing/envs/<id>", "~/.xwing/sessions/<id>"} {
		if !strings.Contains(environments.Body, older) || !strings.Contains(string(readme), older) {
			t.Errorf("session documentation omits readable older layout %q", older)
		}
	}
	for _, stale := range []string{
		"## Legacy environments (`xwing env`)",
		"The commands below are the compatibility surface retained for existing callers.",
		"Sessions have immutable random IDs under `~/.xwing/sessions/<id>`",
	} {
		if strings.Contains(environments.Body, stale) || strings.Contains(string(readme), stale) {
			t.Errorf("session documentation still contains stale guidance %q", stale)
		}
	}
}

func TestShippedProseDropsDesignRegionsAndRefusesUnbalancedMarkers(t *testing.T) {
	const begin, end = designRegionOpen, designRegionClose
	cases := []struct {
		name    string
		md      string
		want    string
		wantErr bool
	}{
		{"no markers keeps everything", "`xwing env`", "`xwing env`", false},
		{"region is dropped", "a\n" + begin + "\n`xwing up`\n" + end + "\nb", "a\nb", false},
		{"two regions are dropped", begin + "\nx\n" + end + "\nkeep\n" + begin + "\ny\n" + end, "keep", false},
		{"unclosed region is refused", "a\n" + begin + "\n`xwing up`", "", true},
		{"close without open is refused", "a\n" + end + "\nb", "", true},
		{"nested open is refused", begin + "\n" + begin + "\n" + end, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := shippedProse(tc.md)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("got %q, want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPlannedCommandsAreDocumentedAsIntent(t *testing.T) {
	page, ok := docs.Find(intentPage)
	if !ok {
		t.Fatalf("no %q page: planned verbs have nowhere honest to live", intentPage)
	}
	for _, name := range plannedCommands(t) {
		if !strings.Contains(page.Body, "`"+name+"`") {
			t.Errorf("usage lists %q as planned, which the %q page does not mention",
				name, intentPage)
		}
	}
}

// Nothing above can fail while the shipped pages are honest; these cases pin the
// detection itself.
func TestHonestyCheckReadsInvocationsAndIgnoresProse(t *testing.T) {
	cases := []struct {
		name string
		md   string
		want []string
	}{
		{"fenced invocation", "```\nxwing secret set db-password\n```", []string{"secret"}},
		{"inline invocation", "Run `xwing secret list` first.", []string{"secret"}},
		{"prose mention is not an invocation", "the xwing home holds worktrees", nil},
		{"heading mention is not an invocation", "## xwing status", nil},
		{"deduplicated and sorted", "`xwing info` `xwing env` `xwing info`", []string{"env", "info"}},
		{"colon is not an invocation", "`xwing: binary is 1 commit behind`", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := namedCommands(codeText(tc.md))
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// Otherwise a reference page could name `xwing up` and pass.
func TestDispatchExcludesTheDeclaredButUnimplementedVerbs(t *testing.T) {
	dispatch := dispatchedCommands(t)
	for _, name := range plannedCommands(t) {
		if dispatch[name] {
			t.Errorf("%q counts as dispatched, so a reference page could claim it works", name)
		}
	}
	if !dispatch["env"] {
		t.Error("env is implemented but does not count as dispatched")
	}
}

func TestEveryDocPageHasATitleAndBlurb(t *testing.T) {
	pages := docs.Pages()
	if len(pages) == 0 {
		t.Fatal("no docs embedded")
	}
	for _, p := range pages {
		if p.Title == "" {
			t.Errorf("docs page %q has no `# ` heading, so the index shows it unnamed", p.Slug)
		}
		if p.Blurb == "" {
			t.Errorf("docs page %q has no paragraph under its heading to use as a blurb", p.Slug)
		}
	}
}

func namedCommands(s string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range docCommand.FindAllStringSubmatch(s, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	sort.Strings(out)
	return out
}

// shippedProse errors on an unbalanced marker rather than widening the exclusion.
func shippedProse(md string) (string, error) {
	var kept []string
	inDesign := false
	for _, line := range strings.Split(md, "\n") {
		switch strings.TrimSpace(line) {
		case designRegionOpen:
			if inDesign {
				return "", fmt.Errorf("%s opened inside a design region already open", designRegionOpen)
			}
			inDesign = true
			continue
		case designRegionClose:
			if !inDesign {
				return "", fmt.Errorf("%s with no design region open", designRegionClose)
			}
			inDesign = false
			continue
		}
		if !inDesign {
			kept = append(kept, line)
		}
	}
	if inDesign {
		return "", fmt.Errorf("%s is never closed by %s", designRegionOpen, designRegionClose)
	}
	return strings.Join(kept, "\n"), nil
}

func codeText(md string) string {
	var b strings.Builder
	inFence := false
	for _, line := range strings.Split(md, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			b.WriteString(line + "\n")
			continue
		}
		spans := strings.Split(line, "`")
		for i := 1; i < len(spans); i += 2 {
			b.WriteString(spans[i] + "\n")
		}
	}
	return b.String()
}

func dispatchedCommands(t *testing.T) map[string]bool {
	t.Helper()
	return dispatchedIn(t, "main.go")
}

// dispatchFunc names the function that routes a verb for each help surface.
// Walking the function rather than matching a switch tag keeps the check working
// where the dispatch switches on `args[0]` instead of a named variable.
var dispatchFunc = map[string]string{
	"main.go":       "main",
	"app.go":        "cmdApp",
	"env.go":        "cmdEnv",
	"handoff.go":    "cmdHandoff",
	"env_hold.go":   "cmdEnvHold",
	"env_bundle.go": "cmdEnvBundle",
	"tool.go":       "cmdTool",
}

// dispatchAbbreviations are verbs a file routes as a short spelling of a command
// its help does list. Keyed per file so an exception earned by one dispatch does
// not excuse another; each expansion is checked against that same file, so an
// entry cannot excuse a verb by naming something that is not there.
var dispatchAbbreviations = map[string]map[string]string{
	"handoff.go": {"ls": "list"},
	"tool.go":    {"ls": "list"},
}

// helpOnlyVerbs are dispatched verbs no Commands: block lists, because they are
// documented as something other than a command. Each carries the surface that
// documents it instead.
var helpOnlyVerbs = map[string]map[string]string{
	"main.go": {"help": "the -h/--help flag, which usage documents"},
}

// dispatchedIn collects the verbs a file routes. cmdTool routes through two
// switches, so every switch in the function contributes rather than the first
// one winning.
func dispatchedIn(t *testing.T, filename string) map[string]bool {
	t.Helper()
	fnName, ok := dispatchFunc[filename]
	if !ok {
		t.Fatalf("no dispatch function recorded for %s", filename)
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, nil, parser.ParseComments)
	if err != nil {
		t.Fatalf("parse %s: %v", filename, err)
	}
	var fn *ast.FuncDecl
	for _, decl := range file.Decls {
		if d, ok := decl.(*ast.FuncDecl); ok && d.Name.Name == fnName && d.Recv == nil {
			fn = d
			break
		}
	}
	if fn == nil {
		t.Fatalf("%s has no func %s", filename, fnName)
	}
	out := map[string]bool{}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		sw, ok := n.(*ast.SwitchStmt)
		if !ok {
			return true
		}
		for _, stmt := range sw.Body.List {
			cc, ok := stmt.(*ast.CaseClause)
			if !ok {
				continue
			}
			for _, e := range cc.List {
				lit, ok := e.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				v, err := strconv.Unquote(lit.Value)
				if err != nil || strings.HasPrefix(v, "-") {
					continue
				}
				out[v] = true
			}
		}
		return true
	})
	if len(out) == 0 {
		t.Fatalf("no case values found in %s of %s", fnName, filename)
	}
	if filename == "main.go" {
		// safety: the planned verbs share one case clause that only prints a notice, so dispatching
		// a name is not the same as implementing it.
		for _, name := range plannedCommands(t) {
			delete(out, name)
		}
	}
	return out
}

// packageDoc returns the main package comment, which go doc publishes.
func packageDoc(t *testing.T) string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "main.go", nil, parser.ParseComments)
	if err != nil {
		t.Fatalf("parse main.go: %v", err)
	}
	return file.Doc.Text()
}

func plannedCommands(t *testing.T) []string {
	t.Helper()
	var buf bytes.Buffer
	usage(&buf)
	return usageCommands(buf.String(), "Planned (not yet implemented):")
}

// helpSurfaces returns every help text the binary prints, keyed by the surface a
// user reaches it from. The pages are derived from help, so help is what has to
// be true first.
func helpSurfaces() map[string]string {
	var root, env, handoff, tool, docsHelp bytes.Buffer
	usage(&root)
	envUsage(&env)
	handoffUsage(&handoff)
	toolUsage(&tool)
	docsUsage(&docsHelp)
	return map[string]string{
		"xwing app --help":         appHelp,
		"xwing --help":             root.String(),
		"xwing env --help":         env.String(),
		"xwing env handoff --help": handoff.String(),
		"xwing env hold --help":    envHoldHelp,
		"xwing env bundle --help":  envBundleHelp,
		"xwing env publish --help": publishHelp,
		"xwing tool --help":        tool.String(),
		"xwing docs --help":        docsHelp.String(),
	}
}

// readerSurfaces is every place a claim can reach a reader. A pin over a subset
// is how one untrue sentence survives being corrected in a sibling.
func readerSurfaces(t *testing.T) map[string]string {
	t.Helper()
	out := helpSurfaces()
	out["docs index footer"] = docsIndexFooter
	out["completion zsh"] = zshCompletion
	out["completion bash"] = bashCompletion
	for _, p := range docs.Pages() {
		out["docs page "+p.Slug] = p.Body
	}
	body, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	shipped, err := shippedProse(string(body))
	if err != nil {
		t.Fatalf("README.md: %v", err)
	}
	out["README.md"] = shipped
	return out
}

// helpDispatch names the file whose dispatch each help surface documents.
// A surface with no Commands: block of its own is absent.
var helpDispatch = map[string]string{
	"xwing app --help":         "app.go",
	"xwing --help":             "main.go",
	"xwing env --help":         "env.go",
	"xwing env handoff --help": "handoff.go",
	"xwing env hold --help":    "env_hold.go",
	"xwing env bundle --help":  "env_bundle.go",
	"xwing tool --help":        "tool.go",
}

// compareHelpToDispatch reports verbs help lists that nothing routes, and verbs
// the dispatch routes that help never lists. Both tests below call it, so the
// control fails when this comparison breaks.
func compareHelpToDispatch(listed []string, dispatched map[string]bool) (unrouted, undocumented []string) {
	for _, name := range listed {
		if !dispatched[name] {
			unrouted = append(unrouted, name)
		}
	}
	for name := range dispatched {
		if !slices.Contains(listed, name) {
			undocumented = append(undocumented, name)
		}
	}
	sort.Strings(undocumented)
	return unrouted, undocumented
}

func TestHelpListsExactlyTheCommandsItDispatches(t *testing.T) {
	for surface, file := range helpDispatch {
		listed := usageCommands(helpSurfaces()[surface], "Commands:")
		if len(listed) == 0 {
			t.Fatalf("%s has no Commands: block, so this check reads nothing", surface)
		}
		dispatched := dispatchedIn(t, file)
		if file == "main.go" {
			// safety: usage lists the planned verbs under their own heading, so neither side carries them.
			for _, name := range plannedCommands(t) {
				delete(dispatched, name)
				listed = slices.DeleteFunc(listed, func(s string) bool { return s == name })
			}
		}
		for alias, expansion := range dispatchAbbreviations[file] {
			if !dispatched[alias] {
				t.Errorf("%s records %q as an abbreviation, but %s does not dispatch it", file, alias, file)
			}
			if !dispatched[expansion] {
				t.Errorf("%s records %q as short for %q, which %s does not dispatch",
					file, alias, expansion, file)
			}
			if !slices.Contains(listed, expansion) {
				t.Errorf("%s records %q as short for %q, which %s does not list",
					file, alias, expansion, surface)
			}
			delete(dispatched, alias)
		}
		for verb, documentedBy := range helpOnlyVerbs[file] {
			if !dispatched[verb] {
				t.Errorf("%s excuses %q from its Commands: block, but %s does not dispatch it",
					file, verb, file)
			}
			if !strings.Contains(helpSurfaces()[surface], verb) {
				t.Errorf("%s excuses %q as documented by %s, but %s never mentions it",
					file, verb, documentedBy, surface)
			}
			delete(dispatched, verb)
		}
		unrouted, undocumented := compareHelpToDispatch(listed, dispatched)
		for _, name := range unrouted {
			t.Errorf("%s lists %q, which %s does not dispatch", surface, name, file)
		}
		for _, name := range undocumented {
			t.Errorf("%s dispatches %q, which %s never lists, so nobody can discover it",
				file, name, surface)
		}
	}
}

// compareHelpToDispatch cannot fail while help is honest, so pin it directly.
func TestHelpDispatchComparisonBites(t *testing.T) {
	unrouted, undocumented := compareHelpToDispatch(
		[]string{"real", "invented"},
		map[string]bool{"real": true, "unlisted": true},
	)
	if strings.Join(unrouted, ",") != "invented" {
		t.Errorf("unrouted got %v, want [invented]", unrouted)
	}
	if strings.Join(undocumented, ",") != "unlisted" {
		t.Errorf("undocumented got %v, want [unlisted]", undocumented)
	}
}

// lineInvocation matches a line that opens with the tool name. Running text uses
// "xwing" as a noun -- "reinstall xwing from source" -- so only a line starting
// with it offers something to type. Markdown surfaces use codeText; help has no
// code spans for it to read.
var lineInvocation = regexp.MustCompile(`(?m)^[ \t]*xwing ([a-z][a-z-]*)\b`)

// proseCommands reads invocations out of running text, for the surfaces that
// have no markdown: help bodies and the package comment.
func proseCommands(s string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range lineInvocation.FindAllStringSubmatch(s, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	sort.Strings(out)
	return out
}

func TestHelpProseNamesOnlyDispatchedCommands(t *testing.T) {
	dispatch := dispatchedCommands(t)
	planned := map[string]bool{}
	for _, name := range plannedCommands(t) {
		planned[name] = true
	}
	checked := 0
	for surface, text := range helpSurfaces() {
		for _, name := range proseCommands(text) {
			checked++
			if !dispatch[name] && !planned[name] {
				t.Errorf("%s invokes `xwing %s`, which main.go does not dispatch", surface, name)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no help text names an invocation, so this check reads nothing")
	}
}

// The package comment is published documentation: go doc prints it.
func TestPackageDocNamesOnlyDispatchedCommands(t *testing.T) {
	dispatch := dispatchedCommands(t)
	doc := packageDoc(t)
	if doc == "" {
		t.Fatal("main package has no doc comment, so this check reads nothing")
	}
	for _, name := range proseCommands(doc) {
		if !dispatch[name] {
			t.Errorf("the main package comment names `xwing %s`, which main.go does not dispatch", name)
		}
	}
}

// webImplementation holds the --web serve path. The claim under test belongs to
// that command, not to the binary: `xwing env links --open` hands URLs to a browser
// and is meant to.
const webImplementation = "docs.go"

// browserOpeners are the ways a Go program hands a URL to a desktop browser.
var browserOpeners = []string{`exec.Command("open"`, `exec.Command("xdg-open"`, "browser.OpenURL", `"rundll32"`, `"start"`}

func TestNoSurfaceSaysWebOpensABrowser(t *testing.T) {
	body, err := os.ReadFile(webImplementation)
	if err != nil {
		t.Fatal(err)
	}
	for _, opener := range browserOpeners {
		if bytes.Contains(body, []byte(opener)) {
			t.Fatalf("%s calls %s, so --web may now open a browser; re-read this test and the surfaces it guards",
				webImplementation, opener)
		}
	}

	checked := 0
	for name, text := range readerSurfaces(t) {
		for _, window := range claimWindows(text, "--web") {
			checked++
			// safety: serving for reading in a browser is true; opening one, or naming one
			// without serving, is not.
			if !strings.Contains(window, "browser") {
				continue
			}
			opens := strings.Contains(window, "open") || strings.Contains(window, "launch")
			if opens || !strings.Contains(window, "serve") {
				t.Errorf("%s promises --web reaches a browser; it serves on loopback and prints a URL: %q",
					name, window)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no surface mentions --web, so this check reads nothing")
	}
}

// claimWindowBytes bounds how far from a mention a claim about it can sit. A
// sentence split is too narrow -- "serves them on localhost. It opens a browser"
// is one claim across two sentences -- and a whole surface is too wide to quote.
const claimWindowBytes = 220

// claimWindows returns the text around each mention of subject, so a claim is
// judged against its surroundings rather than its sentence. Bounds snap outward
// to line breaks: a cut inside a word can drop the qualifier that makes a
// sentence true, and a cut inside a rune corrupts the quoted failure message.
func claimWindows(text, subject string) []string {
	var out []string
	for offset := 0; ; {
		i := strings.Index(text[offset:], subject)
		if i < 0 {
			return out
		}
		at := offset + i
		lo := 0
		if start := strings.LastIndexByte(text[:max(0, at-claimWindowBytes)], '\n'); start >= 0 {
			lo = start + 1
		}
		hi := len(text)
		if end := strings.IndexByte(text[min(len(text), at+claimWindowBytes):], '\n'); end >= 0 {
			hi = min(len(text), at+claimWindowBytes) + end
		}
		out = append(out, strings.TrimSpace(text[lo:hi]))
		offset = at + len(subject)
	}
}

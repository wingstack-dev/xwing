package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/wingstack-dev/xwing/internal/docs"
	"github.com/wingstack-dev/xwing/internal/ndjson"
)

func docsUsage(w io.Writer) {
	fmt.Fprint(w, `Read xwing's documentation. The pages are compiled into the binary, so they
describe the build you are running.

Usage:
  xwing docs [-o json]         list the pages
  xwing docs <slug> [-o json]  print one page
  xwing docs --web             serve the pages on localhost and print the URL

Flags:
  --web     serve the pages over HTTP on 127.0.0.1 until interrupted. It takes
            neither a page slug nor -o, and refuses both rather than ignoring
            them.
  -o <fmt>  output format: pretty|json|plain (json when piped)
`)
}

// docsIndexFooter closes the page listing. It is a constant so the honesty
// checks read the same bytes a caller sees.
const docsIndexFooter = `Read one with "xwing docs <slug>", or serve them all and print the URL with "xwing docs --web".`

func cmdDocs(args []string) error {
	if helpRequested(args) {
		docsUsage(os.Stdout)
		return nil
	}

	req, err := parseDocsArgs(args)
	if err != nil {
		return err
	}
	switch {
	case req.web:
		return serveDocs()
	case req.slugWritten:
		return printDoc(req.slug, req.out)
	default:
		return listDocs(req.out)
	}
}

// docsRequest is what a `docs` command line asks for. slugWritten keeps `docs ""`
// -- what `docs "$SLUG"` expands to with SLUG unset -- distinct from a bare
// `docs`, so it fails on the missing page instead of listing every one.
type docsRequest struct {
	web         bool
	slug        string
	slugWritten bool
	out         string
}

// parseDocsArgs refuses the combinations --web cannot honor instead of dropping
// them silently. Deciding here rather than inside cmdDocs keeps a refusal
// observable without blocking in serveDocs.
func parseDocsArgs(args []string) (docsRequest, error) {
	var req docsRequest
	rest, err := extractFlags(args,
		map[string]*string{outputFlag: &req.out},
		map[string]*bool{"web": &req.web})
	if err != nil {
		return docsRequest{}, err
	}
	if len(rest) > 1 {
		return docsRequest{}, fmt.Errorf("docs takes at most one page slug, got %d", len(rest))
	}
	if len(rest) == 1 {
		req.slug, req.slugWritten = rest[0], true
	}
	if !req.web {
		return req, nil
	}
	if req.slugWritten {
		return docsRequest{}, fmt.Errorf("--web serves every page; drop the slug %q or drop --web", req.slug)
	}
	// safety: extractFlags leaves out empty only when no -o was written, so this refuses the
	// format the caller asked for without refusing the one audience detection would
	// pick for `xwing docs --web | tee`.
	if req.out != "" {
		return docsRequest{}, fmt.Errorf("--web serves HTML; -o %s applies only without --web",
			writtenValue(args, outputFlag))
	}
	return req, nil
}

// docsIndexEntry omits the body: shipping it made the listing 28890 bytes on one
// line, so a caller paid for every page to learn which one mattered.
type docsIndexEntry struct {
	Slug  string `json:"slug"`
	Title string `json:"title"`
	Blurb string `json:"blurb"`
}

func listDocs(out string) error {
	pages := docs.Pages()
	if wantJSON(out) {
		index := make([]docsIndexEntry, 0, len(pages))
		for _, p := range pages {
			index = append(index, docsIndexEntry{Slug: p.Slug, Title: p.Title, Blurb: p.Blurb})
		}
		return ndjson.Write(os.Stdout, index)
	}
	fmt.Println("xwing docs")
	fmt.Println()
	for _, p := range pages {
		fmt.Printf("  %-16s %s\n", p.Slug, p.Title)
		if p.Blurb != "" {
			fmt.Printf("  %-16s %s\n", "", p.Blurb)
		}
		fmt.Println()
	}
	fmt.Println(docsIndexFooter)
	return nil
}

func printDoc(slug, out string) error {
	p, ok := docs.Find(slug)
	if !ok {
		return fmt.Errorf("no doc page %q - run `xwing docs` for the list", slug)
	}
	if wantJSON(out) {
		return json.NewEncoder(os.Stdout).Encode(p)
	}
	fmt.Print(p.Body)
	return nil
}

// serveDocs binds an ephemeral loopback port and serves until interrupted.
// Loopback-only is the whole guard this surface needs.
func serveDocs() error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	defer func() { _ = ln.Close() }()

	fmt.Printf("xwing docs: http://%s\n", ln.Addr())
	fmt.Println("Ctrl-C to stop.")

	srv := &http.Server{Handler: docs.Handler()}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	select {
	case <-sig:
		return srv.Close()
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

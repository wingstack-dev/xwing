package main

import (
	"strings"
	"testing"
)

func TestZshCompletionCoversSurface(t *testing.T) {
	for _, want := range []string{
		"#compdef xwing",
		"compdef _xwing xwing",
		"env", "tool", "info", "docs", "completion", "update", "version",
		"create", "add", "list", "find", "status", "refresh", "enter", "exec", "policy", "migrate", "gc", "prune", "remove", "evidence", "scratch", "pin", "unpin", "bundle",
		"env:evidence)", "env:scratch)", "env:pin)", "env:unpin)", "env:bundle)", "--project", "--work", "--reason",
		"install", "pin", "resolve", "gc",
		"--repo", "--branch", "--base", "--session", "--force", "--for-agent", "--web", "-o",
		"--pin", "--install", "--rev", "--no-promote", "--env", "--grace", "--apply",
	} {
		if !strings.Contains(zshCompletion, want) {
			t.Errorf("zshCompletion missing %q", want)
		}
	}
}

func TestBashCompletionCoversSurface(t *testing.T) {
	for _, want := range []string{
		"complete -F _xwing_completions xwing",
		"app env switch tool config init info docs version update help",
		"create add list find status refresh enter exec policy migrate gc prune remove",
		"handoff evidence scratch hold pin unpin bundle",
		"env:evidence)", "env:scratch)", "env:pin)", "env:unpin)", "env:bundle)", "--project", "--work", "--reason",
		"install list pin resolve run remove gc",
		"--repo", "--branch", "--base", "--session", "--name", "--ticket", "--freshness", "--published", "--force", "--for-agent", "--web", "-o",
		"--pin", "--install", "--rev", "--no-promote", "--env", "--grace", "--apply",
	} {
		if !strings.Contains(bashCompletion, want) {
			t.Errorf("bashCompletion missing %q", want)
		}
	}
}

func TestExtractFlagsParsesInAnyPosition(t *testing.T) {
	var repo, branch, out string
	var force bool
	rest, err := extractFlags(
		[]string{"target", "--repo", "r", "--branch=b", "--force", "-o", "json"},
		map[string]*string{"repo": &repo, "branch": &branch, "o": &out},
		map[string]*bool{"force": &force},
	)
	if err != nil {
		t.Fatal(err)
	}
	if repo != "r" || branch != "b" || out != "json" || !force {
		t.Fatalf("flags: repo=%q branch=%q out=%q force=%v", repo, branch, out, force)
	}
	if len(rest) != 1 || rest[0] != "target" {
		t.Fatalf("rest = %v, want [target]", rest)
	}
}

package main

import "testing"

func TestGitHubSlugNormalizesSupportedOrigins(t *testing.T) {
	for input, want := range map[string]string{
		"git@github.com:acme/widgets.git":       "acme/widgets",
		"https://github.com/acme/widgets.git":   "acme/widgets",
		"ssh://git@github.com/acme/widgets.git": "acme/widgets",
		"https://gitlab.com/acme/widgets.git":   "",
	} {
		if got := githubSlug(input); got != want {
			t.Errorf("githubSlug(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestAdoptRequiresExplicitTarget(t *testing.T) {
	if err := cmdAdopt(nil); err == nil {
		t.Fatal("cmdAdopt accepted no branch or pull request")
	}
	if err := cmdAdopt([]string{"feature", "--pr", "12"}); err == nil {
		t.Fatal("cmdAdopt accepted both branch and pull request")
	}
}

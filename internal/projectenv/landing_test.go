package projectenv

import "testing"

func TestLandingPolicyRequiresDeclaredVerification(t *testing.T) {
	m := Manifest{Project: "app", Profiles: []string{"local"}, Commands: map[string]Command{"check": {Argv: []string{"go", "test", "./..."}}}}
	for _, policy := range []*LandingPolicy{
		{Verify: "check"},
		{Branch: "main"},
		{Branch: "main", Verify: "missing"},
		{Branch: "--main", Verify: "check"},
	} {
		m.Landing = policy
		if err := Validate(m); err == nil {
			t.Fatalf("accepted invalid policy %+v", policy)
		}
	}
	m.Landing = &LandingPolicy{Branch: "main", Verify: "check"}
	if err := Validate(m); err != nil {
		t.Fatal(err)
	}
}

func TestPullRequestPolicyValidation(t *testing.T) {
	for _, tc := range []struct {
		template string
		sections []string
		valid    bool
	}{
		{".github/PULL_REQUEST_TEMPLATE.md", []string{"Summary", "Validation"}, true},
		{"", nil, true},
		{"../outside.md", nil, false},
		{"/outside.md", nil, false},
		{"", []string{" "}, false},
		{"", []string{"Summary\nOther"}, false},
	} {
		m := Manifest{Project: "app", Commands: map[string]Command{"verify": {Argv: []string{"true"}}}, Landing: &LandingPolicy{Branch: "main", Verify: "verify", Delivery: "pull-request", Template: tc.template, RequiredSections: tc.sections}}
		if err := Validate(m); (err == nil) != tc.valid {
			t.Errorf("policy %+v: %v", m.Landing, err)
		}
	}
}

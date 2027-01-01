package tests

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/pedromvgomes/gt/v6/internal/repospec"
)

func TestParseAppliesDefaults(t *testing.T) {
	spec, err := repospec.Parse([]byte("dependabot:\n  - ecosystem: gomod\n    directory: /\n"), "t.yaml")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if spec.DependabotAutoMerge.Enabled || spec.DependabotAutoMerge.MaxBump != repospec.BumpMinor {
		t.Errorf("auto-merge defaults = %+v", spec.DependabotAutoMerge)
	}
	if !spec.Settings.Merge.Squash || spec.Settings.Merge.MergeCommit {
		t.Errorf("merge defaults should be squash-only, got %+v", spec.Settings.Merge)
	}
	if spec.Settings.BranchProtection.Branch != "main" {
		t.Errorf("branch = %q, want main", spec.Settings.BranchProtection.Branch)
	}
}

func TestParseAcceptsGradle(t *testing.T) {
	if _, err := repospec.Parse([]byte("dependabot:\n  - ecosystem: gradle\n    directory: /\n"), "t.yaml"); err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
}

// A Decoder, unlike yaml.Unmarshal, reports an empty document as io.EOF
// rather than decoding zero fields — Parse must absorb that itself or a
// repository with an empty or comments-only .gt-repo.yaml starts failing
// gt repo check/sync instead of resolving to the default spec.
func TestParseResolvesAnEmptyManifestToDefaults(t *testing.T) {
	for name, data := range map[string]string{
		"empty":         "",
		"comments only": "# nothing here yet\n",
	} {
		t.Run(name, func(t *testing.T) {
			spec, err := repospec.Parse([]byte(data), "t.yaml")
			if err != nil {
				t.Fatalf("Parse() error = %v", err)
			}
			if spec.Settings.BranchProtection.Branch != "main" {
				t.Errorf("branch = %q, want the default spec", spec.Settings.BranchProtection.Branch)
			}
		})
	}
}

func TestValidateRejectsBadSpecs(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*repospec.Spec)
		wantSub string
	}{
		{
			name: "unknown ecosystem",
			mutate: func(s *repospec.Spec) {
				s.Dependabot = []repospec.DependabotEntry{{Ecosystem: "maven", Directory: "/"}}
			},
			wantSub: "unknown ecosystem",
		},
		{
			name:    "missing directory",
			mutate:  func(s *repospec.Spec) { s.Dependabot = []repospec.DependabotEntry{{Ecosystem: "gomod"}} },
			wantSub: "directory is required",
		},
		{
			name: "relative directory",
			mutate: func(s *repospec.Spec) {
				s.Dependabot = []repospec.DependabotEntry{{Ecosystem: "gomod", Directory: "web"}}
			},
			wantSub: `must start with "/"`,
		},
		{
			name: "duplicate ecosystem/directory",
			mutate: func(s *repospec.Spec) {
				s.Dependabot = []repospec.DependabotEntry{
					{Ecosystem: "gomod", Directory: "/"},
					{Ecosystem: "gomod", Directory: "/"},
				}
			},
			wantSub: "duplicate entry",
		},
		{
			name: "group without a name",
			mutate: func(s *repospec.Spec) {
				s.Dependabot = []repospec.DependabotEntry{{
					Ecosystem: "gomod", Directory: "/",
					Groups: []repospec.DependabotGroup{{Patterns: []string{"x*"}}},
				}}
			},
			wantSub: "name is required",
		},
		{
			// A patternless group is not inert: Dependabot matches every
			// dependency in the ecosystem into it, collapsing all updates into
			// a single PR. Failing loudly beats doing that on a typo.
			name: "group without patterns",
			mutate: func(s *repospec.Spec) {
				s.Dependabot = []repospec.DependabotEntry{{
					Ecosystem: "gomod", Directory: "/",
					Groups: []repospec.DependabotGroup{{Name: "everything"}},
				}}
			},
			wantSub: "at least one pattern is required",
		},
		{
			name: "duplicate group name",
			mutate: func(s *repospec.Spec) {
				s.Dependabot = []repospec.DependabotEntry{{
					Ecosystem: "gomod", Directory: "/",
					Groups: []repospec.DependabotGroup{
						{Name: "dup", Patterns: []string{"a*"}},
						{Name: "dup", Patterns: []string{"b*"}},
					},
				}}
			},
			wantSub: "duplicate group name",
		},
		{
			name: "invalid applies_to",
			mutate: func(s *repospec.Spec) {
				s.Dependabot = []repospec.DependabotEntry{{
					Ecosystem: "gomod", Directory: "/",
					Groups: []repospec.DependabotGroup{{
						Name: "g", Patterns: []string{"a*"}, AppliesTo: "everything",
					}},
				}}
			},
			wantSub: "applies_to",
		},
		{
			// A rule with neither field matches nothing, which Dependabot reads
			// as "update nothing" — the opposite of what anyone typing an allow
			// rule means.
			name: "empty allow rule",
			mutate: func(s *repospec.Spec) {
				s.Dependabot = []repospec.DependabotEntry{{
					Ecosystem: "gomod", Directory: "/",
					Allow: []repospec.DependabotAllow{{}},
				}}
			},
			wantSub: "dependency_name, dependency_type, or both",
		},
		{
			name: "invalid dependency_type",
			mutate: func(s *repospec.Spec) {
				s.Dependabot = []repospec.DependabotEntry{{
					Ecosystem: "gomod", Directory: "/",
					Allow: []repospec.DependabotAllow{{DependencyName: "x", DependencyType: "sideways"}},
				}}
			},
			wantSub: "dependency_type",
		},
		{
			name:    "invalid conventional-commit scope",
			mutate:  func(s *repospec.Spec) { s.ConventionalCommits.Scope = "title" },
			wantSub: "conventional_commits.scope",
		},
		{
			name:    "invalid max_bump",
			mutate:  func(s *repospec.Spec) { s.DependabotAutoMerge.MaxBump = "patchy" },
			wantSub: "max_bump",
		},
		{
			name:    "malformed cron",
			mutate:  func(s *repospec.Spec) { s.DependabotAutoMerge.Schedule = "0 1 * *" },
			wantSub: "expected 5 space-separated fields",
		},
		{
			name:    "no merge method",
			mutate:  func(s *repospec.Spec) { s.Settings.Merge = repospec.MergeSettings{} },
			wantSub: "at least one merge method",
		},
		{
			name: "merge_commit as the only merge method",
			mutate: func(s *repospec.Spec) {
				s.Settings.Merge.Squash = false
				s.Settings.Merge.Rebase = false
				s.Settings.Merge.MergeCommit = true
			},
			wantSub: "linear history",
		},
		{
			name:    "unknown file key",
			mutate:  func(s *repospec.Spec) { s.Files = []string{"makefile"} },
			wantSub: "unknown file",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			spec := repospec.Default()
			spec.DependabotAutoMerge.Enabled = true
			spec.GTBotApp = &repospec.GTBotApp{}
			tc.mutate(&spec)
			err := repospec.Validate(spec)
			if err == nil {
				t.Fatalf("Validate() = nil, want error containing %q", tc.wantSub)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("Validate() = %v, want error containing %q", err, tc.wantSub)
			}
		})
	}
}

func TestValidateAcceptsLinearHistoryCompatibleMergeMethods(t *testing.T) {
	tests := map[string]repospec.MergeSettings{
		"squash and merge_commit": {Squash: true, MergeCommit: true},
		"rebase only":             {Rebase: true},
		"rebase and merge_commit": {Rebase: true, MergeCommit: true},
	}
	for name, m := range tests {
		t.Run(name, func(t *testing.T) {
			spec := repospec.Default()
			m.SquashTitle = spec.Settings.Merge.SquashTitle
			m.SquashMessage = spec.Settings.Merge.SquashMessage
			spec.Settings.Merge = m
			if err := repospec.Validate(spec); err != nil {
				t.Errorf("Validate() = %v, want nil", err)
			}
		})
	}
}

func TestConventionalCommitScopeHelpers(t *testing.T) {
	tests := []struct {
		scope       string
		enabled     bool
		wantTitle   bool
		wantCommits bool
		description string
	}{
		{repospec.ScopePRTitle, true, true, false, "pr_title lints the title only"},
		{repospec.ScopeCommits, true, false, true, "commits lints subjects only"},
		{repospec.ScopeBoth, true, true, true, "both lints title and subjects"},
		{repospec.ScopeBoth, false, false, false, "disabled lints nothing"},
	}
	for _, tc := range tests {
		t.Run(tc.description, func(t *testing.T) {
			c := repospec.ConventionalCommits{Enabled: tc.enabled, Scope: tc.scope}
			if got := c.EnforcesPRTitle(); got != tc.wantTitle {
				t.Errorf("EnforcesPRTitle() = %v, want %v", got, tc.wantTitle)
			}
			if got := c.EnforcesCommits(); got != tc.wantCommits {
				t.Errorf("EnforcesCommits() = %v, want %v", got, tc.wantCommits)
			}
		})
	}
}

// `bulwark:` is not a field any struct claims, and strict decoding refuses it
// by name rather than dropping the line — an opt-out written under the retired
// name is not an opt-out, and its author is entitled to hear that.
func TestABulwarkKeyIsRejectedByName(t *testing.T) {
	_, err := repospec.Parse([]byte("bulwark:\n  enabled: false\n"), "t.yaml")
	if err == nil {
		t.Fatal("Parse() error = nil, want an error — an unrecognized key is not silently dropped")
	}
	if !strings.Contains(err.Error(), "bulwark") {
		t.Errorf("error = %q, want it to name the bulwark field", err)
	}
}

// base_freshness and require_up_to_date are retired, and a manifest still
// carrying either — any value, either spelling, or both — keeps parsing.
// Strict decoding would otherwise turn every such manifest into a hard
// check/sync failure across the fleet. The resolved spec carries neither, so
// nothing downstream can read one as an opt-out.
func TestRetiredFreshnessKeysStillParse(t *testing.T) {
	for _, manifest := range []string{
		"settings:\n  branch_protection:\n    base_freshness: auto\n",
		"settings:\n  branch_protection:\n    base_freshness: queue\n",
		"settings:\n  branch_protection:\n    base_freshness: strict\n",
		"settings:\n  branch_protection:\n    base_freshness: none\n",
		"settings:\n  branch_protection:\n    require_up_to_date: true\n",
		"settings:\n  branch_protection:\n    require_up_to_date: false\n",
		"settings:\n  branch_protection:\n    require_up_to_date: true\n    base_freshness: none\n",
	} {
		spec, err := repospec.Parse([]byte(manifest), "t.yaml")
		if err != nil {
			t.Fatalf("Parse(%q) error = %v", manifest, err)
		}
		bp := spec.Settings.BranchProtection
		if bp.BaseFreshness != "" || bp.RequireUpToDate != nil {
			t.Errorf("Parse(%q) kept a retired key: base_freshness = %q, require_up_to_date = %v",
				manifest, bp.BaseFreshness, bp.RequireUpToDate)
		}
	}
}

// The resolved spec `gt repo config --json` prints has no freshness setting
// to report: there is nothing a repository can choose.
func TestResolvedSpecCarriesNoFreshnessSetting(t *testing.T) {
	spec, err := repospec.Parse([]byte("settings:\n  branch_protection:\n    base_freshness: none\n"), "t.yaml")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	out, err := json.Marshal(spec)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	for _, key := range []string{"base_freshness", "require_up_to_date"} {
		if strings.Contains(string(out), key) {
			t.Errorf("resolved spec carries %q:\n%s", key, out)
		}
	}
}

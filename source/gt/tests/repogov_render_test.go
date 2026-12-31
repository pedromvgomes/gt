package tests

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/pedromvgomes/gt/v5/internal/repogov"
	"github.com/pedromvgomes/gt/v5/internal/repospec"
	"gopkg.in/yaml.v3"
)

func testInput(spec repospec.Spec) repogov.Input {
	return repogov.Input{Spec: spec, RepoOwner: "pedromvgomes", RepoName: "demo", GTVersion: "v0.6.0"}
}

func renderMap(t *testing.T, in repogov.Input) map[string][]byte {
	t.Helper()
	files, err := repogov.Render(in)
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	out := map[string][]byte{}
	for _, f := range files {
		out[f.Path] = f.Content
	}
	return out
}

// Every rendered file must be valid YAML. A template that emits subtly broken
// YAML would be accepted by gt and then silently ignored by GitHub.
func TestRenderProducesValidYAML(t *testing.T) {
	spec := repospec.Default()
	spec.Dependabot = []repospec.DependabotEntry{
		{Ecosystem: "cargo", Directory: "/source/daemon"},
		{Ecosystem: "npm", Directory: "/source", Note: "Workspace root: single lockfile.\nSecond line."},
		{Ecosystem: "github-actions", Directory: "/"},
	}
	spec.Files = repospec.FileKeys

	for path, content := range renderMap(t, testInput(spec)) {
		if !strings.HasSuffix(path, ".yml") && !strings.HasSuffix(path, ".yaml") {
			continue
		}
		var v any
		if err := yaml.Unmarshal(content, &v); err != nil {
			t.Errorf("%s is not valid YAML: %v\n%s", path, err, content)
		}
	}
}

func TestRenderDependabotPolicy(t *testing.T) {
	spec := repospec.Default()
	spec.Dependabot = []repospec.DependabotEntry{
		{Ecosystem: "gomod", Directory: "/"},
		{Ecosystem: "github-actions", Directory: "/"},
		{Ecosystem: "gradle", Directory: "/"},
	}
	got := renderMap(t, testInput(spec))[".github/dependabot.yml"]

	var parsed struct {
		Version int `yaml:"version"`
		Updates []struct {
			Ecosystem string `yaml:"package-ecosystem"`
			Directory string `yaml:"directory"`
			Schedule  struct {
				Interval string `yaml:"interval"`
			} `yaml:"schedule"`
			CommitMessage struct {
				Prefix  string `yaml:"prefix"`
				Include string `yaml:"include"`
			} `yaml:"commit-message"`
			Cooldown struct {
				DefaultDays int `yaml:"default-days"`
			} `yaml:"cooldown"`
			PRLimit int `yaml:"open-pull-requests-limit"`
		} `yaml:"updates"`
	}
	if err := yaml.Unmarshal(got, &parsed); err != nil {
		t.Fatalf("unmarshal rendered dependabot.yml: %v", err)
	}
	if parsed.Version != 2 {
		t.Errorf("version = %d, want 2", parsed.Version)
	}
	if len(parsed.Updates) != 3 {
		t.Fatalf("updates = %d, want 3", len(parsed.Updates))
	}
	prefixes := map[string]string{}
	for _, u := range parsed.Updates {
		prefixes[u.Ecosystem] = u.CommitMessage.Prefix
	}
	if prefixes["gradle"] != "build" {
		t.Errorf("gradle commit-message.prefix = %q, want build", prefixes["gradle"])
	}

	accepted := map[string]bool{}
	for _, ty := range repospec.Default().ConventionalCommits.Types {
		accepted[ty] = true
	}

	for _, u := range parsed.Updates {
		if u.Cooldown.DefaultDays != repogov.CooldownDays {
			t.Errorf("%s cooldown = %d, want %d", u.Ecosystem, u.Cooldown.DefaultDays, repogov.CooldownDays)
		}
		if u.Schedule.Interval != "weekly" {
			t.Errorf("%s interval = %q, want weekly", u.Ecosystem, u.Schedule.Interval)
		}
		if u.PRLimit != repogov.DependabotPRLimit {
			t.Errorf("%s open-pull-requests-limit = %d, want %d", u.Ecosystem, u.PRLimit, repogov.DependabotPRLimit)
		}
		// `include: scope` is what turns the bare type into `build(deps):`.
		if u.CommitMessage.Include != "scope" {
			t.Errorf("%s commit-message.include = %q, want scope", u.Ecosystem, u.CommitMessage.Include)
		}
		// The real coupling: Dependabot's prefix becomes the PR title, which
		// the gate then checks against conventional_commits.types. A prefix
		// missing from that list would fail every dependency PR.
		if !accepted[u.CommitMessage.Prefix] {
			t.Errorf("%s prefix %q is not in conventional_commits.types %v — every dependency PR would fail the title check",
				u.Ecosystem, u.CommitMessage.Prefix, repospec.Default().ConventionalCommits.Types)
		}
	}
}

// A note exists to carry per-repo rationale into the generated file. If it were
// dropped, generating the file would destroy the reasoning behind it.
func TestRenderPreservesNotesAsComments(t *testing.T) {
	spec := repospec.Default()
	spec.Dependabot = []repospec.DependabotEntry{{
		Ecosystem: "npm",
		Directory: "/source",
		Note:      "Workspace ROOT, single yarn.lock.\nPer-workspace entries break --immutable.",
	}}
	got := string(renderMap(t, testInput(spec))[".github/dependabot.yml"])

	for _, want := range []string{
		"# Workspace ROOT, single yarn.lock.",
		"# Per-workspace entries break --immutable.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("rendered dependabot.yml missing %q:\n%s", want, got)
		}
	}
}

// Grouping exists because some dependencies break the default branch unless
// they move together — wardnet's codeql-action pair is the canonical case, and
// three separate red-main incidents there are the evidence. Rendering must
// carry the group through, or migrating a repo onto gt silently removes the
// protection its config was written to provide.
func TestRenderDependabotGroups(t *testing.T) {
	spec := repospec.Default()
	spec.Dependabot = []repospec.DependabotEntry{{
		Ecosystem: "github-actions",
		Directory: "/",
		Groups: []repospec.DependabotGroup{{
			Name:      "codeql-action",
			Patterns:  []string{"github/codeql-action*"},
			Note:      "init and analyze must move in lockstep.",
			AppliesTo: repospec.AppliesToVersion,
		}},
	}}
	got := renderMap(t, testInput(spec))[".github/dependabot.yml"]

	var parsed struct {
		Updates []struct {
			Groups map[string]struct {
				Patterns  []string `yaml:"patterns"`
				AppliesTo string   `yaml:"applies-to"`
			} `yaml:"groups"`
		} `yaml:"updates"`
	}
	if err := yaml.Unmarshal(got, &parsed); err != nil {
		t.Fatalf("unmarshal rendered dependabot.yml: %v\n%s", err, got)
	}
	if len(parsed.Updates) != 1 {
		t.Fatalf("updates = %d, want 1", len(parsed.Updates))
	}
	g, ok := parsed.Updates[0].Groups["codeql-action"]
	if !ok {
		t.Fatalf("group codeql-action missing:\n%s", got)
	}
	if len(g.Patterns) != 1 || g.Patterns[0] != "github/codeql-action*" {
		t.Errorf("patterns = %v, want [github/codeql-action*]", g.Patterns)
	}
	if !strings.Contains(string(got), "# init and analyze must move in lockstep.") {
		t.Errorf("group note not carried into the rendered file:\n%s", got)
	}
	// Dropping applies-to would silently fold security advisories on a grouped
	// dependency into the routine batch instead of raising them immediately.
	if g.AppliesTo != repospec.AppliesToVersion {
		t.Errorf("applies-to = %q, want %q", g.AppliesTo, repospec.AppliesToVersion)
	}
}

// applies-to is optional, and an empty one must render nothing rather than an
// empty key Dependabot would reject.
func TestRenderOmitsAppliesToWhenUnset(t *testing.T) {
	spec := repospec.Default()
	spec.Dependabot = []repospec.DependabotEntry{{
		Ecosystem: "gomod", Directory: "/",
		Groups: []repospec.DependabotGroup{{Name: "g", Patterns: []string{"a*"}}},
	}}
	if got := string(renderMap(t, testInput(spec))[".github/dependabot.yml"]); strings.Contains(got, "applies-to") {
		t.Errorf("rendered an applies-to key that was never set:\n%s", got)
	}
}

// An entry that declares no groups must not emit a bare `groups:` key, which
// Dependabot rejects outright.
func TestRenderOmitsGroupsWhenUnset(t *testing.T) {
	spec := repospec.Default()
	spec.Dependabot = []repospec.DependabotEntry{{Ecosystem: "gomod", Directory: "/"}}
	if got := string(renderMap(t, testInput(spec))[".github/dependabot.yml"]); strings.Contains(got, "groups:") {
		t.Errorf("rendered an empty groups key:\n%s", got)
	}
}

// The moving major tag is what lets gate logic change without editing a single
// repo, so it must track gt's major rather than being pinned to a literal.
func TestMajorTag(t *testing.T) {
	tests := map[string]string{
		"v0.6.0":       "v0",
		"0.6.0":        "v0",
		"v1.2.3":       "v1",
		"v12.0.0":      "v12",
		"v2.0.0-rc.1":  "v2",
		"dev":          "v0",
		"":             "v0",
		"not-a-semver": "v0",
	}
	for in, want := range tests {
		if got := repogov.MajorTag(in); got != want {
			t.Errorf("MajorTag(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRenderCallersPinMovingMajorTag(t *testing.T) {
	spec := repospec.Default()
	files := renderMap(t, testInput(spec))
	for _, path := range []string{
		".github/workflows/gt-sync.yml",
		// The orchestrator is not a thin caller, but the fixed jobs inside it
		// still reference gt by the moving tag.
		".github/workflows/ci-orchestration.yml",
	} {
		content, ok := files[path]
		if !ok {
			t.Fatalf("%s was not rendered", path)
		}
		if !strings.Contains(string(content), repogov.Upstream+"/.github/workflows/") {
			t.Errorf("%s does not call gt's reusable workflow:\n%s", path, content)
		}
		if !strings.Contains(string(content), "@v0") {
			t.Errorf("%s does not pin the moving major tag:\n%s", path, content)
		}
	}
}

// The check name is the one string branch protection is configured with. If it
// ever changes, every governed repo silently stops being protected.
//
// The aggregator is a plain job in a repo-owned workflow, so its check name is
// simply the job name — no "<caller> / " prefix.
// Rendered files must not vary with the gt version that produced them, beyond
// the pinned major in a `uses:` line. Input.GTVersion's own doc comment says
// so — stamping a version into file contents makes every gt release drift
// every workflow in every repo, and CI cannot repair workflow files, so each
// release would turn the gate red everywhere until someone ran sync locally.
//
// Nothing enforced it, and gt-sync.yml interpolated the major tag into a
// comment. Self-onboarding caught it the hard way: CI builds gt unstamped, so
// it rendered "v0" where the committed file said "v1", and gt's own governance
// job failed on a one-word difference inside a comment.
func TestRenderedContentDoesNotVaryWithGTVersion(t *testing.T) {
	spec := repospec.Default()
	spec.Dependabot = []repospec.DependabotEntry{{Ecosystem: "gomod", Directory: "/"}}
	spec.Files = repospec.FileKeys

	render := func(version string) map[string]string {
		in := repogov.Input{Spec: spec, RepoOwner: "acme", RepoName: "widgets", GTVersion: version}
		files, err := repogov.Render(in)
		if err != nil {
			t.Fatalf("Render(%s) error = %v", version, err)
		}
		out := map[string]string{}
		for _, f := range files {
			out[f.Path] = string(f.Content)
		}
		return out
	}

	// Same major, different patch: identical output, no exceptions.
	for path, a := range render("v1.0.0") {
		if b := render("v1.9.3")[path]; a != b {
			t.Errorf("%s differs between v1.0.0 and v1.9.3 — a patch release would drift every repo", path)
		}
	}

	// Across majors only the lines that name the pinned major may move: a
	// `uses:` ref, and the major the auto-merge job installs gt at. Any other
	// difference is a version stamped into content.
	v1, v2 := render("v1.0.0"), render("v2.0.0")
	for path, a := range v1 {
		b := v2[path]
		if a == b {
			continue
		}
		for _, line := range diffLines(a, b) {
			if !strings.Contains(line, "uses:") && !strings.Contains(line, "GT_MAJOR:") {
				t.Errorf("%s: a line other than the pinned major varies with the gt major:\n  %s", path, strings.TrimSpace(line))
			}
		}
	}
}

// diffLines returns the lines of a and b that differ positionally.
func diffLines(a, b string) []string {
	la, lb := strings.Split(a, "\n"), strings.Split(b, "\n")
	var out []string
	for i := range la {
		if i >= len(lb) {
			out = append(out, la[i])
			continue
		}
		if la[i] != lb[i] {
			out = append(out, la[i])
		}
	}
	return out
}

// The orchestrators must not claim a display name a repository already uses.
// Every repo in the fleet but one has a workflow called CI, and the stages move
// into gt's orchestrator a few at a time, so the two coexist for a long while —
// long enough that two entries called "CI" in the Actions list, and checks
// reading "CI / …" from either of them, is a real cost rather than a moment's
// confusion.
func TestOrchestratorsDoNotClaimACommonWorkflowName(t *testing.T) {
	spec := repospec.Default()
	files := renderMap(t, testInput(spec))

	for path, want := range map[string]string{
		".github/workflows/ci-orchestration.yml": "gt CI",
		".github/workflows/cd-orchestration.yml": "gt CD",
	} {
		content, ok := files[path]
		if !ok {
			t.Fatalf("%s was not rendered", path)
		}
		var wf struct {
			Name string `yaml:"name"`
		}
		if err := yaml.Unmarshal(content, &wf); err != nil {
			t.Fatalf("unmarshal %s: %v", path, err)
		}
		if wf.Name != want {
			t.Errorf("%s name = %q, want %q", path, wf.Name, want)
		}
	}
}

func TestRenderedGateProducesTheExpectedCheckName(t *testing.T) {
	content := renderMap(t, testInput(repospec.Default()))[".github/workflows/ci-orchestration.yml"]

	var wf struct {
		Jobs map[string]struct {
			Name string `yaml:"name"`
			Uses string `yaml:"uses"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(content, &wf); err != nil {
		t.Fatalf("unmarshal ci-orchestration.yml: %v", err)
	}

	gate, ok := wf.Jobs[repospec.GateCheckJob]
	if !ok {
		t.Fatalf("no job named %q; jobs = %v", repospec.GateCheckJob, wf.Jobs)
	}
	if gate.Uses != "" {
		t.Errorf("%s calls a reusable workflow (%s), which would prefix its check name",
			repospec.GateCheckJob, gate.Uses)
	}
	if gate.Name != repospec.GateCheckJob {
		t.Errorf("job name = %q, want %q — branch protection is configured with this string",
			gate.Name, repospec.GateCheckJob)
	}
}

// An auto-merge caller with the feature disabled would be a workflow that
// exists only to wake up on a schedule and do nothing.
func TestRenderOmitsAutoMergeWhenDisabled(t *testing.T) {
	spec := repospec.Default()
	spec.DependabotAutoMerge.Enabled = false
	if _, ok := renderMap(t, testInput(spec))[".github/workflows/dependabot-auto-merge.yml"]; ok {
		t.Error("auto-merge workflow was rendered despite being disabled")
	}
}

func TestRenderIsDeterministic(t *testing.T) {
	spec := repospec.Default()
	spec.Dependabot = []repospec.DependabotEntry{
		{Ecosystem: "npm", Directory: "/web"},
		{Ecosystem: "gomod", Directory: "/"},
	}
	first := renderMap(t, testInput(spec))
	for i := 0; i < 5; i++ {
		next := renderMap(t, testInput(spec))
		if len(next) != len(first) {
			t.Fatalf("render %d produced %d files, want %d", i, len(next), len(first))
		}
		for path, content := range first {
			if string(next[path]) != string(content) {
				t.Fatalf("render %d differs at %s", i, path)
			}
		}
	}
}

func TestDiffAndWriteRoundTrip(t *testing.T) {
	root := t.TempDir()
	spec := repospec.Default()
	spec.Dependabot = []repospec.DependabotEntry{{Ecosystem: "gomod", Directory: "/"}}

	files, err := repogov.Render(testInput(spec))
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}

	results, err := repogov.Diff(root, files, false)
	if err != nil {
		t.Fatalf("Diff() error = %v", err)
	}
	for _, r := range results {
		if r.Status != repogov.StatusMissing {
			t.Errorf("%s status = %q, want missing on an empty tree", r.Path, r.Status)
		}
	}

	if _, err := repogov.Write(root, results); err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	results, err = repogov.Diff(root, files, false)
	if err != nil {
		t.Fatalf("Diff() after write error = %v", err)
	}
	if drifted := repogov.Drifted(results); len(drifted) != 0 {
		t.Fatalf("after write, %d file(s) still drifted: %v", len(drifted), drifted)
	}

	// A hand edit must register as drift, otherwise `check` cannot do its job.
	target := filepath.Join(root, ".github", "dependabot.yml")
	if err := os.WriteFile(target, []byte("version: 2\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	results, err = repogov.Diff(root, files, false)
	if err != nil {
		t.Fatalf("Diff() error = %v", err)
	}
	if drifted := repogov.Drifted(results); len(drifted) != 1 || drifted[0].Status != repogov.StatusDrifted {
		t.Fatalf("hand edit produced %v, want exactly one drifted file", drifted)
	}
}

// The weekly in-repo sync runs under GITHUB_TOKEN, which cannot write workflow
// files. It must not report drift it is structurally unable to fix.
func TestDiffSkipWorkflowsExcludesWorkflowFiles(t *testing.T) {
	spec := repospec.Default()
	spec.Dependabot = []repospec.DependabotEntry{{Ecosystem: "gomod", Directory: "/"}}
	files, err := repogov.Render(testInput(spec))
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}

	results, err := repogov.Diff(t.TempDir(), files, true)
	if err != nil {
		t.Fatalf("Diff() error = %v", err)
	}
	for _, r := range results {
		if r.Workflow {
			t.Errorf("%s was included despite skipWorkflows", r.Path)
		}
	}
	if len(results) == 0 {
		t.Error("skipWorkflows excluded everything; non-workflow files should remain")
	}
}

const autoMergePath = ".github/workflows/dependabot-auto-merge.yml"

func renderAutoMerge(t *testing.T, mutate func(*repospec.Spec), owner, name string) []byte {
	t.Helper()
	spec := repospec.Default()
	spec.Files = repospec.FileKeys
	spec.DependabotAutoMerge.Enabled = true
	spec.GTBotApp = &repospec.GTBotApp{ClientID: "Iv-test", ID: 4242}
	if mutate != nil {
		mutate(&spec)
	}
	in := testInput(spec)
	in.RepoOwner, in.RepoName = owner, name
	return renderMap(t, in)[autoMergePath]
}

type autoMergeJob struct {
	If          string            `yaml:"if"`
	Uses        string            `yaml:"uses"`
	With        map[string]any    `yaml:"with"`
	Secrets     any               `yaml:"secrets"`
	Environment string            `yaml:"environment"`
	Env         map[string]string `yaml:"env"`
	Permissions map[string]string `yaml:"permissions"`
	Steps       []struct {
		Name string `yaml:"name"`
		Uses string `yaml:"uses"`
		If   string `yaml:"if"`
	} `yaml:"steps"`
}

func parseAutoMerge(t *testing.T, content []byte) autoMergeJob {
	t.Helper()
	var wf struct {
		Jobs map[string]autoMergeJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(content, &wf); err != nil {
		t.Fatalf("unmarshal %s: %v\n%s", autoMergePath, err, content)
	}
	job, ok := wf.Jobs["auto-merge"]
	if !ok {
		t.Fatalf("no auto-merge job rendered:\n%s", content)
	}
	return job
}

// The auto-merge job runs in the repository's own workflow, not through a
// reusable one: a called job cannot read the secrets of the environment it
// joins, and a caller job cannot join one. It joins the environment only where
// the spec opts into an App, and nothing is forwarded from anywhere.
func TestAutoMergeJobJoinsTheEnvironmentOnlyWithAnApp(t *testing.T) {
	on := parseAutoMerge(t, renderAutoMerge(t, func(s *repospec.Spec) { s.GTBotApp = &repospec.GTBotApp{} }, "o", "r"))
	if on.Uses != "" || on.Secrets != nil || on.With != nil {
		t.Errorf("auto-merge delegates to another workflow: uses=%q secrets=%#v with=%#v", on.Uses, on.Secrets, on.With)
	}
	if on.Environment != repospec.AutoMergeEnvironment {
		t.Errorf("environment = %q, want %q", on.Environment, repospec.AutoMergeEnvironment)
	}
	for scope, level := range map[string]string{"contents": "write", "pull-requests": "write"} {
		if on.Permissions[scope] != level {
			t.Errorf("job permissions.%s = %q, want %q", scope, on.Permissions[scope], level)
		}
	}

	off := parseAutoMerge(t, renderAutoMerge(t, func(s *repospec.Spec) { s.GTBotApp = nil }, "o", "r"))
	if off.Environment != "" {
		t.Errorf("auto-merge joins environment %q without an App", off.Environment)
	}
}

// The job reads the App credentials from the environment it joins and fails
// rather than falling back when they are missing. A silent fallback to
// GITHUB_TOKEN looks like a green run while doing precisely what the opt-in
// exists to stop: skipping every workflow-touching bump, forever.
func TestAutoMergeFailsWithoutCredentials(t *testing.T) {
	content := string(renderAutoMerge(t, func(s *repospec.Spec) { s.GTBotApp = &repospec.GTBotApp{} }, "o", "r"))
	for _, want := range []string{
		"vars.APP_CLIENT_ID",
		"secrets.APP_PRIVATE_KEY",
		"App credentials are missing",
		"client-id:",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("rendered workflow lacks %q", want)
		}
	}
	job := parseAutoMerge(t, []byte(content))
	for name, want := range map[string]string{
		"HAS_CLIENT_ID":   "${{ vars.APP_CLIENT_ID != '' }}",
		"HAS_PRIVATE_KEY": "${{ secrets.APP_PRIVATE_KEY != '' }}",
	} {
		if got := job.Env[name]; got != want {
			t.Errorf("job env %s = %q, want %q", name, got, want)
		}
	}
	// A check that reports the missing credentials but lets the job go on would
	// leave the merge step running on GITHUB_TOKEN. The step must exit non-zero,
	// and nothing may let the job continue past it.
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				Name            string `yaml:"name"`
				Run             string `yaml:"run"`
				ContinueOnError any    `yaml:"continue-on-error"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(content), &wf); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	var checked bool
	for _, st := range wf.Jobs["auto-merge"].Steps {
		if st.Name != "Check the App credentials are present" {
			continue
		}
		checked = true
		if st.ContinueOnError != nil {
			t.Errorf("credentials check sets continue-on-error: %v", st.ContinueOnError)
		}
		out, err := exec.Command("bash", "-c", st.Run).CombinedOutput()
		if err == nil {
			t.Errorf("credentials check exits zero:\n%s", out)
		}
		if !strings.Contains(string(out), "App credentials are missing") {
			t.Errorf("credentials check does not say what is missing:\n%s", out)
		}
	}
	if !checked {
		t.Error("no credentials check step rendered")
	}
	// Match the YAML input, not the word: a comment explains why app-id is not
	// used, and a substring check would flag its own rationale.
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "app-id:") {
			t.Errorf("app-id is deprecated by create-github-app-token and warns on every run: %q", line)
		}
	}
}

// A file rendered without an App joins no environment, so a repository or
// organisation secret named APP_PRIVATE_KEY is all `secrets` could resolve to,
// readable from any branch. The file never names the key, and a spec that has
// opted in since fails the job instead of minting from it.
func TestAutoMergeRenderedWithoutAnAppNeverReadsTheKey(t *testing.T) {
	content := string(renderAutoMerge(t, func(s *repospec.Spec) { s.GTBotApp = nil }, "o", "r"))
	for _, banned := range []string{"secrets.APP_PRIVATE_KEY", "create-github-app-token"} {
		if strings.Contains(content, banned) {
			t.Errorf("file rendered without an App mentions %q", banned)
		}
	}
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "environment:") {
			t.Errorf("file rendered without an App joins an environment: %q", line)
		}
	}
	if !strings.Contains(content, "rendered without the App") {
		t.Error("no refusal for a spec that opted into an App after the file was rendered")
	}
}

// usesRefs is every action a workflow or action file references, as the value
// and its comment. A tab between them keeps a quoted value that swallowed its
// comment apart from a real one. Files of the same repository and gt's own reusable workflows
// are left out, since they are not pinned by SHA.
func usesRefs(t *testing.T, content []byte) []string {
	t.Helper()
	var doc yaml.Node
	if err := yaml.Unmarshal(content, &doc); err != nil {
		t.Fatal(err)
	}
	var refs []string
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		for i, child := range n.Content {
			walk(child)
			if n.Kind != yaml.MappingNode || i%2 == 0 || n.Content[i-1].Value != "uses" ||
				strings.HasPrefix(child.Value, "./") || strings.HasPrefix(child.Value, repogov.Upstream+"/") {
				continue
			}
			refs = append(refs, strings.TrimSpace(child.Value+"\t"+child.LineComment))
		}
	}
	walk(&doc)
	return refs
}

// Each action in a managed workflow is written exactly as the pin manifest holds
// it, SHA and version comment included, and each file uses exactly the actions
// it needs: a pin resolved to the wrong action, or stripped of its comment,
// shows as a difference here. Dependabot is kept off these files, so an action
// that bypasses the manifest would never be bumped.
func TestManagedWorkflowActionsComeFromThePinManifest(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "internal", "repogov", "templates", "pins", "action.yml"))
	if err != nil {
		t.Fatalf("pin manifest not readable: %v", err)
	}
	manifest := map[string]string{}
	for _, ref := range usesRefs(t, raw) {
		action, _, _ := strings.Cut(ref, "@")
		manifest[action] = ref
	}
	if len(manifest) != 4 {
		t.Fatalf("pin manifest holds %d actions, want 4: %v", len(manifest), manifest)
	}

	owner, name, _ := strings.Cut(repogov.Upstream, "/")
	cases := []struct {
		owner, name string
		want        []string
	}{
		{"o", "r", []string{"actions/checkout", "actions/create-github-app-token", "step-security/harden-runner"}},
		{owner, name, []string{"actions/checkout", "actions/create-github-app-token", "actions/setup-go", "step-security/harden-runner"}},
	}
	for _, tc := range cases {
		spec := repospec.Default()
		spec.Files = repospec.FileKeys
		spec.DependabotAutoMerge.Enabled = true
		spec.GTBotApp = &repospec.GTBotApp{}
		spec.Pipeline.CI.Enabled, spec.Pipeline.CD.Enabled, spec.Lydite.Enabled = true, true, true
		in := testInput(spec)
		in.RepoOwner, in.RepoName = tc.owner, tc.name
		files, err := repogov.Render(in)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string][]string{autoMergePath: tc.want, ".github/workflows/ci-orchestration.yml": {"actions/checkout"}}
		for _, f := range files {
			if !f.Workflow || f.Mode != repogov.ModeManaged {
				continue
			}
			var got []string
			for _, ref := range usesRefs(t, f.Content) {
				action, _, _ := strings.Cut(ref, "@")
				got = append(got, action)
				if want := manifest[action]; ref != want {
					t.Errorf("%s/%s: %s writes %q as %q, the manifest holds %q", tc.owner, tc.name, f.Path, action, ref, want)
				}
			}
			sort.Strings(got)
			if !slices.Equal(got, want[f.Path]) {
				t.Errorf("%s/%s: %s uses %v, want %v", tc.owner, tc.name, f.Path, got, want[f.Path])
			}
			delete(want, f.Path)
		}
		if len(want) != 0 {
			t.Errorf("%s/%s: not rendered as managed workflows: %v", tc.owner, tc.name, want)
		}
	}
}

// gt governing itself builds gt from its own checkout; every other repository
// installs a release and verifies its checksum.
func TestAutoMergeBuildsGTOnlyInTheUpstreamRepository(t *testing.T) {
	owner, name, _ := strings.Cut(repogov.Upstream, "/")
	self := string(renderAutoMerge(t, nil, owner, name))
	if !strings.Contains(self, "go -C source/gt build") || strings.Contains(self, "gh release download") {
		t.Error("the upstream repository does not build gt from its checkout")
	}
	// The built binary is only reachable by the next step if its directory is
	// appended to the path file.
	if !strings.Contains(self, `echo "${RUNNER_TEMP}" >> "$GITHUB_PATH"`) {
		t.Error("the upstream build does not put the built gt on the path")
	}
	// No rendered file may carry a leftover template delimiter.
	for _, body := range []string{self, string(renderAutoMerge(t, nil, "o", "r"))} {
		if strings.Contains(body, "[%") || strings.Contains(body, "%]") {
			t.Error("rendered workflow contains a template delimiter")
		}
	}
	other := string(renderAutoMerge(t, nil, "o", "r"))
	if strings.Contains(other, "go -C source/gt build") || !strings.Contains(other, "sha256sum -c") {
		t.Error("a governed repository does not install a checksum-verified release")
	}
	if !strings.Contains(other, `GT_MAJOR: "v0"`) {
		t.Error("the install is not pinned to the major the file was rendered for")
	}
}

// Dependabot leaves the managed workflows alone: gt owns what they pin, and a
// bump landed there is drift `gt repo check` reports. The scaffolded stages are
// the repository's own, so they get their bumps.
func TestDependabotExcludesTheManagedWorkflows(t *testing.T) {
	spec := repospec.Default()
	spec.Pipeline.CI.Enabled = true
	spec.Pipeline.CD.Enabled = true
	spec.Lydite.Enabled = true
	spec.DependabotAutoMerge.Enabled = false
	managed := []string{
		".github/workflows/cd-orchestration.yml",
		".github/workflows/ci-orchestration.yml",
		".github/workflows/gt-lydite-clearance.yml",
		".github/workflows/gt-sync.yml",
	}
	for _, tc := range []struct {
		name, ecosystem, directory string
		autoMerge                  bool
		want                       []string
	}{
		{"the root", "github-actions", "/", false, managed},
		{"the workflow directory", "github-actions", "/.github/workflows", false, managed},
		{"with auto-merge", "github-actions", "/", true, []string{managed[0], managed[1], autoMergePath, managed[2], managed[3]}},
		{"a directory without workflows", "github-actions", "/tools/action", false, nil},
		{"another ecosystem", "gomod", "/", false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec.DependabotAutoMerge.Enabled = tc.autoMerge
			spec.GTBotApp = &repospec.GTBotApp{}
			spec.Dependabot = []repospec.DependabotEntry{{Ecosystem: tc.ecosystem, Directory: tc.directory}}
			var cfg struct {
				Updates []struct {
					ExcludePaths []string `yaml:"exclude-paths"`
				} `yaml:"updates"`
			}
			if err := yaml.Unmarshal(renderMap(t, testInput(spec))[".github/dependabot.yml"], &cfg); err != nil {
				t.Fatalf("unmarshal dependabot.yml: %v", err)
			}
			if got := cfg.Updates[0].ExcludePaths; !slices.Equal(got, tc.want) {
				t.Errorf("exclude-paths = %v, want %v", got, tc.want)
			}
		})
	}
}

// The rendered job and fleet.go's dependabotTitle parse the same titles, so
// they must agree on whether a bump is eligible under each max_bump. The test
// runs the rendered job's own classification and limit check, not a copy of it.
// A compound range matches neither, on purpose.
func TestAutoMergeEligibilityAgreesWithParseBump(t *testing.T) {
	content := string(renderAutoMerge(t, nil, "o", "r"))
	between := func(from, to string) string {
		i := strings.Index(content, from)
		j := strings.Index(content[i+1:], to)
		if i < 0 || j < 0 {
			t.Fatalf("rendered workflow lacks %q ... %q", from, to)
		}
		return content[i : i+1+j]
	}
	limit := between(`case "$MAX_BUMP" in`, "esac") + "esac\n"
	classify := between("          classify_bump() {", "\n          }\n") + "\n          }\n"
	script := "set -euo pipefail\nMAX_BUMP=$2\ntitle=$1\n" +
		limit + classify + "for _ in 1; do\nif ! classify_bump \"$title\"; then continue; fi\n" +
		"[[ \"$rank\" -gt \"$max_rank\" ]] && continue\necho WOULD_MERGE\ndone\n"

	rank := map[string]int{repospec.BumpPatch: 1, repospec.BumpMinor: 2, repospec.BumpMajor: 3}
	titles := []string{
		"bump actions/checkout from 4 to 5",
		"bump actions/checkout from 4.1 to 4.2.0",
		"bump foo from 1.2.3 to 1.2.4 in /sub",
		"bump foo from 1.2.3 to 1.3.0",
		"update cargo-nextest requirement from =0.9.143 to =0.9.144",
		"update rails requirement from ~> 1.2 to ~> 2.0",
		"bump left-pad from ^1.2.3 to ^1.3.0",
		"bump foo from v1.2.3 to v1.2.4-rc.1",
		"update foo requirement from >=1.0,<2.0 to >=1.0,<3.0",
		"bump something unrelated",
	}
	for _, max := range []string{repospec.BumpPatch, repospec.BumpMinor, repospec.BumpMajor} {
		for _, title := range titles {
			out, err := exec.Command("bash", "-c", script, "bash", title, max).CombinedOutput()
			if err != nil {
				t.Fatalf("bash: %v\n%s", err, out)
			}
			got := strings.Contains(string(out), "WOULD_MERGE")
			bump, ok := repogov.ParseBump(title)
			want := ok && rank[bump] <= rank[max]
			if got != want {
				t.Errorf("max_bump=%s %q: workflow eligible=%v, ParseBump says %v (%s)\n%s", max, title, got, want, bump, out)
			}
		}
	}
}

// Dependabot's default is direct dependencies only, so a pin held indirectly is
// never bumped — and nothing reports a dependency that simply stops being
// updated. lydite's go-pin module is exactly that: no .go files, so `go mod
// tidy` marks gosec and govulncheck `// indirect`, and without an allow rule
// the security scanner's own tool pins freeze in place.
func TestRenderDependabotAllowRules(t *testing.T) {
	spec := repospec.Default()
	spec.Dependabot = []repospec.DependabotEntry{{
		Ecosystem: "gomod",
		Directory: "/internal/golang/go-pin",
		Allow: []repospec.DependabotAllow{
			{DependencyName: "github.com/securego/gosec/v2", DependencyType: "all"},
			{DependencyName: "golang.org/x/vuln", DependencyType: "all"},
		},
	}}
	got := renderMap(t, testInput(spec))[".github/dependabot.yml"]

	var parsed struct {
		Updates []struct {
			Allow []struct {
				DependencyName string `yaml:"dependency-name"`
				DependencyType string `yaml:"dependency-type"`
			} `yaml:"allow"`
		} `yaml:"updates"`
	}
	if err := yaml.Unmarshal(got, &parsed); err != nil {
		t.Fatalf("unmarshal rendered dependabot.yml: %v\n%s", err, got)
	}
	allow := parsed.Updates[0].Allow
	if len(allow) != 2 {
		t.Fatalf("allow = %d rules, want 2:\n%s", len(allow), got)
	}
	if allow[0].DependencyName != "github.com/securego/gosec/v2" || allow[0].DependencyType != "all" {
		t.Errorf("rule 0 = %+v, want gosec/all", allow[0])
	}
	if allow[1].DependencyName != "golang.org/x/vuln" {
		t.Errorf("rule 1 = %+v, want golang.org/x/vuln", allow[1])
	}
}

// An entry with no allow rules must emit no `allow:` key — an empty one would
// match nothing, which Dependabot reads as "update nothing".
func TestRenderOmitsAllowWhenUnset(t *testing.T) {
	spec := repospec.Default()
	spec.Dependabot = []repospec.DependabotEntry{{Ecosystem: "gomod", Directory: "/"}}
	if got := string(renderMap(t, testInput(spec))[".github/dependabot.yml"]); strings.Contains(got, "allow:") {
		t.Errorf("rendered an empty allow key, which would stop all updates:\n%s", got)
	}
}

// runMergeStep executes the rendered merge step against a stub gh that serves
// the given PR list and records every call, so the test asserts what a behind
// PR actually reaches rather than what the script's text contains. The stub
// settings are FAKE_FAIL_UPDATES (PR numbers whose update gets an HTTP 422),
// FAKE_TIMEOUT_UPDATES (updates that time out) and FAKE_STALE_MERGES (merges
// refused because the head moved), FAKE_VIEW_STATES (`N=STATE`) and FAKE_VIEW_HEADS (`N=SHA`): what a fresh read
// of PR N reports FAKE_ROLLUP (a PR's status check rollup), FAKE_THREADS (the review threads GraphQL answer, or `fail`)
// and FAKE_COMMITS (a PR's commits, one JSON array per page, or `fail`; one verified Dependabot commit by default).
// A merge the stub records removes that PR from every later listing. FAKE_ROLLUP_<n> overrides
// FAKE_ROLLUP for PR n; FAKE_BEHIND_<sha> overrides FAKE_BEHIND for a head, and FAKE_BEHIND_AFTER_MERGE
// replaces it for every head once a merge is recorded; FAKE_DATE_<sha> is a head commit's committer
// date (a long-past date by default); a value of `fail` makes the matching read fail. From the second
// listing on, FAKE_LIST_AFTER=fail fails it, FAKE_FRESH_DROP (PR numbers) removes PRs, FAKE_FRESH_DRAFT (PR numbers) makes PRs drafts and FAKE_FRESH_HEADS
// (`N=SHA`) moves heads. FAKE_MOVED_UPDATES are PR numbers whose update is refused because the head
// moved. The script's clock is NOW_EPOCH, which the harness fixes at mergeStepNow.
const mergeStepNow = 1800000000

// mergeStepAgo is the committer date of a head commit made the given time
// before the harness's clock.
func mergeStepAgo(d time.Duration) string {
	return time.Unix(mergeStepNow, 0).Add(-d).UTC().Format(time.RFC3339)
}

func runMergeStep(t *testing.T, prs, appToken, maxBump string, stubEnv ...string) (string, string, error) {
	t.Helper()
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				Name string `yaml:"name"`
				Run  string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	content := renderAutoMerge(t, func(s *repospec.Spec) {
		if appToken != "" {
			s.GTBotApp = &repospec.GTBotApp{ID: 4242}
		}
	}, "o", "r")
	if err := yaml.Unmarshal(content, &wf); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	var run string
	for _, st := range wf.Jobs["auto-merge"].Steps {
		if st.Name == "Merge eligible Dependabot PRs" {
			run = st.Run
		}
	}
	if run == "" {
		t.Fatal("no merge step rendered")
	}
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	stub := "#!/bin/bash\n" +
		"case \"$1\" in\n" +
		"  pr) case \"$2\" in\n" +
		"    list) echo x >> \"$FAKE_CALLS.lists\"; k=$(wc -l < \"$FAKE_CALLS.lists\")\n" +
		"      if [ \"$k\" -gt 1 ]; then [ \"$FAKE_LIST_AFTER\" = fail ] && exit 1; fi\n" +
		"      merged=$(sed -n 's/^merge \\([0-9]*\\) .*/\\1/p' \"$FAKE_CALLS\" 2>/dev/null | tr '\\n' ' ')\n" +
		"      jq -c --arg merged \"$merged\" --arg drop \"$([ \"$k\" -gt 1 ] && echo \"$FAKE_FRESH_DROP\")\" --arg heads \"$([ \"$k\" -gt 1 ] && echo \"$FAKE_FRESH_HEADS\")\" --arg draft \"$([ \"$k\" -gt 1 ] && echo \"$FAKE_FRESH_DRAFT\")\" '\n" +
		"        ($merged | split(\" \") | map(select(. != \"\") | tonumber)) as $m | ($drop | split(\" \") | map(select(. != \"\") | tonumber)) as $d | ($draft | split(\" \") | map(select(. != \"\") | tonumber)) as $dr\n" +
		"        | ($heads | split(\" \") | map(select(. != \"\") | split(\"=\") | {key: .[0], value: .[1]}) | from_entries) as $h\n" +
		"        | [.[] | select(.number as $n | ($m + $d) | index($n) | not) | if $h[(.number | tostring)] then .headRefOid = $h[(.number | tostring)] else . end | if (.number as $n | $dr | index($n)) then .isDraft = true else . end]' <<<\"$FAKE_PRS\" ;;\n" +
		"    merge) n=$3; sha=; adm=; while [ $# -gt 0 ]; do [ \"$1\" = --match-head-commit ] && sha=$2; [ \"$1\" = --admin ] && adm=' admin'; shift; done\n" +
		"      echo \"merge $n head=$sha$adm\" >> \"$FAKE_CALLS\"\n" +
		"      [ -n \"$FAKE_MERGE_ERROR\" ] && { echo \"$FAKE_MERGE_ERROR\" >&2; exit 1; }\n" +
		"      case \" $FAKE_STALE_MERGES \" in *\" $n \"*) echo 'Head branch was modified' >&2; exit 1 ;; esac ;;\n" +
		"    view) n=$3; case \"$*\" in\n" +
		"      *statusCheckRollup*) v=FAKE_ROLLUP_$n; r=${!v-$FAKE_ROLLUP}; [ \"$r\" = fail ] && exit 1; printf '%s' \"$r\" ;;\n" +
		"      *) s=; h=; for kv in $FAKE_VIEW_STATES; do [ \"${kv%%=*}\" = \"$n\" ] && s=${kv#*=}; done\n" +
		"         for kv in $FAKE_VIEW_HEADS; do [ \"${kv%%=*}\" = \"$n\" ] && h=${kv#*=}; done\n" +
		"         jq -c --argjson n \"$n\" --arg s \"$s\" --arg h \"$h\" '.[] | select(.number == $n) | if $s != \"\" then .mergeStateStatus = $s else . end | if $h != \"\" then .headRefOid = $h else . end' <<<\"$FAKE_PRS\" ;;\n" +
		"    esac ;;\n" +
		"    comment) echo \"comment $3\" >> \"$FAKE_CALLS\" ;;\n" +
		"  esac ;;\n" +
		"  api) case \"$2\" in\n" +
		"    repos/o/r/compare/*) h=${2##*...}; v=FAKE_BEHIND_$h; b=${!v-$FAKE_BEHIND}\n" +
		"      if [ -z \"${!v+x}\" ] && [ -n \"$FAKE_BEHIND_AFTER_MERGE\" ] && grep -q '^merge ' \"$FAKE_CALLS\" 2>/dev/null; then b=$FAKE_BEHIND_AFTER_MERGE; fi\n" +
		"      [ \"$b\" = fail ] && exit 1; printf '%s\\t%s' \"${b:-0}\" \"${FAKE_COMPARE_TIP:-tip1}\"; exit 0 ;;\n" +
		"    repos/o/r/commits/*) h=${2##*/}; v=FAKE_DATE_$h; d=${!v-${FAKE_DATE:-2000-01-01T00:00:00Z}}; [ \"$d\" = fail ] && exit 1; printf '%s' \"$d\"; exit 0 ;;\n" +
		"    repos/o/r/git/ref/heads/*) printf '%s' \"${FAKE_BASE_TIP:-tip1}\"; exit 0 ;;\n" +
		"    repos/o/r/rules/branches/*) [ \"$FAKE_RULES\" = fail ] && exit 1; printf '%s' \"${FAKE_RULES:-$FAKE_KNOWN_RULES}\"; exit 0 ;;\n" +
		"    repos/o/r/pulls/*/commits*) [ \"$FAKE_COMMITS\" = fail ] && exit 1; printf '%s' \"${FAKE_COMMITS-$FAKE_DEFAULT_COMMITS}\"; exit 0 ;;\n" +
		"    esac\n" +
		"    if [ \"$2\" = graphql ]; then [ \"$FAKE_THREADS\" = fail ] && exit 1; printf '%s' \"${FAKE_THREADS:-$FAKE_NO_THREADS}\"; exit 0; fi\n" +
		"    [ \"$2\" = -X ] && [ \"$3\" = PUT ] || exit 99\n" +
		"    [[ \"$4\" =~ ^repos/o/r/pulls/([0-9]+)/update-branch$ ]] || exit 99\n" +
		"    n=${BASH_REMATCH[1]}\n" +
		"    echo \"update-branch $n ${6} token=$GH_TOKEN\" >> \"$FAKE_CALLS\"\n" +
		"    case \" $FAKE_MOVED_UPDATES \" in *\" $n \"*) echo \"gh: expected head sha didn't match current head ref. (HTTP 422)\" >&2; exit 1 ;; esac\n" +
		"    case \" $FAKE_FAIL_UPDATES \" in *\" $n \"*) echo 'gh: HTTP 422' >&2; exit 1 ;; esac ;;\n" +
		"esac\n"
	timeout := "#!/bin/bash\nshift\n" +
		"for n in $FAKE_TIMEOUT_UPDATES; do case \"$*\" in *\"/pulls/$n/\"*) \"$@\"; exit 124 ;; esac; done\n" +
		"exec \"$@\"\n"
	for name, body := range map[string]string{"gh": stub, "timeout": timeout} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("bash", "-c", run)
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(),
		"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"FAKE_PRS="+prs, "FAKE_CALLS="+calls,
		"GH_TOKEN=github-token", "APP_TOKEN="+appToken, "USING_APP="+fmt.Sprint(appToken != ""),
		"REPO=o/r", "MAX_BUMP="+maxBump, "DELETE_BRANCH=true", "LAST_PUSH_APPROVAL=false", `FAKE_KNOWN_RULES=[{"type":"pull_request"},{"type":"required_status_checks"}]`,
		`FAKE_NO_THREADS={"data":{"repository":{"pullRequest":{"reviewThreads":{"totalCount":0,"nodes":[]}}}}}`,
		"FAKE_DEFAULT_COMMITS=["+commitJSON("dependabot[bot]", "web-flow", 1, true)+"]",
		"APP_LOGIN=gt-repo-bot[bot]", fmt.Sprintf("NOW_EPOCH=%d", mergeStepNow))
	cmd.Env = append(cmd.Env, stubEnv...)
	out, err := cmd.CombinedOutput()
	recorded, _ := os.ReadFile(calls)
	t.Logf("merge step output:\n%s", out)
	return string(recorded), string(out), err
}

// commitJSON is one entry of the pull request commits listing, with the fields
// the bypass reads: who authored and committed it, how many parents it has and
// whether GitHub verified its signature.
func commitJSON(author, committer string, parents int, verified bool) string {
	var authorJSON = `null`
	if author != "" {
		authorJSON = `{"login":"` + author + `"}`
	}
	return fmt.Sprintf(`{"parents":[%s],"author":%s,"committer":{"login":%q},"commit":{"verification":{"verified":%t}}}`,
		strings.TrimSuffix(strings.Repeat(`{},`, parents), ","), authorJSON, committer, verified)
}

func prInState(number int, title, state string) string {
	return fmt.Sprintf(`{"number":%d,"title":%q,"mergeable":"MERGEABLE","mergeStateStatus":%q,"isDraft":false,"baseRefName":"main","headRefOid":"sha%d"}`, number, title, state, number)
}

// A behind PR is brought up to date with the App token, because a push made
// with GITHUB_TOKEN starts no workflow runs and Dependabot refuses a rebase
// comment from any bot. The update is bound to the head the job classified,
// runs after the batch's merges, and covers one PR: a PR whose bump the job
// would never merge is left alone, since an update adds a commit and Dependabot
// then stops maintaining the branch.
func TestAutoMergeUpdatesOneBehindPRWithTheAppToken(t *testing.T) {
	prs := "[" + prInState(1, "bump bar from 1.0.0 to 2.0.0", "BEHIND") + "," +
		prInState(2, "bump foo from 1.2.3 to 1.2.4", "BEHIND") + "," +
		prInState(3, "bump baz from 1.0.0 to 1.0.1", "CLEAN") + "," +
		prInState(4, "bump qux from 1.0.0 to 1.0.1", "BEHIND") + "]"

	calls, out, err := runMergeStep(t, prs, "app-token", "minor")
	if err != nil {
		t.Fatalf("merge step: %v\n%s", err, out)
	}
	want := "merge 3 head=sha3\nupdate-branch 2 expected_head_sha=sha2 token=app-token\n"
	if calls != want {
		t.Errorf("calls = %q, want %q (merge bound to its head, then one update; no major bump, no comment)\n%s", calls, want, out)
	}

	calls, out, err = runMergeStep(t, prs, "", "minor")
	if err != nil {
		t.Fatalf("merge step without an App: %v\n%s", err, out)
	}
	if want := "merge 3 head=sha3\n"; calls != want {
		t.Errorf("without an App the calls are %q, want %q\n%s", calls, want, out)
	}
}

// A rejected branch update fails the job rather than looking like a healthy
// run, without dropping the merges in the batch, and the next candidate still
// gets an update so one PR a rule keeps rejecting does not starve the rest.
func TestAutoMergeFailsWhenABranchUpdateIsRejected(t *testing.T) {
	prs := "[" + prInState(1, "bump foo from 1.2.3 to 1.2.4", "BEHIND") + "," +
		prInState(2, "bump bar from 1.0.0 to 1.0.1", "BEHIND") + "," +
		prInState(3, "bump baz from 1.0.0 to 1.0.1", "CLEAN") + "]"
	calls, out, err := runMergeStep(t, prs, "app-token", "minor", "FAKE_FAIL_UPDATES=1")
	if err == nil {
		t.Errorf("merge step succeeded after a rejected update\n%s", out)
	}
	want := "merge 3 head=sha3\nupdate-branch 1 expected_head_sha=sha1 token=app-token\nupdate-branch 2 expected_head_sha=sha2 token=app-token\n"
	if calls != want {
		t.Errorf("calls = %q, want %q", calls, want)
	}
}

// A timed-out update may follow a write GitHub accepted, so the run makes no
// further update: a second one would start a second set of CI runs.
func TestAutoMergeStopsUpdatingAfterATimeout(t *testing.T) {
	prs := "[" + prInState(1, "bump foo from 1.2.3 to 1.2.4", "BEHIND") + "," +
		prInState(2, "bump bar from 1.0.0 to 1.0.1", "BEHIND") + "]"
	calls, out, err := runMergeStep(t, prs, "app-token", "minor", "FAKE_TIMEOUT_UPDATES=1")
	if err == nil {
		t.Errorf("merge step succeeded after a timed-out update\n%s", out)
	}
	if want := "update-branch 1 expected_head_sha=sha1 token=app-token\n"; calls != want {
		t.Errorf("calls = %q, want %q", calls, want)
	}
}

// A merge refused because the head moved since the listing is skipped, not
// failed, and the rest of the batch still merges.
func TestAutoMergeSkipsAPRWhoseHeadMoved(t *testing.T) {
	prs := "[" + prInState(1, "bump foo from 1.2.3 to 1.2.4", "CLEAN") + "," +
		prInState(2, "bump bar from 1.0.0 to 1.0.1", "CLEAN") + "]"
	calls, out, err := runMergeStep(t, prs, "", "minor", "FAKE_STALE_MERGES=1")
	if err != nil {
		t.Fatalf("merge step: %v\n%s", err, out)
	}
	if want := "merge 1 head=sha1\nmerge 2 head=sha2\n"; calls != want {
		t.Errorf("calls = %q, want %q", calls, want)
	}
}

// The App merges as a ruleset bypass actor, so the job re-reads each PR before
// merging and lets a BLOCKED one through only when lydite's referral status is
// the one unmet check.
func TestAutoMergeBypassesOnlyTheReferralStatus(t *testing.T) {
	content := string(renderAutoMerge(t, nil, "o", "r"))
	for _, want := range []string{
		"only_referral_blocks()",
		"--arg ctx '" + repospec.LyditeReferralContext + "'",
		`"$state" == "BLOCKED" && -n "$APP_TOKEN"`,
		"--json mergeStateStatus,headRefOid",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("rendered workflow lacks %q", want)
		}
	}
}

// A merge in the run moves the base, so a PR classified CLEAN at list time can
// be BEHIND by its turn. The App bypasses the ruleset, so the job re-reads it
// and queues the update rather than merging a stale branch.
func TestAutoMergeRereadsAPRBeforeMerging(t *testing.T) {
	prs := "[" + prInState(1, "bump foo from 1.2.3 to 1.2.4", "CLEAN") + "," +
		prInState(2, "bump bar from 1.0.0 to 1.0.1", "CLEAN") + "]"
	calls, out, err := runMergeStep(t, prs, "app-token", "minor", "FAKE_VIEW_STATES=2=BEHIND")
	if err != nil {
		t.Fatalf("merge step: %v\n%s", err, out)
	}
	want := "merge 1 head=sha1\nupdate-branch 2 expected_head_sha=sha2 token=app-token\n"
	if calls != want {
		t.Errorf("calls = %q, want %q", calls, want)
	}
}

// A BLOCKED PR merges only as the App and only when lydite's referral status is
// outstanding (pending while a person has yet to clear it, failing, or errored),
// the gate passed as a check run, every other check has passed, no review is
// outstanding and every commit on the head is signed by GitHub, committed by
// web-flow and either authored by Dependabot or a merge of the base authored by
// the App.
func TestAutoMergeBypassesOnlyTheReferralStatusAtRuntime(t *testing.T) {
	prs := "[" + prInState(1, "bump foo from 1.2.3 to 1.2.4", "BLOCKED") + "]"
	gate := `{"__typename":"CheckRun","name":"` + repospec.GateCheckJob + `","conclusion":"SUCCESS"}`
	referralIn := func(state string) string {
		return `{"__typename":"StatusContext","context":"` + repospec.LyditeReferralContext + `","state":"` + state + `"}`
	}
	referral := referralIn("FAILURE")
	pending := referralIn("PENDING")
	// An unfinished check run carries a status and an empty conclusion.
	gateRunning := `{"__typename":"CheckRun","name":"` + repospec.GateCheckJob + `","status":"IN_PROGRESS","conclusion":""}`
	lyditeRunning := `{"__typename":"CheckRun","name":"lydite","status":"IN_PROGRESS","conclusion":""}`
	// The commits of the head: Dependabot's own, and the merge of the base that
	// the job's update-branch call adds, which GitHub signs and the App authors.
	dependabotCommit := commitJSON("dependabot[bot]", "web-flow", 1, true)
	appMerge := commitJSON("gt-repo-bot[bot]", "web-flow", 2, true)
	commitsOf := func(commits ...string) string { return "FAKE_COMMITS=[" + strings.Join(commits, ",") + "]" }
	manyCommits := commitsOf(strings.Split(strings.TrimSuffix(strings.Repeat(dependabotCommit+"\n", 250), "\n"), "\n")...)
	rollup := func(review string, checks ...string) string {
		return `{"reviewDecision":"` + review + `","statusCheckRollup":[` + strings.Join(checks, ",") + `]}`
	}
	for name, tc := range map[string]struct {
		token, rollup, want string
		env                 []string
	}{
		"only the referral fails":                       {"app-token", rollup("", gate, referral), "merge 1 head=sha1 admin\n", nil},
		"only the referral is pending":                  {"app-token", rollup("", gate, pending), "merge 1 head=sha1 admin\n", nil},
		"only the referral errored":                     {"app-token", rollup("", gate, referralIn("ERROR")), "merge 1 head=sha1 admin\n", nil},
		"the referral entries are pending and failing":  {"app-token", rollup("", gate, pending, referral), "merge 1 head=sha1 admin\n", nil},
		"the referral entries are pending and passed":   {"app-token", rollup("", gate, pending, referralIn("SUCCESS")), "", nil},
		"pending with the gate never reported":          {"app-token", rollup("", `{"__typename":"CheckRun","name":"lint","conclusion":"SUCCESS"}`, pending), "", nil},
		"pending with the gate still running":           {"app-token", rollup("", gateRunning, pending), "", nil},
		"pending with another check failing":            {"app-token", rollup("", gate, pending, `{"__typename":"CheckRun","name":"lint","conclusion":"FAILURE"}`), "", nil},
		"pending with the lydite job still running":     {"app-token", rollup("", gate, pending, lyditeRunning), "", nil},
		"the head carries a foreign commit":             {"app-token", rollup("", gate, pending), "", []string{commitsOf(dependabotCommit, commitJSON("someone", "web-flow", 1, true))}},
		"a Dependabot commit that is not verified":      {"app-token", rollup("", gate, pending), "", []string{commitsOf(commitJSON("dependabot[bot]", "web-flow", 1, false))}},
		"a Dependabot author a person committed":        {"app-token", rollup("", gate, pending), "", []string{commitsOf(commitJSON("dependabot[bot]", "someone", 1, true))}},
		"a Dependabot commit with no linked author":     {"app-token", rollup("", gate, pending), "", []string{commitsOf(commitJSON("", "web-flow", 1, true))}},
		"the App's merge of the base":                   {"app-token", rollup("", gate, pending), "merge 1 head=sha1 admin\n", []string{commitsOf(dependabotCommit, appMerge)}},
		"a person's merge of the base":                  {"app-token", rollup("", gate, pending), "", []string{commitsOf(dependabotCommit, commitJSON("someone", "web-flow", 2, true))}},
		"the App's merge without its login":             {"app-token", rollup("", gate, pending), "", []string{commitsOf(dependabotCommit, appMerge), "APP_LOGIN="}},
		"no commits are listed":                         {"app-token", rollup("", gate, pending), "", []string{"FAKE_COMMITS=[]"}},
		"the commits answer is empty":                   {"app-token", rollup("", gate, pending), "", []string{"FAKE_COMMITS="}},
		"the commits are unreadable":                    {"app-token", rollup("", gate, pending), "", []string{"FAKE_COMMITS=fail"}},
		"the listing is at its cap":                     {"app-token", rollup("", gate, pending), "", []string{manyCommits}},
		"a foreign commit on the second page":           {"app-token", rollup("", gate, pending), "", []string{"FAKE_COMMITS=[" + dependabotCommit + "][" + commitJSON("someone", "web-flow", 1, true) + "]"}},
		"two clean pages":                               {"app-token", rollup("", gate, pending), "merge 1 head=sha1 admin\n", []string{"FAKE_COMMITS=[" + dependabotCommit + "][" + appMerge + "]"}},
		"approved":                                      {"app-token", rollup("APPROVED", gate, referral), "merge 1 head=sha1 admin\n", nil},
		"the gate fails too":                            {"app-token", rollup("", strings.Replace(gate, "SUCCESS", "FAILURE", 1), referral), "", nil},
		"the gate never reported":                       {"app-token", rollup("", `{"__typename":"CheckRun","name":"lint","conclusion":"SUCCESS"}`, referral), "", nil},
		"the gate is a commit status":                   {"app-token", rollup("", `{"__typename":"StatusContext","context":"`+repospec.GateCheckJob+`","state":"SUCCESS"}`, referral), "", nil},
		"a review is required":                          {"app-token", rollup("REVIEW_REQUIRED", gate, referral), "", nil},
		"without the App's token":                       {"", rollup("", gate, referral), "", nil},
		"another check fails":                           {"app-token", rollup("", gate, referral, `{"__typename":"CheckRun","name":"lint","conclusion":"FAILURE"}`), "", nil},
		"changes were requested":                        {"app-token", rollup("CHANGES_REQUESTED", gate, referral), "", nil},
		"a thread is unresolved":                        {"app-token", rollup("", gate, referral), "", []string{`FAKE_THREADS={"data":{"repository":{"pullRequest":{"reviewThreads":{"totalCount":1,"nodes":[{"isResolved":false}]}}}}}`}},
		"the thread query fails":                        {"app-token", rollup("", gate, referral), "", []string{"FAKE_THREADS=fail"}},
		"last-push approval required":                   {"app-token", rollup("", gate, referral), "", []string{"LAST_PUSH_APPROVAL=true"}},
		"the branch is behind":                          {"app-token", rollup("", gate, referral), "update-branch 1 expected_head_sha=sha1 token=app-token\n", []string{"FAKE_BEHIND=2"}},
		"behind is unreadable":                          {"app-token", rollup("", gate, referral), "", []string{"FAKE_BEHIND=fail"}},
		"an unmodelled rule applies":                    {"app-token", rollup("", gate, referral), "", []string{`FAKE_RULES=[{"type":"pull_request"},{"type":"required_deployments"}]`}},
		"the rules are unreadable":                      {"app-token", rollup("", gate, referral), "", []string{"FAKE_RULES=fail"}},
		"a required context never reported":             {"app-token", rollup("", gate, referral), "", []string{`FAKE_RULES=[{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"build"}]}}]`}},
		"the base moved before the merge":               {"app-token", rollup("", gate, referral), "", []string{"FAKE_BASE_TIP=tip2"}},
		"a required status is pinned to an integration": {"app-token", rollup("", gate, referral, `{"__typename":"CheckRun","name":"build","conclusion":"SUCCESS"}`), "", []string{`FAKE_RULES=[{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"build","integration_id":15368}]}}]`}},
	} {
		t.Run(name, func(t *testing.T) {
			calls, out, err := runMergeStep(t, prs, tc.token, "minor", append([]string{"FAKE_ROLLUP=" + tc.rollup}, tc.env...)...)
			if err != nil {
				t.Fatalf("merge step: %v\n%s", err, out)
			}
			if calls != tc.want {
				t.Errorf("calls = %q, want %q\n%s", calls, tc.want, out)
			}
		})
	}
}

// A branch that moved after the listing was classified from the listed title,
// so the job leaves it for the next run rather than merging the new head.
func TestAutoMergeSkipsAPRWhoseHeadMovedSinceTheListing(t *testing.T) {
	prs := "[" + prInState(1, "bump foo from 1.2.3 to 1.2.4", "CLEAN") + "]"
	calls, out, err := runMergeStep(t, prs, "app-token", "minor", "FAKE_VIEW_HEADS=1=sha1b")
	if err != nil {
		t.Fatalf("merge step: %v\n%s", err, out)
	}
	if calls != "" {
		t.Errorf("calls = %q, want none", calls)
	}
}

// The referral bypass is rendered only where the ruleset names the App as a
// bypass actor, which needs its numeric id; without it a BLOCKED PR is skipped.
func TestAutoMergeRendersTheReferralBypassOnlyWithTheAppID(t *testing.T) {
	with := string(renderAutoMerge(t, nil, "o", "r"))
	without := string(renderAutoMerge(t, func(s *repospec.Spec) { s.GTBotApp.ID = 0 }, "o", "r"))
	if !strings.Contains(with, "only_referral_blocks()") || !strings.Contains(with, "merge_args+=(--admin)") {
		t.Error("the bypass is not rendered although the App id is set")
	}
	if strings.Contains(without, "only_referral_blocks") || strings.Contains(without, "--admin") {
		t.Error("the bypass is rendered although the App id is unset")
	}
}

// A merge the ruleset refuses fails the job when it was a bypass merge, and is
// skipped when it was an ordinary one that went BLOCKED between the read and the
// merge.
func TestAutoMergeClassifiesAPolicyRefusalByWhetherItWasABypass(t *testing.T) {
	refusal := "FAKE_MERGE_ERROR=X Pull request is not mergeable: the base branch policy prohibits the merge."
	rollup := `{"statusCheckRollup":[{"__typename":"CheckRun","name":"` + repospec.GateCheckJob + `","conclusion":"SUCCESS"},{"__typename":"StatusContext","context":"` + repospec.LyditeReferralContext + `","state":"FAILURE"}]}`
	blocked := "[" + prInState(1, "bump foo from 1.2.3 to 1.2.4", "BLOCKED") + "]"
	calls, out, err := runMergeStep(t, blocked, "app-token", "minor", "FAKE_ROLLUP="+rollup, refusal)
	if err == nil || calls != "merge 1 head=sha1 admin\n" || !strings.Contains(out, "the ruleset refused the bypass merge") {
		t.Errorf("a refused bypass merge: err = %v, calls = %q\n%s", err, calls, out)
	}
	clean := "[" + prInState(1, "bump foo from 1.2.3 to 1.2.4", "CLEAN") + "]"
	if _, out, err := runMergeStep(t, clean, "", "minor", refusal); err != nil || !strings.Contains(out, "the ruleset refused the merge") || !strings.Contains(out, "picked up next run") {
		t.Errorf("a refused ordinary merge without the App: err = %v\n%s", err, out)
	}
	violation := "FAKE_MERGE_ERROR=Repository rule violations found: Cannot delete this protected branch"
	if _, out, err := runMergeStep(t, clean, "app-token", "minor", violation); err == nil {
		t.Errorf("an unrelated rule violation did not fail the job\n%s", out)
	}
	if _, out, err := runMergeStep(t, clean, "app-token", "minor", refusal); err != nil || !strings.Contains(out, "the ruleset refused the merge") || strings.Contains(out, "merge conflict") {
		t.Errorf("a refused ordinary merge: err = %v\n%s", err, out)
	}
}

// gateRun is a ci-gate check run as the rollup reports it.
func gateRun(status, conclusion, startedAt string) string {
	return fmt.Sprintf(`{"__typename":"CheckRun","name":%q,"status":%q,"conclusion":%q,"startedAt":%q}`,
		repospec.GateCheckJob, status, conclusion, startedAt)
}

func rollupOf(checks ...string) string {
	return `{"reviewDecision":"","statusCheckRollup":[` + strings.Join(checks, ",") + `]}`
}

// Each run updates at most one behind PR, and an update starts CI whose
// completion starts the next run, so a PR whose CI is still running must hold
// every further update back: a second one would start a second set of CI runs
// against a base the first is about to move. A PR is in flight when it is
// eligible, up to date with its base, its head commit is under an hour old and
// its ci-gate has not concluded. Nothing else about its checks matters.
func TestAutoMergeHoldsTheUpdateWhileAPRIsInFlight(t *testing.T) {
	const (
		running   = "2027-01-15T07:50:00Z"
		earlier   = "2027-01-15T07:30:00Z"
		later     = "2027-01-15T07:55:00Z"
		updateOne = "update-branch 1 expected_head_sha=sha1 token=app-token\n"
	)
	young := mergeStepAgo(10 * time.Minute)
	prs := func(extra ...string) string {
		return "[" + strings.Join(append([]string{prInState(1, "bump foo from 1.2.3 to 1.2.4", "BEHIND")}, extra...), ",") + "]"
	}
	inFlight := prInState(2, "bump bar from 1.0.0 to 1.0.1", "BLOCKED")
	// PR 1 is behind; PR 2 is the candidate for being in flight.
	base := []string{"FAKE_BEHIND_sha1=3", "FAKE_BEHIND_sha2=0", "FAKE_DATE_sha2=" + young}
	with := func(env ...string) []string { return append(append([]string(nil), base...), env...) }

	for name, tc := range map[string]struct {
		prs        string
		env        []string
		want       string
		wantOutput string
	}{
		"the gate has not reported":           {prs(inFlight), with(), "", "in flight"},
		"the gate is in progress":             {prs(inFlight), with("FAKE_ROLLUP_2=" + rollupOf(gateRun("IN_PROGRESS", "", running))), "", "in flight"},
		"the gate is queued":                  {prs(inFlight), with("FAKE_ROLLUP_2=" + rollupOf(gateRun("QUEUED", "", ""))), "", "in flight"},
		"the gate passed":                     {prs(inFlight), with("FAKE_ROLLUP_2=" + rollupOf(gateRun("COMPLETED", "SUCCESS", running))), updateOne, ""},
		"the gate failed":                     {prs(inFlight), with("FAKE_ROLLUP_2=" + rollupOf(gateRun("COMPLETED", "FAILURE", running))), updateOne, ""},
		"the gate was cancelled":              {prs(inFlight), with("FAKE_ROLLUP_2=" + rollupOf(gateRun("COMPLETED", "CANCELLED", running))), updateOne, ""},
		"a re-run supersedes a concluded one": {prs(inFlight), with("FAKE_ROLLUP_2=" + rollupOf(gateRun("COMPLETED", "SUCCESS", earlier), gateRun("IN_PROGRESS", "", later))), "", "in flight"},
		"a re-run queued with the zero time":  {prs(inFlight), with("FAKE_ROLLUP_2=" + rollupOf(gateRun("COMPLETED", "SUCCESS", earlier), gateRun("QUEUED", "", "0001-01-01T00:00:00Z"))), "", "in flight"},
		"a re-run queued with no start":       {prs(inFlight), with("FAKE_ROLLUP_2=" + rollupOf(gateRun("COMPLETED", "SUCCESS", earlier), gateRun("QUEUED", "", ""))), "", "in flight"},
		"a run cancelled before it started":   {prs(inFlight), with("FAKE_ROLLUP_2=" + rollupOf(gateRun("COMPLETED", "CANCELLED", "0001-01-01T00:00:00Z"), gateRun("IN_PROGRESS", "", running))), "", "in flight"},
		"a concluded re-run supersedes":       {prs(inFlight), with("FAKE_ROLLUP_2=" + rollupOf(gateRun("IN_PROGRESS", "", earlier), gateRun("COMPLETED", "FAILURE", later))), updateOne, ""},
		"only the gate counts": {prs(inFlight), with("FAKE_ROLLUP_2=" + rollupOf(gateRun("COMPLETED", "SUCCESS", running),
			`{"__typename":"StatusContext","context":"`+repospec.LyditeReferralContext+`","state":"PENDING"}`,
			`{"__typename":"StatusContext","context":"vendor/scan","state":"PENDING"}`,
			`{"__typename":"CheckRun","name":"lint","status":"IN_PROGRESS","conclusion":""}`)), updateOne, ""},
		"an unfinished gate with every other check passed": {prs(inFlight), with("FAKE_ROLLUP_2=" + rollupOf(gateRun("IN_PROGRESS", "", running),
			`{"__typename":"CheckRun","name":"lint","status":"COMPLETED","conclusion":"SUCCESS"}`)), "", "in flight"},
		"the head is an hour old":          {prs(inFlight), with("FAKE_DATE_sha2=" + mergeStepAgo(61*time.Minute)), updateOne, "::warning::"},
		"the head is just under one":       {prs(inFlight), with("FAKE_DATE_sha2=" + mergeStepAgo(59*time.Minute)), "", "in flight"},
		"the candidate is behind":          {prs(inFlight), with("FAKE_BEHIND_sha2=1"), updateOne, ""},
		"a major bump":                     {prs(prInState(2, "bump bar from 1.0.0 to 2.0.0", "BLOCKED")), with(), updateOne, ""},
		"a draft":                          {prs(strings.Replace(inFlight, `"isDraft":false`, `"isDraft":true`, 1)), with(), updateOne, ""},
		"an unparseable title":             {prs(prInState(2, "bump something unrelated", "BLOCKED")), with(), updateOne, ""},
		"the compare is unreadable":        {prs(inFlight), with("FAKE_BEHIND_sha2=fail"), "", "::warning::"},
		"the rollup is unreadable":         {prs(inFlight), with("FAKE_ROLLUP_2=fail"), "", "::warning::"},
		"the commit date is unreadable":    {prs(inFlight), with("FAKE_DATE_sha2=fail"), "", "::warning::"},
		"the second listing is unreadable": {prs(inFlight), with("FAKE_LIST_AFTER=fail"), "", "::warning::"},
		"the update goes to the listed head": {prs(inFlight), with("FAKE_ROLLUP_2="+rollupOf(gateRun("COMPLETED", "SUCCESS", running)), "FAKE_FRESH_HEADS=1=sha1b", "FAKE_BEHIND_sha1b=3"),
			"update-branch 1 expected_head_sha=sha1b token=app-token\n", ""},
		"the moved head is up to date":                  {prs(inFlight), with("FAKE_ROLLUP_2="+rollupOf(gateRun("COMPLETED", "SUCCESS", running)), "FAKE_FRESH_HEADS=1=sha1b", "FAKE_BEHIND_sha1b=0"), "", "not behind its base"},
		"the moved head is no longer eligible":          {prs(inFlight), with("FAKE_ROLLUP_2="+rollupOf(gateRun("COMPLETED", "SUCCESS", running)), "FAKE_FRESH_HEADS=1=sha1b", "FAKE_FRESH_DRAFT=1"), "", "no longer eligible"},
		"the PR became a draft with its head unchanged": {prs(inFlight), with("FAKE_ROLLUP_2="+rollupOf(gateRun("COMPLETED", "SUCCESS", running)), "FAKE_FRESH_DRAFT=1"), "", "no longer eligible"},
		"the PR closed since the listing":               {prs(inFlight), with("FAKE_ROLLUP_2="+rollupOf(gateRun("COMPLETED", "SUCCESS", running)), "FAKE_FRESH_DROP=1"), "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			calls, out, err := runMergeStep(t, tc.prs, "app-token", "minor", tc.env...)
			if err != nil {
				t.Fatalf("merge step: %v\n%s", err, out)
			}
			if calls != tc.want {
				t.Errorf("calls = %q, want %q\n%s", calls, tc.want, out)
			}
			if !strings.Contains(out, tc.wantOutput) {
				t.Errorf("output lacks %q\n%s", tc.wantOutput, out)
			}
		})
	}
}

// A merge in the run moves the base, which leaves every other PR behind, so the
// guard is judged on the listing taken after the merges: a PR that looked in
// flight before the merge no longer is.
func TestAutoMergeJudgesTheGuardAfterTheMerges(t *testing.T) {
	prs := "[" + prInState(1, "bump foo from 1.2.3 to 1.2.4", "CLEAN") + "," +
		prInState(2, "bump bar from 1.0.0 to 1.0.1", "BEHIND") + "," +
		prInState(3, "bump baz from 1.0.0 to 1.0.1", "BLOCKED") + "]"
	env := []string{"FAKE_DATE_sha3=" + mergeStepAgo(5*time.Minute)}

	calls, out, err := runMergeStep(t, prs, "app-token", "minor", env...)
	if err != nil {
		t.Fatalf("merge step: %v\n%s", err, out)
	}
	if want := "merge 1 head=sha1\n"; calls != want {
		t.Errorf("without a merge moving the base: calls = %q, want %q\n%s", calls, want, out)
	}

	calls, out, err = runMergeStep(t, prs, "app-token", "minor", append(env, "FAKE_BEHIND_AFTER_MERGE=1")...)
	if err != nil {
		t.Fatalf("merge step: %v\n%s", err, out)
	}
	if want := "merge 1 head=sha1\nupdate-branch 2 expected_head_sha=sha2 token=app-token\n"; calls != want {
		t.Errorf("after the merge moved the base: calls = %q, want %q\n%s", calls, want, out)
	}
}

// update-branch answers 202 and applies asynchronously, so a run that listed
// before an earlier update landed finds its expected head moved. In a loop that
// race is expected: it is a skip that ends this run's updates, not a failure and
// not a reason to try the next candidate.
func TestAutoMergeSkipsWhenAnUpdateFindsTheHeadMoved(t *testing.T) {
	prs := "[" + prInState(1, "bump foo from 1.2.3 to 1.2.4", "BEHIND") + "," +
		prInState(2, "bump bar from 1.0.0 to 1.0.1", "BEHIND") + "]"
	calls, out, err := runMergeStep(t, prs, "app-token", "minor", "FAKE_MOVED_UPDATES=1")
	if err != nil {
		t.Fatalf("a moved head failed the job: %v\n%s", err, out)
	}
	if want := "update-branch 1 expected_head_sha=sha1 token=app-token\n"; calls != want {
		t.Errorf("calls = %q, want %q\n%s", calls, want, out)
	}
	if !strings.Contains(out, "moved") || strings.Contains(out, "FAILED") {
		t.Errorf("a moved head is not logged as a skip:\n%s", out)
	}
}

func autoMergeTriggers(t *testing.T, content []byte) map[string]any {
	t.Helper()
	var wf struct {
		On map[string]any `yaml:"on"`
	}
	if err := yaml.Unmarshal(content, &wf); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, content)
	}
	return wf.On
}

// The job re-enters when gt CI completes on a Dependabot branch, which is what
// turns one update per run into a loop. Without the App nothing can push an
// update that starts CI, and without gt CI there is no completion to wait for,
// so the trigger would add runs and no loop.
func TestAutoMergeReentersWhenDependabotCICompletes(t *testing.T) {
	on := autoMergeTriggers(t, renderAutoMerge(t, nil, "o", "r"))
	run, ok := on["workflow_run"].(map[string]any)
	if !ok {
		t.Fatalf("no workflow_run trigger: %#v", on)
	}
	for key, want := range map[string][]any{
		"workflows": {"gt CI"},
		"types":     {"completed"},
		"branches":  {"dependabot/**"},
	} {
		if got, _ := run[key].([]any); !reflect.DeepEqual(got, want) {
			t.Errorf("workflow_run.%s = %#v, want %#v", key, run[key], want)
		}
	}
	for _, kept := range []string{"schedule", "workflow_dispatch"} {
		if _, ok := on[kept]; !ok {
			t.Errorf("the %s trigger is not rendered; it starts the run when no CI completion does", kept)
		}
	}
	if _, ok := on["push"]; ok {
		t.Error("the job is triggered by a push")
	}

	job := parseAutoMerge(t, renderAutoMerge(t, nil, "o", "r"))
	// A bare comparison is false on schedule and workflow_dispatch, which would
	// skip the recovery run.
	want := "github.event_name != 'workflow_run' || github.event.workflow_run.head_repository.full_name == github.repository"
	if job.If != want {
		t.Errorf("job if = %q, want %q", job.If, want)
	}

	for name, mutate := range map[string]func(*repospec.Spec){
		"without an App": func(s *repospec.Spec) { s.GTBotApp = nil },
		"without gt CI":  func(s *repospec.Spec) { s.Pipeline.CI.Enabled = false },
	} {
		content := renderAutoMerge(t, mutate, "o", "r")
		if _, ok := autoMergeTriggers(t, content)["workflow_run"]; ok {
			t.Errorf("%s: the workflow_run trigger is rendered", name)
		}
		if got := parseAutoMerge(t, content).If; got != "" {
			t.Errorf("%s: job if = %q, want none", name, got)
		}
	}
}

// The trigger names the workflow by its display name, which nothing ties to the
// file that sets it.
func TestAutoMergeTriggerNamesTheOrchestrationWorkflow(t *testing.T) {
	spec := repospec.Default()
	spec.Files = repospec.FileKeys
	spec.DependabotAutoMerge.Enabled = true
	spec.GTBotApp = &repospec.GTBotApp{ClientID: "Iv-test", ID: 4242}
	files := renderMap(t, testInput(spec))
	var ci struct {
		Name string `yaml:"name"`
	}
	if err := yaml.Unmarshal(files[".github/workflows/ci-orchestration.yml"], &ci); err != nil {
		t.Fatal(err)
	}
	run, _ := autoMergeTriggers(t, files[autoMergePath])["workflow_run"].(map[string]any)
	if got, _ := run["workflows"].([]any); !reflect.DeepEqual(got, []any{ci.Name}) {
		t.Errorf("the trigger waits for %#v, but the orchestration workflow is named %q", got, ci.Name)
	}
}

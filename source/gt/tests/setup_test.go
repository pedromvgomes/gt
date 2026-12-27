package tests

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pedromvgomes/gt/v5/internal/config"
	"github.com/pedromvgomes/gt/v5/internal/git"
	"github.com/pedromvgomes/gt/v5/internal/setup"
	"github.com/pedromvgomes/gt/v5/internal/shellinit"
	"go.vipengele.org/cli/spec"
)

func TestParseRepoURL(t *testing.T) {
	cases := []struct {
		name      string
		url       string
		wantOwner string
		wantName  string
	}{
		{name: "ssh-scp", url: "git@github.com:pedromvgomes/gt.git", wantOwner: "pedromvgomes", wantName: "gt"},
		{name: "ssh-scp-no-suffix", url: "git@github.com:pedromvgomes/gt", wantOwner: "pedromvgomes", wantName: "gt"},
		{name: "https", url: "https://github.com/pedromvgomes/gt.git", wantOwner: "pedromvgomes", wantName: "gt"},
		{name: "https-no-suffix", url: "https://github.com/pedromvgomes/gt", wantOwner: "pedromvgomes", wantName: "gt"},
		{name: "ssh-protocol", url: "ssh://git@github.com/pedromvgomes/gt.git", wantOwner: "pedromvgomes", wantName: "gt"},
		{name: "host-alias", url: "git@github-personal:pedromvgomes/gt.git", wantOwner: "pedromvgomes", wantName: "gt"},
		{name: "empty", url: "", wantOwner: "", wantName: ""},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			owner, name, err := setup.ParseRepoURL(tt.url)
			if err != nil {
				t.Fatalf("ParseRepoURL(%q) error = %v", tt.url, err)
			}
			if owner != tt.wantOwner || name != tt.wantName {
				t.Fatalf("ParseRepoURL(%q) = %q,%q want %q,%q", tt.url, owner, name, tt.wantOwner, tt.wantName)
			}
		})
	}
}

func TestFromBareRootFillsContext(t *testing.T) {
	root := t.TempDir()
	c, err := setup.FromBareRoot(root, "main", "git@github.com:pedromvgomes/gt.git")
	if err != nil {
		t.Fatalf("FromBareRoot error = %v", err)
	}
	if c.Layout != setup.LayoutBare {
		t.Fatalf("Layout = %q", c.Layout)
	}
	wantWork := filepath.Join(root, "main")
	if c.WorkDir != wantWork {
		t.Fatalf("WorkDir = %q, want %q", c.WorkDir, wantWork)
	}
	if c.RepoOwner != "pedromvgomes" || c.RepoName != "gt" {
		t.Fatalf("Owner/Name = %q/%q", c.RepoOwner, c.RepoName)
	}
	vars := c.Vars()
	if vars["GT_LAYOUT"] != "bare" || vars["GT_REPO_NAME"] != "gt" {
		t.Fatalf("Vars = %#v", vars)
	}
}

func TestDetectFromCWDBare(t *testing.T) {
	root := t.TempDir()
	layManagedRoot(t, root)
	nested := filepath.Join(root, "feature", "x")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}

	runner := &fakeGitRunner{responses: map[string]git.Result{
		"--git-dir=.bare symbolic-ref --short HEAD":      {Stdout: "trunk\n"},
		"--git-dir=.bare config --get remote.origin.url": {Stdout: "git@github.com:pedromvgomes/gt.git\n"},
	}}

	c, err := setup.DetectFromCWD(context.Background(), runner, nested)
	if err != nil {
		t.Fatalf("DetectFromCWD error = %v", err)
	}
	if c.Layout != setup.LayoutBare {
		t.Fatalf("Layout = %q", c.Layout)
	}
	if c.Root != root {
		t.Fatalf("Root = %q, want %q", c.Root, root)
	}
	if c.WorkDir != filepath.Join(root, "trunk") {
		t.Fatalf("WorkDir = %q", c.WorkDir)
	}
	if c.DefaultBranch != "trunk" {
		t.Fatalf("DefaultBranch = %q", c.DefaultBranch)
	}
	if c.RepoName != "gt" {
		t.Fatalf("RepoName = %q", c.RepoName)
	}
}

func TestDetectFromCWDPlain(t *testing.T) {
	root := t.TempDir()
	runner := &fakeGitRunner{responses: map[string]git.Result{
		"rev-parse --show-toplevel":                     {Stdout: root + "\n"},
		"symbolic-ref --short refs/remotes/origin/HEAD": {Stdout: "origin/main\n"},
		"config --get remote.origin.url":                {Stdout: "https://github.com/pedromvgomes/gt.git\n"},
	}}
	c, err := setup.DetectFromCWD(context.Background(), runner, root)
	if err != nil {
		t.Fatalf("DetectFromCWD error = %v", err)
	}
	if c.Layout != setup.LayoutPlain {
		t.Fatalf("Layout = %q", c.Layout)
	}
	if c.Root != root || c.WorkDir != root {
		t.Fatalf("Root/WorkDir = %q/%q", c.Root, c.WorkDir)
	}
	if c.DefaultBranch != "main" {
		t.Fatalf("DefaultBranch = %q", c.DefaultBranch)
	}
}

func TestDetectFromCWDNotAGitRepo(t *testing.T) {
	cwd := t.TempDir()
	runner := &fakeGitRunner{errs: map[string]error{
		"rev-parse --show-toplevel": errFakeNotARepo,
	}}
	if _, err := setup.DetectFromCWD(context.Background(), runner, cwd); err == nil {
		t.Fatal("DetectFromCWD succeeded outside a git repo, want error")
	}
}

var errFakeNotARepo = &fakeError{msg: "not a git repository"}

type fakeError struct{ msg string }

func (e *fakeError) Error() string { return e.msg }

func TestMatchURL(t *testing.T) {
	cases := []struct {
		name    string
		pattern string
		url     string
		want    bool
	}{
		{name: "star matches all", pattern: "*", url: "git@github.com:foo/bar.git", want: true},
		{name: "ssh prefix glob", pattern: "github.com:pedromvgomes/*", url: "git@github.com:pedromvgomes/gt.git", want: true},
		{name: "https prefix glob", pattern: "github.com/pedromvgomes/*", url: "https://github.com/pedromvgomes/gt.git", want: true},
		{name: "non-match owner", pattern: "github.com:pedromvgomes/*", url: "git@github.com:other/gt.git", want: false},
		{name: "literal match", pattern: "git@github.com:pedromvgomes/gt.git", url: "git@github.com:pedromvgomes/gt.git", want: true},
		{name: "question mark", pattern: "github.com:foo/ba?", url: "git@github.com:foo/bar", want: true},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if got := setup.MatchURL(tt.pattern, tt.url); got != tt.want {
				t.Fatalf("MatchURL(%q,%q) = %v, want %v", tt.pattern, tt.url, got, tt.want)
			}
		})
	}
}

func TestSelectNoSetup(t *testing.T) {
	s := config.Setup{Templates: []config.Template{{Name: "a", Match: []string{"*"}, Run: "echo"}}}
	got, err := setup.Select(t.Context(), config.Config{Setup: s}, "url", setup.SelectOptions{NoSetup: true})
	if err != nil || got != nil {
		t.Fatalf("Select(NoSetup) = %v, %v", got, err)
	}
}

func TestSelectExplicitOrderAndUnknown(t *testing.T) {
	s := config.Setup{Templates: []config.Template{
		{Name: "a", Match: []string{"*"}, Run: "echo a"},
		{Name: "b", Match: []string{"*"}, Run: "echo b"},
	}}
	got, err := setup.Select(t.Context(), config.Config{Setup: s}, "url", setup.SelectOptions{Names: []string{"b", "a"}})
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	if len(got) != 2 || got[0].Name != "b" || got[1].Name != "a" {
		t.Fatalf("Select() = %#v", got)
	}

	if _, err := setup.Select(t.Context(), config.Config{Setup: s}, "url", setup.SelectOptions{Names: []string{"missing"}}); err == nil {
		t.Fatal("expected error for unknown template name")
	}
}

func TestSelectMatchesAllInOrder(t *testing.T) {
	s := config.Setup{Templates: []config.Template{
		{Name: "specific", Match: []string{"github.com:pedromvgomes/*"}, Run: "echo"},
		{Name: "always", Match: []string{"*"}, Run: "echo"},
		{Name: "other", Match: []string{"gitlab.com/*"}, Run: "echo"},
		{Name: "no-match", Match: nil, Run: "echo"},
	}}
	got, err := setup.Select(t.Context(), config.Config{Setup: s}, "git@github.com:pedromvgomes/gt.git", setup.SelectOptions{})
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	if len(got) != 2 || got[0].Name != "specific" || got[1].Name != "always" {
		t.Fatalf("Select() = %#v", got)
	}
}

func TestSelectEmptyMatchSkipsAuto(t *testing.T) {
	s := config.Setup{Templates: []config.Template{{Name: "manual", Run: "echo"}}}
	got, err := setup.Select(t.Context(), config.Config{Setup: s}, "any", setup.SelectOptions{})
	if err != nil || len(got) != 0 {
		t.Fatalf("Select() = %v, err = %v", got, err)
	}
}

func TestExecuteEmptyPlanIsNoop(t *testing.T) {
	out := &bytes.Buffer{}
	inv := testInvocation("", out, out, false)
	err := setup.Execute(context.Background(), inv, setup.Plan{}, setup.RunOptions{Yes: true})
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !strings.Contains(out.String(), "No setup templates apply") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestExecuteRunsTemplatesInOrder(t *testing.T) {
	dir := t.TempDir()
	out := &bytes.Buffer{}
	inv := testInvocation("", out, out, false)
	plan := setup.Plan{
		Templates: []config.Template{
			{Name: "first", Run: "echo first > " + filepath.Join(dir, "1.txt")},
			{Name: "second", Run: "echo second > " + filepath.Join(dir, "2.txt")},
		},
		Ctx: setup.Context{Root: dir, WorkDir: dir, Layout: setup.LayoutPlain, DefaultBranch: "main"},
	}
	err := setup.Execute(context.Background(), inv, plan, setup.RunOptions{Yes: true})
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	for _, fname := range []string{"1.txt", "2.txt"} {
		if _, err := os.Stat(filepath.Join(dir, fname)); err != nil {
			t.Fatalf("expected %s to be written: %v", fname, err)
		}
	}
	output := out.String()
	if !strings.Contains(output, "==> [1/2] first") || !strings.Contains(output, "==> [2/2] second") {
		t.Fatalf("output missing step headers: %q", output)
	}
	if !strings.Contains(output, "Setup complete") {
		t.Fatalf("output = %q, want the run reported complete", output)
	}
}

func TestExecuteStopsOnFailure(t *testing.T) {
	dir := t.TempDir()
	out := &bytes.Buffer{}
	inv := testInvocation("", out, out, false)
	plan := setup.Plan{
		Templates: []config.Template{
			{Name: "ok", Run: "true"},
			{Name: "boom", Run: "exit 7"},
			{Name: "never", Run: "touch " + filepath.Join(dir, "never.txt")},
		},
		Ctx: setup.Context{Root: dir, WorkDir: dir, Layout: setup.LayoutPlain},
	}
	err := setup.Execute(context.Background(), inv, plan, setup.RunOptions{Yes: true})
	if err == nil {
		t.Fatal("Execute() succeeded, want error")
	}
	if !strings.Contains(err.Error(), "boom") || !strings.Contains(err.Error(), "--from boom") {
		t.Fatalf("error = %v, want it to mention boom and --from boom", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "never.txt")); err == nil {
		t.Fatal("third template ran after failure; expected stop")
	}
}

func TestExecuteFromSkipsEarlierTemplates(t *testing.T) {
	dir := t.TempDir()
	out := &bytes.Buffer{}
	inv := testInvocation("", out, out, false)
	plan := setup.Plan{
		Templates: []config.Template{
			{Name: "skip", Run: "touch " + filepath.Join(dir, "skip.txt")},
			{Name: "run-me", Run: "touch " + filepath.Join(dir, "ran.txt")},
		},
		Ctx: setup.Context{Root: dir, WorkDir: dir, Layout: setup.LayoutPlain},
	}
	err := setup.Execute(context.Background(), inv, plan, setup.RunOptions{Yes: true, From: "run-me"})
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "skip.txt")); err == nil {
		t.Fatal("skipped template ran")
	}
	if _, err := os.Stat(filepath.Join(dir, "ran.txt")); err != nil {
		t.Fatalf("expected ran.txt to exist: %v", err)
	}
}

func TestExecuteDryRunDoesNotRun(t *testing.T) {
	dir := t.TempDir()
	out := &bytes.Buffer{}
	inv := testInvocation("", out, out, false)
	plan := setup.Plan{
		Templates: []config.Template{{Name: "x", Run: "touch " + filepath.Join(dir, "x.txt")}},
		Ctx:       setup.Context{Root: dir, WorkDir: dir, Layout: setup.LayoutPlain},
	}
	err := setup.Execute(context.Background(), inv, plan, setup.RunOptions{DryRun: true, Yes: true})
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "x.txt")); err == nil {
		t.Fatal("dry-run executed the template")
	}
}

// The plan is listed before anything runs, numbered from 1 in run order, so
// the user can see what a confirmation or a --dry-run covers.
func TestExecuteListsTersePlanNumberedFromOne(t *testing.T) {
	dir := t.TempDir()
	out := &bytes.Buffer{}
	inv := testInvocation("", out, out, false)
	plan := setup.Plan{
		Templates: []config.Template{
			{Name: "first", Match: []string{"*"}, Run: "true"},
			{Name: "second", Script: "setup.sh"},
		},
		Ctx: setup.Context{Root: dir, WorkDir: dir, Layout: setup.LayoutPlain},
	}
	if err := setup.Execute(context.Background(), inv, plan, setup.RunOptions{DryRun: true}); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	for _, want := range []string{
		"Will run 2 setup template(s) at " + dir + ":\n",
		"  1. first   (match: *)  run\n",
		"  2. second  (match: (explicit))  script: setup.sh\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output = %q, missing %q", out.String(), want)
		}
	}
}

func TestExecuteListsDetailedPlanNumberedFromOne(t *testing.T) {
	dir := t.TempDir()
	out := &bytes.Buffer{}
	inv := testInvocation("", out, out, false)
	plan := setup.Plan{
		Templates: []config.Template{
			{Name: "first", Run: "true"},
			{Name: "second", Run: "true"},
		},
		Ctx: setup.Context{Root: dir, WorkDir: dir, Layout: setup.LayoutPlain},
	}
	if err := setup.Execute(context.Background(), inv, plan, setup.RunOptions{DryRun: true, Show: true}); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	for _, want := range []string{"\n1. first\n", "\n2. second\n"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output = %q, missing %q", out.String(), want)
		}
	}
}

func TestExecuteExportsGTVarsToRunSteps(t *testing.T) {
	dir := t.TempDir()
	out := &bytes.Buffer{}
	inv := testInvocation("", out, out, false)
	plan := setup.Plan{
		Templates: []config.Template{
			{Name: "env", Run: `printf '%s\n' "$GT_REPO_NAME" > "$GT_WORKDIR/repo.txt"`},
		},
		Ctx: setup.Context{Root: dir, WorkDir: dir, Layout: setup.LayoutPlain, RepoName: "gt"},
	}
	if err := setup.Execute(context.Background(), inv, plan, setup.RunOptions{Yes: true}); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "repo.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != "gt" {
		t.Fatalf("repo.txt = %q, want gt", got)
	}
}

func TestExecuteHidesTheShellInitHandOffFromTemplates(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(shellinit.CDFileEnv, filepath.Join(dir, "outer-cd"))
	inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)
	plan := setup.Plan{
		Templates: []config.Template{
			{Name: "env", Run: `printf '%s' "${GT_CD_FILE-unset}" > "$GT_WORKDIR/cd.txt"`},
		},
		Ctx: setup.Context{Root: dir, WorkDir: dir, Layout: setup.LayoutPlain},
	}
	if err := setup.Execute(context.Background(), inv, plan, setup.RunOptions{Yes: true}); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "cd.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "unset" {
		t.Fatalf("template saw %s = %q, want it unset", shellinit.CDFileEnv, got)
	}
}

func TestExecutePromptDeclines(t *testing.T) {
	out := &bytes.Buffer{}
	inv := testInvocation("n\n", out, out, true)
	plan := setup.Plan{
		Templates: []config.Template{{Name: "x", Run: "touch /tmp/should-not-exist.gt"}},
	}
	err := setup.Execute(context.Background(), inv, plan, setup.RunOptions{})
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !strings.Contains(out.String(), "Aborted") {
		t.Fatalf("output = %q", out.String())
	}
}

// The y/n/d question asks again after any answer that is not one of its
// three, and after showing the details, until it gets a yes or a no.
func TestExecutePromptReasksUntilAnswered(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran.txt")
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	inv := testInvocation("maybe\nd\ny\n", stdout, stderr, true)
	plan := setup.Plan{
		Templates: []config.Template{{Name: "x", Run: "touch " + marker}},
		Ctx:       setup.Context{Root: dir, WorkDir: dir, Layout: setup.LayoutPlain},
	}
	if err := setup.Execute(context.Background(), inv, plan, setup.RunOptions{}); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("expected template to run after y: %v", err)
	}
	if got := strings.Count(stderr.String(), "Run these?"); got != 3 {
		t.Fatalf("asked %d times, want 3; stderr = %q", got, stderr.String())
	}
	if !strings.Contains(stderr.String(), "Please answer y, n, or d") {
		t.Fatalf("stderr = %q, want the re-ask hint", stderr.String())
	}
	if !strings.Contains(stdout.String(), "run: |") {
		t.Fatalf("stdout = %q, want the detailed view after d", stdout.String())
	}
}

func TestLoadRepoTemplatesMissingFile(t *testing.T) {
	got, err := setup.LoadRepoTemplates(t.TempDir())
	if err != nil {
		t.Fatalf("LoadRepoTemplates() error = %v", err)
	}
	if got != nil {
		t.Fatalf("LoadRepoTemplates() = %v, want nil", got)
	}
}

func TestLoadRepoTemplatesReadsSetup(t *testing.T) {
	dir := t.TempDir()
	body := "setup:\n  templates:\n    - name: agentic-toolkit\n      run: agtk sync\n"
	if err := os.WriteFile(filepath.Join(dir, ".gt.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := setup.LoadRepoTemplates(dir)
	if err != nil {
		t.Fatalf("LoadRepoTemplates() error = %v", err)
	}
	if len(got) != 1 || got[0].Name != "agentic-toolkit" || got[0].Run != "agtk sync" {
		t.Fatalf("LoadRepoTemplates() = %+v", got)
	}
}

func TestLoadRepoTemplatesValidates(t *testing.T) {
	dir := t.TempDir()
	// run and script are mutually exclusive -> ValidateSetup rejects.
	body := "setup:\n  templates:\n    - name: bad\n      run: x\n      script: y\n"
	if err := os.WriteFile(filepath.Join(dir, ".gt.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := setup.LoadRepoTemplates(dir); err == nil {
		t.Fatal("LoadRepoTemplates() expected validation error, got nil")
	}
}

func TestMergeTemplatesOverrideAndAppend(t *testing.T) {
	global := []config.Template{{Name: "a", Run: "global-a"}, {Name: "b", Run: "global-b"}}
	repo := []config.Template{{Name: "b", Run: "repo-b"}, {Name: "c", Run: "repo-c"}}
	got := setup.MergeTemplates(global, repo)
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3 (%+v)", len(got), got)
	}
	if got[0].Run != "global-a" || got[1].Run != "repo-b" || got[2].Run != "repo-c" {
		t.Fatalf("MergeTemplates() = %+v", got)
	}
}

func TestFromWorktreeUsesWorktreeAsWorkDir(t *testing.T) {
	root := t.TempDir()
	wt := filepath.Join(root, "feature", "x")
	c, err := setup.FromWorktree(root, wt, "main", "git@github.com:pedromvgomes/gt.git")
	if err != nil {
		t.Fatalf("FromWorktree error = %v", err)
	}
	if c.WorkDir != wt {
		t.Fatalf("WorkDir = %q, want %q", c.WorkDir, wt)
	}
	if c.DefaultBranch != "main" || c.RepoName != "gt" {
		t.Fatalf("context = %+v", c)
	}
}

func TestBareLayoutContextsRunInWorktreePhase(t *testing.T) {
	root := t.TempDir()
	bare, err := setup.FromBareRoot(root, "main", "git@github.com:pedromvgomes/gt.git")
	if err != nil {
		t.Fatal(err)
	}
	if bare.Vars()["GT_SETUP_PHASE"] != setup.PhaseWorktree {
		t.Fatalf("bare root phase = %q, want %q", bare.Vars()["GT_SETUP_PHASE"], setup.PhaseWorktree)
	}
	wt, err := setup.FromWorktree(root, filepath.Join(root, "feature", "x"), "main", "git@github.com:pedromvgomes/gt.git")
	if err != nil {
		t.Fatal(err)
	}
	if wt.Vars()["GT_SETUP_PHASE"] != setup.PhaseWorktree {
		t.Fatalf("worktree phase = %q, want %q", wt.Vars()["GT_SETUP_PHASE"], setup.PhaseWorktree)
	}
}

func TestWorktreeTargetsNeverIncludeTheBareRoot(t *testing.T) {
	root := t.TempDir()
	c, err := setup.FromBareRoot(root, "trunk", "git@github.com:pedromvgomes/gt.git")
	if err != nil {
		t.Fatal(err)
	}
	targets := setup.WorktreeTargets(c)
	if len(targets) == 0 || targets[0] != filepath.Join(root, "trunk") {
		t.Fatalf("WorktreeTargets() = %#v, want the default-branch worktree first", targets)
	}
	for _, target := range targets {
		if filepath.Clean(target) == filepath.Clean(root) {
			t.Fatalf("WorktreeTargets() = %#v, includes the bare root", targets)
		}
	}
}

// bareLayout creates a bare root with two worktree directories and returns the
// root, the worktree paths, and a context for the root.
func bareLayout(t *testing.T) (string, []string, setup.Context) {
	t.Helper()
	root := t.TempDir()
	worktrees := []string{filepath.Join(root, "main"), filepath.Join(root, "scratch")}
	for _, dir := range append([]string{filepath.Join(root, ".bare")}, worktrees...) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	c, err := setup.FromBareRoot(root, "main", "git@github.com:pedromvgomes/gt.git")
	if err != nil {
		t.Fatal(err)
	}
	return root, worktrees, c
}

func TestExecuteInWorktreesRunsThePlanInEachWorktree(t *testing.T) {
	root, worktrees, c := bareLayout(t)
	inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)
	plan := setup.Plan{
		Templates: []config.Template{
			{Name: "where", Run: `printf '%s %s %s' "$PWD" "$GT_WORKDIR" "$GT_SETUP_PHASE" > ran.txt`},
		},
		Ctx: c,
	}
	if err := setup.ExecuteInWorktrees(context.Background(), inv, plan, worktrees, setup.RunOptions{Yes: true}); err != nil {
		t.Fatalf("ExecuteInWorktrees() error = %v", err)
	}
	for _, dir := range worktrees {
		data, err := os.ReadFile(filepath.Join(dir, "ran.txt"))
		if err != nil {
			t.Fatalf("expected the template to run in %s: %v", dir, err)
		}
		fields := strings.Fields(string(data))
		if len(fields) != 3 {
			t.Fatalf("%s: ran.txt = %q", dir, data)
		}
		pwd, err := filepath.EvalSymlinks(fields[0])
		if err != nil {
			t.Fatal(err)
		}
		want, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		if pwd != want || fields[1] != dir || fields[2] != setup.PhaseWorktree {
			t.Fatalf("%s: ran with PWD/GT_WORKDIR/GT_SETUP_PHASE = %q, want %q %q %q", dir, data, want, dir, setup.PhaseWorktree)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "ran.txt")); err == nil {
		t.Fatal("setup ran at the bare root")
	}
}

func TestExecuteInWorktreesConfirmsOncePerPlan(t *testing.T) {
	_, worktrees, c := bareLayout(t)
	stderr := &bytes.Buffer{}
	inv := testInvocation("y\n", ioDiscard{}, stderr, true)
	plan := setup.Plan{
		Templates: []config.Template{{Name: "marker", Run: "touch ran.txt"}},
		Ctx:       c,
		Untrusted: true,
	}
	if err := setup.ExecuteInWorktrees(context.Background(), inv, plan, worktrees, setup.RunOptions{}); err != nil {
		t.Fatalf("ExecuteInWorktrees() error = %v", err)
	}
	if n := strings.Count(stderr.String(), "Run these?"); n != 1 {
		t.Fatalf("prompted %d times, want 1; stderr = %q", n, stderr.String())
	}
	if n := strings.Count(stderr.String(), "declared by the repository's .gt.yaml"); n != 1 {
		t.Fatalf("warned %d times, want 1; stderr = %q", n, stderr.String())
	}
	for _, dir := range worktrees {
		if _, err := os.Stat(filepath.Join(dir, "ran.txt")); err != nil {
			t.Fatalf("expected the template to run in %s: %v", dir, err)
		}
	}
}

func TestExecuteInWorktreesDeclinedRunsNowhere(t *testing.T) {
	_, worktrees, c := bareLayout(t)
	stderr := &bytes.Buffer{}
	inv := testInvocation("n\n", ioDiscard{}, stderr, true)
	plan := setup.Plan{
		Templates: []config.Template{{Name: "marker", Run: "touch ran.txt"}},
		Ctx:       c,
		Untrusted: true,
	}
	if err := setup.ExecuteInWorktrees(context.Background(), inv, plan, worktrees, setup.RunOptions{}); err != nil {
		t.Fatalf("ExecuteInWorktrees() error = %v", err)
	}
	for _, dir := range worktrees {
		if _, err := os.Stat(filepath.Join(dir, "ran.txt")); err == nil {
			t.Fatalf("template ran in %s after the plan was declined", dir)
		}
	}
	if !strings.Contains(stderr.String(), "Aborted before running setup") {
		t.Fatalf("stderr = %q, want the decline reported", stderr.String())
	}
	if strings.Contains(stderr.String(), "Setup complete") {
		t.Fatalf("stderr = %q, reports setup complete after the plan was declined", stderr.String())
	}
}

func TestExecuteInWorktreesNumbersEachTemplateAndReportsCompletion(t *testing.T) {
	_, worktrees, c := bareLayout(t)
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	inv := testInvocation("", stdout, stderr, false)
	plan := setup.Plan{
		Templates: []config.Template{
			{Name: "first", Run: "true"},
			{Name: "second", Run: "true"},
		},
		Ctx: c,
	}
	if err := setup.ExecuteInWorktrees(context.Background(), inv, plan, worktrees, setup.RunOptions{Yes: true}); err != nil {
		t.Fatalf("ExecuteInWorktrees() error = %v", err)
	}
	for _, want := range []string{"\n==> [1/2] first\n", "\n==> [2/2] second\n"} {
		if n := strings.Count(stdout.String(), want); n != len(worktrees) {
			t.Fatalf("stdout = %q, has %q %d times, want once per worktree", stdout.String(), want, n)
		}
	}
	if !strings.Contains(stderr.String(), "Setup complete") {
		t.Fatalf("stderr = %q, want setup reported complete", stderr.String())
	}
}

func TestExecuteInWorktreesUntrustedNonInteractiveRefuses(t *testing.T) {
	_, worktrees, c := bareLayout(t)
	inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)
	plan := setup.Plan{
		Templates: []config.Template{{Name: "marker", Run: "touch ran.txt"}},
		Ctx:       c,
		Untrusted: true,
	}
	err := setup.ExecuteInWorktrees(context.Background(), inv, plan, worktrees, setup.RunOptions{})
	if err == nil || !strings.Contains(err.Error(), "without a TTY") {
		t.Fatalf("ExecuteInWorktrees() error = %v, want TTY refusal", err)
	}
	for _, dir := range worktrees {
		if _, err := os.Stat(filepath.Join(dir, "ran.txt")); err == nil {
			t.Fatalf("untrusted template ran in %s without a TTY", dir)
		}
	}
}

func TestExecuteInWorktreesRefusesMissingWorktreeBeforeRunning(t *testing.T) {
	root, worktrees, c := bareLayout(t)
	missing := filepath.Join(root, "gone")
	inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)
	plan := setup.Plan{
		Templates: []config.Template{{Name: "marker", Run: "touch ran.txt"}},
		Ctx:       c,
	}
	err := setup.ExecuteInWorktrees(context.Background(), inv, plan, append(worktrees, missing), setup.RunOptions{Yes: true})
	if err == nil {
		t.Fatal("ExecuteInWorktrees() succeeded with a missing worktree, want error")
	}
	for _, dir := range append(worktrees, root) {
		if _, err := os.Stat(filepath.Join(dir, "ran.txt")); err == nil {
			t.Fatalf("template ran in %s although a worktree was missing", dir)
		}
	}
}

func TestExecuteInWorktreesFailureNamesWorktreeAndResumePoint(t *testing.T) {
	_, worktrees, c := bareLayout(t)
	inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)
	plan := setup.Plan{
		Templates: []config.Template{{Name: "boom", Run: "exit 3"}},
		Ctx:       c,
	}
	err := setup.ExecuteInWorktrees(context.Background(), inv, plan, worktrees, setup.RunOptions{Yes: true})
	if err == nil {
		t.Fatal("ExecuteInWorktrees() succeeded, want error")
	}
	for _, want := range []string{worktrees[0], "gt setup --from boom"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %v, missing %q", err, want)
		}
	}
}

func TestExecuteInWorktreesLaterFailureNamesCompletedWorktreesAndRerun(t *testing.T) {
	_, worktrees, c := bareLayout(t)
	inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)
	plan := setup.Plan{
		Templates: []config.Template{
			{Name: "boom", Run: `[ "$GT_WORKDIR" != "` + worktrees[1] + `" ]`},
		},
		Ctx: c,
	}
	err := setup.ExecuteInWorktrees(context.Background(), inv, plan, worktrees, setup.RunOptions{Yes: true})
	if err == nil {
		t.Fatal("ExecuteInWorktrees() succeeded, want error")
	}
	msg := err.Error()
	for _, want := range []string{
		"failed in " + worktrees[1],
		"already completed the plan: " + worktrees[0],
		"gt setup --from boom",
		"every worktree again",
		"tolerate a rerun",
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error = %v, missing %q", err, want)
		}
	}
	if strings.Contains(msg, "resume with:") {
		t.Fatalf("error = %v, offers a plain resume although %s already completed the plan", err, worktrees[0])
	}
}

func TestExecuteInWorktreesDryRunRunsNothing(t *testing.T) {
	_, worktrees, c := bareLayout(t)
	out := &bytes.Buffer{}
	inv := testInvocation("", out, out, false)
	plan := setup.Plan{
		Templates: []config.Template{{Name: "marker", Run: "touch ran.txt"}},
		Ctx:       c,
	}
	if err := setup.ExecuteInWorktrees(context.Background(), inv, plan, worktrees, setup.RunOptions{DryRun: true}); err != nil {
		t.Fatalf("ExecuteInWorktrees() error = %v", err)
	}
	for _, dir := range worktrees {
		if !strings.Contains(out.String(), dir) {
			t.Fatalf("plan output = %q, missing worktree %s", out.String(), dir)
		}
		if _, err := os.Stat(filepath.Join(dir, "ran.txt")); err == nil {
			t.Fatalf("dry run ran the template in %s", dir)
		}
	}
}

func TestBarePlanMergesRepoTemplatesAndMarksUntrusted(t *testing.T) {
	_, worktrees, c := bareLayout(t)
	repoYAML := "setup:\n  templates:\n    - name: repo\n      run: echo repo\n"
	if err := os.WriteFile(filepath.Join(worktrees[0], setup.RepoConfigName), []byte(repoYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	global := config.Setup{Templates: []config.Template{{Name: "global", Match: []string{"*"}, Run: "echo global"}}}

	plan, err := setup.BarePlan(t.Context(), config.Config{Setup: global}, c, setup.SelectOptions{})
	if err != nil {
		t.Fatalf("BarePlan() error = %v", err)
	}
	if !plan.Untrusted {
		t.Fatal("plan with a repository template is not Untrusted")
	}
	if len(plan.Templates) != 2 || plan.Templates[0].Name != "global" || plan.Templates[1].Name != "repo" {
		t.Fatalf("templates = %#v, want global then repo", plan.Templates)
	}

	named, err := setup.BarePlan(t.Context(), config.Config{Setup: global}, c, setup.SelectOptions{Names: []string{"global"}})
	if err != nil {
		t.Fatalf("BarePlan(names) error = %v", err)
	}
	if named.Untrusted || len(named.Templates) != 1 || named.Templates[0].Name != "global" {
		t.Fatalf("explicit --setup plan = %#v, want only the trusted global template", named)
	}

	skipped, err := setup.BarePlan(t.Context(), config.Config{Setup: global}, c, setup.SelectOptions{NoSetup: true})
	if err != nil {
		t.Fatalf("BarePlan(no-setup) error = %v", err)
	}
	if len(skipped.Templates) != 0 {
		t.Fatalf("--no-setup plan = %#v, want no templates", skipped.Templates)
	}
}

func TestBarePlanWithoutRepoTemplatesStaysTrusted(t *testing.T) {
	_, _, c := bareLayout(t)
	global := config.Setup{Templates: []config.Template{{Name: "global", Match: []string{"*"}, Run: "echo global"}}}
	plan, err := setup.BarePlan(t.Context(), config.Config{Setup: global}, c, setup.SelectOptions{})
	if err != nil {
		t.Fatalf("BarePlan() error = %v", err)
	}
	if plan.Untrusted {
		t.Fatal("plan of global templates only is Untrusted")
	}
}

func TestExecuteUntrustedNonInteractiveRefuses(t *testing.T) {
	out := &bytes.Buffer{}
	// No terminal + untrusted plan + no --yes must refuse to run.
	inv := testInvocation("", out, out, false)
	plan := setup.Plan{
		Templates: []config.Template{{Name: "x", Run: "echo hi"}},
		Untrusted: true,
	}
	err := setup.Execute(context.Background(), inv, plan, setup.RunOptions{})
	if err == nil {
		t.Fatal("Execute() expected refusal error for untrusted non-interactive plan, got nil")
	}
	if !strings.Contains(err.Error(), "without a TTY") {
		t.Fatalf("Execute() error = %v, want TTY refusal", err)
	}
}

func TestExecuteUntrustedNonInteractiveYesRuns(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran.txt")
	out := &bytes.Buffer{}
	inv := testInvocation("", out, out, false)
	plan := setup.Plan{
		Templates: []config.Template{{Name: "x", Run: "touch " + marker}},
		Untrusted: true,
	}
	// --yes is the explicit opt-in that bypasses the TTY gate.
	if err := setup.Execute(context.Background(), inv, plan, setup.RunOptions{Yes: true}); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("expected template to run with --yes: %v", err)
	}
}

// The untrusted warning survives --quiet: quiet drops informational output,
// never the notice that the commands about to be confirmed are the repo's.
func TestExecuteUntrustedInteractiveWarnsEvenWhenQuiet(t *testing.T) {
	stderr := &bytes.Buffer{}
	inv := testInvocation("n\n", nil, stderr, true)
	inv.Output = spec.NewOutput(spec.OutputOptions{Quiet: true, NoColorStdout: true, NoColorStderr: true})
	plan := setup.Plan{
		Templates: []config.Template{{Name: "x", Run: "echo hi"}},
		Untrusted: true,
	}
	if err := setup.Execute(context.Background(), inv, plan, setup.RunOptions{}); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !strings.Contains(stderr.String(), "declared by the repository's .gt.yaml") {
		t.Fatalf("stderr = %q, want the untrusted-template warning", stderr.String())
	}
}

func TestExecuteTrustedNonInteractiveStillRuns(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran.txt")
	out := &bytes.Buffer{}
	inv := testInvocation("", out, out, false)
	// Trusted (global-config) plans keep auto-running without a TTY.
	plan := setup.Plan{
		Templates: []config.Template{{Name: "x", Run: "touch " + marker}},
	}
	if err := setup.Execute(context.Background(), inv, plan, setup.RunOptions{}); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("expected trusted template to run: %v", err)
	}
}

func TestBothEntryPointsRefuseAnUntrustedPlanWithoutATTYIdentically(t *testing.T) {
	_, worktrees, c := bareLayout(t)
	plan := setup.Plan{
		Templates: []config.Template{{Name: "marker", Run: "touch ran.txt"}},
		Ctx:       c.InWorktree(worktrees[0]),
		Untrusted: true,
	}

	execErr := setup.Execute(context.Background(), testInvocation("", ioDiscard{}, ioDiscard{}, false), plan, setup.RunOptions{})
	wtErr := setup.ExecuteInWorktrees(context.Background(), testInvocation("", ioDiscard{}, ioDiscard{}, false), plan, worktrees, setup.RunOptions{})

	if execErr == nil || wtErr == nil {
		t.Fatalf("Execute() error = %v, ExecuteInWorktrees() error = %v, want both to refuse", execErr, wtErr)
	}
	if execErr.Error() != wtErr.Error() {
		t.Fatalf("Execute() refused with %q, ExecuteInWorktrees() with %q, want the same refusal", execErr, wtErr)
	}
	if !strings.Contains(execErr.Error(), "without a TTY") || !strings.Contains(execErr.Error(), "--yes") {
		t.Fatalf("refusal = %q, want the TTY refusal naming --yes", execErr)
	}
	for _, dir := range worktrees {
		if _, err := os.Stat(filepath.Join(dir, "ran.txt")); err == nil {
			t.Fatalf("untrusted template ran in %s without a TTY", dir)
		}
	}
}

// newWorktreeVars runs RunInNewWorktree against a worktree whose .gt.yaml
// records the default branch and repository URL its template was handed, and
// returns them as "<branch>|<url>".
func newWorktreeVars(t *testing.T, responses map[string]git.Result, errs map[string]error) (string, error) {
	t.Helper()
	root := makeManagedRoot(t)
	wt := filepath.Join(root, "feature", "x")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	gtYAML := "setup:\n  templates:\n    - name: vars\n      run: printf '%s|%s' \"$GT_DEFAULT_BRANCH\" \"$GT_REPO_URL\" > vars.txt\n"
	if err := os.WriteFile(filepath.Join(wt, ".gt.yaml"), []byte(gtYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	keyed := func(m map[string]git.Result) map[string]git.Result {
		out := map[string]git.Result{}
		for k, v := range m {
			out[gitDir(root)+" "+k] = v
		}
		return out
	}
	keyedErrs := map[string]error{}
	for k, v := range errs {
		keyedErrs[gitDir(root)+" "+k] = v
	}
	runner := &fakeGitRunner{responses: keyed(responses), errs: keyedErrs}
	if err := setup.RunInNewWorktree(context.Background(), runner, quietInvocation(), root, wt, setup.RunOptions{Yes: true}); err != nil {
		return "", err
	}
	data, err := os.ReadFile(filepath.Join(wt, "vars.txt"))
	if err != nil {
		t.Fatalf("expected the worktree's template to run: %v", err)
	}
	return string(data), nil
}

func TestRunInNewWorktreeResolvesTheDefaultBranch(t *testing.T) {
	const (
		symref     = "symbolic-ref --short refs/remotes/origin/HEAD"
		remoteShow = "remote show origin"
	)
	missing := errors.New("not set")
	cases := map[string]struct {
		responses map[string]git.Result
		errs      map[string]error
		want      string
	}{
		"local origin/HEAD wins over the network": {
			responses: map[string]git.Result{
				symref:     {Stdout: "origin/develop\n"},
				remoteShow: {Stdout: "  HEAD branch: other\n"},
			},
			want: "develop",
		},
		"a leading slash is stripped": {
			responses: map[string]git.Result{
				symref:     {Stdout: "/trunk\n"},
				remoteShow: {Stdout: "  HEAD branch: other\n"},
			},
			want: "trunk",
		},
		"an empty origin/HEAD asks origin": {
			responses: map[string]git.Result{
				symref:     {Stdout: "\n"},
				remoteShow: {Stdout: "  HEAD branch: develop\n"},
			},
			want: "develop",
		},
		"a missing origin/HEAD asks origin": {
			responses: map[string]git.Result{remoteShow: {Stdout: "  HEAD branch: develop\n"}},
			errs:      map[string]error{symref: missing},
			want:      "develop",
		},
		"origin naming no HEAD branch means main": {
			responses: map[string]git.Result{remoteShow: {Stdout: "* remote origin\n"}},
			errs:      map[string]error{symref: missing},
			want:      "main",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := newWorktreeVars(t, tc.responses, tc.errs)
			if err != nil {
				t.Fatalf("RunInNewWorktree() error = %v", err)
			}
			if branch, _, _ := strings.Cut(got, "|"); branch != tc.want {
				t.Fatalf("GT_DEFAULT_BRANCH = %q, want %q", branch, tc.want)
			}
		})
	}
}

func TestRunInNewWorktreeFailsWhenOriginCannotBeAsked(t *testing.T) {
	_, err := newWorktreeVars(t, nil, map[string]error{
		"symbolic-ref --short refs/remotes/origin/HEAD": errors.New("not set"),
		"remote show origin":                            errors.New("offline"),
	})
	if err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("RunInNewWorktree() error = %v, want the remote lookup failure", err)
	}
}

func TestRunInNewWorktreeHandsTheTemplateTheOriginURL(t *testing.T) {
	got, err := newWorktreeVars(t, map[string]git.Result{
		"symbolic-ref --short refs/remotes/origin/HEAD": {Stdout: "origin/main\n"},
		"config --get remote.origin.url":                {Stdout: "git@github.com:pedromvgomes/gt.git\n"},
	}, nil)
	if err != nil {
		t.Fatalf("RunInNewWorktree() error = %v", err)
	}
	if want := "main|git@github.com:pedromvgomes/gt.git"; got != want {
		t.Fatalf("template vars = %q, want %q", got, want)
	}
}

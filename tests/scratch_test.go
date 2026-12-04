package tests

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/pedromvgomes/gt/internal/git"
	"github.com/pedromvgomes/gt/internal/scratch"
)

func TestScratchBranchPromptsForBranchAndSource(t *testing.T) {
	root := makeManagedRoot(t)
	runner := &fakeGitRunner{responses: map[string]git.Result{
		gitDirKey(root, "remote", "show", "origin"): {
			Stdout: "  HEAD branch: main\n",
		},
	}}
	var stderr bytes.Buffer
	inv := testInvocation("scratch-exp\nmain\n", ioDiscard{}, &stderr, true)

	err := scratch.Run(context.Background(), runner, inv, scratch.Options{CWD: root, Branch: true})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	want := []string{gitDir(root), "worktree", "add", "--no-track", "-b", "scratch-exp", filepath.Join(root, "scratch"), "origin/main"}
	if got := runner.calls[len(runner.calls)-1]; !reflect.DeepEqual(got, want) {
		t.Fatalf("last call = %#v, want %#v", got, want)
	}
	for _, msg := range []string{"Fetching latest from origin...", "Scratch worktree created at " + filepath.Join(root, "scratch")} {
		if !strings.Contains(stderr.String(), msg) {
			t.Fatalf("stderr = %q, missing %q", stderr.String(), msg)
		}
	}
}

func TestScratchExistingPrintsCommitAndHint(t *testing.T) {
	root := makeManagedRoot(t)
	path := filepath.Join(root, "scratch")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	runner := &fakeGitRunner{responses: map[string]git.Result{
		"-C " + path + " log -1 --format=%h %s": {Stdout: "abc123 scratch commit\n"},
	}}
	var out, stderr bytes.Buffer
	inv := testInvocation("", &out, &stderr, false)

	if err := scratch.Run(context.Background(), runner, inv, scratch.Options{CWD: root}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	got := out.String()
	for _, want := range []string{"scratch", "abc123 scratch commit", "gt scratch --reset"} {
		if !strings.Contains(got, want) {
			t.Fatalf("output = %q, missing %q", got, want)
		}
	}
	if want := "Scratch worktree already exists at " + path; !strings.Contains(stderr.String(), want) {
		t.Fatalf("stderr = %q, missing %q", stderr.String(), want)
	}
}

func TestScratchResetOnABranchChecksOutScratchFromSelectedBranch(t *testing.T) {
	root := makeManagedRoot(t)
	path := filepath.Join(root, "scratch")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	runner := &fakeGitRunner{responses: map[string]git.Result{
		gitDirKey(root, "remote", "show", "origin"): {
			Stdout: "  HEAD branch: main\n",
		},
		"-C " + path + " symbolic-ref --quiet --short HEAD": {Stdout: "scratch\n"},
	}}
	var stderr bytes.Buffer
	inv := testInvocation("develop\n", ioDiscard{}, &stderr, true)

	err := scratch.Run(context.Background(), runner, inv, scratch.Options{Reset: true, CWD: root})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	for _, msg := range []string{"Fetching latest from origin...", "Scratch reset to origin/develop"} {
		if !strings.Contains(stderr.String(), msg) {
			t.Fatalf("stderr = %q, missing %q", stderr.String(), msg)
		}
	}

	wantSuffix := [][]string{
		{gitDir(root), "show-ref", "--verify", "--quiet", "refs/remotes/origin/develop"},
		{"-C", path, "fetch", "origin"},
		{"-C", path, "checkout", "-B", "scratch", "origin/develop"},
	}
	gotSuffix := runner.calls[len(runner.calls)-3:]
	if !reflect.DeepEqual(gotSuffix, wantSuffix) {
		t.Fatalf("call suffix = %#v, want %#v", gotSuffix, wantSuffix)
	}
}

func TestScratchResetKeepsTheBranchScratchIsOn(t *testing.T) {
	root := makeManagedRoot(t)
	path := filepath.Join(root, "scratch")
	runner := &fakeGitRunner{responses: map[string]git.Result{
		gitDirKey(root, "remote", "show", "origin"): {Stdout: "  HEAD branch: main\n"},
	}}

	create := testInvocation("scratch-exp\nmain\n", ioDiscard{}, ioDiscard{}, true)
	if err := scratch.Run(context.Background(), runner, create, scratch.Options{CWD: root, Branch: true, NoSetup: true}); err != nil {
		t.Fatalf("Run(--branch) error = %v", err)
	}
	runner.responses["-C "+path+" symbolic-ref --quiet --short HEAD"] = git.Result{Stdout: "scratch-exp\n"}

	reset := testInvocation("develop\n", ioDiscard{}, ioDiscard{}, true)
	if err := scratch.Run(context.Background(), runner, reset, scratch.Options{CWD: root, Reset: true}); err != nil {
		t.Fatalf("Run(--reset) error = %v", err)
	}
	want := []string{"-C", path, "checkout", "-B", "scratch-exp", "origin/develop"}
	if got := runner.calls[len(runner.calls)-1]; !reflect.DeepEqual(got, want) {
		t.Fatalf("last call = %#v, want %#v", got, want)
	}
}

func TestScratchDeleteRemovesWorktreeAndBranch(t *testing.T) {
	root := makeManagedRoot(t)
	if err := os.Mkdir(filepath.Join(root, "scratch"), 0o755); err != nil {
		t.Fatal(err)
	}
	runner := &fakeGitRunner{}
	var stderr bytes.Buffer
	inv := testInvocation("", ioDiscard{}, &stderr, false)

	err := scratch.Run(context.Background(), runner, inv, scratch.Options{Delete: true, CWD: root})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !strings.Contains(stderr.String(), "Scratch worktree removed") {
		t.Fatalf("stderr = %q, want the removal confirmed", stderr.String())
	}

	wantSuffix := [][]string{
		{gitDir(root), "worktree", "remove", filepath.Join(root, "scratch")},
		{gitDir(root), "show-ref", "--verify", "--quiet", "refs/heads/scratch"},
		{gitDir(root), "branch", "-D", "scratch"},
	}
	gotSuffix := runner.calls[len(runner.calls)-3:]
	if !reflect.DeepEqual(gotSuffix, wantSuffix) {
		t.Fatalf("call suffix = %#v, want %#v", gotSuffix, wantSuffix)
	}
}

func TestScratchRejectsResetAndDeleteTogether(t *testing.T) {
	err := scratch.Run(context.Background(), &fakeGitRunner{}, quietInvocation(), scratch.Options{Reset: true, Delete: true, CWD: t.TempDir()})
	if err == nil {
		t.Fatal("Run() succeeded, want error")
	}
	if !strings.Contains(err.Error(), "--reset and --delete are mutually exclusive") {
		t.Fatalf("Run() error = %v, want the exclusive-flags message", err)
	}
}

func TestScratchBranchRejectsMissingRemoteSource(t *testing.T) {
	root := makeManagedRoot(t)
	runner := &fakeGitRunner{
		responses: map[string]git.Result{
			gitDirKey(root, "remote", "show", "origin"): {Stdout: "  HEAD branch: main\n"},
		},
		errs: map[string]error{
			gitDirKey(root, "show-ref", "--verify", "--quiet", "refs/remotes/origin/missing"): errors.New("missing"),
		},
	}
	inv := testInvocation("scratch\nmissing\n", ioDiscard{}, ioDiscard{}, true)

	err := scratch.Run(context.Background(), runner, inv, scratch.Options{CWD: root, Branch: true})
	if err == nil {
		t.Fatal("Run() succeeded, want error")
	}
}

func TestScratchEnsureCreatesDetachedAtOriginDefault(t *testing.T) {
	root := makeManagedRoot(t)
	runner := &fakeGitRunner{}

	created, err := scratch.Ensure(context.Background(), runner, quietInvocation(), root, "trunk")
	if err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}
	if !created {
		t.Fatal("Ensure() created = false, want true")
	}
	want := [][]string{
		{gitDir(root), "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*"},
		{gitDir(root), "fetch", "origin", "--prune"},
		{gitDir(root), "worktree", "add", "--detach", filepath.Join(root, "scratch"), "origin/trunk"},
	}
	if !reflect.DeepEqual(runner.calls, want) {
		t.Fatalf("git calls = %#v, want %#v", runner.calls, want)
	}
}

func TestScratchEnsureReportsFetchingAndCreating(t *testing.T) {
	root := makeManagedRoot(t)
	var stderr bytes.Buffer
	inv := testInvocation("", ioDiscard{}, &stderr, false)

	if _, err := scratch.Ensure(context.Background(), &fakeGitRunner{}, inv, root, "main"); err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}
	got := stderr.String()
	fetching := strings.Index(got, "Fetching latest from origin...")
	creating := strings.Index(got, "Creating scratch worktree...")
	if fetching < 0 || creating < 0 || fetching > creating {
		t.Fatalf("stderr = %q, want the fetch reported and then the creation", got)
	}
}

func TestScratchEnsureFailedFetchCreatesNothing(t *testing.T) {
	root := makeManagedRoot(t)
	runner := &fakeGitRunner{errs: map[string]error{
		gitDirKey(root, "fetch", "origin", "--prune"): errors.New("offline"),
	}}
	var stderr bytes.Buffer
	inv := testInvocation("", ioDiscard{}, &stderr, false)

	created, err := scratch.Ensure(context.Background(), runner, inv, root, "main")
	if err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("Ensure() error = %v, want the fetch failure", err)
	}
	if created {
		t.Fatal("Ensure() created = true after the fetch failed, want false")
	}
	if hasCall(runner.calls, []string{gitDir(root), "worktree", "add", "--detach", filepath.Join(root, "scratch"), "origin/main"}) {
		t.Fatalf("git calls = %#v, want no worktree added after the fetch failed", runner.calls)
	}
	if strings.Contains(stderr.String(), "Creating scratch worktree...") {
		t.Fatalf("stderr = %q, reports a creation that never happened", stderr.String())
	}
}

func TestScratchEnsureFailedWorktreeAddReportsNotCreated(t *testing.T) {
	root := makeManagedRoot(t)
	runner := &fakeGitRunner{errs: map[string]error{
		gitDirKey(root, "worktree", "add", "--detach", filepath.Join(root, "scratch"), "origin/main"): errors.New("boom"),
	}}
	inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)

	created, err := scratch.Ensure(context.Background(), runner, inv, root, "main")
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("Ensure() error = %v, want the worktree add failure", err)
	}
	if created {
		t.Fatal("Ensure() created = true after worktree add failed, want false")
	}
}

func TestScratchEnsureFetchedGoesStraightToTheWorktree(t *testing.T) {
	root := makeManagedRoot(t)
	runner := &fakeGitRunner{}
	var stderr bytes.Buffer
	inv := testInvocation("", ioDiscard{}, &stderr, false)

	created, err := scratch.EnsureFetched(context.Background(), runner, inv, root, "trunk")
	if err != nil {
		t.Fatalf("EnsureFetched() error = %v", err)
	}
	if !created {
		t.Fatal("EnsureFetched() created = false, want true")
	}
	want := [][]string{
		{gitDir(root), "worktree", "add", "--detach", filepath.Join(root, "scratch"), "origin/trunk"},
	}
	if !reflect.DeepEqual(runner.calls, want) {
		t.Fatalf("git calls = %#v, want %#v", runner.calls, want)
	}
	if got := stderr.String(); strings.Contains(got, "Fetching") || !strings.Contains(got, "Creating scratch worktree...") {
		t.Fatalf("stderr = %q, want the creation reported and no fetch", got)
	}
}

func TestScratchEnsureResolvesTheDefaultBranchFromOrigin(t *testing.T) {
	root := makeManagedRoot(t)
	runner := &fakeGitRunner{responses: map[string]git.Result{
		gitDirKey(root, "remote", "show", "origin"): {Stdout: "  HEAD branch: develop\n"},
	}}

	if _, err := scratch.Ensure(context.Background(), runner, quietInvocation(), root, ""); err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}
	want := []string{gitDir(root), "worktree", "add", "--detach", filepath.Join(root, "scratch"), "origin/develop"}
	if got := runner.calls[len(runner.calls)-1]; !reflect.DeepEqual(got, want) {
		t.Fatalf("last call = %#v, want %#v", got, want)
	}
}

func TestScratchEnsureLeavesAnExistingScratchUntouched(t *testing.T) {
	root := makeManagedRoot(t)
	if err := os.Mkdir(filepath.Join(root, "scratch"), 0o755); err != nil {
		t.Fatal(err)
	}
	runner := &fakeGitRunner{}

	for range 2 {
		created, err := scratch.Ensure(context.Background(), runner, quietInvocation(), root, "main")
		if err != nil {
			t.Fatalf("Ensure() error = %v", err)
		}
		if created {
			t.Fatal("Ensure() created = true, want false for an existing scratch")
		}
	}
	if len(runner.calls) != 0 {
		t.Fatalf("git calls = %#v, want none", runner.calls)
	}
}

func TestScratchCreatesDetachedByDefaultAndRunsItsSetup(t *testing.T) {
	root := makeManagedRoot(t)
	runner := &repoTemplateRunner{
		fakeGitRunner: fakeGitRunner{responses: map[string]git.Result{
			gitDirKey(root, "remote", "show", "origin"): {Stdout: "  HEAD branch: main\n"},
		}},
		gtYAML: "setup:\n  templates:\n    - name: repo\n      run: touch repo-ran.txt\n",
	}
	var stderr bytes.Buffer
	inv := testInvocation("", ioDiscard{}, &stderr, false)

	if err := scratch.Run(context.Background(), runner, inv, scratch.Options{CWD: root, Yes: true}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	path := filepath.Join(root, "scratch")
	want := []string{gitDir(root), "worktree", "add", "--detach", path, "origin/main"}
	if !hasCall(runner.calls, want) {
		t.Fatalf("git calls = %#v, missing %#v", runner.calls, want)
	}
	if _, err := os.Stat(filepath.Join(path, "repo-ran.txt")); err != nil {
		t.Fatalf("expected the repo's setup to run in scratch: %v", err)
	}
	if want := "Scratch worktree created at " + path; !strings.Contains(stderr.String(), want) {
		t.Fatalf("stderr = %q, missing %q", stderr.String(), want)
	}
}

func TestScratchNoSetupSkipsTheReposSetup(t *testing.T) {
	root := makeManagedRoot(t)
	runner := &repoTemplateRunner{
		fakeGitRunner: fakeGitRunner{responses: map[string]git.Result{
			gitDirKey(root, "remote", "show", "origin"): {Stdout: "  HEAD branch: main\n"},
		}},
		gtYAML: "setup:\n  templates:\n    - name: repo\n      run: touch repo-ran.txt\n",
	}

	if err := scratch.Run(context.Background(), runner, quietInvocation(), scratch.Options{CWD: root, NoSetup: true}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "scratch", "repo-ran.txt")); err == nil {
		t.Fatal("setup ran despite --no-setup")
	}
}

func TestScratchRefusesTheReposSetupWithoutTTYOrYes(t *testing.T) {
	root := makeManagedRoot(t)
	runner := &repoTemplateRunner{
		fakeGitRunner: fakeGitRunner{responses: map[string]git.Result{
			gitDirKey(root, "remote", "show", "origin"): {Stdout: "  HEAD branch: main\n"},
		}},
		gtYAML: "setup:\n  templates:\n    - name: repo\n      run: touch repo-ran.txt\n",
	}

	err := scratch.Run(context.Background(), runner, quietInvocation(), scratch.Options{CWD: root})
	if err == nil || !strings.Contains(err.Error(), "without a TTY") {
		t.Fatalf("Run() error = %v, want the untrusted-template refusal", err)
	}
	if _, err := os.Stat(filepath.Join(root, "scratch", "repo-ran.txt")); err == nil {
		t.Fatal("repo template ran without confirmation")
	}
}

func TestScratchResetWhenDetachedSwitchesToOriginDefault(t *testing.T) {
	root := makeManagedRoot(t)
	path := filepath.Join(root, "scratch")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	runner := &fakeGitRunner{
		responses: map[string]git.Result{
			gitDirKey(root, "remote", "show", "origin"): {Stdout: "  HEAD branch: main\n"},
		},
		errs: map[string]error{
			"-C " + path + " symbolic-ref --quiet --short HEAD": errors.New("detached"),
		},
	}
	var stderr bytes.Buffer
	inv := testInvocation("", ioDiscard{}, &stderr, false)

	if err := scratch.Run(context.Background(), runner, inv, scratch.Options{Reset: true, CWD: root}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	wantSuffix := [][]string{
		{"-C", path, "symbolic-ref", "--quiet", "--short", "HEAD"},
		{"-C", path, "switch", "--detach", "origin/main"},
	}
	if got := runner.calls[len(runner.calls)-2:]; !reflect.DeepEqual(got, wantSuffix) {
		t.Fatalf("call suffix = %#v, want %#v", got, wantSuffix)
	}
	for _, call := range runner.calls {
		if len(call) > 3 && call[2] == "checkout" {
			t.Fatalf("detached reset checked out a branch: %#v", call)
		}
	}
	if !strings.Contains(stderr.String(), "Scratch reset to origin/main") {
		t.Fatalf("stderr = %q, want the reset confirmed", stderr.String())
	}
}

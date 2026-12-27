package tests

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pedromvgomes/gt/v5/internal/clone"
	"github.com/pedromvgomes/gt/v5/internal/git"
	"github.com/pedromvgomes/gt/v5/internal/worktree"
)

// originFixture is a real origin, a second clone that pushes to it, and a gt
// clone of it. The refs a bare clone creates are what is under test, and a
// recording runner has none.
type originFixture struct {
	t            *testing.T
	pusher, root string
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	// #nosec G204 -- arguments come from the tests.
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newOriginFixture clones an origin holding main and feature/old.
func newOriginFixture(t *testing.T) *originFixture {
	t.Helper()
	for key, value := range map[string]string{
		"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.com",
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.com",
	} {
		t.Setenv(key, value)
	}
	base := t.TempDir()
	origin := filepath.Join(base, "origin.git")
	gitOut(t, base, "init", "-q", "--bare", "-b", "main", origin)
	f := &originFixture{t: t, pusher: filepath.Join(base, "pusher"), root: filepath.Join(base, "work")}
	gitOut(t, base, "clone", "-q", origin, f.pusher)
	gitOut(t, f.pusher, "switch", "-q", "-C", "main")
	f.push("main", "m1")
	f.push("feature/old", "o1")
	gitOut(t, f.pusher, "switch", "-q", "--detach", "main")
	f.commit(f.pusher, "released")
	gitOut(t, f.pusher, "tag", "v1")
	gitOut(t, f.pusher, "push", "-q", "origin", "v1")

	t.Chdir(base)
	f.clone(git.ExecRunner{}, "file://"+origin)
	return f
}

func (f *originFixture) clone(runner git.Runner, url string) {
	f.t.Helper()
	inv := testInvocation("", &strings.Builder{}, &strings.Builder{}, false)
	// A path is cloned by copying every object, which hides what a transport
	// leaves out.
	if err := clone.Run(context.Background(), runner, inv, testConfig(), clone.Options{
		RepoURL: url, Folder: filepath.Base(f.root), NoSetupAuth: true, NoSetup: true,
	}); err != nil {
		f.t.Fatalf("clone: %v", err)
	}
}

// push adds a commit holding a file called name to branch and pushes it.
func (f *originFixture) push(branch, name string) {
	f.t.Helper()
	switch {
	case gitOut(f.t, f.pusher, "branch", "--list", branch) != "":
		gitOut(f.t, f.pusher, "switch", "-q", branch)
	case branch != "main": // main is unborn at its first push
		gitOut(f.t, f.pusher, "switch", "-q", "-c", branch, "main")
	}
	f.commit(f.pusher, name)
	gitOut(f.t, f.pusher, "push", "-q", "origin", branch)
}

func (f *originFixture) commit(dir, name string) {
	f.t.Helper()
	writeFile(f.t, dir, name, name)
	gitOut(f.t, dir, "add", name)
	gitOut(f.t, dir, "commit", "-q", "-m", name)
}

func (f *originFixture) add(spec, from string) (stderr string, err error) {
	var errOut strings.Builder
	inv := testInvocation("", &strings.Builder{}, &errOut, false)
	err = worktree.Add(context.Background(), git.ExecRunner{}, inv, testConfig(),
		worktree.AddOptions{Spec: spec, From: from, CWD: f.root, NoSetup: true})
	return errOut.String(), err
}

func (f *originFixture) assertAt(spec, subject string) {
	f.t.Helper()
	dir := filepath.Join(f.root, spec)
	if got := gitOut(f.t, dir, "log", "-1", "--format=%s"); got != subject {
		f.t.Errorf("%s is at %q, want %q", spec, got, subject)
	}
	if got := gitOut(f.t, dir, "rev-parse", "--abbrev-ref", "@{upstream}"); got != "origin/"+spec {
		f.t.Errorf("%s tracks %q, want origin/%s", spec, got, spec)
	}
}

func TestCloneKeepsNoLocalCopyOfOtherBranches(t *testing.T) {
	f := newOriginFixture(t)
	if got := gitOut(t, f.root, "for-each-ref", "--format=%(refname)", "refs/heads"); got != "refs/heads/main" {
		t.Errorf("local branches = %q, want main alone", got)
	}
	if got := gitOut(t, f.root, "tag"); got != "v1" {
		t.Errorf("tags = %q, want v1, which is on no branch", got)
	}
	f.push("feature/old", "o2")
	if _, err := f.add("feature/old", ""); err != nil {
		t.Fatal(err)
	}
	f.assertAt("feature/old", "o2")
}

func TestWorktreeAddBringsAnExistingLocalBranchUpToOrigin(t *testing.T) {
	const spec = "feature/old"
	for _, tc := range []struct {
		name          string
		local, remote bool
		want          string
		warns         bool
	}{
		{name: "behind", remote: true, want: "o2"},
		{name: "ahead", local: true, want: "mine"},
		{name: "diverged", local: true, remote: true, want: "mine", warns: true},
		{name: "equal", want: "o1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newOriginFixture(t)
			// An untracked local copy, as a plain bare clone leaves behind.
			gitOut(t, f.root, "branch", "--no-track", spec, "origin/"+spec)
			if tc.local {
				tmp := filepath.Join(t.TempDir(), "tmp")
				gitOut(t, f.root, "worktree", "add", "-q", tmp, spec)
				f.commit(tmp, "mine")
				gitOut(t, f.root, "worktree", "remove", tmp)
			}
			if tc.remote {
				f.push(spec, "o2")
			}

			stderr, err := f.add(spec, "")
			if err != nil {
				t.Fatal(err)
			}

			f.assertAt(spec, tc.want)
			assertContains(t, "stderr", stderr, "Worktree created at ")
			if warned := strings.Contains(stderr, "has diverged from origin/"+spec); warned != tc.warns {
				t.Errorf("warned = %t, want %t; stderr = %q", warned, tc.warns, stderr)
			}
		})
	}
}

func TestWorktreeAddLeavesALocalOnlyBranchAlone(t *testing.T) {
	f := newOriginFixture(t)
	gitOut(t, f.root, "branch", "--no-track", "feature/mine", "main")
	if _, err := f.add("feature/mine", ""); err != nil {
		t.Fatal(err)
	}
	if got := gitOut(t, f.root, "for-each-ref", "--format=%(upstream)", "refs/heads/feature/mine"); got != "" {
		t.Errorf("upstream = %q, want none", got)
	}
}

func TestWorktreeAddRefusesFromForAnExistingBranch(t *testing.T) {
	f := newOriginFixture(t)
	f.push("feature/both", "b1")
	gitOut(t, f.root, "branch", "--no-track", "feature/mine", "main")
	gitOut(t, f.root, "branch", "--no-track", "feature/both", "main")
	// Deleting the local branch does not help when origin has it, so the
	// message must not suggest it.
	for spec, where := range map[string]string{
		"feature/mine": "locally", "feature/old": "on origin", "feature/both": "on origin",
	} {
		_, err := f.add(spec, "main")

		if err == nil || !strings.Contains(err.Error(), `"`+spec+`" already exists `+where) {
			t.Errorf("error = %v, want it to say that %s exists %s", err, spec, where)
		}
		if _, statErr := os.Stat(filepath.Join(f.root, spec)); !os.IsNotExist(statErr) {
			t.Errorf("the worktree %s was created: %v", spec, statErr)
		}
	}
}

func TestWorktreeAddKeepsAnUpstreamTheUserChose(t *testing.T) {
	f := newOriginFixture(t)
	gitOut(t, f.root, "branch", "--track", "feature/old", "origin/main")
	f.push("feature/old", "o2")
	if _, err := f.add("feature/old", ""); err == nil {
		dir := filepath.Join(f.root, "feature/old")
		if got := gitOut(t, dir, "rev-parse", "--abbrev-ref", "@{upstream}"); got != "origin/main" {
			t.Errorf("upstream = %q, want origin/main", got)
		}
		if got := gitOut(t, dir, "log", "-1", "--format=%s"); got != "o2" {
			t.Errorf("at %q, want o2", got)
		}
	} else {
		t.Fatal(err)
	}
}

func TestWorktreeAddReportsABranchCheckedOutElsewhere(t *testing.T) {
	f := newOriginFixture(t)
	gitOut(t, f.root, "worktree", "add", "-q", "-b", "feature/mine", filepath.Join(t.TempDir(), "elsewhere"), "main")

	stderr, err := f.add("feature/mine", "")

	if err == nil {
		t.Error("Add() succeeded for a branch that is checked out in another worktree")
	}
	assertOmits(t, "stderr", stderr, "Worktree created at ")
}

type failingRunner struct {
	git.ExecRunner
	arg string
}

func (r failingRunner) Run(ctx context.Context, dir string, args ...string) (git.Result, error) {
	if slices.Contains(args, r.arg) {
		return git.Result{}, errors.New("connection lost")
	}
	return r.ExecRunner.Run(ctx, dir, args...)
}

// When origin cannot be asked for its default branch, gt guesses main. The
// branch HEAD names must still be free to check out.
func TestCloneThatGuessesTheDefaultBranchLeavesTheRealOneFree(t *testing.T) {
	f := newOriginFixture(t)
	origin := gitOut(t, f.pusher, "remote", "get-url", "origin")
	gitOut(t, origin, "symbolic-ref", "HEAD", "refs/heads/feature/old")
	f.root = filepath.Join(filepath.Dir(f.root), "guessed")

	f.clone(failingRunner{arg: "show"}, "file://"+origin)

	if _, err := f.add("feature/old", ""); err != nil {
		t.Errorf("the real default branch cannot be checked out: %v", err)
	}
}

package tests

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pedromvgomes/gt/v5/internal/git"
	"github.com/pedromvgomes/gt/v5/internal/scratch"
	"github.com/pedromvgomes/gt/v5/internal/worktree"
)

// lossFixture is a real gt clone with one typed worktree, feature/x. What git
// refuses, hides and deletes is under test, and a recording runner does none of
// it.
type lossFixture struct {
	*originFixture
	path string
}

func newLossFixture(t *testing.T) lossFixture {
	t.Helper()
	f := newOriginFixture(t)
	if _, err := f.add("feature/x", "main"); err != nil {
		t.Fatal(err)
	}
	return lossFixture{f, filepath.Join(f.root, "feature", "x")}
}

// rm runs `gt wt rm x`; answer is typed at a terminal, and empty means there is
// none.
func (f lossFixture) rm(answer string, opts worktree.RemoveOptions) (output string, err error) {
	var out strings.Builder
	opts.Name, opts.CWD = "x", f.root
	err = worktree.Remove(context.Background(), git.ExecRunner{}, testInvocation(answer, &out, &out, answer != ""), testConfig(), opts)
	return out.String(), err
}

func (f lossFixture) nuke(opts worktree.NukeOptions) (output string, err error) {
	var out strings.Builder
	opts.CWD = f.root
	err = worktree.Nuke(context.Background(), git.ExecRunner{}, testInvocation("", &out, &out, false), testConfig(), opts)
	return out.String(), err
}

func (f lossFixture) scratch(answer string, opts scratch.Options) (output string, err error) {
	var out strings.Builder
	opts.CWD = f.root
	err = scratch.Run(context.Background(), git.ExecRunner{}, testInvocation(answer, &out, &out, answer != ""), opts)
	return out.String(), err
}

func (f lossFixture) branches() string {
	return strings.Join(strings.Fields(gitOut(f.t, f.root, "for-each-ref", "--format=%(refname:short)", "refs/heads")), " ")
}

func (f lossFixture) assertExists(path string, want bool) {
	f.t.Helper()
	if _, err := os.Stat(path); (err == nil) != want {
		f.t.Errorf("%s exists = %v, want %v", path, err == nil, want)
	}
}

// addSubmodule commits a submodule at vendor/sub to the worktree in dir, whose
// source is the origin of the fixture.
func (f lossFixture) addSubmodule(dir string) string {
	f.t.Helper()
	gitOut(f.t, dir, "-c", "protocol.file.allow=always", "submodule", "add", "-q", filepath.Join(filepath.Dir(f.root), "origin.git"), "vendor/sub")
	gitOut(f.t, dir, "commit", "-q", "-m", "submodule")
	return filepath.Join(dir, "vendor", "sub")
}

// losses are the states in which removing a worktree deletes something for
// good, each with what the user has to be told.
var losses = []struct {
	name, says string
	lose       func(f lossFixture, path string)
}{
	{"modified file", "uncommitted changes", func(f lossFixture, path string) { writeFile(f.t, path, "m1", "changed") }},
	{"untracked file the status configuration hides", "uncommitted changes", func(f lossFixture, path string) {
		gitOut(f.t, f.root, "config", "status.showUntrackedFiles", "no")
		writeFile(f.t, path, "new.go", "new")
	}},
	{"commits on a detached HEAD", "2 commit(s) on no branch (", func(f lossFixture, path string) {
		gitOut(f.t, path, "switch", "-q", "--detach")
		f.commit(path, "one")
		f.commit(path, "two")
	}},
	{"worktree below an ignored directory", `another worktree inside it (".claude/worktrees/inner")`, func(f lossFixture, path string) {
		writeFile(f.t, path, ".gitignore", ".claude/\n")
		gitOut(f.t, path, "add", ".gitignore")
		gitOut(f.t, path, "commit", "-q", "-m", "ignore")
		gitOut(f.t, path, "push", "-q", "origin", "HEAD:refs/heads/ignore")
		gitOut(f.t, path, "worktree", "add", "-q", "-b", "inner", ".claude/worktrees/inner")
	}},
	{"unpushed submodule commit", `1 unpushed commit(s) in submodule "sub" (`, func(f lossFixture, path string) {
		sub := f.addSubmodule(path)
		f.commit(sub, "inside")
		gitOut(f.t, path, "commit", "-q", "-am", "bump")
		gitOut(f.t, path, "push", "-q", "origin", "HEAD:refs/heads/bump")
	}},
	{"unpushed commit of a submodule that is not checked out any more", `1 unpushed commit(s) in submodule "sub" (`, func(f lossFixture, path string) {
		sub := f.addSubmodule(path)
		f.commit(sub, "inside")
		gitOut(f.t, path, "commit", "-q", "-am", "bump")
		gitOut(f.t, path, "push", "-q", "origin", "HEAD:refs/heads/bump")
		gitOut(f.t, path, "submodule", "deinit", "-q", "--all")
	}},
	{"submodule commit that only a local tag holds", `1 unpushed commit(s) in submodule "sub" (`, func(f lossFixture, path string) {
		sub := f.addSubmodule(path)
		f.commit(sub, "inside")
		gitOut(f.t, sub, "tag", "local")
		gitOut(f.t, path, "commit", "-q", "-am", "bump")
		gitOut(f.t, path, "push", "-q", "origin", "HEAD:refs/heads/bump")
	}},
	{"submodule whose remote does not answer", `1 unpushed commit(s) in submodule "sub" (`, func(f lossFixture, path string) {
		sub := f.addSubmodule(path)
		gitOut(f.t, path, "push", "-q", "origin", "HEAD:refs/heads/sub")
		gitOut(f.t, sub, "remote", "set-url", "origin", filepath.Join(f.t.TempDir(), "gone"))
	}},
	{"untracked file the configuration of a submodule hides", "uncommitted changes", func(f lossFixture, path string) {
		sub := f.addSubmodule(path)
		gitOut(f.t, path, "push", "-q", "origin", "HEAD:refs/heads/sub")
		gitOut(f.t, sub, "config", "status.showUntrackedFiles", "no")
		writeFile(f.t, sub, "new.go", "new")
	}},
}

func TestRemovalThatLosesSomethingIsRefusedWithoutATerminal(t *testing.T) {
	for _, tc := range losses {
		t.Run(tc.name, func(t *testing.T) {
			f := newLossFixture(t)
			tc.lose(f, f.path)

			_, err := f.rm("", worktree.RemoveOptions{})
			if err == nil || !strings.Contains(err.Error(), `worktree "x" has `+tc.says) || !strings.Contains(err.Error(), "--force") {
				t.Errorf("rm error = %v, want it to name %q and --force", err, tc.says)
			}
			out, err := f.nuke(worktree.NukeOptions{})
			if err == nil || !strings.Contains(out, "it has "+tc.says) || !strings.Contains(out, "Removed 0 worktree(s)") {
				t.Errorf("nuke error = %v, output = %q, want the worktree kept for %q", err, out, tc.says)
			}
			f.assertExists(f.path, true)

			if out, err := f.nuke(worktree.NukeOptions{Force: true}); err != nil || !strings.Contains(out, "Removed 1 worktree(s)") {
				t.Errorf("nuke --force error = %v, output = %q", err, out)
			}
			f.assertExists(f.path, false)
		})
	}
}

func TestScratchDeleteThatLosesSomethingAsks(t *testing.T) {
	for _, tc := range losses {
		t.Run(tc.name, func(t *testing.T) {
			f := newLossFixture(t)
			path := filepath.Join(f.root, "scratch")
			tc.lose(f, path)

			_, err := f.scratch("", scratch.Options{Delete: true})
			if err == nil || !strings.Contains(err.Error(), "scratch has "+tc.says) || !strings.Contains(err.Error(), "in a terminal") {
				t.Errorf("error = %v, want it to name %q and a terminal", err, tc.says)
			}
			if _, err := f.scratch("n\n", scratch.Options{Delete: true}); err == nil {
				t.Error("declined removal reported success")
			}
			f.assertExists(path, true)
			if _, err := f.scratch("y\n", scratch.Options{Delete: true}); err != nil {
				t.Errorf("confirmed removal: %v", err)
			}
			f.assertExists(path, false)
		})
	}
}

// One answer covers the worktree and its branch.
func TestWorktreeRemoveAsksOnce(t *testing.T) {
	f := newLossFixture(t)
	f.commit(f.path, "unpushed")
	writeFile(t, f.path, "new.go", "new")

	out, err := f.rm("n\n", worktree.RemoveOptions{DeleteBranch: true})
	if err == nil || !strings.Contains(out, `worktree "x" has uncommitted changes, 1 commit(s) on branch "feature/x" and nowhere else (`) {
		t.Fatalf("error = %v, output = %q, want the question and a failure", err, out)
	}
	f.assertExists(f.path, true)
	if _, err := f.rm("y\n", worktree.RemoveOptions{DeleteBranch: true}); err != nil {
		t.Fatal(err)
	}
	f.assertExists(f.path, false)
	if got := f.branches(); got != "main" {
		t.Errorf("branches = %q, want main alone", got)
	}
}

// git refuses every worktree with a submodule, which alone is nothing to ask
// the user about.
func TestCleanWorktreeWithASubmoduleIsRemovedWithoutForce(t *testing.T) {
	for name, remove := range map[string]func(f lossFixture) error{
		"rm":      func(f lossFixture) error { _, err := f.rm("", worktree.RemoveOptions{}); return err },
		"nuke":    func(f lossFixture) error { _, err := f.nuke(worktree.NukeOptions{}); return err },
		"scratch": func(f lossFixture) error { _, err := f.scratch("", scratch.Options{Delete: true}); return err },
	} {
		t.Run(name, func(t *testing.T) {
			f := newLossFixture(t)
			path := f.path
			if name == "scratch" {
				path = filepath.Join(f.root, "scratch")
			}
			f.addSubmodule(path)
			gitOut(t, path, "push", "-q", "origin", "HEAD:refs/heads/sub")
			if err := remove(f); err != nil {
				t.Fatal(err)
			}
			f.assertExists(path, false)
		})
	}
}

// git looks at the lock of the worktree it is asked to remove and at no other.
func TestLockedWorktreeStaysEvenWithForce(t *testing.T) {
	const inner = ".claude/worktrees/inner"
	for name, locked := range map[string]string{"itself": "", "one inside it": inner} {
		t.Run(name, func(t *testing.T) {
			f := newLossFixture(t)
			gitOut(t, f.path, "worktree", "add", "-q", "-b", "inner", inner)
			gitOut(t, f.root, "worktree", "lock", "--reason", "keep: usb", filepath.Join(f.path, locked))
			for _, force := range []bool{false, true} {
				if _, err := f.rm("y\n", worktree.RemoveOptions{Force: force}); err == nil || !strings.Contains(err.Error(), `is locked (reason: "keep: usb")`) {
					t.Errorf("rm, force %v: error = %v, want the reason for the lock", force, err)
				}
				if out, err := f.nuke(worktree.NukeOptions{Force: force}); err == nil || !strings.Contains(out, `is locked (reason: "keep: usb")`) {
					t.Errorf("nuke, force %v: error = %v, output = %q, want the reason for the lock", force, err, out)
				}
			}
			f.assertExists(filepath.Join(f.path, inner), true)
		})
	}
}

// A lock elsewhere is none of the removed worktree's business.
func TestALockOnAnotherWorktreeDoesNotMatter(t *testing.T) {
	f := newLossFixture(t)
	gitOut(t, f.root, "worktree", "lock", filepath.Join(f.root, "scratch"))
	if _, err := f.rm("", worktree.RemoveOptions{}); err != nil {
		t.Error(err)
	}
}

// The directory is named after the branch it was created with, and another one
// can be checked out there since.
func TestTheBranchDeletedIsTheOneCheckedOut(t *testing.T) {
	remove := map[string]func(f lossFixture) (string, error){
		"rm": func(f lossFixture) (string, error) {
			return f.rm("", worktree.RemoveOptions{DeleteBranch: true, Force: true})
		},
		"nuke": func(f lossFixture) (string, error) { return f.nuke(worktree.NukeOptions{DeleteBranches: true}) },
	}
	for _, tc := range []struct {
		name     string
		checkout []string
		want     string
	}{
		{"its own", []string{"status"}, "main"},
		{"another", []string{"switch", "-q", "-c", "feature/other", "origin/main"}, "feature/x main"},
		{"none", []string{"switch", "-q", "--detach", "origin/main"}, "feature/x main"},
		{"the default branch", []string{"checkout", "-q", "--ignore-other-worktrees", "main"}, "feature/x main"},
	} {
		for command, run := range remove {
			t.Run(tc.name+"/"+command, func(t *testing.T) {
				f := newLossFixture(t)
				f.commit(f.path, "unpushed")
				gitOut(t, f.path, tc.checkout...)
				out, err := run(f)
				if err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
				if says := strings.Contains(out, "is on no branch that can be deleted"); command == "rm" && says != (tc.name == "none" || tc.name == "the default branch") {
					t.Errorf("output = %q, want it to say when no branch is deleted", out)
				}
				f.assertExists(f.path, false)
				if got := f.branches(); got != tc.want {
					t.Errorf("branches = %q, want %q", got, tc.want)
				}
			})
		}
	}
}

// Without an answer to which branch is the default one, nothing is removed.
func TestRemovalStopsWhenTheDefaultBranchIsUnknown(t *testing.T) {
	f := newLossFixture(t)
	gitOut(t, f.path, "switch", "-q", "-c", "feature/other")
	gitOut(t, f.root, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone"))
	if _, err := f.rm("", worktree.RemoveOptions{DeleteBranch: true}); err == nil {
		t.Error("rm reported success")
	}
	if _, err := f.nuke(worktree.NukeOptions{DeleteBranches: true}); err == nil {
		t.Error("nuke reported success")
	}
	f.assertExists(f.path, true)
}

// A branch is asked about when it holds the only copy of a commit, whether or
// not it is merged.
func TestBranchWithTheOnlyCopyOfACommitIsKept(t *testing.T) {
	unpushed := func(f lossFixture) { f.commit(f.path, "work") }
	for _, tc := range []struct {
		name, answer string
		prepare      func(f lossFixture)
		removed      bool
		branches     string
		says         string
	}{
		{"nothing committed", "", func(lossFixture) {}, true, "main", `Deleted branch "feature/x"`},
		{"pushed", "", func(f lossFixture) {
			f.commit(f.path, "work")
			gitOut(f.t, f.path, "push", "-q", "origin", "HEAD")
		}, true, "main", `Deleted branch "feature/x"`},
		{"with a tag of the same name", "", func(f lossFixture) { gitOut(f.t, f.path, "tag", "feature/x") }, true, "main", `Deleted branch "feature/x"`},
		{"unpushed without a terminal", "", unpushed, true, "feature/x main", `Branch "feature/x" was not deleted: 1 commit(s) are nowhere else (`},
		{"unpushed, declined", "n\n", unpushed, false, "feature/x main", "Force delete and lose them?"},
		{"unpushed, confirmed", "y\n", unpushed, true, "main", `Deleted branch "feature/x"`},
		{"without a commit", "", func(f lossFixture) { gitOut(f.t, f.path, "switch", "-q", "--orphan", "fresh") }, true, "feature/x main", "is on no branch that can be deleted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLossFixture(t)
			tc.prepare(f)
			out, err := f.rm(tc.answer, worktree.RemoveOptions{DeleteBranch: true})
			if (err == nil) != tc.removed {
				t.Fatalf("error = %v, want the worktree removed: %v", err, tc.removed)
			}
			f.assertExists(f.path, !tc.removed)
			if got := f.branches(); got != tc.branches {
				t.Errorf("branches = %q, want %q", got, tc.branches)
			}
			if !strings.Contains(out, tc.says) {
				t.Errorf("output = %q, want %q", out, tc.says)
			}
		})
	}
}

func TestNukeDeletesABranchCheckedOutTwiceOnce(t *testing.T) {
	f := newLossFixture(t)
	for _, spec := range []string{"feature/y", "feature/z"} { // feature/y comes between the two
		if _, err := f.add(spec, "main"); err != nil {
			t.Fatal(err)
		}
	}
	gitOut(t, filepath.Join(f.root, "feature", "z"), "checkout", "-q", "--ignore-other-worktrees", "feature/x")
	if out, err := f.nuke(worktree.NukeOptions{DeleteBranches: true}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := f.branches(); got != "feature/z main" {
		t.Errorf("branches = %q, want feature/x and feature/y deleted", got)
	}
}

func TestScratchDeleteTakesOnlyItsOwnBranch(t *testing.T) {
	for _, tc := range []struct {
		name     string
		checkout []string
		commit   bool
		want     string
	}{
		{"on scratch", []string{"switch", "-q", "scratch"}, false, "feature/x main"},
		{"on scratch with an unpushed commit", []string{"switch", "-q", "scratch"}, true, "feature/x main scratch"},
		{"detached beside a branch scratch", []string{"status"}, false, "feature/x main scratch"},
		{"on another branch", []string{"switch", "-q", "-c", "idea"}, false, "feature/x idea main scratch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLossFixture(t)
			path := filepath.Join(f.root, "scratch")
			gitOut(t, path, "branch", "-q", "scratch")
			gitOut(t, path, tc.checkout...)
			if tc.commit {
				f.commit(path, "work")
			}
			out, err := f.scratch("", scratch.Options{Delete: true})
			if err != nil || !strings.Contains(out, "Scratch worktree removed") {
				t.Fatalf("error = %v, output = %q", err, out)
			}
			f.assertExists(path, false)
			if got := f.branches(); got != tc.want {
				t.Errorf("branches = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestScratchResetNamesTheCommitsItLeaves(t *testing.T) {
	f := newLossFixture(t)
	path := filepath.Join(f.root, "scratch")
	out, err := f.scratch("", scratch.Options{Reset: true})
	if err != nil || strings.Contains(out, "on no branch") {
		t.Fatalf("error = %v, output = %q, want nothing said about commits", err, out)
	}
	f.commit(path, "work")
	left := gitOut(t, path, "rev-parse", "--short", "HEAD")
	out, err = f.scratch("", scratch.Options{Reset: true})
	if err != nil || !strings.Contains(out, "Left 1 commit(s) that are on no branch. To keep them: git branch <name> "+left) {
		t.Fatalf("error = %v, output = %q, want the commit named", err, out)
	}
}

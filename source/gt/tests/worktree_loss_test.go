package tests

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pedromvgomes/gt/v6/internal/git"
	"github.com/pedromvgomes/gt/v6/internal/scratch"
	"github.com/pedromvgomes/gt/v6/internal/worktree"
	"go.vipengele.org/cli/spec"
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
	err = worktree.Remove(context.Background(), git.ExecRunner{}, f.invocation(answer, &out), testConfig(), opts)
	return out.String(), err
}

// invocation follows the fixture's quiet, which silences inv.Warning.
func (f lossFixture) invocation(answer string, out *strings.Builder) *spec.Invocation {
	inv := testInvocation(answer, out, out, answer != "")
	inv.Output = spec.NewOutput(spec.OutputOptions{Quiet: f.quiet, NoColorStdout: true, NoColorStderr: true})
	return inv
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
func (f lossFixture) addSubmodule(dir string) {
	f.t.Helper()
	gitOut(f.t, dir, "-c", "protocol.file.allow=always", "submodule", "add", "-q", filepath.Join(filepath.Dir(f.root), "origin.git"), "vendor/sub")
	gitOut(f.t, dir, "commit", "-q", "-m", "submodule")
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
	{"submodule", `submodules, whose unpushed commits go too (["vendor/sub"])`, func(f lossFixture, path string) {
		f.addSubmodule(path)
		gitOut(f.t, path, "push", "-q", "origin", "HEAD:refs/heads/sub")
	}},
	{"submodule that is not checked out any more", `submodules, whose unpushed commits go too (["vendor/sub"])`, func(f lossFixture, path string) {
		f.addSubmodule(path)
		gitOut(f.t, path, "rm", "-q", "vendor/sub")
		gitOut(f.t, path, "commit", "-q", "-m", "without")
		gitOut(f.t, path, "push", "-q", "origin", "HEAD:refs/heads/sub")
	}},
	{"submodule cloned by hand", `submodules, whose unpushed commits go too (["lib"])`, func(f lossFixture, path string) {
		origin := filepath.Join(filepath.Dir(f.root), "origin.git")
		gitOut(f.t, path, "clone", "-q", origin, "lib")
		gitOut(f.t, path, "submodule", "add", "-q", origin, "lib")
		gitOut(f.t, path, "commit", "-q", "-m", "submodule")
		gitOut(f.t, path, "push", "-q", "origin", "HEAD:refs/heads/sub")
	}},
	{"merge resolved to what HEAD has", "an unfinished rebase, merge, cherry-pick, revert or bisect", func(f lossFixture, path string) {
		gitOut(f.t, path, "merge", "-q", "--no-commit", "-s", "ours", "--allow-unrelated-histories", "origin/feature/old")
	}},
	{"cherry-pick with commits to go", "an unfinished rebase, merge, cherry-pick, revert or bisect", func(f lossFixture, path string) {
		gitOut(f.t, path, "switch", "-q", "-c", "picks")
		f.commit(path, "a")
		writeFile(f.t, path, "a", "again")
		gitOut(f.t, path, "commit", "-q", "-am", "b")
		f.commit(path, "c")
		gitOut(f.t, path, "push", "-q", "origin", "picks")
		gitOut(f.t, path, "switch", "-q", "-c", "picked", "origin/main")
		// The second commit alone conflicts. Resolved and committed, it leaves the third.
		if out, err := exec.Command("git", "-C", path, "cherry-pick", "picks~1", "picks").CombinedOutput(); err == nil {
			f.t.Fatalf("cherry-pick did not stop: %s", out)
		}
		gitOut(f.t, path, "add", "a")
		gitOut(f.t, path, "commit", "-q", "-m", "resolved")
		gitOut(f.t, path, "push", "-q", "origin", "picked")
	}},
	{"worktree inside with a space at its end", `another worktree inside it (".claude/inner ")`, func(f lossFixture, path string) {
		writeFile(f.t, path, ".gitignore", ".claude/\n")
		gitOut(f.t, path, "add", ".gitignore")
		gitOut(f.t, path, "commit", "-q", "-m", "ignore")
		gitOut(f.t, path, "push", "-q", "origin", "HEAD:refs/heads/ignore")
		gitOut(f.t, path, "worktree", "add", "-q", "--detach", ".claude/inner ")
	}},
	{"changes a rebase stashed", "an unfinished rebase, merge, cherry-pick, revert or bisect", func(f lossFixture, path string) {
		writeFile(f.t, path, "m1", "changed")
		gitOut(f.t, path, "-c", "sequence.editor=echo break >", "rebase", "-q", "-i", "--autostash", "HEAD")
	}},
}

// lose puts feature/x in one of those states.
func (f lossFixture) lose(t *testing.T, name string) {
	t.Helper()
	for _, tc := range losses {
		if tc.name == name {
			tc.lose(f, f.path)
			return
		}
	}
	t.Fatalf("no state %q", name)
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

// The path git records is the resolved one, and the user can come by another.
func TestWorktreeInsideIsFoundThroughALink(t *testing.T) {
	f := newLossFixture(t)
	f.lose(t, "worktree below an ignored directory")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(f.root, link); err != nil {
		t.Fatal(err)
	}
	f.root = link
	if _, err := f.rm("", worktree.RemoveOptions{}); err == nil || !strings.Contains(err.Error(), "another worktree inside it") {
		t.Errorf("error = %v, want the worktree inside named", err)
	}
}

// HEAD is also a file name.
func TestScratchResetInARepositoryWithAFileCalledHEAD(t *testing.T) {
	f := newLossFixture(t)
	f.push("main", "HEAD")
	for range 2 { // the first reset brings the file
		if _, err := f.scratch("", scratch.Options{Reset: true}); err != nil {
			t.Fatal(err)
		}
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
		{"a long-lived branch", []string{"switch", "-q", "-c", "master"}, "feature/x main master"},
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
				if says := strings.Contains(out, "is on no branch that can be deleted"); command == "rm" && says != (tc.name != "its own" && tc.name != "another") {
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

// The name of the default branch decides what is kept, whatever it is.
func TestTheDefaultBranchIsKeptUnderAnyName(t *testing.T) {
	f := newLossFixture(t)
	gitOut(t, filepath.Join(filepath.Dir(f.root), "origin.git"), "symbolic-ref", "HEAD", "refs/heads/feature/old")
	gitOut(t, f.path, "switch", "-q", "feature/old")
	if _, err := f.nuke(worktree.NukeOptions{DeleteBranches: true}); err != nil {
		t.Fatal(err)
	}
	if got := f.branches(); got != "feature/old feature/x main" {
		t.Errorf("branches = %q, want feature/old kept", got)
	}
}

// What is left of a worktree is a directory with the branch's files, which git
// can take for a repository, running the command its config names.
func TestGitRunsNoCommandOfADirectoryThatIsNoWorktree(t *testing.T) {
	for name, run := range map[string]func(f lossFixture) (string, error){
		"nuke":           func(f lossFixture) (string, error) { return f.nuke(worktree.NukeOptions{}) },
		"scratch delete": func(f lossFixture) (string, error) { return f.scratch("", scratch.Options{Delete: true}) },
		"scratch reset":  func(f lossFixture) (string, error) { return f.scratch("", scratch.Options{Reset: true}) },
		"git by itself": func(f lossFixture) (string, error) {
			_, err := git.ExecRunner{}.Run(context.Background(), "", "-C", f.path, "status")
			return "", err
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newLossFixture(t)
			ran := filepath.Join(t.TempDir(), "ran")
			for _, path := range []string{f.path, filepath.Join(f.root, "scratch")} {
				for _, dir := range []string{"objects", "refs"} {
					if err := os.Mkdir(filepath.Join(path, dir), 0o755); err != nil {
						t.Fatal(err)
					}
				}
				writeFile(t, path, "HEAD", "ref: refs/heads/main\n")
				writeFile(t, path, "config", "[core]\n\trepositoryformatversion = 0\n\tbare = false\n\tworktree = .\n\tfsmonitor = touch "+ran+"\n")
				if err := os.Remove(filepath.Join(path, ".git")); err != nil {
					t.Fatal(err)
				}
			}
			if out, err := run(f); err == nil {
				t.Errorf("reported success: %s", out)
			}
			f.assertExists(ran, false)
			f.assertExists(f.path, true)
		})
	}
}

// git refuses to delete the branch, and by then the worktree would be gone.
func TestRemoveLeavesABranchAnotherWorktreeIsOn(t *testing.T) {
	f := newLossFixture(t)
	if _, err := f.add("feature/y", "main"); err != nil {
		t.Fatal(err)
	}
	gitOut(t, f.path, "checkout", "-q", "--ignore-other-worktrees", "feature/y")
	f.quiet = true
	out, err := f.rm("", worktree.RemoveOptions{DeleteBranch: true})
	if err != nil || !strings.Contains(out, "is on no branch that can be deleted") {
		t.Errorf("error = %v, output = %q, want the kept branch reported under --quiet too", err, out)
	}
	f.assertExists(f.path, false)
	if got := f.branches(); got != "feature/x feature/y main" {
		t.Errorf("branches = %q, want all kept", got)
	}
}

// A yes to losing the branch's commits is none to what is written to the
// worktree while the question waits.
func TestConfirmingTheBranchDoesNotForceTheWorktree(t *testing.T) {
	f := newLossFixture(t)
	f.commit(f.path, "work")
	inv := f.invocation("y\n", &strings.Builder{})
	inv.Env.Stdin = writesBeforeAnswer{inv.Env.Stdin, func() { writeFile(t, f.path, "late.go", "late") }}
	err := worktree.Remove(context.Background(), git.ExecRunner{}, inv, testConfig(), worktree.RemoveOptions{Name: "x", CWD: f.root, DeleteBranch: true})
	if err == nil {
		t.Error("removed a worktree that changed while the question waited")
	}
	f.assertExists(filepath.Join(f.path, "late.go"), true)
}

type writesBeforeAnswer struct {
	io.Reader
	write func()
}

func (r writesBeforeAnswer) Read(p []byte) (int, error) {
	r.write()
	return r.Reader.Read(p)
}

// Without an answer to which branch is the default one, nothing is removed.
func TestRemovalStopsWhenTheDefaultBranchIsUnknown(t *testing.T) {
	f := newLossFixture(t)
	gitOut(t, f.path, "switch", "-q", "-c", "feature/other")
	empty := filepath.Join(t.TempDir(), "empty.git")
	gitOut(t, f.root, "init", "-q", "--bare", empty)
	for _, origin := range []string{filepath.Join(t.TempDir(), "gone"), empty} {
		gitOut(t, f.root, "remote", "set-url", "origin", origin)
		if _, err := f.rm("", worktree.RemoveOptions{DeleteBranch: true}); err == nil {
			t.Error("rm reported success")
		}
		if _, err := f.nuke(worktree.NukeOptions{DeleteBranches: true}); err == nil {
			t.Error("nuke reported success")
		}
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

func TestAKeptBranchIsReportedUnderQuiet(t *testing.T) {
	f := newLossFixture(t)
	f.quiet = true
	f.commit(f.path, "work")
	out, err := f.rm("", worktree.RemoveOptions{DeleteBranch: true})
	if err != nil || !strings.Contains(out, `Branch "feature/x" was not deleted`) {
		t.Errorf("error = %v, output = %q, want the kept branch named", err, out)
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

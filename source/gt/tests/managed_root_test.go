package tests

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/pedromvgomes/gt/v5/internal/config"
	"github.com/pedromvgomes/gt/v5/internal/git"
	"github.com/pedromvgomes/gt/v5/internal/setup"
)

// layManagedRoot gives root the two entries that make it gt-managed: the
// .bare directory and the .git pointer file gt clone writes beside it.
func layManagedRoot(t *testing.T, root string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, ".bare"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeGitPointer(t, root, "gitdir: ./.bare\n")
}

func writeGitPointer(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// trackedBare returns a resolved directory holding what a repository can put
// in its own checkout to imitate a managed root: .bare and .gt.yaml.
func trackedBare(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".bare"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gt.yaml"), []byte("setup: {templates: [{name: x, run: 'true'}]}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func TestPlainCloneTrackingBareIsNotAManagedRoot(t *testing.T) {
	checkout := trackedBare(t, t.TempDir())
	if err := os.Mkdir(filepath.Join(checkout, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(checkout)

	if got, err := git.FindRepoRoot(checkout); err == nil || got != "" {
		t.Errorf("FindRepoRoot() = %q, %v; want no path and an error", got, err)
	}
	if got, ok := git.FindManagedRoot(checkout); ok || got != "" {
		t.Errorf("FindManagedRoot() = %q, %v; want no path and false", got, ok)
	}
	if got, err := config.OverlayPath(os.LookupEnv); err != nil || got != "" {
		t.Errorf("OverlayPath() = %q, %v; want no overlay", got, err)
	}
	runner := &fakeGitRunner{responses: map[string]git.Result{
		"rev-parse --show-toplevel": {Stdout: checkout + "\n"},
	}}
	c, err := setup.DetectFromCWD(context.Background(), runner, checkout)
	if err != nil {
		t.Fatalf("DetectFromCWD() error = %v", err)
	}
	if c.Layout != setup.LayoutPlain {
		t.Errorf("DetectFromCWD() layout = %q, want %q", c.Layout, setup.LayoutPlain)
	}
}

// Only root can give a file away, so an unprivileged run borrows a directory
// root already owns by linking .bare to it.
func TestRootOwnedByAnotherUserIsNotAManagedRoot(t *testing.T) {
	giveAway := func(name string) func(*testing.T, string) {
		return func(t *testing.T, root string) {
			if err := os.Chown(filepath.Join(root, name), 65534, -1); err != nil {
				t.Fatal(err)
			}
		}
	}
	cases := map[string]func(*testing.T, string){
		"directory": giveAway("."),
		".bare":     giveAway(".bare"),
		".git":      giveAway(".git"),
	}
	if os.Geteuid() != 0 {
		cases = map[string]func(*testing.T, string){
			".bare": func(t *testing.T, root string) {
				bare := filepath.Join(root, ".bare")
				if err := os.Remove(bare); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("/", bare); err != nil {
					t.Fatal(err)
				}
			},
		}
	}
	for name, makeForeign := range cases {
		t.Run(name, func(t *testing.T) {
			root := trackedBare(t, t.TempDir())
			layManagedRoot(t, root)
			t.Chdir(root)
			if got, err := git.FindRepoRoot(root); err != nil || got != root {
				t.Fatalf("FindRepoRoot() = %q, %v; want %q while the user owns it", got, err, root)
			}
			makeForeign(t, root)

			if got, err := git.FindRepoRoot(root); err == nil || got != "" {
				t.Errorf("FindRepoRoot() = %q, %v; want no path and an error", got, err)
			}
			if got, err := config.OverlayPath(os.LookupEnv); err != nil || got != "" {
				t.Errorf("OverlayPath() = %q, %v; want no overlay", got, err)
			}
		})
	}
}

func TestWorktreeTrackingBareResolvesToTheManagedRootAbove(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	layManagedRoot(t, root)
	worktree := trackedBare(t, filepath.Join(root, "main"))
	writeGitPointer(t, worktree, "gitdir: "+filepath.Join(root, ".bare", "worktrees", "main")+"\n")
	t.Chdir(worktree)

	if got, err := git.FindRepoRoot(worktree); err != nil || got != root {
		t.Errorf("FindRepoRoot() = %q, %v; want %q", got, err, root)
	}
	if got, err := config.OverlayPath(os.LookupEnv); err != nil || got != filepath.Join(root, ".gt.yaml") {
		t.Errorf("OverlayPath() = %q, %v; want the root's overlay", got, err)
	}
	c, err := setup.DetectFromCWD(context.Background(), &fakeGitRunner{}, worktree)
	if err != nil {
		t.Fatalf("DetectFromCWD() error = %v", err)
	}
	if c.Root != root {
		t.Errorf("DetectFromCWD() root = %q, want %q", c.Root, root)
	}
}

func TestWorktreeTrackingBareAsASymlinkIsNotAManagedRoot(t *testing.T) {
	root := t.TempDir()
	layManagedRoot(t, root)
	admin := filepath.Join(root, ".bare", "worktrees", "main")
	worktree := filepath.Join(root, "main")
	for _, dir := range []string{admin, worktree} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeGitPointer(t, worktree, "gitdir: "+admin+"\n")
	if err := os.Symlink("../.bare/worktrees/main", filepath.Join(worktree, ".bare")); err != nil {
		t.Fatal(err)
	}

	if got, err := git.FindRepoRoot(worktree); err != nil || got != root {
		t.Errorf("FindRepoRoot() = %q, %v; want %q", got, err, root)
	}
}

// A repository declaring a submodule gets git to write a relative pointer whose
// ".." entries cancel to "<dir>/.bare" as text, but not on disk, when dir is
// reached through a symlink the repository also tracks.
func TestSubmodulePointerThroughASymlinkIsNotAManagedRoot(t *testing.T) {
	root := t.TempDir()
	layManagedRoot(t, root)
	real := trackedBare(t, filepath.Join(root, "main", "a", "b", "c", "d"))
	writeGitPointer(t, real, "gitdir: ../../../../../.bare/worktrees/main/modules/x/.bare\n")
	link := filepath.Join(root, "main", "q", ".bare", "worktrees", "main", "modules", "x")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../../../../a/b/c/d", link); err != nil {
		t.Fatal(err)
	}
	if got, err := filepath.EvalSymlinks(link); err != nil || got != real {
		t.Fatalf("EvalSymlinks(link) = %q, %v; want %q", got, err, real)
	}

	if got, err := git.FindRepoRoot(link); got == link {
		t.Errorf("FindRepoRoot() = %q, %v; want the symlinked directory rejected", got, err)
	}
}

func TestManagedRootPointerForms(t *testing.T) {
	root := t.TempDir()
	layManagedRoot(t, root)
	for _, pointer := range []string{"gitdir: ./.bare\n", "gitdir: .bare", "gitdir: " + filepath.Join(root, ".bare") + "\r\n"} {
		writeGitPointer(t, root, pointer)
		if got, err := git.FindRepoRoot(root); err != nil || got != root {
			t.Errorf("pointer %q: FindRepoRoot() = %q, %v; want %q", pointer, got, err, root)
		}
	}
}

// The managed-root check rests on git refusing to track a path named .git at
// any depth, which is what keeps a repository from supplying the pointer.
func TestGitRefusesToTrackAGitPointer(t *testing.T) {
	repo := t.TempDir()
	run := func(args ...string) error {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		return cmd.Run()
	}
	if err := run("init", "-q"); err != nil {
		t.Fatal(err)
	}
	const emptyBlob = "e69de29bb2d1d6434b8b29ae775ad8c2e48c5391"
	if err := run("update-index", "--add", "--cacheinfo", "100644,"+emptyBlob+",sub/ok"); err != nil {
		t.Fatalf("git refused an ordinary path: %v", err)
	}
	for _, path := range []string{".git", "sub/.git"} {
		if err := run("update-index", "--add", "--cacheinfo", "100644,"+emptyBlob+","+path); err == nil {
			t.Errorf("git tracked %q", path)
		}
	}
}

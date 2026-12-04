package scratch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pedromvgomes/gt/internal/git"
	"github.com/pedromvgomes/gt/internal/setup"
	"go.vipengele.org/cli/spec"
)

type Options struct {
	Reset  bool
	Delete bool
	// Branch creates scratch on a new branch chosen at a prompt instead of
	// detached at origin/<default>.
	Branch  bool
	NoSetup bool
	Yes     bool
	CWD     string
}

func Run(ctx context.Context, runner git.Runner, inv *spec.Invocation, opts Options) error {
	if opts.Reset && opts.Delete {
		return errors.New("--reset and --delete are mutually exclusive")
	}
	root, err := rootFrom(opts.CWD)
	if err != nil {
		return err
	}
	path := filepath.Join(root, setup.ScratchDir)

	switch {
	case opts.Delete:
		return deleteScratch(ctx, runner, inv, root, path)
	case opts.Reset:
		return resetScratch(ctx, runner, inv, root, path)
	case isDir(path):
		return showExisting(ctx, runner, inv, path)
	case opts.Branch:
		if err := createBranchScratch(ctx, runner, inv, root, path); err != nil {
			return err
		}
	default:
		created, err := Ensure(ctx, runner, inv, root, "")
		if err != nil {
			return err
		}
		if !created {
			return fmt.Errorf("%s exists and is not a directory", path)
		}
		inv.Success("Scratch worktree created at %s", path)
		_, _ = fmt.Fprintf(inv.Env.Stdout, "\nNext steps:\n  cd %s\n", path)
	}
	if opts.NoSetup {
		return nil
	}
	return setup.RunInNewWorktree(ctx, runner, inv, root, path, setup.RunOptions{Yes: opts.Yes})
}

// Ensure creates the scratch worktree at <root>/scratch, detached at
// origin/<defaultBranch>, and reports whether it created it. An existing
// scratch worktree is left exactly as it is, never reset: it may hold the
// user's uncommitted work. An empty defaultBranch is resolved from origin.
//
// Scratch is detached because the default branch is already checked out in
// its own worktree, and a branch can be checked out in only one worktree.
func Ensure(ctx context.Context, runner git.Runner, inv *spec.Invocation, root, defaultBranch string) (bool, error) {
	// Every git call passes an empty dir, so --git-dir has to be absolute.
	root, err := filepath.Abs(root)
	if err != nil {
		return false, fmt.Errorf("resolve root path: %w", err)
	}
	path := filepath.Join(root, setup.ScratchDir)
	if _, err := os.Lstat(path); err == nil {
		return false, nil
	} else if !os.IsNotExist(err) {
		return false, fmt.Errorf("stat scratch worktree: %w", err)
	}
	inv.Info("Fetching latest from origin...")
	if err := fetchOrigin(ctx, runner, root); err != nil {
		return false, err
	}
	if defaultBranch == "" {
		if defaultBranch, err = resolveDefaultBranch(ctx, runner, root); err != nil {
			return false, err
		}
	}
	inv.Info("Creating scratch worktree...")
	if _, err := runner.Run(ctx, "", gitDir(root), "worktree", "add", "--detach", path, "origin/"+defaultBranch); err != nil {
		return false, err
	}
	return true, nil
}

func createBranchScratch(ctx context.Context, runner git.Runner, inv *spec.Invocation, root, path string) error {
	inv.Info("Fetching latest from origin...")
	if err := fetchOrigin(ctx, runner, root); err != nil {
		return err
	}
	defaultBranch, err := resolveDefaultBranch(ctx, runner, root)
	if err != nil {
		return err
	}
	branch, err := inv.Prompt("Enter branch name for scratch worktree", spec.PromptOptions{Default: "scratch"})
	if err != nil {
		return err
	}
	source, err := inv.Prompt("Enter source branch to create from", spec.PromptOptions{Default: defaultBranch})
	if err != nil {
		return err
	}
	if exists, err := remoteRefExists(ctx, runner, root, source); err != nil {
		return err
	} else if !exists {
		return fmt.Errorf("source branch %q does not exist on remote", source)
	}
	if _, err := runner.Run(ctx, "", gitDir(root), "worktree", "add", "--no-track", "-b", branch, path, "origin/"+source); err != nil {
		return err
	}
	inv.Success("Scratch worktree created at %s", path)
	_, _ = fmt.Fprintf(inv.Env.Stdout, "\nNext steps:\n  cd %s\n  git push -u origin %s  # First push sets up tracking\n", path, branch)
	return nil
}

func resetScratch(ctx context.Context, runner git.Runner, inv *spec.Invocation, root, path string) error {
	if !isDir(path) {
		return errors.New("scratch worktree does not exist. Create it first with 'gt scratch'")
	}
	inv.Info("Fetching latest from origin...")
	if err := fetchOrigin(ctx, runner, root); err != nil {
		return err
	}
	defaultBranch, err := resolveDefaultBranch(ctx, runner, root)
	if err != nil {
		return err
	}
	if !onBranch(ctx, runner, path) {
		if _, err := runner.Run(ctx, "", "-C", path, "switch", "--detach", "origin/"+defaultBranch); err != nil {
			return err
		}
		inv.Success("Scratch reset to origin/%s", defaultBranch)
		_, _ = fmt.Fprintf(inv.Env.Stdout, "\nLocation: %s\n", path)
		return nil
	}
	source, err := inv.Prompt("Enter branch to reset scratch to", spec.PromptOptions{Default: defaultBranch})
	if err != nil {
		return err
	}
	if exists, err := remoteRefExists(ctx, runner, root, source); err != nil {
		return err
	} else if !exists {
		return fmt.Errorf("branch %q does not exist on remote", source)
	}
	if _, err := runner.Run(ctx, "", "-C", path, "fetch", "origin"); err != nil {
		return err
	}
	if _, err := runner.Run(ctx, "", "-C", path, "checkout", "-B", "scratch", "origin/"+source); err != nil {
		return err
	}
	inv.Success("Scratch reset to origin/%s", source)
	_, _ = fmt.Fprintf(inv.Env.Stdout, "\nLocation: %s\n", path)
	return nil
}

func deleteScratch(ctx context.Context, runner git.Runner, inv *spec.Invocation, root, path string) error {
	if !isDir(path) {
		return errors.New("scratch worktree does not exist")
	}
	if _, err := runner.Run(ctx, "", gitDir(root), "worktree", "remove", path); err != nil {
		return err
	}
	if exists, err := localBranchExists(ctx, runner, root, "scratch"); err != nil {
		return err
	} else if exists {
		if _, err := runner.Run(ctx, "", gitDir(root), "branch", "-D", "scratch"); err != nil {
			return err
		}
	}
	inv.Success("Scratch worktree removed")
	return nil
}

func showExisting(ctx context.Context, runner git.Runner, inv *spec.Invocation, path string) error {
	inv.Info("Scratch worktree already exists at %s", path)
	_, _ = fmt.Fprintln(inv.Env.Stdout)
	_, _ = fmt.Fprintln(inv.Env.Stdout, "scratch")
	if result, err := runner.Run(ctx, "", "-C", path, "log", "-1", "--format=%h %s"); err == nil {
		commit := strings.TrimSpace(result.Stdout)
		if len(commit) > 60 {
			commit = commit[:60]
		}
		if commit != "" {
			_, _ = fmt.Fprintf(inv.Env.Stdout, "  %s\n", commit)
		}
	}
	_, _ = fmt.Fprintln(inv.Env.Stdout)
	_, _ = fmt.Fprintln(inv.Env.Stdout, "Use 'gt scratch --reset' to reset it")
	return nil
}

func fetchOrigin(ctx context.Context, runner git.Runner, root string) error {
	if _, err := runner.Run(ctx, "", gitDir(root), "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*"); err != nil {
		return err
	}
	_, err := runner.Run(ctx, "", gitDir(root), "fetch", "origin", "--prune")
	return err
}

func resolveDefaultBranch(ctx context.Context, runner git.Runner, root string) (string, error) {
	result, err := runner.Run(ctx, "", gitDir(root), "remote", "show", "origin")
	if err != nil {
		return "", err
	}
	if branch := git.ParseDefaultBranch(result.Stdout); branch != "" {
		return branch, nil
	}
	return "main", nil
}

// onBranch reports whether the worktree at path has a branch checked out.
// symbolic-ref fails on a detached HEAD, which is how scratch is created.
func onBranch(ctx context.Context, runner git.Runner, path string) bool {
	_, err := runner.Run(ctx, "", "-C", path, "symbolic-ref", "--quiet", "HEAD")
	return err == nil
}

func localBranchExists(ctx context.Context, runner git.Runner, root, branch string) (bool, error) {
	_, err := runner.Run(ctx, "", gitDir(root), "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil, nil
}

func remoteRefExists(ctx context.Context, runner git.Runner, root, branch string) (bool, error) {
	_, err := runner.Run(ctx, "", gitDir(root), "show-ref", "--verify", "--quiet", "refs/remotes/origin/"+branch)
	return err == nil, nil
}

func rootFrom(cwd string) (string, error) {
	if cwd == "" {
		var err error
		cwd, err = os.Getwd()
		if err != nil {
			return "", fmt.Errorf("resolve current directory: %w", err)
		}
	}
	return git.FindRepoRoot(cwd)
}

func gitDir(root string) string {
	return "--git-dir=" + filepath.Join(root, ".bare")
}

func isDir(path string) bool {
	stat, err := os.Stat(path)
	return err == nil && stat.IsDir()
}

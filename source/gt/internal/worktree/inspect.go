package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pedromvgomes/gt/v5/internal/git"
	"go.vipengele.org/cli/spec"
)

// removal is what Inspect found out about a worktree somebody wants removed.
type removal struct {
	// Losses names each thing that exists nowhere else, as a phrase that
	// completes "worktree x has ...".
	Losses []string
	// Submodules reports that git refuses the removal without --force although
	// nothing may be lost by it.
	Submodules bool
}

// inspect looks for what goes away with the worktree at path. It asks more than
// `git worktree remove` does: git looks at uncommitted changes alone, follows
// the user's status configuration while it does, and refuses every worktree
// that has a submodule whether or not anything is at risk.
//
// Ignored files are not looked at. Nearly every worktree has some, so asking
// about them would make --force a habit.
func inspect(ctx context.Context, runner git.Runner, root, path string) (r removal, err error) {
	dirty, err := isDirty(ctx, runner, path)
	if err != nil {
		return r, fmt.Errorf("check worktree status: %w", err)
	}
	modules, err := submoduleGitDirs(ctx, runner, path)
	if err != nil {
		return r, err
	}
	r.Submodules = len(modules) > 0
	if r.Submodules && !dirty {
		// A submodule's own status follows the user's configuration even when the
		// status of the worktree around it is told not to.
		res, err := runner.Run(ctx, "", "-C", path, "submodule", "foreach", "--quiet", "--recursive",
			"git status --porcelain --untracked-files=normal --ignore-submodules=none")
		if err != nil {
			return r, fmt.Errorf("check submodule status: %w", err)
		}
		dirty = strings.TrimSpace(res.Stdout) != ""
	}
	if dirty {
		r.Losses = append(r.Losses, "uncommitted changes")
	}

	if _, onBranch := CheckedOutBranch(ctx, runner, path); !onBranch {
		commits, err := UnkeptCommits(ctx, runner, path)
		if err != nil {
			return r, err
		}
		if len(commits) > 0 {
			r.Losses = append(r.Losses, fmt.Sprintf("%d commit(s) on no branch (%s)", len(commits), commits[0]))
		}
	}

	for _, dir := range modules {
		// A stash is among --all: a submodule's repository goes as a whole.
		commits, err := revList(ctx, runner, []string{"--git-dir=" + dir}, "HEAD", "--all", "--not", "--remotes", "--tags")
		if err != nil {
			return r, fmt.Errorf("check submodule commits: %w", err)
		}
		if len(commits) > 0 {
			r.Losses = append(r.Losses, fmt.Sprintf("%d unpushed commit(s) in a submodule (%s in %s)", len(commits), commits[0], filepath.Base(dir)))
		}
	}

	nested, err := nestedWorktrees(ctx, runner, root, path)
	if err != nil {
		return r, err
	}
	for _, rel := range nested {
		r.Losses = append(r.Losses, "another worktree inside it ("+rel+")")
	}
	return r, nil
}

// confirmLosses asks before a removal that loses something. It returns whether
// it asked and got a yes, and an error when the answer is no or there is nobody
// to ask. flag is the flag that answers for the user, empty when there is none.
func confirmLosses(inv *spec.Invocation, label string, r removal, flag string) (confirmed bool, err error) {
	if len(r.Losses) == 0 {
		return confirmed, nil
	}
	has := strings.Join(r.Losses, ", ")
	if !inv.Env.IsTerminal(spec.Stdin) {
		remedy := "run this in a terminal to confirm"
		if flag != "" {
			remedy = "re-run with " + flag
		}
		return confirmed, fmt.Errorf("%s has %s; %s to delete it and lose them", label, has, remedy)
	}
	confirmed, err = inv.Confirm(fmt.Sprintf("%s has %s. Force delete and lose them?", label, has),
		spec.ConfirmOptions{Default: spec.DefaultNo, Flag: flag})
	if err != nil {
		return confirmed, err
	}
	if !confirmed {
		return confirmed, errors.New("worktree removal cancelled")
	}
	return confirmed, nil
}

// RemoveScratch removes the scratch worktree at path, asking first when that
// loses something, and the branch it was on when that is called scratch: a
// branch of any other name is one the user chose to keep work on.
func RemoveScratch(ctx context.Context, runner git.Runner, inv *spec.Invocation, root, path string) error {
	r, err := inspect(ctx, runner, root, path)
	if err != nil {
		return err
	}
	confirmed, err := confirmLosses(inv, "scratch", r, "")
	if err != nil {
		return err
	}
	branch, _ := CheckedOutBranch(ctx, runner, path)
	if err := removeWorktree(ctx, runner, root, path, confirmed || r.Submodules); err != nil {
		return err
	}
	if branch != "scratch" {
		return nil
	}
	return deleteBranch(ctx, runner, inv, root, branch, false)
}

// CheckedOutBranch returns the branch checked out in the worktree at path, and
// whether there is one: symbolic-ref fails on a detached HEAD.
func CheckedOutBranch(ctx context.Context, runner git.Runner, path string) (string, bool) {
	result, err := runner.Run(ctx, "", "-C", path, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return "", false // [lydite:exclude_from_mutation][the string is discarded: every caller reads it only when the bool is true]
	}
	branch := strings.TrimSpace(result.Stdout)
	return branch, branch != ""
}

// UnkeptCommits lists the commits of the worktree's HEAD that no branch or tag
// reaches, newest first and abbreviated. Once HEAD leaves them, only a reflog
// names them, and removing the worktree removes that too.
func UnkeptCommits(ctx context.Context, runner git.Runner, path string) ([]string, error) {
	commits, err := revList(ctx, runner, []string{"-C", path}, "HEAD", "--not", "--branches", "--remotes", "--tags")
	if err != nil {
		return nil, fmt.Errorf("look for commits on no branch: %w", err)
	}
	return commits, nil
}

// revList runs rev-list with revs in the repository that repo, git's own
// arguments for it, selects.
func revList(ctx context.Context, runner git.Runner, repo []string, revs ...string) ([]string, error) {
	res, err := runner.Run(ctx, "", slices.Concat(repo, []string{"rev-list", "--abbrev-commit"}, revs)...)
	if err != nil {
		return nil, err
	}
	return lines(res.Stdout), nil
}

// isDirty reports whether git status prints anything: staged, unstaged and
// untracked files. The options override status.showUntrackedFiles and a
// submodule's ignore setting, which can hide files from the user's own status.
func isDirty(ctx context.Context, runner git.Runner, path string) (bool, error) {
	res, err := runner.Run(ctx, "", "-C", path, "status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=none")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(res.Stdout) != "", nil
}

// submoduleGitDirs returns the repositories of the worktree's submodules,
// nested ones included. A linked worktree has its own copy of each, below its
// git directory, and git deletes them with it. They are read from there and not
// from the checkout, because `git submodule deinit` leaves them behind.
func submoduleGitDirs(ctx context.Context, runner git.Runner, path string) ([]string, error) {
	res, err := runner.Run(ctx, "", "-C", path, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, fmt.Errorf("find the worktree's git directory: %w", err)
	}
	return repositoriesBelow(filepath.Join(strings.TrimSpace(res.Stdout), "modules"))
}

// repositoriesBelow finds the repositories in a modules directory. The name of
// a submodule can hold slashes, so one can be any number of directories down.
func repositoriesBelow(modules string) ([]string, error) {
	entries, err := os.ReadDir(modules)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look for submodules: %w", err)
	}
	var found []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(modules, entry.Name())
		next := dir
		if _, err := os.Stat(filepath.Join(dir, "HEAD")); err == nil {
			found = append(found, dir)
			next = filepath.Join(dir, "modules")
		}
		below, err := repositoriesBelow(next)
		if err != nil {
			return nil, err
		}
		found = append(found, below...)
	}
	return found, nil
}

// nestedWorktrees returns the linked worktrees below path, relative to it. git
// sees an untracked one as uncommitted changes, and one below an ignored
// directory not at all.
func nestedWorktrees(ctx context.Context, runner git.Runner, root, path string) ([]string, error) {
	res, err := runner.Run(ctx, "", gitDir(root), "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	// git records resolved paths, and root is as the user typed it.
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, fmt.Errorf("resolve worktree path: %w", err)
	}
	var nested []string
	for _, line := range lines(res.Stdout) {
		dir, ok := strings.CutPrefix(line, "worktree "+real+string(filepath.Separator))
		if ok && isDir(filepath.Join(real, dir)) {
			nested = append(nested, dir)
		}
	}
	return nested, nil
}

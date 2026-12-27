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

// removal is what inspect found out about a worktree somebody wants removed.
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
func inspect(ctx context.Context, runner git.Runner, path string, nested []string) (r removal, err error) {
	dirty, err := isDirty(ctx, runner, path)
	if err != nil {
		return r, fmt.Errorf("check worktree status: %w", err)
	}
	modules, err := submoduleGitDirs(ctx, runner, path)
	if err != nil {
		return r, err
	}
	r.Submodules = len(modules) > 0
	var commits []string
	for _, dir := range modules {
		// A submodule's own status follows the user's configuration even when the
		// status of the worktree around it is told not to.
		if checkout, ok := submoduleCheckout(ctx, runner, dir); ok && !dirty {
			if dirty, err = isDirty(ctx, runner, checkout); err != nil {
				return r, fmt.Errorf("check submodule status: %w", err)
			}
		}
		found, err := unpushed(ctx, runner, dir)
		if err != nil {
			return r, fmt.Errorf("check submodule commits: %w", err)
		}
		if len(found) > 0 {
			// The name comes from the repository's .gitmodules, so it is quoted.
			commits = append(commits, fmt.Sprintf("%d unpushed commit(s) in submodule %q (%s)", len(found), filepath.Base(dir), found[0]))
		}
	}
	if dirty {
		r.Losses = append(r.Losses, "uncommitted changes")
	}
	if _, onBranch := CheckedOutBranch(ctx, runner, path); !onBranch {
		found, err := UnkeptCommits(ctx, runner, path)
		if err != nil {
			return r, err
		}
		if len(found) > 0 {
			r.Losses = append(r.Losses, fmt.Sprintf("%d commit(s) on no branch (%s)", len(found), found[0]))
		}
	}
	r.Losses = append(r.Losses, commits...)
	for _, rel := range nested {
		r.Losses = append(r.Losses, fmt.Sprintf("another worktree inside it (%q)", rel))
	}
	return r, nil
}

// target is one worktree to remove after asking.
type target struct {
	Path string
	// Label names the worktree in messages.
	Label string
	// Branch goes with the worktree, empty for none.
	Branch string
	// Force answers yes in advance, and Flag is the flag that does, empty when
	// the command has none.
	Force bool
	Flag  string
}

// removeAsking removes a worktree and its branch. Everything that is lost by
// either is worked out before anything is removed and put in one question.
// Without a terminal a branch that holds the only copy of a commit is kept,
// since it does so without the worktree, and any other loss is an error.
func removeAsking(ctx context.Context, runner git.Runner, inv *spec.Invocation, root string, t target) error {
	nested, err := nestedWorktrees(ctx, runner, root, t.Path)
	if err != nil {
		return err
	}
	force, branch := t.Force, t.Branch
	if !force {
		r, err := inspect(ctx, runner, t.Path, nested)
		if err != nil {
			return err
		}
		if branch != "" {
			only, err := revList(ctx, runner, []string{gitDir(root)}, "refs/heads/"+branch,
				"--not", "--exclude="+branch, "--branches", "--remotes", "--tags")
			switch {
			case err != nil:
				return fmt.Errorf("check branch %q: %w", branch, err)
			case len(only) > 0 && inv.Env.IsTerminal(spec.Stdin):
				r.Losses = append(r.Losses, fmt.Sprintf("%d commit(s) on branch %q and nowhere else (%s)", len(only), branch, only[0]))
			case len(only) > 0:
				defer inv.Warning("Branch %q was not deleted: %d commit(s) are nowhere else (%s)", branch, len(only), only[0])
				branch = ""
			}
		}
		if err := confirmLosses(inv, t, r); err != nil {
			return err
		}
		force = len(r.Losses) > 0 || r.Submodules
	}
	if err := removeWorktree(ctx, runner, root, t.Path, force); err != nil {
		return err
	}
	if branch == "" {
		return nil
	}
	return deleteBranch(ctx, runner, inv, root, branch)
}

// confirmLosses asks before a removal that loses something, and returns an
// error unless the answer is yes.
func confirmLosses(inv *spec.Invocation, t target, r removal) error {
	if len(r.Losses) == 0 {
		return nil
	}
	has := strings.Join(r.Losses, ", ")
	if !inv.Env.IsTerminal(spec.Stdin) {
		remedy := "run this in a terminal to confirm that it can go"
		if t.Flag != "" {
			remedy = "re-run with " + t.Flag + " to delete it and lose them"
		}
		return fmt.Errorf("%s has %s; %s", t.Label, has, remedy)
	}
	confirmed, err := inv.Confirm(fmt.Sprintf("%s has %s. Force delete and lose them?", t.Label, has),
		spec.ConfirmOptions{Default: spec.DefaultNo, Flag: t.Flag})
	if err != nil {
		return err
	}
	if !confirmed {
		return errors.New("worktree removal cancelled")
	}
	return nil
}

// RemoveScratch removes the scratch worktree at path, asking first when that
// loses something, and the branch it is on when that is called scratch: a
// branch of any other name is one the user chose to keep work on.
func RemoveScratch(ctx context.Context, runner git.Runner, inv *spec.Invocation, root, path string) error {
	branch, _ := CheckedOutBranch(ctx, runner, path)
	if exists, err := localBranchExists(ctx, runner, root, branch); err != nil {
		return err
	} else if branch != "scratch" || !exists {
		branch = ""
	}
	return removeAsking(ctx, runner, inv, root, target{Path: path, Label: "scratch", Branch: branch})
}

// CheckedOutBranch returns the branch checked out in the worktree at path, and
// whether there is one: symbolic-ref fails on a detached HEAD. The branch need
// not have a commit yet. --short is no help here, because it answers
// heads/<branch> when a tag has the same name.
func CheckedOutBranch(ctx context.Context, runner git.Runner, path string) (string, bool) {
	result, err := runner.Run(ctx, "", "-C", path, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return "", false // [lydite:exclude_from_mutation][the string is discarded: every caller reads it only when the bool is true]
	}
	return strings.CutPrefix(strings.TrimSpace(result.Stdout), "refs/heads/")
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

// unpushed lists the commits of the submodule repository at dir that its remote
// does not have. The whole repository goes, so its own stashes and tags are no
// copy. A clone also brings tags that are on no branch, and nothing local tells
// those from a tag made here, so the remote is asked when it makes a
// difference. Without an answer the commits count as unpushed.
func unpushed(ctx context.Context, runner git.Runner, dir string) ([]string, error) {
	repo := []string{"--git-dir=" + dir}
	revs := []string{"--ignore-missing", "HEAD", "--all", "--not", "--remotes"}
	found, err := revList(ctx, runner, repo, revs...)
	if err != nil || len(found) == 0 {
		return found, err
	}
	tags, err := runner.Run(ctx, "", "--git-dir="+dir, "ls-remote", "--tags", "origin")
	if err != nil {
		return found, nil
	}
	for _, line := range lines(tags.Stdout) {
		hash, _, _ := strings.Cut(line, "\t")
		revs = append(revs, hash)
	}
	return revList(ctx, runner, repo, revs...)
}

// submoduleCheckout returns where the submodule repository at dir is checked
// out. git records that relative to the repository, and `git submodule deinit`
// removes the record.
func submoduleCheckout(ctx context.Context, runner git.Runner, dir string) (path string, ok bool) {
	res, err := runner.Run(ctx, "", "--git-dir="+dir, "config", "--get", "core.worktree")
	if err != nil {
		return path, false
	}
	path = filepath.Join(dir, strings.TrimSpace(res.Stdout))
	return path, isDir(path)
}

// nestedWorktrees returns the linked worktrees below path, relative to it. git
// sees an untracked one as uncommitted changes, and one below an ignored
// directory not at all.
//
// It fails when the worktree or one below it is locked. git asks for a second
// --force to remove a locked worktree, which gt never gives, and does not look
// at the locks of those below.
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
	var current string
	for _, line := range lines(res.Stdout) {
		if dir, ok := strings.CutPrefix(line, "worktree "); ok {
			current = ""
			if rel, below := strings.CutPrefix(dir, real+string(filepath.Separator)); below && isDir(dir) {
				nested = append(nested, rel)
				current = dir
			} else if dir == real {
				current = dir
			}
			continue
		}
		if key, reason, _ := strings.Cut(line, " "); key == "locked" && current != "" {
			return nil, fmt.Errorf("worktree %q is locked (reason: %q); release it with git worktree unlock", current, reason)
		}
	}
	return nested, nil
}

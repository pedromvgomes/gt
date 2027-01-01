package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pedromvgomes/gt/v6/internal/git"
	"go.vipengele.org/cli/spec"
)

// inspect names what goes away with the worktree at path and exists, or may
// exist, nowhere else. Each is a phrase that completes "worktree x has ...". It
// asks more than `git worktree remove` does: git looks at uncommitted changes
// and at submodules alone, and follows the user's status configuration while it
// does.
//
// Ignored files are not looked at. Nearly every worktree has some, so asking
// about them would make --force a habit. Changes in a file marked skip-worktree
// or assume-unchanged are not either: the user told git not to see them. Nor are
// commits that HEAD has left and only its reflog names, because every rebase
// and amend leaves some.
func inspect(ctx context.Context, runner git.Runner, path string, nested []string) (losses []string, err error) {
	// Without the file git writes there, git would answer for a directory above,
	// and before 2.38 for a repository made of the files of the branch
	// (git.ExecRunner). Git refuses to track a path named .git.
	if pointer, err := os.Lstat(filepath.Join(path, ".git")); err != nil || !pointer.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a worktree, because it has no .git file", path)
	}
	status, err := runner.Run(ctx, "", "-C", path, "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return nil, fmt.Errorf("check worktree status: %w", err)
	}
	if strings.TrimSpace(status.Stdout) != "" {
		losses = append(losses, "uncommitted changes")
	}
	res, err := runner.Run(ctx, "", "-C", path, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, fmt.Errorf("find the worktree's git directory: %w", err)
	}
	gitDir := strings.TrimSpace(res.Stdout)
	// A resolved conflict can leave nothing for status to print, and --autostash
	// keeps the user's changes where only the operation finds them.
	unfinished := func(state string) bool {
		_, err := os.Stat(filepath.Join(gitDir, state))
		return err == nil
	}
	if slices.ContainsFunc([]string{"rebase-merge", "rebase-apply", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "sequencer", "BISECT_LOG"}, unfinished) {
		losses = append(losses, "an unfinished rebase, merge, cherry-pick, revert or bisect")
	}
	if _, onBranch := CheckedOutBranch(ctx, runner, path); !onBranch {
		found, err := UnkeptCommits(ctx, runner, path)
		if err != nil {
			return nil, err
		}
		if len(found) > 0 {
			losses = append(losses, fmt.Sprintf("%d commit(s) on no branch (%s)", len(found), found[0]))
		}
	}
	submodules, err := submodules(ctx, runner, path, gitDir)
	if err != nil {
		return nil, err
	}
	if len(submodules) > 0 {
		// The names come from the repository, so they are quoted.
		losses = append(losses, fmt.Sprintf("submodules, whose unpushed commits go too (%q)", submodules))
	}
	for _, rel := range nested {
		losses = append(losses, fmt.Sprintf("another worktree inside it (%q)", rel))
	}
	return losses, nil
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
		losses, err := inspect(ctx, runner, t.Path, nested)
		if err != nil {
			return err
		}
		// Not for a loss of the branch alone: git then still refuses for what was
		// written to the worktree while the question waited.
		force = len(losses) > 0
		if branch != "" {
			only, err := revList(ctx, runner, []string{gitDir(root)}, "refs/heads/"+branch,
				"--not", "--exclude="+branch, "--branches", "--remotes", "--tags")
			switch {
			case err != nil:
				return fmt.Errorf("check branch %q: %w", branch, err)
			case len(only) > 0 && inv.Env.IsTerminal(spec.Stdin):
				losses = append(losses, fmt.Sprintf("%d commit(s) on branch %q and nowhere else (%s)", len(only), branch, only[0]))
			case len(only) > 0:
				defer WarnAlways(inv, "Branch %q was not deleted: %d commit(s) are nowhere else (%s)", branch, len(only), only[0])
				branch = ""
			}
		}
		if err := confirmLosses(inv, t, losses); err != nil {
			return err
		}
	}
	if err := removeWorktree(ctx, runner, root, t.Path, force); err != nil {
		return err
	}
	if branch == "" {
		return nil
	}
	return deleteBranch(ctx, runner, inv, root, branch)
}

// WarnAlways prints a warning that --quiet does not hide, for something the user
// has to know although the command succeeds.
func WarnAlways(inv *spec.Invocation, format string, args ...any) {
	_, _ = fmt.Fprintln(inv.Env.Stderr, inv.Output.Styler(spec.Stderr).Warning(fmt.Sprintf(format, args...)))
}

// confirmLosses asks before a removal that loses something, and returns an
// error unless the answer is yes.
func confirmLosses(inv *spec.Invocation, t target, losses []string) error {
	if len(losses) == 0 {
		return nil
	}
	has := strings.Join(losses, ", ")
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
	res, err := runner.Run(ctx, "", slices.Concat(repo, []string{"rev-list", "--abbrev-commit"}, revs, []string{"--"})...)
	if err != nil {
		return nil, err
	}
	return lines(res.Stdout), nil
}

// submodules names the submodules whose repository goes with the worktree at
// path. A linked worktree has its own copy of each below its git directory,
// which `git submodule deinit` and `git rm` leave behind. One that was cloned by
// hand before it was added has its repository in the checkout instead.
//
// gt does not look for unpushed commits in them. A branch decides what is at a
// submodule's path, so running git there can run a command that branch chose,
// and only the remote knows which commits were fetched from it.
func submodules(ctx context.Context, runner git.Runner, path, gitDir string) ([]string, error) {
	names, err := repositoriesBelow(filepath.Join(gitDir, "modules"), "")
	if err != nil {
		return nil, err
	}
	res, err := runner.Run(ctx, "", "-C", path, "ls-files", "--stage", "-z", ":/")
	if err != nil {
		return nil, fmt.Errorf("list submodules: %w", err)
	}
	for _, entry := range strings.Split(res.Stdout, "\x00") {
		info, name, _ := strings.Cut(entry, "\t")
		if strings.HasPrefix(info, "160000 ") && isDir(filepath.Join(path, name, ".git")) {
			names = append(names, name)
		}
	}
	return names, nil
}

// repositoriesBelow names the repositories in a modules directory, each after
// prefix. The name of a submodule can hold slashes, so one can be any number of
// directories down.
func repositoriesBelow(modules, prefix string) ([]string, error) {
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
		dir, name := filepath.Join(modules, entry.Name()), prefix+entry.Name()
		if _, err := os.Stat(filepath.Join(dir, "HEAD")); err == nil {
			// Those nested in it go with it.
			found = append(found, name)
			continue
		}
		below, err := repositoriesBelow(dir, name+"/")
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
//
// It fails when the worktree or one below it is locked. git asks for a second
// --force to remove a locked worktree, which gt never gives, and does not look
// at the locks of those below.
func nestedWorktrees(ctx context.Context, runner git.Runner, root, path string) ([]string, error) {
	res, err := runner.Run(ctx, "", gitDir(root), "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	self, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat worktree path: %w", err)
	}
	var nested []string
	var current string
	for _, line := range strings.Split(res.Stdout, "\x00") {
		if dir, ok := strings.CutPrefix(line, "worktree "); ok {
			current = ""
			if rel, inside := relativeTo(self, dir); inside {
				current = dir
				if rel != "." {
					nested = append(nested, rel)
				}
			}
			continue
		}
		if key, reason, _ := strings.Cut(line, " "); key == "locked" && current != "" {
			return nil, fmt.Errorf("worktree %q is locked (reason: %q); release it with git worktree unlock", current, reason)
		}
	}
	return nested, nil
}

// relativeTo returns dir relative to the directory base when it is that
// directory or below it. Files are compared and not names, because git records
// a path with its links resolved and in the case it was created with, and the
// user can have typed another one that leads there.
func relativeTo(base os.FileInfo, dir string) (rel string, inside bool) {
	if !isDir(dir) {
		return rel, false
	}
	for at := dir; ; at = filepath.Dir(at) {
		if info, err := os.Stat(at); err == nil && os.SameFile(base, info) {
			rel, err = filepath.Rel(at, dir)
			return rel, err == nil
		}
		if at == filepath.Dir(at) {
			return rel, false
		}
	}
}

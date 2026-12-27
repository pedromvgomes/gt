package worktree

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pedromvgomes/gt/v5/internal/config"
	"github.com/pedromvgomes/gt/v5/internal/git"
	"github.com/pedromvgomes/gt/v5/internal/setup"
	"github.com/pedromvgomes/gt/v5/internal/shellinit"
	"go.vipengele.org/cli/spec"
)

type AddOptions struct {
	Spec string
	From string
	CWD  string

	NoSetup     bool
	YesSetup    bool
	ShowSetup   bool
	DryRunSetup bool
}

type RemoveOptions struct {
	Name         string
	DeleteBranch bool
	Force        bool
	CWD          string
}

type NukeOptions struct {
	DeleteBranches bool
	Force          bool
	CWD            string
}

type PruneBranchesOptions struct {
	DryRun bool
	CWD    string
}

func Add(ctx context.Context, runner git.Runner, inv *spec.Invocation, cfg config.Config, opts AddOptions) error {
	typ, name, err := ParseSpec(opts.Spec, cfg.WorktreeTypes)
	if err != nil {
		return err
	}
	root, err := rootFrom(opts.CWD)
	if err != nil {
		return err
	}
	worktreePath := filepath.Join(root, typ, name)
	branch := typ + "/" + name
	if _, err := os.Stat(worktreePath); err == nil {
		return fmt.Errorf("worktree already exists at %s", worktreePath)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat worktree path: %w", err)
	}

	inv.Info("Fetching latest from origin...")
	if err := fetchOrigin(ctx, runner, root); err != nil {
		return err
	}
	// #nosec G301 -- worktree type directories hold checked-out source and must stay traversable by other tooling.
	if err := os.MkdirAll(filepath.Join(root, typ), 0o755); err != nil {
		return fmt.Errorf("create worktree type directory: %w", err)
	}

	if err := createWorktree(ctx, runner, inv, root, worktreePath, branch, opts); err != nil {
		return err
	}
	if err := runWorktreeSetup(ctx, runner, inv, root, worktreePath, opts); err != nil {
		return err
	}
	// The path reaches the shell function only once setup succeeds, so a
	// failed add leaves the shell where it was.
	return shellinit.RecordCD(worktreePath)
}

func createWorktree(ctx context.Context, runner git.Runner, inv *spec.Invocation, root, worktreePath, branch string, opts AddOptions) error {
	local, err := localBranchExists(ctx, runner, root, branch)
	if err != nil {
		return err
	}
	onOrigin, err := remoteRefExists(ctx, runner, root, branch)
	if err != nil {
		return err
	}

	switch {
	case opts.From != "" && onOrigin:
		return fmt.Errorf("branch %q already exists on origin, so it cannot be created from %s: "+
			"drop --from to check it out, or choose another name", branch, opts.From)
	case opts.From != "" && local:
		return fmt.Errorf("branch %q already exists locally, so it cannot be created from %s: "+
			"drop --from to check it out, or delete it first with 'git branch -d %s'", branch, opts.From, branch)
	case opts.From != "":
		return addFromSource(ctx, runner, inv, root, worktreePath, branch, opts.From, true)
	case local:
		return addExisting(ctx, runner, inv, root, worktreePath, branch, onOrigin)
	case onOrigin:
		if _, err := runner.Run(ctx, "", gitDir(root), "worktree", "add", "--track", "-b", branch, worktreePath, "origin/"+branch); err != nil {
			return err
		}
		printCreated(inv, worktreePath, "", false)
		return nil
	}

	defaultBranch, err := defaultBranch(ctx, runner, root)
	if err != nil {
		return err
	}
	source, err := inv.Prompt("Enter source branch or press enter to use", spec.PromptOptions{
		Default: defaultBranch,
		Flag:    "--from <branch>",
	})
	if err != nil {
		return err
	}
	return addFromSource(ctx, runner, inv, root, worktreePath, branch, source, true)
}

// runWorktreeSetup runs any setup templates the repo declares in the new
// worktree's committed .gt.yaml, executing them inside that worktree.
func runWorktreeSetup(ctx context.Context, runner git.Runner, inv *spec.Invocation, root, worktreePath string, opts AddOptions) error {
	if opts.NoSetup {
		return nil
	}
	return setup.RunInNewWorktree(ctx, runner, inv, root, worktreePath, setup.RunOptions{
		Yes:    opts.YesSetup,
		Show:   opts.ShowSetup,
		DryRun: opts.DryRunSetup,
	})
}

func Remove(ctx context.Context, runner git.Runner, inv *spec.Invocation, cfg config.Config, opts RemoveOptions) error {
	if strings.TrimSpace(opts.Name) == "" {
		return errors.New("worktree name is required")
	}
	root, err := rootFrom(opts.CWD)
	if err != nil {
		return err
	}
	typ, path, ok := findNamedWorktree(root, cfg.WorktreeTypes, opts.Name)
	if !ok {
		return fmt.Errorf("worktree %q not found", opts.Name)
	}
	branch := typ + "/" + opts.Name

	// Decide whether we are allowed to force-remove. --force skips the dirty
	// check entirely; otherwise a worktree with uncommitted changes needs an
	// explicit confirmation (interactive) or aborts (non-interactive).
	force := opts.Force
	if !force {
		dirty, err := worktreeDirty(ctx, runner, path)
		if err != nil {
			return err
		}
		if dirty {
			if !inv.Env.IsTerminal(spec.Stdin) {
				return fmt.Errorf(
					"worktree %q has uncommitted changes; re-run with --force to delete it and lose them", opts.Name)
			}
			confirmed, promptErr := inv.Confirm(
				fmt.Sprintf("Worktree %q has uncommitted changes. Force delete and lose them?", opts.Name),
				spec.ConfirmOptions{Default: spec.DefaultNo, Flag: "--force"})
			if promptErr != nil {
				return promptErr
			}
			if !confirmed {
				return errors.New("worktree removal cancelled")
			}
			force = true
		}
	}

	if err := removeWorktree(ctx, runner, root, path, force); err != nil {
		return err
	}

	if opts.DeleteBranch {
		if err := deleteBranch(ctx, runner, inv, root, branch, force); err != nil {
			return err
		}
	}

	inv.Success("Worktree %q removed", opts.Name)
	return nil
}

// worktreeDirty reports whether the worktree at path has uncommitted changes.
// "Dirty" is any non-empty `git status --porcelain` output, which covers
// staged, unstaged, AND untracked files.
func worktreeDirty(ctx context.Context, runner git.Runner, path string) (bool, error) {
	res, err := runner.Run(ctx, "", "-C", path, "status", "--porcelain")
	if err != nil {
		return false, fmt.Errorf("check worktree status: %w", err)
	}
	return strings.TrimSpace(res.Stdout) != "", nil
}

// removeWorktree runs `git worktree remove`. When force is set it passes
// --force so git does not re-refuse a dirty worktree, retrying with a second
// --force for states git only releases under a double force (locked worktrees,
// worktrees containing a submodule).
func removeWorktree(ctx context.Context, runner git.Runner, root, path string, force bool) error {
	if !force {
		_, err := runner.Run(ctx, "", gitDir(root), "worktree", "remove", path)
		return err
	}
	if _, err := runner.Run(ctx, "", gitDir(root), "worktree", "remove", "--force", path); err != nil {
		if _, err2 := runner.Run(ctx, "", gitDir(root), "worktree", "remove", "--force", "--force", path); err2 != nil {
			return err2
		}
	}
	return nil
}

// deleteBranch deletes the local branch backing a removed worktree. When force
// is set (via --force or a confirmed dirty removal) it deletes unconditionally
// with `branch -D`, keeping a single confirmation for the whole operation.
// Otherwise it tries a safe `branch -d` and, only if that fails on an unmerged
// branch, asks for a separate confirmation before forcing.
func deleteBranch(ctx context.Context, runner git.Runner, inv *spec.Invocation, root, branch string, force bool) error {
	exists, err := localBranchExists(ctx, runner, root, branch)
	if err != nil {
		return err
	}
	if !exists {
		inv.Warning("Branch %q does not exist locally", branch)
		return nil
	}
	if force {
		_, err := runner.Run(ctx, "", gitDir(root), "branch", "-D", branch)
		return err
	}
	if _, err := runner.Run(ctx, "", gitDir(root), "branch", "-d", branch); err == nil {
		return nil
	}
	confirmed, promptErr := inv.Confirm(fmt.Sprintf("Branch %q is not fully merged. Force delete?", branch),
		spec.ConfirmOptions{Default: spec.DefaultNo})
	if promptErr != nil {
		return promptErr
	}
	if !confirmed {
		inv.Warning("Branch %q was not deleted", branch)
		return nil
	}
	_, err = runner.Run(ctx, "", gitDir(root), "branch", "-D", branch)
	return err
}

func List(ctx context.Context, runner git.Runner, inv *spec.Invocation, cfg config.Config, cwd string) error {
	root, err := rootFrom(cwd)
	if err != nil {
		return err
	}
	items := collectWorktrees(root, cfg.WorktreeTypes, true)
	if len(items) == 0 {
		_, _ = fmt.Fprintln(inv.Env.Stdout, "No worktrees found")
		return nil
	}
	for _, item := range items {
		_, _ = fmt.Fprintln(inv.Env.Stdout, item.Label)
		if result, err := runner.Run(ctx, "", "-C", item.Path, "log", "-1", "--format=%h %s"); err == nil {
			commit := strings.TrimSpace(result.Stdout)
			if len(commit) > 60 {
				commit = commit[:60]
			}
			if commit != "" {
				_, _ = fmt.Fprintf(inv.Env.Stdout, "  %s\n", commit)
			}
		}
	}
	return nil
}

func Nuke(ctx context.Context, runner git.Runner, inv *spec.Invocation, cfg config.Config, opts NukeOptions) error {
	root, err := rootFrom(opts.CWD)
	if err != nil {
		return err
	}
	items := collectWorktrees(root, cfg.WorktreeTypes, false)
	removed := 0
	failed := 0
	branchFailed := 0
	branches := make([]string, 0, len(items))
	for _, item := range items {
		if err := nukeRemoveWorktree(ctx, runner, root, item.Path, opts.Force); err != nil {
			if opts.Force {
				inv.Warning("Failed to remove worktree at %s", item.Path)
			} else {
				inv.Warning("Failed to remove worktree at %s (re-run with --force to discard uncommitted changes)", item.Path)
			}
			failed++
			continue
		}
		removed++
		branches = append(branches, item.Label)
	}
	if _, err := runner.Run(ctx, "", gitDir(root), "worktree", "prune"); err != nil {
		return err
	}
	if opts.DeleteBranches {
		for _, branch := range branches {
			if exists, err := localBranchExists(ctx, runner, root, branch); err != nil {
				return err
			} else if exists {
				if _, err := runner.Run(ctx, "", gitDir(root), "branch", "-D", branch); err != nil {
					inv.Warning("Failed to delete branch %q", branch)
					branchFailed++
				}
			}
		}
	}
	inv.Success("Removed %d worktree(s)", removed)
	reportScratchKept(inv, root)
	// Warnings are silenced by --quiet, so a partial failure has to reach the
	// exit status or a quiet run reports success over leftover worktrees.
	switch {
	case failed > 0 && branchFailed > 0:
		return fmt.Errorf("%d of %d worktrees could not be removed and %d branch(es) could not be deleted",
			failed, len(items), branchFailed)
	case failed > 0:
		return fmt.Errorf("%d of %d worktrees could not be removed", failed, len(items))
	case branchFailed > 0:
		return fmt.Errorf("%d branch(es) could not be deleted", branchFailed)
	}
	return nil
}

// reportScratchKept tells the user the scratch worktree was left alone. Nuke
// never collects it and prune-branches protects its branch name, so it
// survives both.
func reportScratchKept(inv *spec.Invocation, root string) {
	if isDir(filepath.Join(root, "scratch")) {
		inv.Info("Kept scratch worktree")
	}
}

// nukeRemoveWorktree removes a single worktree during a nuke. Without force it
// runs a plain `git worktree remove`, which git refuses for dirty worktrees.
// With force it passes --force (to discard uncommitted changes), retrying with
// a second --force for states git only releases under a double force (locked
// worktrees, worktrees containing a submodule).
func nukeRemoveWorktree(ctx context.Context, runner git.Runner, root, path string, force bool) error {
	if !force {
		_, err := runner.Run(ctx, "", gitDir(root), "worktree", "remove", path)
		return err
	}
	if _, err := runner.Run(ctx, "", gitDir(root), "worktree", "remove", "--force", path); err != nil {
		if _, err2 := runner.Run(ctx, "", gitDir(root), "worktree", "remove", "--force", "--force", path); err2 != nil {
			return err2
		}
	}
	return nil
}

func PruneBranches(ctx context.Context, runner git.Runner, inv *spec.Invocation, opts PruneBranchesOptions) error {
	root, err := rootFrom(opts.CWD)
	if err != nil {
		return err
	}
	defaultBranch, err := defaultBranch(ctx, runner, root)
	if err != nil {
		return err
	}
	result, err := runner.Run(ctx, "", gitDir(root), "for-each-ref", "--format=%(refname:short)", "refs/heads/")
	if err != nil {
		return err
	}
	worktrees, err := activeWorktreeBranches(ctx, runner, root)
	if err != nil {
		return err
	}
	protected := map[string]bool{defaultBranch: true, "main": true, "master": true, "scratch": true}
	count := 0
	failed := 0
	for _, branch := range lines(result.Stdout) {
		if protected[branch] || worktrees[branch] {
			continue
		}
		count++
		if opts.DryRun {
			inv.Info("Would delete branch: %s", branch)
			continue
		}
		if _, err := runner.Run(ctx, "", gitDir(root), "branch", "-D", branch); err != nil {
			inv.Warning("Failed to delete branch %q", branch)
			failed++
		}
	}
	reportScratchKept(inv, root)
	if count == 0 {
		inv.Success("No orphan branches found")
	} else if opts.DryRun {
		inv.Info("%d branch(es) would be deleted. Run without --dry-run to delete.", count)
	} else {
		inv.Success("Deleted %d branch(es)", count-failed)
	}
	// Warnings are silenced by --quiet, so a partial failure has to reach the
	// exit status.
	if failed > 0 {
		return fmt.Errorf("%d of %d branches could not be deleted", failed, count)
	}
	return nil
}

func ParseSpec(spec string, types []string) (string, string, error) {
	typ, name, ok := strings.Cut(spec, "/")
	if !ok || typ == "" || name == "" || strings.Contains(name, "/") {
		return "", "", errors.New("expected worktree name as <type>/<name>") // [lydite:exclude_from_mutation][type and name are discarded: every caller returns on the non-nil error without reading them]
	}
	for _, valid := range types {
		if typ == valid {
			return typ, name, nil
		}
	}
	return "", "", fmt.Errorf("invalid worktree type %q", typ) // [lydite:exclude_from_mutation][type and name are discarded: every caller returns on the non-nil error without reading them]
}

// addExisting checks out a branch that already exists locally, brought up to
// origin's when origin has it too. The branch is moved before the worktree
// exists, so a failure leaves nothing for a retry to trip over.
func addExisting(ctx context.Context, runner git.Runner, inv *spec.Invocation, root, path, branch string, onOrigin bool) error {
	if onOrigin {
		if err := syncWithOrigin(ctx, runner, inv, root, branch); err != nil {
			return err
		}
	}
	if _, err := runner.Run(ctx, "", gitDir(root), "worktree", "add", path, branch); err != nil {
		return err
	}
	printCreated(inv, path, "", false)
	return nil
}

// syncWithOrigin gives a local branch an upstream when it has none and
// fast-forwards it to origin's. A fetch moves only refs/remotes, so the branch
// can be behind without anything saying so. A branch with commits of its own,
// or one that tracks another remote or a pull request, is never moved.
func syncWithOrigin(ctx context.Context, runner git.Runner, inv *spec.Invocation, root, branch string) error {
	local, remote := "refs/heads/"+branch, "refs/remotes/origin/"+branch
	// The configuration, because %(upstream) is empty for a remote given as a
	// URL. git config fails when the key is unset.
	tracked, err := runner.Run(ctx, "", gitDir(root), "config", "--get", "branch."+branch+".remote")
	if err != nil {
		if _, err := runner.Run(ctx, "", gitDir(root), "branch", "--set-upstream-to=origin/"+branch, branch); err != nil {
			return err
		}
	} else if r := strings.TrimSpace(tracked.Stdout); r != "origin" && r != "." { // "." is this repository
		return nil
	} else if merge, err := runner.Run(ctx, "", gitDir(root), "config", "--get", "branch."+branch+".merge"); err == nil &&
		!strings.HasPrefix(merge.Stdout, "refs/heads/") {
		// gh pr checkout records refs/pull/<n>/head on origin for a fork it
		// cannot push to; origin's branch of the same name is unrelated.
		return nil
	}
	counts, err := runner.Run(ctx, "", gitDir(root), "rev-list", "--left-right", "--count", local+"..."+remote)
	if err != nil {
		return err
	}
	var ahead, behind int
	if _, err := fmt.Sscan(counts.Stdout, &ahead, &behind); err != nil {
		return fmt.Errorf("compare %s with origin: %w", branch, err)
	}
	switch {
	case behind == 0:
		return nil
	case ahead > 0:
		// Written directly: inv.Warning prints nothing under --quiet, and the add
		// succeeds.
		_, _ = fmt.Fprintln(inv.Env.Stderr, inv.Output.Styler(spec.Stderr).Warning(
			fmt.Sprintf("Branch %q has diverged from origin/%s and was left as it is", branch, branch)))
		return nil
	}
	// A fetch from the repository into itself moves the branch only when that is
	// still a fast-forward, and refuses one checked out in another worktree.
	_, err = runner.Run(ctx, "", gitDir(root), "fetch", "--no-tags", filepath.Join(root, ".bare"), remote+":"+local)
	return err
}

func addFromSource(ctx context.Context, runner git.Runner, inv *spec.Invocation, root, path, branch, source string, newBranch bool) error {
	if exists, err := remoteRefExists(ctx, runner, root, source); err != nil {
		return err
	} else if !exists {
		return fmt.Errorf("source branch %q does not exist on remote", source)
	}
	if _, err := runner.Run(ctx, "", gitDir(root), "worktree", "add", "--no-track", "-b", branch, path, "origin/"+source); err != nil {
		return err
	}
	printCreated(inv, path, branch, newBranch)
	return nil
}

func printCreated(inv *spec.Invocation, path, branch string, newBranch bool) {
	inv.Success("Worktree created at %s", path)
	_, _ = fmt.Fprintf(inv.Env.Stdout, "\nNext steps:\n  cd %s\n", path)
	if newBranch {
		_, _ = fmt.Fprintf(inv.Env.Stdout, "  git push -u origin %s  # First push sets up tracking\n", branch)
	}
}

func fetchOrigin(ctx context.Context, runner git.Runner, root string) error {
	if _, err := runner.Run(ctx, "", gitDir(root), "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*"); err != nil {
		return err
	}
	_, err := runner.Run(ctx, "", gitDir(root), "fetch", "origin", "--prune")
	return err
}

func defaultBranch(ctx context.Context, runner git.Runner, root string) (string, error) {
	result, err := runner.Run(ctx, "", gitDir(root), "remote", "show", "origin")
	if err != nil {
		return "", err
	}
	if branch := git.ParseDefaultBranch(result.Stdout); branch != "" {
		return branch, nil
	}
	return "main", nil
}

func localBranchExists(ctx context.Context, runner git.Runner, root, branch string) (bool, error) {
	_, err := runner.Run(ctx, "", gitDir(root), "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil, nil
}

func remoteRefExists(ctx context.Context, runner git.Runner, root, branch string) (bool, error) {
	_, err := runner.Run(ctx, "", gitDir(root), "show-ref", "--verify", "--quiet", "refs/remotes/origin/"+branch)
	return err == nil, nil
}

func activeWorktreeBranches(ctx context.Context, runner git.Runner, root string) (map[string]bool, error) {
	result, err := runner.Run(ctx, "", gitDir(root), "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	active := map[string]bool{}
	scanner := bufio.NewScanner(strings.NewReader(result.Stdout))
	for scanner.Scan() {
		line := scanner.Text()
		if branch, ok := strings.CutPrefix(line, "branch refs/heads/"); ok {
			active[branch] = true
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan worktree list: %w", err)
	}
	return active, nil
}

type item struct {
	Label string
	Path  string
}

func collectWorktrees(root string, types []string, includeScratch bool) []item {
	items := []item{}
	if includeScratch && isDir(filepath.Join(root, "scratch")) {
		items = append(items, item{Label: "scratch", Path: filepath.Join(root, "scratch")})
	}
	for _, typ := range types {
		parent := filepath.Join(root, typ)
		entries, err := os.ReadDir(parent)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				items = append(items, item{Label: typ + "/" + entry.Name(), Path: filepath.Join(parent, entry.Name())})
			}
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Label < items[j].Label })
	return items
}

func findNamedWorktree(root string, types []string, name string) (string, string, bool) {
	for _, typ := range types {
		path := filepath.Join(root, typ, name)
		if isDir(path) {
			return typ, path, true
		}
	}
	return "", "", false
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

func lines(value string) []string {
	raw := strings.Split(value, "\n")
	out := make([]string, 0, len(raw))
	for _, line := range raw {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

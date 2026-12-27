package setup

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/pedromvgomes/gt/v5/internal/config"
	"github.com/pedromvgomes/gt/v5/internal/git"
	"github.com/pedromvgomes/gt/v5/internal/shellinit"
	"github.com/pedromvgomes/gt/v5/internal/sshalias"
	"go.vipengele.org/cli/spec"
)

const (
	LayoutBare  = "bare"
	LayoutPlain = "plain"
)

// Setup phases, exposed to templates as GT_SETUP_PHASE so a single template can
// branch on what triggered it. A bare layout runs setup only inside its
// worktrees, never at the bare root, so every bare-layout run is PhaseWorktree:
// after 'gt clone', after 'gt wt add', and on demand via 'gt setup'.
const (
	PhaseWorktree = "worktree" // run inside a worktree of a bare layout
	PhaseManual   = "manual"   // run on demand via 'gt setup' in a plain checkout
)

// Context captures the resolved repository state used to build environment
// variables for setup templates.
type Context struct {
	Root          string
	WorkDir       string
	Layout        string
	Phase         string
	DefaultBranch string
	RepoOwner     string
	RepoName      string
	RepoURL       string
}

// Vars returns the GT_* substitution map.
func (c Context) Vars() map[string]string {
	return map[string]string{
		"GT_ROOT":           c.Root,
		"GT_WORKDIR":        c.WorkDir,
		"GT_LAYOUT":         c.Layout,
		"GT_SETUP_PHASE":    c.Phase,
		"GT_DEFAULT_BRANCH": c.DefaultBranch,
		"GT_REPO_OWNER":     c.RepoOwner,
		"GT_REPO_NAME":      c.RepoName,
		"GT_REPO_URL":       c.RepoURL,
	}
}

// Env returns "KEY=VALUE" pairs suitable for exec.Cmd.Env, layered on top of
// the parent environment minus the shell-init hand-off variable. That file
// belongs to the gt command the user typed: a template that runs `gt wt add`
// with it inherited would write its own path there and move the user's shell.
func (c Context) Env() []string {
	prefix := shellinit.CDFileEnv + "="
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, prefix) {
			env = append(env, kv)
		}
	}
	for k, v := range c.Vars() {
		env = append(env, k+"="+v)
	}
	return env
}

// FromBareRoot builds a Context for a gt-managed root. WorkDir is the
// default-branch worktree: it is where the repository's committed .gt.yaml is
// read from, and the first of the worktrees the plan runs in.
func FromBareRoot(root, defaultBranch, repoURL string) (Context, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return Context{}, fmt.Errorf("resolve root path: %w", err)
	}
	owner, name, err := ParseRepoURL(repoURL)
	if err != nil {
		return Context{}, err
	}
	return Context{
		Root:          absRoot,
		WorkDir:       filepath.Join(absRoot, defaultBranch),
		Layout:        LayoutBare,
		Phase:         PhaseWorktree,
		DefaultBranch: defaultBranch,
		RepoOwner:     owner,
		RepoName:      name,
		RepoURL:       repoURL,
	}, nil
}

// FromWorktree builds a Context for a freshly created worktree. WorkDir points
// at the new worktree itself, so repo-declared setup templates run inside it.
func FromWorktree(root, worktreePath, defaultBranch, repoURL string) (Context, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return Context{}, fmt.Errorf("resolve root path: %w", err)
	}
	absWorktree, err := filepath.Abs(worktreePath)
	if err != nil {
		return Context{}, fmt.Errorf("resolve worktree path: %w", err)
	}
	owner, name, err := ParseRepoURL(repoURL)
	if err != nil {
		return Context{}, err
	}
	return Context{
		Root:          absRoot,
		WorkDir:       absWorktree,
		Layout:        LayoutBare,
		Phase:         PhaseWorktree,
		DefaultBranch: defaultBranch,
		RepoOwner:     owner,
		RepoName:      name,
		RepoURL:       repoURL,
	}, nil
}

// ScratchDir is the scratch worktree's directory name under a bare root.
const ScratchDir = "scratch"

// WorktreeTargets returns the worktrees a bare layout's setup plan runs in, in
// order: the default-branch worktree, then the scratch worktree when it
// exists. A clone made without a scratch worktree has none, and listing a
// missing directory would make ExecuteInWorktrees refuse the whole plan. The
// bare root is never one of them: agent configuration rendered there sits
// above every worktree, so each session started in a worktree loads it a
// second time on top of the worktree's own.
func WorktreeTargets(c Context) []string {
	targets := []string{filepath.Join(c.Root, c.DefaultBranch)}
	scratch := filepath.Join(c.Root, ScratchDir)
	if info, err := os.Stat(scratch); err == nil && info.IsDir() {
		targets = append(targets, scratch)
	}
	return targets
}

// RunInNewWorktree runs the setup templates a freshly created worktree
// declares in its own committed .gt.yaml, inside that worktree. root must be
// absolute: every git call passes an empty dir and an absolute --git-dir.
func RunInNewWorktree(ctx context.Context, runner git.Runner, inv *spec.Invocation, root, worktreePath string, opts RunOptions) error {
	templates, err := LoadRepoTemplates(worktreePath)
	if err != nil {
		return err
	}
	if len(templates) == 0 {
		return nil
	}
	defBranch, err := localDefaultBranch(ctx, runner, root)
	if err != nil {
		return err
	}
	rcontext, err := FromWorktree(root, worktreePath, defBranch, bareOriginURL(ctx, runner, root))
	if err != nil {
		return err
	}
	// Templates come from the repository's committed .gt.yaml, so they are
	// untrusted: Execute refuses to auto-run them without a TTY unless --yes.
	plan := Plan{Templates: templates, Ctx: rcontext, Untrusted: true}
	return Execute(ctx, inv, plan, opts)
}

func bareOriginURL(ctx context.Context, runner git.Runner, root string) string {
	if res, err := runner.Run(ctx, "", absGitDir(root), "config", "--get", "remote.origin.url"); err == nil {
		return strings.TrimSpace(res.Stdout)
	}
	return ""
}

// localDefaultBranch resolves the default branch from the local origin/HEAD
// symref that clone and fetch maintain, avoiding a 'git remote show origin'
// network round-trip. It falls back to the networked lookup only when that
// ref is absent.
func localDefaultBranch(ctx context.Context, runner git.Runner, root string) (string, error) {
	if res, err := runner.Run(ctx, "", absGitDir(root), "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		ref := strings.TrimSpace(res.Stdout)
		if idx := strings.LastIndex(ref, "/"); idx >= 0 {
			ref = ref[idx+1:]
		}
		if ref != "" {
			return ref, nil
		}
	}
	result, err := runner.Run(ctx, "", absGitDir(root), "remote", "show", "origin")
	if err != nil {
		return "", err // [lydite:exclude_from_mutation][the string is discarded: every caller returns on the non-nil error without reading it]
	}
	if branch := git.ParseDefaultBranch(result.Stdout); branch != "" {
		return branch, nil
	}
	return "main", nil
}

func absGitDir(root string) string {
	return "--git-dir=" + filepath.Join(root, ".bare")
}

// InWorktree returns c re-pointed at one worktree of a bare layout.
func (c Context) InWorktree(dir string) Context {
	c.WorkDir = dir
	c.Phase = PhaseWorktree
	return c
}

// ExecuteInWorktrees runs one plan in each of worktrees, in order, behind a
// single confirmation: the plan is printed and gated once, and the user's
// answer covers every worktree. Every worktree has to exist before anything
// runs, because a template whose WorkDir is missing would otherwise run at the
// bare root. On the first non-zero exit it stops, naming the worktree, the
// worktrees that already completed the plan, and the `gt setup --from <name>`
// resume point.
func ExecuteInWorktrees(ctx context.Context, inv *spec.Invocation, plan Plan, worktrees []string, opts RunOptions) error {
	if len(worktrees) == 0 {
		return errors.New("no worktree to run setup in")
	}
	templates, err := templatesFrom(plan.Templates, opts.From)
	if err != nil {
		return err
	}

	if len(templates) == 0 {
		inv.Info("No setup templates apply.")
		return nil
	}

	first := plan.Ctx.InWorktree(worktrees[0])
	if opts.Show {
		printDetailed(inv, templates, first.Vars())
	} else {
		printTerse(inv, templates, strings.Join(worktrees, ", "))
	}

	if opts.DryRun {
		return nil
	}

	for _, dir := range worktrees {
		info, err := os.Stat(dir)
		if err != nil {
			return fmt.Errorf("setup worktree: %w", err)
		}
		if !info.IsDir() {
			return fmt.Errorf("setup worktree %s is not a directory", dir)
		}
	}

	if err := confirmPlan(inv, plan.Untrusted, templates, first.Vars(), opts.Yes); errors.Is(err, errDeclined) {
		inv.Info("Aborted before running setup")
		return nil
	} else if err != nil {
		return err
	}

	for n, dir := range worktrees {
		c := plan.Ctx.InWorktree(dir)
		_, _ = fmt.Fprintf(inv.Env.Stdout, "\n==> %s\n", dir)
		for i, t := range templates {
			_, _ = fmt.Fprintf(inv.Env.Stdout, "\n==> [%d/%d] %s\n", i+1, len(templates), t.Name)
			if err := runTemplate(ctx, inv, t, c); err != nil {
				return worktreeFailure(t.Name, dir, worktrees[:n], err)
			}
		}
	}
	inv.Success("Setup complete")
	return nil
}

// worktreeFailure reports a template failing in dir. `gt setup --from <name>`
// runs the remaining templates in every worktree, so once an earlier worktree
// has completed the plan the error names it and says the resume reruns
// templates there, rather than offering the resume line as if it picked up
// only where the failure happened.
func worktreeFailure(name, dir string, completed []string, err error) error {
	if len(completed) == 0 {
		return fmt.Errorf(
			"setup template %q failed in %s: %v\n  resume with: gt setup --from %s",
			name, dir, err, name)
	}
	return fmt.Errorf(
		"setup template %q failed in %s: %v\n"+
			"  already completed the plan: %s\n"+
			"  gt setup --from %s runs %q and every template after it in every worktree again,\n"+
			"  including those; the templates must tolerate a rerun there",
		name, dir, err, strings.Join(completed, ", "), name, name)
}

// DetectFromCWD walks up from cwd to find a gt-managed root or a plain git
// repository, then resolves the default branch and origin URL.
func DetectFromCWD(ctx context.Context, runner git.Runner, cwd string) (Context, error) {
	absCWD, err := filepath.Abs(cwd)
	if err != nil {
		return Context{}, fmt.Errorf("resolve current directory: %w", err)
	}
	if root, ok := git.FindManagedRoot(absCWD); ok {
		return detectBare(ctx, runner, root)
	}
	return detectPlain(ctx, runner, absCWD)
}

func detectBare(ctx context.Context, runner git.Runner, root string) (Context, error) {
	defaultBranch := readDefaultBranch(ctx, runner, root)
	repoURL := readOriginURL(ctx, runner, root, true)
	owner, name, _ := ParseRepoURL(repoURL)
	return Context{
		Root:          root,
		WorkDir:       filepath.Join(root, defaultBranch),
		Layout:        LayoutBare,
		Phase:         PhaseWorktree,
		DefaultBranch: defaultBranch,
		RepoOwner:     owner,
		RepoName:      name,
		RepoURL:       repoURL,
	}, nil
}

func detectPlain(ctx context.Context, runner git.Runner, cwd string) (Context, error) {
	res, err := runner.Run(ctx, cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		return Context{}, fmt.Errorf("not inside a git repository: %v", err)
	}
	root := strings.TrimSpace(res.Stdout)
	if root == "" {
		return Context{}, errors.New("not inside a git repository")
	}
	defaultBranch := readPlainDefaultBranch(ctx, runner, root)
	repoURL := readOriginURL(ctx, runner, root, false)
	owner, name, _ := ParseRepoURL(repoURL)
	return Context{
		Root:          root,
		WorkDir:       root,
		Layout:        LayoutPlain,
		Phase:         PhaseManual,
		DefaultBranch: defaultBranch,
		RepoOwner:     owner,
		RepoName:      name,
		RepoURL:       repoURL,
	}, nil
}

func readDefaultBranch(ctx context.Context, runner git.Runner, root string) string {
	if res, err := runner.Run(ctx, root, "--git-dir=.bare", "symbolic-ref", "--short", "HEAD"); err == nil {
		if branch := strings.TrimSpace(res.Stdout); branch != "" {
			return branch
		}
	}
	if res, err := runner.Run(ctx, root, "--git-dir=.bare", "remote", "show", "origin"); err == nil {
		if branch := git.ParseDefaultBranch(res.Stdout); branch != "" {
			return branch
		}
	}
	return "main"
}

func readPlainDefaultBranch(ctx context.Context, runner git.Runner, root string) string {
	if res, err := runner.Run(ctx, root, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		ref := strings.TrimSpace(res.Stdout)
		if idx := strings.LastIndex(ref, "/"); idx >= 0 {
			return ref[idx+1:]
		}
		if ref != "" {
			return ref
		}
	}
	if res, err := runner.Run(ctx, root, "symbolic-ref", "--short", "HEAD"); err == nil {
		if branch := strings.TrimSpace(res.Stdout); branch != "" {
			return branch
		}
	}
	return "main"
}

func readOriginURL(ctx context.Context, runner git.Runner, root string, bare bool) string {
	args := []string{"config", "--get", "remote.origin.url"}
	if bare {
		args = append([]string{"--git-dir=.bare"}, args...)
	}
	if res, err := runner.Run(ctx, root, args...); err == nil {
		return strings.TrimSpace(res.Stdout)
	}
	return ""
}

// ParseRepoURL extracts (owner, name) from common git URL forms:
//
//	git@host:owner/repo.git
//	ssh://git@host/owner/repo.git
//	https://host/owner/repo[.git]
//
// Returns an empty owner/name with no error when the URL is empty.
func ParseRepoURL(raw string) (string, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", nil
	}
	if owner, name, ok := parseSCPLikeURL(raw); ok {
		return owner, name, nil
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", "", fmt.Errorf("parse repo url %q: %w", raw, err)
	}
	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("repo url %q does not look like <host>/<owner>/<repo>", raw)
	}
	owner := parts[0]
	name := strings.TrimSuffix(parts[1], ".git")
	return owner, name, nil
}

// SelectOptions controls which templates Select returns.
type SelectOptions struct {
	Names   []string // explicit names from --setup a,b,c (in order)
	NoSetup bool     // --no-setup short-circuit
}

// Select returns the templates that should run for repoURL, in the order they
// will execute. With Names set, exactly those templates run (errors on unknown
// names). Otherwise, every template whose match patterns match repoURL, as it is
// or with an SSH alias replaced by the host it stands for, is
// returned in config-file order.
func Select(ctx context.Context, cfg config.Config, repoURL string, opts SelectOptions) ([]config.Template, error) {
	if opts.NoSetup {
		return nil, nil
	}
	if len(opts.Names) > 0 {
		byName := make(map[string]config.Template, len(cfg.Setup.Templates))
		for _, t := range cfg.Setup.Templates {
			byName[t.Name] = t
		}
		out := make([]config.Template, 0, len(opts.Names))
		for _, n := range opts.Names {
			t, ok := byName[n]
			if !ok {
				return nil, fmt.Errorf("unknown setup template %q", n)
			}
			out = append(out, t)
		}
		return out, nil
	}
	matches := Matcher(ctx, cfg.SSH, repoURL)
	var out []config.Template
	for _, t := range cfg.Setup.Templates {
		ok, err := matches(t.Match)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, t)
		}
	}
	return out, nil
}

// Matcher returns the test of whether one of some patterns matches repoURL or,
// where its host is an SSH alias, the same URL with the host that stands for. The
// alias is looked up once, and only when the answer depends on it, so that a
// pattern for the URL as it is needs no working ssh.
func Matcher(ctx context.Context, ssh config.SSH, repoURL string) func(patterns []string) (bool, error) {
	resolve := sync.OnceValues(func() ([]string, error) { return sshalias.URLs(ctx, ssh, repoURL) })
	return func(patterns []string) (bool, error) {
		if matchAny(patterns, repoURL) || len(patterns) == 0 {
			return len(patterns) > 0, nil
		}
		urls, err := resolve()
		return matchAny(patterns, urls...), err
	}
}

func matchAny(patterns []string, urls ...string) bool {
	return slices.ContainsFunc(patterns, func(pattern string) bool {
		return slices.ContainsFunc(urls, func(u string) bool { return MatchURL(pattern, u) })
	})
}

// MatchURL applies a glob pattern to repoURL as a substring match. `*` matches
// any sequence of characters; `?` matches a single character. Other regex
// metacharacters are escaped.
func MatchURL(pattern, repoURL string) bool {
	var b strings.Builder
	for _, r := range pattern {
		switch r {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteByte('.')
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	re, err := regexp.Compile(b.String())
	if err != nil {
		return false
	}
	return re.MatchString(repoURL)
}

func parseSCPLikeURL(raw string) (string, string, bool) {
	if strings.Contains(raw, "://") {
		return "", "", false
	}
	idx := strings.Index(raw, ":")
	if idx <= 0 {
		return "", "", false
	}
	at := strings.Index(raw[:idx], "@")
	if at < 0 {
		return "", "", false
	}
	path := raw[idx+1:]
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	owner := parts[0]
	name := strings.TrimSuffix(parts[1], ".git")
	return owner, name, true
}

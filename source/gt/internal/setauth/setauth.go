package setauth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/pedromvgomes/gt/v6/internal/config"
	"github.com/pedromvgomes/gt/v6/internal/git"
	"go.vipengele.org/cli/spec"
)

type Result struct {
	Stdout string
	Stderr string
	Exit   int
}

type Runner interface {
	LookPath(file string) (string, error)
	Run(ctx context.Context, dir, name string, args ...string) (Result, error)
	Env(name string) string
	GOOS() string
}

type ExecRunner struct{}

func (ExecRunner) LookPath(file string) (string, error) {
	return exec.LookPath(file)
}

func (ExecRunner) Run(ctx context.Context, dir, name string, args ...string) (Result, error) {
	slog.Debug("running command", "dir", dir, "name", name, "args", args)
	// `name` is variable, but never from user input: every caller passes a
	// literal — direnv, brew, gh, or the login shell from $SHELL. argv goes
	// through as a slice, so no shell splits it.
	// #nosec G204 -- callers pass literal binary names; argv is not shell-parsed.
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	result := Result{Stdout: stdout.String(), Stderr: stderr.String()}
	if err == nil {
		return result, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		result.Exit = exitErr.ExitCode()
		return result, fmt.Errorf("%s %s failed with exit %d: %s", name, strings.Join(args, " "), result.Exit, strings.TrimSpace(result.Stderr))
	}
	return result, fmt.Errorf("run %s %s: %w", name, strings.Join(args, " "), err)
}

func (ExecRunner) Env(name string) string {
	return os.Getenv(name)
}

func (ExecRunner) GOOS() string {
	return runtime.GOOS
}

type Options struct {
	CWD  string
	User string

	// Profiles is the configured profile list; RepoURL is what its match
	// patterns are tested against. When RepoURL is empty, Run reads the origin
	// remote, which is what lets an already-cloned repository be retrofitted
	// with a bare 'gt set-auth'.
	Profiles  []config.Profile
	RepoURL   string
	Profile   string
	NoProfile bool

	// SSH holds the host aliases, so a profile matches the host an alias in the
	// origin URL stands for.
	SSH config.SSH

	// Identities is the configured git identity per GitHub user.
	Identities map[string]config.Identity

	// Yes skips the confirmation before overwriting an .envrc that differs, so
	// a sweep over existing clones can run unattended.
	Yes bool
}

func Run(ctx context.Context, runner Runner, inv *spec.Invocation, opts Options) error {
	root, err := git.FindRepoRoot(opts.CWD)
	if err != nil {
		return err
	}
	if err := ensureDirenv(ctx, runner, inv); err != nil {
		return err
	}
	envrcPath := filepath.Join(root, ".envrc")
	current, hasCurrent, err := readEnvrc(envrcPath)
	if err != nil {
		return err
	}
	user, err := determineUser(ctx, runner, inv, opts.User, current)
	if err != nil {
		return err
	}
	repoURL := opts.RepoURL
	if repoURL == "" && needsRepoURL(opts) {
		repoURL = originURL(ctx, runner, root)
	}
	profile, err := ResolveProfile(ctx, opts.Profiles, opts.SSH, repoURL, opts.Profile, opts.NoProfile)
	if err != nil {
		return err
	}
	identity := identityFor(opts.Identities, user)
	expected, err := EnvrcContent(user, identity, profile)
	if err != nil {
		return err
	}
	changed, err := writeEnvrc(inv, envrcPath, current, hasCurrent, expected, opts.Yes)
	if err != nil {
		return err
	}
	if changed {
		if identity != (config.Identity{}) {
			inv.Info("Commits are authored as %s <%s>", identity.Name, identity.Email)
		}
		if !profile.Empty() {
			inv.Info("Applied profile %q (%s)", profile.Name, strings.Join(profile.Names(), ", "))
		}
		inv.Success("Updated %s", envrcPath)
	} else {
		inv.Info("%s is already up to date", envrcPath)
	}
	if _, err := runner.Run(ctx, "", "direnv", "allow", root); err != nil {
		return err
	}
	smokeTestHook(ctx, runner, inv, root)
	return nil
}

// identityFor looks a user up the way GitHub compares logins, ignoring case.
func identityFor(identities map[string]config.Identity, user string) config.Identity {
	for name, identity := range identities {
		if strings.EqualFold(name, user) {
			return identity
		}
	}
	return config.Identity{}
}

// EnvrcContent renders the managed .envrc. With a zero identity and an empty
// profile it renders the GH_TOKEN block alone, so a repository that has opted
// into neither is never rewritten. The profile comes last, so a GIT_* variable
// it declares overrides the identity.
func EnvrcContent(user string, identity config.Identity, profile Profile) (string, error) {
	user = strings.TrimSpace(user)
	if !validGitHubUser(user) {
		return "", fmt.Errorf("invalid GitHub user %q", user) // [lydite:exclude_from_mutation][the string is discarded: every caller returns on the non-nil error without reading it]
	}
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, `# Auto-generated by gt set-auth.
# Scopes GH_TOKEN to gh user '%[1]s' so 'gh pr create' etc.
# authenticate as %[1]s regardless of 'gh auth switch'.
export GH_TOKEN="$(gh auth token --user %[1]s)"
`, user)
	if identity != (config.Identity{}) {
		_, _ = fmt.Fprintf(&b, `
# Git identity for gh user '%s' from the gt config, so commits from this
# checkout are not authored by whatever the global git config names.
`, user)
		for _, v := range []EnvVar{
			{"GIT_AUTHOR_NAME", identity.Name},
			{"GIT_AUTHOR_EMAIL", identity.Email},
			{"GIT_COMMITTER_NAME", identity.Name},
			{"GIT_COMMITTER_EMAIL", identity.Email},
		} {
			_, _ = fmt.Fprintf(&b, "export %s=%s\n", v.Name, shellDoubleQuote(v.Value))
		}
	}
	if profile.Empty() {
		return b.String(), nil
	}
	_, _ = fmt.Fprintf(&b, `
# Profile '%s' from the gt config. Pins the environment that tooling launched
# from this checkout resolves, so it does not depend on the shell it started in.
`, profile.Name)
	for _, v := range profile.Env {
		_, _ = fmt.Fprintf(&b, "export %s=%s\n", v.Name, shellDoubleQuote(v.Value))
	}
	return b.String(), nil
}

// needsRepoURL keeps set-auth from shelling out to git when nothing would be
// matched against the URL anyway: no configured profiles, or a selection that
// is already decided by a flag.
func needsRepoURL(opts Options) bool {
	return len(opts.Profiles) > 0 && !opts.NoProfile && strings.TrimSpace(opts.Profile) == ""
}

// originURL is best-effort: a repository with no origin simply matches no
// profile, which is the same outcome as not opting in.
func originURL(ctx context.Context, runner Runner, root string) string {
	result, err := runner.Run(ctx, root, "git", "remote", "get-url", "origin")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(result.Stdout)
}

func ensureDirenv(ctx context.Context, runner Runner, inv *spec.Invocation) error {
	if _, err := runner.LookPath("direnv"); err == nil {
		return nil
	}
	switch runner.GOOS() {
	case "darwin":
		install, err := inv.Confirm("Install direnv via 'brew install direnv'?", spec.ConfirmOptions{Default: spec.DefaultYes})
		if err != nil {
			return err
		}
		if !install {
			return errors.New("direnv is required; install it with 'brew install direnv'")
		}
		if _, err := runner.Run(ctx, "", "brew", "install", "direnv"); err != nil {
			return err
		}
		return nil
	case "linux":
		return errors.New("direnv is required; install it from https://direnv.net/docs/installation.html")
	default:
		return errors.New("direnv is required; install it from https://direnv.net/docs/installation.html")
	}
}

func determineUser(ctx context.Context, runner Runner, inv *spec.Invocation, explicit, current string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		if !validGitHubUser(explicit) {
			return "", fmt.Errorf("invalid GitHub user %q", explicit)
		}
		return strings.TrimSpace(explicit), nil
	}
	// A managed .envrc already records the answer. Reusing it means re-running
	// set-auth to pick up a profile keeps the identity the repository was
	// cloned with, needs no flag, and does not have to ask.
	if user := userFromEnvrc(current); user != "" {
		return user, nil
	}
	result, err := runner.Run(ctx, "", "gh", "api", "user", "--jq", ".login")
	if err != nil {
		return "", err
	}
	def := strings.TrimSpace(result.Stdout)
	answer, err := inv.Prompt("GH_TOKEN should authenticate as which user?", spec.PromptOptions{
		Default:  def,
		Required: true,
		Flag:     "--user",
	})
	if err != nil {
		return "", err
	}
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return "", errors.New("GitHub user is required")
	}
	if !validGitHubUser(answer) {
		return "", fmt.Errorf("invalid GitHub user %q", answer)
	}
	return answer, nil
}

func readEnvrc(path string) (string, bool, error) {
	// #nosec G304 -- reads the .envrc gt manages, to compare before overwriting.
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("read .envrc: %w", err)
	}
	return string(data), true, nil
}

func writeEnvrc(inv *spec.Invocation, path, current string, hasCurrent bool, expected string, yes bool) (bool, error) {
	// 0600: .envrc is direnv input evaluated as this user and nobody else.
	// It holds no token today — GH_TOKEN is a `gh auth token` call resolved
	// at load time — but it is the file that decides which GitHub identity a
	// checkout authenticates as, and that is not other users' business.
	if !hasCurrent {
		if err := os.WriteFile(path, []byte(expected), 0o600); err != nil {
			return false, fmt.Errorf("write .envrc: %w", err)
		}
		return true, nil
	}
	if current == expected {
		return false, nil
	}
	_, _ = fmt.Fprintf(inv.Env.Stderr, "Existing .envrc differs:\n%s", DiffEnvrc(current, expected))
	if !yes {
		overwrite, err := inv.Confirm("Overwrite?", spec.ConfirmOptions{Default: spec.DefaultNo, Flag: "--yes"})
		if err != nil {
			return false, err
		}
		if !overwrite {
			return false, errors.New(".envrc differs; not overwriting")
		}
	}
	if err := os.WriteFile(path, []byte(expected), 0o600); err != nil {
		return false, fmt.Errorf("write .envrc: %w", err)
	}
	return true, nil
}

// userFromEnvrc recovers the gh user from an .envrc gt previously wrote. It
// matches only gt's own generated line, so a hand-written .envrc yields
// nothing and the normal detection runs.
var envrcUserPattern = regexp.MustCompile(`export GH_TOKEN="\$\(gh auth token --user ([A-Za-z0-9-]+)\)"`)

func userFromEnvrc(current string) string {
	match := envrcUserPattern.FindStringSubmatch(current)
	if match == nil {
		return ""
	}
	if !validGitHubUser(match[1]) {
		return ""
	}
	return match[1]
}

func DiffEnvrc(current, expected string) string {
	var b strings.Builder
	for _, line := range strings.Split(strings.TrimSuffix(current, "\n"), "\n") {
		_, _ = fmt.Fprintf(&b, "- %s\n", line)
	}
	for _, line := range strings.Split(strings.TrimSuffix(expected, "\n"), "\n") {
		_, _ = fmt.Fprintf(&b, "+ %s\n", line)
	}
	return b.String()
}

func smokeTestHook(ctx context.Context, runner Runner, inv *spec.Invocation, root string) {
	shell := runner.Env("SHELL")
	if shell == "" {
		shell = "sh"
	}
	if _, err := runner.Run(ctx, "", shell, "-lc", "cd "+shellQuote(root)+" && test -n \"${DIRENV_DIR:-}\""); err == nil {
		return
	}
	inv.Warning("direnv is allowed for this repository, but your shell hook may be missing.")
	if hook := hookInstruction(filepath.Base(shell)); hook != "" {
		inv.Warning("Add this to your shell rc file: %s", hook)
	}
}

func hookInstruction(shell string) string {
	switch shell {
	case "zsh":
		return `eval "$(direnv hook zsh)"`
	case "bash":
		return `eval "$(direnv hook bash)"`
	case "fish":
		return "direnv hook fish | source"
	default:
		return ""
	}
}

func validGitHubUser(user string) bool {
	user = strings.TrimSpace(user)
	if user == "" || len(user) > 39 || strings.HasPrefix(user, "-") || strings.HasSuffix(user, "-") {
		return false
	}
	for _, r := range user {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

package tests

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/pedromvgomes/gt/v5/internal/clone"
	"github.com/pedromvgomes/gt/v5/internal/config"
	"github.com/pedromvgomes/gt/v5/internal/git"
)

func TestDeriveFolder(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want string
	}{
		{name: "https", url: "https://github.com/pedromvgomes/gt.git", want: "gt"},
		{name: "ssh", url: "git@github.com:pedromvgomes/tooling.git", want: "tooling"},
		{name: "trailing slash", url: "https://github.com/pedromvgomes/example/", want: "example"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := clone.DeriveFolder(tt.url)
			if err != nil {
				t.Fatalf("DeriveFolder() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("DeriveFolder() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestValidateFolderRejectsUnsafePaths(t *testing.T) {
	tests := []string{"", ".", "..", "../gt", filepath.Join("..", "gt"), filepath.Clean("/tmp/gt")}
	for _, folder := range tests {
		t.Run(folder, func(t *testing.T) {
			if err := clone.ValidateFolder(folder); err == nil {
				t.Fatalf("ValidateFolder(%q) succeeded, want error", folder)
			}
		})
	}
}

func TestRunMinimalClonePath(t *testing.T) {
	t.Chdir(t.TempDir())
	runner := &fakeGitRunner{
		responses: map[string]git.Result{
			"--git-dir=.bare remote show origin": {
				Stdout: "* remote origin\n  HEAD branch: trunk\n",
			},
			"--git-dir=.bare rev-parse refs/heads/trunk": {
				Stdout: "abc123\n",
			},
		},
	}
	var stdout, stderr strings.Builder
	inv := testInvocation("", &stdout, &stderr, false)

	err := clone.Run(context.Background(), runner, inv, config.Config{
		WorktreeTypes: []string{"feature", "fix", "chore"},
		SSH:           config.SSH{HostAliases: map[string]string{}},
	}, clone.Options{RepoURL: "git@github.com:pedromvgomes/gt.git", NoSetupAuth: true})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	root := filepath.Join(mustGetwd(t), "gt")
	wantCalls := [][]string{
		{"clone", "--bare", "git@github.com:pedromvgomes/gt.git", filepath.Join("gt", ".bare")},
		{"--git-dir=.bare", "config", "core.bare", "false"},
		{"--git-dir=.bare", "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*"},
		{"--git-dir=.bare", "fetch", "origin"},
		{"--git-dir=.bare", "remote", "show", "origin"},
		{"--git-dir=.bare", "rev-parse", "refs/heads/trunk"},
		{"--git-dir=.bare", "update-ref", "--no-deref", "HEAD", "abc123"},
		{"--git-dir=.bare", "worktree", "add", "trunk", "trunk"},
		{"--git-dir=.bare", "for-each-ref", "--format=%(refname:lstrip=2)", "refs/heads"},
		{gitDir(root), "worktree", "add", "--detach", filepath.Join(root, "scratch"), "origin/trunk"},
	}
	if !reflect.DeepEqual(runner.calls, wantCalls) {
		t.Fatalf("git calls = %#v, want %#v", runner.calls, wantCalls)
	}

	for _, path := range []string{
		filepath.Join("gt", ".git"),
		filepath.Join("gt", "feature"),
		filepath.Join("gt", "fix"),
		filepath.Join("gt", "chore"),
		filepath.Join("gt", "scratch"),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("expected %s to exist: %v", path, err)
		}
	}
	for _, want := range []string{"|-- scratch/", "cd gt/scratch  # detached at origin/trunk"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("stdout = %q, missing %q", stdout.String(), want)
		}
	}

	for _, want := range []string{
		"Using folder name: gt",
		"Cloning git@github.com:pedromvgomes/gt.git into " + filepath.Join("gt", ".bare") + "...",
		"Default branch: trunk",
		"Creating trunk worktree...",
		"Repository cloned successfully",
	} {
		if !strings.Contains(stderr.String(), want) {
			t.Fatalf("stderr = %q, missing %q", stderr.String(), want)
		}
	}
}

// Each copy is deleted once, the default branch never, and a batch that fails
// stops neither the batches after it nor the clone.
func TestRunDeletesBranchCopiesInBatches(t *testing.T) {
	t.Chdir(t.TempDir())
	names := []string{"main"}
	for i := range 1001 {
		names = append(names, fmt.Sprintf("feature/b%04d", i))
	}
	const del = "--git-dir=.bare branch --quiet -D -- "
	runner := &fakeGitRunner{
		responses: map[string]git.Result{
			"--git-dir=.bare for-each-ref --format=%(refname:lstrip=2) refs/heads": {Stdout: strings.Join(names, "\n") + "\n"},
		},
		errs: map[string]error{del + strings.Join(names[1:501], " "): errors.New("ref is locked")},
	}
	var stderr strings.Builder

	err := clone.Run(context.Background(), runner, testInvocation("", &strings.Builder{}, &stderr, false), testConfig(),
		clone.Options{RepoURL: "git@github.com:pedromvgomes/gt.git", NoSetupAuth: true, NoSetup: true})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	var deleted []string
	for _, call := range runner.calls {
		if rest, ok := strings.CutPrefix(strings.Join(call, " "), del); ok {
			deleted = append(deleted, strings.Fields(rest)...)
		}
	}
	if !reflect.DeepEqual(deleted, names[1:]) {
		t.Errorf("deleted %d branches, want each of the %d copies once", len(deleted), len(names)-1)
	}
	if !strings.Contains(stderr.String(), "ref is locked") {
		t.Errorf("stderr = %q, want the failure", stderr.String())
	}
}

func TestRunRejectsExistingFolder(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("gt", 0o755); err != nil {
		t.Fatal(err)
	}
	inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)
	err := clone.Run(context.Background(), &fakeGitRunner{}, inv, config.Default(), clone.Options{
		RepoURL:     "git@github.com:pedromvgomes/gt.git",
		NoSetupAuth: true,
	})
	if err == nil {
		t.Fatal("Run() succeeded, want error")
	}
	if !strings.Contains(err.Error(), `folder "gt" already exists`) {
		t.Fatalf("Run() error = %v, want it to name the existing folder", err)
	}
}

func TestRunFallsBackToMainWhenRemoteShowFails(t *testing.T) {
	t.Chdir(t.TempDir())
	runner := &fakeGitRunner{
		errs: map[string]error{
			"--git-dir=.bare remote show origin": errors.New("remote show failed"),
		},
	}
	var stderr strings.Builder
	inv := testInvocation("", ioDiscard{}, &stderr, false)

	err := clone.Run(context.Background(), runner, inv, config.Default(), clone.Options{
		RepoURL:     "git@github.com:pedromvgomes/gt.git",
		Folder:      "repo",
		NoSetupAuth: true,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	root := filepath.Join(mustGetwd(t), "repo")
	for _, want := range [][]string{
		{"--git-dir=.bare", "worktree", "add", "main", "main"},
		{gitDir(root), "worktree", "add", "--detach", filepath.Join(root, "scratch"), "origin/main"},
	} {
		if !hasCall(runner.calls, want) {
			t.Fatalf("git calls = %#v, missing %#v", runner.calls, want)
		}
	}
	if !strings.Contains(stderr.String(), "Could not detect default branch, using 'main'") {
		t.Fatalf("stderr = %q, want the fallback warning", stderr.String())
	}
}

func TestHTTPToSSHUsesHostAlias(t *testing.T) {
	got, converted, err := clone.HTTPToSSH("https://github.com/pedromvgomes/gt", map[string]string{"github.com": "github-personal"})
	if err != nil {
		t.Fatalf("HTTPToSSH() error = %v", err)
	}
	if !converted {
		t.Fatal("HTTPToSSH() converted = false, want true")
	}
	if want := "git@github-personal:pedromvgomes/gt.git"; got != want {
		t.Fatalf("HTTPToSSH() = %q, want %q", got, want)
	}
}

func TestResolveRepoURLHonorsPromptNo(t *testing.T) {
	writeSSHConfig(t, "")
	var stderr strings.Builder
	inv := testInvocation("n\n", ioDiscard{}, &stderr, true)
	got, err := clone.ResolveRepoURL(inv, config.Default(), clone.Options{
		RepoURL: "https://github.com/pedromvgomes/gt.git",
	})
	if err != nil {
		t.Fatalf("ResolveRepoURL() error = %v", err)
	}
	if want := "https://github.com/pedromvgomes/gt.git"; got != want {
		t.Fatalf("ResolveRepoURL() = %q, want %q", got, want)
	}
	if want := "HTTPS repository URL detected; equivalent SSH URL: git@github.com:pedromvgomes/gt.git"; !strings.Contains(stderr.String(), want) {
		t.Fatalf("stderr = %q, missing %q", stderr.String(), want)
	}
}

func TestRunInvokesSetupTemplates(t *testing.T) {
	t.Chdir(t.TempDir())
	runner := &fakeGitRunner{
		responses: map[string]git.Result{
			"--git-dir=.bare remote show origin": {Stdout: "  HEAD branch: main\n"},
		},
	}
	inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)
	cfg := config.Default()
	cfg.Setup = config.Setup{Templates: []config.Template{
		{Name: "marker", Match: []string{"*"}, Run: `touch "$GT_WORKDIR/setup-ran.txt"`},
	}}

	err := clone.Run(context.Background(), runner, inv, cfg, clone.Options{
		RepoURL:     "git@github.com:pedromvgomes/gt.git",
		NoSetupAuth: true,
		YesSetup:    true,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join("gt", "main", "setup-ran.txt")); err != nil {
		t.Fatalf("expected setup template to run: %v", err)
	}
}

func TestRunExecutesSetupInsideWorktreesNeverAtTheRoot(t *testing.T) {
	t.Chdir(t.TempDir())
	runner := &fakeGitRunner{responses: map[string]git.Result{
		"--git-dir=.bare remote show origin": {Stdout: "  HEAD branch: main\n"},
	}}
	inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)
	cfg := config.Default()
	cfg.Setup = config.Setup{Templates: []config.Template{
		{Name: "marker", Match: []string{"*"}, Run: `printf '%s' "$GT_SETUP_PHASE" > ran.txt`},
	}}

	err := clone.Run(context.Background(), runner, inv, cfg, clone.Options{
		RepoURL:     "git@github.com:pedromvgomes/gt.git",
		NoSetupAuth: true,
		YesSetup:    true,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join("gt", "ran.txt")); err == nil {
		t.Fatal("setup ran at the bare root")
	}
	data, err := os.ReadFile(filepath.Join("gt", "main", "ran.txt"))
	if err != nil {
		t.Fatalf("expected setup to run in the default-branch worktree: %v", err)
	}
	if string(data) != "worktree" {
		t.Fatalf("GT_SETUP_PHASE = %q, want worktree", data)
	}
}

func TestRunSetupFailureLeavesWorktreesInPlace(t *testing.T) {
	t.Chdir(t.TempDir())
	runner := &fakeGitRunner{responses: map[string]git.Result{
		"--git-dir=.bare remote show origin": {Stdout: "  HEAD branch: main\n"},
	}}
	inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)
	cfg := config.Default()
	cfg.Setup = config.Setup{Templates: []config.Template{
		{Name: "boom", Match: []string{"*"}, Run: "exit 1"},
	}}

	err := clone.Run(context.Background(), runner, inv, cfg, clone.Options{
		RepoURL:     "git@github.com:pedromvgomes/gt.git",
		NoSetupAuth: true,
		YesSetup:    true,
	})
	if err == nil || !strings.Contains(err.Error(), "gt setup --from boom") {
		t.Fatalf("Run() error = %v, want the failing template's resume point", err)
	}
	for _, path := range []string{filepath.Join("gt", ".bare"), filepath.Join("gt", "main")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("expected %s to survive the setup failure: %v", path, err)
		}
	}
}

func TestRunExecutesSetupInDefaultAndScratchWorktrees(t *testing.T) {
	t.Chdir(t.TempDir())
	runner := &fakeGitRunner{responses: map[string]git.Result{
		"--git-dir=.bare remote show origin": {Stdout: "  HEAD branch: main\n"},
	}}
	inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)
	cfg := config.Default()
	cfg.Setup = config.Setup{Templates: []config.Template{
		{Name: "marker", Match: []string{"*"}, Run: `touch "$GT_WORKDIR/setup-ran.txt"`},
	}}

	err := clone.Run(context.Background(), runner, inv, cfg, clone.Options{
		RepoURL:     "git@github.com:pedromvgomes/gt.git",
		NoSetupAuth: true,
		YesSetup:    true,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	for _, dir := range []string{"main", "scratch"} {
		if _, err := os.Stat(filepath.Join("gt", dir, "setup-ran.txt")); err != nil {
			t.Fatalf("expected setup to run in the %s worktree: %v", dir, err)
		}
	}
}

func TestRunReportsAScratchFailureAfterFinishingTheClone(t *testing.T) {
	t.Chdir(t.TempDir())
	root := filepath.Join(mustGetwd(t), "gt")
	runner := &fakeGitRunner{
		responses: map[string]git.Result{
			"--git-dir=.bare remote show origin": {Stdout: "  HEAD branch: main\n"},
		},
		errs: map[string]error{
			gitDirKey(root, "worktree", "add", "--detach", filepath.Join(root, "scratch"), "origin/main"): errors.New("boom"),
		},
	}
	var stdout, stderr strings.Builder
	inv := testInvocation("", &stdout, &stderr, false)
	cfg := config.Default()
	cfg.Setup = config.Setup{Templates: []config.Template{
		{Name: "marker", Match: []string{"*"}, Run: `touch "$GT_WORKDIR/setup-ran.txt"`},
	}}

	err := clone.Run(context.Background(), runner, inv, cfg, clone.Options{
		RepoURL:     "git@github.com:pedromvgomes/gt.git",
		NoSetupAuth: true,
		YesSetup:    true,
	})
	if err == nil || !strings.Contains(err.Error(), "gt scratch") {
		t.Fatalf("Run() error = %v, want the scratch failure naming 'gt scratch'", err)
	}
	if _, err := os.Stat(filepath.Join("gt", "main", "setup-ran.txt")); err != nil {
		t.Fatalf("expected setup to still run in the default-branch worktree: %v", err)
	}
	if _, err := os.Stat(filepath.Join("gt", "scratch")); err == nil {
		t.Fatal("scratch worktree exists although creating it failed")
	}
	if strings.Contains(stdout.String(), "scratch") {
		t.Fatalf("stdout = %q, want no scratch worktree listed or set up", stdout.String())
	}
	if want := "Could not create the scratch worktree: boom"; !strings.Contains(stderr.String(), want) {
		t.Fatalf("stderr = %q, missing %q", stderr.String(), want)
	}
}

func hasCall(calls [][]string, want []string) bool {
	for _, call := range calls {
		if reflect.DeepEqual(call, want) {
			return true
		}
	}
	return false
}

// repoTemplateRunner checks out a committed .gt.yaml into every worktree it
// adds, so clone sees a repository that declares its own setup templates.
type repoTemplateRunner struct {
	fakeGitRunner
	gtYAML string
}

func (r *repoTemplateRunner) Run(ctx context.Context, dir string, args ...string) (git.Result, error) {
	res, err := r.fakeGitRunner.Run(ctx, dir, args...)
	if err != nil {
		return res, err
	}
	if target, ok := worktreeAddTarget(dir, args); ok {
		if err := os.WriteFile(filepath.Join(target, ".gt.yaml"), []byte(r.gtYAML), 0o644); err != nil {
			return git.Result{}, err
		}
	}
	return res, nil
}

func TestRunRefusesRepoTemplatesWithoutTTY(t *testing.T) {
	t.Chdir(t.TempDir())
	runner := &repoTemplateRunner{
		fakeGitRunner: fakeGitRunner{responses: map[string]git.Result{
			"--git-dir=.bare remote show origin": {Stdout: "  HEAD branch: main\n"},
		}},
		gtYAML: "setup:\n  templates:\n    - name: repo\n      run: touch repo-ran.txt\n",
	}
	inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)
	cfg := config.Default()
	cfg.Setup = config.Setup{Templates: []config.Template{
		{Name: "global", Match: []string{"*"}, Run: "touch global-ran.txt"},
	}}

	err := clone.Run(context.Background(), runner, inv, cfg, clone.Options{
		RepoURL:     "git@github.com:pedromvgomes/gt.git",
		NoSetupAuth: true,
	})
	if err == nil || !strings.Contains(err.Error(), "without a TTY") {
		t.Fatalf("Run() error = %v, want the untrusted-template refusal", err)
	}
	for _, dir := range []string{"gt", filepath.Join("gt", "main")} {
		for _, marker := range []string{"repo-ran.txt", "global-ran.txt"} {
			if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
				t.Fatalf("%s ran in %s although the plan was refused", marker, dir)
			}
		}
	}
}

func TestRunConfirmsRepoAndGlobalTemplatesOnce(t *testing.T) {
	t.Chdir(t.TempDir())
	runner := &repoTemplateRunner{
		fakeGitRunner: fakeGitRunner{responses: map[string]git.Result{
			"--git-dir=.bare remote show origin": {Stdout: "  HEAD branch: main\n"},
		}},
		gtYAML: "setup:\n  templates:\n    - name: repo\n      run: touch repo-ran.txt\n",
	}
	var stderr strings.Builder
	inv := testInvocation("y\n", ioDiscard{}, &stderr, true)
	cfg := config.Default()
	cfg.Setup = config.Setup{Templates: []config.Template{
		{Name: "global", Match: []string{"*"}, Run: "touch global-ran.txt"},
	}}

	err := clone.Run(context.Background(), runner, inv, cfg, clone.Options{
		RepoURL:     "git@github.com:pedromvgomes/gt.git",
		NoSetupAuth: true,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if n := strings.Count(stderr.String(), "Run these?"); n != 1 {
		t.Fatalf("prompted %d times, want 1; stderr = %q", n, stderr.String())
	}
	for _, marker := range []string{"repo-ran.txt", "global-ran.txt"} {
		if _, err := os.Stat(filepath.Join("gt", "main", marker)); err != nil {
			t.Fatalf("expected %s in the default-branch worktree: %v", marker, err)
		}
		if _, err := os.Stat(filepath.Join("gt", marker)); err == nil {
			t.Fatalf("%s ran at the bare root", marker)
		}
	}
}

func TestRunSkipsSetupWhenNoSetup(t *testing.T) {
	t.Chdir(t.TempDir())
	runner := &fakeGitRunner{responses: map[string]git.Result{
		"--git-dir=.bare remote show origin": {Stdout: "  HEAD branch: main\n"},
	}}
	inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)
	cfg := config.Default()
	cfg.Setup = config.Setup{Templates: []config.Template{
		{Name: "marker", Match: []string{"*"}, Run: `touch "$GT_WORKDIR/setup-ran.txt"`},
	}}

	err := clone.Run(context.Background(), runner, inv, cfg, clone.Options{
		RepoURL:     "git@github.com:pedromvgomes/gt.git",
		NoSetupAuth: true,
		NoSetup:     true,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join("gt", "main", "setup-ran.txt")); err == nil {
		t.Fatal("setup ran despite --no-setup")
	}
}

func TestRunInvokesSetAuthWhenEnabled(t *testing.T) {
	t.Chdir(t.TempDir())
	runner := &fakeGitRunner{
		responses: map[string]git.Result{
			"--git-dir=.bare remote show origin": {
				Stdout: "  HEAD branch: main\n",
			},
		},
	}
	authRunner := &fakeCommandRunner{
		paths: map[string]bool{"direnv": true},
		responses: map[string]setauthResult{
			"gh api user --jq .login": {stdout: "pedromvgomes\n"},
		},
		env: map[string]string{"SHELL": "zsh"},
	}
	inv := testInvocation("\n", ioDiscard{}, ioDiscard{}, true)

	err := clone.Run(context.Background(), runner, inv, config.Default(), clone.Options{
		RepoURL:    "git@github.com:pedromvgomes/gt.git",
		AuthRunner: authRunner,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join("gt", ".envrc")); err != nil {
		t.Fatalf("expected .envrc to exist: %v", err)
	}
	if !authRunner.hasCall("direnv allow " + filepath.Join(mustGetwd(t), "gt")) {
		t.Fatalf("set-auth calls = %#v, missing direnv allow", authRunner.calls)
	}
}

func TestResolveAliasUsesUserAlias(t *testing.T) {
	inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)
	ssh := config.SSH{
		HostAliases: map[string]string{"github.com": "github-personal"},
		UserAliases: map[string]map[string]string{
			"pedro-work": {"github.com": "github-work"},
		},
	}
	got, err := clone.ResolveAlias(inv, ssh, "github.com", "pedro-work")
	if err != nil {
		t.Fatalf("ResolveAlias() error = %v", err)
	}
	if got != "github-work" {
		t.Fatalf("ResolveAlias() = %q, want github-work", got)
	}
}

func TestResolveAliasFallsBackWhenUserMissing(t *testing.T) {
	var errBuf strings.Builder
	inv := testInvocation("", ioDiscard{}, &errBuf, false)
	ssh := config.SSH{
		HostAliases: map[string]string{"github.com": "github-personal"},
		UserAliases: map[string]map[string]string{
			"pedromvgomes": {"github.com": "github-personal"},
		},
	}
	got, err := clone.ResolveAlias(inv, ssh, "github.com", "ghost")
	if err != nil {
		t.Fatalf("ResolveAlias() error = %v", err)
	}
	if got != "github-personal" {
		t.Fatalf("ResolveAlias() = %q, want github-personal (fallback)", got)
	}
	if !strings.Contains(errBuf.String(), `user "ghost"`) {
		t.Fatalf("expected fallback warning, got %q", errBuf.String())
	}
}

func TestResolveAliasSingleMatchPicksSilently(t *testing.T) {
	inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)
	ssh := config.SSH{
		UserAliases: map[string]map[string]string{
			"pedro-work": {"github.com": "github-work"},
		},
	}
	got, err := clone.ResolveAlias(inv, ssh, "github.com", "")
	if err != nil {
		t.Fatalf("ResolveAlias() error = %v", err)
	}
	if got != "github-work" {
		t.Fatalf("ResolveAlias() = %q, want github-work", got)
	}
}

func TestResolveAliasMultipleMatchesPrompts(t *testing.T) {
	var stdout strings.Builder
	inv := testInvocation("2\n", &stdout, ioDiscard{}, true)
	ssh := config.SSH{
		UserAliases: map[string]map[string]string{
			"alice": {"github.com": "github-alice"},
			"bob":   {"github.com": "github-bob"},
		},
	}
	got, err := clone.ResolveAlias(inv, ssh, "github.com", "")
	if err != nil {
		t.Fatalf("ResolveAlias() error = %v", err)
	}
	if got != "github-bob" {
		t.Fatalf("ResolveAlias() = %q, want github-bob", got)
	}
	// The listed numbers are the ones the answer picks by.
	for _, want := range []string{"  [1] alice -> github-alice\n", "  [2] bob -> github-bob\n"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("stdout = %q, missing %q", stdout.String(), want)
		}
	}
}

func TestResolveAliasFallsBackToHostAliases(t *testing.T) {
	inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)
	ssh := config.SSH{
		HostAliases: map[string]string{"github.com": "github-personal"},
	}
	got, err := clone.ResolveAlias(inv, ssh, "github.com", "")
	if err != nil {
		t.Fatalf("ResolveAlias() error = %v", err)
	}
	if got != "github-personal" {
		t.Fatalf("ResolveAlias() = %q, want github-personal", got)
	}
}

func TestResolveRepoURLAppliesUserAlias(t *testing.T) {
	inv := testInvocation("Y\n", ioDiscard{}, ioDiscard{}, true)
	cfg := config.Default()
	cfg.SSH.UserAliases = map[string]map[string]string{
		"pedro-work": {"github.com": "github-work"},
	}
	got, err := clone.ResolveRepoURL(inv, cfg, clone.Options{
		RepoURL: "https://github.com/pedromvgomes/gt.git",
		User:    "pedro-work",
	})
	if err != nil {
		t.Fatalf("ResolveRepoURL() error = %v", err)
	}
	if want := "git@github-work:pedromvgomes/gt.git"; got != want {
		t.Fatalf("ResolveRepoURL() = %q, want %q", got, want)
	}
}

func TestResolveRepoURLForceSSHSkipsPrompt(t *testing.T) {
	inv := testInvocation("n\n", ioDiscard{}, ioDiscard{}, true)
	got, err := clone.ResolveRepoURL(inv, config.Default(), clone.Options{
		RepoURL:  "https://github.com/pedromvgomes/gt.git",
		ForceSSH: true,
	})
	if err != nil {
		t.Fatalf("ResolveRepoURL() error = %v", err)
	}
	if want := "git@github.com:pedromvgomes/gt.git"; got != want {
		t.Fatalf("ResolveRepoURL() = %q, want %q", got, want)
	}
}

func TestResolveRepoURLNoSSHKeepsHTTPS(t *testing.T) {
	inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)
	got, err := clone.ResolveRepoURL(inv, config.Default(), clone.Options{
		RepoURL: "https://github.com/pedromvgomes/gt.git",
		NoSSH:   true,
	})
	if err != nil {
		t.Fatalf("ResolveRepoURL() error = %v", err)
	}
	if want := "https://github.com/pedromvgomes/gt.git"; got != want {
		t.Fatalf("ResolveRepoURL() = %q, want %q", got, want)
	}
}

func TestParseSSHURL(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		ok   bool
		host string
	}{
		{name: "plain", raw: "git@github.com:pedromvgomes/gt.git", ok: true, host: "github.com"},
		{name: "no_dot_git", raw: "git@github.com:pedromvgomes/gt", ok: true, host: "github.com"},
		{name: "alias_host", raw: "git@github-personal:o/r.git", ok: true, host: "github-personal"},
		{name: "https_rejected", raw: "https://github.com/o/r.git", ok: false},
		{name: "missing_owner", raw: "git@github.com:gt.git", ok: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			host, _, _, ok := clone.ParseSSHURL(tt.raw)
			if ok != tt.ok {
				t.Fatalf("ok = %v, want %v", ok, tt.ok)
			}
			if ok && host != tt.host {
				t.Fatalf("host = %q, want %q", host, tt.host)
			}
		})
	}
}

func TestCanonicalHostReversesAliasMaps(t *testing.T) {
	ssh := config.SSH{
		HostAliases: map[string]string{"github.com": "github-personal"},
		UserAliases: map[string]map[string]string{
			"pedro-work": {"github.com": "github-work"},
		},
	}
	if got := clone.CanonicalHost(ssh, "github-personal"); got != "github.com" {
		t.Fatalf("CanonicalHost(github-personal) = %q, want github.com", got)
	}
	if got := clone.CanonicalHost(ssh, "github-work"); got != "github.com" {
		t.Fatalf("CanonicalHost(github-work) = %q, want github.com", got)
	}
	if got := clone.CanonicalHost(ssh, "gitlab.com"); got != "gitlab.com" {
		t.Fatalf("CanonicalHost(gitlab.com) = %q, want gitlab.com (unchanged)", got)
	}
}

func TestResolveRepoURLRewritesSSHInput(t *testing.T) {
	inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)
	cfg := config.Default()
	cfg.SSH.HostAliases = map[string]string{"github.com": "github-personal"}
	got, err := clone.ResolveRepoURL(inv, cfg, clone.Options{
		RepoURL: "git@github.com:wardnet/wardnet.git",
	})
	if err != nil {
		t.Fatalf("ResolveRepoURL() error = %v", err)
	}
	if want := "git@github-personal:wardnet/wardnet.git"; got != want {
		t.Fatalf("ResolveRepoURL() = %q, want %q", got, want)
	}
}

func TestResolveRepoURLLeavesAlreadyAliasedSSH(t *testing.T) {
	inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)
	cfg := config.Default()
	cfg.SSH.HostAliases = map[string]string{"github.com": "github-personal"}
	in := "git@github-personal:wardnet/wardnet.git"
	got, err := clone.ResolveRepoURL(inv, cfg, clone.Options{RepoURL: in})
	if err != nil {
		t.Fatalf("ResolveRepoURL() error = %v", err)
	}
	if got != in {
		t.Fatalf("ResolveRepoURL() = %q, want unchanged %q", got, in)
	}
}

func TestResolveRepoURLSSHInputUnchangedWhenNoAlias(t *testing.T) {
	inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)
	in := "git@github.com:wardnet/wardnet.git"
	got, err := clone.ResolveRepoURL(inv, config.Default(), clone.Options{RepoURL: in})
	if err != nil {
		t.Fatalf("ResolveRepoURL() error = %v", err)
	}
	if got != in {
		t.Fatalf("ResolveRepoURL() = %q, want unchanged %q", got, in)
	}
}

func writeSSHConfig(t *testing.T, content string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	prev := clone.SSHConfigPath
	clone.SSHConfigPath = path
	t.Cleanup(func() { clone.SSHConfigPath = prev })
}

func TestResolveAliasFallsBackToSSHConfigSingleMatch(t *testing.T) {
	writeSSHConfig(t, `
Host github-personal
  Hostname github.com
  IdentityFile ~/.ssh/personal_key
`)
	var stderr strings.Builder
	inv := testInvocation("", ioDiscard{}, &stderr, false)
	got, err := clone.ResolveAlias(inv, config.SSH{}, "github.com", "")
	if err != nil {
		t.Fatalf("ResolveAlias() error = %v", err)
	}
	if got != "github-personal" {
		t.Fatalf("ResolveAlias() = %q, want github-personal", got)
	}
	if want := `using SSH alias "github-personal" from ~/.ssh/config (Hostname matches github.com)`; !strings.Contains(stderr.String(), want) {
		t.Fatalf("stderr = %q, missing %q", stderr.String(), want)
	}
}

func TestResolveAliasFallsBackToSSHConfigPromptsOnMultiple(t *testing.T) {
	writeSSHConfig(t, `
Host github.com
  Hostname github.com
  IdentityFile ~/.ssh/work_key

Host github-personal
  Hostname github.com
  IdentityFile ~/.ssh/personal_key
`)
	var stdout, stderr strings.Builder
	inv := testInvocation("2\n", &stdout, &stderr, true)
	got, err := clone.ResolveAlias(inv, config.SSH{}, "github.com", "")
	if err != nil {
		t.Fatalf("ResolveAlias() error = %v", err)
	}
	if got != "github-personal" {
		t.Fatalf("ResolveAlias() = %q, want github-personal", got)
	}
	// The listed numbers are the ones the answer picks by.
	for _, want := range []string{
		"  [1] github.com  (IdentityFile: ",
		"  [2] github-personal  (IdentityFile: ",
		"  [3] keep github.com (no rewrite)\n",
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("stdout = %q, missing %q", stdout.String(), want)
		}
	}
	if want := "host_aliases:\n    github.com: github-personal"; !strings.Contains(stderr.String(), want) {
		t.Fatalf("stderr = %q, want the hint to persist the choice (%q)", stderr.String(), want)
	}
}

func TestResolveAliasFallsBackKeepHostOption(t *testing.T) {
	writeSSHConfig(t, `
Host github.com
  Hostname github.com

Host github-personal
  Hostname github.com
`)
	inv := testInvocation("3\n", ioDiscard{}, ioDiscard{}, true)
	got, err := clone.ResolveAlias(inv, config.SSH{}, "github.com", "")
	if err != nil {
		t.Fatalf("ResolveAlias() error = %v", err)
	}
	if got != "github.com" {
		t.Fatalf("ResolveAlias() = %q, want github.com (kept)", got)
	}
}

func TestResolveAliasFallsBackNonInteractiveMultipleKeepsHost(t *testing.T) {
	writeSSHConfig(t, `
Host github.com
  Hostname github.com

Host github-personal
  Hostname github.com
`)
	var stderr strings.Builder
	inv := testInvocation("", ioDiscard{}, &stderr, false)
	got, err := clone.ResolveAlias(inv, config.SSH{}, "github.com", "")
	if err != nil {
		t.Fatalf("ResolveAlias() error = %v", err)
	}
	if got != "github.com" {
		t.Fatalf("ResolveAlias() = %q, want github.com (kept on non-interactive multi-match)", got)
	}
	if want := "multiple SSH aliases for github.com in ~/.ssh/config"; !strings.Contains(stderr.String(), want) {
		t.Fatalf("stderr = %q, missing %q", stderr.String(), want)
	}
}

func TestResolveAliasIgnoresWildcardSSHHosts(t *testing.T) {
	writeSSHConfig(t, `
Host *
  ForwardAgent yes

Host github.com
  Hostname github.com
`)
	inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)
	got, err := clone.ResolveAlias(inv, config.SSH{}, "github.com", "")
	if err != nil {
		t.Fatalf("ResolveAlias() error = %v", err)
	}
	// The only non-wildcard match has Hostname github.com == alias github.com,
	// so the alias resolves to itself; returning host unchanged is correct.
	if got != "github.com" {
		t.Fatalf("ResolveAlias() = %q, want github.com", got)
	}
}

func mustGetwd(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return wd
}

type fakeGitRunner struct {
	calls     [][]string
	responses map[string]git.Result
	errs      map[string]error
}

func (f *fakeGitRunner) Run(_ context.Context, dir string, args ...string) (git.Result, error) {
	f.calls = append(f.calls, append([]string(nil), args...))
	key := strings.Join(args, " ")
	if err := f.errs[key]; err != nil {
		return git.Result{}, err
	}
	if len(args) == 4 && reflect.DeepEqual(args[:2], []string{"clone", "--bare"}) {
		if err := os.MkdirAll(args[3], 0o755); err != nil {
			return git.Result{}, err
		}
	}
	if target, ok := worktreeAddTarget(dir, args); ok {
		if err := os.MkdirAll(target, 0o755); err != nil {
			return git.Result{}, err
		}
	}
	if result, ok := f.responses[key]; ok {
		return result, nil
	}
	return git.Result{}, nil
}

// worktreeAddTarget returns the directory a `git worktree add` call checks
// out into: its first positional argument, skipping flags and the value of
// -b/-B.
func worktreeAddTarget(dir string, args []string) (string, bool) {
	for i := 0; i+1 < len(args); i++ {
		if args[i] != "worktree" || args[i+1] != "add" {
			continue
		}
		for j := i + 2; j < len(args); j++ {
			switch {
			case args[j] == "-b" || args[j] == "-B":
				j++
			case strings.HasPrefix(args[j], "-"):
			default:
				target := args[j]
				if !filepath.IsAbs(target) && dir != "" {
					target = filepath.Join(dir, target)
				}
				return target, true
			}
		}
		return "", false
	}
	return "", false
}

type ioDiscard struct{}

func (ioDiscard) Write(p []byte) (int, error) {
	return len(p), nil
}

func TestFakeRunnerCanReturnErrors(t *testing.T) {
	expected := errors.New("boom")
	runner := &fakeGitRunner{errs: map[string]error{"status": expected}}
	_, err := runner.Run(context.Background(), "", "status")
	if !errors.Is(err, expected) {
		t.Fatalf("Run() error = %v, want %v", err, expected)
	}
}

// Cloning is not idempotent, so an unusable --profile has to fail before the
// folder exists; otherwise the obvious retry reports "folder already exists"
// instead of the real error.
func TestRunRejectsBadProfileBeforeCloning(t *testing.T) {
	cfg := config.Default()
	cfg.Profiles = []config.Profile{{Name: "work", Env: map[string]string{"CODEX_HOME": "/w"}}}
	cases := map[string]struct {
		opts clone.Options
		want string
	}{
		"unknown name":              {opts: clone.Options{Profile: "typo"}, want: `unknown profile "typo"`},
		"profile without auth step": {opts: clone.Options{Profile: "work", NoSetupAuth: true}, want: "drop --no-setup-auth"},
		"opt-out without auth step": {opts: clone.Options{NoProfile: true, NoSetupAuth: true}, want: "drop --no-setup-auth"},
	}
	for name, tc := range cases {
		opts := tc.opts
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			opts.RepoURL = "git@github.com:pedromvgomes/gt.git"
			inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)
			runner := &fakeGitRunner{}
			err := clone.Run(context.Background(), runner, inv, cfg, opts)
			if err == nil {
				t.Fatal("Run() succeeded, want error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Run() error = %v, want it to contain %q", err, tc.want)
			}
			if len(runner.calls) != 0 {
				t.Fatalf("ran %#v, want nothing before validation", runner.calls)
			}
			if entries, _ := os.ReadDir(dir); len(entries) != 0 {
				t.Fatalf("created %#v, want nothing on disk", entries)
			}
		})
	}
}

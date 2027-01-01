package tests

import (
	"strings"
	"testing"

	"github.com/pedromvgomes/gt/v6/internal/app"
	gtcli "github.com/pedromvgomes/gt/v6/internal/cli"
	"github.com/pedromvgomes/gt/v6/internal/repogov"
	"github.com/pedromvgomes/gt/v6/internal/repospec"
	vcli "go.vipengele.org/cli/core"
)

func TestRepoInitUsesOriginDefaultBranch(t *testing.T) {
	env, _ := appEnv(t)
	dir := env.WorkDir
	gitOut(t, dir, "init", "-b", "feature/current")
	gitOut(t, dir, "-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "--allow-empty", "-m", "initial")
	gitOut(t, dir, "update-ref", "refs/remotes/origin/release/stable", "HEAD")
	gitOut(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/release/stable")

	got := runApp(t, devApp(), env, "repo", "init")
	if got.code != 0 || !strings.Contains(got.stdout, "release/stable") {
		t.Fatalf("init = %+v, want the full default branch in the summary", got)
	}
	declared, err := repospec.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if branch := declared.Settings.BranchProtection.Branch; branch != "release/stable" {
		t.Errorf("branch = %q, want release/stable", branch)
	}
}

func TestSettingsWarnAboutDefaultBranchWithoutProposingAWrite(t *testing.T) {
	env, _ := appEnv(t)
	gitOut(t, env.WorkDir, "init", "-b", "main")
	gitOut(t, env.WorkDir, "remote", "add", "origin", "https://github.com/pedromvgomes/demo.git")
	if err := repogov.SaveSpec(env.WorkDir, repospec.Default()); err != nil {
		t.Fatal(err)
	}

	gh := alignedGH(t)
	gh.responses["repos/pedromvgomes/demo"] = strings.Replace(compliantRepoJSON, "{", `{"default_branch":"trunk",`, 1)
	a := vcli.New(app.Identity(), vcli.WithQuiet())
	for _, cmd := range gtcli.Commands(gtcli.Deps{GH: gh}) {
		a.Add(cmd)
	}
	for _, args := range [][]string{{"repo", "settings", "diff"}, {"repo", "settings", "apply", "--yes"}} {
		got := runApp(t, a, env, args...)
		if got.code != 0 || !strings.Contains(got.stderr, "trunk") || !strings.Contains(got.stderr, "main") {
			t.Errorf("%v = %+v, want a warning naming both branches", args, got)
		}
		if strings.Contains(got.stdout, "setting(s) to change") || callIndex(gh, "--method PATCH") >= 0 {
			t.Errorf("%v proposes or applies a change for a warning: %+v, calls %v", args, got, gh.calls)
		}
	}
}

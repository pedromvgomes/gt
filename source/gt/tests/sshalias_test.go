package tests

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pedromvgomes/gt/v5/internal/clone"
	"github.com/pedromvgomes/gt/v5/internal/config"
	"github.com/pedromvgomes/gt/v5/internal/git"
	"github.com/pedromvgomes/gt/v5/internal/sshalias"
)

func TestURLsAddTheHostAnAliasStandsFor(t *testing.T) {
	writeSSHConfig(t, "Host github-found\n  Hostname github.com\n")
	ssh := config.SSH{
		HostAliases: map[string]string{"github.com": "github-personal"},
		UserAliases: map[string]map[string]string{"work": {"github.com": "github-work"}},
	}
	for in, canonical := range map[string]string{
		"git@github-personal:acme/app.git":          "git@github.com:acme/app.git",
		"git@github-work:acme/app.git":              "git@github.com:acme/app.git",
		"git@github-found:acme/app.git":             "git@github.com:acme/app.git",
		"github-work:acme/app@v2.git":               "github.com:acme/app@v2.git",
		"ssh://git@github-work/acme/app.git":        "ssh://git@github.com/acme/app.git",
		"ssh://git@github-work:22/acme/github-work": "ssh://git@github.com:22/acme/github-work",
		"git@github.com:acme/app.git":               "",
		"https://github-work/acme/app":              "",
		"github-work/acme/app":                      "",
		"/srv/github-work:acme/app.git":             "",
		"github-work":                               "",
		"":                                          "",
	} {
		want := []string{in}
		if canonical != "" {
			want = append(want, canonical)
		}
		if got := sshalias.URLs(ssh, in); !slices.Equal(got, want) {
			t.Errorf("URLs(%q) = %q, want %q", in, got, want)
		}
	}
}

func aliasedConfig(pattern string) config.Config {
	cfg := config.Default()
	cfg.SSH.HostAliases = map[string]string{"github.com": "github-personal"}
	cfg.Profiles = []config.Profile{{Name: "personal", Match: []string{pattern}, Env: map[string]string{"CODEX_HOME": "/p"}}}
	cfg.Setup.Templates = []config.Template{{Name: "marker", Match: []string{pattern}, Run: `printf %s "$GT_REPO_URL" > ran.txt`}}
	return cfg
}

// The clone URL is rewritten to the alias before anything is matched against it.
func TestCloneThroughAnAliasAppliesProfilesAndTemplates(t *testing.T) {
	for _, pattern := range []string{"github.com:acme/*", "github-personal:acme/*"} {
		t.Run(pattern, func(t *testing.T) {
			t.Chdir(t.TempDir())
			runner := &fakeGitRunner{responses: map[string]git.Result{
				"--git-dir=.bare remote show origin": {Stdout: "  HEAD branch: main\n"},
			}}
			auth := &fakeCommandRunner{paths: map[string]bool{"direnv": true}, env: map[string]string{"SHELL": "zsh"}}
			inv := testInvocation("", ioDiscard{}, ioDiscard{}, false)

			err := clone.Run(context.Background(), runner, inv, aliasedConfig(pattern), clone.Options{
				RepoURL: "git@github.com:acme/app.git", User: "me", AuthRunner: auth, YesSetup: true,
			})
			if err != nil {
				t.Fatal(err)
			}

			envrc, err := os.ReadFile("app/.envrc")
			if err != nil {
				t.Fatal(err)
			}
			assertContains(t, ".envrc", string(envrc), `export CODEX_HOME="/p"`)
			ran, err := os.ReadFile("app/main/ran.txt")
			if err != nil {
				t.Fatalf("the template did not run: %v", err)
			}
			if string(ran) != "git@github-personal:acme/app.git" {
				t.Errorf("GT_REPO_URL = %q, want the origin as it is", ran)
			}
		})
	}
}

// gt setup and gt set-auth read the aliased origin of a clone that exists.
func TestCommandsInAnAliasedCloneApplyProfilesAndTemplates(t *testing.T) {
	env, configHome := appEnv(t)
	if err := os.MkdirAll(filepath.Join(configHome, "gt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configHome, "gt", "config.yaml"), []byte(`
ssh:
  host_aliases:
    github.com: github-personal
profiles:
  - name: personal
    match: ["github.com:acme/*"]
    env:
      CODEX_HOME: /p
setup:
  templates:
    - name: marker
      match: ["github.com:acme/*"]
      run: "true"
`), 0o600); err != nil {
		t.Fatal(err)
	}
	gitOut(t, ".", "init", "-q", "-b", "main")
	gitOut(t, ".", "remote", "add", "origin", "git@github-personal:acme/app.git")

	plain := runApp(t, devApp(), env, "setup", "--dry-run")
	assertContains(t, "gt setup --dry-run", plain.stdout+plain.stderr, "marker")

	gitOut(t, ".", "clone", "-q", "--bare", ".", ".bare")
	if err := os.RemoveAll(".git"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(".git", []byte("gitdir: ./.bare\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitOut(t, ".", "--git-dir=.bare", "remote", "set-url", "origin", "git@github-personal:acme/app.git")
	if err := os.Mkdir("main", 0o755); err != nil {
		t.Fatal(err)
	}

	bare := runApp(t, devApp(), env, "setup", "--dry-run")
	assertContains(t, "gt setup --dry-run in a managed root", bare.stdout+bare.stderr, "marker")

	bin := t.TempDir()
	for _, tool := range []string{"direnv", "gh"} {
		if err := os.WriteFile(filepath.Join(bin, tool), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(filepath.ListSeparator)+os.Getenv("PATH"))
	auth := runApp(t, devApp(), env, "set-auth", "--user", "me", "--yes")
	envrc, err := os.ReadFile(".envrc")
	if err != nil {
		t.Fatalf("no .envrc: %v\n%s", err, strings.TrimSpace(auth.stderr))
	}
	assertContains(t, ".envrc", string(envrc), `export CODEX_HOME="/p"`)
}

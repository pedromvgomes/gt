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
	"github.com/pedromvgomes/gt/v5/internal/setauth"
	"github.com/pedromvgomes/gt/v5/internal/setup"
	"github.com/pedromvgomes/gt/v5/internal/sshalias"
)

func TestURLsAddTheHostAnAliasStandsFor(t *testing.T) {
	writeSSHConfig(t, "Host github-found other\n  User git\nHost github-found\n  Hostname GitHub.com\n  Hostname gitlab.com\n"+
		"Host github-found\n  Hostname gitlab.com\nHost corp\n  Hostname gitlab.%h # work\n"+
		"Host \"quoted\"\n  Hostname \"github.com\"\nHost github-any-*\n  Hostname github.com\n"+
		"Match originalhost by-port exec \"test %p = 2022\"\n  Hostname github.com\n"+
		"Match originalhost by-user user git\n  Hostname github.com\n")
	ssh := config.SSH{
		HostAliases: map[string]string{"github.com": " github-personal "},
		UserAliases: map[string]map[string]string{"work": {"github.com": " github-work"}},
	}
	for in, canonical := range map[string]string{
		"git@github-personal:acme/app.git":          "git@github.com:acme/app.git",
		"git@github-work:acme/app.git":              "git@github.com:acme/app.git",
		"git@github-found:acme/app.git":             "git@github.com:acme/app.git",
		"git@by-user:acme/app.git":                  "git@github.com:acme/app.git",
		"ssh://git@by-user:22/acme/app.git":         "ssh://git@github.com:22/acme/app.git",
		"git@github-any-1:acme/app.git":             "git@github.com:acme/app.git",
		"git@quoted:acme/app.git":                   "git@github.com:acme/app.git",
		"git@[by-user]:acme/app.git":                "git@[github.com]:acme/app.git",
		"git@[by-user:22]:acme/app.git":             "git@[github.com:22]:acme/app.git",
		"ssh://git@[by-user]:22/acme/app.git":       "ssh://git@[github.com]:22/acme/app.git",
		"ssh://git@by-port:2022/acme/app.git":       "ssh://git@github.com:2022/acme/app.git",
		"ssh://git@by-port:22/acme/app.git":         "",
		"git+ssh://git@github-work/acme/app.git":    "git+ssh://git@github.com/acme/app.git",
		"ssh+git://git@by-user/acme/app.git":        "ssh+git://git@github.com/acme/app.git",
		"me@corp.example@github-any-1:acme/app.git": "me@corp.example@github.com:acme/app.git",
		"ssh://me@corp.example@gitlab.com:22/p/app": "",
		"git@[::1]:acme/app.git":                    "",
		"ssh://git@[::1]:22/acme/app.git":           "",
		"git@corp:acme/app.git":                     "git@gitlab.corp:acme/app.git",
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
		if got, err := sshalias.URLs(t.Context(), ssh, in); err != nil || !slices.Equal(got, want) {
			t.Errorf("URLs(%q) = %q, %v, want %q", in, got, err, want)
		}
	}
}

func TestURLsAndCanonicalHostAreStableForAnAliasOfTwoHosts(t *testing.T) {
	ssh := config.SSH{
		HostAliases: map[string]string{"www.github.com": "github-work", "github.com": "github-work"},
		UserAliases: map[string]map[string]string{"work": {"github.com": "github-work", "a.github.com": "github-work", "b.github.com": "github-work", "c.github.com": "github-work"}},
	}
	want := []string{"git@github-work:a/b", "git@github.com:a/b", "git@www.github.com:a/b", "git@a.github.com:a/b", "git@b.github.com:a/b", "git@c.github.com:a/b"}
	for range 20 {
		if got, err := sshalias.URLs(t.Context(), ssh, want[0]); err != nil || !slices.Equal(got, want) {
			t.Fatalf("URLs() = %q, %v, want %q", got, err, want)
		}
		if got := sshalias.CanonicalHost(ssh, "github-work"); got != "github.com" {
			t.Fatalf("CanonicalHost() = %q, want github.com", got)
		}
	}
}

// Without an answer from ssh gt cannot know which profile the origin belongs to, and the
// next one that matches may hold another account's credentials.
func TestAnInvalidSSHConfigIsAnErrorOnlyWhereItIsNeeded(t *testing.T) {
	writeSSHConfig(t, "NoSuchOption yes\n")
	ssh := config.SSH{HostAliases: map[string]string{"github.com": "github-personal"}}
	profiles := []config.Profile{{Name: "work", Match: []string{"github.com:acme/*"}}, {Name: "personal", Match: []string{"*"}}}
	templates := config.Setup{Templates: []config.Template{{Name: "acme", Match: []string{"github.com:acme/*"}}}}

	for url, fails := range map[string]bool{
		"git@gh-work:acme/app.git":         true,
		"git@github-personal:acme/app.git": false,
		"https://github.com/acme/app":      false,
		"git@github.com:acme/app.git":      false,
	} {
		if _, err := setauth.ResolveProfile(t.Context(), profiles, ssh, url, "", false); (err != nil) != fails {
			t.Errorf("ResolveProfile(%s) error = %v, want an error: %v", url, err, fails)
		}
		if _, err := setup.Select(t.Context(), config.Config{SSH: ssh, Setup: templates}, url, setup.SelectOptions{}); (err != nil) != fails {
			t.Errorf("Select(%s) error = %v, want an error: %v", url, err, fails)
		}
		if _, err := setauth.ResolveProfile(t.Context(), []config.Profile{{Name: "by-name"}}, ssh, url, "", false); err != nil {
			t.Errorf("ResolveProfile(%s) without a pattern: %v", url, err)
		}
		if _, err := setup.Select(t.Context(), config.Config{SSH: ssh, Setup: config.Setup{Templates: []config.Template{{Name: "by-name"}}}}, url, setup.SelectOptions{}); err != nil {
			t.Errorf("Select(%s) without a pattern: %v", url, err)
		}
	}
}

func TestWhenSSHCannotBeAskedAboutAnAlias(t *testing.T) {
	const origin = "git@gh-work:acme/app.git"
	writeSSHConfig(t, "")
	file := sshalias.ConfigPath
	for _, unsafe := range []string{"git@$(x):acme/app.git", "$(x)@gh-work:acme/app.git", "ssh://a%24b@gh-work/acme/app.git", "git@[a b]:acme/app.git"} {
		if _, err := sshalias.URLs(t.Context(), config.SSH{}, unsafe); err == nil {
			t.Errorf("%s is passed to ssh", unsafe)
		}
	}

	sshalias.ConfigPath = filepath.Join(file, "below-a-file")
	if _, err := sshalias.URLs(t.Context(), config.SSH{}, origin); err == nil {
		t.Error("a configuration that cannot be opened is no error")
	}
	t.Setenv("PATH", "")
	sshalias.ConfigPath = file
	if _, err := sshalias.URLs(t.Context(), config.SSH{}, origin); err == nil {
		t.Error("a configuration with no ssh to read it is no error")
	}
	sshalias.ConfigPath = filepath.Join(t.TempDir(), "missing")
	if got, err := sshalias.URLs(t.Context(), config.SSH{}, origin); err != nil || !slices.Equal(got, []string{origin}) {
		t.Errorf("with neither a configuration nor ssh: %q, %v", got, err)
	}
}

// With the user's own file ssh gets no -F, which would hide the system's.
func TestSSHReadsItsOwnConfiguration(t *testing.T) {
	home, bin := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	prev := sshalias.ConfigPath
	sshalias.ConfigPath = filepath.Join(home, ".ssh", "config")
	t.Cleanup(func() { sshalias.ConfigPath = prev })
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\n[ \"$*\" = '-G -- git@gh-work' ] && echo hostname github.com\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	got, err := sshalias.URLs(t.Context(), config.SSH{}, "git@gh-work:acme/app.git")
	if err != nil || !slices.Contains(got, "git@github.com:acme/app.git") {
		t.Errorf("URLs() = %q, %v", got, err)
	}
}

func TestCloneStopsBeforeItCreatesAnythingWhenItCannotSelect(t *testing.T) {
	writeSSHConfig(t, "NoSuchOption yes\n")
	acme := []string{"github.com:acme/*"}
	for name, tc := range map[string]struct {
		cfg  config.Config
		opts clone.Options
	}{
		"profile":  {config.Config{Profiles: []config.Profile{{Name: "p", Match: acme}}}, clone.Options{NoSetup: true}},
		"template": {config.Config{Setup: config.Setup{Templates: []config.Template{{Name: "t", Match: acme}}}}, clone.Options{NoSetupAuth: true}},
	} {
		folder := filepath.Join(t.TempDir(), "app")
		tc.opts.RepoURL, tc.opts.Folder = "git@gh-work:acme/app.git", folder
		err := clone.Run(t.Context(), git.ExecRunner{}, testInvocation("", ioDiscard{}, ioDiscard{}, false), tc.cfg, tc.opts)
		if err == nil || !strings.Contains(err.Error(), "SSH alias") {
			t.Errorf("%s: error = %v", name, err)
		}
		if _, err := os.Stat(folder); !os.IsNotExist(err) {
			t.Errorf("%s: the folder was created", name)
		}
	}
}

func TestResolveAliasTrimsAUserAlias(t *testing.T) {
	ssh := config.SSH{UserAliases: map[string]map[string]string{"work": {"github.com": " github-work "}}}
	one, err := clone.ResolveAlias(testInvocation("", ioDiscard{}, ioDiscard{}, false), ssh, "github.com", "")
	if err != nil || one != "github-work" {
		t.Errorf("with one user: %q, %v", one, err)
	}
	ssh.UserAliases["me"] = map[string]string{"github.com": " github-me "}
	picked, err := clone.ResolveAlias(testInvocation("1\n", ioDiscard{}, ioDiscard{}, true), ssh, "github.com", "")
	if err != nil || picked != "github-me" {
		t.Errorf("picked from a prompt: %q, %v", picked, err)
	}
}

// The list order decides whichever form of the origin a pattern matches.
func TestResolveProfileTakesTheFirstMatchForAnAliasedOrigin(t *testing.T) {
	ssh := config.SSH{UserAliases: map[string]map[string]string{"work": {"github.com": "github-work"}}}
	for _, tc := range []struct{ first, second, want string }{
		{"github.com:acme/*", "*", "first"},
		{"*", "github.com:acme/*", "first"},
		{"github.com:*", "github-work:*", "first"},
		{"github-work:*", "github.com:*", "first"},
		{"github.com:other/*", "github-work:*", "second"},
	} {
		profiles := []config.Profile{{Name: "first", Match: []string{tc.first}}, {Name: "second", Match: []string{tc.second}}}
		got, err := setauth.ResolveProfile(t.Context(), profiles, ssh, "git@github-work:acme/app.git", "", false)
		if err != nil {
			t.Fatal(err)
		}
		if got.Name != tc.want {
			t.Errorf("%q then %q: got the %s profile, want the %s", tc.first, tc.second, got.Name, tc.want)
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

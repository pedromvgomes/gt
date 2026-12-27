# Layout

The annotated tree, and which reference governs each package.

```
source/gt/              # the Go module (module path github.com/pedromvgomes/gt/v3): go.mod, .goreleaser.yaml, .golangci.yml
  cmd/gt/               # the thin shell: main.go stamps version/commit/date and runs the App
    main.go               # var version/commit/date, os.Exit(app.New(...).Execute())

  internal/               # all the logic; cmd/ is a thin shell over it
    app/                  # the go.vipengele.org/cli/core App: identity, build info, standard flags, config, paths layout; owns `config` and `version`
    cli/                  # the command tree: Commands(deps) []*spec.Command, one file per command group
      cli.go              #   Deps and shared helpers; local.go: clone, wt, scratch, set-auth, set-ssh-remote, setup, shell-init
      repo.go             #   gt repo init|check|sync|config
      repo_settings.go    #   gt repo settings diff|apply
      repo_fleet.go       #   gt repo fleet check|sync|merge-pending
    selfupdate/           # the go.vipengele.org/update Config builder, and the embedded minisign.pub
    git/                  # the one git seam: Runner, ExecRunner, FindRepoRoot, ParseDefaultBranch
    config/               # global + per-repo YAML: Config, Profile, SSH, Setup, Template; the library's Default, overlay and Validate
    clone/                # gt clone: bare layout, URL resolution, HTTPS→SSH
    sshalias/             # SSH host aliases from gt's config and ~/.ssh/config: CanonicalHost, ConfiguredFor, Resolve
    worktree/             # gt wt add|rm|list|nuke|prune-branches; ParseSpec validates <type>/<name>
    scratch/              # gt scratch, and Ensure, which clone calls to create the detached scratch worktree
    shellinit/            # gt shell-init: the bash/zsh/fish function and RecordCD (the GT_CD_FILE hand-off)
    setauth/              # gt set-auth: the managed .envrc, GH_TOKEN, environment profiles
    setssh/               # gt set-ssh-remote: rewrite a clone's remote to an SSH alias
    setup/                # setup templates: Context, Select, MatchURL, MatchAny, Plan, Execute, ExecuteInWorktrees, WorktreeTargets, RunInNewWorktree
    repospec/             # spec.go alone: .gt-repo.yaml's types, Default(), Parse, validation
    repogov/              # everything that acts on a spec — see governance.md
      detect.go           #   ecosystem detection for `repo init`
      render.go           #   the fileSpec registry: what gt renders, and managed vs scaffold
      pipeline.go         #   stage wiring, ci-gate's needs:, the attestation guard
      diff.go             #   ok / drifted / missing / orphaned, and Write
      service.go          #   Check and Sync, the version gate, ResolveWorkDir
      settings.go         #   the GitHub API side: ruleset, merge methods, strict checks
      environment.go      #   the gt-bot environment: branch policy, APP_CLIENT_ID, APP_PRIVATE_KEY check
      fleet.go            #   fleet listing, Dependabot title parsing, merge-pending
      fleetsync.go        #   the cross-repo sweep that opens a PR per repo
      exemptions.go       #   the managed .lydite/exemptions.yml
      templates/          #   embedded text/template sources for every rendered file

  tests/                  # every test lives here, one file per area, package `tests`
docs/pipeline-design.md # why the pipeline is shaped the way it is
docs/releases/          # release notes of the releases that predate toleo
.toleo.yaml             # toleo's config: the one module, source/gt
.toleo/release.yaml     # the release plan, written by `toleo release`
.agentic-toolkit/       # agent configuration source — see the -repo instruction
.github/workflows/      # gt's own CI, toleo*.yml (release), plus the reusable-*.yml other repos call
install.sh              # the installer, rendered from the update config; stays at the repository root
```

## Which reference governs what

| Changing | Read |
|---|---|
| `internal/repospec`, `.gt-repo.yaml`, `repogov/{render,diff,service,detect}.go` | [`governance.md`](governance.md) |
| `repogov/pipeline.go`, the orchestrator templates, `ci-gate`, attestation | [`pipeline.md`](pipeline.md) |
| `repogov/settings.go`, branch protection, strict required checks | [`base-freshness.md`](base-freshness.md) |
| `repogov/{fleet,fleetsync,environment}.go`, `templates/workflows/dependabot-auto-merge.yml.tmpl`, `templates/pins/action.yml` | [`dependabot.md`](dependabot.md) |
| `internal/{clone,worktree,scratch,shellinit,setauth,setssh,sshalias,setup,config,app,cli}` | [`worktrees-and-setup.md`](worktrees-and-setup.md) |
| `.toleo.yaml`, `.github/workflows/toleo*.yml`, `source/gt/.goreleaser.yaml`, `install.sh`, `internal/selfupdate`, the release flow, artifacts and signing | [`release.md`](release.md) |

## Two structural rules

- **Tests live in `tests/`, code lives in `internal/`.** The suite is run with
  `-coverpkg=./internal/...` for exactly this reason; a plain `go test` measures
  coverage on the test package and reports near zero.
- **`cmd/gt` holds no logic worth testing.** Anything with a decision in it
  belongs in `internal/`, where the suite can reach it without a process.
  `tests/cli_surface_test.go` pins the command tree of `internal/cli` against
  `tests/testdata/cli-surface.golden`: names, aliases, args policy, flags and
  exclusive pairs.

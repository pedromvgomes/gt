# Architecture

Read this before moving a module boundary, adding a dependency between modules or adding a component.
Terms such as **Bare root** and **Worktree** are defined in [CONTEXT.md](../CONTEXT.md), and the reasons
are in [adr/](adr/).

## Overview

`gt` is one binary with two halves. The local half gives every clone the same layout, a **Bare root**
with typed **Worktree**s, and wires up its GitHub account and setup commands. The governance half,
`gt repo`, turns a committed `.gt-repo.yaml` into CI workflows, Dependabot settings and branch
protection. This repository also holds the reusable workflows those generated files call.

## Code map

Packages are in `source/gt/internal/`.

| Where | Purpose | Depends on |
|---|---|---|
| `app` | builds the application: identity, flags, configuration, update check | `cli`, `config`, `selfupdate` |
| `cli` | every command except `config`, `version` and `update`, which libraries supply; joins the two halves | the packages below |
| `config` | the user's configuration and its validation | nothing internal |
| `sshalias` | maps between a host and the SSH aliases that stand for it | `config` |
| `git` | the runner every `git` call goes through, and finding the bare root | nothing internal |
| `clone`, `worktree`, `scratch` | create and remove the layout | `git`, `setup`; `clone` also `config`, `scratch`, `setauth`, `sshalias`; `worktree` also `config`, `shellinit`; `scratch` also `worktree` |
| `setup` | chooses, confirms and runs setup templates | `config`, `git`, `shellinit`, `sshalias` |
| `setauth`, `setssh` | write `.envrc`; rewrite the remote | `config`, `git`, `sshalias`; `setauth` also `setup`, `setssh` also `clone` |
| `shellinit` | the shell function that lets `gt` change directory | nothing internal |
| `repospec` | `.gt-repo.yaml`: its types, defaults and validation | nothing internal |
| `repogov` | acts on a spec: renders and compares files, GitHub settings, sweeps over many repositories | `repospec`, `git` |
| `selfupdate` | what `gt update` trusts and downloads | `config` |

Outside those packages:

- `source/gt/cmd/gt/` only stamps the version and starts `app`.
- `source/gt/tests/` holds every test.
- `.github/workflows/reusable-*.yml` are the workflows governed repositories call.
- `install.sh` is generated from the update configuration
  (`TestInstallScriptIsWhatInstallscriptRenders`).

How a policy reaches a governed repository depends on what it is:

```mermaid
flowchart LR
  spec[.gt-repo.yaml] -->|gt repo sync| files[files committed in the repository]
  spec -->|gt repo settings apply| github[GitHub settings]
  files -->|call by major tag| reusable[reusable workflows in this repository]
```

## Invariants

- **Invariant:** the worktree half and the `gt repo` half never import each other. `repogov` and
  `repospec` import nothing from the local packages except `git`, no local package imports them, and only
  `cli` joins the two.
- **Invariant:** `gt` reaches GitHub's API only by running `gh`, never with a web client of its own. The
  release download in `selfupdate` is the exception.
- **Invariant:** only `setup` runs a command as shell text. The exception is the fixed check in `setauth`
  that the user's shell loads `direnv`.
- **Invariant:** `gt` owns a managed file and rewrites it; it creates a scaffold once, then never changes
  or deletes it. (`TestWriteRefusesToTouchAnExistingScaffold`,
  `TestDroppingAStageDoesNotDeleteItsWork`)
- **Invariant:** `gt` deletes only a file that carries its marker, and every managed file carries it.
  (`TestPreExistingFilesGtDidNotWriteAreLeftAlone`, `TestEveryManagedFileCarriesTheMarker`)
- **Invariant:** `registry()` in `repogov/render.go` is the only list of rendered files. Rendering and
  finding leftovers both read it.
  ([governance.md](../.agentic-toolkit/definitions/references/governance.md))
- **Invariant:** `.gt-repo.yaml` records only what differs from the defaults, and an unknown key is an
  error. (`TestCheckReportsAndSyncFixesRestatedDefaults`, governance.md)
- **Invariant:** `sync` and `check` touch only committed files. GitHub's own settings change only through
  `settings apply`. (ADR 0001)
- **Invariant:** every required check holds a pull request to an up-to-date base, with no key to turn it
  off. (ADR 0002)
- **Invariant:** `ci-gate` waits on every job except the coverage baseline. (`TestGateWaitsOnEveryJob`,
  `TestLyditeBaselineIsNotRequiredByTheGate`)
- **Invariant:** a job that alone publishes a required status is never skipped.
  ([rule](../.agentic-toolkit/definitions/rules/never-skip-the-sole-publisher-of-a-required-status.md))
- **Invariant:** only a matching attestation skips work. A missing or unreadable one runs the pipeline,
  and stops a delivery. ([pipeline.md](../.agentic-toolkit/definitions/references/pipeline.md))
- **Invariant:** an older major of `gt` never rewrites what a newer one wrote.
  (`TestSyncRefusesToDowngradeThePin`)
- **Invariant:** the job that holds the App's key is written into each repository, not called from here.
  (ADR 0006)
- **Invariant:** setup runs in worktrees, never at the bare root. (ADR 0004,
  `TestRunExecutesSetupInsideWorktreesNeverAtTheRoot`)
- **Invariant:** the `.gt.yaml` beside `.bare/` cannot change how `gt` updates itself.
  (`TestAppConfigRefusesAutoUpdateFromRepoOverlay`)
- **Invariant:** a release is the merge of toleo's release pull request on `main`. Pushing a tag never
  makes one. (ADR 0005, [release.md](../.agentic-toolkit/definitions/references/release.md))
- **Invariant:** code with a decision in it is in `internal/`, and its test in `tests/`.
  ([gt-repo.md](../.agentic-toolkit/definitions/instructions/gt-repo.md))

## Boundaries

`gt` meets the outside through the programs it starts: `git`, `gh` (`repogov`, `setauth`), `direnv`
(`setauth`), `ssh` (`sshalias`, which only asks what an alias stands for) and the shell that runs setup
templates (`setup`). `selfupdate` downloads releases from
GitHub through a library. The rendered pipeline calls `lydite/actions`, and
[toleo](https://github.com/pedromvgomes/toleo) makes the releases. Who is trusted at each is in the
[threat model](THREAT_MODEL.md).

## Cross-cutting concerns

- **Two copies kept equal by hand**: the Dependabot title pattern in `repogov/fleet.go` and in the
  auto-merge template (`TestAutoMergeEligibilityAgreesWithParseBump`), and the referral status name
  shared with `lydite`
  ([rule](../.agentic-toolkit/definitions/rules/keep-the-referral-context-string-synced-with-lydite.md)).
- **Workflows read the resolved spec** from `gt repo config --json` and never parse the YAML themselves,
  because `yq` can read an explicit `false` as a missing key. The one exception is
  the major in `gt_version`: the reusable workflows' "Install gt" steps read it with `sed`, because gt is
  not installed yet (`TestReusableWorkflowsInstallTheMajorThatRenderedTheRepository`).
- **Missing or failed**: a named GitHub setting is looked up by listing, because `gh` reports a missing
  one and a broken credential alike
  ([rule](../.agentic-toolkit/definitions/rules/list-rather-than-fetch-named-gh-resources.md)).
- **The command surface** is pinned by `source/gt/tests/testdata/cli-surface.golden`.

## What this is not

- Not an importable Go library, and not installable with `go install`. (ADR 0005)
- Not a merge queue: `gt` removes one from the ruleset it owns. (ADR 0002)
- Not a build or test definition: the `ci-*` and `cd-*` stage files belong to each repository.

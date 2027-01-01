# gt

A Go CLI for bare-repo + worktree git workflows, and for keeping a fleet of repositories structurally consistent. Clone into a typed worktree layout with a persistent scratch worktree, manage and prune worktrees, wire up direnv and environment profiles per repo, run setup templates after clone, govern CI pipelines, Dependabot and branch protection from one committed `.gt-repo.yaml` (`gt repo`), and update the binary in place (`gt update`).

## Install

Primary installer, for Linux and macOS on amd64 and arm64:

```sh
curl -fsSL https://raw.githubusercontent.com/pedromvgomes/gt/main/install.sh | sh
```

The script downloads the archive for your platform, verifies `checksums.txt` against its
minisign signature and the archive against the checksum list, and only then places `gt` in
`~/.local/bin` and installs the shell completion for your shell. It needs
[minisign](https://jedisct1.github.io/minisign/) to check the signature: without it, the script
stops before installing anything, unless `GT_ALLOW_UNSIGNED=1` accepts the checksum alone (or you
answer `y` at the prompt on a terminal). Environment variables:

| Variable | Effect |
|---|---|
| `GT_VERSION` | install a release such as `v3.1.1` instead of the latest |
| `GT_INSTALL_DIR` | install into this directory instead of `~/.local/bin` |
| `GT_NO_COMPLETION=1` | skip the shell completion |
| `GT_ALLOW_UNSIGNED=1` | accept the checksum alone when minisign is not installed |

The script is rendered from gt's own update configuration (`internal/selfupdate`), so it trusts
the key `gt update` trusts. It does not edit your shell's rc files: to have `gt wt add` change
into the new worktree, add the line for your shell (see [`gt shell-init`](#gt-shell-init-bashzshfish)).

If macOS blocks the downloaded binary on first run, remove the quarantine attribute:

```sh
xattr -d com.apple.quarantine "$(which gt)"
```

## Quick start

```sh
gt clone git@github.com:pedromvgomes/foo.git
cd foo
gt wt add feature/new-thing
cd feature/new-thing   # not needed once shell integration is set up
# ... do work ...
gt wt rm new-thing --branch
```

To have `gt wt add` change into the new worktree itself, add one line to your shell's rc file (see [`gt shell-init`](#gt-shell-init-bashzshfish)).

`gt clone https://...` prompts to use SSH by default, then runs the direnv authentication setup unless `--no-setup-auth` is passed.

## Commands

### `gt clone <url> [folder]`

Clone a repository into a bare repo plus worktree layout:

- bare repository at `<folder>/.bare`, with no local branch except the default one
- `.git` pointer at `<folder>/.git`
- default branch worktree at `<folder>/<default-branch>/`
- a persistent [scratch worktree](#gt-scratch---reset--delete---branch---no-setup---yes) at `<folder>/scratch/`, detached at `origin/<default-branch>`
- worktree type directories from config (`feature`, `fix`, `chore` by default)

If the scratch worktree cannot be created, the clone still finishes auth and setup, then exits non-zero and names `gt scratch` as the retry.

[Setup templates](#setup-templates) run inside the default-branch and scratch worktrees, with one confirmation covering both. Nothing runs at the clone root next to `.bare`, so rendered agent configuration never sits above the worktrees.

Flags:

- `--ssh` converts HTTPS URLs to SSH without prompting.
- `--no-ssh` keeps HTTPS URLs without prompting.
- `--no-setup-auth` skips post-clone direnv setup.
- `--user <name>` chooses the GitHub user for post-clone direnv setup. It also selects the `ssh.user_aliases` entry for that user when rewriting the URL to SSH; a user with no entry falls back to `ssh.host_aliases` with a warning.
- `--profile <name>` selects an environment profile explicitly, overriding `match` patterns.
- `--no-profile` exports no profile even if a `match` pattern applies.
- `--setup <a,b,c>` runs only the named setup templates (overrides match-based selection).
- `--no-setup` skips post-clone setup templates entirely.
- `--yes` skips the setup confirmation prompt.
- `--show-setup` prints full template bodies before prompting.
- `--dry-run-setup` prints the setup plan without executing it.

### `gt wt <add|rm|list|nuke|prune-branches>`

`gt wt` is also spelled `gt worktree`.

### `gt wt add <type/name> [--from <branch>]`

Create a typed worktree and branch, for example `gt wt add feature/new-thing --from main`. A branch that is only on origin is checked out at its current commit there. One that exists locally is reused: when origin has it too, it gets an upstream if it has none, is fast-forwarded to origin's when it is behind, and is left as it is, with a warning, when the two have diverged. A branch that tracks another remote or a pull request is left alone. `--from` only applies to a new branch, so it is an error when the branch already exists, locally or on origin. The repository's own committed setup templates run inside the new worktree (`GT_SETUP_PHASE=worktree`). With [shell integration](#gt-shell-init-bashzshfish) the shell changes into the worktree once setup succeeds; a failed add leaves it where it was.

### `gt wt rm [--branch] [--force] <name>`

Aliases: `remove`, `delete`. Remove a worktree by its short name. With `--branch`/`-b`, also delete the local branch checked out in it, whatever the directory is called. A detached worktree has none, and the default branch, `main`, `master`, `scratch` and a branch that another worktree is on stay when a worktree was switched to one.

Before removing, gt looks for what exists nowhere else:

- uncommitted changes: staged, unstaged or untracked, whatever `status.showUntrackedFiles` says;
- a rebase, merge, cherry-pick, revert or bisect that is not finished, which can hold resolved conflicts or changes `--autostash` put away;
- commits on a detached `HEAD` that no branch or tag reaches;
- submodules, since a worktree has its own copy of each submodule's repository. gt does not look inside for unpushed commits, so it asks whenever there is one;
- another worktree inside this one, for example below an ignored `.claude/worktrees/`.

Then:

- With none of them the worktree is removed without prompting. **Ignored files are deleted with it and not mentioned**, such as build output or a `.env`, and so are changes in a file marked `skip-worktree` or `assume-unchanged` and commits that only the reflog of the worktree names, as a rebase or `gt scratch --reset` leaves behind.
- Otherwise gt names what it found and asks in an interactive terminal (`Force delete and lose them? [y/N]`); answering no aborts with a non-zero exit and leaves the worktree untouched.
- Without a terminal it aborts with an error instead — pass `--force`/`-f` to remove it anyway.

`--force`/`-f` skips the checks and removes without prompting (use it in scripts and CI). With `--branch`, commits that are on that branch and nowhere else are part of the same question, and `--force` deletes them. Without a terminal and without `--force` the worktree is removed and such a branch is kept, with a warning.

A worktree locked with `git worktree lock` is not removed, not even with `--force`, and neither is one that has a locked worktree inside it: gt shows the reason for the lock, and `git worktree unlock` releases it.

### `gt wt list`

List typed worktrees and the scratch worktree, including the latest commit summary for each.

### `gt wt nuke [--branches] [--force]`

Remove all typed worktrees. A worktree in which [`gt wt rm`](#gt-wt-rm---branch---force-name) would ask is kept with a warning that says why, unless `--force`/`-f` is given, and a locked one is always kept. With `--branches`/`-b`, force-delete the local branches checked out in the removed worktrees, unpushed commits included. The scratch worktree is never removed and gt says it was kept.

### `gt wt prune-branches [--dry-run|-n]`

Delete local branches that do not have an active worktree, while preserving `main`, `master`, the default branch, and `scratch`. The scratch worktree is kept and gt says so.

### `gt scratch [--reset|--delete] [--branch] [--no-setup] [--yes]`

Manage the top-level scratch worktree at `<root>/scratch`, the place for work that belongs on no feature branch. `gt clone` creates it detached at `origin/<default-branch>`, so nothing done there can land on a branch by accident; on a clone made without one, `gt scratch` creates it, and when it already exists prints its current commit. An existing scratch worktree is never reset implicitly, since it may hold uncommitted work. `gt wt nuke` and `gt wt prune-branches` keep it.

- `--reset` switches a detached scratch to the current `origin/<default-branch>`, and names any commits made there that are on no branch, with the command that keeps them. A scratch that is on a branch is reset from a branch chosen at a prompt, and ends detached at that branch's `origin` tip; the local branch is left where it was.
- `--branch` creates scratch on a new branch chosen at a prompt instead of detached.
- `--delete` removes it, and the branch it is on when that is called `scratch`. It asks as `gt wt rm --branch` does, and without a terminal it keeps a scratch that holds the only copy of something.
- `--no-setup` skips the repository's own committed setup templates for the new worktree, and `--yes` skips their confirmation prompt.

### `gt shell-init <bash|zsh|fish>`

Print a `gt` shell function that lets `gt wt add` change your shell into the worktree it creates, which a child process cannot do on its own. gt edits no rc file; add the line for your shell:

```sh
eval "$(gt shell-init zsh)"        # ~/.zshrc
eval "$(gt shell-init bash)"       # ~/.bashrc
gt shell-init fish | source        # ~/.config/fish/config.fish
```

The function passes gt a temporary file in `GT_CD_FILE` and changes directory into the path gt writes there, then removes the file. It returns gt's own exit status.

### `gt set-auth [--user <name>] [--profile <name>] [--no-profile] [--yes]`

Write an idempotent `.envrc` at the gt-managed root that exports `GH_TOKEN` from `gh auth token --user <name>`, runs `direnv allow`, and prints shell-hook instructions if direnv is not active in new shells. When a [git identity](#git-identity) is configured for that user, the file also exports it. When [environment profiles](#environment-profiles) are configured, the matching profile's variables are appended to the same file.

Without `--user`, gt reuses the user already recorded in a managed `.envrc` and only falls back to `gh api user` plus a prompt when there is none. That makes a bare `gt set-auth` the way to retrofit an already-cloned repository: it keeps the identity the repo was cloned with, needs no flags, and does not prompt. `--yes` overwrites a differing `.envrc` without confirming, so a sweep over existing clones can run unattended:

```sh
for repo in ~/work/repositories-*/*/; do (cd "$repo" && gt set-auth --yes); done
```

### `gt set-ssh-remote --user <name>`

Rewrite `origin` to the SSH form that uses the host alias configured for that user: the `ssh.user_aliases` entry for `<name>`, or `ssh.host_aliases` with a warning when the user has none.

### `gt setup [--setup a,b,c] [--no-setup] [--yes] [--from <name>] [--show] [--dry-run]`

Run the configured setup templates against the current repository. Works inside any git repository (gt-managed or plain). Reads the `origin` remote URL and matches it against each template's `match` patterns; every matching template runs in config-file order. With `--setup`, runs exactly those templates in the given order. `--from <name>` resumes a previously-failed run from that template. `--show` jumps straight to the detailed plan; `--dry-run` prints the plan without running anything.

### `gt repo <init|check|sync|config|settings|fleet>`

Keep repositories structurally consistent: the CI/CD pipeline, Dependabot config, conventional commits, and Dependabot auto-merge, all declared in one committed `.gt-repo.yaml`.

- `gt repo init` — detect the default branch and Dependabot ecosystems and write `.gt-repo.yaml` for you to review. `--dry-run` prints without writing; `--force` overwrites an existing file.
- `gt repo check` — render the spec and diff it against the working tree. Non-zero exit on drift, so it works as a PR check. `--json` for machine-readable output; `--skip-workflows` ignores `.github/workflows/**`, for CI where `GITHUB_TOKEN` cannot write them.
- `gt repo sync` — write the files that have drifted. `--dry-run`, `--yes`, and `--skip-workflows`. A repository with no `.gt-repo.yaml` is not governed; sync says so and exits 0, which makes it safe to run from a post-clone setup template.
- `gt repo config [--json]` — print the resolved spec with defaults applied. gt's own workflows consume this rather than re-parsing the YAML.
- `gt repo settings diff|apply` — branch protection (including requiring branches to be up to date), merge methods, and the single required status check, through your existing `gh` credentials. `apply` asks for confirmation unless `--yes` is given. On a repository whose plan has no rulesets (a private repository on a free plan), branch protection is skipped with a warning that the default branch stays unprotected; the auto-merge environment is skipped too, because such a plan has no environments with branch policies, while the merge settings and the relay variable are still applied. For a `lydite.enabled` repo, `apply` also sets the repository-level `GT_LYDITE_RELAY` Actions variable ([ADR 0001](docs/adr/0001-lydite-relay-defaults-via-a-live-actions-variable.md)); like every other setting on this line, rollout is manual — it takes someone running `apply` against that repo, not something `gt repo fleet sync` triggers. With `dependabot_auto_merge.enabled`, `apply` also creates the `gt-bot` environment, limits its deployment branches to the default branch and writes the `APP_CLIENT_ID` variable from `gt_bot_app.client_id` and adds the App (`gt_bot_app.id`) to the ruleset's bypass actors for pull requests, each left unwritten while its own field is empty; `settings diff` reports a missing `APP_PRIVATE_KEY` secret, which gt never writes.
- `gt repo fleet check|sync --owner <name>` — sweep every repository in an owner; `sync` opens a PR per repo, on the branch named by `--branch` (default `gt/repo-sync`). `--limit` caps the repositories enumerated (default 200) and `--cache-dir` sets where working clones are kept. This is the escalation path for files `GITHUB_TOKEN` cannot write.
- `gt repo fleet merge-pending --owner <name>` — list (or `--merge`) the Dependabot PRs the in-repo auto-merge cannot touch. `--max-bump patch|minor|major` (default `minor`) sets the highest bump considered eligible, and `--limit` caps the repositories enumerated. Applies the same eligibility gates as the in-repo job.

See [Repository governance](#repository-governance) for the full model.

### `gt config <path|show|validate|edit>`

- `gt config path` — print the absolute path of the global config file.
- `gt config show` — print every key's merged value and the layer it came from (default, file, `.gt.yaml` overlay or `GT_*` environment).
- `gt config validate` — parse and validate every layer, surfacing errors as `file:line`.
- `gt config edit` — open the config in `$VISUAL`/`$EDITOR`, creating it with the defaults and a commented key reference when it does not exist. On save, the file is parsed and validated; if invalid, you are prompted to re-open the editor and the original file is left untouched until a valid edit is saved.

### `gt version [--json]`

Print the version and build information, for example `v3.0.0 build <commit>`. `--json` prints the same as a machine-readable object. There is no `--version` flag.

### `gt update [--check]`

Update gt to the latest release, or to `--to <version>`; `--yes` skips the confirmation, `--channel stable|beta|edge` follows a channel for one run, and `--allow-downgrade` permits a release below the highest version applied or running. Every release is verified against its signed `checksums.txt.minisig` (minisign) with the public key embedded in the binary, and the downloaded binary is run before it replaces the installed one. `--check` only reports: it exits 10 when an update is available and 0 when gt is current. A binary installed by a package manager (Homebrew) is refused; upgrade it with the package manager. A development build (`version` is `dev`) is refused.

gt also checks in the background after a command, at most once per `auto_update.check_interval`, and prints a one-line notice on stderr when a newer release exists. The check runs only when stderr is a terminal, and never when `CI` or `GT_NO_UPDATE_CHECK` is set. It is unauthenticated: gt never sends `GH_TOKEN` to it. A check cut short by the command finishing is not recorded, so the next run checks again; a check that fails is recorded and not retried until the interval has passed. Turn it off with `auto_update.enabled: false`.

## Configuration

The global config is `$XDG_CONFIG_HOME/gt/config.yaml`, or `~/.config/gt/config.yaml` when `XDG_CONFIG_HOME` is unset, on macOS as well as Linux. `gt config edit` creates it; no other command does. Update state lives under `$XDG_STATE_HOME/gt` (`~/.local/state/gt`). `GT_HOME=<dir>` relocates both: config under `<dir>/config`, state under `<dir>/state`.

Unknown keys are errors, reported with their file and line. Scalar keys can be overridden from the environment with `GT_<KEY>`, the key path joined by underscores: `GT_AUTO_UPDATE_ENABLED=false`, `GT_AUTO_UPDATE_CHECK_INTERVAL=48h`, `GT_WORKTREE_TYPES=feature,fix`. `gt config show` prints which layer each value came from.

Root flags: `-v`/`--verbose`, `-q`/`--quiet`, `--no-color`, `--log-level debug|info|warn|error` and `--log-format text|json`. `--log-level` cannot be combined with `-v` or `-q`. `gt <command> --help` prints a command's help.

```yaml
worktree_types:
  - feature
  - fix
  - chore

ssh:
  host_aliases:
    github.com: github-personal
  user_aliases:            # selected by --user, over host_aliases
    work-user:
      github.com: github-work

identities:                # keyed by GitHub user
  work-user:
    name: Your Name
    email: you@work.example

profiles:
  - name: personal
    match: ["github.com:pedromvgomes/*"]
    env:
      CLAUDE_CONFIG_DIR: ~/.claude-personal

setup:
  templates:
    - name: agent-config
      match:
        - "github.com:pedromvgomes/*"
        - "github.com/pedromvgomes/*"
      run: agtk render
    - name: golang-extras
      match: ["*"]
      script: ${HOME}/.config/gt/setup-scripts/golang-extras.sh
```

### Git identity

`GH_TOKEN` decides who `gh` acts as, not who `git` records on a commit. Declare an identity per GitHub user and `gt set-auth` exports `GIT_AUTHOR_NAME`, `GIT_AUTHOR_EMAIL`, `GIT_COMMITTER_NAME` and `GIT_COMMITTER_EMAIL` next to that user's token:

```yaml
identities:
  work-user:
    name: Your Name
    email: you@work.example
```

The user is the one `set-auth` binds the token to, matched ignoring case. Both `name` and `email` are required. A user with no entry gets no identity variables, so git falls back to its own config. A profile that declares one of these variables overrides the identity. Retrofit an existing clone with `gt set-auth`, adding `--yes` to overwrite without confirming.

### Environment profiles

A coding-agent CLI picks its credential store from an environment variable — `CLAUDE_CONFIG_DIR` for Claude Code, `CODEX_HOME` for Codex — and tooling that shells out to one inherits whatever the launching shell happened to export. The same command in the same worktree then authenticates as a different account depending on which terminal started it, with no warning. `gt set-auth` already pins `GH_TOKEN` to a named `gh` user for exactly this reason; profiles extend that to any other variable.

```yaml
profiles:
  - name: work
    match:
      - "github.com:acme/*"
      - "github.com/acme/*"
    env:
      CLAUDE_CONFIG_DIR: ~/.claude
      CODEX_HOME: ~/.codex-work
  - name: personal
    env:
      CLAUDE_CONFIG_DIR: ~/.claude-personal
```

- gt attaches no meaning to the names or the values. It exports what you list and nothing else, so a CLI it has never heard of needs no gt release — just another entry under `env`.
- `match` uses the same glob syntax as setup templates, checked against the repo's `origin` URL. When its host is an SSH alias, from `ssh` in this file or a `Host` in `~/.ssh/config`, the URL with the host the alias stands for is checked too, so `github.com:acme/*` also matches `git@github-work:acme/app.git`. For `~/.ssh/config` gt asks `ssh -G`, and stops when that fails. An alias that only another configuration holds, one that `GIT_SSH_COMMAND` or `core.sshCommand` names, has to be under `ssh`. Selection is **first match wins** over the list, so order matters: list a profile for one alias, such as `github-work:*`, before one that covers all of `github.com`. A profile with no `match` never applies on its own; select it with `--profile <name>`.
- **Nothing is opt-out by default.** With no configured profile matching, the `.envrc` is byte-identical to the profile-less output, so running `gt set-auth` across existing clones rewrites none of them. Use `match: ["*"]` for a catch-all, and `--no-profile` (or the reserved name `none`) to escape it for one repo.
- Values get a leading `~/` or `$HOME` expanded and are then emitted literally into `export VAR="..."`, with `"`, `$`, `` ` `` and `\` escaped. gt does not check that a path exists — both agent CLIs create their profile directory on first use, so a fresh clone legitimately precedes it.
- There is no prompt. `gt clone` and `gt set-auth` run from clone hooks and CI, where a question is a hang; the config already holds the answer.

Per-repo overrides live at `<gt-managed-root>/.gt.yaml`, found by walking up from the current directory to the directory holding `.bare/` and the `.git` file that points to it. The overlay may set only `worktree_types`, `ssh`, `setup`, `profiles` and `identities`; any other key, `auto_update` included, is an error that stops every command run in that repo, and `worktree_types: []` is an error. `worktree_types`, `identities` and an `ssh` map replace the global value as a whole; an overlay that leaves `ssh` unset keeps the global maps. `profiles` and `setup.templates` merge by `name`: a per-repo entry that reuses a global entry's `name` replaces it in place, and new names are appended after the global ones. This file lives at your gt-managed root (not committed inside the repo), so its templates are as trusted as the ones in your global config.

### Setup templates

Templates run after `gt clone` and on demand via `gt setup`. They are simple shell scripts; gt does not introspect them.

In a gt-managed (bare) layout setup runs only inside worktrees: the default-branch worktree and the scratch worktree, one after the other behind a single confirmation. It never runs at the bare root. In a plain checkout it runs in the checkout.

- Setup runs once per worktree, so `agtk render` in a template renders agent configuration into each worktree and never at the bare root ([ADR 0004](docs/adr/0004-agent-config-renders-in-worktrees-only.md)).
- Each template needs `name` and exactly one of `run` (inline shell) or `script` (path to an executable file). `${VAR}` references in `script` paths are expanded.
- `match` is a list of glob patterns checked as substrings against the clone URL, and, as for [profiles](#environment-profiles), against the same URL with an SSH alias replaced by its host. `*` matches any sequence; `?` matches a single character. `match: ["*"]` runs the template for every repo. An empty/missing `match` makes the template only runnable via `--setup <name>`.
- Templates execute in the order they appear in the file. Every template whose `match` matches the URL runs.
- Available env vars (also substituted into `script:` paths):
  - `GT_ROOT` — gt-managed root, or git repo root when not gt-managed.
  - `GT_WORKDIR` — the worktree the template is running in in bare layout (the default-branch worktree, then the scratch worktree), `${GT_ROOT}` in plain.
  - `GT_LAYOUT` — `bare` or `plain`.
  - `GT_SETUP_PHASE` — `worktree` for every bare-layout run (after `gt clone`, `gt wt add`, `gt scratch` and `gt setup`), `manual` for `gt setup` in a plain checkout.
  - `GT_DEFAULT_BRANCH`, `GT_REPO_OWNER`, `GT_REPO_NAME`, `GT_REPO_URL`.
- Templates a repository commits in its own `.gt.yaml` ignore `match`: they apply to that repository, run after the global ones, and need confirmation (see the security model below).
- Before running, gt prints the list of templates that will execute and prompts `y/n/d [y]` (`d` shows the full bodies). The prompt is skipped when `--yes` is passed or stdin is not a TTY.
- On the first non-zero exit gt stops and tells you to resume with `gt setup --from <template>`.

### Security model

Templates in your global config and in a per-repo `<gt-managed-root>/.gt.yaml` run as you with your environment. Both files live on your machine where you put them, so treat editing them the same way you treat editing your shell profile. Templates a repository ships in its own committed `.gt.yaml` are different: they are untrusted, gated behind an explicit confirmation, and never auto-run without a TTY unless you pass `--yes`. `gt setup` will not silently run anything you have not added to a config you control.

## Repository governance

Keeping many repositories structurally consistent is the problem `gt repo`
solves. A GitHub template repo cannot: templates copy once and never
propagate, so a change to shared policy means editing every repository by hand.

A repository opts in by committing a **`.gt-repo.yaml`**. That one file drives
three propagation mechanisms:

| Layer | How it reaches the repo |
|---|---|
| Stage logic (attestation, conventional commits, lydite, governance) | gt's reusable workflows, pinned to a moving major tag — changes need **no file edit at all** |
| Files that must exist in-repo (orchestrators, `dependabot.yml`, CODEOWNERS) | `gt repo sync`, locally or from the weekly in-repo job |
| GitHub API state (branch protection, merge methods) | `gt repo settings apply`, using your `gh` credentials |

```yaml
# .gt-repo.yaml
dependabot:
  - ecosystem: gomod
    directory: /

pipeline:
  ci:
    stages: [preflight, build, test]   # default adds end2end
  cd:
    enabled: false                     # default true
```

### Only overrides are written

gt is opinionated, so the file records what you have decided *differently*, not
the resolved configuration. Everything absent follows gt's default and keeps
following it as that default changes.

That is the point, not a formatting preference. A repository that spells out a
default has silently stopped tracking it: changing an opinion in gt would reach
none of the repositories whose files already state the old value, and the
propagation mechanism this whole subsystem exists for would quietly do nothing.
So `sync` writes only the overrides, and `check` reports a file that restates
defaults as drift — the weekly in-repo sync then slims it without anyone
cloning the repository.

Overriding is unaffected: any value you set that differs from the default is
kept, including a `false` against a default of `true`. `gt repo config` prints
the resolved spec with every default applied.

Shared policy — Dependabot cooldown, commit-message prefixes, the sync
schedule — deliberately lives in gt's templates rather than this file, so
changing it everywhere is one gt release.

### The spec

Every key is optional; the defaults below are what `gt repo config` resolves.

| Key | Default | Meaning |
|---|---|---|
| `gt_version` | — | The gt release that last ran `sync`; `check` warns when the running gt is newer. Written by gt, not by hand. The reusable workflows install the newest gt release of its major. |
| `dependabot[]` | none | One entry per `ecosystem` (`github-actions`, `gomod`, `npm`, `pip`, `docker`, `terraform`, `cargo`, `gradle`) and `directory`. Optional `note` (emitted as a comment), `groups[]` (`name`, `patterns`, `note`, `applies_to: version-updates\|security-updates`) to move lockstep dependencies in one PR, and `allow[]` (`dependency_name`, `dependency_type`: `direct`, `indirect`, `all`, `production`, `development`) to include dependencies Dependabot skips by default. A `github-actions` entry that covers `.github/workflows` excludes the workflows gt manages, whose pins gt bumps in its releases; your stage workflows are still updated. |
| `dependabot_auto_merge` | `enabled: false`, `schedule: "0 1 * * *"`, `max_bump: minor`, `delete_branch: true` | Auto-merge of eligible Dependabot PRs. `schedule` is when the job runs unprompted; with `gt_bot_app` and `pipeline.ci` it also runs each time `gt CI` completes on a Dependabot branch, so a backlog drains without waiting for the next scheduled run. `enabled` is `false` by default and requires the top-level `gt_bot_app` block (`client_id`, `id`), which mints the merge token from a GitHub App, so PRs touching `.github/workflows/**` can merge and behind PRs are updated from the base with CI re-run. The key lives in the `gt-bot` environment, limited to the default branch; see [Dependabot](.agentic-toolkit/definitions/references/dependabot.md). |
| `lydite` | `enabled: true`, `coverage: true`, `exempt_dependency_bumps: true` | The lydite gate. `dir` scopes it to a subdirectory, `relay` overrides the comment relay identity, `exemptions[]` adds entries to `.lydite/exemptions.yml`. |
| `pipeline.ci` | `enabled: true`, `stages: [preflight, build, test, end2end]` | Stages rendered into `ci-orchestration.yml`. `stage_permissions` widens one stage's token scopes; `independent_stages` names stages that need not wait for `build`. |
| `pipeline.cd` | `enabled: true`, `stages: [preflight, publish, deploy, verify]`, `tags: ["v*.*.*"]` | Stages rendered into `cd-orchestration.yml`, run on a push of a matching tag. `stage_permissions` and `independent_stages` as for CI. |
| `conventional_commits` | `enabled: true`, `scope: pr_title`, all eleven Conventional Commits 1.0.0 types | `scope` is `pr_title`, `commits` or `both`; `types` and `scopes` narrow what is accepted. |
| `settings.merge` | `squash: true`, `merge_commit: false`, `rebase: false`, `delete_branch_on_merge: true`, `squash_title: pr_title`, `squash_message: blank` | Merge methods and the squash commit's subject and body. |
| `settings.branch_protection` | `branch: main`, `bypass: admin`, `required_approvals: 0`, `dismiss_stale_reviews: true`, `require_thread_resolution: true`, `require_code_owner_review: false`, `require_last_push_approval: false` | The ruleset `settings apply` writes. `init` records a detected branch other than `main`. `settings diff` and `apply` warn if the live default differs; `apply` refuses the mismatch when managing the auto-merge environment. `bypass` is `admin` or `none`. |
| `files` | `[sync, dependabot-auto-merge]` | The optional files `sync` renders. Opt in to `codeowners` (`.github/CODEOWNERS`), `editorconfig` (`.editorconfig`) and `pr-template` (`.github/pull_request_template.md`). |

`sync` renders `.github/dependabot.yml` (when `dependabot` is non-empty), `gt-sync.yml` and `dependabot-auto-merge.yml` (per `files`), `ci-orchestration.yml` (when `pipeline.ci` is enabled), `cd-orchestration.yml` (when `pipeline.cd` is enabled), `gt-lydite-clearance.yml` and `.lydite/exemptions.yml` (when lydite is enabled), the opt-in files, and a stub for each stage workflow. Delivery starts with a `verify-attestation` job that refuses a tag whose tree carries no passing attestation, then runs the CD stages, with a `cd-gate` aggregating them.

### The pipeline, and which files are yours

gt owns `ci-orchestration.yml` and `cd-orchestration.yml`. They wire the stages
together and nothing else:

```
attest
  ├─ ci-preflight
  │    └─ ci-build
  │         ├─ ci-test
  │         └─ ci-end2end
  ├─ lydite
  └─ lydite-baseline   ← push to the default branch only, and outside the gate
conventional-commits, governance
  └─ ci-gate     ← the required check for real job failures
```

The `ci-*` and `cd-*` stage files are **yours**. gt writes each one once as an
empty stub and then never touches it again — not to update it, and not to
delete it when you drop the stage. That is where your build, tests and
deployment go.

`ci-preflight` decides what runs: emit `run-build`, `run-test` or `run-end2end`
as `"false"` to skip a stage. The stub emits nothing, so everything runs until
you say otherwise. A skipped stage passes the gate, but preflight itself has to
run: a job-level `if:` that skips it leaves nothing that ran, and the gate fails.
`cd-preflight` does the same for `run-publish`, `run-deploy` and `run-verify`.

Each output decides its own stage and no other. Skipping a stage does not skip
the stages after it, so a stage can run without the artefacts of a skipped
predecessor: `run-build=false` on its own still runs `test`, and
`run-publish=false` still runs `deploy`. To stop those too, emit `"false"` for
each of them. A stage that fails or is cancelled does stop the stages after it,
and so does a preflight that did not run.

The `lydite` job forwards entirely to lydite's own reusable pipeline —
referral, scan, test and publish, orchestrated as one in
`lydite/actions/.github/workflows/lydite.yml@v1`. `ci-test` is not upstream of
it: it is optional and fully decoupled, an escape hatch for a suite lydite
doesn't run itself, and nothing in gt's own pipeline depends on it or reads
anything it produces.

`lydite-baseline` records the coverage baseline that pipeline compares a pull
request against, forwarding to `lydite/actions`' own baseline workflow through
gt's `reusable-lydite-baseline.yml`. It runs on a push to the default branch
and nowhere else, waits on `attest` rather than on `lydite` — a referral
verdict says nothing about what the baseline should be — and is the one job
outside `ci-gate`'s `needs:`: on a push there is nothing left to merge, so a
baseline that failed to record is worth a red job rather than a red gate on a
commit already on the branch.

### Two required checks, when lydite is enabled

Branch protection requires **`ci-gate`**, always, and — wherever lydite is
enabled — a second context, **`lydite/referral`**, alongside it. `ci-gate` is a
plain job in a workflow your repository owns, so its check name is just the
job name; because every stage is a job in that same workflow, it aggregates
them with `needs:` — no polling, no timeout, and no way to confuse "absent"
with "not started yet". A stage failure there is unclearable: fix it and push.

`lydite/referral` is different in kind, not just in name. A referral verdict
leaves the `lydite` job itself green — it is lydite's own commit status, not a
job result — so requiring `ci-gate` alone would let a referred pull request
merge with nothing red anywhere. It clears through the `/lydite clear`
PR-comment path, not by re-running anything — answered by a workflow of its
own, `gt-lydite-clearance.yml`, triggered on `issue_comment` rather than
`pull_request` so the logic deciding a clearance always runs from the default
branch, never from the pull request it is deciding about.

Rename a CI job and you edit `.gt-repo.yaml`, never the protection rule.

gt's reusable lydite workflows pass `relay` to lydite from their explicit input and fall back to the repository's `GT_LYDITE_RELAY` Actions variable when it is empty, so the variable `settings apply` sets decides the identity of PR comments and clearance replies unless `lydite.relay` is set — see [ADR 0001](docs/adr/0001-lydite-relay-defaults-via-a-live-actions-variable.md) for the full mechanism.

### Dependency bumps lydite does not refer

With no exemptions declared, lydite refers every change — every Dependabot
pull request included. So wherever lydite is enabled, gt renders
`.lydite/exemptions.yml` (under `lydite.dir` when one is set) as a managed
file, with a `dependency-version-bump` entry derived from `dependabot:`. A
bump is exempt only when it stays within patch or minor and its licence and
SCA rows are green, whoever wrote it.

| Ecosystem | Paths the entry covers, under its `directory` |
|---|---|
| `gomod` | `go.mod`, `go.sum` |
| `cargo` | `Cargo.lock` — never `Cargo.toml`, which lydite cannot measure |
| `npm` | `package-lock.json` — never `package.json`, for the same reason |
| `pip`, `docker`, `terraform`, `gradle` | nothing: lydite has no reader, so their bumps stay referred |
| `github-actions` | nothing: lydite cannot yet measure an action bump, so it stays referred |

```yaml
lydite:
  exempt_dependency_bumps: false   # default true; false refers every bump
  exemptions:                      # your own entries, rendered after the derived one
    - name: docs
      reason: Prose only; nothing runs from it.
      paths: ["docs/**"]
      # versions: patch-and-minor  # the one condition lydite knows
```

Edit `.gt-repo.yaml`, not the rendered file: `check` reports a hand edit as
drift. Patterns are lydite's anchored, repository-root-relative globs. lydite
reads the file from the base commit and refers any pull request that changes
it, so a sync that touches it needs a `/lydite clear` — see [ADR 0003](docs/adr/0003-lydite-exemptions-are-managed-not-scaffolded.md).

### Skipping work that was already validated

For a `pull_request` event GitHub tests `refs/pull/N/merge` — the merged result
of the PR into its base — and a squash merge produces a commit with that same
tree. So `ci-gate` records the tree it validated as a `gt/validated-tree`
commit status, and later runs compare against it:

- **push to the default branch** — if the tree already carries a passing
  attestation, every stage skips. The identical tree passed; re-running proves
  nothing.
- **tag push** — `cd-orchestration` refuses to publish a tree that carries no
  passing attestation. That is a stronger guarantee than re-running CI, which
  only tells you the code passes now, again.

It fails safe in every direction — a missing, unreadable or mismatched
attestation means run the pipeline.

### Pull requests are held to their base

An attestation reports what *was* tested. It cannot answer a question about a
tree that does not exist yet — and two pull requests that touch disjoint files,
are each green, and are semantically incompatible will both merge, breaking the
default branch with nothing out of compliance anywhere.

So wherever `pipeline.ci` is enabled, `settings apply` requires branches to be
up to date before merging (`strict_required_status_checks_policy` on the
ruleset's required checks). Once one of those two pull requests lands, the
other cannot merge until it is updated, and updating it runs `ci-gate` against
the tree that will actually land. There is no opt-out and no spec key for it:
`base_freshness` and `require_up_to_date` still parse, but nothing reads them,
and `gt repo sync` drops them from `.gt-repo.yaml`. The one break-glass is `settings.branch_protection.bypass` (`admin` by default, `none` to remove): repository admins may merge a pull request past unmet requirements, and cannot push to the branch directly.

gt applies no merge queue, and `settings apply` removes a `merge_queue` rule
from the ruleset it owns — see
[ADR 0002](docs/adr/0002-always-strict-freshness-instead-of-a-merge-queue.md).
The cost is that somebody updates a behind pull request before it merges;
for Dependabot, a pull request that falls behind is reported as behind the base
branch, skipped by the auto-merge job, and updated from the base branch (with
the GitHub App) so the next run finds it current. The update starts CI, and its
completion starts that next run.

### What CI cannot do, and why

GitHub blocks `GITHUB_TOKEN` from creating or updating anything under
`.github/workflows/`, so a compromised action cannot rewrite a repository's own
automation. Three consequences, all handled the same way:

- The weekly sync repairs everything *except* workflow files, and reports the
  ones it had to leave.
- Dependabot PRs touching `.github/workflows/**` can never self-merge — every
  repo with the `github-actions` ecosystem produces these routinely.
- Updating an orchestrator itself needs the same escalation.

In each case the in-repo job does what its token allows, and the rest escalates
to a local `gt repo fleet …` run using your own credentials. No long-lived
token is stored anywhere.

### Upgrading across a major

A major can change what your own `ci-*` and `cd-*` files mean, and gt never
edits those. `gt repo sync` and `gt repo fleet check|sync` warn about every
repository they move to a later major, and the pull request of a fleet sync says
so too.

Merge these changes to the default branch **before** the sync. They are safe
there under the older major, and a commit pushed to gt's sync branch is lost the
next time a sync replaces it:

- **To v6.** Each preflight output skips only its own stage, so emit `"false"`
  for every stage that must not run without a skipped one:
  - `run-publish=false` leaves `deploy` and `verify` running, so a delivery held
    back with it alone deploys something that was never published.
  - `run-deploy=false` leaves `verify` running.
  - `run-build=false` leaves `test` and `end2end` running.
- **To v6.** `ci-gate` and `cd-gate` fail when the only job of `ci-preflight` or
  `cd-preflight` is skipped, as an `if:` that leaves out draft pull requests does.
  Remove it, so that drafts are tested. Skipping every stage on a draft some other
  way is no substitute: the gate passes, and the same tree is not tested when the
  pull request is ready.

Your own gt configuration can need a change too:

- **To v6.** A `match` for `github.com` also covers an origin that uses an SSH
  alias of it, so a broad one, such as `github.com:*`, reaches clones it did not
  reach before:
  - The first matching profile applies, with its credentials. List a profile for
    the alias, such as `github-work:*`, before the broad one, or pass
    `--no-profile`.
  - Every matching setup template runs, whatever the order. Narrow a pattern that
    must not cover the aliased clones, for example to `github.com:me/*`.

### Getting started

```sh
gt repo init          # detect ecosystems, write .gt-repo.yaml
$EDITOR .gt-repo.yaml # prune what detection over-found, add notes
gt repo sync          # render the orchestrators and stage stubs
# move your build and test jobs into ci-build.yml / ci-test.yml
gt repo settings diff # preview branch protection changes
gt repo settings apply
```

Coverage gating, affected-test selection, mutation testing and the PR comment
all live inside `lydite test`, `lydite review` and `lydite publish` — gt
scaffolds nothing for them. `ci-test.yml` is yours to fill or leave as the
no-op stub; wire it up only for a suite lydite doesn't already cover.

Then add a setup template so new clones are governed automatically:

```yaml
setup:
  templates:
    - name: repo-governance
      match: ["github.com:pedromvgomes/*", "github.com/pedromvgomes/*"]
      run: gt repo sync --yes
```

See [docs/pipeline-design.md](docs/pipeline-design.md) for why it is shaped
this way. Setup runs in worktrees only, so the governance sync runs in the
default-branch and scratch worktrees and never at the bare root
([ADR 0004](docs/adr/0004-agent-config-renders-in-worktrees-only.md)).


## Coding-agent integration

This repo ships an `.agentic-toolkit/` directory that lets coding agents (Claude Code, Codex) discover and follow the bare-repo + worktree workflow without you having to re-explain it every session.

```
.agentic-toolkit/
  manifest.yaml                 # stacks and platforms (claude, codex); committed
  lock.yaml                     # pinned stack revisions; gitignored, locked afresh in each checkout
  definitions/
    instructions/gt-repo.md     # what gt is, and a map of where the detail is
    references/                 # the detail, one file per concern, read on demand
    rules/                      # prescriptive rules, one file per rule
  catalog/skills/use-gt/        # skill for driving gt from an agent, with ensure-gt.sh
  memory/                       # durable findings about the code, managed by `agtk memory`
```

Everything under `.agentic-toolkit/` is the **source**; the files an agent actually reads — `CLAUDE.md`, `AGENTS.md`, `.claude/`, `.agents/`, `.codex/`, `.mcp.json` — are rendered from it by [agentic-toolkit](https://github.com/pedromvgomes/agentic-toolkit) (`agtk render`, or `agtk sync` to refresh the stacks) and are gitignored. The manifest opts this repo into both the `claude` and `codex` platforms, which is why `AGENTS.md` is generated here rather than written by hand. Edit the definitions, never the rendered output.

- **`definitions/rules/`** holds the rules an agent follows strictly. `worktree-per-session.md` captures the non-negotiables: always use the bare-repo layout and give every session its own `gt wt add` worktree. The others guard invariants the code cannot enforce: the lydite referral context string, the relay fallback shared by the two reusable lydite workflows, listing rather than fetching a named GitHub resource, and never skipping the sole publisher of a required status.
- **`definitions/instructions/gt-repo.md`** is the entry point for an agent working on gt *itself* rather than with it. It stays short on purpose: it maps each area of the codebase to the reference in `definitions/references/` that governs it, so an agent reads the one that covers what it is about to change instead of all of them.
- **`catalog/skills/use-gt/`** is a skill (with the standard `name` + `description` frontmatter) that sends an agent to `gt clone` / `gt wt add` / `gt wt rm` instead of raw `git`, installs `gt` on demand through `scripts/ensure-gt.sh`, and asks the right pre-clone questions (which `gh` user to authenticate as, SSH vs HTTPS, etc.). This repository's manifest does not render it.
- **[Environment profiles](#environment-profiles)** close the other half of the loop: they pin which credential store the agent CLIs themselves read (`CLAUDE_CONFIG_DIR`, `CODEX_HOME`), so a run launched from the checkout bills the account you chose rather than the one the launching shell happened to export.

Why bother:

- **Consistency across repos.** Same auth wiring, same typed worktrees, same branch naming, regardless of which repo the agent is dropped into.
- **Parallel-safe sessions.** One worktree per session means multiple agent runs can work side-by-side without stepping on each other or on your default-branch checkout.
- **No bypassed validation.** Raw `git worktree add` skips the configured worktree-types check; routing through `gt` keeps everything inside the layout you've set up.
- **Self-bootstrapping.** The `use-gt` skill's `ensure-gt.sh` installs `gt` from the official release script if it's missing, so a fresh agent environment becomes productive on the first command.

## Shell completions

The installer installs the completion for your shell (zsh, bash or fish) unless `GT_NO_COMPLETION=1` is set. You can regenerate them manually:

```sh
gt completion zsh > "$(brew --prefix)/share/zsh/site-functions/_gt"   # Homebrew zsh, already on $fpath
gt completion bash > ~/.local/share/bash-completion/completions/gt
gt completion fish > ~/.config/fish/completions/gt.fish
```

If you don't use Homebrew zsh, pick a directory on your `$fpath` (check with `echo $fpath | tr ' ' '\n'`) or add your own:

```sh
mkdir -p ~/.zsh/completions
gt completion zsh > ~/.zsh/completions/_gt
# then in ~/.zshrc, before `compinit`:
#   fpath=(~/.zsh/completions $fpath)
```

Restart your shell (or `exec zsh`) to pick up new completions. If oh-my-zsh has cached an older `compinit`, also run `rm -f ~/.zcompdump`.

## Development

[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) maps the code and its invariants, and [docs/THREAT_MODEL.md](docs/THREAT_MODEL.md) says who and what gt trusts.

The Go module lives in `source/gt`:

```sh
cd source/gt
go test ./tests/... -coverpkg=./internal/... -coverprofile=coverage.out
go vet ./...
golangci-lint run
```

[toleo](https://github.com/pedromvgomes/toleo) releases gt: `toleo release` opens a release pull request from the Conventional Commits since the last tag, and merging it builds the binaries, tags, signs and publishes the GitHub Release and moves the floating major tag. A release publishes four `tar.gz` archives plus `checksums.txt` and its minisign signature, `checksums.txt.minisig`. Nobody pushes a tag by hand.

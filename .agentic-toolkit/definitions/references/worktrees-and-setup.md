# Worktrees, auth and setup

The half of gt that runs on a developer's machine: `clone`, `wt`, `scratch`,
`shell-init`, `set-auth`, `set-ssh-remote`, `setup`, `config`.

## The layout

`gt clone` produces a **gt-managed root**, not a checkout:

```
<root>/
  .bare/                 # the bare repository
  .git                   # a file pointing at .bare
  <default-branch>/      # the default-branch worktree
  feature/ fix/ chore/   # typed worktree directories, from config.worktree_types
  scratch/               # the persistent scratch worktree, detached at origin/<default>
  .envrc                 # written by set-auth; direnv exports GH_TOKEN, identity and profile
  .gt.yaml               # optional per-repo config, NOT committed inside the repo
```

A directory is a managed root only when it holds `.bare/` **and** the `.git`
file pointing at it. `git.FindManagedRoot` is the one check, and every root
lookup goes through it. A repository can track a `.bare` directory, whose git
config and sibling `.gt.yaml` gt would run as trusted, but git refuses to track
a path named `.git`.

Two facts hold the layout together and are easy to break:

- **`clone.Run` sets `core.bare=false` on `.bare` before any worktree exists.**
  Every worktree in the layout depends on that one-time fix-up.
- **Every worktree/scratch git call passes `dir=""`** and works only because
  `git.FindRepoRoot` returns an absolute root, which makes `--git-dir`
  absolute. A relative root silently breaks every one of them.

Both are recorded in the memory store; read `agtk memory show
clone-flips-core-bare-false` and `bare-git-calls-rely-on-absolute-root` before
touching `internal/clone` or `internal/worktree`.

`worktree.ParseSpec` is what validates `<type>/<name>` against
`config.worktree_types`. Raw `git worktree add` bypasses it, the branch-naming
rules, and the direnv wiring — which is what `agentic/rules/worktree-per-session.md`
tells agents, and what the `use-gt` skill exists to make automatic.

The default-branch worktree is never touched by `wt list`/`wt nuke` **only
because it lives outside `cfg.WorktreeTypes`** — no code protects it by name.
Adding the default branch to the type list would make `nuke` delete it.

## Removing a worktree

`wt rm`, `wt nuke` and `scratch --delete` all decide through `inspect` in
`internal/worktree/inspect.go` whether a removal loses something. Do not rely on
the refusal of `git worktree remove` for that. It looks at uncommitted changes
and submodules alone, and it follows the user's `status.showUntrackedFiles`. A
new way to lose work belongs in `inspect`, not in one command.

- `removeAsking` works out every loss, the branch's included, before it removes
  anything, and asks once. A question after the removal comes too late.
- A lock holds even with `--force`, and `nestedWorktrees` looks for one below the
  worktree too, because git does not. gt never passes git a second `--force`.
- gt runs no git inside a submodule. A branch can put files at its path that git
  takes for a repository with a configuration of its own, `core.fsmonitor`
  included (`git.ExecRunner` rules that out, from git 2.38 on), and only the remote knows which commits were fetched by hash or by a
  tag. So a submodule is always asked about.
- The branch to delete is read from the worktree's `HEAD`, not from the
  directory name. `.bare`'s own `HEAD` is detached and does not name the default
  branch.

## The scratch worktree

`<root>/scratch` is the one worktree for work that belongs on no branch.
`scratch.Ensure` creates it detached at `origin/<default>` (the default branch
is already checked out in its own worktree, and a branch can be checked out in
only one), and `clone.Run` calls it right after the default-branch worktree.
`Ensure` leaves an existing scratch worktree exactly as it is, because it may
hold uncommitted work. A failure to create it is warned about and returned as
the clone's exit status after auth and setup have still run, with `gt scratch`
named as the retry.

`gt scratch` creates the worktree when it is missing and otherwise prints its
state. `--reset` switches a detached scratch to `origin/<default>`, and a
scratch that is on a branch is reset from a branch chosen at a prompt and ends
detached there, with the local branch left untouched.
`--branch` creates it on a new branch chosen at a prompt instead of detached.
`--delete` removes it, and the branch it is on when that is `scratch`. `--no-setup` and `--yes` apply to
the setup templates run in the new worktree (`setup.RunInNewWorktree`).

`nuke` never collects it, since `scratch` is outside `cfg.WorktreeTypes`;
`prune-branches` protects the branch name `scratch`. Both report `Kept scratch
worktree`.

## Shell integration

A process cannot change its parent's directory, so `gt shell-init <bash|zsh|fish>`
prints a `gt` shell function. It gives each call a temp file, exports it to gt
as `GT_CD_FILE`, and `cd`s into the path gt wrote there once gt exits.
`shellinit.RecordCD` is the writer; `worktree.Add` calls it only after setup
succeeds, and it does nothing when `GT_CD_FILE` is unset. gt edits no rc file:
the user adds `eval "$(gt shell-init zsh)"` (bash likewise, fish
`gt shell-init fish | source`).

## Configuration

`internal/config` defines `Config` on `go.vipengele.org/config`: `Default()`,
the `config:`/`doc:`/`merge:` struct tags, and `Validate()`, which carries
every rule (reserved worktree types, profile and template name rules, ssh
aliases, `check_interval >= 1h` only when `auto_update` is enabled). `internal/app`
passes it to the App with `WithConfig` and `WithConfigOverlay`; commands read
it with `cli.ConfigFrom[config.Config](ctx)`. The `config` command group and
`GT_<KEY>` environment overrides are the library's.

- The global file is `$XDG_CONFIG_HOME/gt/config.yaml` (`~/.config/gt` on macOS
  too, because `app.PathsLayout` is the XDG layout); `GT_HOME` relocates it.
  Only `gt config edit` creates it.
- `.gt.yaml` at the managed root is an overlay, located by `OverlayPath`
  (walk up from the working directory to the managed root) and
  restricted to `OverlayAllow`: `worktree_types`, `ssh`, `setup`, `profiles`,
  `identities`.
  Anything else, `auto_update` included, stops the command.
- `profiles` and `setup.templates` are tagged `merge:"name"`, so an overlay
  entry replaces a same-named global entry in place. The untrusted-template
  gate depends on that in-place merge; `worktree_types`, `identities` and the
  `ssh` maps are untagged and replaced whole.
- `setup.LoadRepoTemplates` is a separate reader of a repository's own
  committed `.gt.yaml`; those templates ignore `match` and are untrusted. The
  `yaml:` tags on `Setup` and `Template` exist for it.

Prompts, messages and exit codes go through `*spec.Invocation`. Info, success,
warning and error lines and prompts write to stderr; stdout carries only result
text. A prompt without a terminal takes its default; a required one is a usage
error naming the flag. Usage errors exit 2, other errors 1.

## Auth, git identity and environment profiles

`gt set-auth` writes an idempotent `.envrc` at the managed root exporting
`GH_TOKEN` from `gh auth token --user <name>`, runs `direnv allow`, and appends
the matching profile's variables to the same file.

Between the two it exports `GIT_AUTHOR_*` and `GIT_COMMITTER_*` from
`identities[<user>]`, keyed by the user the token belongs to rather than by the
repository URL. A user with no entry gets no identity lines, which keeps the
`.envrc` bytes unchanged. The profile follows, so its variables win.

The problem profiles solve: a coding-agent CLI picks its credential store from
an environment variable — `CLAUDE_CONFIG_DIR`, `CODEX_HOME` — and inherits
whatever the launching shell exported, so the same command in the same worktree
authenticates as a different account depending on which terminal started it.

- gt attaches **no meaning** to the names or values. A CLI it has never heard
  of needs no gt release, just another entry under `env`.
- `match` is checked against the `origin` URL, and against the same URL with an
  SSH alias replaced by each host it stands for (`sshalias.URLs`). **First match
  wins** whichever URL matched, so order matters: a profile for one alias goes
  before one that covers the whole host. A profile with no `match` never applies
  on its own.
- **Nothing is opt-out by default.** With no profile matching, the `.envrc` is
  byte-identical to what gt wrote before profiles existed, so a sweep over
  existing clones rewrites none of them. `envrc-bytes-must-not-drift` in the
  memory store is this invariant, and `EnvrcContent` is where it lives.
- Values get `~/` or `$HOME` expanded and are then emitted literally, with `"`,
  `$`, `` ` `` and `\` escaped.
- **There is no prompt.** `gt clone` and `set-auth` run from clone hooks and
  CI, where a question is a hang.

Without `--user`, gt reuses the user already recorded in a managed `.envrc`,
which is what makes a bare `gt set-auth` the way to retrofit an existing clone.

## Setup templates

Templates run after `gt clone` and on demand via `gt setup`. They are plain
shell; gt does not introspect them.

**A bare layout runs setup only inside worktrees, never at the bare root.**
Agent configuration rendered at the root sits above every worktree, so each
session loads it twice (see `docs/adr/0004-agent-config-renders-in-worktrees-only.md`).
`setup.WorktreeTargets` lists the default-branch worktree and, when it exists,
the scratch worktree. `setup.ExecuteInWorktrees` runs the plan in each target
in order behind one confirmation, after checking every target exists, and stops
at the first failure naming the worktree and the `gt setup --from` resume
point. `setup.BarePlan` builds the plan for a bare root (the repository's own
committed `.gt.yaml` joins it, untrusted, unless `--setup` names a subset), and
`setup.RunInNewWorktree` is the one-worktree path shared by `gt wt add` and
`gt scratch`. All of them go through one untrusted-template gate.

- `name` plus exactly one of `run` (inline) or `script` (an executable path).
- `match` is glob-as-substring against the clone URL and its alias-resolved forms (`sshalias.URLs`). An empty `match` makes
  the template runnable only via `--setup <name>`.
- Environment: `GT_ROOT`, `GT_WORKDIR`, `GT_LAYOUT` (`bare` or `plain`),
  `GT_DEFAULT_BRANCH`, `GT_REPO_OWNER`, `GT_REPO_NAME`, `GT_REPO_URL`, and
  `GT_SETUP_PHASE` (`worktree` for every bare-layout run, `manual` for a plain
  checkout). `GT_WORKDIR` is the worktree the template is running in.
- gt prints the plan and prompts `y/n/d [y]`, skipped with `--yes` or no TTY.
- On the first non-zero exit gt stops and tells you to resume with
  `gt setup --from <template>`.

### The security model, which is not negotiable

Templates in your **global config** and in a **per-repo `<root>/.gt.yaml`** run
as you, with your environment. Both live on your machine where you put them.
Templates a **repository ships in its own committed `.gt.yaml`** are untrusted:
gated behind an explicit confirmation, and never auto-run without a TTY unless
`--yes` is passed. The untrusted gate is **plan-wide**, not per-template — see
`setup-untrusted-gate-is-plan-wide` in the memory store. Anything that would
let a committed template run unprompted is a security regression, not a
convenience.

## Staleness

`gt wt add` fetches origin and branches from `origin/<default>`, so a new
worktree is current. A branch that already exists locally is fast-forwarded to
its counterpart on origin, never past commits of its own. `gt clone`
passes `--single-branch` because a plain `git clone --bare` makes a local copy of
every branch: a fetch moves only `refs/remotes/origin/*`, so a copy would hide
the current branch.
**Nothing does that for the long-lived default-branch
checkout.** Before reporting what is on `main`, what a tag points at, or what
the latest release is, `git fetch origin --tags --force` and read `origin/main`.
gt force-moves its major alias on every release, so `v1` is the ref most likely
to be stale — and a stale ref does not fail, it answers.

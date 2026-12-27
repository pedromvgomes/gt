# Threat model

Read this before writing, reviewing or triaging code that touches access, secrets, personal data,
logging, untrusted input or network exposure. To report a vulnerability, see
[SECURITY.md](../SECURITY.md).

Paths under `internal/` are in `source/gt/`, and tests named here are in `source/gt/tests/`.

## What this is and where it runs

`gt` is a command-line tool one person runs on their own machine. It clones repositories into a
worktree layout, writes the `.envrc` that picks which GitHub account a checkout uses, and runs setup
commands. `gt repo` writes CI workflows, Dependabot settings and branch protection to a set of
repositories. Nothing listens on a network.

This repository also publishes reusable GitHub Actions workflows that those repositories, called
governed here, run in their own CI, so what is released here runs there.

## What we protect

1. The release signing key: it decides what `gt update` installs.
2. The releases and the floating major tag: every governed repository runs them, some with a write
   token.
3. The private key of the `gt-bot` GitHub App: its tokens can merge past unmet branch rules, and can
   change workflow files.
4. The user's machine and GitHub credentials, when the repository being cloned is hostile.
5. The meaning of a green gate: that `ci-gate` and the `gt/validated-tree` status come from a run that
   passed.

## Who is trusted

- **The person running `gt`**, with their global config and the `.gt.yaml` they put beside `.bare/`.
  Commands in either run without a repository warning, as a shell profile does (README, "Security
  model").
- **This repository's maintainers.**
- **People with push access to a governed repository**, not to forge a check. The gate catches mistakes
  between colleagues: whoever can push can change a workflow in their own pull request, or post a
  status. They must never be able to reach the `gt-bot` key or a signing key.
- **The owner's own tools**, `gt`, `toleo`, `lydite` and `agentic-toolkit`, at moving versions.

Pull request content, forks, issue text and anything fetched from the network are not trusted.

Trust in a party does not extend to the content of a change under review. That is untrusted whoever
wrote it.

## Untrusted input

| Input | Enters at | Before it is used |
|---|---|---|
| Setup commands in a cloned repository's own `.gt.yaml` | `internal/setup` | the user confirms the plan; without a terminal it is refused unless `--yes` is given |
| Pull request titles, commit subjects and other event fields in CI | `.github/workflows`, and the workflow templates in `internal/repogov/templates` | passed to a script through `env:`, never as an expression inside `run:` |
| A `/lydite` comment on a pull request | `.github/workflows/gt-lydite-clearance.yml` | runs only on `issue_comment`, so the default branch's workflow decides and never the pull request's |
| A CI run finishing on a branch named `dependabot/…` | `.github/workflows/dependabot-auto-merge.yml` | accepted only from this repository, since a fork can use the same branch name (ADR 0007) |
| A downloaded release | `internal/selfupdate`, `install.sh` | `checksums.txt` is verified against the minisign key, then the archive against the checksum; the installer can be told to skip the signature, see [Accepted risks](#accepted-risks) |

## Logs and output

- `gt` keeps no log file. `--log-level debug` writes to the terminal.
- **May be recorded**: opaque internal IDs, and request or user objects only when redacted.
- **Never recorded or printed**: credentials, and session and reset tokens.
- **Contact details**, email addresses included, are never logged. The one exception is a command
  printing the user's own name, email and GitHub username on their own terminal. They never go into CI
  logs or text sent to GitHub.
- An API method that takes an ID assumes the ID is opaque, and so safe to log. Passing an email, a name
  or another contact detail as an ID is the caller's error.

## Credentials

- **Rule:** a stored secret is used only through a GitHub environment that is limited to `main`, with no
  exception for tags. The `GITHUB_TOKEN` each job is given is not a stored secret.
- **GitHub access** is the user's own, through the `gh` command (`internal/repogov/settings.go`). The
  `.envrc` holds a `gh auth token` call, never a token (`internal/setauth`).
- **The update check** is made without a token, so the one scoped to a repository never reaches it
  (`internal/selfupdate`).
- **The signing key** is a secret of the `release` environment, which admits only `main`. The job that
  builds the binaries has no secret (`.github/workflows/toleo-ship.yml`, `toleo-build.yml`).
- **The App's private key** belongs only in the `gt-bot` environment, limited to the default branch, and
  never in a repository or organisation secret, which any branch a contributor can push could read
  (ADR 0006). `gt` reports that it is missing and never writes it
  (`TestEnvironmentReportsAMissingPrivateKeyAndNeverWritesIt`).

## Mechanisms to reuse

- **Running a repository's setup commands** goes through the plan and its one confirmation in
  `internal/setup`. One command from the repository makes the whole plan untrusted. Trust decided per
  command would let a repository reuse a trusted command's name (`BarePlan`,
  `TestBarePlanMergesRepoTemplatesAndMarksUntrusted`).
- **Calling `git` or `gh`** goes through `git.Runner` and `repogov.GH`, which pass an argument list and
  start no shell.
- **Writing a value into `.envrc`** goes through `shellDoubleQuote`, and a user name through
  `validGitHubUser` (`internal/setauth`).
- **Switching an environment to branch limits** refuses one that already holds a secret
  (`internal/repogov/environment.go`,
  `TestEnvironmentApplyRefusesAnUnrestrictedEnvironmentHoldingAnySecret`).
- **Merging past a referral** as the App is decided by the `only_referral_blocks` allow-list in
  `internal/repogov/templates/workflows/dependabot-auto-merge.yml.tmpl`. GitHub enforces nothing on that
  merge, so a condition is added to the list, never assumed.

## Accepted risks

| Risk | Why it is accepted | Holds as long as |
|---|---|---|
| Once confirmed, a repository's setup commands run with the user's full access, GitHub token included. The question takes Enter as yes and shows the repository's text as it was written | running those commands is the feature, and the person running `gt` decides | the user confirmed the plan, or passed `--yes` |
| CI runs the owner's own tools at moving versions, `lydite/actions@v1` among them | they have the same owner, and a moving tag is how fixes arrive (`.github/workflows/reusable-lydite.yml`) | the owner stays the same, and every third-party action or download is pinned |
| Dependabot's minor and patch updates merge without a person reading them | the waiting period gives a bad release time to be found and withdrawn (`CooldownDays` in `internal/repogov/render.go`) | the waiting period and passing checks stay, and a major update needs a person |
| Somebody with push access can make a check look green | they are trusted not to (see "Who is trusted") | they cannot reach the `gt-bot` key or a signing key |
| A stage that the repository's own stage file skips passes the gate, and its tree counts as validated without it | the people who write that file decide what is tested, as with `run-<stage>=false` (`nothingRan` in `internal/repogov/pipeline.go`) | a skipped preflight, which decides nothing, fails the gate |
| A gt release changes every governed repository's checks at once | `GITHUB_TOKEN` cannot write workflow files, so a moving tag is the only way a fix reaches them (`.agentic-toolkit/definitions/references/release.md`) | only the release workflow makes a release and moves the tag |
| A repository admin, or an agent using their token, can merge past unmet checks | it is the way out when a required check is stuck (ADR 0002) | it applies to pull requests only, never to a direct push |
| `install.sh` installs on the checksum alone when `minisign` is missing and the person sets `GT_ALLOW_UNSIGNED=1` or answers yes | they chose it (README, "Install") | it stays off by default |
| Once added, a dependency is trusted in every job, its install scripts included, even where a job publishes or signs | adding a dependency means vetting it | it was vetted when it was added |

## Judging a finding

1. Does the attacker it needs already hold a trusted position above, without going through a change
   under review? Then it is a correctness bug at most, not a vulnerability.
2. Does untrusted input reach something it can harm, without the handling stated above? Then it is a
   vulnerability.
3. Is its whole harm an accepted risk, under the stated condition? Then it is settled.
4. Is it not covered here? Say so, and judge it on its own.

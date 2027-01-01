# Dependabot and auto-merge

`.gt-repo.yaml` declares the ecosystems; gt renders `.github/dependabot.yml`
from them, with the cooldown and the commit-message prefixes coming from gt's
templates rather than the spec, so changing them everywhere is one release.

`gt repo init` detects ecosystems from the files on disk (`repogov/detect.go`,
which collapses npm and cargo workspaces to their root). For gradle, a
directory is folded only when the remaining entries update every version-bearing
file its own entry would: build and settings files, wrapper properties, version
catalogs and applied dependency scripts, each as Dependabot's own fetcher and
parser find them. A project or included build with its own catalog therefore
keeps its entry. Detection over-finds on purpose; pruning it is a human step.

## The merge executor

The cooldown in `.github/dependabot.yml` is the supply-chain guard: by the time
a PR exists the upstream release has been in the wild long enough to surface
yanks and compromised publishers. The auto-merge job is only the merge executor
on top of that. It is rendered whole into each repository's
`.github/workflows/dependabot-auto-merge.yml` from
`templates/workflows/dependabot-auto-merge.yml.tmpl`, not called as a reusable
workflow, so the job that holds the App key is the repository's own.

Policy comes from `gt repo config --json`, **never from yq** — `//` is the
alternative operator, so it treats an explicit `false` exactly like an absent
key, and `delete_branch: false` once read back as true.

```yaml
dependabot_auto_merge:
  enabled: true
  max_bump: minor        # patch | minor | major — above this, a human reviews
  delete_branch: true
gt_bot_app:                # required while dependabot_auto_merge.enabled is true
  client_id: ""            # settings apply writes it as APP_CLIENT_ID
  id: 0                    # numeric App id; settings apply adds the App as a ruleset bypass actor
```

Three details in that job are load-bearing and easy to undo:

- **Process substitution, not a pipe**, feeding the `while read` loop, so
  per-PR state (`failed`) survives past `done` under `set -e`.
- **`--limit 200`** on `gh pr list`. gh defaults to 30 and silently drops the
  oldest bumps once a repo has more open PRs than that.
- **Mergeability is computed lazily.** The first read returns `UNKNOWN` and
  starts the calculation, so a freshly opened PR is almost always `UNKNOWN` on
  the first look. The loop re-reads until it settles and treats a still-unknown
  answer as not mergeable, which is the safe direction.

`UNSTABLE` is eligible: required checks passed and only optional ones failed,
and branch protection already enforces the required set.

## Title parsing

Dependabot's format is stable — `bump <pkg> from <old> to <new>`, optionally
` in /path` — but two variants have each broken classification once:

- **A bare major.** `bump actions/checkout from 4 to 5` when the action is
  pinned to a moving tag. Demanding a full semver skipped precisely the PRs
  that touch `.github/workflows/**`, which is the whole reason `merge-pending`
  exists.
- **A requirement operator.** `update cargo-nextest requirement from =0.9.143
  to =0.9.144` — cargo's exact-version operator, Ruby's `~>`, npm's `^`. A
  repository pinning its toolchain in cargo manifests opens mostly these.

Both are handled by `dependabotTitle` in `fleet.go` and by the equivalent bash
regex in the template's `classify_bump`; **the two must be changed together**, and
`TestAutoMergeEligibilityAgreesWithParseBump` fails when they disagree. A compound range
(`from >=1.0,<2.0`) deliberately does **not** match: its halves reduce to no
single old/new pair, and a wrong answer here merges a bump nobody classified.
No match means the PR is reported as needing a human.

In bash the pattern is held in a variable, not written inline: bash parses `(`,
`)`, `|` and `<` in an unquoted `=~` pattern as shell metacharacters, but never
inside a variable's expansion.

## Merging behind strict required checks

Both the workflow and `MergePending` merge with `gh pr merge --squash`, adding
`--delete-branch` — the workflow when `dependabot_auto_merge.delete_branch` is
true (the default), `MergePending` always. Neither asks GitHub anything about
the base branch first: gt applies no merge queue, and a queue is the one thing
that makes gh refuse `--delete-branch` outright, before merging.

What does shape the merge is strict required checks, which every governed
repository with a gate has. Each merge to the base leaves every other open
Dependabot PR with `mergeStateStatus` `BEHIND`, and both paths merge only
`CLEAN`, `HAS_HOOKS` and `UNSTABLE`. A `BEHIND` PR is reported as "behind the
base branch" and skipped, and the path brings it up to date. The workflow queues
each `BEHIND` PR whose bump `max_bump` allows and, once the run's merges have
advanced the base, updates one of them with `gh api -X PUT
.../update-branch`, bound to the head SHA of a listing taken after the merges, so a branch that
changes after that is refused rather than updated unseen. The call runs under a
60-second limit; a failed update fails the job, after the rest of the run is
processed. An
HTTP error response means GitHub refused the write, so the next queued PR gets the
slot, up to three attempts, and one PR a rule keeps rejecting cannot starve the
others; a timeout or dropped connection may follow an accepted write, so it ends
the run's updates. `update-branch` answers 202 and applies asynchronously, so a
run that listed before an earlier update landed can find its expected head moved:
GitHub answers 422 naming the head, the job logs a skip and ends its updates, and
it does not fail. Each merge is bound to the classified head with
`--match-head-commit`, and a branch that moved is skipped for the next run.

One update per run because each merge to a strict base leaves the others behind
again, so updating the whole backlog only multiplies CI runs.

### The loop

With the App and `pipeline.ci` both rendered, the job also runs when the
`gt CI` workflow completes on a `dependabot/**` branch
(`workflow_run`, which executes on the default branch, where the `gt-bot`
environment admits it). The update a run makes starts `gt CI`, and that
completion starts the next run, which merges what became mergeable and updates
the next behind PR: a backlog drains without a dispatch. The schedule stays as
the recovery. The job's `if:` admits a `workflow_run` only from this
repository's own run, since a fork pull request from a branch named
`dependabot/x` passes the branch filter; it passes `schedule` and
`workflow_dispatch` unconditionally. Runs share one concurrency group and a
waiting run is replaced by a newer one, which is harmless because every run
lists every open PR afresh. A cancelled upstream run also enters the job, and
the guard below handles it.

A PR is **in flight** while CI it started is running, and the run updates no PR
while one is, so two sets of CI never race for the same base. A PR is in flight
when it is eligible (not a draft, a parseable title, a bump within `max_bump`),
up to date with its base (`compare` `behind_by` is 0), its head commit is under
60 minutes old (a template constant), and its `ci-gate` check has not concluded:
the latest `ci-gate` check run decides, by start time, and a run that is
completed with any conclusion, a cancelled one included, has concluded. Every
other check and status, `lydite/referral` included, is ignored. Age is the head
commit's committer date, which GitHub sets to the update time for an
`update-branch` merge commit. The guard runs after the merge pass on a fresh
listing, so a merge, which leaves the other PRs behind, clears it. A head older
than 60 minutes with no concluded gate is logged as a `::warning::` and does not
hold the update. A listing, compare, rollup or commit date that cannot be read
skips the update with a warning and leaves the run green.

What re-enters the job after a guard exit is a later `gt CI` completion on a
Dependabot branch, or the schedule. With one PR in flight nothing else
completes, so a gate that never appears (CI never started, a startup failure, a
cancel of the current head) or a transient read failure ends the chain until the
next scheduled run, visible only as a warning on a green run. The 60-minute bound
frees a stuck PR only for a run that happens after it. `gt repo fleet merge-pending` lists
only PRs that touch workflow files, and with `--merge` comments exactly
`@dependabot rebase` on those that are behind (`repogov.RequestRebase`, which
runs as you); any other behind PR is updated by the workflow or by hand. Only
Dependabot PRs are ever listed, so no other author's PR is touched.

**Who acts matters.** Dependabot answers `@dependabot rebase` from anyone
without push access with "only users with push access can use that command" and
does nothing. A GitHub App bot has no repository role, so it is refused whatever
permissions its installation holds, as is `github-actions[bot]`. The workflow
therefore does not comment: it updates the branch through the API with the App
token. The App token is required because a push made with `GITHUB_TOKEN` starts
no workflow runs, so the required checks would never run on the updated branch;
without an App the job skips the PR and says why. Updating the branch adds a
commit, after which Dependabot no longer rebases or force-pushes that PR itself,
so a later conflict with the base needs a person: update the branch by hand, or
comment `@dependabot recreate` to have it rebuilt. For that reason a PR the job
would never merge (a bump above `max_bump`) is not updated.

## Merging past a referral

A Dependabot bump needs no lydite referral. The job therefore merges a PR GitHub
reports as `BLOCKED` when its only unmet check is `lydite/referral`, whatever
state that status is in: `pending` (lydite publishes a referral awaiting a person
as pending, "referred — comment /lydite clear"), `failure` or `error`. It merges
as the App, whose ruleset bypass lets the merge through, and only when every one
of these holds:

- `ci-gate` is a check run that passed. It aggregates the lydite job, so a
  pending referral beside it is the verdict of a job that ended; a gate that is
  absent, a commit status or still running never qualifies.
- Every other check on the head passed, and every status the ruleset requires
  has reported and passed.
- Every rule type on the base branch is one the job accounts for, no review is
  outstanding, no review thread is unresolved and last-push approval is not
  required.
- Every commit on the head is signed by GitHub and committed by `web-flow`, and
  is either authored by `dependabot[bot]` or a merge of the base authored by the
  App's own login (`<app slug>[bot]`), which is what the job's branch update
  makes. A referral exists to have a person read a change that is not a plain
  bump, so a commit anyone else pushed keeps the PR blocked. A pusher can set a
  commit's author to Dependabot, and with a signing key of their own have it
  verified, but cannot make GitHub its committer. A person's update of the
  branch, a conflict resolution or a fixup commit also keeps it blocked, as does
  a head of 250 commits or more (the listing stops there) or one the job cannot
  read; the run logs that the head carries a commit that is not Dependabot's, and
  `@dependabot recreate` rebuilds the PR from the base.

A second run on the same head SHA (a title edit, a reopen, a manual re-run)
leaves the earlier passed gate in place while a new lydite job runs. The new
run's unfinished checks fail "every other check passed", which narrows that
window without closing it: a job waiting on its `needs` has no check run yet, so
between one job ending and the next being created the referral can be pending
for a verdict that has not finished.

## The workflow-scope gap

GitHub blocks `GITHUB_TOKEN` from writing anything under `.github/workflows/`,
and no `permissions:` key grants the scope. So:

- The weekly sync repairs everything *except* workflow files and reports what
  it left.
- Dependabot PRs touching workflows can never self-merge — every repo with the
  `github-actions` ecosystem produces these routinely.

Two escapes, and no long-lived token anywhere:

- `gt_bot_app` (required by `dependabot_auto_merge.enabled`) mints a token from a GitHub App. It
  also lets the job update a `BEHIND` PR with CI running on the result (see above). Opting in without the
  credentials **fails the run** rather than degrading — falling back to
  `GITHUB_TOKEN` would look green while doing exactly what the opt-in was meant
  to stop. App permissions: contents and pull requests write; workflows write
  only to merge PRs that touch `.github/workflows/**`.
- `gt repo fleet merge-pending --owner <name> [--merge]` runs locally with your
  own credentials, applying the same eligibility gates as the in-repo job so
  the escalation path cannot be used to bypass them.

## Where the App credentials live

In the `gt-bot` **environment**, never in repository or organisation
secrets, which any branch a contributor can push may read through a workflow it
edits. The environment's deployment branches are limited to the default branch,
so a job on any other ref is refused before a step runs.

- The job joins the environment itself (`environment: gt-bot` on the
  rendered job) and reads `vars.APP_CLIENT_ID` and `secrets.APP_PRIVATE_KEY`
  from it, so nothing crosses a workflow boundary. A job called through `uses:`
  was observed to read its environment's variables but not its secrets unless
  the caller passed `secrets: inherit` (see ADR 0006), and a caller job cannot
  join an environment: that is why the job is rendered inline rather than
  called.
- A file rendered without an App joins no environment (an environment reference
  would otherwise record a deployment per run) and never names the key, so
  `secrets` could only resolve to a repository or organisation secret readable
  from any branch. A spec that has opted into an App since fails the job with
  "rendered without the App" until `gt repo sync` re-renders it.
- The guarantee about which key is read needs the key to live **solely** in the
  environment, which carries gt's default-branch policy: a named environment
  with no secret, or no policy (a mistyped name GitHub creates on first
  reference), falls back to a repository-level key and mints on any ref. The key
  must not also exist as a repository or organisation secret, in this
  repository or in any other repository the App is installed on. An App private
  key mints a token for every installation, so a copy readable from a branch
  anywhere reaches this repository too. Removing this repository from a shared
  organisation secret's selected repositories is only a transitional step and
  does not meet the guarantee. The guarantee holds only while every live private
  key of the App is held solely in an environment restricted to its
  repository's default branch, in every repository the App is installed on, or
  while this repository uses an App installed nowhere else. A repository on a
  plan without deployment-branch policies has no such environment (see below),
  so an App installed there never meets it. From a shared key, in order:
  generate a new private key, store it in this environment, and revoke the
  shared key once no other repository reads it.
- `gt repo settings apply` creates the environment (`environment.go`), restricts
  it with a **custom** branch policy naming the default branch — not "protected
  branches only", which keys on classic protection gt does not write — removes
  any other branch policy, and writes the `APP_CLIENT_ID` variable from
  `gt_bot_app.client_id`, and adds the App (`gt_bot_app.id`, an `Integration` actor) to the
  ruleset's bypass actors for pull requests only, so it can merge past unmet
  requirements but never push to the default branch; `settings diff` reports
  `ruleset.bypass.gt_bot_app` until it is there. A reviewer or wait timer a human added is carried
  through the PUT, which would otherwise reset them.
  `prevent_self_review` is sent only alongside reviewers: GitHub answers 422 to
  it, even `false`, on an environment with none.
  An existing environment that is not yet restricted and holds any secret is
  refused, and `settings diff` reports the same blocker: switching it to custom
  policies changes which refs can read every secret in it, and reinstates any
  retained policy before apply can remove it. Delete the secrets, re-run apply,
  then store a newly generated App private key and revoke the old one in the
  App's settings; a key read from an unrestricted environment may have been
  exposed to a ref it admitted, so it is replaced, not put back.
- Apply and diff compare the repository's live `default_branch` with the spec's
  `settings.branch_protection.branch` and, when they differ, refuse to write the
  environment (diff reports the mismatch): the job runs on the live
  default, but the ruleset protects the spec's branch, so admitting the live
  one would release the key to a branch gt does not protect. Apply checks the
  default branch before any protection write, narrows a restricted
  environment's policies to the spec's branch before the ruleset moves, and
  adds that branch's policy before it writes the Lydite relay variable.
  During a mismatch diff still reports the secrets blocker of an unrestricted
  environment, and names the key's prerequisite instead of the
  `gh secret set` command whatever the environment's state.
- A missing `gt_bot_app.client_id` or `id` is **not a load-time error**. Every gt
  command loads the spec — the auto-merge job's own `gt repo config` included —
  so validation refusing it would break all of them. `settings diff` reports
  `APP_CLIENT_ID` with the setting to add, `settings apply` still converges the
  environment and branch policy but writes no variable (never an empty one),
  and the job fails with its "credentials missing" message until the id is set.
- The private key is **never written by gt**. GitHub cannot hold an empty
  secret, and a placeholder would pass the presence check and then fail inside
  `create-github-app-token` with a misleading error. `settings diff`
  reports `APP_PRIVATE_KEY` as unset with the command that sets
  it, `gh secret set APP_PRIVATE_KEY --env gt-bot < key.pem`, only
  once the environment is restricted to one branch policy admitting the spec's
  branch (the prerequisite otherwise), and with the rule that the key is a new
  one never also stored as a repository or organisation secret.
- On a plan without rulesets (a private repository on a free plan) there are no
  environments with branch policies either, so `settings apply` skips the
  environment, `settings diff` does not report it, and the warning says the App
  credentials have no safe home there.
- Disabling auto-merge leaves the environment and its secrets in place.

## Where the job's logic and pins come from

The job body is frozen into the rendered file at the gt version that wrote it:
a fix to the merge script reaches a repository only through `gt repo sync`, and
gt-sync's `GITHUB_TOKEN` cannot push workflow files, so that sync runs locally
or with an App token. The job installs the newest release of the major it was
rendered for (`GT_MAJOR`, the same major the other callers pin), so a later
major, which may read a different policy, is never installed into a file written
for an earlier one; within a major the `gt repo config --json` keys it reads
must stay backward compatible.

The SHAs of the actions in the job, and in every other workflow gt renders, are
written once, in `templates/pins/action.yml`, a composite action that is never run. gt's
Dependabot configuration tracks that directory, so a bump is a normal pull
request against gt that ships in the next release. The rendered
`dependabot.yml` excludes every managed workflow it renders from the
repository's `github-actions` entry (`exclude-paths`), the reusable-workflow
callers included: a bump landed there by Dependabot would only be drift that
`gt repo check` reports. The stage workflows gt scaffolds belong to the
repository, so Dependabot updates those.

A bump of `templates/pins/action.yml` fails gt's own governance check until the
checked-in workflows are re-rendered, and that is intended: a pin change needs a
gt release, and the release is what carries it to every repository, so none is
left on an old pin.

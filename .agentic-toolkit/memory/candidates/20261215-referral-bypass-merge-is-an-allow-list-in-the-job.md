---
about: "the gt-bot App is a ruleset bypass actor, so GitHub enforces nothing on its merges; the auto-merge job's only_referral_blocks allow-list is the sole gate for a BLOCKED PR, and the branch-update step is held by an in_flight guard on a fresh listing"
saw:
  - source/gt/internal/repogov/templates/workflows/dependabot-auto-merge.yml.tmpl
  - source/gt/internal/repogov/settings.go
  - source/gt/tests/repogov_render_test.go
---

`gtBotBypassMode` in `internal/repogov/settings.go` adds the App to the ruleset as an `Integration`
bypass actor in `pull_request` mode, so a merge made with its token skips required checks, strict
up-to-date, approvals and thread resolution alike. The template's `only_referral_blocks`
(`dependabot-auto-merge.yml.tmpl:318`) is then the only thing that decides a BLOCKED PR may merge.
It is an allow-list; a deny-list leaks, because a missing gate, an unresolved thread or a
last-push approval does not change `mergeStateStatus` from BLOCKED. It requires:

- `lydite/referral` present, every entry `PENDING`, `FAILURE` or `ERROR` (`:333`; not only failing).
- `ci-gate` present as a `CheckRun` with `SUCCESS` (`:335`; a commit status of the same name does
  not count), every other check `SUCCESS`/`NEUTRAL`/`SKIPPED` (`:334`).
- `reviewDecision` not `REVIEW_REQUIRED`/`CHANGES_REQUESTED` (`:336`); `require_last_push_approval`
  off and `threads_resolved` true (`:320`; GraphQL, fails closed, and over 100 threads is refused).
- Only rule types the allow-list knows, every other required status passed, none pinned to an
  integration (`:330-332`).
- `head_is_dependabot_only` (`:297`), run last: every commit verified, committed by `web-flow`, and
  authored by `dependabot[bot]` or a merge commit (more than one parent) authored by `APP_LOGIN`;
  listing capped, `length < 250`.

Around it: the job re-reads the PR before merging and skips a changed head (`:463-470`), merges
with `--match-head-commit` (`:536`), and for a bypass re-reads the base tip and re-runs the
allow-list immediately before the merge (`:553-558`). A BLOCKED PR that is also behind is queued
for a branch update rather than merged (`:510-521`).

Branch-update flow and the loop (`:611-734`):

- The job runs on `schedule`, `workflow_dispatch` and, rendered only with the App and `pipeline.ci`
  (`.AutoMergeLoop`), `workflow_run` of `gt CI` completing on `dependabot/**` (`:40-45`). A
  `workflow_run` is accepted only when `head_repository.full_name == github.repository`, because a
  fork PR from a branch named `dependabot/x` passes the branch filter (`:69`).
- After the merge pass, `in_flight` (`:620`) judges each eligible PR (not draft, rank within
  `max_bump`) on a fresh `gh pr list` (`:654`), not the start-of-run listing: in flight means
  `behind_by == 0`, head commit committer date under 3600s old, and the latest `ci-gate` check run
  not `COMPLETED`. Any in-flight PR clears `update_queue`; a failed read (rc 2) also skips the
  update, with a warning.
- The single update uses the fresh listing's head as `expected_head_sha` (`:699`, `:713`). HTTP 422
  naming `expected head sha` is a logged skip that ends the run's updates without failing it
  (`:721-724`); other 4xx fails the job, at most three attempts; a timeout stops updating.
- Classification is the `classify_bump` function (`:344`), used by the merge loop and the
  in-flight pass alike.

Tests: `TestAutoMergeBypassesOnlyTheReferralStatusAtRuntime`, `TestAutoMergeHoldsTheUpdateWhileAPRIsInFlight`,
`TestAutoMergeJudgesTheGuardAfterTheMerges`, `TestAutoMergeSkipsWhenAnUpdateFindsTheHeadMoved`,
`TestAutoMergeReentersWhenDependabotCICompletes` in `tests/repogov_render_test.go`.

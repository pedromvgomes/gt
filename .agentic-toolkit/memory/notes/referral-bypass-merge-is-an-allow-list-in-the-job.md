---
name: referral-bypass-merge-is-an-allow-list-in-the-job
kind: invariant
description: The gt-bot App is a ruleset bypass actor, so GitHub enforces nothing on its merges; the auto-merge job's only_referral_blocks allow-list is the sole gate for a BLOCKED PR, and the branch update is held by an in_flight guard on a fresh listing.
anchors:
  - path: source/gt/internal/repogov/templates/workflows/dependabot-auto-merge.yml.tmpl
    blob: 0f886e0bbae5
  - path: source/gt/internal/repogov/settings.go
    blob: 447e0d2e3142
  - path: source/gt/tests/repogov_render_test.go
    blob: e0315cd6e9ad
confidence: verified
---

Line numbers are in `dependabot-auto-merge.yml.tmpl` (`source/gt/internal/repogov/templates/workflows/`).
Function and call-site lines (`:297`, `:318`, `:344`, `:505`, `:554`, `:620`, `:657`, `:740`) were
re-checked; the finer-grained ones inside those functions were carried over from the explorer.

`gtBotBypassMode` in `source/gt/internal/repogov/settings.go` adds the App to the ruleset as an
`Integration` bypass actor in `pull_request` mode, so a merge made with its token skips required
checks, strict up-to-date, approvals and thread resolution alike. The template's
`only_referral_blocks` (`:318`) is then the only thing that decides a BLOCKED PR may merge. It is an
allow-list; a deny-list leaks, because a missing gate, an unresolved thread or a last-push approval
does not change `mergeStateStatus` from BLOCKED. It requires:

- `lydite/referral` present, every entry `PENDING`, `FAILURE` or `ERROR` (`:333`; not only failing).
- `ci-gate` present as a `CheckRun` with `SUCCESS` (`:335`; a commit status of the same name does
  not count), every other check `SUCCESS`/`NEUTRAL`/`SKIPPED` (`:334`).
- `reviewDecision` not `REVIEW_REQUIRED`/`CHANGES_REQUESTED` (`:336`); `require_last_push_approval`
  off and `threads_resolved` true (`:320`; `threads_resolved` at `:278` is GraphQL, fails closed,
  and over 100 threads is refused, `:282`).
- Only rule types the allow-list knows, every other required status passed, none pinned to an
  integration (`:330-332`).
- `head_is_dependabot_only` (`:297`), run last (`:338`): every commit verified, committed by
  `web-flow`, and authored by `dependabot[bot]` or a merge commit (more than one parent) authored
  by `APP_LOGIN`; listing capped, `length < 250` (`:304`).

Around it: the job re-reads the PR before merging and skips a changed head (`:466-469`), merges with
`--match-head-commit` (`:536`), and for a bypass re-reads the base tip and re-runs the allow-list
immediately before the merge (`:554`). A BLOCKED PR that is also behind is queued for a branch
update rather than merged (`:505-521`).

Branch-update flow and the loop (`:620-760`):

- The job runs on `schedule`, `workflow_dispatch` and, rendered only with the App and `pipeline.ci`
  (`.AutoMergeLoop`), `workflow_run` of `gt CI` completing on `dependabot/**` (`:40-44`). A
  `workflow_run` is accepted only when `head_repository.full_name == github.repository`, because a
  fork PR from a branch named `dependabot/x` passes the branch filter (`:69`).
- After the merge pass, `in_flight` (`:620`) judges each eligible PR (not draft, rank within
  `max_bump`, `:673-675`) on a fresh `gh pr list` (`:661`), not the start-of-run listing: in flight
  means `behind_by == 0`, head commit committer date under `stale_after=3600`s old (`:657`), and
  the latest `ci-gate` check run not `COMPLETED`. Any in-flight PR clears `update_queue`; a failed
  read (rc 2) also skips the update, with a warning.
- Latest-gate sort key (`:639`): a run whose `startedAt` is null, empty or starts with `0001-`
  sorts as `"~"` (newest) unless its `status` is `COMPLETED`, in which case `"0"` (oldest). An
  unstarted run is the newest, but a gate cancelled while queued never outranks a running one. A
  cancelled gate has concluded (`:643`).
- `in_flight` records `behind_by` per PR as `"<number> <behind>\n"` lines in the global `behind_by`
  (`:625`, initialised `:659`). The update loop reads it back with `awk` (`:717`) instead of calling
  `compare` again.
- Update loop (`:704-760`): the head comes from the fresh listing `fresh.json` (`:706`), not the
  queued head, and is passed as `expected_head_sha` (`:740`). A queued PR absent from `behind_by`
  (the guard did not compare it: now draft, ineligible bump, or no longer eligible) is skipped with
  `::warning::` whether or not its head moved (`:716-721`). A PR whose fresh head differs from the
  queued one and whose recorded `behind_by` is `0` is skipped (`:726-730`), because update-branch
  answers an up-to-date branch with a 422 that is not a head mismatch. A PR absent from the fresh
  listing is "no longer open" and skipped (`:707-709`).
- HTTP 422 naming `expected head sha` is a logged skip that ends the run's updates without failing
  it (`:747-749`); other 4xx fails the job, at most three attempts (`:731`); a non-4xx outcome
  (timeout) stops updating (`:754-758`).
- Classification is the `classify_bump` function (`:344`), used by the merge loop and the in-flight
  pass alike.

Tests in `source/gt/tests/repogov_render_test.go`:
`TestAutoMergeBypassesOnlyTheReferralStatusAtRuntime` (`:1128`),
`TestAutoMergeHoldsTheUpdateWhileAPRIsInFlight` (`:1271`), `TestAutoMergeJudgesTheGuardAfterTheMerges`
(`:1345`), `TestAutoMergeSkipsWhenAnUpdateFindsTheHeadMoved` (`:1372`),
`TestAutoMergeReentersWhenDependabotCICompletes` (`:1402`). Whether they cover the sort key and the
`behind_by` skips was not checked. See [[dependabot-rebase-needs-a-human-commenter]].

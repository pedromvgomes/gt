---
about: "the gt-bot App is a ruleset bypass actor, so GitHub enforces nothing on its merges and the auto-merge job's only_referral_blocks is the sole gate for merging a BLOCKED PR"
saw:
  - source/gt/internal/repogov/templates/workflows/dependabot-auto-merge.yml.tmpl
  - source/gt/internal/repogov/settings.go
  - source/gt/tests/repogov_render_test.go
---

`gtBotBypassMode` in `internal/repogov/settings.go` adds the App to the ruleset as an `Integration`
bypass actor in `pull_request` mode, so a merge made with its token skips required checks, strict
up-to-date, approvals and thread resolution alike. The auto-merge template's `only_referral_blocks`
is then the only thing that decides a BLOCKED PR may merge, and it has to be an allow-list of every
BLOCKED cause it accepts: `lydite/referral` failing, `ci-gate` present as a *check run* (a commit
status of the same name does not count), every other check green, `reviewDecision` not
`REVIEW_REQUIRED`/`CHANGES_REQUESTED`, no unresolved review thread (a GraphQL query that fails
closed), and `require_last_push_approval` off. A deny-list leaks: a missing gate, a thread or a
last-push approval does not change `mergeStateStatus` from BLOCKED, so the bypass would merge it.

The state read at list time is stale once an earlier merge moves the base, so the job re-reads each
PR just before merging and skips one whose head differs from the listed head.
`TestAutoMergeBypassesOnlyTheReferralStatusAtRuntime` pins each disqualifier through a stubbed `gh`.

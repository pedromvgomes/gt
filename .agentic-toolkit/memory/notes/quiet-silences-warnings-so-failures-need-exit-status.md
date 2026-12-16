---
name: quiet-silences-warnings-so-failures-need-exit-status
kind: invariant
description: inv.Warning prints nothing under --quiet, so every warn-and-continue loop must also count failures and return an error, or a quiet partial failure exits 0 silently.
anchors:
  - path: source/gt/internal/worktree/*.go
    matches:
      - path: source/gt/internal/worktree/worktree.go
        blob: bc61d5f51dd7
  - path: source/gt/internal/cli/*.go
    matches:
      - path: source/gt/internal/cli/cli.go
        blob: 8262396f42ea
      - path: source/gt/internal/cli/local.go
        blob: 2ab774fef210
      - path: source/gt/internal/cli/repo.go
        blob: 5ae128b1d72b
      - path: source/gt/internal/cli/repo_fleet.go
        blob: 98fd7950d5c2
      - path: source/gt/internal/cli/repo_settings.go
        blob: f79621f40a4c
  - path: source/gt/internal/setup/runner.go
    blob: c8fd9bcb4908
  - path: source/gt/tests/worktree_test.go
    blob: 6ddda456cd55
  - path: source/gt/tests/setup_test.go
    blob: b0c66e685656
  - path: source/gt/tests/cli_fleet_test.go
    blob: aa04b722ff93
confidence: verified
---

`inv.Warning` (`go.vipengele.org/cli/spec`) writes nothing under `--quiet`. A loop that warns
per failed item and then returns nil therefore exits 0 with no output on a partial failure.
(The library source was not read for this note; the behaviour is taken from the in-repo
comments at `internal/worktree/worktree.go:320-321`, `:403-404` and
`internal/cli/repo_fleet.go:217-218`, and from the test below that needs a bypass to be seen
under quiet.)

Every per-item failure path today counts its failures, keeps processing the remaining items,
and returns an error at the end (paths under `source/gt/`):

- `worktree.Nuke` — `internal/worktree/worktree.go:280-331`
- `worktree.PruneBranches` — `internal/worktree/worktree.go:361-408`
- `repo fleet` sweep — `internal/cli/repo_fleet.go:99-132`
- `repo fleet merge-pending` — `internal/cli/repo_fleet.go:168-220`

`TestWorktreeNukeReturnsErrorOnPartialFailure` (`tests/worktree_test.go:486`) and
`TestPruneBranchesReturnsErrorOnPartialFailure` (`tests/worktree_test.go:514`) pin the first
two, under a quiet invocation, including that the healthy items are still processed. The fleet
paths are pinned too, against fakes injected through `internal/cli.Deps` (`internal/cli/cli.go`):
`TestFleetMergePendingFailsWhenARepoCannotBeScanned` (`tests/cli_fleet_test.go:104`),
`TestFleetMergePendingMergesTheRestWhenOneMergeFails` (`:121`) and
`TestFleetCheckFailsWhenARepoCannotBeSwept` (`:155`). A new warn-and-continue loop needs the
same counter + error.

The converse case: a warning that must be seen even under `--quiet` cannot go through
`inv.Warning`. The untrusted-template notice in `confirmPlan`
(`internal/setup/runner.go:110-113`) is written straight to `inv.Env.Stderr` with the Warning
style for that reason — it is part of the gate described in
[[setup-untrusted-gate-is-plan-wide]], telling the user the commands they are about to confirm
are repository-authored. `TestExecuteUntrustedInteractiveWarnsEvenWhenQuiet`
(`tests/setup_test.go:877`) pins it; "tidying" it into `inv.Warning` hides it.

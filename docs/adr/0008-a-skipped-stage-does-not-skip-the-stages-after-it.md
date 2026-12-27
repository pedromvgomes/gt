# A skipped stage does not skip the stages after it

Each `run-<stage>` output of `ci-preflight` and `cd-preflight` decides its own
stage and no other. A stage preflight can gate starts its condition with
`!cancelled() && !failure() && !contains(needs.*.result, 'cancelled')`, so a
skipped dependency does not stop it, while a failed or cancelled one does. It also
requires `needs.preflight.result == 'success'`: a preflight that did not run has
decided nothing, and its empty outputs would otherwise run every stage.

GitHub Actions adds an implicit `success()` to a condition with no status-check
function, and a skipped job in `needs:` makes that false. Under it, skipping
`build` skips `test` and `end2end`, and because the gate counts a skipped stage as
a pass, a pull request merges with its tests never run.

CD follows the same rule as CI: skipping `publish` leaves `deploy` and `verify`
to their own outputs.

## Considered options

- **Letting a skip propagate through the implicit `success()`.** Rejected: a
  preflight that skips one stage silently skips others, and the gate passes.
- **Applying the rule to CI only.** Rejected: the same output would mean "skip
  this stage" in one pipeline and "skip this stage and everything after it" in
  the other, and a delivery meant to deploy without publishing would do nothing
  and report success.
- **`!cancelled() && !failure()` alone.** Rejected: `cancelled()` is about the
  whole run, so `deploy` could run after a `publish` job that was itself
  cancelled.

## Consequences

- This is a breaking change and needs a new major. A repository that sets
  `run-publish=false` to hold back a whole delivery must also set
  `run-deploy=false` and `run-verify=false`; without them it deploys something
  that was never published. In CI, `run-build=false` likewise leaves `test` and
  `end2end` running.
- `gt repo sync` re-renders the orchestrators and never touches
  `ci-preflight.yml` or `cd-preflight.yml`, which belong to the repository, so
  their owner has to make that edit before syncing.
- A stage can run without the artefacts of a skipped predecessor, and has to
  cope with their absence or be skipped by its own output.

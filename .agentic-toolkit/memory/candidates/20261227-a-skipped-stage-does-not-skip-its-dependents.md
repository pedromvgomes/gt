---
about: "Stages preflight gates run after a skipped dependency, so the note's claim that a skip propagates is false"
saw:
  - source/gt/internal/repogov/pipeline.go
  - source/gt/internal/repogov/templates/workflows/ci-orchestration.yml.tmpl
  - source/gt/internal/repogov/templates/workflows/cd-orchestration.yml.tmpl
  - source/gt/tests/repogov_pipeline_test.go
targets: skipped-stage-skips-its-dependents
verdict: now-false
---

The note says `buildStages` never adds a status-check function, so skipping `build` skips `test`.
It does add one. Every stage preflight gates starts its `if:` with `afterSkipGuard`
(`source/gt/internal/repogov/pipeline.go`):
`!cancelled() && !failure() && !contains(needs.*.result, 'cancelled') && needs.preflight.result == 'success'`. A skipped dependency does
not stop the stage; a failed or cancelled one does. `run-publish=false` alone therefore still runs
`deploy` and `verify`, and stopping those takes `run-deploy=false` and `run-verify=false`.
`docs/pipeline-design.md`, "The preflight contract", says so.

What constrains a change here:

- `cancelled()` is about the workflow run, so a single cancelled job is read from `needs.*.result`.
  That sees direct dependencies only, and a stage after a cancelled one is itself skipped, so each
  stage has to name every earlier stage in `needs:`.
  `TestStagesNeedEveryStageThatCanStopThem` pins those lists, and
  `TestSkippedStageDoesNotSkipTheStagesAfterIt` pins the conditions
  (`source/gt/tests/repogov_pipeline_test.go`).
- The guard is added only when preflight is enabled, since only then can a `run-<stage>` output skip
  a stage. Without preflight a CI stage's condition is the attestation guard alone, and a CD stage
  has no `if:` at all, so the implicit `success()` applies.
- `ci-gate` and `cd-gate` fail when preflight itself did not succeed (`nothingRan`), and `ci-gate`
  attests no tree with a stage that was skipped without preflight asking for it (`everySkipDecided`),
  nor any tree of a draft.
- A YAML plain scalar cannot start with `!`, so both orchestrator templates quote the `if:` value.

Still true in the note: GitHub's implicit `success()`, `lydite` rendering `if: "!cancelled()"` with
no attestation guard, and `independent_stages` dropping sibling `needs:`.

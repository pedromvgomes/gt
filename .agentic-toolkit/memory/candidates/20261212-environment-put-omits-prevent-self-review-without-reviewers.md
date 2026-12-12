---
about: "the environment PUT carries prevent_self_review only together with reviewers, because GitHub answers 422 to the key, even false, on an environment with none"
saw:
  - source/gt/internal/repogov/environment.go
  - source/gt/tests/repogov_environment_test.go
---

`applyAutoMergeEnvironment` in `internal/repogov/environment.go` builds the environment `PUT` from
what the live environment already holds, so a reviewer or wait timer a human added survives it.
`prevent_self_review` is part of that carried state, but it is added to the payload only inside the
`len(env.reviewers) > 0` branch: GitHub rejects the key with HTTP 422 ("Required reviewers must
have at least one reviewer to set prevent_self_review") on an environment with no required
reviewers, and that holds for `false` as well as `true`.

A freshly created environment has no reviewers, so sending the key unconditionally fails the very
first `gt repo settings apply` that creates it.
`TestEnvironmentApplyOmitsReviewersWhenThereAreNone` pins it: the body of a `PUT` for an
environment without reviewers carries neither `reviewers` nor `prevent_self_review`.

---
name: environment-put-omits-prevent-self-review-without-reviewers
kind: gotcha
description: The environment PUT carries prevent_self_review only together with reviewers, because GitHub answers 422 to the key, even false, on an environment with none.
anchors:
  - path: source/gt/internal/repogov/environment.go
    blob: 1a6df296ed6a
  - path: source/gt/tests/repogov_environment_test.go
    blob: 0ae297db10e9
confidence: suspect
---

`applyAutoMergeEnvironment` (`source/gt/internal/repogov/environment.go`) builds the environment
`PUT` from what the live environment already holds, so a reviewer or wait timer a human added
survives it. `prevent_self_review` is part of that carried state, but it is added to the payload
only inside the `len(env.reviewers) > 0` branch (`environment.go:629-633`, with the comment at
`:628`): GitHub answers HTTP 422 to the key, `false` included, on an environment with no required
reviewers. A freshly created environment has none, so sending it unconditionally would fail the
very first `gt repo settings apply` that creates it.

`TestEnvironmentApplyOmitsReviewersWhenThereAreNone`
(`source/gt/tests/repogov_environment_test.go:763`) pins that a PUT for an environment without
reviewers carries neither `reviewers` nor `prevent_self_review`. The GitHub 422 behaviour itself
is taken from the in-code comment and was not reproduced, hence `suspect`.

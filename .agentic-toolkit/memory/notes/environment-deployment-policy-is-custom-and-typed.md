---
name: environment-deployment-policy-is-custom-and-typed
kind: gotcha
description: The gt-bot environment is restricted with a custom branch policy matched on type and name, because tag policies share the branch namespace and 'protected branches only' keys on classic protection.
anchors:
  - path: source/gt/internal/repogov/environment.go
    blob: 1a6df296ed6a
  - path: source/gt/internal/repogov/settings.go
    blob: 447e0d2e3142
confidence: verified
---

`applyAutoMergeEnvironment` (`source/gt/internal/repogov/environment.go:605`) restricts the
environment that holds the App private key to the default branch. Two details are easy to get wrong:

- **Custom policy, not "protected branches only".** The latter is defined by classic branch
  protection rules, which gt never writes (it applies a ruleset, `RulesetName` in `settings.go`),
  so it could match nothing. `restricted` is true only for `Custom && !Protected`
  (`environment.go:217-218`); the PUT sends `protected_branches: false`,
  `custom_branch_policies: true` (`:622-625`).
- **Match policies on type and name, delete by id.** `deployment-branch-policies` lists tag policies
  in the same namespace as branch policies. A tag policy named after the default branch admits a tag
  anyone with push access can create, so `deploymentPolicy.admitsBranch` requires
  `type == "branch"` (`environment.go:57-59`), and every other policy is deleted by its own id,
  never through a map keyed by name.

The environment is skipped on a plan without rulesets: such a plan has no environments with branch
policies either, so `SettingsApply` and `SettingsDiff` leave it out there. gt never writes the
private key; `settings diff` reports it missing instead. See also
[[environment-put-omits-prevent-self-review-without-reviewers]].

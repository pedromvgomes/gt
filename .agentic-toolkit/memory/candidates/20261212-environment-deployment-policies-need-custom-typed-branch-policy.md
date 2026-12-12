---
about: "the dependabot-merge environment is restricted with a custom branch policy matched on type and name, because tag policies share the branch namespace and 'protected branches only' keys on classic protection"
saw:
  - source/gt/internal/repogov/environment.go
  - source/gt/internal/repogov/settings.go
---

`applyAutoMergeEnvironment` in `internal/repogov/environment.go` restricts the environment that
holds the App private key to the default branch, and two details are easy to get wrong:

- **Custom policy, not "protected branches only".** The latter is defined by classic branch
  protection rules, which gt never writes (it applies a ruleset, `RulesetName` in `settings.go`),
  so it could match nothing. `liveEnvironment.restricted` is true only for
  `custom_branch_policies && !protected_branches`.
- **Match policies on type and name, delete by id.** `deployment-branch-policies` lists tag
  policies in the same namespace as branch policies. A tag policy named after the default branch
  admits a tag anyone with push access can create, so `deploymentPolicy.admitsBranch` requires
  `type == "branch"`, and every other policy is deleted by its own id, never through a map keyed
  by name.

The environment is skipped on a plan without rulesets: such a plan has no environments with
branch policies either, so `SettingsApply` and `SettingsDiff` leave it out there. The private key
is never written by gt; `settings diff` reports it missing instead.

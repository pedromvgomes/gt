---
name: dependabot-rebase-needs-a-human-commenter
kind: gotcha
description: Dependabot honours `@dependabot rebase` only from a user with push access; no token the auto-merge job holds, App token included, qualifies.
anchors:
  - path: source/gt/internal/repogov/templates/workflows/dependabot-auto-merge.yml.tmpl
    blob: 0f886e0bbae5
  - path: source/gt/internal/repogov/fleet.go
    blob: 7b6127055c49
confidence: suspect
---

Dependabot answers `@dependabot rebase` from `github-actions[bot]` and from the App bot
(`gt-repo-bot[bot]`) alike with "Sorry, only users with push access can use that command."
`GET repos/{o}/{r}/collaborators/{app}[bot]/permission` returns `permission: none` for an App bot
even when its installation holds `contents: write`: Apps have installation permissions, not a
repository role, so granting the App more permissions cannot change the outcome. (This is GitHub
behaviour the explorer observed; the template comment at
`dependabot-auto-merge.yml.tmpl:478` records it, but it was not re-run here.)

The auto-merge job therefore brings a `BEHIND` PR up to date with
`gh api -X PUT repos/{o}/{r}/pulls/{n}/update-branch` bound by `expected_head_sha`
(`dependabot-auto-merge.yml.tmpl:739-740`), made with the App token because a push made with
`GITHUB_TOKEN` starts no workflow runs. Only `gt repo fleet merge-pending --merge` still comments
`@dependabot rebase` (`RebaseComment`, `source/gt/internal/repogov/fleet.go:239`), because it runs
as a human user. See [[referral-bypass-merge-is-an-allow-list-in-the-job]].

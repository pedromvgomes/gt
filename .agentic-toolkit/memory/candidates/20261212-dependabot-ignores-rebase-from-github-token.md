---
about: "Dependabot refuses `@dependabot rebase` from a comment authored by GITHUB_TOKEN, so the auto-merge job must post it as the GitHub App"
saw:
  - .github/workflows/reusable-dependabot-auto-merge.yml
  - source/gt/internal/repospec/spec.go
---

A comment posted with `GITHUB_TOKEN` is authored by `github-actions[bot]`, and Dependabot
answers it with "Sorry, only users with push access can use that command." and does nothing.
The auto-merge job's `BEHIND` branch in `.github/workflows/reusable-dependabot-auto-merge.yml`
therefore posts `@dependabot rebase` with `GH_TOKEN="$APP_TOKEN"`, the minted App token, and
skips the comment with an explanation when no App is configured. Posting it anyway only adds a
refused request to the pull request on every run.

The App path exists only behind `dependabot_auto_merge.github_app` (`DependabotAutoMerge.GitHubApp`
in `internal/repospec/spec.go`), which is off by default, so a repository that never opts in has
Dependabot pull requests that fall behind strict required checks and are never rebased.

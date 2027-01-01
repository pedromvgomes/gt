# Changelog

## v6.0.0 - 2027-01-01

### Breaking changes

- **repogov:** fail the gate when preflight itself was skipped (#308) (bd8e574)
- **setup:** match profiles and templates when the origin uses an SSH alias (#307) (83b5a62)
- **repogov:** let each preflight output skip only its own stage (#299) (a76cc0a)

### Features

- **repo:** render and detect dependabot entries for gradle projects (#322) (8e12df5)

### Fixes

- **worktree:** do not lose work silently when a worktree is removed (#311) (9c9fb77)
- **repogov:** keep Dependabot off every workflow gt manages (#306) (e5d1c07)
- **worktree:** check out the current commit of a branch that is on origin (#304) (199bd27)
- **ci:** install the gt major that rendered the repository (#300) (e3b4a79)

### Other changes

- **deps:** bump go.vipengele.org/update from 0.2.1 to 0.2.4 in /source/gt (#313) (f667e4f)
- **deps:** bump go.vipengele.org/cli/core from 0.4.0 to 0.7.0 in /source/gt (#318) (10da199)

## v5.2.1 - 2026-12-25

### Fixes

- **git:** require the .git pointer file to accept a gt-managed root (#294) (db0991d)

## v5.2.0 - 2026-12-22

### Features

- **set-auth:** export the git identity of the bound gh user (#154) (d04566b)

### Other changes

- **deps:** bump golang.org/x/mod from 0.43.0 to 0.44.0 in /source/gt (#151) (3c79131)

## v5.1.0 - 2026-12-16

### Features

- **dependabot:** re-enter the auto-merge job when Dependabot CI completes (#149) (185208a)

### Fixes

- **dependabot:** merge a pull request whose lydite referral is pending (#148) (13cb5de)

## v5.0.0 - 2026-12-15

### Breaking changes

- **repospec:** rename the merge environment to gt-bot and move the App to gt_bot_app (#145) (3c1246f)

## v4.0.1 - 2026-12-13

### Fixes

- **dependabot:** update behind PRs through the API instead of commenting a rebase (#142) (c9b075d)

## v4.0.0 - 2026-12-13

### Breaking changes

- **dependabot:** render the auto-merge job into each repository (#134) (2db51a5)

## v3.2.0 - 2026-12-13

### Fixes

- **dependabot:** create the auto-merge environment and enable the GitHub App for gt (#122) (82928d3)

## v3.1.4 - 2026-12-12

### Fixes

- **dependabot:** keep app credentials in a branch-restricted environment (#120) (615505a)

## v3.1.3 - 2026-12-11

### Other changes

- **release:** release gt with toleo (#117) (f2ab10c)
- **deps:** bump go.vipengele.org/cli/core from 0.3.0 to 0.4.0 in /source/gt (#114) (c6c65db)
- **layout:** move the Go module under source/gt and drop the notes-file release flow (#113) (70f7e39)

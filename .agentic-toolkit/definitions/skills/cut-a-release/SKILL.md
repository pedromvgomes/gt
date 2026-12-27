---
name: cut-a-release
description: >
  Cut a new release of gt. Trigger when the user asks to release, ship a
  version, cut or tag a release, or bump the version. toleo releases gt: a
  release is the merge of a release pull request; nobody pushes a tag.
---

# cut-a-release

toleo releases gt. `toleo release` opens a release pull request, and merging it
tags, builds, signs and publishes. **Never run `git tag` or push a tag.** The
flow is described in `.agentic-toolkit/definitions/references/release.md`.

## Steps

1. **Work in a worktree** (`gt wt add chore/release-vX.Y.Z` or the scratch
   worktree) and run `git fetch origin --tags --force`. Read `origin/main`, not
   `main`, and make the worktree current with `origin/main`: toleo refuses a
   stale base.
2. **Look at the plan.** `toleo status` shows the current version, the suggested
   next one and the bump level. A `type!:` subject or `BREAKING CHANGE` footer
   means a major bump; a `feat` a minor; only fixes a patch. If the user named a
   version that disagrees, say so before overriding (`toleo release --bump
   source/gt=vX.Y.Z`).
   Before a major, release whatever repositories pinned to the current major
   still need: nothing on `main` reaches their tag afterwards.
3. **Open the release pull request** with `toleo release`. It force-pushes
   `toleo/release` and opens the PR with `source/gt/CHANGELOG.md` and
   `.toleo/release.yaml`. Its `release-pr` and validate jobs must pass; a
   pull request that is not up to date with `main` fails toleo's tree-drift
   check, so update it rather than retrying.
4. **Merge it** (squash) only when the user says to. The merge starts
   `.github/workflows/toleo.yml`.
5. **After the merge**, watch the run (`gh run list --workflow toleo.yml`). It
   ends with the published Release and the moved major tag. A run that stops
   partway is repeated with `gh workflow run toleo.yml --ref main`, never
   fixed by retagging.

## Check afterwards

- `git fetch origin --tags --force`, then the new `vX.Y.Z` tag exists and the
  major tag (`v3`) points at the same commit.
- The Release has four `gt_<os>_<arch>.tar.gz` archives, `checksums.txt` and
  `checksums.txt.minisig`.
- The major tag move is load-bearing: governed repositories pin the reusable
  workflows to it, and if it does not move they freeze on the old logic with no
  drift signal.

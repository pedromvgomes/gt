---
about: "gt wt add --from is an error when the branch exists, so the note's claim that it is silently ignored is false"
saw:
  - source/gt/internal/worktree/worktree.go
  - source/gt/internal/clone/clone.go
  - source/gt/tests/worktree_origin_test.go
targets: wt-add-from-ignored-when-branch-exists
verdict: now-false
---

`createWorktree` (`source/gt/internal/worktree/worktree.go`) returns an error when `--from` is given
and the branch exists, locally or on origin. It creates no worktree.

What still holds: `gt wt rm` leaves the local branch behind unless `--branch` is given.

Two facts behind the design:

- `git clone --bare` copies every origin branch into `refs/heads/*`, and a fetch with gt's refspec
  moves only `refs/remotes/origin/*`. A copy would hide the current branch, so `gt clone` passes
  `--single-branch`, which copies the default branch alone. Tags on other branches still arrive.
- Clones without that step still hold the copies, so `gt wt add` fast-forwards a local branch that is
  strictly behind origin (`syncWithOrigin`) and only warns when the two have diverged.

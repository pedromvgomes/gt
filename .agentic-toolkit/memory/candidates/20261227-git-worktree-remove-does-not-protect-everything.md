---
about: "git worktree remove without --force still loses hidden untracked files, detached commits and nested worktrees"
saw:
  - source/gt/internal/worktree/inspect.go
  - source/gt/internal/clone/clone.go
  - source/gt/tests/worktree_loss_test.go
---

`git worktree remove` without `--force` (git 2.43.0) refuses for uncommitted changes, a lock and any
initialised submodule. It says nothing about:

- untracked files when `status.showUntrackedFiles` is `no`, because its check follows that setting;
- commits only a detached `HEAD` reaches, whose reflog goes with the worktree;
- another linked worktree below an ignored directory, not even when that one is locked;
- changes a paused `git rebase --autostash` holds in the worktree's git directory.

The repository of a submodule is `.bare/worktrees/<name>/modules/<submodule>`. It is deleted with the
worktree, unpushed commits included. `git submodule deinit` and `git rm` leave it there. A submodule
that was cloned by hand before `git submodule add` has its repository in the checkout instead.

Dead end: telling whether a submodule has unpushed commits. `git -C <submodule path>` can run a
command that the checked-out branch chose, because git accepts a directory of tracked files as a bare
repository and reads its config. Tags and commits fetched by hash are on no remote branch, so pushed
commits look unpushed without asking the remote. `gt` always asks about a submodule instead.

One `--force` is enough for a submodule. A second one only overrides `git worktree lock`.

`symbolic-ref --short HEAD` answers `heads/<branch>` when a tag has the same name.

`.bare/HEAD` is detached (`clone.Run`), so it does not name the default branch.

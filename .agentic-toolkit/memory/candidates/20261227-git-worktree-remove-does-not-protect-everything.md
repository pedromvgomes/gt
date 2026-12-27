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
- another linked worktree below an ignored directory, not even when that one is locked.

The repository of a submodule is `.bare/worktrees/<name>/modules/<submodule>`. It is deleted with the
worktree, unpushed commits included, and `git submodule deinit` leaves it there.

One `--force` is enough for a submodule. A second one only overrides `git worktree lock`.

A clone of a submodule holds tags that are on no branch, so "on no remote branch" alone reports
pushed commits as unpushed. Only `git ls-remote --tags` tells such a tag from a local one.

`symbolic-ref --short HEAD` answers `heads/<branch>` when a tag has the same name.

`.bare/HEAD` is detached (`clone.Run`), so it does not name the default branch.

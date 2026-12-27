---
about: "git worktree remove without --force still loses hidden untracked files, detached commits and nested worktrees"
saw:
  - source/gt/internal/worktree/inspect.go
  - source/gt/internal/clone/clone.go
  - source/gt/tests/worktree_loss_test.go
targets: null
verdict: new
---

`git worktree remove` without `--force` (git 2.43.0) refuses for uncommitted changes, a lock and any
initialised submodule. It says nothing about:

- untracked files when `status.showUntrackedFiles` is `no`, because its check follows that setting;
- commits only a detached `HEAD` reaches, whose reflog goes with the worktree;
- another linked worktree below an ignored directory.

The repository of a submodule is `.bare/worktrees/<name>/modules/<submodule>`. It is deleted with the
worktree, unpushed commits included, and `git submodule deinit` leaves it there.

One `--force` is enough for a submodule. A second one only overrides `git worktree lock`.

`.bare/HEAD` is detached (`clone.Run`), so it does not name the default branch.

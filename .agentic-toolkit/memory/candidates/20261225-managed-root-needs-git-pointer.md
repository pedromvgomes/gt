---
about: "Why a gt-managed root needs the .git pointer file, and why the pointer is compared as text"
saw:
  - source/gt/internal/git/git.go
  - source/gt/internal/config/config.go
  - source/gt/internal/setup/setup.go
  - source/gt/tests/managed_root_test.go
---

`.bare` alone does not identify a managed root, because a repository can track a directory of that
name. gt passes the root's `.bare` as `--git-dir`, so its `config` (`core.sshCommand` included)
takes effect, and loads the `.gt.yaml` beside it as a trusted overlay whose templates skip the
untrusted gate. Git refuses to track a path named `.git` at any depth
(`TestGitRefusesToTrackAGitPointer`), so `isManagedRoot` in `source/gt/internal/git/git.go` also
requires the `.git` file that `gt clone` writes.

The pointer's target is compared as cleaned text, in two forms. A relative target must be `.bare`
itself, never joined to `<dir>`: `<dir>` may be a symlinked path, so cancelling `..` as text
disagrees with the filesystem, and the pointer git writes for a declared submodule can then read as
`<dir>/.bare` (`TestSubmodulePointerThroughASymlinkIsNotAManagedRoot`). An absolute target must equal
`<dir>/.bare`. Neither is resolved on disk: resolving symlinks or using `os.SameFile` accepts a
repository that tracks `.bare` as a symlink to `../.bare/worktrees/main`, which is where its own
worktree's `.git` file points (`TestWorktreeTrackingBareAsASymlinkIsNotAManagedRoot`).

`config.OverlayPath`, `setup.DetectFromCWD` and `git.FindRepoRoot` all go through
`git.FindManagedRoot`. A separate `.bare` lookup in any of them would bypass the check.

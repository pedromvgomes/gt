# gt

A CLI that gives every repository the same bare-repo and worktree layout, and keeps a fleet of repositories structurally consistent.

## Language

**Bare root**:
The directory holding `.bare/` and the worktrees. It is never a place where agent configuration is rendered.
_Avoid_: repo root, hub

**Worktree**:
A checked-out directory below the **Bare root**, typed by its branch prefix (`feature/`, `fix/`, `chore/`) or the default-branch checkout. Agent configuration is rendered inside each one.
_Avoid_: checkout, workspace

**Scratch worktree**:
The one persistent **Worktree** at `<bare root>/scratch`, detached at the default branch, for work that belongs on no feature branch. Created with the clone, never removed by bulk cleanup.
_Avoid_: sandbox, playground

## Example dialogue

> **Dev:** I want to explore the codebase before I know the branch name. Where do I start the agent?
> **Domain expert:** In the **Scratch worktree**. It is detached, so nothing you do there can land on the default branch.
> **Dev:** And if I run the agent from the **Bare root**?
> **Domain expert:** It finds no agent configuration there on purpose; every **Worktree**, including the scratch one, carries its own.

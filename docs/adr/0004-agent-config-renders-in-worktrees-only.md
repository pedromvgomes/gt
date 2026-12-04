# Agent configuration is rendered in worktrees only, never at the bare root

`gt clone` runs a repository's setup steps inside worktrees: the default-branch
worktree and a persistent **scratch worktree**, both in the worktree phase. It
never runs them at the bare root, so `agtk sync` output (`CLAUDE.md`,
`AGENTS.md`, `.claude/`, `.agents/`, `.codex/`, `.mcp.json`) never lands next to
`.bare`.

Agents read instruction files from every ancestor directory, and every worktree
sits below the bare root, so a root render and a worktree render are both
loaded: the same instructions twice. The root render existed only so a session
could start without a worktree; the scratch worktree meets that need.

## Considered options

- **Suppress only the instruction files at the root.** Rejected: settings,
  hooks and MCP configuration rendered at the root are also loaded by sessions
  below it.
- **Leave the root render to each repository's `.gt.yaml`.** Rejected: the root
  sync is a branch each repository's template carries, so every governed
  repository would need its own edit before the duplication stopped. gt
  decides the phase a template runs in, which fixes them all by updating gt.
- **Use `main/` as the no-feature-branch workspace.** Rejected: a session there
  can commit to the default branch, and its render comes from a checkout that
  is usually behind. The scratch worktree is detached, so it cannot be
  committed to a branch by accident, and refreshing it is a fetch plus a
  detached switch.

## Consequences

- The scratch worktree lives at `<root>/scratch` and is the same worktree
  `gt scratch` manages. `gt wt nuke` and `gt wt prune-branches` never remove it.
- Existing bare roots keep the files an earlier `gt` rendered there. They are
  not removed automatically; the release notes say how to delete them.

# The auto-merge job is rendered into each repository

The Dependabot auto-merge job is written whole into each governed repository's
`.github/workflows/dependabot-auto-merge.yml`, with `environment:
dependabot-merge` on the job itself. gt has no reusable workflow for it.

A job called through `uses:` joins the environment its workflow names and reads
that environment's variables, but not its secrets: they resolve only when the
caller passes `secrets: inherit`. A caller job cannot join an environment. So
with the reusable design the App's private key, kept only in a
default-branch-restricted environment, was unreachable, and a repository that
had configured the App ran the job with no way to merge a workflow-touching
bump or to make `@dependabot rebase` effective.

Rendering the job inline puts the secret and the job in the same place. No
secret crosses a workflow boundary, and the environment's branch policy is what
keeps the key off any ref a contributor can push.

## Considered options

- **`secrets: inherit` from the caller.** Rejected: it forwards every
  repository secret to a workflow gt owns, and GitHub documents it only within
  one organisation or enterprise, which gt and its consumers are not.
- **Naming the App secrets in the caller's `secrets:`.** Rejected: forwarded
  secrets are repository-level, so any branch's workflow could read the key.
- **Passing the credentials as inputs.** Rejected: a caller job cannot join the
  environment that holds them, and an input is not masked as a secret is.
- **Keeping the reusable workflow until the next major.** Rejected: both
  paths would carry the merge script and its title pattern, and a repository
  that never re-synced would keep running without the App indefinitely.

## Consequences

- Deleting the reusable workflow is a breaking change, released as a new major.
  A repository whose caller pins the previous major keeps a working file until
  it re-syncs.
- The job body is frozen at the gt version that rendered it. A fix reaches a
  repository only through `gt repo sync`, which gt-sync cannot run for workflow
  files. The job installs the latest gt release, so the `gt repo config --json`
  keys it reads stay backward compatible.
- The actions the job uses are pinned in `templates/pins/action.yml`, tracked by
  Dependabot in gt's repository, and excluded from Dependabot in every governed
  repository so a bump is never landed in the managed file directly.

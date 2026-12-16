# The auto-merge job re-enters when Dependabot CI completes

The Dependabot auto-merge job runs on `workflow_run` of `gt CI` completing on a
`dependabot/**` branch, in addition to its schedule and `workflow_dispatch`. It
is rendered that way only where the job holds the GitHub App and `pipeline.ci`
is enabled: without the App no update starts CI, and without `gt CI` there is no
completion to react to.

Each run merges everything mergeable, then updates at most one pull request that
has fallen behind its base. That update starts `gt CI`, and its completion starts
the next run, so a backlog drains one pull request per CI cycle with nobody
dispatching. The schedule remains as the recovery for a chain that ended.

A run does not update a pull request while another is in flight, meaning it is
eligible, up to date with its base, has a head commit under an hour old and a
`ci-gate` that has not concluded. A second update would start a second set of CI
runs against a base the first is about to move. The guard runs after the merge
pass on a fresh listing, so a merge, which leaves the others behind, clears it.

## Considered options

- **Updating every behind pull request in one run.** Rejected: each merge to a
  strict base leaves every other pull request behind again, so each update's CI
  is wasted by the next merge and the cost grows quadratically with the backlog.
- **Sleeping in the job and dispatching a follow-up run.** Rejected: the job
  would hold a runner, and the environment's App key, for as long as CI takes,
  which has no fixed bound, and a job that times out ends the chain silently.
- **A cron every 20 minutes.** Rejected: it runs when nothing has changed, adds
  a run to every repository on every interval whether or not a backlog exists,
  and still lags a CI run that finishes just after a tick.
- **A trigger on pushes to the default branch.** Rejected: a push is not a CI
  completion, so a run would find the update's CI still running, and every merge
  the job itself makes would start another run.

## Consequences

- A guard exit ends the chain until something else starts a run: a later `gt CI`
  completion on a Dependabot branch, or the schedule. A gate that never appears,
  or a read that fails, therefore waits for the next scheduled run and is visible
  only as a `::warning::` on a green run.
- A `workflow_run` is accepted only from a run of this repository, because a
  fork pull request from a branch named `dependabot/x` passes the branch filter.
- GitHub documents a limit on how deeply `workflow_run` chains nest. Whether a
  push made with the App's token counts toward it is settled only by watching a
  backlog drain past that depth.
- `update-branch` answers 202 and applies asynchronously, so a run that listed
  before the update landed can find its expected head moved. That is a logged
  skip, not a failure.

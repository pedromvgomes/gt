---
name: setup-template-env-excludes-gt-cd-file
kind: gotcha
description: Setup template subprocesses must not inherit GT_CD_FILE, or a template that runs gt wt add moves the user's shell.
anchors:
  - path: source/gt/internal/setup/setup.go
    blob: 3832ce57cc54
  - path: source/gt/internal/shellinit/shellinit.go
    blob: b9e5b0f04647
confidence: verified
---

`Context.Env()` (`source/gt/internal/setup/setup.go:60-74`) copies the parent environment but drops
`shellinit.CDFileEnv` (`GT_CD_FILE`, `source/gt/internal/shellinit/shellinit.go:18`). The shell
function from `gt shell-init` exports that variable to the one gt command the user typed
(`shellinit.go:29`), and `shellinit.RecordCD` (`shellinit.go:77-90`) writes the new worktree's path
to it. A template that itself runs `gt wt add` with the variable inherited would overwrite the
outer command's hand-off file, so `gt clone`, `gt scratch` or `gt setup` would cd the user's shell
into the nested worktree. Related: [[setup-untrusted-gate-is-plan-wide]].

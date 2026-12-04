---
about: "setup template subprocesses must not inherit GT_CD_FILE, or a template that runs gt wt add moves the user's shell"
saw:
  - internal/setup/setup.go
  - internal/shellinit/shellinit.go
  - internal/worktree/worktree.go
---

`Context.Env()` in `internal/setup/setup.go` copies the parent environment but drops
`shellinit.CDFileEnv` (`GT_CD_FILE`). The shell function from `gt shell-init` exports that
variable to the one gt command the user typed, and `worktree.Add` writes the new worktree's path
to it through `shellinit.RecordCD`. A template that itself runs `gt wt add` with the variable
inherited would overwrite the outer command's hand-off file, so `gt clone`, `gt scratch` or
`gt setup` would cd the user's shell into the nested worktree.

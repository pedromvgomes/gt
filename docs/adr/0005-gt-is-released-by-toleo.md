# gt is released by toleo

gt is released by toleo, the release tool the other repositories use, instead of
a gt-specific workflow that released whenever a notes file merged to `main`.
`.toleo.yaml` declares one `language: go` module at `source/gt`, with bare
`vX.Y.Z` tags, `float_major: true` and `distribution: assets`.

The Go module sits under `source/gt` so no Go file is at the repository root,
the layout the other Go repositories share. Its path is
`github.com/pedromvgomes/gt/v3`: toleo counts only the majors a module path
admits, so with the unsuffixed path it read gt's current version as the last
`v1` tag. The suffix is text in `go.mod` and the imports, not a directory, and
gt stays one copy of the code on `main`. Nothing fetches gt through the Go
module proxy, so `go install` is not a supported way to get it.

## Considered options

- **`language: generic`.** Rejected: it reads `v3.1.2` correctly, but gt is a Go
  module and gives up toleo's Go checks and its `go.mod` handling for the
  appearance of a convention nobody consumes.
- **Keep the unsuffixed path and change toleo to count every major.** Rejected:
  it makes toleo accept a module path that Go's own rules reject at v3, to
  save a one-time rewrite.
- **Keep GoReleaser and the notes-file workflow.** Rejected: gt would keep a
  second release mechanism that no other repository uses.

# Releasing

## Release artifacts

GoReleaser (`source/gt/.goreleaser.yaml`) builds darwin/linux × amd64/arm64,
produces four `tar.gz` archives plus `checksums.txt` and its signature
`checksums.txt.minisig`, and stamps `main.version`, `main.commit` and
`main.date` via `-ldflags`. **Keep those variable names and their package
stable** — `repogov`'s `MajorTag` and `.gt-repo.yaml`'s recorded version read the
stamp as `3.0.0`, without the `v`. `internal/app` adds the `v` only where it
hands the version to the vipengele libraries, because `IsRelease` requires it.
The reusable workflows and `ensure-gt.sh` only run `gt version` to show what was
installed; none of them parses its output.

Go's toolchain comes from `source/gt/go.mod` via `go-version-file`, never a
literal `go-version`. A pinned `"1.26"` resolved to 1.26.0 and stayed there,
silently keeping a toolchain with open stdlib advisories.

The module path is `github.com/pedromvgomes/gt/v3`, the form Go's module rules
give a v3 module. gt is distributed only as release assets, so nothing fetches
it through the Go module proxy.

## The major tag move

Governed repositories pin gt's reusable workflows to a **moving major tag**
(`v0`, `v1`, …) rather than a SHA, so gate and sync logic reaches them without
editing any file — which matters because `GITHUB_TOKEN` cannot write
`.github/workflows/**`.

Moving the major tag on every release is therefore load-bearing. **If it is
ever skipped, every governed repository silently freezes on the old logic with
no drift signal**: their caller files are still byte-identical, so `gt repo
check` reports compliant. That is why the move is verified rather than
assumed. Do not weaken it.

The same property is why `v1` is the ref most likely to be stale in a local
checkout: a plain `git fetch` will not update a tag that has *moved*, only add
new ones. Use `git fetch origin --tags --force`.

## Installing

`install.sh` is the primary installer, served from `main` and piped to `sh`. It
is rendered by `go.vipengele.org/update/installscript` from the `update.Config`
`internal/selfupdate.Base` returns, so the installer and `gt update` trust the
same minisign key and name the same assets. It verifies `checksums.txt` against
`checksums.txt.minisig` when minisign is on `PATH`; without it, the script
refuses unless `GT_ALLOW_UNSIGNED=1` or a terminal answers yes.

`tests/installscript_test.go` fails when the committed file differs from the
rendering. Regenerate it, after a change to the config or a bump of
`go.vipengele.org/update`, with
`go test ./tests -run TestInstallScript -update-install-script`. Never edit
`install.sh` by hand.

That verification is not enough for CI, and the reusable workflows deliberately
do **not** use it: the script doing the verifying would itself have been
fetched unpinned from `main` and piped into a shell, in every governed
repository, holding a token with write access. They use `gh release download`
plus an explicit `sha256sum -c` instead. semgrep's `gha-curl-pipe-shell` rule
was right; keep it that way.

## Signing

GoReleaser signs `checksums.txt` with minisign, producing
`checksums.txt.minisig`; the `signs:` block reads the key from
`MINISIGN_KEY_FILE`. The key is the `MINISIGN_KEY` secret (an unencrypted key,
from `minisign -G -W`) of the `release` GitHub environment, whose deployment
rule allows only the `main` branch, so a workflow run on any other ref cannot
read it.

The public key is embedded in the binary and is the only thing `gt update`
trusts. Rotating the key means a new `MINISIGN_KEY` secret and a new
`minisign.pub` in the same release; binaries already installed cannot verify a
release signed with a key they do not embed.

The installers and the reusable workflows verify `checksums.txt` by SHA-256
only; the minisign signature is checked by `gt update`.

## Self-update

`internal/selfupdate` builds the `go.vipengele.org/update` `Config`: `Base`
sets gt's identity, the `v`-normalised version, the embedded minisign key,
the XDG paths layout and the asset names GoReleaser produces
(`gt_<os>_<arch>.tar.gz`); `ForRun` applies the user's `auto_update` settings
for one run. `internal/app` wires the `gt update` command and the background
check around it. The check is unauthenticated (`Token` returns "") so a
per-repository `GH_TOKEN` never reaches it.

State is under the state directory (`~/.local/state/gt`, or `$GT_HOME/state`).
A check cancelled by the command finishing is not recorded, so the next run
checks again; a failed live check is recorded and throttles until
`auto_update.check_interval`. `gt update` refuses a package-manager-managed
binary (Homebrew) and a `dev` build, and runs the downloaded binary before
installing it. `update --check` exits 10 when an update exists.

The identity, the paths layout and the version normalisation are defined in
`internal/selfupdate`, because `internal/app` imports it; `app.Identity`,
`app.PathsLayout` and `app.Version` re-export them, so the App and the updater
share one definition of each.

The configuration rejects a `check_interval` under one hour only when the check
is enabled. `ForRun` copies the interval only when the check is enabled and
keeps the updater's default otherwise, because the updater rejects an interval
under one hour even for a disabled check. `gt update` itself does not depend
on `auto_update`.

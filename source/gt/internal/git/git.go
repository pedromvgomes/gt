package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type Result struct {
	Stdout string
	Stderr string
	Exit   int
}

type Runner interface {
	Run(ctx context.Context, dir string, args ...string) (Result, error)
}

type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, dir string, args ...string) (Result, error) {
	slog.Debug("running git", "dir", dir, "args", args)
	// The binary is the literal "git" and args are passed as a slice, so no
	// shell parses them and nothing here can become a second command. The
	// arguments come from gt's own call sites; running git is the entire job.
	// #nosec G204 -- fixed binary, argv passed directly, no shell involved.
	cmd := exec.CommandContext(ctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	result := Result{Stdout: stdout.String(), Stderr: stderr.String(), Exit: 0}
	if err == nil {
		return result, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		result.Exit = exitErr.ExitCode()
		return result, fmt.Errorf("git %s failed with exit %d: %s", strings.Join(args, " "), result.Exit, strings.TrimSpace(result.Stderr))
	}
	return result, fmt.Errorf("run git %s: %w", strings.Join(args, " "), err)
}

// FindRepoRoot returns the gt-managed root at or above start, as an absolute
// path, or an error when there is none.
func FindRepoRoot(start string) (string, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", fmt.Errorf("resolve current directory: %w", err)
	}
	root, ok := FindManagedRoot(dir)
	if !ok {
		return "", errors.New("not inside a gt-managed repository (no .bare directory with a .git file pointing to it, all owned by the current user, found)")
	}
	return root, nil
}

// FindManagedRoot walks up from dir, an absolute path, to the nearest
// gt-managed root: a directory holding .bare and the .git pointer file that
// gt clone writes beside it.
//
// A .bare directory alone proves nothing, because a repository can track one.
// Its checkout would then supply the git config and the .gt.yaml overlay gt
// trusts, and so run commands as the user. Git refuses to track a path named
// .git, so the pointer is what a repository cannot supply.
//
// The directory, .bare and .git must all belong to the effective user. Another
// local user can create all three in a shared parent such as /tmp, and git
// skips its own ownership check when given an explicit --git-dir. The walk
// continues past a directory that fails this.
func FindManagedRoot(dir string) (string, bool) {
	for {
		if isManagedRoot(dir) {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

func isManagedRoot(dir string) bool {
	bare := filepath.Join(dir, ".bare")
	if !isDir(bare) {
		return false
	}
	pointer := filepath.Join(dir, ".git")
	if !ownedByUser(dir) || !ownedByUser(bare) || !ownedByUser(pointer) {
		return false
	}
	// In a plain clone .git is a directory, which fails to read as a file.
	// #nosec G304 -- fixed name in a directory at or above the working one.
	content, err := os.ReadFile(pointer)
	if err != nil {
		return false
	}
	target, ok := strings.CutPrefix(string(content), "gitdir:")
	if !ok {
		return false
	}
	target = filepath.Clean(strings.TrimSpace(target))
	// A relative pointer must name .bare itself: dir may be a symlinked path,
	// so its ".." entries cannot be cancelled against dir as text. Neither form
	// is resolved on disk: a repository can track .bare as a symlink to the git
	// directory its own worktree's pointer names.
	if !filepath.IsAbs(target) {
		return target == ".bare"
	}
	return target == bare
}

func ParseDefaultBranch(remoteShow string) string {
	for _, line := range strings.Split(remoteShow, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "HEAD branch:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "HEAD branch:"))
		}
	}
	return ""
}

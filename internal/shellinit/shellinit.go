// Package shellinit emits the shell function that lets a gt command change
// the calling shell's directory. A process cannot change its parent's working
// directory, so gt writes the target path to a file the function names in
// GT_CD_FILE, and the function cds into it once gt exits. gt edits no rc
// file: the user adds `eval "$(gt shell-init zsh)"` (bash likewise, fish
// `gt shell-init fish | source`) themselves.
package shellinit

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// CDFileEnv names the file a gt command writes the directory the calling
// shell should change into.
const CDFileEnv = "GT_CD_FILE"

// posixFunction serves bash and zsh. Every call gets a fresh temp file,
// exported to gt alone through the command's own environment, so concurrent
// shells never read each other's path. The function cds only when gt left a
// path in the file, returns gt's exit status unless the cd itself fails, and
// removes the file either way. When mktemp fails gt still runs, without the
// hand-off.
const posixFunction = `gt() {
  local gt_cd_file gt_status
  gt_cd_file="$(command mktemp -t gt-cd.XXXXXX)" || { command gt "$@"; return; }
  GT_CD_FILE="$gt_cd_file" command gt "$@"
  gt_status=$?
  if [ -s "$gt_cd_file" ]; then
    builtin cd -- "$(command cat -- "$gt_cd_file")" || gt_status=$?
  fi
  command rm -f -- "$gt_cd_file"
  return "$gt_status"
}
`

// fishFunction is posixFunction in fish syntax. `set -lx` scopes the export
// to the function body.
const fishFunction = `function gt
    set -l gt_cd_file (command mktemp -t gt-cd.XXXXXX)
    or begin
        command gt $argv
        return $status
    end
    set -lx GT_CD_FILE $gt_cd_file
    command gt $argv
    set -l gt_status $status
    if test -s $gt_cd_file
        cd (command cat -- $gt_cd_file)
        or set gt_status $status
    end
    command rm -f -- $gt_cd_file
    return $gt_status
end
`

// Shells lists the shells Script supports, in the order the help text names
// them.
func Shells() []string {
	return []string{"bash", "zsh", "fish"}
}

// Script returns the gt shell function for shell. An unsupported shell is an
// error naming the supported ones.
func Script(shell string) (string, error) {
	switch shell {
	case "bash", "zsh":
		return fmt.Sprintf("# gt shell integration for %s: eval \"$(gt shell-init %s)\"\n", shell, shell) + posixFunction, nil
	case "fish":
		return "# gt shell integration for fish: gt shell-init fish | source\n" + fishFunction, nil
	}
	return "", fmt.Errorf("unsupported shell %q: expected one of %s", shell, strings.Join(Shells(), ", "))
}

// RecordCD writes dir to the file named by GT_CD_FILE, so the shell function
// changes into it once gt exits. With GT_CD_FILE unset or empty gt was not
// started through the function, and RecordCD does nothing.
//
// The shell function always names a mktemp file, which is an absolute path.
// A relative one is refused rather than resolved against whatever directory
// gt happens to run in, where it would write into the user's tree.
func RecordCD(dir string) error {
	file := os.Getenv(CDFileEnv)
	if file == "" {
		return nil
	}
	if !filepath.IsAbs(file) {
		return fmt.Errorf("record directory for the shell function: %s %q is not an absolute path", CDFileEnv, file)
	}
	// Writing through a root confines the write to the file's own directory.
	root, err := os.OpenRoot(filepath.Dir(file))
	if err != nil {
		return fmt.Errorf("record directory for the shell function: %w", err)
	}
	defer func() { _ = root.Close() }()
	if err := root.WriteFile(filepath.Base(file), []byte(dir), 0o600); err != nil {
		return fmt.Errorf("record directory for the shell function: %w", err)
	}
	return nil
}

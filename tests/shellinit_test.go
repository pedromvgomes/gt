package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pedromvgomes/gt/internal/shellinit"
)

func TestShellInitScriptDefinesGtFunctionPerShell(t *testing.T) {
	posix := []string{
		"gt() {",
		`gt_cd_file="$(command mktemp -t gt-cd.XXXXXX)"`,
		`GT_CD_FILE="$gt_cd_file" command gt "$@"`,
		"gt_status=$?",
		`if [ -s "$gt_cd_file" ]; then`,
		`builtin cd -- "$(command cat -- "$gt_cd_file")"`,
		`command rm -f -- "$gt_cd_file"`,
		`return "$gt_status"`,
	}
	tests := map[string][]string{
		"bash": append([]string{`eval "$(gt shell-init bash)"`}, posix...),
		"zsh":  append([]string{`eval "$(gt shell-init zsh)"`}, posix...),
		"fish": {
			"gt shell-init fish | source",
			"function gt",
			"set -l gt_cd_file (command mktemp -t gt-cd.XXXXXX)",
			"set -lx GT_CD_FILE $gt_cd_file",
			"command gt $argv",
			"set -l gt_status $status",
			"if test -s $gt_cd_file",
			"cd (command cat -- $gt_cd_file)",
			"command rm -f -- $gt_cd_file",
			"return $gt_status",
		},
	}
	for shell, wants := range tests {
		t.Run(shell, func(t *testing.T) {
			got, err := shellinit.Script(shell)
			if err != nil {
				t.Fatalf("Script(%q) error = %v", shell, err)
			}
			for _, want := range wants {
				if !strings.Contains(got, want) {
					t.Fatalf("Script(%q) = %q, missing %q", shell, got, want)
				}
			}
		})
	}
}

func TestShellInitRejectsUnsupportedShell(t *testing.T) {
	for _, shell := range []string{"", "sh", "powershell", "Bash"} {
		t.Run(shell, func(t *testing.T) {
			got, err := shellinit.Script(shell)
			if err == nil {
				t.Fatalf("Script(%q) = %q, want an error", shell, got)
			}
			if got != "" {
				t.Fatalf("Script(%q) = %q alongside its error, want no script", shell, got)
			}
			if !strings.Contains(err.Error(), "bash, zsh, fish") {
				t.Fatalf("Script(%q) error = %v, want the supported shells named", shell, err)
			}
		})
	}
}

// stubGt is a `gt` executable for the shell function to run. It logs the
// GT_CD_FILE it was handed, then: "ok" writes STUB_TARGET to that file and
// exits 0, "silent" exits 0 without writing, anything else exits 3 without
// writing.
const stubGt = `#!/bin/sh
printf '%s' "$GT_CD_FILE" > "$STUB_LOG"
case "$1" in
  ok) printf '%s' "$STUB_TARGET" > "$GT_CD_FILE"; exit 0 ;;
  silent) exit 0 ;;
  *) exit 3 ;;
esac
`

type shellRun struct {
	status  string
	pwd     string
	envLeft string
	cdFile  string
}

// runShellFunction loads the emitted function into shell, starts in start,
// runs `gt arg` against stubGt and reports the exit status, the physical
// working directory afterwards, whether GT_CD_FILE leaked into the shell, and
// the file the stub was handed.
func runShellFunction(t *testing.T, shell, arg, start, target string) shellRun {
	t.Helper()
	path, err := exec.LookPath(shell)
	if err != nil {
		t.Skipf("%s is not on PATH", shell)
	}
	script, err := shellinit.Script(shell)
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gt"), []byte(stubGt), 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "cd-file")

	body := `eval "$GT_TEST_SCRIPT"
cd "$GT_TEST_START" || exit 99
gt "$GT_TEST_ARG"
echo "status=$?"
echo "pwd=$(pwd -P)"
echo "env=${GT_CD_FILE-unset}"
`
	args := []string{"--noprofile", "--norc", "-c", body}
	if shell == "zsh" {
		args = []string{"-f", "-c", body}
	}
	cmd := exec.Command(path, args...)
	cmd.Env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GT_TEST_SCRIPT="+script,
		"GT_TEST_START="+start,
		"GT_TEST_ARG="+arg,
		"STUB_TARGET="+target,
		"STUB_LOG="+log,
	)
	cmd.Env = withoutEnv(cmd.Env, shellinit.CDFileEnv)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", shell, err, out)
	}
	var run shellRun
	for _, line := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(line, "status="); ok {
			run.status = v
		} else if v, ok := strings.CutPrefix(line, "pwd="); ok {
			run.pwd = v
		} else if v, ok := strings.CutPrefix(line, "env="); ok {
			run.envLeft = v
		}
	}
	handed, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("stub gt was not run: %v\n%s", err, out)
	}
	run.cdFile = string(handed)
	return run
}

func withoutEnv(env []string, key string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, key+"=") {
			out = append(out, kv)
		}
	}
	return out
}

func physicalTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestShellInitFunctionCdsIntoPathGtRecords(t *testing.T) {
	for _, shell := range []string{"bash", "zsh"} {
		t.Run(shell, func(t *testing.T) {
			start, target := physicalTempDir(t), physicalTempDir(t)
			run := runShellFunction(t, shell, "ok", start, target)
			if run.status != "0" {
				t.Fatalf("status = %q, want 0", run.status)
			}
			if run.pwd != target {
				t.Fatalf("pwd = %q, want %q", run.pwd, target)
			}
			assertHandOffCleanedUp(t, run)
		})
	}
}

func TestShellInitFunctionStaysAndPassesExitCodeWhenGtFails(t *testing.T) {
	for _, shell := range []string{"bash", "zsh"} {
		t.Run(shell, func(t *testing.T) {
			start, target := physicalTempDir(t), physicalTempDir(t)
			run := runShellFunction(t, shell, "fail", start, target)
			if run.status != "3" {
				t.Fatalf("status = %q, want gt's exit code 3", run.status)
			}
			if run.pwd != start {
				t.Fatalf("pwd = %q, want the starting directory %q", run.pwd, start)
			}
			assertHandOffCleanedUp(t, run)
		})
	}
}

func TestShellInitFunctionStaysWhenGtRecordsNoPath(t *testing.T) {
	for _, shell := range []string{"bash", "zsh"} {
		t.Run(shell, func(t *testing.T) {
			start, target := physicalTempDir(t), physicalTempDir(t)
			run := runShellFunction(t, shell, "silent", start, target)
			if run.status != "0" {
				t.Fatalf("status = %q, want 0", run.status)
			}
			if run.pwd != start {
				t.Fatalf("pwd = %q, want the starting directory %q", run.pwd, start)
			}
			assertHandOffCleanedUp(t, run)
		})
	}
}

// assertHandOffCleanedUp checks gt was handed a file, the file is gone once
// the function returns, and GT_CD_FILE never reached the calling shell.
func assertHandOffCleanedUp(t *testing.T, run shellRun) {
	t.Helper()
	if run.cdFile == "" {
		t.Fatal("gt was run without GT_CD_FILE")
	}
	if _, err := os.Stat(run.cdFile); !os.IsNotExist(err) {
		t.Fatalf("hand-off file %s still exists (stat error %v)", run.cdFile, err)
	}
	if run.envLeft != "unset" {
		t.Fatalf("GT_CD_FILE in the calling shell = %q, want unset", run.envLeft)
	}
}

func TestRecordCDWritesPathToCDFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "cd")
	t.Setenv(shellinit.CDFileEnv, file)
	if err := shellinit.RecordCD("/some/worktree"); err != nil {
		t.Fatalf("RecordCD() error = %v", err)
	}
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "/some/worktree" {
		t.Fatalf("cd file = %q, want %q", got, "/some/worktree")
	}
}

func TestRecordCDRefusesARelativeCDFile(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv(shellinit.CDFileEnv, filepath.Join("sub", "..", "cd"))
	err := shellinit.RecordCD("/some/worktree")
	if err == nil || !strings.Contains(err.Error(), "not an absolute path") {
		t.Fatalf("RecordCD() error = %v, want a relative GT_CD_FILE refused", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "cd")); !os.IsNotExist(err) {
		t.Fatalf("RecordCD() wrote into the working directory (stat error %v)", err)
	}
}

func TestRecordCDDoesNothingWithoutCDFile(t *testing.T) {
	t.Setenv(shellinit.CDFileEnv, "")
	if err := shellinit.RecordCD("/some/worktree"); err != nil {
		t.Fatalf("RecordCD() error = %v, want nothing attempted", err)
	}
}

// TestInstallScriptPrintsShellInitHint runs install.sh's hint function, with
// the trailing `main "$@"` dropped so nothing is downloaded, and checks the
// line each shell's rc file needs is printed.
func TestInstallScriptPrintsShellInitHint(t *testing.T) {
	raw, err := os.ReadFile("../install.sh")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	if !strings.Contains(src, "\n  shell_init_hint\n") {
		t.Fatal("install.sh main does not call shell_init_hint")
	}
	body, ok := strings.CutSuffix(strings.TrimRight(src, "\n"), `main "$@"`)
	if !ok {
		t.Fatal(`install.sh does not end with main "$@"`)
	}
	out, err := exec.Command("sh", "-c", body+"\nshell_init_hint\n").CombinedOutput()
	if err != nil {
		t.Fatalf("shell_init_hint: %v\n%s", err, out)
	}
	for _, want := range []string{
		`eval "$(gt shell-init bash)"`,
		`eval "$(gt shell-init zsh)"`,
		"gt shell-init fish | source",
	} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("shell_init_hint output = %q, missing %q", out, want)
		}
	}
}

package tests

import (
	"flag"
	"os"
	"strings"
	"testing"

	"github.com/pedromvgomes/gt/v3/internal/selfupdate"
	"go.vipengele.org/update/installscript"
)

// install.sh stays at the repository root, three levels above this package.
const installScriptPath = "../../../install.sh"

// updateInstallScript rewrites the committed install.sh with the rendering, as
// `go test ./tests -run TestInstallScript -update-install-script`.
var updateInstallScript = flag.Bool("update-install-script", false, "rewrite install.sh with what installscript renders")

// renderedInstallScript is the script go.vipengele.org/update/installscript
// renders from the update.Config gt updates itself with, so the installer and
// "gt update" trust the same key and name the same assets.
func renderedInstallScript(t *testing.T) string {
	t.Helper()
	cfg := selfupdate.Base("dev")
	cfg.StateDir = t.TempDir()
	out, err := installscript.Render(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestInstallScriptIsWhatInstallscriptRenders(t *testing.T) {
	want := renderedInstallScript(t)
	if *updateInstallScript {
		if err := os.WriteFile(installScriptPath, []byte(want), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(installScriptPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Error("install.sh differs from what installscript renders for gt; regenerate it with " +
			"`go test ./tests -run TestInstallScript -update-install-script`")
	}
}

func TestInstallScriptIsExecutable(t *testing.T) {
	info, err := os.Stat(installScriptPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Errorf("install.sh has mode %v, not executable", info.Mode().Perm())
	}
}

func TestInstallScriptVerifiesWhatGtReleases(t *testing.T) {
	script, err := os.ReadFile(installScriptPath)
	if err != nil {
		t.Fatal(err)
	}
	key, err := os.ReadFile("../internal/selfupdate/minisign.pub")
	if err != nil {
		t.Fatal(err)
	}
	keyLine := strings.Fields(string(key))[len(strings.Fields(string(key)))-1]
	for name, want := range map[string]string{
		"the owner of the releases":            "owner='pedromvgomes'",
		"the repository of the releases":       "repo='gt'",
		"the key every release is signed with": keyLine,
		"the checksums file":                   "checksums='checksums.txt'",
		"the signature of the checksums file":  "checksums.minisig",
		"the explicit way to skip signatures":  "GT_ALLOW_UNSIGNED",
		"the version override":                 "GT_VERSION",
		"the install directory override":       "GT_INSTALL_DIR",
	} {
		if !strings.Contains(string(script), want) {
			t.Errorf("install.sh does not carry %s (%q)", name, want)
		}
	}
	if strings.Contains(string(script), "untrusted comment") {
		t.Error("install.sh embeds more than the key line of the public key")
	}
}

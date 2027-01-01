package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pedromvgomes/gt/v6/internal/repogov"
	"gopkg.in/yaml.v3"
)

// installingWorkflows are the reusable workflows that install a released gt
// into the caller's job.
var installingWorkflows = []string{
	"reusable-governance.yml",
	"reusable-conventional-commits.yml",
	"reusable-sync.yml",
}

// installStep returns the script of the "Install gt" step of one of gt's own
// reusable workflows.
func installStep(t *testing.T, workflow string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "..", "..", ".github", "workflows", workflow))
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				Name string `yaml:"name"`
				Run  string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(body, &wf); err != nil {
		t.Fatalf("%s: %v", workflow, err)
	}
	for _, job := range wf.Jobs {
		for _, st := range job.Steps {
			if st.Name == "Install gt" {
				return st.Run
			}
		}
	}
	t.Fatalf("%s has no \"Install gt\" step", workflow)
	return ""
}

// A caller pinned to one major must never run a later one: `gt repo check`
// renders the major it runs as, so a later gt reports every caller as drifted.
func TestReusableWorkflowsInstallTheMajorThatRenderedTheRepository(t *testing.T) {
	const releases = "v6.0.0\nv5.10.0\nv5.9.1\nv5.2.0-rc.1\nv50.0.0\nv4.0.1\n"

	cases := []struct {
		name, spec, want string
		fails            bool
	}{
		{name: "newest of the recorded major", spec: "gt_version: 5.2.1\n", want: "v5.10.0"},
		{name: "quoted, with a v and a comment", spec: "# x\ngt_version: \"v4.0.0\" # y\n", want: "v4.0.1"},
		{name: "a nested key is not the version", spec: "x:\n  gt_version: 4.0.0\ngt_version: 5.0.0\n", want: "v5.10.0"},
		{name: "bare major", spec: "gt_version: 5\n", want: "v5.10.0"},
		{name: "quoted bare major", spec: "gt_version: \"v5\"\n", want: "v5.10.0"},
		{name: "bare major and a pre-release", spec: "gt_version: 5-rc.1\n", want: "v5.10.0"},
		{name: "bare major and build metadata", spec: "gt_version: 5+build\n", want: "v5.10.0"},
		{name: "quoted key and a space before the colon", spec: "\"gt_version\" : 5.1.0\n", want: "v5.10.0"},
		{name: "a value that is no version", spec: "gt_version: 5abc\n", want: "latest"},
		{name: "CRLF", spec: "gt_version: 5.2.1\r\n", want: "v5.10.0"},
		{name: "the newest major", spec: "gt_version: 50.0.0\n", want: "v50.0.0"},
		{name: "no version recorded", spec: "lydite: {}\n", want: "latest"},
		{name: "written by a development build", spec: "gt_version: dev\n", want: "latest"},
		{name: "no spec", want: "latest"},
		{name: "major with no release", spec: "gt_version: 9.0.0\n", fails: true},
	}

	// The pattern is a second reader of gt_version, so every case has to agree
	// with the major gt itself takes from the same file.
	for _, tc := range cases {
		var spec struct {
			GTVersion string `yaml:"gt_version"`
		}
		if err := yaml.Unmarshal([]byte(tc.spec), &spec); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		major := repogov.MajorTag(spec.GTVersion)
		if released := major != "v0"; released != (tc.fails || tc.want != "latest") {
			t.Errorf("%s: gt reads %q as %s, but the case wants %q", tc.name, spec.GTVersion, major, tc.want)
		} else if released && !tc.fails && !strings.HasPrefix(tc.want, major+".") {
			t.Errorf("%s: gt reads major %s, but the case wants %s", tc.name, major, tc.want)
		}
	}

	for _, workflow := range installingWorkflows {
		// Everything before the download decides which release is installed.
		script, _, ok := strings.Cut(installStep(t, workflow), `tmp="$(mktemp -d)"`)
		if !ok {
			t.Fatalf("%s: the install step has no download to stop at", workflow)
		}
		script += `echo "tag=${tag:-latest}"`

		for _, tc := range cases {
			t.Run(workflow+"/"+tc.name, func(t *testing.T) {
				dir := t.TempDir()
				if tc.spec != "" {
					if err := os.WriteFile(filepath.Join(dir, ".gt-repo.yaml"), []byte(tc.spec), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				cmd := exec.Command("bash", "-c", "gh() { printf '%s' \"$RELEASES\"; }\n"+script)
				cmd.Dir = dir
				cmd.Env = append(os.Environ(), "RELEASES="+releases)
				out, err := cmd.CombinedOutput()
				if tc.fails {
					if err == nil {
						t.Fatalf("installed something for a major with no release:\n%s", out)
					}
					return
				}
				if err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
				// A repository held on an older major gets no security fixes, so
				// the run has to say so.
				behind := tc.want != "latest" && !strings.HasPrefix(tc.want, "v50.")
				if warned := strings.Contains(string(out), "::warning::"); warned != behind {
					t.Errorf("warned about a later major = %t, want %t:\n%s", warned, behind, out)
				}
				if !strings.HasSuffix(strings.TrimSpace(string(out)), "tag="+tc.want) {
					t.Errorf("want %s, got:\n%s", tc.want, out)
				}
			})
		}
	}
}

// Nothing renders these files from a shared template, so the copies stay equal
// only because this test compares them.
func TestReusableWorkflowsShareOneInstallStep(t *testing.T) {
	want := installStep(t, installingWorkflows[0])
	for _, workflow := range installingWorkflows[1:] {
		if installStep(t, workflow) != want {
			t.Errorf("the \"Install gt\" step of %s differs from the one in %s", workflow, installingWorkflows[0])
		}
	}
	if !strings.Contains(want, `gh release download ${tag:+"$tag"}`) {
		t.Error("the install step does not download the release it looked up")
	}
}

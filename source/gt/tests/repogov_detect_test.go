package tests

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/pedromvgomes/gt/v5/internal/repogov"
	"github.com/pedromvgomes/gt/v5/internal/repospec"
)

// writeFile creates a fixture file, making parent directories as needed.
func writeFile(t *testing.T, root, rel, body string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

// writeWorkflow drops a workflow file into a fixture repo.
func writeWorkflow(t *testing.T, root, name, body string) {
	t.Helper()
	writeFile(t, root, ".github/workflows/"+name, body)
}

// detected renders the result as a comparable set of "ecosystem@directory".
func detected(t *testing.T, root string) map[string]bool {
	t.Helper()
	entries, err := repogov.Detect(root)
	if err != nil {
		t.Fatalf("Detect() error = %v", err)
	}
	out := map[string]bool{}
	for _, e := range entries {
		out[e.Ecosystem+"@"+e.Directory] = true
	}
	return out
}

func assertDetected(t *testing.T, got map[string]bool, want, notWant []string) {
	t.Helper()
	for _, w := range want {
		if !got[w] {
			t.Errorf("missing %s; got %v", w, keys(got))
		}
	}
	for _, n := range notWant {
		if got[n] {
			t.Errorf("unexpectedly detected %s; got %v", n, keys(got))
		}
	}
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestDetectEcosystems(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.mod", "module demo\n")
	writeFile(t, root, "daemon/Cargo.toml", "[package]\nname = \"daemon\"\n")
	writeFile(t, root, "infra/main.tf", "resource \"null_resource\" \"a\" {}\n")
	writeFile(t, root, "api/Dockerfile", "FROM debian:bookworm\n")
	writeFile(t, root, "tools/pyproject.toml", "[project]\nname = \"tools\"\n")
	writeFile(t, root, ".github/workflows/ci.yml", "name: CI\non: pull_request\n")

	assertDetected(t, detected(t, root), []string{
		"gomod@/",
		"cargo@/daemon",
		"terraform@/infra",
		"docker@/api",
		"pip@/tools",
		"github-actions@/",
	}, nil)
}

// Dependency directories describe someone else's package, not this repo's.
func TestDetectSkipsDependencyDirectories(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "package.json", `{"name":"demo"}`)
	writeFile(t, root, "node_modules/left-pad/package.json", `{"name":"left-pad"}`)
	writeFile(t, root, "vendor/example.com/dep/go.mod", "module dep\n")
	writeFile(t, root, "target/debug/Cargo.toml", "[package]\nname=\"x\"\n")

	assertDetected(t, detected(t, root), []string{"npm@/"}, []string{
		"npm@/node_modules/left-pad",
		"gomod@/vendor/example.com/dep",
		"cargo@/target/debug",
	})
}

// wardnet's documented trap: a yarn-workspaces monorepo has one lockfile at the
// root, so per-member entries leave it stale and every PR fails --immutable.
func TestDetectCollapsesNPMWorkspaceMembers(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "source/package.json", `{"name":"root","workspaces":["web","sdk"]}`)
	writeFile(t, root, "source/yarn.lock", "")
	writeFile(t, root, "source/web/package.json", `{"name":"web"}`)
	writeFile(t, root, "source/sdk/package.json", `{"name":"sdk"}`)

	assertDetected(t, detected(t, root),
		[]string{"npm@/source"},
		[]string{"npm@/source/web", "npm@/source/sdk"})
}

// pnpm is the case that checking package.json alone misses entirely: members
// are declared in a sibling pnpm-workspace.yaml and the root manifest carries
// no "workspaces" field at all. wardnet-status is exactly this shape, and
// without collapsing, Dependabot would bump page/ and worker/ individually
// while the single root pnpm-lock.yaml went stale — every resulting PR failing
// `pnpm install --frozen-lockfile`.
func TestDetectCollapsesPNPMWorkspaceMembers(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "package.json", `{"name":"root","packageManager":"pnpm@10.12.1"}`)
	writeFile(t, root, "pnpm-workspace.yaml", "packages:\n  - worker\n  - page\n")
	writeFile(t, root, "pnpm-lock.yaml", "lockfileVersion: '9.0'\n")
	writeFile(t, root, "page/package.json", `{"name":"page"}`)
	writeFile(t, root, "worker/package.json", `{"name":"worker"}`)

	assertDetected(t, detected(t, root),
		[]string{"npm@/"},
		[]string{"npm@/page", "npm@/worker"})
}

// The other half of wardnet's real config: a nested package with its OWN
// lockfile is standalone, not a workspace member, and needs its own entry.
// Collapsing it would silently stop updating it.
func TestDetectKeepsNestedPackageWithOwnLockfile(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "source/package.json", `{"name":"root","workspaces":["web"]}`)
	writeFile(t, root, "source/yarn.lock", "")
	writeFile(t, root, "source/web/package.json", `{"name":"web"}`)
	writeFile(t, root, "source/end2end-tests/daemon/package.json", `{"name":"e2e"}`)
	writeFile(t, root, "source/end2end-tests/daemon/yarn.lock", "")

	assertDetected(t, detected(t, root),
		[]string{"npm@/source", "npm@/source/end2end-tests/daemon"},
		[]string{"npm@/source/web"})
}

// Cargo workspaces share a single Cargo.lock the same way.
func TestDetectCollapsesCargoWorkspaceMembers(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "daemon/Cargo.toml", "[workspace]\nmembers = [\"crates/*\"]\n")
	writeFile(t, root, "daemon/Cargo.lock", "")
	writeFile(t, root, "daemon/crates/api/Cargo.toml", "[package]\nname=\"api\"\n")
	writeFile(t, root, "daemon/crates/data/Cargo.toml", "[package]\nname=\"data\"\n")

	assertDetected(t, detected(t, root),
		[]string{"cargo@/daemon"},
		[]string{"cargo@/daemon/crates/api", "cargo@/daemon/crates/data"})
}

func TestDetectEmptyRepo(t *testing.T) {
	entries, err := repogov.Detect(t.TempDir())
	if err != nil {
		t.Fatalf("Detect() error = %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("Detect() = %v, want none", entries)
	}
}

// Everything Detect produces must survive validation, or `gt repo init` would
// hand the user a spec that its own `check` rejects.
func TestDetectProducesValidSpec(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.mod", "module demo\n")
	writeFile(t, root, "web/package.json", `{"name":"web"}`)
	writeFile(t, root, "android/settings.gradle", "")
	writeFile(t, root, ".github/workflows/ci.yml", "name: CI\non: pull_request\n")

	entries, err := repogov.Detect(root)
	if err != nil {
		t.Fatalf("Detect() error = %v", err)
	}
	spec := repospec.Default()
	spec.Dependabot = entries
	if err := repospec.Validate(spec); err != nil {
		t.Fatalf("detected spec failed validation: %v", err)
	}
}

// Dependabot reaches app/ and buildSrc/ from the root's entry, including a
// buildSrc that declares its own settings file.
func TestDetectCollapsesGradleProjectsIntoTheirBuildRoot(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "settings.gradle.kts", `include(":app")`)
	writeFile(t, root, "build.gradle.kts", "")
	writeFile(t, root, "app/build.gradle.kts", "")
	writeFile(t, root, "buildSrc/settings.gradle.kts", "")
	writeFile(t, root, "buildSrc/build.gradle.kts", "")

	assertDetected(t, detected(t, root),
		[]string{"gradle@/"},
		[]string{"gradle@/app", "gradle@/buildSrc"})
}

func TestDetectCollapsesGradleIncludedBuilds(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "android/settings.gradle.kts", `pluginManagement {
    includeBuild("../build-logic")
}
`)
	writeFile(t, root, "android/build.gradle.kts", "")
	writeFile(t, root, "build-logic/settings.gradle", "includeBuild './convention' // plugins\n")
	writeFile(t, root, "build-logic/convention/settings.gradle", "")
	writeFile(t, root, "build-logic/convention/build.gradle", "")

	assertDetected(t, detected(t, root),
		[]string{"gradle@/android"},
		[]string{"gradle@/build-logic", "gradle@/build-logic/convention"})
}

// An includeBuild folds a build only where Dependabot reads one: not in a
// comment, not right after a brace, and not outside the repository. A computed
// path is read as its first word.
func TestDetectKeepsGradleBuildsNoSettingsFileIncludes(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "settings.gradle", `// includeBuild("line")
/* includeBuild("block") */
includeBuild("comp" + "uted")
includeBuild("$dir/interpolated")
includeBuild("../outside")
pluginManagement {includeBuild("brace")}
`)
	for _, dir := range []string{"line", "block", "comp", "computed", "outside", "brace"} {
		writeFile(t, root, dir+"/settings.gradle", "")
	}

	assertDetected(t, detected(t, root),
		[]string{"gradle@/", "gradle@/line", "gradle@/block", "gradle@/computed", "gradle@/outside", "gradle@/brace"},
		[]string{"gradle@/comp"})
}

// Builds that include each other still need one entry between them.
func TestDetectKeepsOneEntryForGradleBuildsIncludingEachOther(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "settings.gradle", `includeBuild("example")`)
	writeFile(t, root, "example/settings.gradle", `includeBuild("..")`)

	assertDetected(t, detected(t, root),
		[]string{"gradle@/"},
		[]string{"gradle@/example"})
}

// A commented-out include, includeFlat and a projectDir override naming another
// directory leave the build with its own entry.
func TestDetectKeepsGradleBuildsNoSettingsFileDeclares(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "settings.gradle", `// include 'line'
/*
include 'block'
*/
include("$dir/interpolated")
includeFlat 'flat'
include 'moved'
project(':moved').projectDir = file("$dir/moved")
`)
	dirs := []string{"standalone", "line", "block", "interpolated", "flat", "moved"}
	want := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		writeFile(t, root, dir+"/build.gradle", "")
		want = append(want, "gradle@/"+dir)
	}

	assertDetected(t, detected(t, root), want, nil)
}

// Declared projects are those Dependabot reads from the settings file: a
// parent of a nested project is not one, and a projectDir with no quoted
// literal leaves the project at its default path.
func TestDetectCollapsesDeclaredGradleProjects(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "settings.gradle", "include ':a', ':b:c',\n    'd' // modules\n")
	writeFile(t, root, "android/settings.gradle.kts", `include(
    ":e",
    ":f",
)
include(":g", ":shared", ":h")
project(":shared").projectDir = file("../shared")
project(':g').projectDir = new File(settingsDir, 'moved/g')
project(':h').projectDir = new File('moved/h')
include 'computed', name
include 'comp' + 'uted'
project(':computed').projectDir = file(elsewhere)
`)
	writeFile(t, root, "b/build.gradle", "")
	dirs := []string{
		"a", "b/c", "d", "android/e", "android/f", "shared", "android/moved/g", "android/moved/h",
		"android/computed", "android/comp", "buildSrc",
	}
	unwanted := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		writeFile(t, root, dir+"/build.gradle", "")
		unwanted = append(unwanted, "gradle@/"+dir)
	}

	assertDetected(t, detected(t, root), []string{"gradle@/", "gradle@/android", "gradle@/b"}, unwanted)
}

func TestDetectReadsGradleSettingsWithCRLFLineEndings(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "settings.gradle",
		"include ':app', ':lib' // modules\r\nproject(':lib').projectDir = file('libs/lib')\r\n")
	writeFile(t, root, "app/build.gradle", "")
	writeFile(t, root, "libs/lib/build.gradle", "")

	assertDetected(t, detected(t, root),
		[]string{"gradle@/"},
		[]string{"gradle@/app", "gradle@/libs/lib"})
}

func TestDetectCollapsesBuildSrcOfGradleBuildWithoutSettings(t *testing.T) {
	for _, file := range []string{"build.gradle", "settings.gradle"} {
		root := t.TempDir()
		writeFile(t, root, "build.gradle", "")
		writeFile(t, root, "buildSrc/"+file, "")

		assertDetected(t, detected(t, root), []string{"gradle@/"}, []string{"gradle@/buildSrc"})
	}
}

func TestDetectCollapsesBuildOnlyBuildSrcUnderSettingsFile(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "settings.gradle", "")
	writeFile(t, root, "buildSrc/build.gradle", "")
	writeFile(t, root, "buildSrc/buildSrc/build.gradle", "")

	assertDetected(t, detected(t, root),
		[]string{"gradle@/"},
		[]string{"gradle@/buildSrc", "gradle@/buildSrc/buildSrc"})
}

// A declared project is not a build, so no entry reaches a buildSrc under it.
func TestDetectKeepsBuildSrcOfGradleSubproject(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "settings.gradle", "include 'app'")
	writeFile(t, root, "app/build.gradle", "")
	writeFile(t, root, "app/buildSrc/build.gradle", "")

	assertDetected(t, detected(t, root),
		[]string{"gradle@/", "gradle@/app/buildSrc"},
		[]string{"gradle@/app"})
}

func TestDetectLoneGradleBuildFile(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "tools/build.gradle", "")

	assertDetected(t, detected(t, root),
		[]string{"gradle@/tools"},
		[]string{"gradle@/"})
}

// Dependabot reads settings.gradle alone when both settings files exist.
func TestDetectReadsOneGradleSettingsFile(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "settings.gradle", "include ':app'")
	writeFile(t, root, "settings.gradle.kts", `include(":app", ":tools")
project(":app").projectDir = file("moved")`)
	writeFile(t, root, "app/build.gradle", "")
	writeFile(t, root, "tools/build.gradle", "")

	assertDetected(t, detected(t, root),
		[]string{"gradle@/", "gradle@/tools"},
		[]string{"gradle@/app"})
}

// The first build file Dependabot fetches fixes the name it looks for in every
// declared project, across included builds too.
func TestDetectKeepsGradleProjectsWithAnotherBuildFileName(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "build.gradle", "")
	writeFile(t, root, "settings.gradle", "include ':app', ':lib'\nincludeBuild 'logic'")
	writeFile(t, root, "app/build.gradle.kts", "")
	writeFile(t, root, "lib/build.gradle", "")
	writeFile(t, root, "logic/settings.gradle.kts", `include(":plugin")`)
	writeFile(t, root, "logic/build.gradle.kts", "")
	writeFile(t, root, "logic/plugin/build.gradle.kts", "")

	assertDetected(t, detected(t, root),
		[]string{"gradle@/", "gradle@/app", "gradle@/logic/plugin"},
		[]string{"gradle@/lib", "gradle@/logic"})
}

func TestDetectFixesGradleBuildFileNameFromFirstProject(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "settings.gradle", "include ':a', ':b', ':c'")
	writeFile(t, root, "a/build.gradle.kts", "")
	writeFile(t, root, "b/build.gradle", "")
	writeFile(t, root, "c/build.gradle.kts", "")

	assertDetected(t, detected(t, root),
		[]string{"gradle@/", "gradle@/b"},
		[]string{"gradle@/a", "gradle@/c"})
}

// The entry goes to the build that fetches the others, wherever it sorts.
func TestDetectKeepsGradleBuildIncludingEarlierSortedOnes(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a/settings.gradle", "includeBuild '../b'")
	writeFile(t, root, "b/settings.gradle", "includeBuild '../a'")
	writeFile(t, root, "c/settings.gradle", "includeBuild '../a'")

	assertDetected(t, detected(t, root),
		[]string{"gradle@/c"},
		[]string{"gradle@/a", "gradle@/b"})
}

// lib's settings file is updated from the root's entry and its project from that
// project's own, so lib is the one to drop. Trying the project first drops it
// instead and keeps lib. Directories are collected from a map, so detection is
// repeated to cover the orders they arrive in.
func TestDetectDropsGradleBuildBeforeTheProjectsOnlyItReaches(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "build.gradle.kts", "")
	writeFile(t, root, "settings.gradle", "includeBuild 'lib'")
	writeFile(t, root, "lib/settings.gradle", "include 'p'")
	writeFile(t, root, "lib/p/build.gradle", "")

	for range 100 {
		assertDetected(t, detected(t, root), []string{"gradle@/", "gradle@/lib/p"}, []string{"gradle@/lib"})
		if t.Failed() {
			return
		}
	}
}

func TestDetectReadsSeveralGradleProjectDirsOnOneLine(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "settings.gradle",
		"include 'A', 'b'; project(':a').projectDir = file('x'); project(':b').projectDir = file('y')")
	writeFile(t, root, "b/build.gradle", "")
	writeFile(t, root, "y/build.gradle", "")

	assertDetected(t, detected(t, root), []string{"gradle@/", "gradle@/b"}, []string{"gradle@/y"})
}

func TestDetectReadsNonUTF8GradleSettings(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "settings.gradle",
		"include ':caf\xe9', ':app'\nproject(':caf\xe9').projectDir = file('cafe')")
	writeFile(t, root, "cafe/build.gradle", "")
	writeFile(t, root, "app/build.gradle", "")

	assertDetected(t, detected(t, root),
		[]string{"gradle@/"},
		[]string{"gradle@/app", "gradle@/cafe"})
}

// Reaching a directory's build file from the root's entry folds it only when
// that entry also updates the other version-bearing files its own would.
func TestDetectGradleDirectoryWithItsOwnVersionFiles(t *testing.T) {
	const rootSettings = "include ':app'\nincludeBuild 'logic'\n"
	const applies = "apply from: 'dependencies.gradle'\n"
	tests := []struct {
		name  string
		files map[string]string
		// kept are the directories with an entry beside the root's, of app,
		// logic and buildSrc.
		kept []string
	}{
		{name: "no version file but the root's", files: map[string]string{"gradle/libs.versions.toml": ""}},
		{
			name:  "included build with a catalog",
			files: map[string]string{"logic/gradle/libs.versions.toml": ""},
			kept:  []string{"logic"},
		},
		{
			name:  "subproject with a catalog",
			files: map[string]string{"app/gradle/libs.versions.toml": ""},
			kept:  []string{"app"},
		},
		{
			name:  "buildSrc with a catalog",
			files: map[string]string{"buildSrc/gradle/libs.versions.toml": ""},
			kept:  []string{"buildSrc"},
		},
		{
			name: "included build declaring its own catalog",
			files: map[string]string{
				"logic/settings.gradle": `versionCatalogs { libs { from(files("$rootDir/deps.toml")) } }`,
				"logic/deps.toml":       "",
			},
			kept: []string{"logic"},
		},
		{
			name: "included build declaring the root's catalog",
			files: map[string]string{
				"logic/settings.gradle":     `versionCatalogs { libs { from(files('../gradle/libs.versions.toml')) } }`,
				"gradle/libs.versions.toml": "",
			},
		},
		{
			name:  "subproject applying its own script",
			files: map[string]string{"app/build.gradle": applies, "app/dependencies.gradle": ""},
			kept:  []string{"app"},
		},
		{
			name:  "subproject applying a script that does not resolve from it",
			files: map[string]string{"app/build.gradle": applies, "dependencies.gradle": ""},
		},
		{
			name:  "subproject applying a script by a path Dependabot does not look up",
			files: map[string]string{"app/build.gradle": "apply from: './dependencies.gradle'", "app/dependencies.gradle": ""},
		},
		{
			name: "subproject applying the script the root applies",
			files: map[string]string{
				"build.gradle": applies, "app/build.gradle": "apply from: '../dependencies.gradle'", "dependencies.gradle": "",
			},
		},
		{
			// The root's entry fetches the script, but looks it up as
			// dependencies.gradle at the root and so never updates it.
			name:  "included build applying its own script",
			files: map[string]string{"logic/build.gradle": applies, "logic/dependencies.gradle": ""},
			kept:  []string{"logic"},
		},
		{
			name:  "subproject with a wrapper",
			files: map[string]string{"app/gradle/wrapper/gradle-wrapper.properties": ""},
			kept:  []string{"app"},
		},
		{
			name:  "included build with a wrapper",
			files: map[string]string{"logic/gradle/wrapper/gradle-wrapper.properties": ""},
		},
		{
			name:  "subproject with a settings file",
			files: map[string]string{"app/settings.gradle": ""},
			kept:  []string{"app"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, root, "settings.gradle", rootSettings)
			for _, file := range []string{
				"build.gradle", "app/build.gradle", "logic/settings.gradle", "logic/build.gradle", "buildSrc/build.gradle",
			} {
				writeFile(t, root, file, "")
			}
			for file, body := range tt.files {
				writeFile(t, root, file, body)
			}

			want, unwanted := []string{"gradle@/"}, []string{}
			for _, dir := range []string{"app", "logic", "buildSrc"} {
				if slices.Contains(tt.kept, dir) {
					want = append(want, "gradle@/"+dir)
				} else {
					unwanted = append(unwanted, "gradle@/"+dir)
				}
			}
			assertDetected(t, detected(t, root), want, unwanted)
		})
	}
}

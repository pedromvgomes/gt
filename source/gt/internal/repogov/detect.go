package repogov

import (
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/pedromvgomes/gt/v5/internal/repospec"
)

// skipDirs are never descended into when detecting ecosystems. They hold
// dependencies rather than declarations, and a manifest found inside one
// describes someone else's package.
var skipDirs = map[string]bool{
	".git":         true,
	".bare":        true,
	"node_modules": true,
	"vendor":       true,
	"target":       true,
	"dist":         true,
	"build":        true,
	".venv":        true,
	"venv":         true,
	".terraform":   true,
}

// manifests maps a filename to the ecosystem it implies.
var manifests = map[string]string{
	"go.mod":           "gomod",
	"Cargo.toml":       "cargo",
	"package.json":     "npm",
	"pyproject.toml":   "pip",
	"requirements.txt": "pip",
	"Dockerfile":       "docker",
}

// Detect infers Dependabot entries from what is actually in the working tree.
// It exists so `gt repo init` can seed a spec for an existing repo instead of
// making you enumerate ecosystems by hand across ten heterogeneous projects.
//
// The result is a starting point, not an authority: it is written into
// .gt-repo.yaml where it can be corrected, and never re-derived afterwards.
func Detect(workdir string) ([]repospec.DependabotEntry, error) {
	found := map[string]map[string]bool{} // ecosystem -> set of directories
	add := func(ecosystem, dir string) {
		if found[ecosystem] == nil {
			found[ecosystem] = map[string]bool{}
		}
		found[ecosystem][dir] = true
	}
	gradleBuilds, gradleRoots := map[string]bool{}, map[string]bool{}

	err := filepath.WalkDir(workdir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != workdir && skipDirs[d.Name()] {
				return fs.SkipDir
			}
			return nil
		}
		dir := dependabotDir(workdir, filepath.Dir(p))
		if ecosystem, ok := manifests[d.Name()]; ok {
			add(ecosystem, dir)
		}
		if strings.HasSuffix(d.Name(), ".tf") {
			add("terraform", dir)
		}
		switch d.Name() {
		case "build.gradle", "build.gradle.kts":
			gradleBuilds[dir] = true
		case "settings.gradle", "settings.gradle.kts":
			gradleRoots[dir] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Workflows imply the github-actions ecosystem, always rooted at "/".
	if _, err := os.Stat(filepath.Join(workdir, filepath.FromSlash(WorkflowDir))); err == nil {
		add("github-actions", "/")
	}

	// Both npm and cargo have a workspace concept with a single lockfile at the
	// root. Emitting a member directory edits only its manifest, leaves the
	// lockfile stale, and produces PRs that fail on a frozen-lockfile install.
	if dirs, ok := found["npm"]; ok {
		found["npm"] = collapseWorkspaces(workdir, dirs, "package.json", hasNPMWorkspaces, npmLockfiles)
	}
	if dirs, ok := found["cargo"]; ok {
		found["cargo"] = collapseWorkspaces(workdir, dirs, "Cargo.toml", hasCargoWorkspace, cargoLockfiles)
	}

	for _, dir := range gradleDirs(workdir, gradleBuilds, gradleRoots) {
		add("gradle", dir)
	}

	var entries []repospec.DependabotEntry
	for ecosystem, dirs := range found {
		for dir := range dirs {
			entries = append(entries, repospec.DependabotEntry{Ecosystem: ecosystem, Directory: dir})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Ecosystem != entries[j].Ecosystem {
			return entries[i].Ecosystem < entries[j].Ecosystem
		}
		return entries[i].Directory < entries[j].Directory
	})
	return entries, nil
}

// collapseWorkspaces drops manifest directories nested under a workspace root.
//
// This is the mistake wardnet documents in its own dependabot.yml: a
// yarn-workspaces monorepo has a single lockfile at the workspace root, so a
// per-member entry edits only that manifest, leaves the lockfile stale, and
// every resulting PR fails `yarn install --immutable`. Cargo workspaces share
// one Cargo.lock the same way. Detecting the root and dropping its members is
// the difference between a config that works and one that opens broken PRs
// every week.
// A nested manifest that carries its own lockfile is NOT a workspace member —
// it is a standalone package that happens to live inside the tree, and it needs
// its own entry. wardnet has exactly this shape and documents it:
// /source/end2end-tests/daemon has its own yarn.lock and is not part of the
// /source workspace. Collapsing it would silently stop updating it.
func collapseWorkspaces(
	workdir string,
	dirs map[string]bool,
	manifest string,
	isRoot func(string) bool,
	lockfiles []string,
) map[string]bool {
	abs := func(dir string, name string) string {
		return filepath.Join(workdir, filepath.FromSlash(strings.TrimPrefix(dir, "/")), name)
	}

	var roots []string
	for dir := range dirs {
		if isRoot(abs(dir, manifest)) {
			roots = append(roots, dir)
		}
	}
	if len(roots) == 0 {
		return dirs
	}

	out := map[string]bool{}
	for dir := range dirs {
		covered := false
		for _, root := range roots {
			if dir != root && isUnder(dir, root) && !hasAnyFile(abs(dir, ""), lockfiles) {
				covered = true
				break
			}
		}
		if !covered {
			out[dir] = true
		}
	}
	return out
}

var (
	npmLockfiles   = []string{"yarn.lock", "package-lock.json", "pnpm-lock.yaml", "npm-shrinkwrap.json"}
	cargoLockfiles = []string{"Cargo.lock"}
)

func hasAnyFile(dir string, names []string) bool {
	for _, n := range names {
		if _, err := os.Stat(filepath.Join(dir, n)); err == nil {
			return true
		}
	}
	return false
}

// hasNPMWorkspaces reports whether this package.json's directory is a workspace
// root, by either of the two conventions in use.
//
// npm and yarn declare members in package.json's "workspaces" field. pnpm does
// not: it uses a sibling pnpm-workspace.yaml and leaves package.json without
// the field entirely. Checking only the manifest therefore misses every pnpm
// monorepo, which is the case that matters most — pnpm's single root lockfile
// is exactly what a per-member Dependabot entry would leave stale, and the
// resulting PRs fail `pnpm install --frozen-lockfile`.
//
// The file's mere presence is enough. Its contents list which members exist,
// but the question here is only whether this directory is a root.
func hasNPMWorkspaces(packageJSON string) bool {
	if _, err := os.Stat(filepath.Join(filepath.Dir(packageJSON), "pnpm-workspace.yaml")); err == nil {
		return true
	}
	// #nosec G304 -- reads a package.json found by walking the repository being governed.
	data, err := os.ReadFile(packageJSON)
	if err != nil {
		return false
	}
	var pkg struct {
		Workspaces json.RawMessage `json:"workspaces"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return false
	}
	return len(pkg.Workspaces) > 0
}

// hasCargoWorkspace looks for a [workspace] table. This is a line scan rather
// than a TOML parse: gt has no TOML dependency, and the section header is
// unambiguous enough that adding one to answer a yes/no question is not worth
// it. A false negative only means a member keeps its own entry, which the
// human editing .gt-repo.yaml will notice.
func hasCargoWorkspace(cargoToml string) bool {
	// #nosec G304 -- reads a Cargo.toml found by walking the repository being governed.
	data, err := os.ReadFile(cargoToml)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "[workspace]" || strings.HasPrefix(line, "[workspace.") {
			return true
		}
	}
	return false
}

// gradleDirs picks the directories that need a gradle entry. Dependabot fetches
// an entry's whole build from its directory: the projects its settings file
// declares, buildSrc and the builds it includes. An entry for any of those opens
// a second PR for the same bump. A build needs no settings file to have a
// buildSrc, but a declared project is not a build and has none. A build file
// nothing declares keeps its own entry, since a missing entry means no updates
// at all.
func gradleDirs(workdir string, builds, roots map[string]bool) []string {
	sorted := make([]string, 0, len(roots))
	for root := range roots {
		sorted = append(sorted, root)
	}

	includes, declared := map[string][]string{}, map[string]bool{}
	for _, root := range sorted {
		code := gradleSettings(workdir, root)
		includes[root] = append(includes[root], includedBuilds(code, root)...)
		for _, dir := range declaredProjects(code, root) {
			declared[dir] = true
		}
		declared[path.Join(root, "buildSrc")] = true
		if parent := path.Dir(root); path.Base(root) == "buildSrc" && roots[parent] {
			includes[parent] = append(includes[parent], root)
		}
	}

	for dir := range builds {
		if !roots[dir] && !declared[dir] {
			sorted = append(sorted, dir)
			includes[dir] = []string{path.Join(dir, "buildSrc")}
		}
	}
	// Walking from each still-uncovered build, in sorted order, leaves one entry
	// for builds that include each other.
	slices.Sort(sorted)
	covered := map[string]bool{}
	for _, root := range sorted {
		if covered[root] {
			continue
		}
		seen := map[string]bool{root: true}
		queue := []string{root}
		for len(queue) > 0 {
			next := queue[0]
			queue = queue[1:]
			for _, dir := range includes[next] {
				if !seen[dir] {
					seen[dir], covered[dir] = true, true
					queue = append(queue, dir)
				}
			}
		}
	}

	var dirs []string
	for _, root := range sorted {
		if !covered[root] {
			dirs = append(dirs, root)
		}
	}
	return dirs
}

var (
	// gradleComment also matches string literals, so that a "//" or "/*" inside
	// one is not read as the start of a comment.
	gradleComment = regexp.MustCompile(`("(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*')|//[^\n]*|/\*(?s:.*?)\*/`)
	// gradleIncludeBuild matches only a literal argument: a concatenated or
	// interpolated path is computed by the script and cannot be read here.
	gradleIncludeBuild = regexp.MustCompile(`(?m)\bincludeBuild(?:\s*\(\s*["']([^"'$\n]+)["']\s*\)|[ \t]+["']([^"'$\n]+)["']\s*(?:[;{}]|$))`)
	gradleLiteral      = regexp.MustCompile(`["']([^"'$\n]+)["']`)
	// gradleInclude captures the argument list of an include whose arguments
	// are all literals.
	gradleInclude = regexp.MustCompile(strings.ReplaceAll(
		`(?m)\binclude(?:\s*\(\s*(LIST)\s*,?\s*\)|[ \t]+(LIST)[ \t]*(?:[;{}]|$))`,
		"LIST", `["'][^"'$\n]+["'](?:\s*,\s*["'][^"'$\n]+["'])*`))
	// gradleProjectDir matches every projectDir assignment, capturing the
	// directory only when it is a literal.
	gradleProjectDir = regexp.MustCompile(`(?m)\bproject\s*\(\s*["']([^"'$\n]+)["']\s*\)\.projectDir\s*=\s*` +
		`(?:(?:file|(?:new\s+)?File)\s*\(\s*(?:settingsDir\s*,\s*)?["']([^"'$\n]+)["']\s*\)[ \t]*(?:[;}]|$))?`)
)

// gradleSettings returns the code of root's settings files, comments stripped.
func gradleSettings(workdir, root string) string {
	var code strings.Builder
	for _, name := range []string{"settings.gradle", "settings.gradle.kts"} {
		// #nosec G304 -- reads a settings file of the repository being governed.
		data, err := os.ReadFile(filepath.Join(workdir, filepath.FromSlash(root), name))
		if err != nil {
			continue
		}
		code.WriteString(gradleComment.ReplaceAllString(string(data), "$1") + "\n")
	}
	return code.String()
}

// includedBuilds lists the directories of the builds root's settings include.
func includedBuilds(code, root string) []string {
	var dirs []string
	for _, m := range gradleIncludeBuild.FindAllStringSubmatch(code, -1) {
		if target := m[1] + m[2]; !path.IsAbs(target) {
			dirs = append(dirs, gradleDir(root, target))
		}
	}
	return dirs
}

// declaredProjects lists the directories of the projects root's settings
// declare. A project whose projectDir is computed has no known directory.
func declaredProjects(code, root string) []string {
	projects := map[string]string{} // project path -> directory under root
	for _, m := range gradleInclude.FindAllStringSubmatch(code, -1) {
		for _, arg := range gradleLiteral.FindAllStringSubmatch(m[1]+m[2], -1) {
			// Including a:b also creates the project a.
			name := ""
			for _, part := range strings.Split(strings.TrimPrefix(arg[1], ":"), ":") {
				name = path.Join(name, part)
				projects[name] = name
			}
		}
	}
	for _, m := range gradleProjectDir.FindAllStringSubmatch(code, -1) {
		name := strings.ReplaceAll(strings.TrimPrefix(m[1], ":"), ":", "/")
		if target := m[2]; target == "" || path.IsAbs(target) {
			delete(projects, name)
		} else if _, ok := projects[name]; ok {
			projects[name] = target
		}
	}

	var dirs []string
	for _, target := range projects {
		dirs = append(dirs, gradleDir(root, target))
	}
	return dirs
}

// gradleDir resolves a path relative to root into Dependabot's form. A path
// leaving the repository matches no directory.
func gradleDir(root, target string) string {
	// Joining onto a relative root keeps a leading "..", which joining onto "/"
	// silently drops.
	if target = path.Join("."+root, target); target == "." {
		target = ""
	}
	return "/" + target
}

// isUnder reports whether dir is nested inside root, both in Dependabot's
// leading-slash form.
func isUnder(dir, root string) bool {
	if root == "/" {
		return dir != "/"
	}
	return strings.HasPrefix(dir, root+"/")
}

// dependabotDir converts an absolute directory to Dependabot's
// repo-root-relative, leading-slash, forward-slash form.
func dependabotDir(workdir, dir string) string {
	rel, err := filepath.Rel(workdir, dir)
	if err != nil || rel == "." {
		return "/"
	}
	return "/" + path.Clean(filepath.ToSlash(rel))
}

package repogov

import (
	"cmp"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/pedromvgomes/gt/v6/internal/repospec"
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
	"go.mod":              "gomod",
	"Cargo.toml":          "cargo",
	"package.json":        "npm",
	"pyproject.toml":      "pip",
	"requirements.txt":    "pip",
	"Dockerfile":          "docker",
	"build.gradle":        "gradle",
	"build.gradle.kts":    "gradle",
	"settings.gradle":     "gradle",
	"settings.gradle.kts": "gradle",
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
	if dirs, ok := found["gradle"]; ok {
		found["gradle"] = collapseGradleBuilds(workdir, dirs)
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

// collapseGradleBuilds drops the gradle directories whose entry would update
// nothing the other entries do not. Each directory's fetch is simulated, and a
// directory goes only when the entries that are kept update every file its own
// would: a build file reached from another entry says nothing about the version
// catalog or applied script beside it.
func collapseGradleBuilds(workdir string, dirs map[string]bool) map[string]bool {
	updates := map[string]map[string]bool{}
	order := make([]string, 0, len(dirs))
	for dir := range dirs {
		root := path.Join(".", dir)
		fetch := gradleFetch{
			repo: os.DirFS(workdir), root: root, buildFiles: gradleBuildFiles,
			visited: map[string]bool{}, updates: map[string]bool{},
		}
		fetch.build(root)
		updates[dir] = fetch.updates
		order = append(order, dir)
	}
	// The entry updating the most is tried first, so that a build is dropped
	// before the projects only it and they reach. Builds that include each other
	// tie, and the first by name stays.
	slices.SortFunc(order, func(a, b string) int {
		return cmp.Or(len(updates[b])-len(updates[a]), strings.Compare(b, a))
	})

	kept := maps.Clone(dirs)
	for _, dir := range order {
		delete(kept, dir)
		for file := range updates[dir] {
			updated := false
			for other := range kept {
				updated = updated || updates[other][file]
			}
			if !updated {
				kept[dir] = true
				break
			}
		}
	}
	return kept
}

var (
	gradleBuildFiles    = []string{"build.gradle", "build.gradle.kts"}
	gradleSettingsFiles = []string{"settings.gradle", "settings.gradle.kts"}
)

// gradleFetch follows dependabot-core's Gradle FileFetcher and FileParser
// through one entry. Paths are io/fs ones, so a path leaving the repository
// names no file.
type gradleFetch struct {
	repo fs.FS
	// root is the entry's own directory.
	root    string
	visited map[string]bool
	// updates holds the fetched files whose versions the entry updates.
	updates map[string]bool
	// buildFiles are the names a project's build file is looked up under. The
	// first build file fetched narrows them to its own name.
	buildFiles []string
}

// build visits dir as a build: its own files, the projects its settings file
// declares, then its buildSrc and the builds its settings file includes.
func (f *gradleFetch) build(dir string) {
	if info, err := fs.Stat(f.repo, dir); err != nil || !info.IsDir() || f.visited[dir] {
		return
	}
	f.visited[dir] = true
	buildFile := f.project(dir, gradleBuildFiles)
	f.add(dir, "gradle/wrapper/gradle-wrapper.properties")

	var projects, builds, catalogs []string
	if file := f.add(dir, gradleSettingsFiles...); file != "" {
		if data, err := fs.ReadFile(f.repo, file); err == nil {
			projects, builds, catalogs = parseGradleSettings(string(data))
		}
	}
	// Catalogs are fetched for the entry's own directory alone. An included
	// build's applied scripts are fetched too, but never updated: Dependabot
	// looks them up by the applied path, relative to the entry.
	if dir == f.root {
		f.add(dir, "gradle/libs.versions.toml")
		for _, file := range append(catalogs, f.scripts(buildFile)...) {
			f.add(dir, file)
		}
	}
	for _, project := range projects {
		f.project(path.Join(dir, project), f.buildFiles)
	}
	for _, build := range append([]string{"buildSrc"}, builds...) {
		f.build(path.Join(dir, build))
	}
}

func (f *gradleFetch) project(dir string, names []string) string {
	file := f.add(dir, names...)
	if file != "" && len(f.buildFiles) > 1 {
		f.buildFiles = []string{path.Base(file)}
	}
	return file
}

// add records the first of names that exists in dir and returns its path.
func (f *gradleFetch) add(dir string, names ...string) string {
	file := firstFile(f.repo, dir, names)
	if file != "" {
		f.updates[file] = true
	}
	return file
}

// gradleApply is FileParser.find_include_names' pattern. Like it, it reads
// comments too.
var gradleApply = regexp.MustCompile(`apply(?:\(| )\s*from(?:\s+=|:)\s+['"]([^'"]+)['"]`)

// scripts returns the dependency scripts buildFile applies that Dependabot
// updates: named *dependencies*, and applied by a path already in its shortest
// relative form, since the file is looked up again by that exact text.
func (f *gradleFetch) scripts(buildFile string) []string {
	if buildFile == "" {
		return nil
	}
	data, err := fs.ReadFile(f.repo, buildFile)
	if err != nil {
		return nil
	}
	var scripts []string
	for _, m := range gradleApply.FindAllStringSubmatch(string(data), -1) {
		name := m[1]
		dotted := !strings.Contains(name, "/") && strings.Count(name, ".") > 1
		if strings.Contains(name, "dependencies") && !dotted && path.Join(".", name) == name {
			scripts = append(scripts, name)
		}
	}
	return scripts
}

// firstFile returns the path of the first of names that exists in dir, or "".
func firstFile(repo fs.FS, dir string, names []string) string {
	for _, name := range names {
		file := path.Join(dir, name)
		if info, err := fs.Stat(repo, file); err == nil && !info.IsDir() {
			return file
		}
	}
	return ""
}

// These are the patterns of dependabot-core's Gradle SettingsFileParser, with
// its lookbehinds written as captured prefixes and its per-project directory
// pattern capturing the project's path.
var (
	gradleLineComment  = regexp.MustCompile(`(?m)(^|\s)//.*$`)
	gradleBlockComment = regexp.MustCompile(`(?ms)(^|\s)/\*.*?\*/`)
	gradleInclude      = regexp.MustCompile(`(?m)(?:^|\s)(include|includeBuild)(?:\s*\(|\s)(\s*[^\s,)]+(?:,\s*[^\s,)]+)*)`)
	gradleProjectDir   = regexp.MustCompile(`(?i)['"]:([^'"\s]+)['"].*dir\s*=.*['"](.*?)['"]`)
	// Dependabot reads this only inside a versionCatalogs block; here it counts
	// anywhere in the settings file.
	gradleCatalog = regexp.MustCompile(`\bfrom\s*\(?\s*files\s*\(?\s*(?:layout\s*\.\s*(?:rootDirectory|settingsDirectory)\s*\.\s*file\s*\(\s*)?(?:"([^"']+)"|'([^"']+)')`)
	gradleRootDir = regexp.MustCompile(`^\$(?:\{(?:rootDir|settingsDir)\}|rootDir|settingsDir)/`)
)

// parseGradleSettings returns the project and build directories and the version
// catalog files, relative to the settings file, that Dependabot reads from its
// text. Where that differs from what Gradle would evaluate, Dependabot's reading
// decides what is fetched.
func parseGradleSettings(text string) (projects, builds, catalogs []string) {
	text = gradleLineComment.ReplaceAllString(text, "$1\n")
	text = gradleBlockComment.ReplaceAllString(text, "$1")

	// Each search resumes right after the last project path, since one line can
	// hold several and a match runs to the end of its line.
	projectDirs := map[string]string{}
	for rest := text; ; {
		m := gradleProjectDir.FindStringSubmatchIndex(rest)
		if m == nil {
			break
		}
		name := strings.ToLower(rest[m[2]:m[3]])
		if _, ok := projectDirs[name]; !ok {
			projectDirs[name] = rest[m[4]:m[5]]
		}
		rest = rest[m[3]:]
	}

	unquote := strings.NewReplacer(`"`, "", "'", "")
	for _, m := range gradleInclude.FindAllStringSubmatch(text, -1) {
		args := unquote.Replace(m[2])
		if m[1] == "includeBuild" {
			builds = append(builds, strings.TrimSpace(args))
			continue
		}
		for _, name := range strings.Split(args, ",") {
			name = strings.TrimSpace(name)
			dir, ok := projectDirs[strings.ToLower(strings.TrimPrefix(name, ":"))]
			if !ok {
				dir = strings.ReplaceAll(name, ":", "/")
			}
			projects = append(projects, dir)
		}
	}
	for _, m := range gradleCatalog.FindAllStringSubmatch(text, -1) {
		if file := gradleRootDir.ReplaceAllString(m[1]+m[2], ""); !strings.Contains(file, "$") {
			catalogs = append(catalogs, file)
		}
	}
	return projects, builds, catalogs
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

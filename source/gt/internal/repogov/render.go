// Package repogov renders a repository's governance files from its
// .gt-repo.yaml, diffs them against what is on disk, and lints the workflow
// triggers the gate depends on.
//
// Templates are embedded in the binary rather than fetched: repo governance is
// a single standard gt itself owns, so the policy version is the gt version.
// That removes the whole fetch/lock/cache layer a federated model would need.
package repogov

import (
	"bytes"
	"embed"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	// text/template, not html/template. These render YAML workflow and config
	// files; HTML-escaping them would corrupt the output — `&` in a shell
	// pipeline or `>` in a YAML block scalar would become an entity. There is
	// no browser and no HTML context anywhere downstream.
	// nosemgrep: go.lang.security.audit.xss.import-text-template.import-text-template
	"text/template"

	"github.com/pedromvgomes/gt/v6/internal/repospec"
)

//go:embed templates
var templatesFS embed.FS

// WorkflowDir is where GitHub looks for workflow definitions. Subdirectories
// are not supported, for triggered or reusable workflows alike, which is why
// the pipeline family is grouped by a `ci-`/`cd-` filename prefix.
const WorkflowDir = ".github/workflows"

// Upstream is the repository hosting gt's reusable workflows. Callers pin the
// moving major tag of this repo.
const Upstream = "pedromvgomes/gt"

// ManagedMarker is the sentence every managed template opens with, and the only
// evidence gt has that it wrote a file rather than merely knowing that path.
//
// Orphan removal depends on it: a repository being onboarded may already have a
// CODEOWNERS or an .editorconfig that gt could render but did not write, and
// deleting those because the spec has not opted in yet would destroy content gt
// never owned. Every managed template must carry it; a test enforces that.
const ManagedMarker = "Managed by gt"

// Shared Dependabot policy. These live here, not in .gt-repo.yaml, so changing
// them for every governed repo is a one-line edit in gt.
const (
	// CooldownDays is the supply-chain guard: a freshly-cut version gets this
	// long to be yanked or superseded before Dependabot opens a PR for it.
	CooldownDays = 7
	// DependabotInterval is how often Dependabot looks for updates.
	DependabotInterval = "weekly"
	// DependabotPRLimit raises Dependabot's default of 5. Across several
	// ecosystems on a weekly schedule, 5 leaves the queue permanently full and
	// silently starves the oldest updates.
	DependabotPRLimit = 25
)

// dependabotPrefix maps an ecosystem to its conventional-commit type.
//
// `build` for dependencies, because that is what the type is for; `ci` for
// github-actions, because those bumps only ever touch workflow files. Combined
// with `include: scope` Dependabot produces e.g. `build(deps): bump …`, which
// is a valid conventional subject on the default branch under squash merge —
// so dependency PRs pass the same title check as everything else.
//
// This couples to conventional_commits.types: `build` and `ci` must both be
// accepted there, or every Dependabot PR would fail its own gate.
var dependabotPrefix = map[string]string{
	"github-actions": "ci",
}

const defaultDependabotPrefix = "build"

// Mode is who owns a rendered file's contents after it first appears.
type Mode string

const (
	// ModeManaged means gt owns the content: any difference is drift, and sync
	// rewrites the file to match.
	ModeManaged Mode = "managed"
	// ModeScaffold means gt creates the file once and the repository owns it
	// from then on — pipeline stages are the repo's own work. gt never
	// rewrites a scaffold and never deletes one, because doing either would
	// destroy code gt did not write. Existence is the entire contract.
	ModeScaffold Mode = "scaffold"
)

// File is one rendered governance file.
type File struct {
	// Path is repo-root-relative, always slash-separated.
	Path string
	// Content is the fully rendered bytes. For a scaffold this is only ever
	// the initial stub, used when the file does not yet exist.
	Content []byte
	// Workflow marks files under .github/workflows/, which GITHUB_TOKEN
	// cannot write. Sync skips these in CI and defers them to a local run.
	Workflow bool
	// Mode decides whether drift is meaningful for this file.
	Mode Mode
}

// fileSpec describes something gt can render. It is the single registry both
// rendering and orphan detection read from: keeping two lists in sync by hand
// is how a managed path silently stops being orphan-checked, or worse, how a
// scaffold gets treated as managed and overwritten.
type fileSpec struct {
	key  string
	tmpl string
	path string
	// pathFor overrides path for a file whose location depends on the spec.
	// path stays the default location, which orphan detection always checks.
	pathFor  func(repospec.Spec) string
	workflow bool
	mode     Mode
	// wanted reports whether this spec asks for the file at all. Most consult
	// files:, but dependabot.yml is implied by declaring an ecosystem.
	wanted func(repospec.Spec) bool
	// data returns this file's template input. Nil means the shared
	// templateData. Orchestrators and stage stubs each need their own shape,
	// and giving them separate types keeps CI's fields from being visible —
	// and mistakable — inside CD's template.
	data func(Input, templateData) (any, error)
}

// pathIn is where this file lives for the given spec.
func (f fileSpec) pathIn(s repospec.Spec) string {
	if f.pathFor != nil {
		return f.pathFor(s)
	}
	return f.path
}

func wantsKey(key string) func(repospec.Spec) bool {
	return func(s repospec.Spec) bool { return s.WantsFile(key) }
}

// registry is every file gt knows how to render, in one place.
func registry() []fileSpec {
	return []fileSpec{
		{
			key:  "dependabot",
			tmpl: "templates/dependabot.yml.tmpl",
			path: ".github/dependabot.yml",
			mode: ModeManaged,
			// Declaring an ecosystem is the opt-in; this one is not in files:.
			wanted: func(s repospec.Spec) bool { return len(s.Dependabot) > 0 },
		},
		{
			key: "sync", tmpl: "templates/workflows/gt-sync.yml.tmpl",
			path: ".github/workflows/gt-sync.yml", workflow: true, mode: ModeManaged,
			wanted: wantsKey("sync"),
		},
		{
			key: "dependabot-auto-merge", tmpl: "templates/workflows/dependabot-auto-merge.yml.tmpl",
			path: AutoMergeWorkflowPath, workflow: true, mode: ModeManaged,
			// A caller for a disabled feature would be a workflow that exists
			// only to do nothing on a schedule.
			wanted: func(s repospec.Spec) bool {
				return s.WantsFile("dependabot-auto-merge") && s.DependabotAutoMerge.Enabled
			},
		},
		{
			key:      "ci-orchestration",
			tmpl:     "templates/workflows/ci-orchestration.yml.tmpl",
			path:     WorkflowDir + "/ci-orchestration.yml",
			workflow: true,
			mode:     ModeManaged,
			wanted:   func(s repospec.Spec) bool { return s.Pipeline.CI.Enabled },
			data: func(in Input, shared templateData) (any, error) {
				return buildCIData(in, shared)
			},
		},
		{
			key:      "gt-lydite-clearance",
			tmpl:     "templates/workflows/gt-lydite-clearance.yml.tmpl",
			path:     WorkflowDir + "/gt-lydite-clearance.yml",
			workflow: true,
			mode:     ModeManaged,
			// A repo with lydite off has nothing a clearance would act on.
			wanted: func(s repospec.Spec) bool { return s.Lydite.Enabled },
			data: func(in Input, shared templateData) (any, error) {
				return buildLyditeClearanceData(in), nil
			},
		},
		{
			key:     "lydite-exemptions",
			tmpl:    "templates/lydite-exemptions.yml.tmpl",
			path:    LyditeExemptionsFile,
			pathFor: lyditeExemptionsPath,
			mode:    ModeManaged,
			// Implied by lydite.enabled rather than listed in files:. It drops
			// out — and is orphaned — when lydite is off or nothing is left to
			// exempt, because lydite refuses an entry with no paths and an
			// empty file would only restate lydite's own default.
			wanted: func(s repospec.Spec) bool { return len(lyditeExemptions(s)) > 0 },
			data: func(in Input, _ templateData) (any, error) {
				return buildLyditeExemptionsData(in.Spec)
			},
		},
		{
			key:      "cd-orchestration",
			tmpl:     "templates/workflows/cd-orchestration.yml.tmpl",
			path:     WorkflowDir + "/cd-orchestration.yml",
			workflow: true,
			mode:     ModeManaged,
			wanted:   func(s repospec.Spec) bool { return s.Pipeline.CD.Enabled },
			data: func(in Input, shared templateData) (any, error) {
				return buildCDData(in, shared)
			},
		},
		{
			key: "codeowners", tmpl: "templates/codeowners.tmpl",
			path: ".github/CODEOWNERS", mode: ModeManaged, wanted: wantsKey("codeowners"),
		},
		{
			key: "editorconfig", tmpl: "templates/editorconfig.tmpl",
			path: ".editorconfig", mode: ModeManaged, wanted: wantsKey("editorconfig"),
		},
		{
			key: "pr-template", tmpl: "templates/pr-template.tmpl",
			path: ".github/pull_request_template.md", mode: ModeManaged, wanted: wantsKey("pr-template"),
		},
	}
}

// Input is everything the templates need beyond the spec itself.
type Input struct {
	Spec      repospec.Spec
	RepoOwner string
	RepoName  string
	// GTVersion is the running gt version. It determines the major tag the
	// callers pin, and is recorded in .gt-repo.yaml — deliberately NOT written
	// into the rendered files themselves. Stamping it into file headers would
	// make every gt release drift every workflow file in every repo, and CI
	// cannot repair workflow files, so each release would turn the gate red
	// everywhere until a human ran sync locally.
	GTVersion string
}

// templateData is the flattened view handed to text/template. Templates stay
// free of Go logic; everything they need is precomputed here.
type templateData struct {
	MajorTag          string
	RepoOwner         string
	RepoName          string
	Branch            string
	SyncWorkflowRef   string
	SyncSchedule      string
	AutoMergeSchedule string
	MaxBump           string
	// AutoMergeEnvironment is the environment the auto-merge job runs in, empty
	// where no GitHub App is configured so the job joins none.
	AutoMergeEnvironment string
	// AutoMergeLoop is true where the auto-merge job also runs when gt CI
	// completes on a Dependabot branch. That needs the App, since only its push
	// starts CI on an update, and needs gt CI to be rendered, since that is the
	// completion the job waits for.
	AutoMergeLoop bool
	// ReferralContext is the commit status the job may merge past, and only it.
	ReferralContext string
	// GateCheck is the check run that must have passed for that merge.
	GateCheck string
	// GTBotBypass is true where the ruleset names the App as a bypass actor, which
	// is what lets the job merge a PR blocked only by the referral status.
	GTBotBypass bool
	// SelfBuild is true where the repository is gt itself, whose auto-merge job
	// builds gt from its own checkout instead of installing a release.
	SelfBuild       bool
	PRTitleEnforced bool
	CooldownDays    int
	PRLimit         int
	Entries         []dependabotEntry
}

type dependabotEntry struct {
	Ecosystem string
	Directory string
	Note      string
	Interval  string
	Prefix    string
	Groups    []repospec.DependabotGroup
	Allow     []repospec.DependabotAllow
	// ExcludePaths are workflow files Dependabot leaves alone: gt owns their
	// action pins, and a bump landed there by Dependabot is drift that
	// `gt repo check` reports.
	ExcludePaths []string
}

// SyncSchedule is the weekly cron for the drift-repair workflow. Unlike the
// auto-merge schedule it is not configurable per repo — there is no reason for
// repos to disagree about when they check themselves.
const SyncSchedule = "0 6 * * 1"

// Render produces the full set of governance files the spec asks for, sorted
// by path so output is deterministic.
func Render(in Input) ([]File, error) {
	data := buildData(in)

	specs := append(registry(), pipelineScaffolds(in.Spec)...)

	var files []File
	for _, f := range specs {
		if !f.wanted(in.Spec) {
			continue
		}
		tmplData := any(data)
		if f.data != nil {
			d, err := f.data(in, data)
			if err != nil {
				return nil, fmt.Errorf("build template data for %s: %w", f.path, err)
			}
			tmplData = d
		}
		content, err := renderTemplate(f.tmpl, tmplData)
		if err != nil {
			return nil, err
		}
		files = append(files, File{
			Path: f.pathIn(in.Spec), Content: content, Workflow: f.workflow, Mode: f.mode,
		})
	}

	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}

func buildData(in Input) templateData {
	major := MajorTag(in.GTVersion)
	entries := make([]dependabotEntry, 0, len(in.Spec.Dependabot))
	for _, e := range in.Spec.Dependabot {
		prefix, ok := dependabotPrefix[e.Ecosystem]
		if !ok {
			prefix = defaultDependabotPrefix
		}
		entries = append(entries, dependabotEntry{
			Ecosystem:    e.Ecosystem,
			Directory:    e.Directory,
			Note:         e.Note,
			Interval:     DependabotInterval,
			Prefix:       prefix,
			Groups:       e.Groups,
			Allow:        e.Allow,
			ExcludePaths: dependabotExcludePaths(in.Spec, e),
		})
	}
	return templateData{
		MajorTag:             major,
		RepoOwner:            in.RepoOwner,
		RepoName:             in.RepoName,
		Branch:               in.Spec.Settings.BranchProtection.Branch,
		SyncWorkflowRef:      workflowRef("sync.yml", major, in.RepoOwner, in.RepoName),
		SyncSchedule:         SyncSchedule,
		AutoMergeSchedule:    in.Spec.DependabotAutoMerge.Schedule,
		MaxBump:              in.Spec.DependabotAutoMerge.MaxBump,
		AutoMergeEnvironment: autoMergeEnvironment(in.Spec),
		AutoMergeLoop:        autoMergeEnvironment(in.Spec) != "" && in.Spec.Pipeline.CI.Enabled,
		ReferralContext:      repospec.LyditeReferralContext,
		GateCheck:            repospec.GateCheckJob,
		GTBotBypass:          gtBotBypassMode(in.Spec) != repospec.BypassNone,
		SelfBuild:            in.RepoOwner+"/"+in.RepoName == Upstream,
		PRTitleEnforced:      in.Spec.ConventionalCommits.EnforcesPRTitle(),
		CooldownDays:         CooldownDays,
		PRLimit:              DependabotPRLimit,
		Entries:              entries,
	}
}

// AutoMergeWorkflowPath is the managed workflow holding the auto-merge job.
const AutoMergeWorkflowPath = WorkflowDir + "/dependabot-auto-merge.yml"

// dependabotExcludePaths lists the files an entry must not update: every
// managed workflow the spec renders. Only a github-actions entry that scans the
// workflow directory can see them. That is the repository root, whose scan
// covers .github/workflows, and the workflow directory itself. Paths are
// relative to the repository root whichever directory the entry names.
func dependabotExcludePaths(spec repospec.Spec, e repospec.DependabotEntry) []string {
	if e.Ecosystem != "github-actions" {
		return nil
	}
	if dir := strings.TrimRight(e.Directory, "/"); dir != "" && dir != "/"+WorkflowDir {
		return nil
	}
	var paths []string
	for _, f := range registry() {
		if f.workflow && f.mode == ModeManaged && f.wanted(spec) {
			paths = append(paths, f.pathIn(spec))
		}
	}
	sort.Strings(paths)
	return paths
}

// autoMergeEnvironment is the environment the auto-merge job joins: the one
// holding the App credentials when the spec opts into an App, none otherwise.
func autoMergeEnvironment(spec repospec.Spec) string {
	if spec.DependabotAutoMerge.Enabled && spec.GTBotApp != nil {
		return repospec.AutoMergeEnvironment
	}
	return ""
}

// workflowRef builds a `uses:` reference to one of gt's reusable workflows.
//
// gt's own definitions are named reusable-*.yml so they never collide with the
// caller filenames rendered into consumer repos. Without that distinction, gt
// governing itself would overwrite its own reusable workflows with thin callers
// pointing at themselves.
// In the upstream repository the reference is local (`./…`) rather than pinned
// to the moving tag. A local ref resolves to the caller's own commit, so gt's
// PRs exercise the gate logic *in that PR*; pinning the tag would test the last
// release instead, leaving changes to the reusable workflows unverifiable until
// after they had already shipped. Everywhere else the pinned tag is the whole
// point — it is what lets gate logic reach consumers without editing any file.
func workflowRef(file, majorTag, owner, name string) string {
	if owner+"/"+name == Upstream {
		return "./.github/workflows/reusable-" + file
	}
	return fmt.Sprintf("%s/.github/workflows/reusable-%s@%s", Upstream, file, majorTag)
}

// MajorTag returns the moving tag callers pin, derived from a gt version.
// v0.6.0 yields "v0"; v1.2.3 yields "v1". Tracking the major rather than
// hardcoding v1 means the scheme works today, while gt is still 0.x, and keeps
// working across a 1.0 release without rewriting every caller.
//
// An unparseable version (a dev build) falls back to v0 so local runs still
// render something valid.
func MajorTag(version string) string {
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if i := strings.IndexAny(v, ".-+"); i > 0 {
		v = v[:i]
	}
	if v == "" || strings.ContainsFunc(v, func(r rune) bool { return r < '0' || r > '9' }) {
		return "v0"
	}
	return "v" + v
}

// pinManifest is the composite action whose `uses:` lines hold every action
// SHA gt writes into a rendered workflow. Actions are pinned because a tag
// their owner controls can be repointed at code nobody here reviewed. Dependabot tracks it in gt's own
// repository, so a bump is one reviewed change that reaches consumers in the
// next release.
const pinManifest = "templates/pins/action.yml"

var pinLine = regexp.MustCompile(`uses:\s+([A-Za-z0-9._/-]+)@([0-9a-f]{40})(?:\s+#\s*(\S+))?`)

// pinRef returns `owner/repo@sha # vX` for an action in the pin manifest.
func pinRef(action string) (string, error) {
	raw, err := templatesFS.ReadFile(pinManifest)
	if err != nil {
		return "", fmt.Errorf("read pin manifest: %w", err)
	}
	for _, m := range pinLine.FindAllStringSubmatch(string(raw), -1) {
		if m[1] != action {
			continue
		}
		ref := m[1] + "@" + m[2]
		if m[3] != "" {
			ref += " # " + m[3]
		}
		return ref, nil
	}
	return "", fmt.Errorf("action %q is not pinned in %s", action, pinManifest)
}

// templateDelims overrides the action delimiters for templates whose body is
// GitHub Actions expressions (`${{ }}`) all the way down, where Go's default
// would turn each into a template action.
var templateDelims = map[string][2]string{
	"templates/workflows/dependabot-auto-merge.yml.tmpl": {"[%", "%]"},
}

var funcs = template.FuncMap{
	"pin": pinRef,
	// comment re-emits a spec `note:` as YAML comment lines at the given
	// indent, so per-repo rationale survives into the rendered file instead of
	// being lost the moment the file is generated.
	"comment": func(indent, body string) string {
		lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
		out := make([]string, 0, len(lines))
		for _, l := range lines {
			if strings.TrimSpace(l) == "" {
				out = append(out, indent+"#")
				continue
			}
			out = append(out, indent+"# "+l)
		}
		return strings.Join(out, "\n")
	},
}

func renderTemplate(name string, data any) ([]byte, error) {
	raw, err := templatesFS.ReadFile(name)
	if err != nil {
		return nil, fmt.Errorf("read embedded template %s: %w", name, err)
	}
	tmpl := template.New(path.Base(name))
	if d, ok := templateDelims[name]; ok {
		tmpl = tmpl.Delims(d[0], d[1])
	}
	tmpl, err = tmpl.Funcs(funcs).Parse(string(raw))
	if err != nil {
		return nil, fmt.Errorf("parse template %s: %w", name, err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return nil, fmt.Errorf("render template %s: %w", name, err)
	}
	out := buf.Bytes()
	// Every rendered file ends with exactly one newline, so a trailing-newline
	// difference never shows up as spurious drift.
	out = append(bytes.TrimRight(out, "\n"), '\n')
	return out, nil
}

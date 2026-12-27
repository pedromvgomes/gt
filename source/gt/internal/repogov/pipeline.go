package repogov

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/pedromvgomes/gt/v5/internal/repospec"
)

// CoverageArtifact is the name ci-test uploads coverage under and the lydite
// stage looks for. A convention rather than configuration: it is the entire
// contract that stops lydite re-running a suite the repo already ran.
const CoverageArtifact = "gt-coverage"

// AttestContext is the commit-status context carrying the validated tree SHA.
const AttestContext = "gt/validated-tree"

// attestGuard skips a stage when the tree already carries a passing
// attestation, so re-running it would test identical content twice.
const attestGuard = "needs.attest.outputs.validated != 'true'"

// afterSkipGuard runs a stage after a skipped dependency, but not after a failed
// or cancelled one. Without a status-check function GitHub adds an implicit
// success(), which a skipped dependency makes false, so skipping one stage
// would skip every stage after it. cancelled() is about the workflow run, so a
// single cancelled dependency has to be read from the results.
const afterSkipGuard = "!cancelled() && !failure() && !contains(needs.*.result, 'cancelled')"

// preflightRan is what a stage asks of preflight on top. Skipped, preflight has
// no outputs, and every run-<stage> check would hold.
const preflightRan = "needs.preflight.result == 'success'"

// stageJob is one rendered orchestrator job.
type stageJob struct {
	Name string
	// Needs is the comma-joined `needs:` list.
	Needs string
	// If is the job's condition, already combined.
	If string
	// Permissions is the job's full `permissions:` block: the pipeline
	// baseline with any per-stage grant merged over it, already ordered.
	Permissions []stagePerm
	// Widened marks a stage carrying a grant beyond the baseline, so the
	// rendered file can say why it differs from its siblings.
	Widened bool
}

// stagePerm is one `scope: level` line.
type stagePerm struct {
	Scope string
	Level string
}

// ciBaselinePermissions and cdBaselinePermissions are what every stage gets
// before any per-stage grant. A called workflow may only narrow these, so the
// baseline is the ceiling for a stage that asks for nothing.
var (
	ciBaselinePermissions = map[string]string{
		"contents": "read",
		"packages": "read",
	}
	cdBaselinePermissions = map[string]string{
		"contents": "write",
		"packages": "write",
	}
)

// permissionRank orders the levels so "is this a widening?" is answerable.
// A scope absent from the baseline ranks below `none`, because granting it at
// all is a widening.
var permissionRank = map[string]int{"none": 0, "read": 1, "write": 2}

// mergePermissions layers a per-stage grant over the baseline and returns the
// result in scope order, plus whether the stage ended up wider than baseline.
//
// The grant may only raise a scope. Lowering one is rejected rather than
// applied: the feature is additive by design, a stage that needs *less* says
// so in its own leaf (which may always narrow what it is given), and the
// rendered comment announces a widening — so honouring a lowering here would
// print "Widened beyond the baseline" directly above a scope that had just
// been taken away, and hand the reviewer the opposite of what happened.
func mergePermissions(
	stage string, baseline, grant map[string]string,
) ([]stagePerm, bool, error) {
	merged := make(map[string]string, len(baseline)+len(grant))
	for scope, level := range baseline {
		merged[scope] = level
	}
	widened := false
	for _, scope := range sortedScopes(grant) {
		level := grant[scope]
		if base, ok := merged[scope]; ok && permissionRank[level] < permissionRank[base] {
			return nil, false, fmt.Errorf(
				"stage %q: %s: %s is narrower than the %s baseline; a stage needing "+
					"less narrows in its own workflow, it does not ask for less here",
				stage, scope, level, base)
		}
		if merged[scope] != level {
			widened = true
		}
		merged[scope] = level
	}

	scopes := make([]string, 0, len(merged))
	for scope := range merged {
		scopes = append(scopes, scope)
	}
	sort.Strings(scopes)

	out := make([]stagePerm, 0, len(scopes))
	for _, scope := range scopes {
		out = append(out, stagePerm{Scope: scope, Level: merged[scope]})
	}
	return out, widened, nil
}

// sortedScopes keeps grant iteration deterministic, so the same spec always
// reports the same first error.
func sortedScopes(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// dependsOn describes how a stage is wired, given which stages exist.
//
// The graph is fixed on purpose: a central pipeline whose order every
// repository can rearrange is not a central pipeline. What varies is only
// which stages are present, so a missing stage collapses out of the `needs:`
// of the ones after it rather than breaking them.
type stageWiring struct {
	// after are the stages this one runs after, most-specific first. Only
	// those actually enabled are kept.
	after []string
	// gated marks stages preflight can skip via a run-<stage> output.
	gated bool
}

var ciWiring = map[string]stageWiring{
	"preflight": {},
	"build":     {after: []string{"preflight"}, gated: true},
	"test":      {after: []string{"build", "preflight"}, gated: true},
	"end2end":   {after: []string{"build", "preflight"}, gated: true},
}

var cdWiring = map[string]stageWiring{
	"preflight": {},
	"publish":   {after: []string{"preflight"}, gated: true},
	"deploy":    {after: []string{"publish", "preflight"}, gated: true},
	"verify":    {after: []string{"deploy", "publish", "preflight"}, gated: true},
}

// buildStages resolves the enabled stages into rendered jobs.
//
// root is the job every stage ultimately depends on — `attest` for CI,
// `verify-attestation` for CD — so nothing runs before the pipeline has
// decided whether it needs to run at all.
func buildStages(
	enabled []string, order []string, wiring map[string]stageWiring, root, guard string,
	baseline map[string]string, grants repospec.StagePermissions, independent []string,
) ([]stageJob, error) {
	present := map[string]bool{}
	for _, s := range enabled {
		present[s] = true
	}
	detached := map[string]bool{}
	for _, s := range independent {
		detached[s] = true
	}

	hasPreflight := present["preflight"]
	jobs := make([]stageJob, 0, len(enabled))

	// Iterate the canonical order, not the user's, so the rendered file reads
	// the same regardless of how the list was written.
	for _, name := range order {
		if !present[name] {
			continue
		}
		w, ok := wiring[name]
		if !ok {
			return nil, fmt.Errorf("no wiring defined for stage %q", name)
		}

		needs := []string{root}
		for _, dep := range w.after {
			if !present[dep] {
				continue
			}
			// A stage declared independent consumes no sibling's output, so
			// only preflight survives — it produces no artefact, and the
			// gating `if:` below reads its outputs, which requires it in
			// `needs:`.
			if detached[name] && dep != repospec.StagePreflight {
				continue
			}
			needs = append(needs, dep)
		}

		// Only gate on preflight when it exists: the result of an absent job is
		// empty, so a condition asking for its success never holds.
		gated := w.gated && hasPreflight

		var conds []string
		if len(needs) > 1 {
			conds = append(conds, afterSkipGuard)
		}
		if gated {
			conds = append(conds, preflightRan)
		}
		if guard != "" {
			conds = append(conds, guard)
		}
		if gated {
			conds = append(conds, fmt.Sprintf("needs.preflight.outputs.run-%s != 'false'", name))
		}

		perms, widened, err := mergePermissions(name, baseline, grants[name])
		if err != nil {
			return nil, err
		}

		jobs = append(jobs, stageJob{
			Name:        name,
			Needs:       strings.Join(needs, ", "),
			If:          strings.Join(conds, " && "),
			Permissions: perms,
			Widened:     widened,
		})
	}
	return jobs, nil
}

// gateNeeds is everything the aggregating job waits on: every stage plus the
// fixed jobs. Missing one would let a failure through unnoticed, which is the
// failure mode branch protection exists to prevent.
func gateNeeds(root string, stages []stageJob, fixed ...string) string {
	names := []string{root}
	for _, s := range stages {
		names = append(names, s.Name)
	}
	names = append(names, fixed...)
	return strings.Join(names, ", ")
}

// pipelineScaffolds returns the scaffold specs for the enabled stages.
func pipelineScaffolds(spec repospec.Spec) []fileSpec {
	var out []fileSpec

	add := func(prefix, stage string, gated []string) {
		path := fmt.Sprintf("%s/%s-%s.yml", WorkflowDir, prefix, stage)
		tmpl := "templates/scaffolds/stage.yml.tmpl"
		switch {
		case stage == "preflight":
			tmpl = "templates/scaffolds/preflight.yml.tmpl"
		case prefix == "ci" && stage == "test":
			tmpl = "templates/scaffolds/test.yml.tmpl"
		}
		out = append(out, fileSpec{
			key:      prefix + "-" + stage,
			tmpl:     tmpl,
			path:     path,
			workflow: true,
			mode:     ModeScaffold,
			wanted:   func(repospec.Spec) bool { return true },
			data: func(Input, templateData) (any, error) {
				return scaffoldData{Prefix: prefix, Stage: stage, Gated: gated}, nil
			},
		})
	}

	if spec.Pipeline.CI.Enabled {
		gated := gatedStages(spec.Pipeline.CI.Stages, ciWiring)
		for _, st := range spec.Pipeline.CI.Stages {
			add("ci", st, gated)
		}
	}
	if spec.Pipeline.CD.Enabled {
		gated := gatedStages(spec.Pipeline.CD.Stages, cdWiring)
		for _, st := range spec.Pipeline.CD.Stages {
			add("cd", st, gated)
		}
	}
	return out
}

// gatedStages lists the enabled stages preflight can skip, which is what its
// scaffold declares as outputs.
func gatedStages(enabled []string, wiring map[string]stageWiring) []string {
	var out []string
	for _, s := range enabled {
		if w, ok := wiring[s]; ok && w.gated {
			out = append(out, s)
		}
	}
	return out
}

// scaffoldData is the template input for a stage stub.
type scaffoldData struct {
	Prefix string
	Stage  string
	Gated  []string
}

// Name is the workflow name, e.g. ci-build.
func (s scaffoldData) Name() string { return s.Prefix + "-" + s.Stage }

// purpose is the phrase the stub uses to describe what belongs in it.
var stagePurpose = map[string]string{
	"build":   "build steps",
	"test":    "test suite",
	"end2end": "end-to-end tests",
	"publish": "artifact publishing",
	"deploy":  "deployment steps",
	"verify":  "post-deployment checks",
}

func (s scaffoldData) Purpose() string {
	if p, ok := stagePurpose[s.Stage]; ok {
		return p
	}
	return s.Stage + " steps"
}

func (s scaffoldData) Orchestrator() string { return s.Prefix + "-orchestration.yml" }
func (s scaffoldData) Job() string          { return s.Stage }
func (s scaffoldData) CoverageArtifact() string {
	return CoverageArtifact
}

// lyditeClearanceData is the gt-lydite-clearance.yml template input.
type lyditeClearanceData struct {
	LyditeDir                  string
	LyditeRelay                string
	LyditeClearanceWorkflowRef string
}

func buildLyditeClearanceData(in Input) lyditeClearanceData {
	major := MajorTag(in.GTVersion)
	return lyditeClearanceData{
		LyditeDir:                  in.Spec.Lydite.Dir,
		LyditeRelay:                in.Spec.Lydite.Relay,
		LyditeClearanceWorkflowRef: workflowRef("lydite-clearance.yml", major, in.RepoOwner, in.RepoName),
	}
}

// nothingRan is the condition a gate fails on although no job did: preflight did
// not run, and every stage with it (preflightRan), while the pipeline was meant
// to, which guard says. A repository's own `if:` on its preflight job does that.
//
// Any other skip passes: a stage is skipped by `run-<stage>=false` or by an `if:`
// in its own file, never because another was. What the second does to the
// attestation is everySkipDecided's. Without a preflight stage there is nothing to
// ask, and the condition is empty.
func nothingRan(stages []string, guard string) string {
	if !slices.Contains(stages, repospec.StagePreflight) {
		return ""
	}
	conds := []string{"needs.preflight.result != 'success'"}
	if guard != "" {
		conds = append(conds, guard)
	}
	return strings.Join(conds, " && ")
}

// everySkipDecided is the condition a tree is attested on: each stage ran, or
// preflight said to skip it. The `if:` of a stage's own file can depend on more
// than the tree, on a pull request being a draft for one, so a later run of the
// same tree has to ask it again. A stage with several jobs reports skipped only
// when all of them were, so one that skips some of them passes for one that ran.
func everySkipDecided(stages []stageJob) string {
	preflight := slices.ContainsFunc(stages, func(s stageJob) bool { return s.Name == repospec.StagePreflight })
	var conds []string
	for _, s := range stages {
		if s.Name == repospec.StagePreflight {
			continue
		}
		cond := fmt.Sprintf("needs.%s.result != 'skipped'", s.Name)
		if preflight {
			cond = fmt.Sprintf("(%s || needs.preflight.outputs.run-%s == 'false')", cond, s.Name)
		}
		conds = append(conds, cond)
	}
	return strings.Join(conds, " && ")
}

// ciData is the ci-orchestration template input.
type ciData struct {
	Branch           string
	GateJob          string
	PRTitleEnforced  bool
	Lydite           bool
	LyditeDir        string
	LyditeCoverage   bool
	LyditeRelay      string
	AttestContext    string
	SkipGuard        string
	CIStages         []stageJob
	GateNeeds        string
	NothingRan       string
	EverySkipDecided string
	LyditeNeeds      string

	AttestWorkflowRef              string
	LyditeWorkflowRef              string
	LyditeBaselineWorkflowRef      string
	ConventionalCommitsWorkflowRef string
	GovernanceWorkflowRef          string
}

// cdData is the cd-orchestration template input.
type cdData struct {
	CDStages          []stageJob
	CDTags            []string
	GateNeeds         string
	NothingRan        string
	AttestWorkflowRef string
}

func buildCIData(in Input, shared templateData) (ciData, error) {
	stages, err := buildStages(
		in.Spec.Pipeline.CI.Stages, repospec.CIStages, ciWiring, "attest", attestGuard,
		ciBaselinePermissions, in.Spec.Pipeline.CI.StagePermissions,
		in.Spec.Pipeline.CI.IndependentStages)
	if err != nil {
		return ciData{}, err
	}

	fixed := []string{"conventional-commits", "governance"}
	// The job forwards to lydite's own pipeline, which runs the suites it needs
	// itself — so it waits on attest alone, never on a stage of this one.
	lyditeNeeds := []string{"attest"}
	if in.Spec.Lydite.Enabled {
		fixed = append(fixed, "lydite")
	}

	major := MajorTag(in.GTVersion)
	return ciData{
		Branch:           in.Spec.Settings.BranchProtection.Branch,
		GateJob:          repospec.GateCheckJob,
		PRTitleEnforced:  in.Spec.ConventionalCommits.EnforcesPRTitle(),
		Lydite:           in.Spec.Lydite.Enabled,
		LyditeDir:        in.Spec.Lydite.Dir,
		LyditeCoverage:   in.Spec.Lydite.Coverage,
		LyditeRelay:      in.Spec.Lydite.Relay,
		AttestContext:    AttestContext,
		SkipGuard:        attestGuard,
		CIStages:         stages,
		GateNeeds:        gateNeeds("attest", stages, fixed...),
		NothingRan:       nothingRan(in.Spec.Pipeline.CI.Stages, attestGuard),
		EverySkipDecided: everySkipDecided(stages),
		LyditeNeeds:      strings.Join(lyditeNeeds, ", "),

		AttestWorkflowRef:              workflowRef("attest.yml", major, in.RepoOwner, in.RepoName),
		LyditeWorkflowRef:              workflowRef("lydite.yml", major, in.RepoOwner, in.RepoName),
		LyditeBaselineWorkflowRef:      workflowRef("lydite-baseline.yml", major, in.RepoOwner, in.RepoName),
		ConventionalCommitsWorkflowRef: workflowRef("conventional-commits.yml", major, in.RepoOwner, in.RepoName),
		GovernanceWorkflowRef:          workflowRef("governance.yml", major, in.RepoOwner, in.RepoName),
	}, nil
}

func buildCDData(in Input, shared templateData) (cdData, error) {
	const root = "verify-attestation"
	stages, err := buildStages(
		in.Spec.Pipeline.CD.Stages, repospec.CDStages, cdWiring, root, "",
		cdBaselinePermissions, in.Spec.Pipeline.CD.StagePermissions,
		in.Spec.Pipeline.CD.IndependentStages)
	if err != nil {
		return cdData{}, err
	}
	major := MajorTag(in.GTVersion)
	return cdData{
		CDStages:          stages,
		CDTags:            in.Spec.Pipeline.CD.Tags,
		GateNeeds:         gateNeeds(root, stages),
		NothingRan:        nothingRan(in.Spec.Pipeline.CD.Stages, ""),
		AttestWorkflowRef: workflowRef("attest.yml", major, in.RepoOwner, in.RepoName),
	}, nil
}

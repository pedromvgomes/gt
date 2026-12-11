package repogov

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/pedromvgomes/gt/v3/internal/repospec"
)

// PendingPR is a Dependabot PR the in-repo auto-merge cannot merge.
type PendingPR struct {
	Repo   string
	Number int
	Title  string
	// Bump is the semver level parsed from the title, or "" when the title
	// does not carry a parseable version pair.
	Bump string
	// Eligible reports whether this PR passes the same gates the in-repo
	// auto-merge applies. Ineligible PRs are still listed — seeing them is the
	// point — but are never merged.
	Eligible bool
	// Reason explains an ineligible verdict.
	Reason string
	// Behind reports that the PR is mergeable but behind its base branch,
	// which strict required checks refuse to merge until it is updated.
	Behind bool
}

// pullRequest is the subset of the PR list API the fleet commands read.
type pullRequest struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Files  []struct {
		Path string `json:"path"`
	} `json:"files"`
	Mergeable        string `json:"mergeable"`
	MergeStateStatus string `json:"mergeStateStatus"`
	IsDraft          bool   `json:"isDraft"`
}

// ListRepos enumerates the repositories in an owner, excluding archived ones.
// Fleet commands operate on what the account actually has rather than a list
// that has to be maintained by hand alongside it.
func ListRepos(ctx context.Context, gh GH, owner string, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 200
	}
	raw, err := gh.Run(ctx, "repo", "list", owner,
		"--no-archived", "--limit", fmt.Sprint(limit), "--json", "nameWithOwner")
	if err != nil {
		return nil, err
	}
	var items []struct {
		NameWithOwner string `json:"nameWithOwner"`
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("parse repo list for %s: %w", owner, err)
	}
	out := make([]string, 0, len(items))
	for _, i := range items {
		out = append(out, i.NameWithOwner)
	}
	sort.Strings(out)
	return out, nil
}

// PendingWorkflowPRs returns open Dependabot PRs that touch
// .github/workflows/**.
//
// These can never be merged by the in-repo auto-merge job: no `permissions:`
// key grants GITHUB_TOKEN the `workflow` scope. Every repo with the
// github-actions ecosystem produces them routinely, so without a command that
// surfaces them they accumulate silently and indefinitely.
func PendingWorkflowPRs(ctx context.Context, gh GH, repo, maxBump string) ([]PendingPR, error) {
	raw, err := gh.Run(ctx, "pr", "list", "--repo", repo,
		"--author", "app/dependabot", "--state", "open",
		// --limit is required: gh defaults to 30, which would silently cap the
		// sweep this command exists to make exhaustive.
		"--limit", "200",
		"--json", "number,title,files,mergeable,mergeStateStatus,isDraft")
	if err != nil {
		return nil, err
	}
	var prs []pullRequest
	if err := json.Unmarshal(raw, &prs); err != nil {
		return nil, fmt.Errorf("parse pull requests for %s: %w", repo, err)
	}

	var out []PendingPR
	for _, pr := range prs {
		if pr.IsDraft || !TouchesWorkflows(pathsOf(pr)) {
			continue
		}
		p := PendingPR{Repo: repo, Number: pr.Number, Title: pr.Title}
		p.Bump, p.Eligible, p.Reason = eligibility(pr, maxBump)
		p.Behind = pr.Mergeable == "MERGEABLE" && pr.MergeStateStatus == "BEHIND"
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out, nil
}

// eligibility applies the same gates the in-repo auto-merge job applies.
//
// This path exists only because GITHUB_TOKEN cannot merge workflow files — not
// because the policy should be looser here. Merging without these checks would
// let the escalation route land a major bump with a red gate, which is exactly
// what the policed job refuses to do.
func eligibility(pr pullRequest, maxBump string) (bump string, eligible bool, reason string) {
	if pr.Mergeable != "MERGEABLE" {
		return "", false, fmt.Sprintf("not mergeable (%s)", pr.Mergeable)
	}
	// UNSTABLE means required checks passed but optional ones failed; branch
	// protection already enforces the required set.
	switch pr.MergeStateStatus {
	case "CLEAN", "HAS_HOOKS", "UNSTABLE":
	case "BEHIND":
		return "", false, "behind the base branch"
	default:
		return "", false, fmt.Sprintf("checks not green (%s)", pr.MergeStateStatus)
	}

	bump, ok := ParseBump(pr.Title)
	if !ok {
		return "", false, "could not parse versions from the title"
	}
	if bumpRank(bump) > bumpRank(maxBump) {
		return bump, false, fmt.Sprintf("%s exceeds max_bump=%s; needs human review", bump, maxBump)
	}
	return bump, true, ""
}

// dependabotTitle matches Dependabot's stable title format,
// "bump <pkg> from <old> to <new>", optionally suffixed with " in /path".
//
// Minor and patch are optional. That is not a nicety: github-actions bumps are
// titled "bump actions/checkout from 4 to 5" when the action is pinned to a
// moving major tag, and those are precisely the PRs this code exists to
// classify — they are the ones that touch .github/workflows/** and so can
// never be merged in CI. Demanding a full semver made merge-pending a no-op
// for its entire reason for existing.
//
// The leading operator is optional for the same class of reason. Where a
// manifest pins a *requirement* rather than a version, Dependabot titles the
// PR "update <pkg> requirement from =0.9.143 to =0.9.144" — cargo's exact-version
// operator, and Ruby's "~> 1.2", and npm's "^1.2.3". Requiring a bare digit after
// "from " skipped every one of them as unparseable, which for a repository that
// pins its toolchain in cargo manifests is most of what Dependabot opens.
//
// A compound range ("from >=1.0,<2.0") still does not match, and that is
// deliberate: its two halves cannot be reduced to one old/new pair, and a
// wrong answer here merges a bump nobody classified. No match means the PR is
// reported as needing a human, which is the safe direction.
var dependabotTitle = regexp.MustCompile(
	`from ` + versionOperator + ` *v?(\d+)(?:\.(\d+))?(?:\.(\d+))?(?:-[A-Za-z0-9.\-]+)?` +
		` to ` + versionOperator + ` *v?(\d+)(?:\.(\d+))?(?:\.(\d+))?(?:-[A-Za-z0-9.\-]+)?`)

// versionOperator is the optional requirement operator a version may carry in
// a Dependabot title. Non-capturing, so the version group numbers the rest of
// dependabotTitle depends on are unchanged.
const versionOperator = `(?:>=|<=|==|!=|~>|[=<>~^])?`

// ParseBump classifies a Dependabot PR title as a patch, minor or major bump.
// An omitted component counts as zero, so "from 4 to 5" is a major bump and
// "from 4 to 4.1" a minor one.
func ParseBump(title string) (string, bool) {
	m := dependabotTitle.FindStringSubmatch(title)
	if m == nil {
		return "", false
	}
	oldMajor, oldMinor := m[1], zeroIfEmpty(m[2])
	newMajor, newMinor := m[4], zeroIfEmpty(m[5])
	switch {
	case oldMajor != newMajor:
		return repospec.BumpMajor, true
	case oldMinor != newMinor:
		return repospec.BumpMinor, true
	default:
		return repospec.BumpPatch, true
	}
}

func zeroIfEmpty(s string) string {
	if s == "" {
		return "0"
	}
	return s
}

func bumpRank(bump string) int {
	switch bump {
	case repospec.BumpPatch:
		return 1
	case repospec.BumpMinor:
		return 2
	case repospec.BumpMajor:
		return 3
	default:
		return 0
	}
}

func pathsOf(pr pullRequest) []string {
	paths := make([]string, 0, len(pr.Files))
	for _, f := range pr.Files {
		paths = append(paths, f.Path)
	}
	return paths
}

// TouchesWorkflows reports whether any path lies under .github/workflows/,
// which is the boundary GITHUB_TOKEN cannot write across.
func TouchesWorkflows(paths []string) bool {
	for _, p := range paths {
		if strings.HasPrefix(p, WorkflowDir+"/") {
			return true
		}
	}
	return false
}

// MergePending squash-merges a pending PR using the caller's own credentials,
// deleting its branch once merged. It refuses anything the policy gates
// rejected, so the escalation path cannot be used to bypass them.
func MergePending(ctx context.Context, gh GH, pr PendingPR) error {
	if !pr.Eligible {
		return fmt.Errorf("%s#%d is not eligible: %s", pr.Repo, pr.Number, pr.Reason)
	}
	_, err := gh.Run(ctx, "pr", "merge", fmt.Sprint(pr.Number), "--repo", pr.Repo, "--squash", "--delete-branch")
	return err
}

// RebaseComment is the comment that asks Dependabot to rebase its PR onto the
// current base branch. Dependabot only acts on this exact text.
const RebaseComment = "@dependabot rebase"

// RequestRebase asks Dependabot to rebase a PR that is behind its base
// branch. Only Dependabot PRs reach it: PendingWorkflowPRs lists no others.
func RequestRebase(ctx context.Context, gh GH, pr PendingPR) error {
	if !pr.Behind {
		return fmt.Errorf("%s#%d is not behind its base branch", pr.Repo, pr.Number)
	}
	_, err := gh.Run(ctx, "pr", "comment", fmt.Sprint(pr.Number), "--repo", pr.Repo, "--body", RebaseComment)
	return err
}

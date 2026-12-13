package repogov

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/pedromvgomes/gt/v3/internal/repospec"
)

// Names inside the auto-merge environment. The client id is a variable because
// it is public; the private key is a secret that gt reports on but never
// writes.
const (
	AutoMergeClientIDVar    = "APP_CLIENT_ID"
	AutoMergePrivateKeyName = "APP_PRIVATE_KEY"
)

// wantsAutoMergeEnvironment reports whether the spec calls for the environment
// holding the GitHub App credentials. Turning github_app off leaves the
// environment and its secrets alone: deleting a credential store is not
// something a settings sync should do on a flag flip.
func wantsAutoMergeEnvironment(spec repospec.Spec) bool {
	return spec.DependabotAutoMerge.Enabled && spec.DependabotAutoMerge.GitHubApp
}

// liveEnvironment is what the repository holds for the auto-merge environment.
type liveEnvironment struct {
	exists bool
	// restricted is true when deployments are limited to custom branch
	// policies. "Protected branches only" does not count: it keys on classic
	// branch protection, which gt does not write, so it could match nothing.
	restricted bool
	policies   []deploymentPolicy // in listing order
	// waitTimer and reviewers are carried through a PUT, which would otherwise
	// reset them: they are somebody's decision, not gt's.
	waitTimer      int
	reviewers      []map[string]any
	preventSelf    bool
	clientID       string
	clientIDExists bool
	secrets        []string
}

// deploymentPolicy is one entry of the environment's deployment policies. The
// listing holds tag policies alongside branch policies, and the two share a
// namespace of names: a tag policy named after the default branch admits a tag
// anyone with push access can create, not the branch. A policy is identified by
// its ID, never by its name.
type deploymentPolicy struct {
	id   int
	name string
	typ  string // "branch" or "tag"
}

func (p deploymentPolicy) admitsBranch(branch string) bool {
	return p.typ == "branch" && p.name == branch
}

func (p deploymentPolicy) String() string {
	if p.typ == "branch" {
		return p.name
	}
	return p.name + " (" + p.typ + ")"
}

func environmentPath(owner, name string, rest ...string) string {
	p := fmt.Sprintf("repos/%s/%s/environments", owner, name)
	if len(rest) == 0 {
		return p
	}
	return p + "/" + repospec.AutoMergeEnvironment + "/" + strings.Join(rest, "/")
}

// listPageSize is the most entries GitHub returns on one page of a listing.
const listPageSize = 100

// listPages requests path one page at a time and hands the entries under key on
// each page to visit. It stops when a page comes back short, when total_count
// entries have been seen, or when visit returns true. A failed call on any page
// is returned as an error: an entry past the first page reads as absent only if
// the listing is cut short, and an absent environment is one apply recreates
// with its reviewers and wait timer reset.
func listPages[T any](ctx context.Context, gh GH, path, key string, visit func([]T) bool) error {
	seen := 0
	for page := 1; ; page++ {
		raw, err := gh.Run(ctx, "api", fmt.Sprintf("%s?per_page=%d&page=%d", path, listPageSize, page))
		if err != nil {
			return err
		}
		var body map[string]json.RawMessage
		if err := json.Unmarshal(raw, &body); err != nil {
			return fmt.Errorf("parse page %d: %w", page, err)
		}
		var entries []T
		if listed, ok := body[key]; ok {
			if err := json.Unmarshal(listed, &entries); err != nil {
				return fmt.Errorf("parse page %d: %w", page, err)
			}
		}
		seen += len(entries)
		if visit(entries) || len(entries) < listPageSize {
			return nil
		}
		if total, ok := body["total_count"]; ok {
			var n int
			if err := json.Unmarshal(total, &n); err != nil {
				return fmt.Errorf("parse page %d: %w", page, err)
			}
			if seen >= n {
				return nil
			}
		}
	}
}

type listedEnvironment struct {
	Name                   string `json:"name"`
	DeploymentBranchPolicy *struct {
		Protected bool `json:"protected_branches"`
		Custom    bool `json:"custom_branch_policies"`
	} `json:"deployment_branch_policy"`
	ProtectionRules []struct {
		Type              string `json:"type"`
		WaitTimer         int    `json:"wait_timer"`
		PreventSelfReview bool   `json:"prevent_self_review"`
		Reviewers         []struct {
			Type     string `json:"type"`
			Reviewer struct {
				ID int `json:"id"`
			} `json:"reviewer"`
		} `json:"reviewers"`
	} `json:"protection_rules"`
}

type listedPolicy struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

type listedVariable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type listedSecret struct {
	Name string `json:"name"`
}

// readAutoMergeEnvironment reads the environment with its client-id variable
// and secret names. withPolicies false leaves a restricted environment's
// policies unread, for a caller that reports nothing they govern.
func readAutoMergeEnvironment(ctx context.Context, gh GH, owner, name string, withPolicies bool) (liveEnvironment, error) {
	env, err := readEnvironmentPolicy(ctx, gh, owner, name, withPolicies)
	if err != nil || !env.exists {
		return env, err
	}
	return readEnvironmentContents(ctx, gh, owner, name, env)
}

// readEnvironmentContents fills in the client-id variable and the secret names
// of an environment readEnvironmentPolicy found.
func readEnvironmentContents(ctx context.Context, gh GH, owner, name string, env liveEnvironment) (liveEnvironment, error) {
	err := listPages(ctx, gh, environmentPath(owner, name, "variables"), "variables", func(page []listedVariable) bool {
		for _, v := range page {
			if v.Name == AutoMergeClientIDVar {
				env.clientID, env.clientIDExists = v.Value, true
				return true
			}
		}
		return false
	})
	if err != nil {
		return env, fmt.Errorf("list environment variables: %w", err)
	}

	// Names only: the API never returns a secret's value.
	err = listPages(ctx, gh, environmentPath(owner, name, "secrets"), "secrets", func(page []listedSecret) bool {
		for _, s := range page {
			env.secrets = append(env.secrets, s.Name)
		}
		return false
	})
	if err != nil {
		return env, fmt.Errorf("list environment secrets: %w", err)
	}
	return env, nil
}

// readEnvironmentPolicy reads the environment's listing entry and, when
// withPolicies is set and it is restricted, its deployment policies; its
// variables and secrets are left unread. It lists and filters rather than
// fetching the environment by name: a missing environment and a failed call
// must not look the same, and GH collapses every non-zero gh exit into one
// error string.
func readEnvironmentPolicy(ctx context.Context, gh GH, owner, name string, withPolicies bool) (liveEnvironment, error) {
	var env liveEnvironment
	var found *listedEnvironment
	err := listPages(ctx, gh, environmentPath(owner, name), "environments", func(page []listedEnvironment) bool {
		for i := range page {
			if strings.EqualFold(page[i].Name, repospec.AutoMergeEnvironment) {
				found = &page[i]
				return true
			}
		}
		return false
	})
	if err != nil {
		return env, fmt.Errorf("list environments: %w", err)
	}
	if found == nil {
		return env, nil
	}
	env.exists = true
	env.restricted = found.DeploymentBranchPolicy != nil &&
		found.DeploymentBranchPolicy.Custom && !found.DeploymentBranchPolicy.Protected
	for _, r := range found.ProtectionRules {
		switch r.Type {
		case "wait_timer":
			env.waitTimer = r.WaitTimer
		case "required_reviewers":
			env.preventSelf = r.PreventSelfReview
			for _, rv := range r.Reviewers {
				env.reviewers = append(env.reviewers, map[string]any{"type": rv.Type, "id": rv.Reviewer.ID})
			}
		}
	}

	// The policies of an environment without custom policies are not read: the
	// listing is not assured to answer for one, and they govern nothing until
	// apply's PUT turns custom policies on, after which apply reads them itself.
	if env.restricted && withPolicies {
		if env.policies, err = readDeploymentPolicies(ctx, gh, owner, name); err != nil {
			return env, err
		}
	}
	return env, nil
}

// readDeploymentPolicies lists every deployment policy of the environment, in
// listing order.
func readDeploymentPolicies(ctx context.Context, gh GH, owner, name string) ([]deploymentPolicy, error) {
	var policies []deploymentPolicy
	err := listPages(ctx, gh, environmentPath(owner, name, "deployment-branch-policies"), "branch_policies",
		func(page []listedPolicy) bool {
			for _, p := range page {
				// A policy listed without a type is a branch policy, the API's default.
				typ := p.Type
				if typ == "" {
					typ = "branch"
				}
				policies = append(policies, deploymentPolicy{id: p.ID, name: p.Name, typ: typ})
			}
			return false
		})
	if err != nil {
		return nil, fmt.Errorf("list deployment branch policies: %w", err)
	}
	return policies, nil
}

func (e liveEnvironment) hasSecret(name string) bool {
	for _, s := range e.secrets {
		if s == name {
			return true
		}
	}
	return false
}

// blocksRestriction reports whether the environment exists unrestricted and
// holds secrets. Switching it to custom branch policies changes which refs can
// read every secret in it, and puts back in force any policy kept from an
// earlier custom configuration until apply's deletes remove it; a failure in
// between would leave that ref admitted to the secrets.
func (e liveEnvironment) blocksRestriction() bool {
	return e.exists && !e.restricted && len(e.secrets) > 0
}

// restrictionRemedy is what the operator does to unblock the switch. The key is
// replaced rather than put back: one read from an unrestricted environment may
// have been exposed to a ref it admitted. It names no command: until apply has
// limited the environment to the branch, a key stored there is readable from
// every branch, and the private-key change offers the command once it is.
func restrictionRemedy() string {
	return "after deleting those secrets and re-running settings apply, store a new App private key " +
		"(settings diff gives the command once the environment is limited to the branch) " +
		"and revoke the old key in the App's settings"
}

// mismatchRestrictionRemedy is restrictionRemedy under a default-branch
// mismatch. It names no command: apply leaves the environment unwritten until
// the mismatch is resolved, so a key stored before then lands in an
// environment admitting every branch.
func mismatchRestrictionRemedy() string {
	return "after deleting those secrets, resolving the branch mismatch and re-running settings apply, " +
		"store a new App private key and revoke the old one"
}

// defaultBranchMismatch reports whether the repository's live default branch
// differs from the spec's branch-protection branch. The environment admits the
// spec's branch, the one gt's ruleset protects; the scheduled auto-merge
// workflow runs on the live default branch, so an environment limited to the
// spec's branch rejects it. Admitting the live branch instead would release the
// key to a branch gt does not protect, so a mismatch is reported and the
// environment is left unwritten. An empty live branch is no mismatch.
func defaultBranchMismatch(spec repospec.Spec, liveDefault string) bool {
	return liveDefault != "" && liveDefault != spec.Settings.BranchProtection.Branch
}

// readDefaultBranch reads the repository's live default branch.
func readDefaultBranch(ctx context.Context, gh GH, owner, name string) (string, error) {
	raw, err := gh.Run(ctx, "api", fmt.Sprintf("repos/%s/%s", owner, name))
	if err != nil {
		return "", fmt.Errorf("read repository: %w", err)
	}
	var repo repoSettings
	if err := json.Unmarshal(raw, &repo); err != nil {
		return "", fmt.Errorf("parse repository settings: %w", err)
	}
	return repo.DefaultBranch, nil
}

// environmentChanges reports how the live environment differs from the spec.
// The private key is reported, never repaired: gt does not hold it. The change
// names the command that sets it only when the environment is restricted to a
// single branch policy admitting the spec's branch; in any other state a key
// stored now is readable from whatever else the environment admits, so the
// change names the prerequisite instead. When liveDefault differs from the
// spec's branch, that mismatch is reported in place of every entry that
// assumes the spec's branch is the one to admit: apply leaves the environment
// unwritten, so a key stored there is readable from every branch it admits —
// all of them when it is unrestricted, and whatever its unread policies name
// when it is not.
func environmentChanges(spec repospec.Spec, env liveEnvironment, liveDefault string) []SettingChange {
	label := "environment " + repospec.AutoMergeEnvironment
	branch := spec.Settings.BranchProtection.Branch
	var changes []SettingChange

	wantClientID := spec.DependabotAutoMerge.GitHubAppClientID
	if wantClientID == "" {
		wantClientID = clientIDHint()
	}
	mismatch := defaultBranchMismatch(spec, liveDefault)
	keyHint := privateKeyWant(env, branch, mismatch)
	if mismatch {
		changes = append(changes, SettingChange{
			Field: label + " branch",
			Want:  branch + " (the repository default branch)",
			Got:   liveDefault,
		})
	}
	if !env.exists {
		return append(changes, absentEnvironmentChanges(label, branch, wantClientID, keyHint, mismatch)...)
	}

	changes = append(changes, restrictionChanges(label, branch, env, mismatch)...)
	changes = append(changes, policyChanges(label, branch, env, mismatch)...)
	return append(changes, credentialChanges(label, spec, env, wantClientID, keyHint)...)
}

// privateKeyWant is what the private-key entry asks for: the command that sets
// the key only once the environment is restricted to a single branch policy
// admitting branch, and the prerequisite in any other state.
func privateKeyWant(env liveEnvironment, branch string, mismatch bool) string {
	converged := !mismatch && env.exists && env.restricted &&
		len(env.policies) == 1 && env.policies[0].admitsBranch(branch)
	switch {
	case converged:
		return privateKeyHint()
	case mismatch:
		return "set only after the default-branch mismatch is resolved and settings apply has limited " +
			"the environment to one branch"
	default:
		return "set only after settings apply has limited the environment to " + branch + " alone"
	}
}

// absentEnvironmentChanges reports an environment that does not exist. Under a
// default-branch mismatch apply does not create it, so only its variable and
// secret are reported.
func absentEnvironmentChanges(label, branch, wantClientID, keyHint string, mismatch bool) []SettingChange {
	rows := []SettingChange{
		{Field: label + " variable " + AutoMergeClientIDVar, Want: wantClientID, Got: "(unset)"},
		{Field: label + " secret " + AutoMergePrivateKeyName, Want: keyHint, Got: "(unset)"},
	}
	if mismatch {
		return rows
	}
	return append([]SettingChange{
		{Field: label, Want: "created, deployments limited to " + branch, Got: "(absent)"},
	}, rows...)
}

// restrictionChanges reports an existing environment whose deployments are not
// limited to custom branch policies.
func restrictionChanges(label, branch string, env liveEnvironment, mismatch bool) []SettingChange {
	var changes []SettingChange
	if !mismatch && !env.restricted {
		change := SettingChange{
			Field: label + " deployment branches", Want: "only " + branch,
			Got: "any branch, or protected branches",
		}
		if env.blocksRestriction() {
			change.Got = "unrestricted, holding secrets " + strings.Join(env.secrets, ", ")
			change.Want = "only " + branch + ", " + restrictionRemedy()
		}
		changes = append(changes, change)
	}
	// The secrets block the switch whichever branch it limits the environment
	// to, so the blocker stands through a mismatch, naming no branch.
	if mismatch && env.blocksRestriction() {
		changes = append(changes, SettingChange{
			Field: label + " deployment branches",
			Want:  "limited to the default branch, " + mismatchRestrictionRemedy(),
			Got:   "unrestricted, holding secrets " + strings.Join(env.secrets, ", "),
		})
	}
	return changes
}

// policyChanges reports a restricted environment's branch policies unless they
// are exactly one policy, admitting the default branch and nothing else. An
// unrestricted environment's policies are unread, so the deployment-branches
// change from restrictionChanges stands for them. A private key the environment
// already holds was readable from every ref its other policies admit, so the
// change asks for it to be replaced once apply has removed them.
func policyChanges(label, branch string, env liveEnvironment, mismatch bool) []SettingChange {
	if mismatch || !env.restricted || (len(env.policies) == 1 && env.policies[0].admitsBranch(branch)) {
		return nil
	}
	got := "(none)"
	if len(env.policies) > 0 {
		got = joinPolicies(env.policies)
	}
	want := branch
	if others := otherPolicies(env.policies, branch); len(others) > 0 && env.hasSecret(AutoMergePrivateKeyName) {
		want += "; the key was readable from " + joinPolicies(others) +
			": after apply, store a new App private key and revoke the old one"
	}
	return []SettingChange{{Field: label + " branch policies", Want: want, Got: got}}
}

// otherPolicies is every policy admitting a ref other than branch. A duplicate
// branch policy for branch is not one: apply removes it, but it admitted
// nothing the kept one does not.
func otherPolicies(policies []deploymentPolicy, branch string) []deploymentPolicy {
	var others []deploymentPolicy
	for _, p := range policies {
		if !p.admitsBranch(branch) {
			others = append(others, p)
		}
	}
	return others
}

func joinPolicies(policies []deploymentPolicy) string {
	listed := make([]string, len(policies))
	for i, p := range policies {
		listed[i] = p.String()
	}
	return strings.Join(listed, ", ")
}

// credentialChanges reports an existing environment's client-id variable and
// private-key secret.
func credentialChanges(label string, spec repospec.Spec, env liveEnvironment, wantClientID, keyHint string) []SettingChange {
	var changes []SettingChange
	// An empty client id in the spec is always reported: it is a setting the
	// spec is missing, whatever the environment happens to hold.
	clientID := spec.DependabotAutoMerge.GitHubAppClientID
	if clientID == "" || !env.clientIDExists || env.clientID != clientID {
		got := env.clientID
		if !env.clientIDExists {
			got = "(unset)"
		}
		changes = append(changes, SettingChange{
			Field: label + " variable " + AutoMergeClientIDVar, Want: wantClientID, Got: got,
		})
	}
	if !env.hasSecret(AutoMergePrivateKeyName) {
		changes = append(changes, SettingChange{
			Field: label + " secret " + AutoMergePrivateKeyName, Want: keyHint, Got: "(unset)",
		})
	}
	return changes
}

func clientIDHint() string {
	return "set dependabot_auto_merge.github_app_client_id in " + repospec.FileName
}

func privateKeyHint() string {
	return fmt.Sprintf("set with: gh secret set %s --env %s, from a new App private key never also stored as a repository or organisation secret",
		AutoMergePrivateKeyName, repospec.AutoMergeEnvironment)
}

// defaultBranchMismatchError is the refusal for a live default branch other
// than the spec's branch-protection branch.
func defaultBranchMismatchError(spec repospec.Spec, liveDefault string) error {
	branch := spec.Settings.BranchProtection.Branch
	return fmt.Errorf("environment %s is not written: the spec's branch-protection branch is %s "+
		"but the repository's default branch is %s; set settings.branch_protection.branch in %s "+
		"to %s, or switch the default branch back to %s",
		repospec.AutoMergeEnvironment, branch, liveDefault, repospec.FileName, liveDefault, branch)
}

// removeOtherPolicies deletes every policy other than one branch policy for
// branch, each by its own ID: one that admits another branch, or a tag of any
// name, is the hole this environment exists to close. It reports whether a
// branch policy for branch remains.
func removeOtherPolicies(ctx context.Context, gh GH, owner, name string, policies []deploymentPolicy, branch string) (bool, error) {
	haveBranch := false
	for _, p := range policies {
		if !haveBranch && p.admitsBranch(branch) {
			haveBranch = true
			continue
		}
		path := environmentPath(owner, name, "deployment-branch-policies", fmt.Sprint(p.id))
		if _, err := gh.Run(ctx, "api", "--method", "DELETE", path); err != nil {
			return haveBranch, fmt.Errorf("remove deployment policy %q: %w", p.String(), err)
		}
	}
	return haveBranch, nil
}

// checkAutoMergeDefaultBranch runs before any write. A live default branch
// other than the spec's branch is refused here, so a stale spec cannot move the
// ruleset off the branch the environment admits, and apply stops before it has
// changed anything.
func checkAutoMergeDefaultBranch(ctx context.Context, gh GH, spec repospec.Spec, owner, name string) error {
	if !wantsAutoMergeEnvironment(spec) {
		return nil
	}
	liveDefault, err := readDefaultBranch(ctx, gh, owner, name)
	if err != nil {
		return err
	}
	if defaultBranchMismatch(spec, liveDefault) {
		return defaultBranchMismatchError(spec, liveDefault)
	}
	return nil
}

// narrowAutoMergeEnvironment runs before gt's ruleset is written, after
// checkAutoMergeDefaultBranch. A restricted environment is narrowed to the
// spec's branch: once the ruleset moves to that branch, a policy still
// admitting the old one would release the key to a branch gt no longer
// protects, and a failed delete stops apply before any protection moves. An
// absent or unrestricted environment is left to applyAutoMergeEnvironment.
func narrowAutoMergeEnvironment(ctx context.Context, gh GH, spec repospec.Spec, owner, name string) error {
	if !wantsAutoMergeEnvironment(spec) {
		return nil
	}
	env, err := readEnvironmentPolicy(ctx, gh, owner, name, true)
	if err != nil {
		return err
	}
	if !env.exists || !env.restricted {
		return nil
	}
	_, err = removeOtherPolicies(ctx, gh, owner, name, env.policies, spec.Settings.BranchProtection.Branch)
	return err
}

// applyAutoMergeEnvironment converges the environment, its branch policy and
// the client-id variable. It never writes the private key. A restricted
// environment's policies are converged before its variables and secrets are
// read, so a failed read cannot leave it without its branch policy after
// narrowAutoMergeEnvironment has removed the old one.
func applyAutoMergeEnvironment(ctx context.Context, gh GH, spec repospec.Spec, owner, name string) error {
	if !wantsAutoMergeEnvironment(spec) {
		return nil
	}
	branch := spec.Settings.BranchProtection.Branch
	liveDefault, err := readDefaultBranch(ctx, gh, owner, name)
	if err != nil {
		return err
	}
	if defaultBranchMismatch(spec, liveDefault) {
		return defaultBranchMismatchError(spec, liveDefault)
	}
	env, err := readEnvironmentPolicy(ctx, gh, owner, name, true)
	if err != nil {
		return err
	}

	if env.exists && env.restricted {
		if err := convergeBranchPolicy(ctx, gh, owner, name, env.policies, branch); err != nil {
			return err
		}
		env, err = readEnvironmentContents(ctx, gh, owner, name, env)
	} else {
		env, err = restrictAutoMergeEnvironment(ctx, gh, owner, name, env, branch)
	}
	if err != nil {
		return err
	}
	return setAutoMergeClientID(ctx, gh, spec, owner, name, env)
}

// restrictAutoMergeEnvironment creates an absent environment, or switches an
// unrestricted one to custom branch policies, and leaves it a single branch
// policy for branch. It returns env with its variables and secrets read.
func restrictAutoMergeEnvironment(ctx context.Context, gh GH, owner, name string, env liveEnvironment, branch string) (liveEnvironment, error) {
	var err error
	if env.exists {
		if env, err = readEnvironmentContents(ctx, gh, owner, name, env); err != nil {
			return env, err
		}
	}
	// Turning custom policies on puts back in force any policy kept from an
	// earlier custom configuration until the calls below delete it, and a
	// failure in between would leave it admitting its ref to the key.
	if env.blocksRestriction() {
		return env, fmt.Errorf("environment %s is unrestricted and holds secrets %s, so it cannot be limited to %s %s",
			repospec.AutoMergeEnvironment, strings.Join(env.secrets, ", "), branch, restrictionRemedy())
	}
	payload := map[string]any{
		"wait_timer": env.waitTimer,
		"deployment_branch_policy": map[string]any{
			"protected_branches":     false,
			"custom_branch_policies": true,
		},
	}
	// GitHub answers 422 to prevent_self_review, even false, on an environment
	// with no required reviewers, so it travels only with them.
	if len(env.reviewers) > 0 {
		payload["reviewers"] = env.reviewers
		payload["prevent_self_review"] = env.preventSelf
	}
	if err := sendJSON(ctx, gh, "PUT", environmentPath(owner, name)+"/"+repospec.AutoMergeEnvironment, payload); err != nil {
		return env, fmt.Errorf("create environment %s: %w", repospec.AutoMergeEnvironment, err)
	}
	// Read with custom policies on, so the listing answers and still holds
	// any policy kept from an earlier custom configuration, which the PUT
	// has just put back in force.
	if env.policies, err = readDeploymentPolicies(ctx, gh, owner, name); err != nil {
		return env, err
	}
	return env, convergeBranchPolicy(ctx, gh, owner, name, env.policies, branch)
}

// setAutoMergeClientID writes the spec's client id to the environment's
// variable when it differs from what env holds. With no client id in the spec
// the variable is left as it is. An empty value would read as unset to the
// auto-merge job anyway, and failing here would withhold the environment and
// branch policy that make the private key safe to store; settings diff keeps
// reporting the missing id.
func setAutoMergeClientID(ctx context.Context, gh GH, spec repospec.Spec, owner, name string, env liveEnvironment) error {
	var err error
	clientID := spec.DependabotAutoMerge.GitHubAppClientID
	switch {
	case clientID == "":
	case !env.clientIDExists:
		err = sendJSON(ctx, gh, "POST", environmentPath(owner, name, "variables"),
			map[string]string{"name": AutoMergeClientIDVar, "value": clientID})
	case env.clientID != clientID:
		err = sendJSON(ctx, gh, "PATCH", environmentPath(owner, name, "variables", AutoMergeClientIDVar),
			map[string]string{"value": clientID})
	}
	if err != nil {
		return fmt.Errorf("set %s: %w", AutoMergeClientIDVar, err)
	}
	return nil
}

// convergeBranchPolicy leaves exactly one branch policy, for branch: every
// other policy is deleted, and the branch policy is added when none remains.
func convergeBranchPolicy(ctx context.Context, gh GH, owner, name string, policies []deploymentPolicy, branch string) error {
	haveBranch, err := removeOtherPolicies(ctx, gh, owner, name, policies, branch)
	if err != nil {
		return err
	}
	if haveBranch {
		return nil
	}
	if err := sendJSON(ctx, gh, "POST", environmentPath(owner, name, "deployment-branch-policies"),
		map[string]string{"name": branch, "type": "branch"}); err != nil {
		return fmt.Errorf("add deployment branch policy %q: %w", branch, err)
	}
	return nil
}

func sendJSON(ctx context.Context, gh GH, method, path string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode payload: %w", err)
	}
	_, err = gh.RunWithInput(ctx, body,
		"api", "--method", method, path,
		"--input", "-",
		"--header", "Accept: application/vnd.github+json",
	)
	return err
}

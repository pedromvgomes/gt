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

// readAutoMergeEnvironment lists and filters rather than fetching the
// environment by name: a missing environment and a failed call must not look
// the same, and GH collapses every non-zero gh exit into one error string.
func readAutoMergeEnvironment(ctx context.Context, gh GH, owner, name string) (liveEnvironment, error) {
	var env liveEnvironment
	raw, err := gh.Run(ctx, "api", environmentPath(owner, name)+"?per_page=100")
	if err != nil {
		return env, fmt.Errorf("list environments: %w", err)
	}
	var listed struct {
		Environments []struct {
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
		} `json:"environments"`
	}
	if err := json.Unmarshal(raw, &listed); err != nil {
		return env, fmt.Errorf("parse environments: %w", err)
	}
	found := false
	for _, e := range listed.Environments {
		if e.Name != repospec.AutoMergeEnvironment {
			continue
		}
		found = true
		env.exists = true
		env.restricted = e.DeploymentBranchPolicy != nil &&
			e.DeploymentBranchPolicy.Custom && !e.DeploymentBranchPolicy.Protected
		for _, r := range e.ProtectionRules {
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
	}
	if !found {
		return env, nil
	}

	raw, err = gh.Run(ctx, "api", environmentPath(owner, name, "deployment-branch-policies")+"?per_page=100")
	if err != nil {
		return env, fmt.Errorf("list deployment branch policies: %w", err)
	}
	var policies struct {
		BranchPolicies []struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"branch_policies"`
	}
	if err := json.Unmarshal(raw, &policies); err != nil {
		return env, fmt.Errorf("parse deployment branch policies: %w", err)
	}
	for _, p := range policies.BranchPolicies {
		// A policy listed without a type is a branch policy, the API's default.
		typ := p.Type
		if typ == "" {
			typ = "branch"
		}
		env.policies = append(env.policies, deploymentPolicy{id: p.ID, name: p.Name, typ: typ})
	}

	raw, err = gh.Run(ctx, "api", environmentPath(owner, name, "variables")+"?per_page=100")
	if err != nil {
		return env, fmt.Errorf("list environment variables: %w", err)
	}
	var vars struct {
		Variables []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"variables"`
	}
	if err := json.Unmarshal(raw, &vars); err != nil {
		return env, fmt.Errorf("parse environment variables: %w", err)
	}
	for _, v := range vars.Variables {
		if v.Name == AutoMergeClientIDVar {
			env.clientID, env.clientIDExists = v.Value, true
		}
	}

	// Names only: the API never returns a secret's value.
	raw, err = gh.Run(ctx, "api", environmentPath(owner, name, "secrets")+"?per_page=100")
	if err != nil {
		return env, fmt.Errorf("list environment secrets: %w", err)
	}
	var secrets struct {
		Secrets []struct {
			Name string `json:"name"`
		} `json:"secrets"`
	}
	if err := json.Unmarshal(raw, &secrets); err != nil {
		return env, fmt.Errorf("parse environment secrets: %w", err)
	}
	for _, s := range secrets.Secrets {
		env.secrets = append(env.secrets, s.Name)
	}
	return env, nil
}

func (e liveEnvironment) hasSecret(name string) bool {
	for _, s := range e.secrets {
		if s == name {
			return true
		}
	}
	return false
}

// environmentChanges reports how the live environment differs from the spec.
// The private key is reported, never repaired: gt does not hold it, so the
// change names the command that sets it.
func environmentChanges(spec repospec.Spec, env liveEnvironment) []SettingChange {
	label := "environment " + repospec.AutoMergeEnvironment
	branch := spec.Settings.BranchProtection.Branch
	var changes []SettingChange

	clientID := spec.DependabotAutoMerge.GitHubAppClientID
	wantClientID := clientID
	if clientID == "" {
		wantClientID = clientIDHint()
	}
	if !env.exists {
		return []SettingChange{
			{Field: label, Want: "created, deployments limited to " + branch, Got: "(absent)"},
			{Field: label + " variable " + AutoMergeClientIDVar, Want: wantClientID, Got: "(unset)"},
			{Field: label + " secret " + AutoMergePrivateKeyName, Want: privateKeyHint(), Got: "(unset)"},
		}
	}

	if !env.restricted {
		changes = append(changes, SettingChange{
			Field: label + " deployment branches", Want: "only " + branch,
			Got: "any branch, or protected branches",
		})
	}
	// Exactly one policy, admitting the default branch and nothing else.
	if len(env.policies) != 1 || !env.policies[0].admitsBranch(branch) {
		got := "(none)"
		if len(env.policies) > 0 {
			listed := make([]string, len(env.policies))
			for i, p := range env.policies {
				listed[i] = p.String()
			}
			got = strings.Join(listed, ", ")
		}
		changes = append(changes, SettingChange{
			Field: label + " branch policies", Want: branch, Got: got,
		})
	}
	// An empty client id in the spec is always reported: it is a setting the
	// spec is missing, whatever the environment happens to hold.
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
			Field: label + " secret " + AutoMergePrivateKeyName, Want: privateKeyHint(), Got: "(unset)",
		})
	}
	return changes
}

func clientIDHint() string {
	return "set dependabot_auto_merge.github_app_client_id in " + repospec.FileName
}

func privateKeyHint() string {
	return fmt.Sprintf("set with: gh secret set %s --env %s", AutoMergePrivateKeyName, repospec.AutoMergeEnvironment)
}

// applyAutoMergeEnvironment converges the environment, its branch policy and
// the client-id variable. It never writes the private key.
func applyAutoMergeEnvironment(ctx context.Context, gh GH, spec repospec.Spec, owner, name string) error {
	if !wantsAutoMergeEnvironment(spec) {
		return nil
	}
	env, err := readAutoMergeEnvironment(ctx, gh, owner, name)
	if err != nil {
		return err
	}
	branch := spec.Settings.BranchProtection.Branch

	if !env.exists || !env.restricted {
		payload := map[string]any{
			"wait_timer":          env.waitTimer,
			"prevent_self_review": env.preventSelf,
			"deployment_branch_policy": map[string]any{
				"protected_branches":     false,
				"custom_branch_policies": true,
			},
		}
		if len(env.reviewers) > 0 {
			payload["reviewers"] = env.reviewers
		}
		if err := sendJSON(ctx, gh, "PUT", environmentPath(owner, name)+"/"+repospec.AutoMergeEnvironment, payload); err != nil {
			return fmt.Errorf("create environment %s: %w", repospec.AutoMergeEnvironment, err)
		}
	}

	// Every policy other than one branch policy for the default branch is
	// removed, by its own ID: one that admits another branch, or a tag of any
	// name, is the hole this environment exists to close.
	haveBranch := false
	for _, p := range env.policies {
		if !haveBranch && p.admitsBranch(branch) {
			haveBranch = true
			continue
		}
		path := environmentPath(owner, name, "deployment-branch-policies", fmt.Sprint(p.id))
		if _, err := gh.Run(ctx, "api", "--method", "DELETE", path); err != nil {
			return fmt.Errorf("remove deployment policy %q: %w", p.String(), err)
		}
	}
	if !haveBranch {
		if err := sendJSON(ctx, gh, "POST", environmentPath(owner, name, "deployment-branch-policies"),
			map[string]string{"name": branch, "type": "branch"}); err != nil {
			return fmt.Errorf("add deployment branch policy %q: %w", branch, err)
		}
	}

	// With no client id in the spec the variable is left as it is. An empty
	// value would read as unset to the auto-merge job anyway, and failing here
	// would withhold the environment and branch policy that make the private
	// key safe to store; settings diff keeps reporting the missing id.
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

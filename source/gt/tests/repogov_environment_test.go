package tests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/pedromvgomes/gt/v4/internal/repogov"
	"github.com/pedromvgomes/gt/v4/internal/repospec"
)

const (
	envClientID = "Iv-test-client"
	envBase     = "repos/pedromvgomes/demo/environments"
	envSelf     = envBase + "/" + repospec.AutoMergeEnvironment
)

func appSpec() repospec.Spec {
	spec := repospec.Default()
	spec.DependabotAutoMerge.Enabled = true
	spec.GTBotApp = &repospec.GTBotApp{ClientID: envClientID, ID: 4242}
	return spec
}

// environmentGH is a repository whose auto-merge environment already matches
// appSpec(), key included.
func environmentGH(t *testing.T) *fakeGH {
	t.Helper()
	gh := alignedGH(t)
	gh.responses["repos/pedromvgomes/demo/rulesets/100"] = strings.Replace(compliantRulesetJSON(t),
		`"bypass_mode":"pull_request"}]`,
		`"bypass_mode":"pull_request"},{"actor_id":4242,"actor_type":"Integration","bypass_mode":"pull_request"}]`, 1)
	gh.responses[envBase+"?per_page=100&page=1"] = `{"environments":[{"name":"gt-bot",
	  "deployment_branch_policy":{"protected_branches":false,"custom_branch_policies":true}}]}`
	gh.responses[envSelf+"/deployment-branch-policies"] = `{"branch_policies":[{"id":7,"name":"main","type":"branch"}]}`
	gh.responses[envSelf+"/variables"] = `{"variables":[{"name":"APP_CLIENT_ID","value":"` + envClientID + `"}]}`
	gh.responses[envSelf+"/secrets"] = `{"secrets":[{"name":"APP_PRIVATE_KEY"}]}`
	return gh
}

// deletingGH drops a deployment policy from every policy listing once its
// DELETE succeeds, so a later read sees the environment GitHub would hold.
type deletingGH struct{ *fakeGH }

func (g *deletingGH) Run(ctx context.Context, args ...string) ([]byte, error) {
	return g.RunWithInput(ctx, nil, args...)
}

func (g *deletingGH) RunWithInput(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	out, err := g.fakeGH.RunWithInput(ctx, stdin, args...)
	prefix := "--method DELETE " + envSelf + "/deployment-branch-policies/"
	joined := strings.Join(args, " ")
	if err != nil || !strings.HasPrefix(strings.TrimPrefix(joined, "api "), prefix) {
		return out, err
	}
	id := strings.TrimPrefix(strings.TrimPrefix(joined, "api "), prefix)
	for key, listing := range g.responses {
		if !strings.Contains(key, "/deployment-branch-policies") {
			continue
		}
		var body map[string]json.RawMessage
		var policies []json.RawMessage
		if json.Unmarshal([]byte(listing), &body) != nil || json.Unmarshal(body["branch_policies"], &policies) != nil {
			continue
		}
		kept := policies[:0]
		for _, p := range policies {
			var entry struct {
				ID int `json:"id"`
			}
			if json.Unmarshal(p, &entry) == nil && fmt.Sprint(entry.ID) == id {
				continue
			}
			kept = append(kept, p)
		}
		raw, _ := json.Marshal(kept)
		body["branch_policies"] = raw
		rewritten, _ := json.Marshal(body)
		g.responses[key] = string(rewritten)
	}
	return out, nil
}

func envChange(changes []repogov.SettingChange, substr string) (repogov.SettingChange, bool) {
	for _, c := range changes {
		if strings.Contains(c.Field, substr) {
			return c, true
		}
	}
	return repogov.SettingChange{}, false
}

func writes(gh *fakeGH, substr string) []string {
	var out []string
	for _, c := range gh.calls {
		if strings.Contains(c, substr) && (strings.Contains(c, "--method") || strings.Contains(c, "--input")) {
			out = append(out, c)
		}
	}
	return out
}

func TestEnvironmentUntouchedWithoutAnApp(t *testing.T) {
	gh := alignedGH(t)
	changes, err := repogov.SettingsDiff(context.Background(), gh, repospec.Default(), "pedromvgomes", "demo")
	if err != nil {
		t.Fatalf("SettingsDiff() error = %v", err)
	}
	if len(changes) != 0 {
		t.Errorf("SettingsDiff() = %v, want none", changes)
	}
	if err := repogov.SettingsApply(context.Background(), gh, repospec.Default(), "pedromvgomes", "demo"); err != nil {
		t.Fatalf("SettingsApply() error = %v", err)
	}
	for _, c := range gh.calls {
		if strings.Contains(c, "environments") {
			t.Errorf("an environment was queried without an App: %s", c)
		}
	}
}

func TestEnvironmentDiffCleanWhenAligned(t *testing.T) {
	changes, err := repogov.SettingsDiff(context.Background(), environmentGH(t), appSpec(), "pedromvgomes", "demo")
	if err != nil {
		t.Fatalf("SettingsDiff() error = %v", err)
	}
	if len(changes) != 0 {
		t.Errorf("SettingsDiff() = %v, want none", changes)
	}
}

func TestEnvironmentDiffReportsAnAbsentEnvironment(t *testing.T) {
	gh := alignedGH(t)
	gh.responses[envBase+"?per_page=100&page=1"] = `{"environments":[]}`
	changes, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
	if err != nil {
		t.Fatalf("SettingsDiff() error = %v", err)
	}
	for _, field := range []string{"environment gt-bot", "variable APP_CLIENT_ID", "secret APP_PRIVATE_KEY"} {
		if _, ok := envChange(changes, field); !ok {
			t.Errorf("no change naming %q in %v", field, changes)
		}
	}
	for _, c := range gh.calls {
		if strings.Contains(c, envSelf) {
			t.Errorf("sub-resources of an absent environment were queried: %s", c)
		}
	}
}

// A missing private key is reported with the command that sets it, and gt never
// writes it.
func TestEnvironmentReportsAMissingPrivateKeyAndNeverWritesIt(t *testing.T) {
	gh := environmentGH(t)
	gh.responses[envSelf+"/secrets"] = `{"secrets":[]}`
	changes, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
	if err != nil {
		t.Fatalf("SettingsDiff() error = %v", err)
	}
	c, ok := envChange(changes, "secret APP_PRIVATE_KEY")
	if !ok || !strings.Contains(c.Want, "gh secret set APP_PRIVATE_KEY --env gt-bot") {
		t.Fatalf("changes = %v, want the key reported with its command", changes)
	}
	if !strings.Contains(c.Want, "never also stored as a repository or organisation secret") {
		t.Errorf("Want = %q, want the rule that the key is held nowhere else", c.Want)
	}
	if err := repogov.SettingsApply(context.Background(), gh, appSpec(), "pedromvgomes", "demo"); err != nil {
		t.Fatalf("SettingsApply() error = %v", err)
	}
	if w := writes(gh, "/secrets"); len(w) != 0 {
		t.Errorf("apply wrote a secret: %v", w)
	}
}

// "Protected branches only" keys on classic protection, which gt does not
// write, so only a custom policy counts as restricted.
func TestEnvironmentDiffRejectsProtectedBranchesOnly(t *testing.T) {
	gh := environmentGH(t)
	gh.responses[envBase+"?per_page=100&page=1"] = `{"environments":[{"name":"gt-bot",
	  "deployment_branch_policy":{"protected_branches":true,"custom_branch_policies":false}}]}`
	changes, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
	if err != nil {
		t.Fatalf("SettingsDiff() error = %v", err)
	}
	if _, ok := envChange(changes, "deployment branches"); !ok {
		t.Errorf("changes = %v, want the unrestricted branches reported", changes)
	}
}

func TestEnvironmentApplyCreatesEverythingExceptTheKey(t *testing.T) {
	gh := alignedGH(t)
	gh.responses[envBase+"?per_page=100&page=1"] = `{"environments":[]}`
	if err := repogov.SettingsApply(context.Background(), gh, appSpec(), "pedromvgomes", "demo"); err != nil {
		t.Fatalf("SettingsApply() error = %v", err)
	}
	put := writes(gh, "--method PUT "+envSelf)
	if len(put) != 1 {
		t.Fatalf("environment PUTs = %v, want one", put)
	}
	var body struct {
		Policy struct {
			Protected bool `json:"protected_branches"`
			Custom    bool `json:"custom_branch_policies"`
		} `json:"deployment_branch_policy"`
	}
	for i, c := range gh.calls {
		if c == put[0] {
			if err := json.Unmarshal(gh.inputs[i], &body); err != nil {
				t.Fatalf("PUT body: %v", err)
			}
		}
	}
	if body.Policy.Protected || !body.Policy.Custom {
		t.Errorf("deployment_branch_policy = %+v, want custom policies only", body.Policy)
	}
	if w := writes(gh, "--method POST "+envSelf+"/deployment-branch-policies"); len(w) != 1 {
		t.Errorf("branch policy POSTs = %v, want one", w)
	}
	vars := writes(gh, "--method POST "+envSelf+"/variables")
	if len(vars) != 1 {
		t.Fatalf("variable POSTs = %v, want one", vars)
	}
	for i, c := range gh.calls {
		if c == vars[0] && !strings.Contains(string(gh.inputs[i]), envClientID) {
			t.Errorf("variable body = %s, want the client id", gh.inputs[i])
		}
	}
	if w := writes(gh, "/secrets"); len(w) != 0 {
		t.Errorf("apply wrote a secret: %v", w)
	}
}

// A policy admitting another branch defeats the environment, so it is removed.
func TestEnvironmentApplyRemovesPoliciesForOtherBranches(t *testing.T) {
	gh := environmentGH(t)
	gh.responses[envSelf+"/deployment-branch-policies"] = `{"branch_policies":[
	  {"id":7,"name":"main","type":"branch"},{"id":8,"name":"feature/*","type":"branch"}]}`
	changes, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
	if err != nil {
		t.Fatalf("SettingsDiff() error = %v", err)
	}
	if _, ok := envChange(changes, "branch policies"); !ok {
		t.Errorf("changes = %v, want the extra policy reported", changes)
	}
	if err := repogov.SettingsApply(context.Background(), &deletingGH{gh}, appSpec(), "pedromvgomes", "demo"); err != nil {
		t.Fatalf("SettingsApply() error = %v", err)
	}
	if w := writes(gh, "--method DELETE "+envSelf+"/deployment-branch-policies/8"); len(w) != 1 {
		t.Errorf("deletes of the extra policy = %v, want one", w)
	}
	if w := writes(gh, "--method DELETE "+envSelf+"/deployment-branch-policies/7"); len(w) != 0 {
		t.Errorf("the main policy was deleted: %v", w)
	}
}

// A tag policy named after the default branch admits a tag, not the branch, so
// it is reported and replaced by a branch policy.
func TestEnvironmentTagPolicyNamedAfterTheBranchDoesNotCount(t *testing.T) {
	gh := environmentGH(t)
	gh.responses[envSelf+"/deployment-branch-policies"] = `{"branch_policies":[{"id":9,"name":"main","type":"tag"}]}`
	changes, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
	if err != nil {
		t.Fatalf("SettingsDiff() error = %v", err)
	}
	c, ok := envChange(changes, "branch policies")
	if !ok {
		t.Fatalf("changes = %v, want the tag policy reported", changes)
	}
	if c.Got != "main (tag)" {
		t.Errorf("Got = %q, want %q", c.Got, "main (tag)")
	}
	if err := repogov.SettingsApply(context.Background(), &deletingGH{gh}, appSpec(), "pedromvgomes", "demo"); err != nil {
		t.Fatalf("SettingsApply() error = %v", err)
	}
	posts := writes(gh, "--method POST "+envSelf+"/deployment-branch-policies")
	if len(posts) != 1 {
		t.Fatalf("branch policy POSTs = %v, want one", posts)
	}
	for i, c := range gh.calls {
		if c == posts[0] {
			var body map[string]string
			if err := json.Unmarshal(gh.inputs[i], &body); err != nil {
				t.Fatalf("POST body: %v", err)
			}
			if body["name"] != "main" || body["type"] != "branch" {
				t.Errorf("POST body = %v, want a branch policy for main", body)
			}
		}
	}
	if w := writes(gh, "--method DELETE "+envSelf+"/deployment-branch-policies/9"); len(w) != 1 {
		t.Errorf("deletes of the tag policy = %v, want one", w)
	}
}

// A branch policy and a tag policy sharing the default branch's name are told
// apart by type, whichever order they are listed in: the tag policy goes and
// the branch policy stays.
func TestEnvironmentApplyKeepsTheBranchPolicyOverATagPolicyOfTheSameName(t *testing.T) {
	for name, listing := range map[string]string{
		"branch first": `{"branch_policies":[{"id":7,"name":"main","type":"branch"},{"id":9,"name":"main","type":"tag"}]}`,
		"tag first":    `{"branch_policies":[{"id":9,"name":"main","type":"tag"},{"id":7,"name":"main","type":"branch"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			gh := environmentGH(t)
			gh.responses[envSelf+"/deployment-branch-policies"] = listing
			changes, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
			if err != nil {
				t.Fatalf("SettingsDiff() error = %v", err)
			}
			if _, ok := envChange(changes, "branch policies"); !ok {
				t.Errorf("changes = %v, want the tag policy reported", changes)
			}
			if err := repogov.SettingsApply(context.Background(), &deletingGH{gh}, appSpec(), "pedromvgomes", "demo"); err != nil {
				t.Fatalf("SettingsApply() error = %v", err)
			}
			if w := writes(gh, "--method DELETE "+envSelf+"/deployment-branch-policies/9"); len(w) != 1 {
				t.Errorf("deletes of the tag policy = %v, want one", w)
			}
			if w := writes(gh, "--method DELETE "+envSelf+"/deployment-branch-policies/7"); len(w) != 0 {
				t.Errorf("the branch policy was deleted: %v", w)
			}
			if w := writes(gh, "--method POST "+envSelf+"/deployment-branch-policies"); len(w) != 0 {
				t.Errorf("branch policy POSTs = %v, want none", w)
			}
		})
	}
}

// A policy listed without a type is a branch policy.
func TestEnvironmentPolicyWithoutATypeCountsAsABranch(t *testing.T) {
	gh := environmentGH(t)
	gh.responses[envSelf+"/deployment-branch-policies"] = `{"branch_policies":[{"id":7,"name":"main"}]}`
	changes, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
	if err != nil {
		t.Fatalf("SettingsDiff() error = %v", err)
	}
	if len(changes) != 0 {
		t.Errorf("SettingsDiff() = %v, want none", changes)
	}
	if err := repogov.SettingsApply(context.Background(), gh, appSpec(), "pedromvgomes", "demo"); err != nil {
		t.Fatalf("SettingsApply() error = %v", err)
	}
	if w := writes(gh, envSelf+"/deployment-branch-policies"); len(w) != 0 {
		t.Errorf("policy writes = %v, want none", w)
	}
}

// A reviewer or wait timer a human added is carried through the PUT rather than
// reset by it.
func TestEnvironmentApplyKeepsReviewersAndWaitTimer(t *testing.T) {
	gh := environmentGH(t)
	gh.responses[envSelf+"/secrets"] = `{"secrets":[]}`
	gh.responses[envBase+"?per_page=100&page=1"] = `{"environments":[{"name":"gt-bot",
	  "deployment_branch_policy":{"protected_branches":true,"custom_branch_policies":false},
	  "protection_rules":[
	    {"type":"wait_timer","wait_timer":5},
	    {"type":"required_reviewers","prevent_self_review":true,"reviewers":[{"type":"User","reviewer":{"id":42}}]}]}]}`
	if err := repogov.SettingsApply(context.Background(), gh, appSpec(), "pedromvgomes", "demo"); err != nil {
		t.Fatalf("SettingsApply() error = %v", err)
	}
	for i, c := range gh.calls {
		if strings.Contains(c, "--method PUT "+envSelf) {
			got := string(gh.inputs[i])
			for _, want := range []string{`"wait_timer":5`, `"prevent_self_review":true`, `"id":42`} {
				if !strings.Contains(got, want) {
					t.Errorf("PUT body = %s, want it to carry %s", got, want)
				}
			}
			return
		}
	}
	t.Error("no environment PUT")
}

func TestEnvironmentApplyMatchesTheListedNameCaseInsensitively(t *testing.T) {
	gh := environmentGH(t)
	gh.responses[envSelf+"/secrets"] = `{"secrets":[]}`
	gh.responses[envBase+"?per_page=100&page=1"] = `{"environments":[{"name":"GT-Bot",
	  "deployment_branch_policy":{"protected_branches":true,"custom_branch_policies":false},
	  "protection_rules":[{"type":"wait_timer","wait_timer":5}]}]}`
	if err := repogov.SettingsApply(context.Background(), gh, appSpec(), "pedromvgomes", "demo"); err != nil {
		t.Fatalf("SettingsApply() error = %v", err)
	}
	for i, c := range gh.calls {
		if strings.Contains(c, "--method PUT "+envSelf) {
			if got := string(gh.inputs[i]); !strings.Contains(got, `"wait_timer":5`) {
				t.Errorf("PUT body = %s, want it to carry \"wait_timer\":5", got)
			}
			return
		}
	}
	t.Error("no environment PUT")
}

func TestEnvironmentApplyUpdatesADriftedClientID(t *testing.T) {
	gh := environmentGH(t)
	gh.responses[envSelf+"/variables"] = `{"variables":[{"name":"APP_CLIENT_ID","value":"stale"}]}`
	if err := repogov.SettingsApply(context.Background(), gh, appSpec(), "pedromvgomes", "demo"); err != nil {
		t.Fatalf("SettingsApply() error = %v", err)
	}
	if w := writes(gh, "--method PATCH "+envSelf+"/variables/APP_CLIENT_ID"); len(w) != 1 {
		t.Errorf("variable PATCHes = %v, want one", w)
	}
}

// Every gt command loads the spec, the auto-merge job's `gt repo config`
// included, so a gt_bot_app block without a client id has to load.
func TestGTBotAppWithoutAClientIDLoads(t *testing.T) {
	parsed, err := repospec.Parse([]byte("dependabot_auto_merge:\n  enabled: true\ngt_bot_app: {}\n"), repospec.FileName)
	if err != nil {
		t.Fatalf("Parse() error = %v, want none", err)
	}
	if parsed.GTBotApp == nil || parsed.GTBotApp.ClientID != "" {
		t.Errorf("GTBotApp = %+v, want an empty block", parsed.GTBotApp)
	}
}

func TestAutoMergeRequiresTheGTBotApp(t *testing.T) {
	spec := repospec.Default()
	spec.DependabotAutoMerge.Enabled = true
	if err := repospec.Validate(spec); err == nil || !strings.Contains(err.Error(), "gt_bot_app") {
		t.Errorf("Validate() error = %v, want one naming gt_bot_app", err)
	}
	spec.GTBotApp = &repospec.GTBotApp{}
	if err := repospec.Validate(spec); err != nil {
		t.Errorf("Validate() with the App error = %v, want none", err)
	}
}

func TestEnvironmentDiffNamesTheMissingClientIDSetting(t *testing.T) {
	spec := appSpec()
	spec.GTBotApp.ClientID = ""
	absent := alignedGH(t)
	absent.responses[envBase+"?per_page=100&page=1"] = `{"environments":[]}`
	unset := environmentGH(t)
	unset.responses[envSelf+"/variables"] = `{"variables":[]}`
	for name, gh := range map[string]*fakeGH{
		"absent environment":   absent,
		"existing environment": unset,
		"existing variable":    environmentGH(t),
	} {
		t.Run(name, func(t *testing.T) {
			changes, err := repogov.SettingsDiff(context.Background(), gh, spec, "pedromvgomes", "demo")
			if err != nil {
				t.Fatalf("SettingsDiff() error = %v", err)
			}
			c, ok := envChange(changes, "variable APP_CLIENT_ID")
			if !ok {
				t.Fatalf("changes = %v, want APP_CLIENT_ID reported", changes)
			}
			if !strings.Contains(c.Want, "gt_bot_app.client_id") {
				t.Errorf("Want = %q, want it to name client_id", c.Want)
			}
		})
	}
}

// Without a client id, apply still restricts the environment but writes no
// variable value, empty or otherwise.
func TestEnvironmentApplyNeverWritesAnEmptyClientID(t *testing.T) {
	spec := appSpec()
	spec.GTBotApp.ClientID = ""
	absent := alignedGH(t)
	absent.responses[envBase+"?per_page=100&page=1"] = `{"environments":[]}`
	for name, gh := range map[string]*fakeGH{
		"absent environment": absent,
		"existing variable":  environmentGH(t),
	} {
		t.Run(name, func(t *testing.T) {
			if err := repogov.SettingsApply(context.Background(), gh, spec, "pedromvgomes", "demo"); err != nil {
				t.Fatalf("SettingsApply() error = %v", err)
			}
			if w := writes(gh, envSelf+"/variables"); len(w) != 0 {
				t.Errorf("variable writes = %v, want none", w)
			}
		})
	}
	if w := writes(absent, "--method PUT "+envSelf); len(w) != 1 {
		t.Errorf("environment PUTs = %v, want one", w)
	}
	if w := writes(absent, "--method POST "+envSelf+"/deployment-branch-policies"); len(w) != 1 {
		t.Errorf("branch policy POSTs = %v, want one", w)
	}
}

// fullPage is a listing page holding 100 entries under key, the most GitHub
// returns on one page, so the reader has to ask for the next one.
func fullPage(key string, total int, entry func(i int) string) string {
	entries := make([]string, 100)
	for i := range entries {
		entries[i] = entry(i)
	}
	return fmt.Sprintf(`{"total_count":%d,%q:[%s]}`, total, key, strings.Join(entries, ","))
}

func otherEnvironments(i int) string {
	return fmt.Sprintf(`{"name":"env-%d"}`, i)
}

// The auto-merge environment listed after the first page is found, so apply
// neither recreates it nor resets the protection a human set on it.
func TestEnvironmentOnALaterPageIsFound(t *testing.T) {
	t.Run("aligned", func(t *testing.T) {
		gh := environmentGH(t)
		gh.responses[envBase+"?per_page=100&page=1"] = fullPage("environments", 101, otherEnvironments)
		gh.responses[envBase+"?per_page=100&page=2"] = `{"total_count":101,"environments":[{"name":"gt-bot",
		  "deployment_branch_policy":{"protected_branches":false,"custom_branch_policies":true}}]}`
		changes, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
		if err != nil {
			t.Fatalf("SettingsDiff() error = %v", err)
		}
		if len(changes) != 0 {
			t.Errorf("SettingsDiff() = %v, want none", changes)
		}
		if err := repogov.SettingsApply(context.Background(), gh, appSpec(), "pedromvgomes", "demo"); err != nil {
			t.Fatalf("SettingsApply() error = %v", err)
		}
		if w := writes(gh, envSelf); len(w) != 0 {
			t.Errorf("environment writes = %v, want none", w)
		}
	})
	t.Run("unrestricted", func(t *testing.T) {
		gh := environmentGH(t)
		gh.responses[envSelf+"/secrets"] = `{"secrets":[]}`
		gh.responses[envBase+"?per_page=100&page=1"] = fullPage("environments", 101, otherEnvironments)
		gh.responses[envBase+"?per_page=100&page=2"] = `{"total_count":101,"environments":[{"name":"gt-bot",
		  "deployment_branch_policy":{"protected_branches":true,"custom_branch_policies":false},
		  "protection_rules":[
		    {"type":"wait_timer","wait_timer":5},
		    {"type":"required_reviewers","prevent_self_review":true,"reviewers":[{"type":"User","reviewer":{"id":42}}]}]}]}`
		if err := repogov.SettingsApply(context.Background(), gh, appSpec(), "pedromvgomes", "demo"); err != nil {
			t.Fatalf("SettingsApply() error = %v", err)
		}
		put := writes(gh, "--method PUT "+envSelf)
		if len(put) != 1 {
			t.Fatalf("environment PUTs = %v, want one", put)
		}
		for i, c := range gh.calls {
			if c != put[0] {
				continue
			}
			got := string(gh.inputs[i])
			for _, want := range []string{`"wait_timer":5`, `"prevent_self_review":true`, `"id":42`} {
				if !strings.Contains(got, want) {
					t.Errorf("PUT body = %s, want it to carry %s", got, want)
				}
			}
		}
		if w := writes(gh, "--method POST "+envSelf+"/deployment-branch-policies"); len(w) != 0 {
			t.Errorf("branch policy POSTs = %v, want none", w)
		}
	})
}

// A policy admitting another branch is removed wherever the listing puts it.
func TestEnvironmentApplyRemovesAPolicyListedOnALaterPage(t *testing.T) {
	gh := environmentGH(t)
	gh.responses[envSelf+"/deployment-branch-policies?per_page=100&page=1"] = fullPage("branch_policies", 101, func(i int) string {
		if i == 0 {
			return `{"id":7,"name":"main","type":"branch"}`
		}
		return fmt.Sprintf(`{"id":%d,"name":"v%d","type":"tag"}`, 100+i, i)
	})
	gh.responses[envSelf+"/deployment-branch-policies?per_page=100&page=2"] =
		`{"total_count":101,"branch_policies":[{"id":9001,"name":"feature/*","type":"branch"}]}`
	if err := repogov.SettingsApply(context.Background(), &deletingGH{gh}, appSpec(), "pedromvgomes", "demo"); err != nil {
		t.Fatalf("SettingsApply() error = %v", err)
	}
	if w := writes(gh, "--method DELETE "+envSelf+"/deployment-branch-policies/9001"); len(w) != 1 {
		t.Errorf("deletes of the policy on page 2 = %v, want one", w)
	}
	if w := writes(gh, "--method DELETE "+envSelf+"/deployment-branch-policies/7"); len(w) != 0 {
		t.Errorf("the main policy was deleted: %v", w)
	}
}

// A variable or secret listed after the first page reads as set.
func TestEnvironmentReadsAVariableAndSecretOnALaterPage(t *testing.T) {
	gh := environmentGH(t)
	gh.responses[envSelf+"/variables?per_page=100&page=1"] = fullPage("variables", 101, func(i int) string {
		return fmt.Sprintf(`{"name":"VAR_%d","value":"x"}`, i)
	})
	gh.responses[envSelf+"/variables?per_page=100&page=2"] =
		`{"total_count":101,"variables":[{"name":"APP_CLIENT_ID","value":"` + envClientID + `"}]}`
	gh.responses[envSelf+"/secrets?per_page=100&page=1"] = fullPage("secrets", 101, func(i int) string {
		return fmt.Sprintf(`{"name":"SECRET_%d"}`, i)
	})
	gh.responses[envSelf+"/secrets?per_page=100&page=2"] = `{"total_count":101,"secrets":[{"name":"APP_PRIVATE_KEY"}]}`
	changes, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
	if err != nil {
		t.Fatalf("SettingsDiff() error = %v", err)
	}
	if len(changes) != 0 {
		t.Errorf("SettingsDiff() = %v, want none", changes)
	}
}

// A failed call on a later page is an error, never the end of the listing: read
// as absent, it would recreate the environment and reset its protection.
func TestEnvironmentFailureOnALaterPageIsAnError(t *testing.T) {
	for name, page := range map[string]string{
		"environments": envBase + "?per_page=100&page=2",
		"policies":     envSelf + "/deployment-branch-policies?per_page=100&page=2",
	} {
		t.Run(name, func(t *testing.T) {
			gh := environmentGH(t)
			gh.responses[envBase+"?per_page=100&page=1"] = fullPage("environments", 101, otherEnvironments)
			gh.responses[envBase+"?per_page=100&page=2"] = `{"total_count":101,"environments":[{"name":"gt-bot",
			  "deployment_branch_policy":{"protected_branches":false,"custom_branch_policies":true}}]}`
			gh.responses[envSelf+"/deployment-branch-policies?per_page=100&page=1"] = fullPage("branch_policies", 101, func(i int) string {
				return fmt.Sprintf(`{"id":%d,"name":"main","type":"branch"}`, 7+i)
			})
			gh.errors[page] = errors.New("gh: HTTP 502")
			if _, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo"); err == nil {
				t.Error("SettingsDiff() error = nil, want the failed page reported")
			}
			if err := repogov.SettingsApply(context.Background(), gh, appSpec(), "pedromvgomes", "demo"); err == nil {
				t.Error("SettingsApply() error = nil, want the failed page reported")
			}
			if w := writes(gh, envSelf); len(w) != 0 {
				t.Errorf("environment writes after a failed listing = %v, want none", w)
			}
		})
	}
}

// customPoliciesGH refuses to list deployment policies until an environment PUT
// turns custom policies on, the most GitHub can be expected to do for an
// environment that allows every branch.
type customPoliciesGH struct {
	*fakeGH
	listing string // the error key removed by the PUT
}

func (g *customPoliciesGH) Run(ctx context.Context, args ...string) ([]byte, error) {
	return g.RunWithInput(ctx, nil, args...)
}

func (g *customPoliciesGH) RunWithInput(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	out, err := g.fakeGH.RunWithInput(ctx, stdin, args...)
	if strings.Contains(strings.Join(args, " "), "--method PUT "+envSelf) {
		delete(g.errors, g.listing)
	}
	return out, err
}

// unrestrictedGH holds an auto-merge environment that allows every branch and
// whose policy listing fails until the environment is restricted.
func unrestrictedGH(t *testing.T) *customPoliciesGH {
	t.Helper()
	gh := environmentGH(t)
	gh.responses[envBase+"?per_page=100&page=1"] = `{"environments":[{"name":"gt-bot",
	  "deployment_branch_policy":null}]}`
	gh.responses[envSelf+"/secrets"] = `{"secrets":[]}`
	listing := envSelf + "/deployment-branch-policies?per_page"
	gh.errors[listing] = errors.New("gh: HTTP 404")
	return &customPoliciesGH{fakeGH: gh, listing: listing}
}

func callIndex(gh *fakeGH, substr string) int {
	for i, c := range gh.calls {
		if strings.Contains(c, substr) {
			return i
		}
	}
	return -1
}

// An environment allowing every branch is restricted even when its policies
// cannot be listed before it is: they are read only once custom policies are on.
func TestEnvironmentUnrestrictedIsConvergedWhenItsPoliciesCannotBeListed(t *testing.T) {
	gh := unrestrictedGH(t)
	changes, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
	if err != nil {
		t.Fatalf("SettingsDiff() error = %v", err)
	}
	if _, ok := envChange(changes, "deployment branches"); !ok {
		t.Errorf("changes = %v, want the unrestricted branches reported", changes)
	}
	if c, ok := envChange(changes, "branch policies"); ok {
		t.Errorf("changes report unread policies: %v", c)
	}
	gh.calls = nil
	if err := repogov.SettingsApply(context.Background(), gh, appSpec(), "pedromvgomes", "demo"); err != nil {
		t.Fatalf("SettingsApply() error = %v", err)
	}
	put := callIndex(gh.fakeGH, "--method PUT "+envSelf)
	list := callIndex(gh.fakeGH, envSelf+"/deployment-branch-policies?per_page")
	if put < 0 {
		t.Fatal("no environment PUT")
	}
	if list < put {
		t.Errorf("policies listed at call %d, want after the PUT at call %d", list, put)
	}
	if w := writes(gh.fakeGH, "--method POST "+envSelf+"/deployment-branch-policies"); len(w) != 0 {
		t.Errorf("branch policy POSTs = %v, want none: main is listed after the PUT", w)
	}
}

// Policies kept from an earlier custom configuration come back into force with
// the PUT, so any admitting another branch is deleted.
func TestEnvironmentApplyRemovesStalePoliciesOfAnUnrestrictedEnvironment(t *testing.T) {
	gh := unrestrictedGH(t)
	gh.responses[envSelf+"/deployment-branch-policies"] = `{"branch_policies":[
	  {"id":7,"name":"main","type":"branch"},{"id":8,"name":"release/*","type":"branch"}]}`
	if err := repogov.SettingsApply(context.Background(), gh, appSpec(), "pedromvgomes", "demo"); err != nil {
		t.Fatalf("SettingsApply() error = %v", err)
	}
	if w := writes(gh.fakeGH, "--method DELETE "+envSelf+"/deployment-branch-policies/8"); len(w) != 1 {
		t.Errorf("deletes of the stale policy = %v, want one", w)
	}
	if w := writes(gh.fakeGH, "--method DELETE "+envSelf+"/deployment-branch-policies/7"); len(w) != 0 {
		t.Errorf("the main policy was deleted: %v", w)
	}
}

// A restricted environment's policies are read with the environment, and apply
// writes nothing to the environment itself.
func TestEnvironmentRestrictedPoliciesAreReadWithTheEnvironment(t *testing.T) {
	gh := environmentGH(t)
	gh.responses[envSelf+"/deployment-branch-policies"] = `{"branch_policies":[
	  {"id":7,"name":"main","type":"branch"},{"id":8,"name":"release/*","type":"branch"}]}`
	changes, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
	if err != nil {
		t.Fatalf("SettingsDiff() error = %v", err)
	}
	c, ok := envChange(changes, "branch policies")
	if !ok || c.Got != "main, release/*" {
		t.Errorf("changes = %v, want both listed policies reported", changes)
	}
	if err := repogov.SettingsApply(context.Background(), &deletingGH{gh}, appSpec(), "pedromvgomes", "demo"); err != nil {
		t.Fatalf("SettingsApply() error = %v", err)
	}
	if w := writes(gh, "--method PUT "+envSelf); len(w) != 0 {
		t.Errorf("environment PUTs = %v, want none", w)
	}
	if w := writes(gh, "--method DELETE "+envSelf+"/deployment-branch-policies/8"); len(w) != 1 {
		t.Errorf("deletes of the extra policy = %v, want one", w)
	}
}

// A restricted environment with no deployment policies at all is reported as
// having none, not as an empty list.
func TestEnvironmentRestrictedWithoutPoliciesReportsNone(t *testing.T) {
	gh := environmentGH(t)
	gh.responses[envSelf+"/deployment-branch-policies?per_page=100&page=1"] = `{"total_count":0,"branch_policies":[]}`
	changes, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
	if err != nil {
		t.Fatalf("SettingsDiff() error = %v", err)
	}
	c, ok := envChange(changes, "branch policies")
	if !ok || c.Got != "(none)" {
		t.Errorf("changes = %v, want a branch policies change with Got (none)", changes)
	}
}

// An environment with no required reviewers is written without a reviewers key
// (a null there would be read as a request to clear them) and without
// prevent_self_review, which GitHub rejects with a 422 unless a reviewer exists.
func TestEnvironmentApplyOmitsReviewersWhenThereAreNone(t *testing.T) {
	gh := environmentGH(t)
	gh.responses[envBase+"?per_page=100&page=1"] = `{"environments":[{"name":"gt-bot",
	  "deployment_branch_policy":{"protected_branches":true,"custom_branch_policies":false}}]}`
	gh.responses[envSelf+"/secrets"] = `{"secrets":[]}`
	if err := repogov.SettingsApply(context.Background(), gh, appSpec(), "pedromvgomes", "demo"); err != nil {
		t.Fatalf("SettingsApply() error = %v", err)
	}
	put := writes(gh, "--method PUT "+envSelf)
	if len(put) != 1 {
		t.Fatalf("environment PUTs = %v, want one", put)
	}
	for i, c := range gh.calls {
		if c != put[0] {
			continue
		}
		var body map[string]json.RawMessage
		if err := json.Unmarshal(gh.inputs[i], &body); err != nil {
			t.Fatalf("PUT body %s: %v", gh.inputs[i], err)
		}
		if raw, ok := body["reviewers"]; ok {
			t.Errorf("PUT body carries reviewers = %s, want the key omitted", raw)
		}
		if raw, ok := body["prevent_self_review"]; ok {
			t.Errorf("PUT body carries prevent_self_review = %s, want the key omitted", raw)
		}
	}
}

// An unrestricted environment that already holds the private key is refused
// before any environment write: the PUT would put a retained policy back in
// force over the key, and a failure in the deletes that follow would leave it
// there.
func TestEnvironmentApplyRefusesAnUnrestrictedEnvironmentHoldingTheKey(t *testing.T) {
	gh := environmentGH(t)
	gh.responses[envBase+"?per_page=100&page=1"] = `{"environments":[{"name":"gt-bot",
	  "deployment_branch_policy":{"protected_branches":true,"custom_branch_policies":false}}]}`
	err := repogov.SettingsApply(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
	if err == nil || !strings.Contains(err.Error(), "APP_PRIVATE_KEY") {
		t.Fatalf("SettingsApply() error = %v, want one naming APP_PRIVATE_KEY", err)
	}
	if w := writes(gh, envSelf); len(w) != 0 {
		t.Errorf("environment writes = %v, want none", w)
	}
}

// Any secret in an unrestricted environment blocks the switch, not only the
// private key: the switch changes which refs can read every secret in it.
func TestEnvironmentApplyRefusesAnUnrestrictedEnvironmentHoldingAnySecret(t *testing.T) {
	gh := environmentGH(t)
	gh.responses[envBase+"?per_page=100&page=1"] = `{"environments":[{"name":"gt-bot",
	  "deployment_branch_policy":{"protected_branches":true,"custom_branch_policies":false}}]}`
	gh.responses[envSelf+"/secrets"] = `{"secrets":[{"name":"RELEASE_SIGNING_TOKEN"}]}`
	err := repogov.SettingsApply(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
	if err == nil || !strings.Contains(err.Error(), "RELEASE_SIGNING_TOKEN") {
		t.Fatalf("SettingsApply() error = %v, want one naming RELEASE_SIGNING_TOKEN", err)
	}
	if w := writes(gh, envSelf); len(w) != 0 {
		t.Errorf("environment writes = %v, want none", w)
	}
}

// The refusal tells the operator to generate a new key and revoke the old one:
// a key read from an unrestricted environment may have reached a ref it admitted.
func TestEnvironmentApplyRefusalAsksForANewKeyAndRevocation(t *testing.T) {
	gh := environmentGH(t)
	gh.responses[envBase+"?per_page=100&page=1"] = `{"environments":[{"name":"gt-bot",
	  "deployment_branch_policy":{"protected_branches":true,"custom_branch_policies":false}}]}`
	err := repogov.SettingsApply(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
	if err == nil {
		t.Fatal("SettingsApply() error = nil, want a refusal")
	}
	for _, want := range []string{"new App private key", "revoke the old"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to contain %q", err, want)
		}
	}
}

// settings diff reports the blocker, so the switch is not offered as something
// apply can do.
func TestEnvironmentDiffReportsTheBlockedSwitchToCustomPolicies(t *testing.T) {
	gh := environmentGH(t)
	gh.responses[envBase+"?per_page=100&page=1"] = `{"environments":[{"name":"gt-bot",
	  "deployment_branch_policy":{"protected_branches":true,"custom_branch_policies":false}}]}`
	changes, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
	if err != nil {
		t.Fatalf("SettingsDiff() error = %v", err)
	}
	c, ok := envChange(changes, "deployment branches")
	if !ok {
		t.Fatalf("changes = %v, want a deployment branches change", changes)
	}
	if !strings.Contains(c.Got, "APP_PRIVATE_KEY") {
		t.Errorf("Got = %q, want it to name the secret", c.Got)
	}
	if !strings.Contains(c.Want, "deleting") || !strings.Contains(c.Want, "revoke the old") {
		t.Errorf("Want = %q, want the prerequisite", c.Want)
	}
	// The environment still admits every branch, so a key stored now is readable
	// from all of them: no change offers the command that stores it.
	for _, c := range changes {
		if strings.Contains(c.Want, "gh secret set") {
			t.Errorf("%s: Want = %q, want no key command while the environment is unrestricted", c.Field, c.Want)
		}
	}
}

// A key held by an environment whose policies admit more than the spec's branch
// was readable from those refs, so the policy drift asks for a new key once
// apply has removed them.
func TestEnvironmentDiffAsksToRotateAKeyReadableFromAnotherPolicy(t *testing.T) {
	for _, tc := range []struct {
		name     string
		policies string
		secrets  string
		rotate   bool
	}{
		{
			name:     "key held with a stray policy",
			policies: `[{"id":7,"name":"main","type":"branch"},{"id":8,"name":"release/*","type":"branch"}]`,
			secrets:  `[{"name":"APP_PRIVATE_KEY"}]`,
			rotate:   true,
		},
		{
			name:     "no key with a stray policy",
			policies: `[{"id":7,"name":"main","type":"branch"},{"id":8,"name":"release/*","type":"branch"}]`,
			secrets:  `[]`,
		},
		{
			name:     "key held with a duplicate policy for the branch",
			policies: `[{"id":7,"name":"main","type":"branch"},{"id":8,"name":"main","type":"branch"}]`,
			secrets:  `[{"name":"APP_PRIVATE_KEY"}]`,
		},
		{
			name:     "key held with no policy at all",
			policies: `[]`,
			secrets:  `[{"name":"APP_PRIVATE_KEY"}]`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gh := environmentGH(t)
			gh.responses[envSelf+"/deployment-branch-policies"] = `{"branch_policies":` + tc.policies + `}`
			gh.responses[envSelf+"/secrets"] = `{"secrets":` + tc.secrets + `}`
			changes, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
			if err != nil {
				t.Fatalf("SettingsDiff() error = %v", err)
			}
			c, ok := envChange(changes, "branch policies")
			if !ok {
				t.Fatalf("changes = %v, want a branch policies change", changes)
			}
			if got := strings.Contains(c.Want, "readable from"); got != tc.rotate {
				t.Errorf("Want = %q, rotation asked = %t, want %t", c.Want, got, tc.rotate)
			}
			if !tc.rotate {
				if c.Want != "main" {
					t.Errorf("Want = %q, want main alone", c.Want)
				}
				return
			}
			for _, want := range []string{"readable from release/*", "store a new App private key", "revoke the old one"} {
				if !strings.Contains(c.Want, want) {
					t.Errorf("Want = %q, want it to contain %q", c.Want, want)
				}
			}
			if strings.Contains(c.Want, "readable from main") {
				t.Errorf("Want = %q, names the spec's own branch policy as a stray", c.Want)
			}
		})
	}
}

// A listing whose first page is full and already holds total_count entries is
// complete: no further page is requested.
func TestEnvironmentListingStopsOnceTotalCountIsSeen(t *testing.T) {
	gh := environmentGH(t)
	gh.responses[envBase+"?per_page=100&page=1"] = fullPage("environments", 100, func(i int) string {
		if i == 0 {
			return `{"name":"gt-bot",
			  "deployment_branch_policy":{"protected_branches":false,"custom_branch_policies":true}}`
		}
		return otherEnvironments(i)
	})
	// Page 1 holds no match for the policies listing's visitor, so it is read to
	// the end by total_count alone.
	gh.responses[envSelf+"/deployment-branch-policies?per_page=100&page=1"] = fullPage("branch_policies", 100, func(i int) string {
		return fmt.Sprintf(`{"id":%d,"name":"v%d","type":"tag"}`, 100+i, i)
	})
	if _, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo"); err != nil {
		t.Fatalf("SettingsDiff() error = %v", err)
	}
	if i := callIndex(gh, envSelf+"/deployment-branch-policies?per_page=100&page=2"); i >= 0 {
		t.Errorf("policies page 2 requested: %s", gh.calls[i])
	}
}

// trunkDefaultGH is environmentGH with the repository's default branch switched
// to trunk while the spec still protects main.
func trunkDefaultGH(t *testing.T) *fakeGH {
	t.Helper()
	gh := environmentGH(t)
	gh.responses["repos/pedromvgomes/demo"] = strings.Replace(compliantRepoJSON,
		`"allow_squash_merge": true,`, `"allow_squash_merge": true, "default_branch": "trunk",`, 1)
	return gh
}

// Each case's environment drifts from main on its own, so its policy entry
// appears with the default left at main; under the mismatch it is withheld, as
// it assumes main is the branch to admit.
func TestEnvironmentDiffReportsADefaultBranchOtherThanTheSpecBranch(t *testing.T) {
	for _, tc := range []struct {
		name  string
		drift string // the policy entry the environment produces without a mismatch
		setup func(gh *fakeGH)
	}{
		{
			name:  "restricted to another branch",
			drift: "branch policies",
			setup: func(gh *fakeGH) {
				gh.responses[envSelf+"/deployment-branch-policies"] = `{"branch_policies":[{"id":7,"name":"release","type":"branch"}]}`
			},
		},
		{
			name:  "unrestricted without secrets",
			drift: "deployment branches",
			setup: func(gh *fakeGH) {
				gh.responses[envBase+"?per_page=100&page=1"] = `{"environments":[{"name":"gt-bot",
				  "deployment_branch_policy":{"protected_branches":true,"custom_branch_policies":false}}]}`
				gh.responses[envSelf+"/secrets"] = `{"secrets":[]}`
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gh := trunkDefaultGH(t)
			tc.setup(gh)
			changes, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
			if err != nil {
				t.Fatalf("SettingsDiff() error = %v", err)
			}
			c, ok := envChange(changes, "environment gt-bot branch")
			if !ok {
				t.Fatalf("changes = %v, want the default-branch mismatch reported", changes)
			}
			if c.Got != "trunk" || !strings.Contains(c.Want, "main") {
				t.Errorf("change = %+v, want main wanted and trunk found", c)
			}
			for _, field := range []string{"deployment branches", "branch policies"} {
				if extra, ok := envChange(changes, field); ok {
					t.Errorf("policy change %+v reported alongside the mismatch", extra)
				}
			}

			aligned := environmentGH(t)
			tc.setup(aligned)
			changes, err = repogov.SettingsDiff(context.Background(), aligned, appSpec(), "pedromvgomes", "demo")
			if err != nil {
				t.Fatalf("SettingsDiff() with the default at main error = %v", err)
			}
			if _, ok := envChange(changes, tc.drift); !ok {
				t.Errorf("changes with the default at main = %v, want a %q change", changes, tc.drift)
			}
		})
	}
}

// An unrestricted environment holding secrets blocks the switch whichever
// branch it is limited to, so the blocker is reported alongside the mismatch,
// naming no branch.
func TestEnvironmentDiffReportsTheBlockedSwitchUnderADefaultBranchMismatch(t *testing.T) {
	gh := trunkDefaultGH(t)
	gh.responses[envBase+"?per_page=100&page=1"] = `{"environments":[{"name":"gt-bot",
	  "deployment_branch_policy":{"protected_branches":true,"custom_branch_policies":false}}]}`
	gh.responses[envSelf+"/secrets"] = `{"secrets":[{"name":"RELEASE_SIGNING_TOKEN"}]}`
	changes, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
	if err != nil {
		t.Fatalf("SettingsDiff() error = %v", err)
	}
	if _, ok := envChange(changes, "environment gt-bot branch"); !ok {
		t.Errorf("changes = %v, want the default-branch mismatch reported", changes)
	}
	c, ok := envChange(changes, "deployment branches")
	if !ok {
		t.Fatalf("changes = %v, want the blocked switch reported", changes)
	}
	if !strings.Contains(c.Got, "RELEASE_SIGNING_TOKEN") {
		t.Errorf("Got = %q, want it to name the secret", c.Got)
	}
	if !strings.Contains(c.Want, "deleting") || !strings.Contains(c.Want, "revoke the old") {
		t.Errorf("Want = %q, want the prerequisite", c.Want)
	}
	if strings.Contains(c.Want, "main") || strings.Contains(c.Want, "trunk") {
		t.Errorf("Want = %q, want no branch named while the mismatch stands", c.Want)
	}
	for _, change := range changes {
		if strings.Contains(change.Want, "gh secret set") {
			t.Errorf("change %+v names the key command while the mismatch stands", change)
		}
	}
}

// Under a mismatch the policies govern nothing diff reports, so they are not
// read, and a failure reading the rest of the environment still names both
// branches.
func TestEnvironmentDiffKeepsTheMismatchWhenTheEnvironmentCannotBeRead(t *testing.T) {
	t.Run("policy listing fails", func(t *testing.T) {
		gh := trunkDefaultGH(t)
		gh.errors[envSelf+"/deployment-branch-policies"] = errors.New("gh: HTTP 502")
		changes, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
		if err != nil {
			t.Fatalf("SettingsDiff() error = %v, want the mismatch reported", err)
		}
		if _, ok := envChange(changes, "environment gt-bot branch"); !ok {
			t.Errorf("changes = %v, want the default-branch mismatch reported", changes)
		}
		if i := callIndex(gh, envSelf+"/deployment-branch-policies"); i >= 0 {
			t.Errorf("policies listed under a mismatch: %s", gh.calls[i])
		}
	})
	t.Run("environment listing fails", func(t *testing.T) {
		gh := trunkDefaultGH(t)
		gh.errors[envBase+"?per_page"] = errors.New("gh: HTTP 502")
		_, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
		if err == nil {
			t.Fatal("SettingsDiff() error = nil, want the failed read reported")
		}
		for _, want := range []string{"main", "trunk", "HTTP 502"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error = %q, want it to contain %q", err, want)
			}
		}
	})
}

// While apply refuses to write the environment, a key stored there is readable
// from whatever branches it admits: every branch when it is unrestricted, and
// whatever its unread policies name when it is restricted. Diff names the
// prerequisite instead of the command.
func TestEnvironmentDiffWithholdsTheKeyCommandUnderADefaultBranchMismatch(t *testing.T) {
	for name, setup := range map[string]func(gh *fakeGH){
		"absent": func(gh *fakeGH) {
			gh.responses[envBase+"?per_page=100&page=1"] = `{"environments":[]}`
		},
		"unrestricted without secrets": func(gh *fakeGH) {
			gh.responses[envBase+"?per_page=100&page=1"] = `{"environments":[{"name":"gt-bot",
			  "deployment_branch_policy":{"protected_branches":true,"custom_branch_policies":false}}]}`
			gh.responses[envSelf+"/secrets"] = `{"secrets":[]}`
		},
		"restricted with a stray policy": func(gh *fakeGH) {
			gh.responses[envBase+"?per_page=100&page=1"] = `{"environments":[{"name":"gt-bot",
			  "deployment_branch_policy":{"protected_branches":false,"custom_branch_policies":true}}]}`
			gh.responses[envSelf+"/deployment-branch-policies"] = `{"branch_policies":[{"id":9,"name":"release/*","type":"branch"}]}`
			gh.responses[envSelf+"/secrets"] = `{"secrets":[]}`
		},
	} {
		t.Run(name, func(t *testing.T) {
			gh := trunkDefaultGH(t)
			setup(gh)
			changes, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
			if err != nil {
				t.Fatalf("SettingsDiff() error = %v", err)
			}
			c, ok := envChange(changes, "secret APP_PRIVATE_KEY")
			if !ok {
				t.Fatalf("changes = %v, want the missing key reported", changes)
			}
			if strings.Contains(c.Want, "gh secret set") {
				t.Errorf("Want = %q, want the prerequisite rather than the command", c.Want)
			}
			for _, want := range []string{"default-branch mismatch is resolved", "limited the environment to one branch"} {
				if !strings.Contains(c.Want, want) {
					t.Errorf("Want = %q, want it to contain %q", c.Want, want)
				}
			}
			if c.Got != "(unset)" {
				t.Errorf("Got = %q, want (unset)", c.Got)
			}
		})
	}
}

func TestEnvironmentApplyRefusesADefaultBranchOtherThanTheSpecBranch(t *testing.T) {
	gh := trunkDefaultGH(t)
	gh.responses[envBase+"?per_page=100&page=1"] = `{"environments":[]}`
	err := repogov.SettingsApply(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
	if err == nil {
		t.Fatal("SettingsApply() succeeded, want a refusal naming both branches")
	}
	if !strings.Contains(err.Error(), "main") || !strings.Contains(err.Error(), "trunk") {
		t.Errorf("error = %v, want both branches named", err)
	}
	if w := writes(gh, envBase); len(w) != 0 {
		t.Errorf("environment writes on a default-branch mismatch = %v, want none", w)
	}
	// The trailing space keeps the environment's own PATCH paths, which extend
	// the repository path, out of the match.
	if i := callIndex(gh, "--method PATCH repos/pedromvgomes/demo "); i >= 0 {
		t.Errorf("merge settings written before the refusal: %s", gh.calls[i])
	}
	for _, path := range []string{"repos/pedromvgomes/demo/rulesets", "/protection"} {
		if w := writes(gh, path); len(w) != 0 {
			t.Errorf("protection writes on a default-branch mismatch = %v, want none", w)
		}
	}
}

// trunkSpecGH holds a restricted environment admitting main alone while both
// the spec's branch and the repository's default branch are trunk.
func trunkSpecGH(t *testing.T) (*fakeGH, repospec.Spec) {
	t.Helper()
	gh := trunkDefaultGH(t)
	spec := appSpec()
	spec.Settings.BranchProtection.Branch = "trunk"
	return gh, spec
}

// The environment loses its main policy before the ruleset moves off main, so
// main is never admitted to the key without gt's protection, and a failed
// delete stops apply before any protection is written.
func TestEnvironmentApplyNarrowsPoliciesBeforeTheRulesetMoves(t *testing.T) {
	t.Run("delete fails", func(t *testing.T) {
		gh, spec := trunkSpecGH(t)
		gh.errors["--method DELETE "+envSelf+"/deployment-branch-policies/7"] = errors.New("gh: HTTP 502")
		if err := repogov.SettingsApply(context.Background(), gh, spec, "pedromvgomes", "demo"); err == nil {
			t.Fatal("SettingsApply() error = nil, want the failed delete reported")
		}
		if w := writes(gh, "repos/pedromvgomes/demo/rulesets"); len(w) != 0 {
			t.Errorf("ruleset writes after a failed policy delete = %v, want none", w)
		}
	})
	t.Run("delete succeeds", func(t *testing.T) {
		fake, spec := trunkSpecGH(t)
		gh := &deletingGH{fake}
		if err := repogov.SettingsApply(context.Background(), gh, spec, "pedromvgomes", "demo"); err != nil {
			t.Fatalf("SettingsApply() error = %v", err)
		}
		deleteMain := "--method DELETE " + envSelf + "/deployment-branch-policies/7"
		if n := len(writes(fake, deleteMain)); n != 1 {
			t.Errorf("main policy deleted %d times, want once", n)
		}
		del := callIndex(fake, deleteMain)
		rulesets := writes(fake, "repos/pedromvgomes/demo/rulesets")
		if del < 0 || len(rulesets) == 0 {
			t.Fatalf("policy delete at %d, ruleset writes %v, want both", del, rulesets)
		}
		ruleset := callIndex(fake, rulesets[0])
		if del > ruleset {
			t.Errorf("main policy deleted at call %d, after the ruleset write at call %d", del, ruleset)
		}
		added := false
		for i := ruleset + 1; i < len(fake.calls); i++ {
			if strings.Contains(fake.calls[i], "--method POST "+envSelf+"/deployment-branch-policies") &&
				strings.Contains(string(fake.inputs[i]), `"trunk"`) {
				added = true
			}
		}
		if !added {
			t.Errorf("calls = %v, want a trunk policy added after the ruleset write", fake.calls)
		}
	})
}

// Narrowing the policies before the ruleset write needs only the environment
// and its policies; the variables and secrets are read once, by the write that
// follows the ruleset.
func TestEnvironmentApplyNarrowsWithoutReadingVariablesOrSecrets(t *testing.T) {
	fake, spec := trunkSpecGH(t)
	if err := repogov.SettingsApply(context.Background(), &deletingGH{fake}, spec, "pedromvgomes", "demo"); err != nil {
		t.Fatalf("SettingsApply() error = %v", err)
	}
	rulesets := writes(fake, "repos/pedromvgomes/demo/rulesets")
	if len(rulesets) == 0 {
		t.Fatal("no ruleset write")
	}
	ruleset := callIndex(fake, rulesets[0])
	for _, c := range fake.calls[:ruleset] {
		if strings.Contains(c, envSelf+"/variables") || strings.Contains(c, envSelf+"/secrets") {
			t.Errorf("read before the ruleset write: %s", c)
		}
	}
}

// The key's command is offered only once the environment admits the protected
// branch alone; in any other state a key stored now is readable from whatever
// else the environment admits, so diff names the prerequisite.
func TestEnvironmentDiffOffersTheKeyCommandOnlyOnceConverged(t *testing.T) {
	for _, tc := range []struct {
		name    string
		setup   func(gh *fakeGH)
		command bool
	}{
		{
			name: "absent",
			setup: func(gh *fakeGH) {
				gh.responses[envBase+"?per_page=100&page=1"] = `{"environments":[]}`
			},
		},
		{
			name: "unrestricted",
			setup: func(gh *fakeGH) {
				gh.responses[envBase+"?per_page=100&page=1"] = `{"environments":[{"name":"gt-bot",
				  "deployment_branch_policy":{"protected_branches":true,"custom_branch_policies":false}}]}`
			},
		},
		{
			name: "restricted with a stray policy",
			setup: func(gh *fakeGH) {
				gh.responses[envSelf+"/deployment-branch-policies"] = `{"branch_policies":[
				  {"id":7,"name":"main","type":"branch"},{"id":8,"name":"release/*","type":"branch"}]}`
			},
		},
		{name: "converged", setup: func(*fakeGH) {}, command: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gh := environmentGH(t)
			gh.responses[envSelf+"/secrets"] = `{"secrets":[]}`
			tc.setup(gh)
			changes, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
			if err != nil {
				t.Fatalf("SettingsDiff() error = %v", err)
			}
			c, ok := envChange(changes, "secret APP_PRIVATE_KEY")
			if !ok {
				t.Fatalf("changes = %v, want the missing key reported", changes)
			}
			if got := strings.Contains(c.Want, "gh secret set"); got != tc.command {
				t.Errorf("Want = %q, command offered = %t, want %t", c.Want, got, tc.command)
			}
			if !tc.command && !strings.Contains(c.Want, "limited the environment to main alone") {
				t.Errorf("Want = %q, want the prerequisite naming main", c.Want)
			}
		})
	}
}

// postedPolicy reports whether a deployment branch policy for branch was added.
func postedPolicy(gh *fakeGH, branch string) bool {
	for i, c := range gh.calls {
		if strings.Contains(c, "--method POST "+envSelf+"/deployment-branch-policies") &&
			strings.Contains(string(gh.inputs[i]), `"`+branch+`"`) {
			return true
		}
	}
	return false
}

// The environment is converged before the Lydite relay is written: by then the
// old branch's policy is gone, and a relay failure ahead of the environment
// would leave it admitting no branch at all.
func TestEnvironmentApplyAddsTheBranchPolicyBeforeTheLyditeRelay(t *testing.T) {
	fake, spec := trunkSpecGH(t)
	fake.responses["repos/pedromvgomes/demo/actions/variables"] = lyditeRelayVarJSON("https://stale.example.org")
	fake.errors["--method PATCH repos/pedromvgomes/demo/actions/variables/"+repogov.LyditeRelayVar] = errors.New("rate limited")
	err := repogov.SettingsApply(context.Background(), &deletingGH{fake}, spec, "pedromvgomes", "demo")
	if err == nil || !strings.Contains(err.Error(), "rate limited") {
		t.Fatalf("SettingsApply() error = %v, want the relay failure", err)
	}
	if !postedPolicy(fake, "trunk") {
		t.Errorf("calls = %v, want a trunk policy added before the relay failed", fake.calls)
	}
}

// A narrowed environment gets its branch policy before its variables and
// secrets are read, so a failed read does not leave it admitting no branch.
func TestEnvironmentApplyAddsTheBranchPolicyBeforeReadingVariables(t *testing.T) {
	fake, spec := trunkSpecGH(t)
	fake.errors[envSelf+"/variables?per_page"] = errors.New("gh: HTTP 502")
	if err := repogov.SettingsApply(context.Background(), &deletingGH{fake}, spec, "pedromvgomes", "demo"); err == nil {
		t.Fatal("SettingsApply() error = nil, want the failed variables listing reported")
	}
	if !postedPolicy(fake, "trunk") {
		t.Errorf("calls = %v, want a trunk policy added before the variables listing", fake.calls)
	}
}

// A listing stops paging at the page holding the entry it looks for, however
// many entries total_count says remain.
func TestEnvironmentListingStopsAtTheMatchingEntry(t *testing.T) {
	t.Run("environments", func(t *testing.T) {
		gh := environmentGH(t)
		gh.responses[envBase+"?per_page=100&page=1"] = fullPage("environments", 101, func(i int) string {
			if i == 0 {
				return `{"name":"gt-bot",
				  "deployment_branch_policy":{"protected_branches":false,"custom_branch_policies":true}}`
			}
			return otherEnvironments(i)
		})
		changes, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
		if err != nil {
			t.Fatalf("SettingsDiff() error = %v", err)
		}
		if callIndex(gh, envBase+"?per_page=100&page=1") < 0 {
			t.Errorf("calls = %v, want environments page 1 requested", gh.calls)
		}
		if i := callIndex(gh, envBase+"?per_page=100&page=2"); i >= 0 {
			t.Errorf("environments page 2 requested after the match: %s", gh.calls[i])
		}
		for _, c := range changes {
			if c.Field == "environment "+repospec.AutoMergeEnvironment && c.Got == "(absent)" {
				t.Errorf("changes = %v, want the environment on page 1 found", changes)
			}
		}
	})
	t.Run("variables", func(t *testing.T) {
		gh := environmentGH(t)
		gh.responses[envSelf+"/variables?per_page=100&page=1"] = fullPage("variables", 101, func(i int) string {
			if i == 0 {
				return `{"name":"APP_CLIENT_ID","value":"` + envClientID + `"}`
			}
			return fmt.Sprintf(`{"name":"VAR_%d","value":"x"}`, i)
		})
		changes, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
		if err != nil {
			t.Fatalf("SettingsDiff() error = %v", err)
		}
		if callIndex(gh, envSelf+"/variables?per_page=100&page=1") < 0 {
			t.Errorf("calls = %v, want variables page 1 requested", gh.calls)
		}
		if i := callIndex(gh, envSelf+"/variables?per_page=100&page=2"); i >= 0 {
			t.Errorf("variables page 2 requested after the match: %s", gh.calls[i])
		}
		if c, ok := envChange(changes, "environment gt-bot variable APP_CLIENT_ID"); ok {
			t.Errorf("change = %v, want the client id on page 1 found", c)
		}
	})
}

// A rejected client-id write does not stop the Lydite relay from being written,
// and both failures are returned.
func TestEnvironmentApplyWritesTheLyditeRelayWhenTheClientIDWriteFails(t *testing.T) {
	gh := environmentGH(t)
	gh.responses[envSelf+"/variables"] = `{"variables":[{"name":"APP_CLIENT_ID","value":"Iv-stale"}]}`
	gh.errors["--method PATCH "+envSelf+"/variables/"+repogov.AutoMergeClientIDVar] = errors.New("client id rejected")
	gh.responses["repos/pedromvgomes/demo/actions/variables"] = lyditeRelayVarJSON("https://stale.example.org")
	gh.errors["--method PATCH repos/pedromvgomes/demo/actions/variables/"+repogov.LyditeRelayVar] = errors.New("relay rate limited")
	err := repogov.SettingsApply(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
	if err == nil {
		t.Fatal("SettingsApply() error = nil, want both failures")
	}
	for _, want := range []string{"client id rejected", "relay rate limited"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to contain %q", err, want)
		}
	}
	if w := writes(gh, "--method PATCH repos/pedromvgomes/demo/actions/variables/"+repogov.LyditeRelayVar); len(w) != 1 {
		t.Errorf("relay PATCHes = %v, want one after the failed client-id write", w)
	}
}

// A failed delete of a superseded ruleset comes after the environment holds its
// branch policy, so the new branch is not left without one.
func TestSettingsApplyAddsTheBranchPolicyBeforeRemovingSupersededRulesets(t *testing.T) {
	fake, spec := trunkSpecGH(t)
	fake.responses["repos/pedromvgomes/demo/rulesets"] = rulesetListJSON(repogov.RulesetName, "trunk protection")
	fake.responses["repos/pedromvgomes/demo/rulesets/101"] = `{"id":101,"name":"trunk protection","target":"branch","enforcement":"active","rules":[{"type":"deletion"}]}`
	fake.errors["--method DELETE repos/pedromvgomes/demo/rulesets/101"] = errors.New("ruleset delete refused")
	err := repogov.SettingsApply(context.Background(), &deletingGH{fake}, spec, "pedromvgomes", "demo")
	if err == nil || !strings.Contains(err.Error(), "ruleset delete refused") {
		t.Fatalf("SettingsApply() error = %v, want the failed ruleset delete", err)
	}
	policy, del := -1, -1
	for i, c := range fake.calls {
		switch {
		case strings.Contains(c, "--method POST "+envSelf+"/deployment-branch-policies") &&
			strings.Contains(string(fake.inputs[i]), `"trunk"`):
			policy = i
		case strings.Contains(c, "--method DELETE repos/pedromvgomes/demo/rulesets/101"):
			del = i
		}
	}
	if policy < 0 || del < 0 || policy > del {
		t.Errorf("calls = %v, want the trunk policy POST (index %d) before the ruleset DELETE (index %d)", fake.calls, policy, del)
	}
}

// A failed delete of a superseded ruleset is returned alongside a failed
// environment write, neither hiding the other.
func TestSettingsApplyReturnsBothASupersededRulesetAndAnEnvironmentFailure(t *testing.T) {
	gh := environmentGH(t)
	gh.responses["repos/pedromvgomes/demo/rulesets"] = rulesetListJSON(repogov.RulesetName, "main protection")
	gh.responses["repos/pedromvgomes/demo/rulesets/101"] = `{"id":101,"name":"main protection","target":"branch","enforcement":"active","rules":[{"type":"deletion"}]}`
	gh.errors["--method DELETE repos/pedromvgomes/demo/rulesets/101"] = errors.New("ruleset delete refused")
	gh.responses[envSelf+"/variables"] = `{"variables":[{"name":"APP_CLIENT_ID","value":"Iv-stale"}]}`
	gh.errors["--method PATCH "+envSelf+"/variables/"+repogov.AutoMergeClientIDVar] = errors.New("client id rejected")
	err := repogov.SettingsApply(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
	if err == nil {
		t.Fatal("SettingsApply() error = nil, want both failures")
	}
	for _, want := range []string{"client id rejected", "ruleset delete refused"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to contain %q", err, want)
		}
	}
}

// On a plan without rulesets a failed merge-settings write is returned, and
// nothing after it is written.
func TestSettingsApplyReturnsAFailedMergeSettingsWriteWithoutRulesets(t *testing.T) {
	gh := &fakeGH{
		responses: map[string]string{
			"repos/pedromvgomes/demo":                   compliantRepoJSON,
			"repos/pedromvgomes/demo/actions/variables": lyditeRelayVarJSON("https://stale.example.org"),
		},
		errors: map[string]error{
			"rulesets": errPlanLimit{},
			"--method PATCH repos/pedromvgomes/demo -F": errors.New("gh: HTTP 502"),
		},
	}
	err := repogov.SettingsApply(context.Background(), gh, repospec.Default(), "pedromvgomes", "demo")
	if err == nil || !strings.Contains(err.Error(), "HTTP 502") {
		t.Fatalf("SettingsApply() error = %v, want the failed merge-settings write", err)
	}
	if w := writes(gh, "actions/variables"); len(w) != 0 {
		t.Errorf("relay writes after a failed merge-settings write = %v, want none", w)
	}
}

func TestGTBotAppBypassIsDiffedAndApplied(t *testing.T) {
	spec := appSpec()
	gh := environmentGH(t)
	gh.responses["repos/pedromvgomes/demo/rulesets/100"] = compliantRulesetJSON(t)
	changes, err := repogov.SettingsDiff(context.Background(), gh, spec, "pedromvgomes", "demo")
	if err != nil {
		t.Fatalf("SettingsDiff() error = %v", err)
	}
	found := false
	for _, c := range changes {
		if c.Field == "ruleset.bypass.gt_bot_app" && c.Want == "pull_request" && c.Got == "none" {
			found = true
		}
	}
	if !found {
		t.Fatalf("changes = %v, want the gt-bot bypass reported missing", changes)
	}
	if err := repogov.SettingsApply(context.Background(), gh, spec, "pedromvgomes", "demo"); err != nil {
		t.Fatalf("SettingsApply() error = %v", err)
	}
	for i, c := range gh.calls {
		if strings.Contains(c, "--method PUT repos/pedromvgomes/demo/rulesets/100") {
			if got := string(gh.inputs[i]); !strings.Contains(got, `"actor_id":4242`) || !strings.Contains(got, `"actor_type":"Integration"`) {
				t.Errorf("ruleset PUT = %s, want the gt-bot Integration bypass actor", got)
			}
			return
		}
	}
	t.Error("no ruleset PUT")
}

// Apply removes the App's bypass entry whenever auto-merge is off and the id is
// known, so diff reports that removal rather than letting apply revoke it unseen.
func TestGTBotAppBypassRemovalIsDiffedWhenAutoMergeIsOff(t *testing.T) {
	spec := appSpec()
	spec.DependabotAutoMerge.Enabled = false
	changes, err := repogov.SettingsDiff(context.Background(), environmentGH(t), spec, "pedromvgomes", "demo")
	if err != nil {
		t.Fatalf("SettingsDiff() error = %v", err)
	}
	for _, c := range changes {
		if c.Field == "ruleset.bypass.gt_bot_app" && c.Want == "none" && c.Got == "pull_request" {
			return
		}
	}
	t.Errorf("changes = %v, want the App's bypass removal reported", changes)
}

package tests

import (
	"context"
	"strings"
	"testing"

	"github.com/pedromvgomes/gt/v3/internal/repogov"
)

// A private repository on a free plan has no rulesets and no environments with
// branch policies. With github_app on, settings apply on that plan skips the
// auto-merge environment the way it skips branch protection: it never sends the
// environment PUT, returns no error, and settings diff reports no environment
// change it could never converge.
func TestSettingsSkipsTheAutoMergeEnvironmentWithoutRulesets(t *testing.T) {
	gh := &fakeGH{
		responses: map[string]string{
			"repos/pedromvgomes/demo":                   compliantRepoJSON,
			"repos/pedromvgomes/demo/actions/variables": lyditeRelayVarJSON(repogov.LyditeRelayValue),
			envBase + "?per_page=100":                   `{"total_count":0,"environments":[]}`,
		},
		errors: map[string]error{
			"rulesets":   errPlanLimit{},
			"protection": errPlanLimit{},
			// GitHub's answer to an environment write the plan does not include.
			"--method PUT " + envSelf: errPlanLimit{},
		},
	}

	if err := repogov.SettingsApply(context.Background(), gh, appSpec(), "pedromvgomes", "demo"); err != nil {
		t.Errorf("SettingsApply() on a plan without rulesets = %v, want nil", err)
	}
	for _, c := range gh.calls {
		if strings.Contains(c, "--method PUT "+envSelf) {
			t.Errorf("SettingsApply() wrote the auto-merge environment on a plan without rulesets: %s", c)
		}
	}

	changes, err := repogov.SettingsDiff(context.Background(), gh, appSpec(), "pedromvgomes", "demo")
	if err != nil {
		t.Fatalf("SettingsDiff() error = %v", err)
	}
	for _, c := range changes {
		if strings.Contains(c.Field, "environment") {
			t.Errorf("SettingsDiff() on a plan without rulesets reports %v, which no apply on this plan can converge", c)
		}
	}
}

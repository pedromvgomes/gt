package cli

import (
	"context"
	"fmt"

	"github.com/pedromvgomes/gt/v3/internal/repogov"
	"github.com/pedromvgomes/gt/v3/internal/repospec"
	"go.vipengele.org/cli/spec"
)

func newRepoSettingsCommand(d Deps) *spec.Command {
	return &spec.Command{
		Name:    "settings",
		Summary: "Diff or apply the GitHub settings gt manages",
		Description: "Branch protection, merge methods and the single required status check.\n" +
			"These cannot be expressed as committed files, so gt drives them through the\n" +
			"GitHub API using your existing gh credentials.",
		Commands: []*spec.Command{
			newRepoSettingsDiffCommand(d),
			newRepoSettingsApplyCommand(d),
		},
	}
}

func newRepoSettingsDiffCommand(d Deps) *spec.Command {
	return &spec.Command{
		Name:    "diff",
		Summary: "Show how live GitHub settings differ from " + repospec.FileName,
		Args:    spec.NoArgs(),
		Run: func(ctx context.Context, inv *spec.Invocation) error {
			govOpts, declared, err := loadSpecContext(ctx, inv, d)
			if err != nil {
				return err
			}
			gh := d.gh()
			changes, err := repogov.SettingsDiff(ctx, gh,
				declared, govOpts.RepoOwner, govOpts.RepoName)
			if err != nil {
				return err
			}
			protected := warnIfRulesetsUnavailable(ctx, inv, gh, govOpts)
			printSettingChanges(inv, changes, govOpts, protected)
			return nil
		},
	}
}

func newRepoSettingsApplyCommand(d Deps) *spec.Command {
	yes := spec.BoolFlag("yes", "skip the confirmation prompt")
	return &spec.Command{
		Name:    "apply",
		Summary: "Push the GitHub settings declared in " + repospec.FileName,
		Args:    spec.NoArgs(),
		Flags:   []spec.Flag{yes},
		Run: func(ctx context.Context, inv *spec.Invocation) error {
			govOpts, declared, err := loadSpecContext(ctx, inv, d)
			if err != nil {
				return err
			}
			gh := d.gh()

			changes, err := repogov.SettingsDiff(ctx, gh, declared, govOpts.RepoOwner, govOpts.RepoName)
			if err != nil {
				return err
			}
			protected := warnIfRulesetsUnavailable(ctx, inv, gh, govOpts)
			printSettingChanges(inv, changes, govOpts, protected)
			if len(changes) == 0 {
				return nil
			}

			// Branch protection is the safety net for a shared branch, so
			// changing it is never silent. No terminal guard here on
			// purpose: inv.Confirm already answers its default, no, without a
			// TTY, so a piped or scripted run declines rather than applying
			// unattended. Automation must say --yes explicitly.
			if !yes.Get(inv) {
				apply, err := inv.Confirm("Apply these settings?", spec.ConfirmOptions{Default: spec.DefaultNo, Flag: "--yes"})
				if err != nil {
					return err
				}
				if !apply {
					inv.Info("Aborted before applying")
					return nil
				}
			}

			if err := repogov.SettingsApply(ctx, gh, declared, govOpts.RepoOwner, govOpts.RepoName); err != nil {
				return err
			}
			inv.Success("Applied settings to %s/%s", govOpts.RepoOwner, govOpts.RepoName)
			return nil
		},
	}
}

// loadSpecContext resolves the repository and its committed spec together,
// which every settings subcommand needs.
func loadSpecContext(ctx context.Context, inv *spec.Invocation, d Deps) (repogov.Options, repospec.Spec, error) {
	govOpts, err := repoOptions(ctx, inv, d, false)
	if err != nil {
		return repogov.Options{}, repospec.Spec{}, err
	}
	declared, err := repospec.Load(govOpts.WorkDir)
	if err != nil {
		return repogov.Options{}, repospec.Spec{}, err
	}
	return govOpts, declared, nil
}

// warnIfRulesetsUnavailable warns when the repository's plan has no rulesets
// and returns whether branch protection is managed. A silent skip would read
// as "protected" when the default branch has no protection at all.
func warnIfRulesetsUnavailable(ctx context.Context, inv *spec.Invocation, gh repogov.GH, opts repogov.Options) bool {
	ok, err := repogov.RulesetsAvailable(ctx, gh, opts.RepoOwner, opts.RepoName)
	if err != nil || ok {
		return true
	}
	inv.Warning("%s/%s is on a plan without rulesets (private repository on a free plan): "+
		"branch protection is NOT applied and the default branch is unprotected. "+
		"Make the repository public or upgrade the plan to enforce it. "+
		"With dependabot_auto_merge.github_app, the auto-merge environment is not created either, "+
		"so the App credentials have no safe home.",
		opts.RepoOwner, opts.RepoName)
	return false
}

func printSettingChanges(inv *spec.Invocation, changes []repogov.SettingChange, opts repogov.Options, protected bool) {
	target := fmt.Sprintf("%s/%s", opts.RepoOwner, opts.RepoName)
	if len(changes) == 0 {
		inv.Info("%s settings already match.", target)
		return
	}
	_, _ = fmt.Fprintf(inv.Env.Stdout, "%s has %d setting(s) to change:\n", target, len(changes))
	for _, c := range changes {
		_, _ = fmt.Fprintf(inv.Env.Stdout, "  %s\n", c)
	}
	if !protected {
		return
	}
	_, _ = fmt.Fprintf(inv.Env.Stdout, "\nBranch protection will require exactly one check: %q\n", repospec.GateCheckJob)
}

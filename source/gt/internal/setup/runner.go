package setup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/pedromvgomes/gt/v3/internal/config"
	"go.vipengele.org/cli/spec"
)

// Plan is the resolved set of templates to run, with variables already
// computed from the repository context.
type Plan struct {
	Templates []config.Template
	Ctx       Context
	// Untrusted marks plans that include templates declared by the cloned
	// repository itself (its committed .gt.yaml) rather than the user's global
	// config. Such plans are not auto-confirmed in non-interactive sessions.
	Untrusted bool
}

// RunOptions controls how Execute behaves.
type RunOptions struct {
	Yes    bool   // skip the confirmation prompt
	Show   bool   // jump straight to the detailed view
	DryRun bool   // print plan, do not execute
	From   string // start with this template (skip earlier ones)
}

// Execute runs the plan, printing it first and (for interactive sessions)
// prompting the user to confirm. On the first non-zero exit it stops and
// returns a directive to resume with `gt setup --from <name>`.
func Execute(ctx context.Context, inv *spec.Invocation, plan Plan, opts RunOptions) error {
	templates, err := templatesFrom(plan.Templates, opts.From)
	if err != nil {
		return err
	}

	if len(templates) == 0 {
		inv.Info("No setup templates apply.")
		return nil
	}

	if opts.Show {
		printDetailed(inv, templates, plan.Ctx.Vars())
	} else {
		printTerse(inv, templates, plan.Ctx.Root)
	}

	if opts.DryRun {
		return nil
	}

	if err := confirmPlan(inv, plan.Untrusted, templates, plan.Ctx.Vars(), opts.Yes); errors.Is(err, errDeclined) {
		inv.Info("Aborted before running setup")
		return nil
	} else if err != nil {
		return err
	}

	for i, t := range templates {
		_, _ = fmt.Fprintf(inv.Env.Stdout, "\n==> [%d/%d] %s\n", i+1, len(templates), t.Name)
		if err := runTemplate(ctx, inv, t, plan.Ctx); err != nil {
			return fmt.Errorf(
				"setup template %q failed: %v\n  resume with: gt setup --from %s",
				t.Name, err, t.Name)
		}
	}
	inv.Success("Setup complete")
	return nil
}

// templatesFrom returns templates starting at the one named from, or all of
// them when from is empty. A name absent from the plan is an error rather than
// an empty run, so a mistyped --from never reports setup as complete.
func templatesFrom(templates []config.Template, from string) ([]config.Template, error) {
	if from == "" {
		return templates, nil
	}
	for i, t := range templates {
		if t.Name == from {
			return templates[i:], nil
		}
	}
	return nil, fmt.Errorf("template %q is not in the resolved plan", from)
}

// errDeclined is confirmPlan's answer when the user says no: not a failure,
// so every entry point reports it and returns nil.
var errDeclined = errors.New("setup declined")

// confirmPlan is the plan-wide gate every entry point applies once before
// running anything; a nil error means run the plan. yes skips it entirely. An
// untrusted plan never runs without a TTY otherwise, and the warning that its
// commands come from the repository is written past --quiet, like the
// question it introduces: it is what tells the user the commands they are
// confirming are not from their own config.
func confirmPlan(inv *spec.Invocation, untrusted bool, templates []config.Template, vars map[string]string, yes bool) error {
	if yes {
		return nil
	}
	if untrusted && !inv.Env.IsTerminal(spec.Stdin) {
		return errors.New(
			"refusing to auto-run repo-declared setup templates without a TTY; re-run with --yes to confirm")
	}
	if untrusted {
		_, _ = fmt.Fprintln(inv.Env.Stderr, inv.Output.Styler(spec.Stderr).Warning(
			"These setup templates are declared by the repository's .gt.yaml and will run shell commands."))
	}
	ok, err := promptConfirm(inv, templates, vars)
	if err != nil {
		return err
	}
	if !ok {
		return errDeclined
	}
	return nil
}

func printTerse(inv *spec.Invocation, templates []config.Template, root string) {
	location := root
	if location == "" {
		location = "(current repo)"
	}
	_, _ = fmt.Fprintf(inv.Env.Stdout, "Will run %d setup template(s) at %s:\n", len(templates), location)
	width := nameWidth(templates)
	for i, t := range templates {
		match := strings.Join(t.Match, ", ")
		if match == "" {
			match = "(explicit)"
		}
		body := "run"
		if t.Script != "" {
			body = "script: " + t.Script
		}
		_, _ = fmt.Fprintf(inv.Env.Stdout, "  %d. %-*s  (match: %s)  %s\n", i+1, width, t.Name, match, body)
	}
}

func printDetailed(inv *spec.Invocation, templates []config.Template, vars map[string]string) {
	_, _ = fmt.Fprintf(inv.Env.Stdout, "Will run %d setup template(s):\n", len(templates))
	for i, t := range templates {
		_, _ = fmt.Fprintf(inv.Env.Stdout, "\n%d. %s\n", i+1, t.Name)
		if len(t.Match) > 0 {
			_, _ = fmt.Fprintf(inv.Env.Stdout, "   match: %s\n", strings.Join(t.Match, ", "))
		}
		if t.Run != "" {
			_, _ = fmt.Fprintln(inv.Env.Stdout, "   run: |")
			for line := range strings.SplitSeq(strings.TrimRight(t.Run, "\n"), "\n") {
				_, _ = fmt.Fprintf(inv.Env.Stdout, "     %s\n", line)
			}
			continue
		}
		resolved := substituteVars(t.Script, vars)
		_, _ = fmt.Fprintf(inv.Env.Stdout, "   script: %s\n", resolved)
		// #nosec G304 -- reads a setup script the user configured gt to run.
		if data, err := os.ReadFile(resolved); err == nil {
			for line := range strings.SplitSeq(strings.TrimRight(string(data), "\n"), "\n") {
				_, _ = fmt.Fprintf(inv.Env.Stdout, "     %s\n", line)
			}
		} else {
			_, _ = fmt.Fprintf(inv.Env.Stdout, "     (could not read: %v)\n", err)
		}
	}
}

func promptConfirm(inv *spec.Invocation, templates []config.Template, vars map[string]string) (bool, error) {
	if !inv.Env.IsTerminal(spec.Stdin) {
		return true, nil
	}
	for {
		answer, err := inv.Prompt("Run these? y/n/d (d = show details)", spec.PromptOptions{Default: "y"})
		if err != nil {
			return false, err
		}
		switch strings.ToLower(strings.TrimSpace(answer)) {
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		case "d", "details":
			printDetailed(inv, templates, vars)
		default:
			inv.Warning("Please answer y, n, or d")
		}
	}
}

func runTemplate(ctx context.Context, inv *spec.Invocation, t config.Template, c Context) error {
	var cmd *exec.Cmd
	switch {
	case strings.TrimSpace(t.Run) != "":
		// `run:` is a shell snippet by definition — that is what the user wrote
		// in their own gt config, and running it is the feature. There is no
		// safer form: refusing a shell here would mean setup templates could not
		// pipe, test or conditionally install anything.
		// #nosec G204 -- runs the setup template the user wrote in their own gt config.
		// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
		cmd = exec.CommandContext(ctx, "sh", "-c", t.Run)
	case strings.TrimSpace(t.Script) != "":
		path := substituteVars(t.Script, c.Vars())
		if path == "" {
			return fmt.Errorf("script path resolved to empty string")
		}
		if _, err := os.Stat(path); err != nil {
			return fmt.Errorf("stat script %s: %w", path, err)
		}
		// #nosec G204 -- runs a setup script from the user's own repository, by their own configuration.
		cmd = exec.CommandContext(ctx, "sh", path)
	default:
		return fmt.Errorf("template has neither run nor script")
	}
	cmd.Stdout = inv.Env.Stdout
	cmd.Stderr = inv.Env.Stderr
	cmd.Env = c.Env()
	if c.WorkDir != "" {
		if _, err := os.Stat(c.WorkDir); err == nil {
			cmd.Dir = c.WorkDir
		} else {
			cmd.Dir = c.Root
		}
	}
	return cmd.Run()
}

func substituteVars(s string, vars map[string]string) string {
	return os.Expand(s, func(key string) string {
		if v, ok := vars[key]; ok {
			return v
		}
		return os.Getenv(key)
	})
}

func nameWidth(templates []config.Template) int {
	w := 0
	for _, t := range templates {
		if len(t.Name) > w {
			w = len(t.Name)
		}
	}
	return w
}

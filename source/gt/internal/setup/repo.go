package setup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/pedromvgomes/gt/v5/internal/config"
	"gopkg.in/yaml.v3"
)

// RepoConfigName is the in-tree, committed file a repository uses to declare
// setup templates that gt runs in its worktrees after clone and after every new
// worktree.
const RepoConfigName = ".gt.yaml"

// LoadRepoTemplates reads <dir>/.gt.yaml and returns the setup templates it
// declares. Templates declared in a repo's own committed .gt.yaml are scoped to
// that repo, so they run unconditionally — their match globs are ignored by the
// callers. Returns nil with no error when the file does not exist.
func LoadRepoTemplates(dir string) ([]config.Template, error) {
	path := filepath.Join(dir, RepoConfigName)
	// #nosec G304 -- reads the repository's own .gt.yaml.
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var doc struct {
		Setup config.Setup `yaml:"setup"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if err := config.ValidateSetup(doc.Setup); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return doc.Setup.Templates, nil
}

// MergeTemplates appends repo-local templates to the matched global templates.
// A repo template with the same name as a global one overrides it in place
// (the global entry keeps its position; its body is replaced). Order is
// preserved: global templates first, then repo templates not already present.
func MergeTemplates(global, repo []config.Template) []config.Template {
	return config.MergeTemplates(global, repo)
}

// BarePlan builds the one setup plan a bare layout runs in each of its
// worktrees: the global templates selected for c.RepoURL, followed by the
// templates the repository commits in its default-branch worktree's .gt.yaml.
// An explicit Names list selects from the global config only, so it leaves the
// repository's templates out.
//
// A plan carrying any repository template is Untrusted as a whole. A
// repository template that reuses a global template's name replaces its body in
// place, so trust decided per template would let a repository shadow a trusted
// name and have its command auto-run.
func BarePlan(ctx context.Context, cfg config.Config, c Context, opts SelectOptions) (Plan, error) {
	templates, err := Select(ctx, cfg, c.RepoURL, opts)
	if err != nil {
		return Plan{}, err
	}
	untrusted := false
	if !opts.NoSetup && len(opts.Names) == 0 {
		repoTemplates, err := LoadRepoTemplates(filepath.Join(c.Root, c.DefaultBranch))
		if err != nil {
			return Plan{}, err
		}
		untrusted = len(repoTemplates) > 0
		templates = MergeTemplates(templates, repoTemplates)
	}
	return Plan{Templates: templates, Ctx: c, Untrusted: untrusted}, nil
}

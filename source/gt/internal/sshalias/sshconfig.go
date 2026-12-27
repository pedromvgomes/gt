package sshalias

import (
	"bufio"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// HostEntry represents a single 'Host <alias>' block from ~/.ssh/config.
type HostEntry struct {
	Alias    string
	Hostname string
	Identity string
}

// ConfigPath is the path to the user's SSH client config. Tests may
// override it; an empty value disables the lookup.
var ConfigPath = defaultConfigPath()

func defaultConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".ssh", "config")
}

// ConfiguredFor returns the Host blocks in ConfigPath whose resolved Hostname
// is target, ignoring case.
func ConfiguredFor(target string) ([]HostEntry, error) {
	entries, err := configured()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(entries, func(e HostEntry) bool {
		return !strings.EqualFold(e.Hostname, target)
	}), nil
}

// configured scans ConfigPath and returns its Host blocks. Wildcard Host
// patterns and Match/Include directives are ignored.
func configured() ([]HostEntry, error) {
	if ConfigPath == "" {
		return nil, nil
	}
	// #nosec G304 -- reads the user's ~/.ssh/config, at a path gt does not take from input.
	f, err := os.Open(ConfigPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = f.Close() }()

	var (
		entries []HostEntry
		current []string
		entry   HostEntry
		inBlock bool
	)
	flush := func() {
		if !inBlock {
			return
		}
		for _, alias := range current {
			if alias == "" || strings.ContainsAny(alias, "*?!") {
				continue
			}
			resolved := strings.ReplaceAll(entry.Hostname, "%h", alias)
			if resolved == "" {
				resolved = alias
			}
			entries = append(entries, HostEntry{
				Alias:    alias,
				Hostname: resolved,
				Identity: entry.Identity,
			})
		}
		inBlock = false
		current = nil
		entry = HostEntry{}
	}

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value := splitSSHConfigLine(line)
		if key == "" {
			continue
		}
		switch strings.ToLower(key) {
		case "host":
			flush()
			current = strings.Fields(value)
			inBlock = true
		case "match", "include":
			// Match-blocks have their own scoping rules and Include can
			// pull in arbitrary files. Closing the current block keeps
			// us from attaching unrelated keywords to it; we don't
			// follow the directive.
			flush()
		case "hostname":
			// The first field, since a comment may follow it.
			if fields := strings.Fields(value); inBlock && entry.Hostname == "" && len(fields) > 0 {
				entry.Hostname = strings.Trim(fields[0], `"`)
			}
		case "identityfile":
			if inBlock && entry.Identity == "" {
				entry.Identity = expandHome(value)
			}
		}
	}
	flush()
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return entries, nil
}

// splitSSHConfigLine splits a config line on the first whitespace or '='
// run. SSH treats both as the keyword/argument separator.
func splitSSHConfigLine(line string) (string, string) {
	idx := strings.IndexAny(line, " \t=")
	if idx < 0 {
		return line, ""
	}
	key := line[:idx]
	rest := strings.TrimLeft(line[idx:], " \t=")
	return key, strings.TrimSpace(rest)
}

func expandHome(p string) string {
	if !strings.HasPrefix(p, "~/") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return filepath.Join(home, p[2:])
}

// Package sshalias maps between a repository's host and the SSH host aliases
// that stand for it, in gt's configuration and in ~/.ssh/config.
package sshalias

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"

	"github.com/pedromvgomes/gt/v5/internal/config"
)

// CanonicalHost reverses the alias maps so a URL like git@github-personal:...
// resolves back to its canonical host (e.g. github.com) for the next lookup.
// Returns the input host unchanged if no mapping points to it.
func CanonicalHost(ssh config.SSH, host string) string {
	if hosts := hostsOf(ssh, host); len(hosts) > 0 {
		return hosts[0]
	}
	return host
}

// hostsOf is every host gt's configuration gives alias to, those of
// host_aliases first, in an order that does not depend on map iteration.
func hostsOf(ssh config.SSH, alias string) []string {
	var shared, users []string
	for host, a := range ssh.HostAliases {
		if strings.TrimSpace(a) == alias {
			shared = append(shared, host)
		}
	}
	for _, hosts := range ssh.UserAliases {
		for host, a := range hosts {
			if strings.TrimSpace(a) == alias {
				users = append(users, host)
			}
		}
	}
	slices.Sort(shared)
	slices.Sort(users)
	return append(shared, users...)
}

// The two forms of an SSH URL, as what precedes the host, the host and the rest.
var (
	urlForm = regexp.MustCompile(`^(ssh://(?:[^/@]*@)?)([^:/]+)([:/].*)$`)
	scpForm = regexp.MustCompile(`^((?:[^:/@]*@)?)([^:/]+)(:/?[^/].*)$`)
)

// URLs returns every URL a match pattern is tested against: repoURL, followed by
// the same URL for each host its own host is an SSH alias of. A pattern written
// for github.com applies to a clone whose origin is git@github-personal:... that
// way. ssh is asked only about a host gt's configuration does not name as an
// alias. When it cannot answer that is an error, because a match skipped in
// silence would hand the repository to another account's profile.
func URLs(ssh config.SSH, repoURL string) ([]string, error) {
	urls := []string{repoURL}
	parts := urlForm.FindStringSubmatch(repoURL)
	if parts == nil {
		parts = scpForm.FindStringSubmatch(repoURL)
	}
	if parts == nil {
		return urls, nil
	}
	hosts := hostsOf(ssh, parts[2])
	if len(hosts) == 0 {
		host, err := configuredHost(parts[2])
		if err != nil {
			return nil, fmt.Errorf("look up %q as an SSH alias (ssh.host_aliases in gt's configuration can name its host): %w", parts[2], err)
		}
		hosts = []string{host}
	}
	for _, host := range hosts {
		if u := parts[1] + host + parts[3]; !slices.Contains(urls, u) {
			urls = append(urls, u)
		}
	}
	return urls, nil
}

// configuredHost is the host ssh connects to for name, which is name itself
// unless ~/.ssh/config says otherwise. ssh answers, because the file's wildcards,
// includes, quoting and order of precedence are its own; -G only prints.
func configuredHost(name string) (string, error) {
	if _, err := os.Stat(ConfigPath); errors.Is(err, os.ErrNotExist) {
		return name, nil
	}
	// #nosec G204 -- an argument list, and "--" keeps a name from being an option.
	out, err := exec.Command("ssh", "-F", ConfigPath, "-G", "--", name).Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			err = errors.New(strings.TrimSpace(string(exit.Stderr)))
		}
		return name, err
	}
	for line := range strings.Lines(string(out)) {
		if host, found := strings.CutPrefix(line, "hostname "); found {
			return strings.TrimSpace(host), nil
		}
	}
	return name, nil
}

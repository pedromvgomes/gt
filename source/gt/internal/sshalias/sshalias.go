// Package sshalias maps between a repository's host and the SSH host aliases
// that stand for it, in gt's configuration and in ~/.ssh/config.
package sshalias

import (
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
		if a == alias {
			shared = append(shared, host)
		}
	}
	for _, hosts := range ssh.UserAliases {
		for host, a := range hosts {
			if a == alias {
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
	scpForm = regexp.MustCompile(`^((?:[^:/@]*@)?)([^:/]+)(:.*)$`)
)

// Resolve returns the SSH alias in repoURL and every URL a match pattern is
// tested against: repoURL, followed by the same URL for each host the alias
// stands for. A pattern written for github.com applies to a clone whose origin is
// git@github-personal:... that way. The alias is empty when the host is none.
func Resolve(ssh config.SSH, repoURL string) (alias string, urls []string) {
	urls = []string{repoURL}
	parts := urlForm.FindStringSubmatch(repoURL)
	if parts == nil {
		parts = scpForm.FindStringSubmatch(repoURL)
	}
	if parts == nil {
		return "", urls
	}
	hosts := hostsOf(ssh, parts[2])
	if host := configuredHost(parts[2]); host != "" {
		hosts = append(hosts, host)
	}
	if len(hosts) == 0 {
		return "", urls
	}
	for _, host := range hosts {
		if u := parts[1] + host + parts[3]; !slices.Contains(urls, u) {
			urls = append(urls, u)
		}
	}
	return parts[2], urls
}

// configuredHost is the host ~/.ssh/config makes name an alias of, or empty. As
// in ssh, the first Hostname given for a name counts. A Hostname below the name
// itself, such as ssh.github.com for github.com, redirects a real host and makes
// no alias of it. A file that cannot be read has no answer: ssh needs the same
// file to reach the alias.
func configuredHost(name string) string {
	entries, _ := configured()
	for _, e := range entries {
		host := strings.ToLower(e.Hostname)
		if e.Alias != name || host == strings.ToLower(name) {
			continue
		}
		if strings.HasSuffix(host, "."+strings.ToLower(name)) {
			return ""
		}
		return host
	}
	return ""
}

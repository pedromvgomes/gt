// Package sshalias maps between a repository's host and the SSH host aliases
// that stand for it, in gt's configuration and in ~/.ssh/config.
package sshalias

import (
	"strings"

	"github.com/pedromvgomes/gt/v5/internal/config"
)

// CanonicalHost reverses the alias maps so a URL like git@github-personal:...
// resolves back to its canonical host (e.g. github.com) for the next lookup.
// Returns the input host unchanged if no mapping points to it.
func CanonicalHost(ssh config.SSH, host string) string {
	for h, alias := range ssh.HostAliases {
		if alias == host {
			return h
		}
	}
	for _, hosts := range ssh.UserAliases {
		for h, alias := range hosts {
			if alias == host {
				return h
			}
		}
	}
	return host
}

// URLs returns repoURL and, when its host is an SSH alias, the same URL with the
// host the alias stands for. A match pattern written for github.com applies to a
// clone whose origin is git@github-personal:..., and one written for the alias
// keeps applying.
func URLs(ssh config.SSH, repoURL string) []string {
	scheme, rest, hasScheme := strings.Cut(repoURL, "://")
	if !hasScheme {
		rest = repoURL
	} else if scheme != "ssh" {
		return []string{repoURL}
	}
	end := strings.IndexAny(rest, ":/")
	if end < 0 || (!hasScheme && rest[end] == '/') { // a local path
		return []string{repoURL}
	}
	start := strings.LastIndex(rest[:end], "@") + 1
	host := rest[start:end]
	canonical := CanonicalHost(ssh, host)
	if canonical == host {
		canonical = configuredHostname(host)
	}
	if canonical == host {
		return []string{repoURL}
	}
	prefix := repoURL[:len(repoURL)-len(rest)]
	return []string{repoURL, prefix + rest[:start] + canonical + rest[end:]}
}

// configuredHostname is the Hostname ~/.ssh/config gives an alias, or host
// itself. A file that cannot be read has no answer: ssh needs the same file to
// reach the alias.
func configuredHostname(host string) string {
	entries, _ := configured()
	for _, e := range entries {
		if e.Alias == host {
			return e.Hostname
		}
	}
	return host
}

// Package sshalias maps between a repository's host and the SSH host aliases
// that stand for it, in gt's configuration and in ~/.ssh/config.
package sshalias

import (
	"context"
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
// git reads all three schemes as ssh, and takes brackets off a host, or off
// host:port in the second form. An IPv6 address fits neither: it is no alias.
var (
	urlForm = regexp.MustCompile(`^((?:git\+ssh|ssh\+git|ssh)://(?:[^/]*@)?\[?)([^:/@\[\]]+)(\]?(?::(\d+))?/.*)$`)
	scpForm = regexp.MustCompile(`^((?:[^:/]*@)?\[?)([^:/@\[\]]+)(\]?:/?[^/].*)$`)
)

// plainDestination is what ssh is asked about. It holds no character a shell acts
// on, nor a "%" that could encode one, because ssh expands the user and the host
// into the commands of a "Match exec".
var plainDestination = regexp.MustCompile(`^([\w.+~@-]*@)?[\w.-]+$`)

// URLs returns every URL a match pattern is tested against: repoURL, followed by
// the same URL for each host its own host is an SSH alias of. A pattern written
// for github.com applies to a clone whose origin is git@github-personal:... that
// way. ssh is asked only about a host gt's configuration does not name as an
// alias. When it cannot answer that is an error, because a match skipped in
// silence would hand the repository to another account's profile.
func URLs(ctx context.Context, ssh config.SSH, repoURL string) ([]string, error) {
	urls := []string{repoURL}
	parts := scpForm.FindStringSubmatch(repoURL)
	var port string
	if parts == nil {
		if parts = urlForm.FindStringSubmatch(repoURL); parts == nil {
			return urls, nil
		}
		port = parts[4]
	}
	hosts := hostsOf(ssh, parts[2])
	if len(hosts) == 0 {
		user := parts[1][strings.LastIndex(parts[1], "/")+1:]
		host, err := configuredHost(ctx, strings.TrimSuffix(user, "[")+parts[2], port)
		if err != nil {
			return nil, fmt.Errorf("look up %q as an SSH alias (ssh.host_aliases in gt's configuration can name its host): %w", parts[2], err)
		}
		if host == "" {
			return urls, nil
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

// configuredHost is the host ssh connects to for a destination, [user@]host, and
// a port, which can be empty: what git starts it with. ssh answers, because the
// wildcards, includes, quoting and order of its configuration are its own rules.
// It connects to nothing, but does run the "Match exec" commands in there, as it
// does for every fetch. The host is empty where there is neither an ssh nor a
// configuration that could hold an alias.
func configuredHost(ctx context.Context, destination, port string) (host string, err error) {
	if !plainDestination.MatchString(destination) {
		return host, errors.New("its user or host has a character that is not passed to ssh")
	}
	// ssh passes over its own configuration in silence when it cannot read it.
	f, err := os.Open(ConfigPath)
	if err == nil {
		_ = f.Close()
	} else if !errors.Is(err, os.ErrNotExist) {
		return host, err
	}
	noConfig := err != nil
	args := []string{"-G", "--", destination}
	if port != "" {
		args = append([]string{"-p", port}, args...)
	}
	if ConfigPath != defaultConfigPath() {
		args = append([]string{"-F", ConfigPath}, args...)
	}
	// #nosec G204 -- an argument list, and "--" keeps a name from being an option.
	out, err := exec.CommandContext(ctx, "ssh", args...).Output()
	if noConfig && errors.Is(err, exec.ErrNotFound) {
		return "", nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		err = fmt.Errorf("ssh -G: %w: %s", err, strings.TrimSpace(string(exit.Stderr)))
	}
	_, host, _ = strings.Cut("\n"+string(out), "\nhostname ")
	host, _, _ = strings.Cut(host, "\n")
	return host, err
}

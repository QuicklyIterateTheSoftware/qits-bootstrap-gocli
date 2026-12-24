package workstation

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
)

// NormalizeGitOrigin is the origin a credential belongs to: one Git HTTP origin, never every host a
// person happens to use. Scheme and host lower-cased, the path dropped, and a default port left out.
// Java: GitOrigin.normalize.
func NormalizeGitOrigin(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if host == "" || (scheme != "http" && scheme != "https") {
		return "", errors.New("Git host must be an http:// or https:// URL")
	}
	port := -1
	if p := u.Port(); p != "" {
		port, err = strconv.Atoi(p)
		if err != nil {
			return "", err
		}
	}
	defaultPort := port == -1 || (scheme == "http" && port == 80) || (scheme == "https" && port == 443)
	// url.Hostname has taken an IPv6 literal's brackets off; they go back on here.
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if defaultPort {
		return scheme + "://" + host, nil
	}
	return scheme + "://" + host + ":" + strconv.Itoa(port), nil
}

// GitOriginFromRequest is the origin of a git credential request's protocol and host fields.
// Java: GitOrigin.fromGitRequest.
func GitOriginFromRequest(protocol, host string) (string, error) {
	if strings.TrimSpace(protocol) == "" || strings.TrimSpace(host) == "" {
		return "", errors.New("Git did not provide an HTTP host")
	}
	return NormalizeGitOrigin(protocol + "://" + host)
}

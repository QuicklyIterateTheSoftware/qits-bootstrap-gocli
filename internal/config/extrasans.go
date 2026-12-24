package config

import (
	"errors"
	"regexp"
	"strings"
)

// ExtraSans is QITS_ACME_EXTRA_SANS, read and checked: THE NAMES THE EDGE'S CERTIFICATE MUST CARRY
// BEYOND THE SHAPES IT DERIVES FOR ITSELF.
//
// WHY THERE IS A KNOB AT ALL, AND IT IS SMALLER THAN IT WAS. The edge orders one certificate over
// a wildcard set it works out for itself. Names are read right to left —
// <app>[.<env>].<project>.<domain> — so the derived tiers are the apex, *.<domain> for every
// project's door, *.<project>.<domain> per project, and *.<env>.<project>.<domain> per
// environment of a project that supports environments. A wildcard is leftmost-only, so it covers
// one label and no more, and that set is exactly the depths the edge's Host reading has. A name
// at any OTHER shape has to be a SAN of its own, and this is where it is written.
//
// THE TOP-LEVEL *.<env>.<domain> TIER IS GONE WITH THE GRAMMAR. An environment only exists inside
// a project, so dev.<domain> is not a name and the certificate stops paying for it.
//
// IT IS DELIBERATELY GENERIC. This knob says "put these names on the certificate" and knows
// nothing about projects or workspaces.
//
// THE PER-PROJECT DEBT THIS KNOB CARRIED IS RETIRED. It used to hold one name per project,
// <app>.<project>.<domain>, because the edge derived no wildcard that could reach a project label
// and the two generated files are written before qits-projects has answered anything — so a list
// read from the platform would have been empty on every bootstrap from nothing and one boot stale
// on every rerun. The cost was a platform where A PROJECT CREATED LATER WAS NOT ON THE
// CERTIFICATE UNTIL SOMEBODY ADDED ITS NAME HERE AND THE EDGE RE-ORDERED, and until then its
// hosts served TLS a browser refuses. That is over: the edge derives the per-project wildcards
// LIVE from qits-projects' ProjectCreated events, so a project reaches the certificate at the
// edge's next order — which its own creation event triggers. No bootstrap step, no restart, and
// nothing to write here. The knob remains for names outside the derived shapes, and it is empty
// on an ordinary platform.
//
// THE 100-NAME CAP IS THE LIVE SET'S COST, AND IT BELONGS BESIDE THE KNOB. A certificate carries
// 2 + P + P*E + extras names, where the P*E term is paid only by the projects that support
// environments — Let's Encrypt allows 100, and an order over the cap fails whole. Every name
// written here spends one of those, which is the reason to keep this list to names nothing
// derives.
//
// NAMES MAY BE WRITTEN WHOLE OR RELATIVE TO THE DOMAIN. status.support and
// status.support.qits-dev.eu are the same name when the domain is qits-dev.eu, and the relative
// spelling is the one a person actually writes. EVERY NAME ENDS UP INSIDE THE DOMAIN, AND THAT IS
// NOT A COURTESY: the edge answers its challenges by writing records in this domain's own zone,
// so a name outside it is an order that cannot be answered — and one such name fails the WHOLE
// order, taking the names that would have worked with it.
//
// The cost of that rule is one mistake it cannot see: a name written whole for a DIFFERENT domain
// (status.support.example.com on a platform serving qits-dev.eu) is read as a relative one and
// becomes status.support.example.com.qits-dev.eu. Telling the two apart needs a public suffix
// list, which is a second thing to keep in step for a typo. The closing report prints the
// resolved names instead, so the mistake is on the screen rather than in a certificate nobody
// reads.
//
// The configured extra names for this domain, checked, in the order they were written and with
// duplicates dropped.
func ExtraSans(c BootstrapConfig, domain string) ([]string, error) {
	return ParseExtraSans(c.AcmeExtraSans, domain)
}

// sanLabel is one DNS label: letters, digits and inner dashes, lowercase.
var sanLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

var sanSeparators = regexp.MustCompile(`[,\s]+`)

// ParseExtraSans is the parse itself. Separated by commas, by whitespace or by both, because a
// value that has to be written into a .env line and also onto a command line meets both habits.
func ParseExtraSans(configured, domain string) ([]string, error) {
	if strings.TrimSpace(configured) == "" {
		return []string{}, nil
	}
	suffix := "." + domain
	seen := map[string]bool{}
	var names []string
	for _, written := range sanSeparators.Split(configured, -1) {
		value := strings.ToLower(strings.TrimSpace(written))
		value = strings.TrimRight(value, ".")
		if value == "" {
			continue
		}
		if !strings.HasSuffix(value, suffix) && value != domain {
			value += suffix
		}
		if !seen[value] {
			seen[value] = true
			names = append(names, value)
		}
	}
	for _, name := range names {
		if err := checkSan(name, domain); err != nil {
			return nil, err
		}
	}
	return names, nil
}

// checkSan says EVERY NAME LIVES INSIDE THE DOMAIN AND EVERY LABEL IS A LABEL. A wildcard is
// refused too: a wildcard is what the edge already derives, and one written by hand here would
// either duplicate a name it has or ask for a depth its Host reading does not serve.
func checkSan(name, domain string) error {
	refusal := ""
	switch {
	case name == domain:
		refusal = "it is the apex, which the edge already orders for itself"
	case !strings.HasSuffix(name, "."+domain):
		refusal = "it is not inside " + domain
	case len(name) > 253:
		refusal = "it is longer than 253 characters"
	default:
		for _, label := range strings.Split(name, ".") {
			if !sanLabel.MatchString(label) {
				refusal = "'" + label + "' is not a DNS label"
				break
			}
		}
	}
	if refusal == "" {
		return nil
	}
	return errors.New("QITS_ACME_EXTRA_SANS (--acme-extra-san) holds '" +
		name + "', which cannot go on this platform's certificate: " + refusal +
		". Every extra name must be a LOWERCASE DNS name under " + domain +
		" and may be written relative to it — `status.support` is `status.support." +
		domain + "`. Wildcards are not accepted here: the edge derives its own — " +
		domain + ", *." + domain + ", *.<project>." + domain +
		" and *.<env>.<project>." + domain + " — from qits-projects' project events " +
		"and the environments each project has, so this knob is for names outside " +
		"those " +
		"shapes and nothing else. One bad name fails the whole order, which is why " +
		"this is refused before the run rather than by Let's Encrypt during it.")
}

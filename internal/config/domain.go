package config

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
)

// DomainName is QITS_DOMAIN, read and checked.
//
// THE CHECK IS HERE RATHER THAN IN A PHASE BECAUSE THE VALUE LEAVES THIS MACHINE. A typo becomes a
// certificate request to Let's Encrypt for a name nobody owns, which rerunning the boot with the
// spelling fixed does not undo. So the shape is settled once, before the payload image is built,
// and the message names the knob.

// domainShape is lowercase labels of letters, digits and inner dashes, at least two of them, no
// trailing dot.
//
// Lowercase only, although DNS is case-insensitive on the wire: the value is compared as text
// everywhere it is used, so QITS.EU and qits.eu would be two spellings of one name. A trailing
// dot is rejected for the same reason rather than stripped — the value is also spelled into a
// certificate request and is the Hetzner zone the edge writes its records into, and a program
// that quietly rewrote it would leave those places disagreeing about which of them is right.
var domainShape = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

// DomainNameOf is the configured domain, checked: present is false when there is none (unset or
// blank), and the error is the refusal when there is one that is not a domain.
func DomainNameOf(c BootstrapConfig) (domain string, present bool, err error) {
	v := strings.TrimSpace(c.Domain)
	if v == "" {
		return "", false, nil
	}
	checked, err := CheckedDomain(v)
	if err != nil {
		return "", true, err
	}
	return checked, true, nil
}

// DomainMissingRefusal says that A BOOTSTRAP WITHOUT A DOMAIN CAN NEVER PASS, and says so before
// it starts.
//
// The platform addresses its services by subdomain, and this host's runner reaches it only
// through its public names, composed from QITS_DOMAIN. There is no internal plane to fall back
// to any more (qits-444), so a domain-less boot would pass the whole local build and then stop at
// the first thing the runner has to do. (qits-ci composed the same names until it retired.)
//
// It answers the refusal, or "" when there is nothing to refuse.
func DomainMissingRefusal(domain bool) string {
	if domain {
		return ""
	}
	return "QITS_DOMAIN (--domain) is not set, and a bootstrap needs it. The platform addresses " +
		"its services by subdomain, and this host's runner reaches it only through its " +
		"public names — https://system.qits.<domain>, idp.qits.<domain>, " +
		"registry.qits.<domain> — which are composed from this one value. Without it the " +
		"runner has no address and runs nothing, so the boot could never pass. Set QITS_DOMAIN " +
		"(and QITS_PUBLIC_IP and QITS_DNS_HETZNER_TOKEN beside it) to a domain whose zone " +
		"is at Hetzner — the edge writes its records — and rerun."
}

// CheckedDomain is the shape check alone, for a caller that already has a value rather than a
// BootstrapConfig.
func CheckedDomain(value string) (string, error) {
	tooLong := len(value) > 253
	for _, label := range strings.Split(value, ".") {
		if len(label) > 63 {
			tooLong = true
		}
	}
	if !domainShape.MatchString(value) || tooLong {
		return "", errors.New("QITS_DOMAIN (--domain) is " + quote(value) + ", which is " +
			"not a domain this platform can serve. It must be a LOWERCASE DNS name of at " +
			"least two labels, with no trailing dot and no scheme or path — qits.eu, " +
			"qits-dev.eu. It becomes the name the edge's certificate is issued for and " +
			"the Hetzner zone the edge writes every record into, so it is checked " +
			"here rather than later.")
	}
	return value, nil
}

// quote is Java's "'" + value + "'".
func quote(value string) string { return "'" + value + "'" }

// PublicIP is QITS_PUBLIC_IP, read and checked, and MANDATORY BESIDE THE DOMAIN.
//
// WHY THE BOOTSTRAP NEEDS AN ADDRESS AT ALL. Every name this platform serves resolves to this one
// host, and the edge is what says so (qits-2292): it writes node.<domain> as an A record holding
// THIS value into the Hetzner zone, and every public name as a CNAME to it. The run hands the
// address to the seed edge and to the deployed one, and dns-records waits for the node record to
// hold it. The value cannot be derived — a container behind a NAT sees a private address, and
// asking a third party what it thinks this host's address is would make the whole public-name
// path depend on a service nobody here owns. It is an input, and the person who holds the domain
// already knows it.
//
// CHECKED HERE, BESIDE THE DOMAIN, FOR THE SAME REASON THE DOMAIN IS. Both values leave this
// machine — into the records the edge writes at Hetzner, and into a certificate request — so the
// shape is settled on the host half, before the payload image is built, where a wrong value costs
// one line rather than a four-hour boot.
//
// AN IPv4 LITERAL, AND A NAME IS REFUSED RATHER THAN RESOLVED. The value becomes the data of an A
// record, which holds four octets and nothing else, and a program that resolved a name here would
// put whatever some other resolver believed today into a record that then answers for it.
//
// The configured address, checked. The domain is required — the bootstrap command refuses a run
// without one first — and so is this, beside it: a domain with no address is refused.
func PublicIP(c BootstrapConfig) (string, error) {
	domain, err := c.RequiredDomain()
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(c.PublicIP)
	if v == "" {
		return "", errors.New("QITS_DOMAIN (--domain) is '" + domain + "' but " +
			"QITS_PUBLIC_IP (--public-ip) is unset, and a domain without an address is a name " +
			"nobody can reach. Every name under " + domain + " — the apex included — has to " +
			"resolve to THIS host, and the edge says so: it writes node." + domain + " with " +
			"this address into the Hetzner zone, and every public name as a CNAME to it. Set " +
			"QITS_PUBLIC_IP to it, as four dotted octets — 203.0.113.7. It cannot be " +
			"derived: this run is a container behind a NAT.")
	}
	return checkedPublicIP(v)
}

// ipShape is four dotted octets, each one to three digits. The range and the leading-zero rule
// are checked separately below, because a regex that said all of it would say it unreadably.
var ipShape = regexp.MustCompile(`^\d{1,3}(\.\d{1,3}){3}$`)

func checkedPublicIP(value string) (string, error) {
	if !ipShape.MatchString(value) || !octetsAreInRange(value) {
		return "", errors.New("QITS_PUBLIC_IP (--public-ip) is " + quote(value) + ", " +
			"which is not an IPv4 address. It must be four dotted octets of 0 to 255 with " +
			"no leading zeros — 203.0.113.7. A HOSTNAME is refused rather than resolved: " +
			"this value becomes the data of the node's A record, which a resolver on the " +
			"internet then reads back, and a name looked up here would freeze whatever " +
			"some other resolver happened to answer today into the record that is " +
			"supposed to be the authority for it.")
	}
	return value, nil
}

// octetsAreInRange is the range, plus the leading-zero rule. 010.1.1.1 is refused rather than
// read as ten: a leading zero is octal to some resolvers and decimal to others, so the one thing
// certain about that spelling is that two readers disagree about which address it is.
func octetsAreInRange(value string) bool {
	for _, octet := range strings.Split(value, ".") {
		if len(octet) > 1 && octet[0] == '0' {
			return false
		}
		if n, err := strconv.Atoi(octet); err != nil || n > 255 {
			return false
		}
	}
	return true
}

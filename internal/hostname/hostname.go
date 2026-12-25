package hostname

import (
	"regexp"
	"strings"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
	"ldddns.arnested.dk/internal/container"
	"ldddns.arnested.dk/internal/log"
)

const tld = ".local"

// Hostnames returns a slice of the hostnames we should use for the
// container.
func Hostnames(containerInfo container.Container, hostnameLookup []string) ([]string, error) {
	var hostnames []string

	for _, lookup := range hostnameLookup {
		if lookup == "containerName" {
			hostnames = append(hostnames, containerInfo.Name()+tld)
		} else if envName, ok := strings.CutPrefix(lookup, "env:"); ok {
			hostnames = append(hostnames, containerInfo.HostnamesFromEnv(envName)...)
		} else if label, ok := strings.CutPrefix(lookup, "label:"); ok {
			hostnames = append(hostnames, containerInfo.HostnamesFromLabel(label)...)
		}
	}

	for i, hostname := range hostnames {
		hostnames[i] = RewriteHostname(hostname)
	}

	return removeDuplicates(hostnames), nil
}

// UnknownLookups returns the lookups that Hostnames ignores, because they are
// not "containerName", "env:<name>" or "label:<name>".
func UnknownLookups(hostnameLookup []string) []string {
	var unknown []string

	for _, lookup := range hostnameLookup {
		kind, name, _ := strings.Cut(lookup, ":")

		if lookup == "containerName" || ((kind == "env" || kind == "label") && name != "") {
			continue
		}

		unknown = append(unknown, lookup)
	}

	return unknown
}

// RewriteHostname will make `hostname` suitable for dns-sd.
func RewriteHostname(hostname string) string {
	profile := idna.New(
		idna.BidiRule(),
		idna.MapForLookup(),
		idna.RemoveLeadingDots(true),
		idna.StrictDomainName(true),
		idna.Transitional(true),
		idna.ValidateLabels(true),
	)

	// We ignore errors because we really just care about
	// converting legal punycode names into Unicode. The rest of
	// the function deals with turning the string into a valid
	// hostname.
	//nolint:errcheck
	unicodeHostname, _ := profile.ToUnicode(hostname)

	// A final dot is valid in a full domain name, but it hides the suffix.
	unicodeHostname = strings.TrimRight(unicodeHostname, ".")

	suffix, _ := publicsuffix.PublicSuffix(unicodeHostname)

	suffixRegExp := regexp.MustCompile(`\.` + regexp.QuoteMeta(suffix) + `$`)
	basename := suffixRegExp.ReplaceAllString(unicodeHostname, "")

	suffixRegExp = regexp.MustCompile(`[^\pL\pM\d-]`)
	basename = suffixRegExp.ReplaceAllString(basename, "-")

	suffixRegExp = regexp.MustCompile(`--+`)
	basename = suffixRegExp.ReplaceAllString(basename, "-")

	suffixRegExp = regexp.MustCompile(`(^-+|-+$)`)
	basename = suffixRegExp.ReplaceAllString(basename, "")

	sanitizedHostname := basename + tld

	sanitizedHostname, err := profile.ToASCII(sanitizedHostname)
	if err != nil {
		log.Logf(log.PriErr, "Could not rewrite hostname %q into proper IDNA", hostname)
	}

	if hostname != sanitizedHostname {
		log.Logf(log.PriInfo, "Rewrote hostname from %q to %q", hostname, sanitizedHostname)
	}

	return sanitizedHostname
}

// removeDuplicates and keep the order.
func removeDuplicates(a []string) []string {
	result := []string{}
	seen := make(map[string]string, len(a))

	for _, val := range a {
		if _, ok := seen[val]; !ok {
			result = append(result, val)
			seen[val] = val
		}
	}

	return result
}

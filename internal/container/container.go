package container

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/moby/moby/api/types/container"
	"honnef.co/go/netdb"
	"ldddns.arnested.dk/internal/log"
)

const (
	// ignoreLabel tells ldddns to skip a container.
	ignoreLabel = "dk.arnested.ldddns.ignore"
	// servicesLabel replaces the services that ldddns detects.
	servicesLabel = "dk.arnested.ldddns.services"
	// maxServiceName is the longest service name that RFC 6335 allows.
	maxServiceName = 15
)

var (
	errServiceFormat   = errors.New("expected <service>:<port> or <service>:<port>/<protocol>")
	errServiceName     = errors.New("invalid service name")
	errServicePort     = errors.New("invalid port number")
	errServiceProtocol = errors.New("the protocol must be tcp or udp")

	serviceNameRegExp = regexp.MustCompile(`^[A-Za-z0-9]+(-[A-Za-z0-9]+)*$`)
	letterRegExp      = regexp.MustCompile(`[A-Za-z]`)
)

// Container holds information about a container.
type Container struct {
	container.InspectResponse
}

// Name is the containers name without the leading '/'.
func (c Container) Name() string {
	return c.InspectResponse.Name[1:]
}

// Running returns whether the container runs and can answer requests. A paused
// container and a container that waits for a restart cannot.
func (c Container) Running() bool {
	return c.State != nil && c.State.Running && !c.State.Paused && !c.State.Restarting
}

// Ignored returns whether a label tells ldddns to skip the container.
func (c Container) Ignored() bool {
	value, ok := c.Config.Labels[ignoreLabel]
	if !ok {
		return false
	}

	ignored, err := strconv.ParseBool(value)
	if err != nil {
		log.Logf(log.PriWarning, "Invalid value %q in label %s of container %s", value, ignoreLabel, c.ID)

		return false
	}

	if ignored {
		log.Logf(log.PriNotice, "Ignoring container with label %s: %s", ignoreLabel, c.ID)
	}

	return ignored
}

// IPAddresses returns a slice of the IPv4 addresses of the container.
func (c Container) IPAddresses() []string {
	ips := []string{}

	for _, v := range c.NetworkSettings.Networks {
		if v.IPAddress.IsValid() {
			ips = append(ips, v.IPAddress.String())
		}
	}

	return ips
}

// Services from a container. The services label replaces the services that
// ldddns detects from the ports.
func (c Container) Services() map[string]uint16 {
	if value, ok := c.Config.Labels[servicesLabel]; ok {
		return c.servicesFromLabel(value)
	}

	services := map[string]uint16{}

	for portProto := range c.NetworkSettings.Ports {
		port, protoName, found := strings.Cut(portProto.String(), "/")
		if !found {
			log.Logf(log.PriErr, "Port not found in: %q", portProto)

			continue
		}

		proto := netdb.GetProtoByName(protoName)

		portNumber, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			log.Logf(log.PriErr, "Could not get port number from %q", portProto)

			continue
		}

		//nolint:mnd
		if portNumber > 65535 {
			log.Logf(log.PriErr, "Port number %d is too large", portNumber)

			continue
		}

		service := netdb.GetServByPort(int(portNumber), proto)

		if service == nil || proto == nil {
			continue
		}

		services[fmt.Sprintf("_%s._%s", service.Name, proto.Name)] = uint16(portNumber)
	}

	return services
}

// HostnamesFromEnv a container, return them as string slices.
func (c Container) HostnamesFromEnv(envName string) []string {
	prefix := envName + "="

	for _, s := range c.Config.Env {
		if strings.HasPrefix(s, prefix) {
			return splitList(s[len(prefix):])
		}
	}

	return []string{}
}

// HostnamesFromLabel a container, return them as string slices.
func (c Container) HostnamesFromLabel(label string) []string {
	if s, ok := c.Config.Labels[label]; ok {
		return splitList(s)
	}

	return []string{}
}

// servicesFromLabel returns the services in the value of the services label. It
// skips the entries that are not valid.
func (c Container) servicesFromLabel(value string) map[string]uint16 {
	services := map[string]uint16{}

	for _, entry := range splitList(value) {
		service, port, err := parseService(entry)
		if err != nil {
			log.Logf(log.PriWarning, "Ignoring %q in label %s of container %s: %v", entry, servicesLabel, c.ID, err)

			continue
		}

		if _, ok := services[service]; ok {
			log.Logf(log.PriWarning, "Ignoring %q in label %s of container %s: duplicate service",
				entry, servicesLabel, c.ID)

			continue
		}

		services[service] = port
	}

	return services
}

// parseService parses "<service>:<port>" with an optional "/<protocol>". It
// returns the DNS-SD service type and the port number.
func parseService(entry string) (string, uint16, error) {
	name, portProto, found := strings.Cut(entry, ":")
	if !found {
		return "", 0, errServiceFormat
	}

	if len(name) > maxServiceName || !serviceNameRegExp.MatchString(name) || !letterRegExp.MatchString(name) {
		return "", 0, errServiceName
	}

	port, proto, found := strings.Cut(portProto, "/")
	if !found {
		proto = "tcp"
	}

	if proto != "tcp" && proto != "udp" {
		return "", 0, errServiceProtocol
	}

	portNumber, err := strconv.ParseUint(port, 10, 16)
	if err != nil || portNumber == 0 {
		return "", 0, errServicePort
	}

	// DNS names ignore case, so "HTTP" and "http" are the same service.
	return fmt.Sprintf("_%s._%s", strings.ToLower(name), proto), uint16(portNumber), nil
}

// splitList splits a list that is separated with comma and/or space.
func splitList(list string) []string {
	return strings.FieldsFunc(list, func(r rune) bool { return r == ' ' || r == ',' })
}

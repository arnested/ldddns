package container_test

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"testing"

	"github.com/moby/moby/api/types/container"
	internalContainer "ldddns.arnested.dk/internal/container"
)

func containerJSON() (*container.InspectResponse, error) {
	jsonFile, err := os.Open("../../testdata/container.json")
	if err != nil {
		return nil, fmt.Errorf("opening JSON test data: %w", err)
	}

	defer jsonFile.Close()

	byteValue, err := io.ReadAll(jsonFile)
	if err != nil {
		return nil, fmt.Errorf("reading JSON test data: %w", err)
	}

	// we initialize our Users array
	var containerJSON *container.InspectResponse

	err = json.Unmarshal(byteValue, &containerJSON)
	if err != nil {
		return nil, fmt.Errorf("unmarshaling JSON test data: %w", err)
	}

	return containerJSON, nil
}

func containerData() (*internalContainer.Container, error) {
	containerJSON, err := containerJSON()
	if (err != nil) || (containerJSON == nil) {
		return nil, fmt.Errorf("getting JSON test data: %w", err)
	}

	data := internalContainer.Container{InspectResponse: *containerJSON}

	return &data, nil
}

func TestName(t *testing.T) {
	t.Parallel()

	data, err := containerData()
	if err != nil {
		t.Fatalf("getting test data: %s", err)
	}

	name := data.Name()
	expected := "foobar_client_1"

	if name != expected {
		t.Errorf("Expected container name %q, got %q.", expected, name)
	}
}

func TestIPAddresses(t *testing.T) {
	t.Parallel()

	data, err := containerData()
	if err != nil {
		t.Fatalf("getting test data: %s", err)
	}

	expected := []string{"172.18.0.4"}
	IPAddresses := data.IPAddresses()

	if len(IPAddresses) != len(expected) {
		t.Errorf("Expected %d IP address, got %d IP addresses.", len(expected), len(IPAddresses))
	}

	if len(IPAddresses) > 0 && IPAddresses[0] != expected[0] {
		t.Errorf("Expected first IP address to be %q, got %q.", expected[0], IPAddresses[0])
	}
}

func TestServices(t *testing.T) {
	t.Parallel()

	data, err := containerData()
	if err != nil {
		t.Fatalf("getting test data: %s", err)
	}

	expectedService := "_http._tcp"
	expectedPort := uint16(80)

	services := data.Services()

	if _, ok := services[expectedService]; !ok {
		t.Errorf("Expected a %q service, none found", expectedService)
	}

	if _, ok := services[expectedService]; ok && services[expectedService] != expectedPort {
		t.Errorf(
			"Expected %q service to be on port %d, got port %d",
			expectedService,
			expectedPort,
			services[expectedService],
		)
	}
}

func TestServicesEdgeCases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		ports    string
		expected int
	}{
		{
			name:     "valid http port",
			ports:    `{"80/tcp": [{"HostIp": "", "HostPort": ""}]}`,
			expected: 1,
		},
		{
			name:     "unknown service port - no service found",
			ports:    `{"9999/tcp": [{"HostIp": "", "HostPort": ""}]}`,
			expected: 0,
		},
		{
			name:     "unknown protocol type",
			ports:    `{"80/unknown": [{"HostIp": "", "HostPort": ""}]}`,
			expected: 0,
		},
		{
			name: "multiple ports with mixed results",
			ports: `{
				"80/tcp": [{"HostIp": "", "HostPort": ""}],
				"9999/tcp": [{"HostIp": "", "HostPort": ""}],
				"22/tcp": [{"HostIp": "", "HostPort": ""}]
			}`,
			expected: 2, // http and ssh are known services, 9999 is not
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			c := createTestContainerWithPorts(t, testCase.ports)
			services := c.Services()

			if len(services) != testCase.expected {
				t.Errorf("Expected %d services, got %d: %v", testCase.expected, len(services), services)
			}
		})
	}
}

// TestServicesInvalidPort tests that Services skips a port without a number
// and a protocol. Docker JSON with an empty port key gives such a port.
func TestServicesInvalidPort(t *testing.T) {
	t.Parallel()

	services := createTestContainerWithPorts(t, `{"": [], "80/tcp": []}`).Services()

	if len(services) != 1 || services["_http._tcp"] != 80 {
		t.Errorf("Expected only the http service, got %v", services)
	}
}

func createTestContainerWithPorts(t *testing.T, ports string) internalContainer.Container {
	t.Helper()

	jsonData := fmt.Sprintf(`{
		"Id": "test",
		"Name": "/test",
		"NetworkSettings": {
			"Ports": %s,
			"Networks": {}
		},
		"Config": {
			"Env": [],
			"Labels": {}
		}
	}`, ports)

	var inspectResponse container.InspectResponse

	err := json.Unmarshal([]byte(jsonData), &inspectResponse)
	if err != nil {
		t.Fatalf("failed to unmarshal test data: %v", err)
	}

	return internalContainer.Container{InspectResponse: inspectResponse}
}

func TestIPAddressesEmpty(t *testing.T) {
	t.Parallel()

	// Test container with no network settings
	jsonData := `{
		"Id": "test",
		"Name": "/test",
		"NetworkSettings": {
			"Ports": {},
			"Networks": {}
		},
		"Config": {
			"Env": [],
			"Labels": {}
		}
	}`

	var inspectResponse container.InspectResponse

	err := json.Unmarshal([]byte(jsonData), &inspectResponse)
	if err != nil {
		t.Fatalf("failed to unmarshal test data: %v", err)
	}

	c := internalContainer.Container{InspectResponse: inspectResponse}
	ips := c.IPAddresses()

	if len(ips) != 0 {
		t.Errorf("Expected 0 IP addresses for container with no networks, got %d", len(ips))
	}
}

func TestHostnamesFromEnv(t *testing.T) {
	t.Parallel()

	data, err := containerData()
	if err != nil {
		t.Fatalf("getting test data: %s", err)
	}

	expected := []string{"foobar.local", "baz.docker"}
	hostnames := data.HostnamesFromEnv("VIRTUAL_HOST")

	if len(hostnames) != len(expected) {
		t.Errorf("Expected %d hostnames, got %d hostnames.", len(expected), len(hostnames))
	}

	if len(hostnames) > 0 && hostnames[0] != expected[0] {
		t.Errorf("Expected first hostname to be %q, got %q.", expected[0], hostnames[0])
	}

	if len(hostnames) > 1 && hostnames[1] != expected[1] {
		t.Errorf("Expected second hostname to be %q, got %q.", expected[1], hostnames[1])
	}

	noHostnames := data.HostnamesFromEnv("NON_EXISTING_ENV_VAR")

	if len(noHostnames) != 0 {
		t.Errorf("Didn't expected any hostnames from `NON_EXISTING_ENV_VAR`, got %q.", noHostnames)
	}
}

func TestHostnamesFromLabel(t *testing.T) {
	t.Parallel()

	data, err := containerData()
	if err != nil {
		t.Fatalf("getting test data: %s", err)
	}

	expected := []string{"client"}
	hostnames := data.HostnamesFromLabel("com.docker.compose.service")

	if len(hostnames) != len(expected) {
		t.Errorf("Expected %d hostnames, got %d hostnames.", len(expected), len(hostnames))
	}

	if len(hostnames) > 0 && hostnames[0] != expected[0] {
		t.Errorf("Expected first hostname to be %q, got %q.", expected[0], hostnames[0])
	}

	noHostnames := data.HostnamesFromLabel("org.example.non-existing")

	if len(noHostnames) != 0 {
		t.Errorf("Didn't expected any hostnames from `NON_EXISTING_ENV_VAR`, got %q.", noHostnames)
	}
}

func TestRunning(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		state    *container.State
		expected bool
	}{
		{name: "no state", state: nil, expected: false},
		{name: "running", state: &container.State{Running: true}, expected: true},
		{name: "exited", state: &container.State{Running: false}, expected: false},
		{name: "paused", state: &container.State{Running: true, Paused: true}, expected: false},
		{name: "restarting", state: &container.State{Running: true, Restarting: true}, expected: false},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			data := internalContainer.Container{State: testCase.state}

			if got := data.Running(); got != testCase.expected {
				t.Errorf("Expected %v, got %v", testCase.expected, got)
			}
		})
	}
}

func createTestContainerWithLabel(t *testing.T, label string, value string) internalContainer.Container {
	t.Helper()

	data := createTestContainerWithPorts(t, `{"80/tcp": []}`)
	data.Config.Labels[label] = value

	return data
}

// TestServicesFromLabel tests that the label replaces the detected http
// service on port 80, and that bad entries do not affect the good ones.
func TestServicesFromLabel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		value    string
		expected map[string]uint16
	}{
		{name: "one service", value: "http:3000", expected: map[string]uint16{"_http._tcp": 3000}},
		{
			name:  "several services",
			value: "http:3000, mqtt:1883/tcp coap:5683/udp",
			expected: map[string]uint16{
				"_http._tcp": 3000,
				"_mqtt._tcp": 1883,
				"_coap._udp": 5683,
			},
		},
		{name: "highest port", value: "http:65535", expected: map[string]uint16{"_http._tcp": 65535}},
		{name: "longest name", value: "abcde-fghij-klm:1", expected: map[string]uint16{"_abcde-fghij-klm._tcp": 1}},
		{name: "empty", value: "", expected: map[string]uint16{}},
		{name: "duplicate", value: "http:3000,http:4000", expected: map[string]uint16{"_http._tcp": 3000}},
		{name: "upper case", value: "HTTP:3000", expected: map[string]uint16{"_http._tcp": 3000}},
		{
			name:     "duplicate in different case",
			value:    "http:3000,HTTP:4000",
			expected: map[string]uint16{"_http._tcp": 3000},
		},
		{name: "no port", value: "http", expected: map[string]uint16{}},
		{name: "empty port", value: "http:", expected: map[string]uint16{}},
		{name: "port zero", value: "http:0", expected: map[string]uint16{}},
		{name: "port too large", value: "http:65536", expected: map[string]uint16{}},
		{name: "port is not a number", value: "http:web", expected: map[string]uint16{}},
		{name: "unknown protocol", value: "http:3000/sctp", expected: map[string]uint16{}},
		{name: "empty protocol", value: "http:3000/", expected: map[string]uint16{}},
		{name: "empty name", value: ":3000", expected: map[string]uint16{}},
		{name: "name too long", value: "abcde-fghij-klmn:1", expected: map[string]uint16{}},
		{name: "name with underscore", value: "_http:3000", expected: map[string]uint16{}},
		{name: "name with double hyphen", value: "my--app:3000", expected: map[string]uint16{}},
		{name: "name without letters", value: "123:3000", expected: map[string]uint16{}},
		{name: "invalid and valid", value: "http,ssh:2222", expected: map[string]uint16{"_ssh._tcp": 2222}},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			services := createTestContainerWithLabel(t, "dk.arnested.ldddns.services", testCase.value).Services()

			if !maps.Equal(services, testCase.expected) {
				t.Errorf("Expected %v, got %v", testCase.expected, services)
			}
		})
	}
}

func TestIgnored(t *testing.T) {
	t.Parallel()

	for value, expected := range map[string]bool{"true": true, "1": true, "false": false, "yes": false, "": false} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()

			if got := createTestContainerWithLabel(t, "dk.arnested.ldddns.ignore", value).Ignored(); got != expected {
				t.Errorf("Expected %v, got %v", expected, got)
			}
		})
	}

	if createTestContainerWithPorts(t, `{}`).Ignored() {
		t.Error("Expected ldddns to handle a container without the label")
	}
}

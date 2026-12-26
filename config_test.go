package main

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// writeConfigFile writes a configuration file to a new directory and returns
// the directory.
func writeConfigFile(t *testing.T, content string) string {
	t.Helper()

	dir := t.TempDir()

	//nolint:gosec // The path is a temporary directory of the test.
	err := os.WriteFile(filepath.Join(dir, configFileName), []byte(content), 0o600)
	if err != nil {
		t.Fatalf("writing the config file: %v", err)
	}

	return dir
}

func TestLoadConfig(t *testing.T) {
	t.Parallel()

	oneoff := defaultConfig()
	oneoff.IgnoreDockerComposeOneoff = false

	noLookups := defaultConfig()
	noLookups.HostnameLookup = []string{}

	tests := []struct {
		name     string
		content  string
		expected Config
	}{
		{name: "empty", content: "", expected: defaultConfig()},
		{name: "only comments", content: "# gops: true\n", expected: defaultConfig()},
		{name: "only comments in a document", content: "---\n# gops: true\n", expected: defaultConfig()},
		{name: "partial", content: "ignore_docker_compose_oneoff: false\n", expected: oneoff},
		{
			name: "full",
			content: "gops: true\n" +
				"hostname_lookup:\n  - label:org.example.my.hostname\n" +
				"ignore_docker_compose_oneoff: false\n",
			expected: Config{Gops: true, HostnameLookup: []string{"label:org.example.my.hostname"}},
		},
		{name: "keys without values", content: "gops:\nhostname_lookup:\n", expected: defaultConfig()},
		{name: "empty list", content: "hostname_lookup: []\n", expected: noLookups},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			config, err := loadConfig(writeConfigFile(t, testCase.content))
			if err != nil {
				t.Fatalf("Expected no error, got %v", err)
			}

			if !reflect.DeepEqual(config, testCase.expected) {
				t.Errorf("Expected %+v, got %+v", testCase.expected, config)
			}
		})
	}
}

func TestLoadConfigMissing(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	for _, dir := range []string{dir, filepath.Join(dir, "missing")} {
		config, err := loadConfig(dir)
		if err != nil {
			t.Errorf("Expected no error for a missing file, got %v", err)
		}

		if !reflect.DeepEqual(config, defaultConfig()) {
			t.Errorf("Expected the defaults, got %+v", config)
		}
	}
}

func TestLoadConfigFails(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		content  string
		expected string
	}{
		{name: "unknown key", content: "---\nhostnames: []\n", expected: "line 2: field hostnames not found"},
		{name: "wrong type", content: "gops: maybe\n", expected: "line 1: cannot unmarshal"},
		{name: "invalid YAML", content: "gops: [\n", expected: "yaml: "},
		{name: "second document", content: "---\n# gops: false\n---\ngops: true\n", expected: errMultipleDocuments.Error()},
		{name: "invalid second document", content: "gops: true\n---\ngops: [\n", expected: "yaml: "},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			dir := writeConfigFile(t, testCase.content)

			_, err := loadConfig(dir)
			if err == nil {
				t.Fatal("Expected an error")
			}

			for _, expected := range []string{filepath.Join(dir, configFileName), testCase.expected} {
				if !strings.Contains(err.Error(), expected) {
					t.Errorf("Expected the error to contain %q, got %q", expected, err)
				}
			}
		})
	}
}

// TestLoadConfigUnreadable tests that only a missing file gives the defaults.
func TestLoadConfigUnreadable(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, configFileName)

	err := os.Mkdir(path, 0o700)
	if err != nil {
		t.Fatalf("making the directory: %v", err)
	}

	_, err = loadConfig(dir)
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Errorf("Expected an error about %s, got %v", path, err)
	}
}

// TestLoadConfigBrokenLink tests that a broken symbolic link is not a missing
// file.
func TestLoadConfigBrokenLink(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, configFileName)

	err := os.Symlink(filepath.Join(dir, "missing"), path)
	if err != nil {
		t.Fatalf("making the link: %v", err)
	}

	_, err = loadConfig(dir)
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Errorf("Expected an error about %s, got %v", path, err)
	}
}

// TestLoadConfigEnvironment tests that the environment replaces a value from
// the file, and that the file replaces the defaults.
func TestLoadConfigEnvironment(t *testing.T) {
	t.Setenv("LDDDNS_HOSTNAME_LOOKUP", "env:OTHER_VAR,containerName")

	config, err := loadConfig(writeConfigFile(t,
		"hostname_lookup:\n  - containerName\nignore_docker_compose_oneoff: false\n",
	))
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	expected := Config{HostnameLookup: []string{"env:OTHER_VAR", "containerName"}}
	if !reflect.DeepEqual(config, expected) {
		t.Errorf("Expected %+v, got %+v", expected, config)
	}
}

//nolint:paralleltest // It sets an environment variable.
func TestConfigDir(t *testing.T) {
	tests := map[string]string{
		"":                     defaultConfigDir,
		"/some/dir":            "/some/dir",
		"/some/dir:/some/more": "/some/dir",
	}

	for value, expected := range tests {
		t.Setenv("CONFIGURATION_DIRECTORY", value)

		if got := configDir(); got != expected {
			t.Errorf("Expected %q for %q, got %q", expected, value, got)
		}
	}
}

// TestPackagedConfigFile tests that the file in the package changes nothing,
// and that its comments show every setting with its default.
func TestPackagedConfigFile(t *testing.T) {
	t.Parallel()

	packaged, err := os.ReadFile("deb/config.yaml")
	if err != nil {
		t.Fatalf("reading the packaged file: %v", err)
	}

	// A setting has no space between "#" and the key.
	uncommented := regexp.MustCompile(`(?m)^#(\w+:|  - )`).ReplaceAllString(string(packaged), "$1")

	for _, content := range []string{string(packaged), uncommented} {
		config, err := loadConfig(writeConfigFile(t, content))
		if err != nil {
			t.Fatalf("Expected no error, got %v", err)
		}

		if !reflect.DeepEqual(config, defaultConfig()) {
			t.Errorf("Expected the defaults, got %+v", config)
		}
	}

	var settings map[string]any

	err = yaml.Unmarshal([]byte(uncommented), &settings)
	if err != nil {
		t.Fatalf("parsing the packaged file: %v", err)
	}

	if expected := reflect.TypeFor[Config]().NumField(); len(settings) != expected {
		t.Errorf("Expected the packaged file to show %d settings, got %v", expected, settings)
	}
}

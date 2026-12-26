package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/kelseyhightower/envconfig"
	"go.yaml.in/yaml/v3"
	"ldddns.arnested.dk/internal/log"
)

const (
	// defaultConfigDir is the configuration directory when systemd sets none.
	defaultConfigDir = "/etc/ldddns"
	configFileName   = "config.yaml"
)

var errMultipleDocuments = errors.New("the file has more than one YAML document, remove the extra \"---\" line")

// Config is the configuration used to create hostnames for containers.
//
// Do not set defaults with the "default" tag of envconfig. It replaces a value
// from the configuration file when the environment variable is not set.
//
//nolint:lll
type Config struct {
	Gops                      bool     `json:"Gops"                      split_words:"true" yaml:"gops"`
	HostnameLookup            []string `json:"HostnameLookup"            split_words:"true" yaml:"hostname_lookup"`
	IgnoreDockerComposeOneoff bool     `json:"IgnoreDockerComposeOneoff" split_words:"true" yaml:"ignore_docker_compose_oneoff"`
}

func defaultConfig() Config {
	return Config{
		Gops:                      false,
		HostnameLookup:            []string{"env:VIRTUAL_HOST", "containerName"},
		IgnoreDockerComposeOneoff: true,
	}
}

// configDir returns the directory of the configuration file. systemd sets
// CONFIGURATION_DIRECTORY from ConfigurationDirectory= in the unit. An override
// file can add more directories, and systemd puts them after the one in the
// unit, separated by colons.
func configDir() string {
	for _, dir := range filepath.SplitList(os.Getenv("CONFIGURATION_DIRECTORY")) {
		if dir != "" {
			return dir
		}
	}

	return defaultConfigDir
}

// loadConfig returns the defaults, changed first by the configuration file in
// dir and then by the environment.
func loadConfig(dir string) (Config, error) {
	config := defaultConfig()

	err := readConfigFile(filepath.Join(dir, configFileName), &config)
	if err != nil {
		return Config{}, err
	}

	err = envconfig.Process("ldddns", &config)
	if err != nil {
		return Config{}, fmt.Errorf("could not read environment config: %w", err)
	}

	return config, nil
}

// readConfigFile changes config to the values in the file. A missing file is
// not an error.
func readConfigFile(path string, config *Config) error {
	content, err := os.ReadFile(filepath.Clean(path))
	if errors.Is(err, fs.ErrNotExist) {
		// A broken symbolic link gives the same error as a missing file.
		_, linkErr := os.Lstat(path)
		if linkErr == nil {
			return fmt.Errorf("could not follow the symbolic link to the config file: %w", err)
		}

		log.Logf(log.PriInfo, "Found no %s, using the defaults and the environment", path)

		return nil
	}

	if err != nil {
		return fmt.Errorf("could not read config file: %w", err)
	}

	err = decodeConfig(content, config)
	if err != nil {
		return fmt.Errorf("could not parse config file %s: %w", path, err)
	}

	log.Logf(log.PriInfo, "Read configuration from %s", path)

	return nil
}

// decodeConfig changes config to the values in the YAML content.
func decodeConfig(content []byte, config *Config) error {
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)

	err := decoder.Decode(config)
	// The content is empty or has only comments.
	if errors.Is(err, io.EOF) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("invalid configuration: %w", err)
	}

	// The decoder reads one document at a time. Do not ignore the settings in
	// the documents after the first one.
	var extra yaml.Node

	err = decoder.Decode(&extra)
	if err == nil {
		return errMultipleDocuments
	}

	if !errors.Is(err, io.EOF) {
		return fmt.Errorf("invalid configuration: %w", err)
	}

	// A key without a value sets the list to nil, but leaves the other settings
	// at their defaults. An empty list ("[]") is not nil.
	if config.HostnameLookup == nil {
		config.HostnameLookup = defaultConfig().HostnameLookup
	}

	return nil
}

package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/carlmjohnson/versioninfo"
	"github.com/coreos/go-systemd/v22/daemon"
	"github.com/godbus/dbus/v5"
	"github.com/google/gops/agent"
	"github.com/holoplot/go-avahi"
	"github.com/kelseyhightower/envconfig"
	"github.com/moby/moby/client"
	"ldddns.arnested.dk/internal/hostname"
	"ldddns.arnested.dk/internal/log"
)

// shutdownTimeout is how long ldddns waits for a clean shutdown after
// SIGTERM. It is shorter than the stop timeout of systemd.
const shutdownTimeout = 10 * time.Second

var (
	//go:embed LICENSE.md
	license string
	// Version string to be set at compile time via command line (-ldflags "-X main.version=1.2.3").
	version string
)

// Config is the configuration used to create hostnams for containers.
//
//nolint:lll
type Config struct {
	Gops                      bool     `default:"false"                          json:"Gops"                      split_words:"true"`
	HostnameLookup            []string `default:"env:VIRTUAL_HOST,containerName" json:"HostnameLookup"            split_words:"true"`
	IgnoreDockerComposeOneoff bool     `default:"true"                           json:"IgnoreDockerComposeOneoff" split_words:"true"`
}

func main() {
	version := getVersion()

	if len(os.Args) <= 1 || os.Args[1] != "start" {
		fmt.Fprintf(os.Stderr, "ldddns %s - https://ldddns.arnested.dk\n\n%s", version, license)

		return
	}

	log.Logf(log.PriNotice, "Starting ldddns %s...", version)
	defer log.Logf(log.PriNotice, "Stopped ldddns %s.", version)

	// Setup stuff.
	var config Config

	err := envconfig.Process("ldddns", &config)
	if err != nil {
		panic(fmt.Errorf("could not read environment config: %w", err))
	}

	for _, lookup := range hostname.UnknownLookups(config.HostnameLookup) {
		log.Logf(log.PriWarning, "Ignoring unknown value %q in LDDDNS_HOSTNAME_LOOKUP", lookup)
	}

	defer gops(config.Gops)()

	docker, err := client.New(client.FromEnv)
	if err != nil {
		panic(fmt.Errorf("cannot create docker client: %w", err))
	}
	defer docker.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()

	go exitAfterShutdownTimeout(ctx, shutdownTimeout, os.Exit)

	conn, err := dbus.SystemBus()
	if err != nil {
		panic(fmt.Errorf("cannot get dbus system bus: %w", err))
	}
	defer conn.Close()

	avahiServer, err := avahi.ServerNew(conn)
	if err != nil {
		panic(fmt.Errorf("avahi new failed: %w", err))
	}
	defer avahiServer.Close()

	run(ctx, version, config, docker, newEntryGroups(avahiServer))
}

// run handles containers until the context is cancelled.
func run(ctx context.Context, version string, config Config, docker *client.Client, egs *entryGroups) {
	started := time.Now()

	err := sdNotify(daemon.SdNotifyReady, version, config)
	if err != nil {
		panic(fmt.Errorf("notifying systemd we're ready: %w", err))
	}

	// Do the magic work.
	err = handleExistingContainers(ctx, config, docker, egs)
	// A cancelled context is a normal shutdown.
	if err != nil && ctx.Err() == nil {
		panic(fmt.Errorf("handling existing containers: %w", err))
	}

	listen(ctx, config, docker, egs, started)

	err = sdNotify(daemon.SdNotifyStopping, version, config)
	if err != nil {
		log.Logf(log.PriErr, "notifying systemd we're shutting down: %v", err)
	}
}

// exitAfterShutdownTimeout exits the process if a clean shutdown takes too
// long. The go-avahi and D-Bus calls take no context, so a blocked call can
// keep the event loop from returning.
func exitAfterShutdownTimeout(ctx context.Context, timeout time.Duration, exit func(int)) {
	<-ctx.Done()
	time.Sleep(timeout)

	log.Logf(log.PriErr, "Shutdown did not finish within %s, exiting.", timeout)
	exit(1)
}

func sdNotify(state string, version string, config Config) error {
	cfg, err := json.Marshal(config)
	if err != nil {
		return fmt.Errorf("could not marshal config as JSON: %w", err)
	}

	// Keep NOTIFY_SOCKET in the environment, because ldddns notifies systemd
	// both when it is ready and when it stops.
	_, err = daemon.SdNotify(false, fmt.Sprintf(
		"%s\nSTATUS=version %s; %s",
		state,
		version,
		cfg,
	))
	if err != nil {
		return fmt.Errorf("failed to notify systemd: %w", err)
	}

	return nil
}

func getVersion() string {
	if version == "" {
		version = versioninfo.Revision

		if versioninfo.DirtyBuild {
			version += "-dirty"
		}
	}

	buildinfo, ok := debug.ReadBuildInfo()

	if ok && (buildinfo != nil) && (buildinfo.Main.Version != "(devel)") {
		version = buildinfo.Main.Version
	}

	return version
}

// gops starts the gops agent if the config option is set. It returns a
// function that closes the agent. If the agent cannot start, ldddns runs
// without it, because the agent is only for debugging.
func gops(start bool) func() {
	if !start {
		return func() {}
	}

	// Do not set ShutdownCleanup. With it, the agent exits the process on
	// SIGTERM and does not wait for main to shut down.
	err := agent.Listen(agent.Options{})
	if err != nil {
		log.Logf(log.PriErr, "could not start gops agent: %v", err)

		// The agent can fail after it opened its port.
		agent.Close()

		return func() {}
	}

	return agent.Close
}

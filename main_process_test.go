package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/gops/agent"
	"github.com/moby/moby/client"
)

const (
	// mainArgsEnv holds the arguments for main in a child process.
	mainArgsEnv    = "LDDDNS_TEST_MAIN_ARGS"
	processTimeout = 30 * time.Second
)

// TestMainProcess is not a test. It runs main when mainCommand starts the
// test binary as a child process.
//
//nolint:paralleltest // It replaces os.Args.
func TestMainProcess(t *testing.T) {
	args, ok := os.LookupEnv(mainArgsEnv)
	if !ok {
		t.Skip("This runs only in a child process.")
	}

	os.Args = append([]string{"ldddns"}, strings.Fields(args)...)

	main()
}

// mainCommand returns a command that runs main in a child process, because
// main reads the environment, waits for SIGTERM and can exit the process.
func mainCommand(t *testing.T, args string, env ...string) (*exec.Cmd, *bytes.Buffer) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), processTimeout)
	t.Cleanup(cancel)

	testArgs := []string{"-test.run=^TestMainProcess$"}

	// The child writes its coverage data to the directory of this process,
	// so that the coverage report includes main.
	if dir := flag.Lookup("test.gocoverdir"); dir != nil && dir.Value.String() != "" {
		testArgs = append(testArgs, "-test.gocoverdir="+dir.Value.String())
	}

	var stderr bytes.Buffer

	//nolint:gosec // The command is this test binary.
	cmd := exec.CommandContext(ctx, os.Args[0], testArgs...)
	cmd.Stderr = &stderr

	cmd.Env = append(os.Environ(),
		mainArgsEnv+"="+args,
		client.EnvOverrideCertPath+"=",
		"NOTIFY_SOCKET=",
		// Do not read the configuration file of this machine.
		"CONFIGURATION_DIRECTORY="+t.TempDir(),
	)
	cmd.Env = append(cmd.Env, env...)

	return cmd, &stderr
}

func TestMainWithoutStart(t *testing.T) {
	t.Parallel()

	cmd, stderr := mainCommand(t, "")

	err := cmd.Run()
	if err != nil {
		t.Fatalf("Expected no error, got %v: %s", err, stderr)
	}

	for _, expected := range []string{"ldddns", "https://ldddns.arnested.dk", license} {
		if !strings.Contains(stderr.String(), expected) {
			t.Errorf("Expected the output to contain %q, got %q", expected, stderr)
		}
	}
}

// TestMainStart runs ldddns from start to a clean shutdown.
func TestMainStart(t *testing.T) {
	t.Parallel()

	avahiDaemon := newFakeAvahi(t)
	streaming := make(chan struct{})
	docker := &fakeDocker{
		inspect:    inspectWithIP,
		containers: 1,
		onStream:   func() { close(streaming) },
	}
	socket, notifications := listenForNotifications(t)
	gopsDir := t.TempDir()

	cmd, stderr := mainCommand(t, "start",
		client.EnvOverrideHost+"="+strings.Replace(docker.start(t), "http://", "tcp://", 1),
		client.EnvOverrideAPIVersion+"="+client.MaxAPIVersion,
		"DBUS_SYSTEM_BUS_ADDRESS="+avahiDaemon.address,
		"NOTIFY_SOCKET="+socket,
		"LDDDNS_GOPS=true",
		"GOPS_CONFIG_DIR="+gopsDir,
	)

	err := cmd.Start()
	if err != nil {
		t.Fatalf("starting ldddns: %v", err)
	}

	select {
	case <-streaming:
	case <-time.After(processTimeout):
		err = errors.Join(cmd.Process.Kill(), cmd.Wait())

		t.Fatalf("Expected ldddns to listen for events, stopped it with %v: %s", err, stderr)
	}

	assertNotification(t, notifications, "READY=1")
	assertCalls(t, avahiDaemon, slices.Concat([]string{"EntryGroupNew"}, startCalls())...)

	err = cmd.Process.Signal(syscall.SIGTERM)
	if err != nil {
		t.Fatalf("sending SIGTERM: %v", err)
	}

	err = cmd.Wait()
	if err != nil {
		t.Fatalf("Expected a clean shutdown, got %v: %s", err, stderr)
	}

	assertNotification(t, notifications, "STOPPING=1")

	// The gops agent keeps a file for each process until it closes.
	files, err := os.ReadDir(gopsDir)
	if err != nil {
		t.Fatalf("reading the gops directory: %v", err)
	}

	if len(files) != 0 {
		t.Errorf("Expected ldddns to close the gops agent, found %v", files)
	}
}

// TestRunListFails tests that ldddns stops when Docker cannot list the
// containers, so that systemd can restart it.
func TestRunListFails(t *testing.T) {
	t.Setenv("NOTIFY_SOCKET", "")

	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()

	defer func() {
		if got := fmt.Sprint(recover()); !strings.Contains(got, "getting container list") {
			t.Errorf("Expected run to panic with the list error, got %q", got)
		}
	}()

	run(t.Context(), "1.2.3", Config{}, newDockerClient(t, server.URL), newEntryGroups(nil))
}

// TestGopsFails tests that ldddns continues when the gops agent cannot start.
func TestGopsFails(t *testing.T) {
	// The agent cannot make its directory at the path of a file.
	gopsDir := filepath.Join(t.TempDir(), "file")

	err := os.WriteFile(gopsDir, nil, 0o600)
	if err != nil {
		t.Fatalf("writing the file: %v", err)
	}

	t.Setenv("GOPS_CONFIG_DIR", gopsDir)

	gops(true)()

	// A second start fails if the first one left the port of the agent open.
	t.Setenv("GOPS_CONFIG_DIR", t.TempDir())

	err = agent.Listen(agent.Options{})
	if err != nil {
		t.Errorf("Expected gops to close the agent, got %v", err)
	}

	agent.Close()
}

// mainPanic runs main in the test process until it panics. A child process that
// ends with a panic records no coverage. It returns the panic and the log.
//
// The invalid Docker host stops main before it handles signals. After that
// point, main can exit the process.
func mainPanic(t *testing.T, env map[string]string) (string, string) {
	t.Helper()

	t.Setenv(client.EnvOverrideHost, "invalid")
	t.Setenv("NOTIFY_SOCKET", "")
	// Do not read the configuration file of this machine.
	t.Setenv("CONFIGURATION_DIRECTORY", t.TempDir())

	for name, value := range env {
		t.Setenv(name, value)
	}

	stderr, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatalf("creating the log file: %v", err)
	}
	defer stderr.Close()

	originalArgs, originalStderr := os.Args, os.Stderr

	defer func() { os.Args, os.Stderr = originalArgs, originalStderr }()

	os.Args, os.Stderr = []string{"ldddns", "start"}, stderr

	var recovered any

	func() {
		defer func() { recovered = recover() }()

		main()
	}()

	output, err := os.ReadFile(stderr.Name())
	if err != nil {
		t.Fatalf("reading the log file: %v", err)
	}

	return fmt.Sprint(recovered), string(output)
}

//nolint:paralleltest // It replaces os.Args.
func TestMainStartFails(t *testing.T) {
	tests := []struct {
		name     string
		env      map[string]string
		expected string
	}{
		{
			name:     "config",
			env:      map[string]string{"LDDDNS_GOPS": "maybe"},
			expected: "could not read environment config",
		},
		{
			name:     "config file",
			env:      map[string]string{"CONFIGURATION_DIRECTORY": writeConfigFile(t, "gops: maybe\n")},
			expected: "could not parse config file",
		},
		{name: "docker", expected: "cannot create docker client"},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			got, _ := mainPanic(t, testCase.env)
			if !strings.Contains(got, testCase.expected) {
				t.Errorf("Expected a panic with %q, got %q", testCase.expected, got)
			}
		})
	}
}

// TestMainStartFailsDBus runs in a child process, because main handles signals
// when it connects to D-Bus.
func TestMainStartFailsDBus(t *testing.T) {
	t.Parallel()

	cmd, stderr := mainCommand(t, "start",
		client.EnvOverrideHost+"=tcp://127.0.0.1:1",
		"DBUS_SYSTEM_BUS_ADDRESS=invalid",
	)

	// The test framework prints the panic to stdout.
	cmd.Stdout = stderr

	err := cmd.Run()
	if err == nil {
		t.Error("Expected ldddns to fail")
	}

	expected := "cannot get dbus system bus"
	if !strings.Contains(stderr.String(), expected) {
		t.Errorf("Expected the output to contain %q, got %q", expected, stderr)
	}
}

// TestMainUnknownLookup tests that ldddns warns about a misspelled lookup.
//
//nolint:paralleltest // It replaces os.Args.
func TestMainUnknownLookup(t *testing.T) {
	_, got := mainPanic(t, map[string]string{"LDDDNS_HOSTNAME_LOOKUP": "env:VIRTUAL_HOST,containername"})

	expected := `<4>Ignoring unknown hostname lookup "containername"`
	if !strings.Contains(got, expected) || strings.Count(got, "unknown hostname lookup") != 1 {
		t.Errorf("Expected only the warning %q, got %q", expected, got)
	}
}

// TestMainEmptyLookup tests that ldddns warns when no container gets a
// hostname. The YAML decoder drops the empty item in the list.
//
//nolint:paralleltest // It replaces os.Args.
func TestMainEmptyLookup(t *testing.T) {
	_, got := mainPanic(t, map[string]string{
		"CONFIGURATION_DIRECTORY": writeConfigFile(t, "hostname_lookup:\n  -\n"),
	})

	expected := "<4>The hostname lookup is empty"
	if !strings.Contains(got, expected) {
		t.Errorf("Expected the warning %q, got %q", expected, got)
	}
}

func TestSdNotifyFails(t *testing.T) {
	t.Setenv("NOTIFY_SOCKET", filepath.Join(t.TempDir(), "missing"))

	err := sdNotify("READY=1", "1.2.3", Config{})
	if err == nil {
		t.Error("Expected an error when the systemd socket does not exist")
	}
}

// listenForNotifications acts as systemd. It returns the path of the
// notification socket and the connection to read notifications from.
func listenForNotifications(t *testing.T) (string, net.PacketConn) {
	t.Helper()

	socket := filepath.Join(t.TempDir(), "notify")

	var config net.ListenConfig

	conn, err := config.ListenPacket(t.Context(), "unixgram", socket)
	if err != nil {
		t.Fatalf("listening for systemd notifications: %v", err)
	}

	t.Cleanup(func() { _ = conn.Close() })

	return socket, conn
}

func assertNotification(t *testing.T, conn net.PacketConn, expected string) {
	t.Helper()

	err := conn.SetReadDeadline(time.Now().Add(testTimeout))
	if err != nil {
		t.Fatalf("setting the read deadline: %v", err)
	}

	buffer := make([]byte, 4096)

	length, _, err := conn.ReadFrom(buffer)
	if err != nil {
		t.Fatalf("Expected the notification %q, got %v", expected, err)
	}

	if got := string(buffer[:length]); !strings.HasPrefix(got, expected+"\nSTATUS=version ") {
		t.Errorf("Expected the notification %q, got %q", expected, got)
	}
}

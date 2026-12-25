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

	cmd.Env = append(os.Environ(), mainArgsEnv+"="+args, client.EnvOverrideCertPath+"=", "NOTIFY_SOCKET=")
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

func TestMainStartFails(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		env      string
		expected string
	}{
		{name: "config", env: "LDDDNS_GOPS=maybe", expected: "could not read environment config"},
		{name: "docker", env: client.EnvOverrideHost + "=invalid", expected: "cannot create docker client"},
		{name: "dbus", env: "DBUS_SYSTEM_BUS_ADDRESS=invalid", expected: "cannot get dbus system bus"},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			cmd, stderr := mainCommand(t, "start", client.EnvOverrideHost+"=tcp://127.0.0.1:1", testCase.env)

			// The test framework prints the panic to stdout.
			cmd.Stdout = stderr

			err := cmd.Run()
			if err == nil {
				t.Error("Expected ldddns to fail")
			}

			if !strings.Contains(stderr.String(), testCase.expected) {
				t.Errorf("Expected the output to contain %q, got %q", testCase.expected, stderr)
			}
		})
	}
}

// TestMainUnknownLookup tests that ldddns warns about a misspelled lookup. The
// invalid Docker host stops ldddns after the warning.
func TestMainUnknownLookup(t *testing.T) {
	t.Parallel()

	cmd, stderr := mainCommand(t, "start",
		client.EnvOverrideHost+"=invalid",
		"LDDDNS_HOSTNAME_LOOKUP=env:VIRTUAL_HOST,containername",
	)

	err := cmd.Run()
	if err == nil {
		t.Error("Expected ldddns to fail")
	}

	expected := `<4>Ignoring unknown value "containername" in LDDDNS_HOSTNAME_LOOKUP`
	if got := stderr.String(); !strings.Contains(got, expected) || strings.Count(got, "unknown value") != 1 {
		t.Errorf("Expected only the warning %q, got %q", expected, got)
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

package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/holoplot/go-avahi"
	"github.com/moby/moby/api/types/events"
	"github.com/moby/moby/client"
)

const (
	testContainerID = "abc123"
	testTimeout     = 5 * time.Second

	inspectWithoutIPs = `{"Id":"abc123","Name":"/test","Config":{"Labels":{}},"NetworkSettings":{"Networks":{}}}`
	inspectOneoff     = `{"Id":"abc123","Name":"/test","State":{"Running":true},` +
		`"Config":{"Labels":{"com.docker.compose.oneoff":"True"}},` +
		`"NetworkSettings":{"Networks":{"bridge":{"IPAddress":"172.17.0.2"}}}}`
	inspectIgnored = `{"Id":"abc123","Name":"/test","State":{"Running":true},` +
		`"Config":{"Labels":{"dk.arnested.ldddns.ignore":"true"}},` +
		`"NetworkSettings":{"Networks":{"bridge":{"IPAddress":"172.17.0.2"}}}}`
	inspectWithIP = `{"Id":"abc123","Name":"/test","State":{"Running":true},` + inspectDetails
	inspectPaused = `{"Id":"abc123","Name":"/test","State":{"Running":true,"Paused":true},` + inspectDetails
	inspectExited = `{"Id":"abc123","Name":"/test","State":{"Running":false},` + inspectDetails

	inspectDetails = `"Config":{"Env":["VIRTUAL_HOST=web.local"],"Labels":{}},` +
		`"NetworkSettings":{"Ports":{"80/tcp":[]},"Networks":{"bridge":{"IPAddress":"172.17.0.2"}}}}`
)

// startCalls returns the Avahi calls that add the inspectWithIP container
// to an existing entry group.
func startCalls() []string {
	return []string{
		"AddAddress web.local 172.17.0.2",
		"AddAddress test.local 172.17.0.2",
		"AddService test _http._tcp local web.local 80",
		"Commit",
	}
}

func testConfig() Config {
	return Config{HostnameLookup: []string{"env:VIRTUAL_HOST", "containerName"}}
}

// fakeDocker is a fake Docker API. It answers container list and inspect
// requests and streams the events it reads from its events channel.
type fakeDocker struct {
	// inspect is the inspect response body. If it is empty, inspect
	// requests get a 404.
	inspect string
	// containers is the number of containers that list requests return.
	containers int
	// onInspect runs before each inspect response.
	onInspect func()
	// onStream runs when an event stream is open.
	onStream  func()
	events    chan string
	inspected atomic.Int32
}

// start starts the fake Docker API and returns its URL.
func (f *fakeDocker) start(t *testing.T) string {
	t.Helper()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{version}/containers/json", f.list)
	mux.HandleFunc("GET /{version}/containers/{id}/json", f.inspectContainer)
	mux.HandleFunc("GET /{version}/events", f.streamEvents)

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	return server.URL
}

func (f *fakeDocker) client(t *testing.T) *client.Client {
	t.Helper()

	return newDockerClient(t, f.start(t))
}

func newDockerClient(t *testing.T, url string) *client.Client {
	t.Helper()

	docker, err := client.New(client.WithHost(url), client.WithAPIVersion(client.MaxAPIVersion))
	if err != nil {
		t.Fatalf("creating docker client: %v", err)
	}

	t.Cleanup(func() { _ = docker.Close() })

	return docker
}

func (f *fakeDocker) list(writer http.ResponseWriter, _ *http.Request) {
	writer.Header().Set("Content-Type", "application/json")
	fmt.Fprint(writer, "[")

	for i := range f.containers {
		if i > 0 {
			fmt.Fprint(writer, ",")
		}

		fmt.Fprintf(writer, `{"Id":"%s-%d"}`, testContainerID, i)
	}

	fmt.Fprint(writer, "]")
}

func (f *fakeDocker) inspectContainer(writer http.ResponseWriter, request *http.Request) {
	f.inspected.Add(1)

	if f.onInspect != nil {
		f.onInspect()
	}

	if f.inspect == "" {
		http.NotFound(writer, request)

		return
	}

	writer.Header().Set("Content-Type", "application/json")
	fmt.Fprint(writer, f.inspect)
}

func (f *fakeDocker) streamEvents(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(http.StatusOK)

	controller := http.NewResponseController(writer)
	_ = controller.Flush()

	if f.onStream != nil {
		f.onStream()
	}

	for {
		select {
		case <-request.Context().Done():
			return
		case event := <-f.events:
			fmt.Fprintln(writer, event)

			_ = controller.Flush()
		}
	}
}

func TestHandleContainerStopEvents(t *testing.T) {
	t.Parallel()

	for _, status := range []string{"destroy", "die", "pause"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()

			egs := newEntryGroups(nil)

			// A nil Docker client proves that stop events make no Docker calls.
			err := handleContainer(t.Context(), nil, testContainerID, egs, events.Action(status), Config{})
			if err != nil {
				t.Errorf("Expected no error, got %v", err)
			}

			if len(egs.groups) != 0 {
				t.Error("Expected stop events to create no entry group")
			}
		})
	}
}

func TestHandleContainerStart(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		inspect   string
		expectErr bool
	}{
		{name: "without IP addresses", inspect: inspectWithoutIPs, expectErr: false},
		{name: "oneoff", inspect: inspectOneoff, expectErr: false},
		{name: "ignore label", inspect: inspectIgnored, expectErr: false},
		{name: "inspect fails", inspect: "", expectErr: true},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			fake := &fakeDocker{inspect: testCase.inspect}
			egs := newEntryGroups(nil)
			config := Config{IgnoreDockerComposeOneoff: true}

			err := handleContainer(t.Context(), fake.client(t), testContainerID, egs, "start", config)
			if (err != nil) != testCase.expectErr {
				t.Errorf("Expected error %v, got %v", testCase.expectErr, err)
			}

			if len(egs.groups) != 0 {
				t.Error("Expected no entry group")
			}
		})
	}
}

// TestHandleContainerLifecycle follows a container from start to destroy.
func TestHandleContainerLifecycle(t *testing.T) {
	t.Parallel()

	avahiDaemon := newFakeAvahi(t)
	egs := avahiDaemon.entryGroups(t)
	docker := (&fakeDocker{inspect: inspectWithIP}).client(t)

	steps := []struct {
		status   events.Action
		expected []string
	}{
		{status: "start", expected: append([]string{"EntryGroupNew"}, startCalls()...)},
		{status: "pause", expected: []string{"Reset"}},
		{status: "unpause", expected: startCalls()},
		// A second start must replace the entries, not add to them.
		{status: "start", expected: append([]string{"Reset"}, startCalls()...)},
		{status: "die", expected: []string{"Reset"}},
		{status: "destroy", expected: []string{"Free"}},
	}

	for _, step := range steps {
		err := handleContainer(t.Context(), docker, testContainerID, egs, step.status, testConfig())
		if err != nil {
			t.Fatalf("Expected no error from %q, got %v", step.status, err)
		}

		assertCalls(t, avahiDaemon, step.expected...)
	}
}

func TestHandleContainerAvahiFails(t *testing.T) {
	t.Parallel()

	for _, method := range []string{"EntryGroupNew", "IsEmpty", "Reset"} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()

			avahiDaemon := newFakeAvahi(t)
			egs := avahiDaemon.entryGroups(t)
			docker := (&fakeDocker{inspect: inspectWithIP}).client(t)

			// Reset runs only for a group with entries, so add some first.
			err := handleContainer(t.Context(), docker, "existing", egs, "start", testConfig())
			if err != nil {
				t.Fatalf("Expected no error, got %v", err)
			}

			avahiDaemon.setFailing(method)

			containerID := "existing"
			if method == "EntryGroupNew" {
				containerID = "new"
			}

			err = handleContainer(t.Context(), docker, containerID, egs, "start", testConfig())
			if err == nil {
				t.Errorf("Expected an error when %s fails", method)
			}

			if !egs.mutex.TryLock() {
				t.Fatal("Expected handleContainer to release the lock when it fails")
			}

			egs.mutex.Unlock()
		})
	}
}

// TestHandleExistingContainersContinuesOnError tests that one bad container
// does not stop ldddns from handling the next one.
func TestHandleExistingContainersContinuesOnError(t *testing.T) {
	t.Parallel()

	fake := &fakeDocker{inspect: "", containers: 2}

	err := handleExistingContainers(t.Context(), Config{}, fake.client(t), newEntryGroups(nil))
	if err != nil {
		t.Errorf("Expected no error, got %v", err)
	}

	if got := fake.inspected.Load(); got != 2 {
		t.Errorf("Expected 2 inspected containers, got %d", got)
	}
}

func TestHandleExistingContainersListFails(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()

	egs := newEntryGroups(nil)

	err := handleExistingContainers(t.Context(), Config{}, newDockerClient(t, server.URL), egs)
	if err == nil {
		t.Error("Expected an error when Docker cannot list the containers")
	}

	if len(egs.groups) != 0 {
		t.Error("Expected no entry groups")
	}
}

func TestHandleExistingContainers(t *testing.T) {
	t.Parallel()

	fake := &fakeDocker{inspect: inspectWithoutIPs, containers: 2}

	err := handleExistingContainers(t.Context(), Config{}, fake.client(t), newEntryGroups(nil))
	if err != nil {
		t.Errorf("Expected no error, got %v", err)
	}

	if got := fake.inspected.Load(); got != 2 {
		t.Errorf("Expected 2 inspected containers, got %d", got)
	}
}

func TestHandleExistingContainersStopsOnCancel(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan struct{})
	fake := &fakeDocker{
		inspect:    inspectWithoutIPs,
		containers: 2,
		// The response waits until handleExistingContainers returns, so the
		// cancel always interrupts the inspect request.
		onInspect: func() {
			cancel()

			<-done
		},
	}

	err := handleExistingContainers(ctx, Config{}, fake.client(t), newEntryGroups(nil))

	close(done)

	if err != nil {
		t.Errorf("Expected no error after the cancel, got %v", err)
	}

	if got := fake.inspected.Load(); got != 1 {
		t.Errorf("Expected 1 inspected container before the cancel, got %d", got)
	}
}

// TestHandleContainerNotRunning tests that rename and network events add no
// entries for a container that cannot answer requests.
func TestHandleContainerNotRunning(t *testing.T) {
	t.Parallel()

	for name, inspect := range map[string]string{"paused": inspectPaused, "exited": inspectExited} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			egs := newEntryGroups(nil)
			docker := (&fakeDocker{inspect: inspect}).client(t)

			err := handleContainer(t.Context(), docker, testContainerID, egs, events.ActionConnect, testConfig())
			if err != nil {
				t.Errorf("Expected no error, got %v", err)
			}

			if len(egs.groups) != 0 {
				t.Error("Expected no entry group")
			}
		})
	}
}

// TestHandleContainerDisconnectAfterRemove tests that a disconnect event of a
// container that Docker already removed is not an error.
func TestHandleContainerDisconnectAfterRemove(t *testing.T) {
	t.Parallel()

	docker := (&fakeDocker{}).client(t)

	err := handleContainer(t.Context(), docker, testContainerID, newEntryGroups(nil), events.ActionDisconnect, Config{})
	if err != nil {
		t.Errorf("Expected no error, got %v", err)
	}
}

// TestHandleContainerRejectedHostname tests that the services use the first
// hostname that Avahi accepts.
func TestHandleContainerRejectedHostname(t *testing.T) {
	t.Parallel()

	avahiDaemon := newFakeAvahi(t)
	avahiDaemon.setRejected("web.local")

	docker := (&fakeDocker{inspect: inspectWithIP}).client(t)
	egs := avahiDaemon.entryGroups(t)

	err := handleContainer(t.Context(), docker, testContainerID, egs, events.ActionStart, testConfig())
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	assertCalls(t, avahiDaemon,
		"EntryGroupNew",
		"AddAddress test.local 172.17.0.2",
		"AddService test _http._tcp local test.local 80",
		"Commit",
	)
}

// TestHandleContainerServicesLabel tests that ldddns announces the services in
// the label, and not the exposed port 80.
func TestHandleContainerServicesLabel(t *testing.T) {
	t.Parallel()

	avahiDaemon := newFakeAvahi(t)
	egs := avahiDaemon.entryGroups(t)
	labels := `"Labels":{"dk.arnested.ldddns.services":"http:3000"}`
	docker := (&fakeDocker{inspect: strings.Replace(inspectWithIP, `"Labels":{}`, labels, 1)}).client(t)

	err := handleContainer(t.Context(), docker, testContainerID, egs, events.ActionStart, testConfig())
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	assertCalls(t, avahiDaemon,
		"EntryGroupNew",
		"AddAddress web.local 172.17.0.2",
		"AddAddress test.local 172.17.0.2",
		"AddService test _http._tcp local web.local 3000",
		"Commit",
	)
}

func TestEventContainerID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		msg      events.Message
		expected string
	}{
		{
			name:     "container",
			msg:      events.Message{Type: events.ContainerEventType, Actor: events.Actor{ID: testContainerID}},
			expected: testContainerID,
		},
		{
			name: "network connect",
			msg: events.Message{Type: events.NetworkEventType, Actor: events.Actor{
				ID:         "network",
				Attributes: map[string]string{"container": testContainerID},
			}},
			expected: testContainerID,
		},
		{
			name:     "network destroy",
			msg:      events.Message{Type: events.NetworkEventType, Actor: events.Actor{ID: "network"}},
			expected: "",
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			if got := eventContainerID(testCase.msg); got != testCase.expected {
				t.Errorf("Expected %q, got %q", testCase.expected, got)
			}
		})
	}
}

func TestListen(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	inspected := make(chan struct{}, 1)
	done := make(chan struct{})
	fake := &fakeDocker{
		inspect: inspectWithoutIPs,
		events:  make(chan string, 2),
		// The response waits until listen returns, so the cancel always
		// interrupts the inspect request.
		onInspect: func() {
			inspected <- struct{}{}

			<-done
		},
	}
	docker := fake.client(t)

	go func() {
		defer close(done)

		listen(ctx, Config{}, docker, newEntryGroups(nil), time.Now())
	}()

	// A network that goes away is not about a container.
	fake.events <- `{"Type":"network","Action":"destroy","Actor":{"ID":"network"}}`

	fake.events <- `{"Type":"network","Action":"connect","Actor":{"ID":"network","Attributes":{"container":"abc123"}}}`

	select {
	case <-inspected:
	case <-time.After(testTimeout):
		t.Fatal("Expected listen to handle the connect event")
	}

	cancel()

	select {
	case <-done:
	case <-time.After(testTimeout):
		t.Fatal("Expected listen to return when the context is cancelled")
	}
}

// TestListenStopsWhenIdle tests the normal shutdown: the context is cancelled
// while listen waits for the next event.
func TestListenStopsWhenIdle(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	streaming := make(chan struct{})
	fake := &fakeDocker{onStream: func() { close(streaming) }}
	docker := fake.client(t)

	done := make(chan struct{})

	go func() {
		defer close(done)

		listen(ctx, Config{}, docker, newEntryGroups(nil), time.Now())
	}()

	select {
	case <-streaming:
	case <-time.After(testTimeout):
		t.Fatal("Expected listen to open the event stream")
	}

	cancel()

	select {
	case <-done:
	case <-time.After(testTimeout):
		t.Fatal("Expected listen to return when the context is cancelled")
	}
}

// TestListenContinuesOnError tests that a container that fails does not stop
// listen from handling the next event.
func TestListenContinuesOnError(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	inspected := make(chan struct{}, 2)
	fake := &fakeDocker{
		events:    make(chan string, 2),
		onInspect: func() { inspected <- struct{}{} },
	}
	docker := fake.client(t)

	done := make(chan struct{})

	go func() {
		defer close(done)

		listen(ctx, Config{}, docker, newEntryGroups(nil), time.Now())
	}()

	for range 2 {
		fake.events <- `{"Type":"container","Action":"start","Actor":{"ID":"abc123"}}`

		select {
		case <-inspected:
		case <-time.After(testTimeout):
			t.Fatal("Expected listen to handle the start event")
		}
	}

	cancel()

	select {
	case <-done:
	case <-time.After(testTimeout):
		t.Fatal("Expected listen to return when the context is cancelled")
	}
}

// TestListenPanicsWhenDockerFails tests that ldddns stops when it loses
// Docker, so that systemd can restart it.
func TestListenPanicsWhenDockerFails(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()

	defer func() {
		if recover() == nil {
			t.Error("Expected listen to panic when the event stream fails")
		}
	}()

	listen(t.Context(), Config{}, newDockerClient(t, server.URL), newEntryGroups(nil), time.Now())
}

func TestLogStateChanges(t *testing.T) {
	t.Parallel()

	states := make(chan avahi.EntryGroupState, 3)
	states <- avahi.EntryGroupState{State: avahi.EntryGroupCollision, Error: ""}

	states <- avahi.EntryGroupState{State: avahi.EntryGroupFailure, Error: "failed"}

	states <- avahi.EntryGroupState{State: avahi.EntryGroupEstablished, Error: ""}

	close(states)

	// logStateChanges must return when the channel closes.
	logStateChanges(testContainerID, states)
}

func TestExitAfterShutdownTimeout(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	exitCode := -1

	exitAfterShutdownTimeout(ctx, time.Millisecond, func(code int) { exitCode = code })

	if exitCode != 1 {
		t.Errorf("Expected exit code 1, got %d", exitCode)
	}
}

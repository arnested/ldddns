package main

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/godbus/dbus/v5"
	"github.com/holoplot/go-avahi"
)

// fakeAvahi is a fake D-Bus system bus with a fake Avahi daemon on it. It
// records the calls to Avahi and keeps count of the entries in each group.
type fakeAvahi struct {
	address string

	mutex sync.Mutex
	// failing holds the Avahi methods that answer with an error.
	failing []string
	// rejected holds the hostnames that AddAddress answers with an error.
	rejected []string
	calls    []string
	groups   int
	entries  map[dbus.ObjectPath]int
}

func newFakeAvahi(t *testing.T, failing ...string) *fakeAvahi {
	t.Helper()

	var config net.ListenConfig

	listener, err := config.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("starting fake D-Bus: %v", err)
	}

	t.Cleanup(func() { _ = listener.Close() })

	host, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatalf("reading the address of the fake D-Bus: %v", err)
	}

	fake := &fakeAvahi{
		address: fmt.Sprintf("tcp:host=%s,port=%s", host, port),
		failing: failing,
		entries: make(map[dbus.ObjectPath]int),
	}

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}

			go fake.serve(conn)
		}
	}()

	return fake
}

// entryGroups returns entry groups that use the fake Avahi daemon.
func (f *fakeAvahi) entryGroups(t *testing.T) *entryGroups {
	t.Helper()

	conn, err := dbus.Connect(f.address)
	if err != nil {
		t.Fatalf("connecting to the fake D-Bus: %v", err)
	}

	t.Cleanup(func() { _ = conn.Close() })

	server, err := avahi.ServerNew(conn)
	if err != nil {
		t.Fatalf("creating Avahi server: %v", err)
	}

	t.Cleanup(server.Close)

	return newEntryGroups(server)
}

// setFailing replaces the list of methods that answer with an error.
func (f *fakeAvahi) setFailing(failing ...string) {
	f.mutex.Lock()
	defer f.mutex.Unlock()

	f.failing = failing
}

// setRejected replaces the list of hostnames that AddAddress rejects.
func (f *fakeAvahi) setRejected(hostnames ...string) {
	f.mutex.Lock()
	defer f.mutex.Unlock()

	f.rejected = hostnames
}

// rejects returns whether the call adds a hostname from the rejected list.
func (f *fakeAvahi) rejects(member string, args []any) bool {
	return member == "AddAddress" && slices.ContainsFunc(f.rejected, func(name string) bool { return args[3] == name })
}

// takeCalls returns the calls since the last takeCalls. It leaves out the
// IsEmpty calls, because they change nothing.
func (f *fakeAvahi) takeCalls() []string {
	f.mutex.Lock()
	defer f.mutex.Unlock()

	calls := f.calls
	f.calls = nil

	return calls
}

func (f *fakeAvahi) serve(conn net.Conn) {
	defer conn.Close()

	reader := bufio.NewReader(conn)

	if !authenticate(conn, reader) {
		return
	}

	for {
		msg, err := dbus.DecodeMessage(reader)
		if err != nil {
			return
		}

		err = f.reply(msg).EncodeTo(conn, binary.LittleEndian)
		if err != nil {
			return
		}
	}
}

// authenticate does the server side of the D-Bus authentication. It accepts
// all clients.
func authenticate(conn net.Conn, reader *bufio.Reader) bool {
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return false
		}

		answer := "ERROR"

		// The client sends a null byte before the first line.
		switch strings.Trim(line, "\x00\r\n") {
		case "BEGIN":
			return true
		case "AUTH":
			answer = "REJECTED EXTERNAL"
		case "AUTH EXTERNAL":
			answer = "OK 0123456789abcdef0123456789abcdef"
		}

		_, err = fmt.Fprintf(conn, "%s\r\n", answer)
		if err != nil {
			return false
		}
	}
}

func (f *fakeAvahi) reply(msg *dbus.Message) *dbus.Message {
	f.mutex.Lock()
	defer f.mutex.Unlock()

	reply := &dbus.Message{
		Type:    dbus.TypeMethodReply,
		Headers: map[dbus.HeaderField]dbus.Variant{dbus.FieldReplySerial: dbus.MakeVariant(msg.Serial())},
	}

	member, hasMember := msg.Headers[dbus.FieldMember].Value().(string)
	path, hasPath := msg.Headers[dbus.FieldPath].Value().(dbus.ObjectPath)

	if !hasMember || !hasPath || slices.Contains(f.failing, member) || f.rejects(member, msg.Body) {
		reply.Type = dbus.TypeError
		reply.Headers[dbus.FieldErrorName] = dbus.MakeVariant("org.freedesktop.Avahi.Failure")

		return reply
	}

	body := f.call(member, path, msg.Body)
	if body != nil {
		reply.Body = []any{body}
		reply.Headers[dbus.FieldSignature] = dbus.MakeVariant(dbus.SignatureOf(body))
	}

	return reply
}

// call does a method call and returns the value to answer with, if any.
func (f *fakeAvahi) call(member string, path dbus.ObjectPath, args []any) any {
	switch member {
	case "Hello":
		return ":1.1"
	case "IsEmpty":
		return f.entries[path] == 0
	case "EntryGroupNew":
		f.groups++
		f.calls = append(f.calls, member)

		return dbus.ObjectPath(fmt.Sprintf("/Client1/EntryGroup%d", f.groups))
	case "AddAddress":
		// The arguments are interface, protocol, flags, name, address.
		f.entries[path]++
		f.calls = append(f.calls, fmt.Sprintf("%s %v %v", member, args[3], args[4]))
	case "AddService":
		// The arguments are interface, protocol, flags, name, type,
		// domain, host, port, txt.
		f.entries[path]++
		f.calls = append(f.calls, fmt.Sprintf("%s %v %v %v %v %v", member, args[3], args[4], args[5], args[6], args[7]))
	case "Reset":
		f.entries[path] = 0
		f.calls = append(f.calls, member)
	case "Commit", "Free":
		f.calls = append(f.calls, member)
	}

	return nil
}

func assertCalls(t *testing.T, fake *fakeAvahi, expected ...string) {
	t.Helper()

	if got := fake.takeCalls(); !slices.Equal(got, expected) {
		t.Errorf("Expected Avahi calls %q, got %q", expected, got)
	}
}

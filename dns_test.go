package main

import (
	"testing"

	"github.com/holoplot/go-avahi"
)

// newTestEntryGroup returns an entry group on the fake Avahi daemon.
func newTestEntryGroup(t *testing.T, fake *fakeAvahi) *avahi.EntryGroup {
	t.Helper()

	entryGroup, commit, err := fake.entryGroups(t).get(testContainerID, true)
	commit()

	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	assertCalls(t, fake, "EntryGroupNew")

	return entryGroup
}

func TestAddAddress(t *testing.T) {
	t.Parallel()

	fake := newFakeAvahi(t)
	entryGroup := newTestEntryGroup(t, fake)

	if !addAddress(entryGroup, "test.local", []string{"172.17.0.2", "", "172.18.0.2"}) {
		t.Error("Expected addAddress to report that Avahi accepted the hostname")
	}

	assertCalls(t, fake, "AddAddress test.local 172.17.0.2", "AddAddress test.local 172.18.0.2")
}

func TestAddServices(t *testing.T) {
	t.Parallel()

	fake := newFakeAvahi(t)
	entryGroup := newTestEntryGroup(t, fake)

	addServices(entryGroup, "test.local", []string{"", "172.17.0.2"}, map[string]uint16{"_http._tcp": 80}, "test")

	assertCalls(t, fake, "AddService test _http._tcp local test.local 80")
}

// TestAddFails tests that errors from Avahi do not stop ldddns.
func TestAddFails(t *testing.T) {
	t.Parallel()

	fake := newFakeAvahi(t, "AddAddress", "AddService")
	entryGroup := newTestEntryGroup(t, fake)

	if addAddress(entryGroup, "test.local", []string{"172.17.0.2"}) {
		t.Error("Expected addAddress to report that Avahi rejected the hostname")
	}

	addServices(entryGroup, "test.local", []string{"172.17.0.2"}, map[string]uint16{"_http._tcp": 80}, "test")

	assertCalls(t, fake)
}

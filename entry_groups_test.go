package main

import "testing"

func TestEntryGroupsReuseAndFree(t *testing.T) {
	t.Parallel()

	fake := newFakeAvahi(t)
	egs := fake.entryGroups(t)

	first, commit, err := egs.get(testContainerID, true)
	commit()

	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	second, commit, err := egs.get(testContainerID, true)
	commit()

	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	if first == nil || first != second {
		t.Error("Expected get to return the same entry group for the same container")
	}

	// An empty group must not be committed. Avahi sees that as an error.
	assertCalls(t, fake, "EntryGroupNew")

	egs.free(testContainerID)

	assertCalls(t, fake, "Free")

	if len(egs.groups) != 0 {
		t.Error("Expected free to forget the entry group")
	}
}

func TestEntryGroupsNewFails(t *testing.T) {
	t.Parallel()

	fake := newFakeAvahi(t, "EntryGroupNew")
	egs := fake.entryGroups(t)

	entryGroup, commit, err := egs.get(testContainerID, true)
	commit()

	if err == nil {
		t.Error("Expected an error when Avahi cannot create an entry group")
	}

	if entryGroup != nil {
		t.Error("Expected no entry group")
	}

	if !egs.mutex.TryLock() {
		t.Fatal("Expected get to release the lock when it fails")
	}

	egs.mutex.Unlock()
}

// TestEntryGroupsCommitFails tests that commit releases the lock when Avahi
// answers with errors.
func TestEntryGroupsCommitFails(t *testing.T) {
	t.Parallel()

	fake := newFakeAvahi(t, "IsEmpty", "Commit")
	egs := fake.entryGroups(t)

	_, commit, err := egs.get(testContainerID, true)
	commit()

	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	if !egs.mutex.TryLock() {
		t.Fatal("Expected commit to release the lock when it fails")
	}

	egs.mutex.Unlock()
}

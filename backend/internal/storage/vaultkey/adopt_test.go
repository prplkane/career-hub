package vaultkey

import (
	"bytes"
	"testing"
)

func TestAdoptWindowsSlotWritesOnceAndNeverOverwrites(t *testing.T) {
	m, backend, v, _, persisted := createKnown(t)
	state, err := ParseState(persisted)
	if err != nil {
		t.Fatal(err)
	}
	target, err := m.target(state.DataHomeID, state.KeyID)
	if err != nil {
		t.Fatal(err)
	}
	// Another PC: the same key, but no slot yet.
	backend.entries = map[string][]byte{}
	backend.writes = nil
	if created, err := m.AdoptWindowsSlot(v); err != nil || !created {
		t.Fatal("first adoption", created, err)
	}
	if created, err := m.AdoptWindowsSlot(v); err != nil || created || len(backend.writes) != 1 {
		t.Fatal("second adoption wrote again", created, err, backend.writes)
	}
	if _, err := m.Unlock(state); err != nil {
		t.Fatal("adopted slot does not unlock", err)
	}

	other := bytes.Repeat([]byte{9}, KeyBytes)
	backend.entries[target] = bytes.Clone(other)
	if created, err := m.AdoptWindowsSlot(v); code(err) != CodeSlotConflict || created {
		t.Fatal("conflicting slot", created, err)
	}
	if !bytes.Equal(backend.entries[target], other) || len(backend.writes) != 1 {
		t.Fatal("conflicting slot overwritten")
	}

	backend.readErr = errInjected
	if _, err := m.AdoptWindowsSlot(v); err == nil || len(backend.writes) != 1 {
		t.Fatal("unreadable slot written", err)
	}
	if _, err := m.AdoptWindowsSlot(nil); code(err) != CodeKeyInvalid {
		t.Fatal("nil vault", err)
	}
}

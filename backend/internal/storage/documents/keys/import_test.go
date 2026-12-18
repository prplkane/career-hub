package keys

import (
	"bytes"
	"errors"
	"testing"
)

func TestImportStoresOnceAndNeverOverwrites(t *testing.T) {
	backend := &memoryBackend{values: map[string][]byte{}}
	manager := newTestManager(t, "stable", backend, nil)
	key := bytes.Repeat([]byte{7}, KeyBytes)
	if created, err := manager.Import(testHome, testKey, key); err != nil || !created {
		t.Fatal("first import", created, err)
	}
	if created, err := manager.Import(testHome, testKey, bytes.Clone(key)); err != nil || created {
		t.Fatal("second import", created, err)
	}
	loaded, err := manager.LoadKey(testHome, testKey)
	if err != nil || !bytes.Equal(loaded, key) {
		t.Fatal("imported key not loaded", err)
	}
	writes := 0
	for _, step := range backend.trace {
		if step == "write:"+target("stable") {
			writes++
		}
	}
	if writes != 1 {
		t.Fatal("writes", backend.trace)
	}

	other := bytes.Repeat([]byte{8}, KeyBytes)
	requireCode(t, func() error { _, err := manager.Import(testHome, testKey, other); return err }(), CodeKeyConflict)
	if !bytes.Equal(backend.values[target("stable")], key) {
		t.Fatal("conflicting key overwritten")
	}

	requireCode(t, func() error { _, err := manager.Import(testHome, testKey, key[:16]); return err }(), CodeKeyInvalid)
	if _, err := manager.Import("dh_bad", testKey, key); err == nil {
		t.Fatal("invalid home id accepted")
	}
	backend.readErr = errors.New("injected")
	if _, err := manager.Import(testHome, "key_22222222222222222222222222222222", key); err == nil {
		t.Fatal("unreadable store written")
	}
}

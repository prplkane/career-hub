//go:build windows

package homevault

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"careerhub.local/backend/internal/storage/datahome"
	"careerhub.local/backend/internal/storage/runtimepaths"
	"careerhub.local/backend/internal/storage/sealedfile"
	"careerhub.local/backend/internal/storage/sqlitestore"
	"careerhub.local/backend/internal/storage/vaultkey"
)

// Encryption at rest is process-wide: these tests must not run in parallel.

const testHomeID = "dh_0123456789abcdef0123456789abcdef"

type memorySlots struct{ values map[string][]byte }

func (b *memorySlots) Write(target string, secret []byte) error {
	b.values[target] = bytes.Clone(secret)
	return nil
}

func (b *memorySlots) Read(target string) ([]byte, bool, error) {
	value, ok := b.values[target]
	return bytes.Clone(value), ok, nil
}

func (b *memorySlots) Delete(target string) (bool, error) {
	_, ok := b.values[target]
	delete(b.values, target)
	return ok, nil
}

func slotsOf(b *memorySlots) func() (vaultkey.Backend, error) {
	return func() (vaultkey.Backend, error) { return b, nil }
}

// encryptedHome writes an encrypted Home's marker and vault key state, with
// its vault key in slots, and returns the Home and the vault's file context.
func encryptedHome(t *testing.T, slots *memorySlots) (string, []byte) {
	t.Helper()
	dir := t.TempDir()
	manager, err := vaultkey.NewManager("stable", slots, nil)
	if err != nil {
		t.Fatal(err)
	}
	vault, recovery, err := manager.Create(testHomeID, func(state []byte) error {
		return os.WriteFile(filepath.Join(dir, runtimepaths.VaultKeyStateFile), state, 0600)
	})
	if err != nil {
		t.Fatal(err)
	}
	recovery.Forget()
	files, err := vault.Subkey(vaultkey.PurposeFiles)
	vault.Forget()
	if err != nil {
		t.Fatal(err)
	}
	marker, p := datahome.MarkerBytesFor("stable", testHomeID, datahome.EncryptedFormatVersion)
	if p != nil {
		t.Fatal(p)
	}
	if err = os.WriteFile(filepath.Join(dir, datahome.MarkerPath), marker, 0600); err != nil {
		t.Fatal(err)
	}
	return dir, files
}

func wantCode(t *testing.T, p *Error, code string) {
	t.Helper()
	if p == nil || p.Code != code {
		t.Fatalf("want %s, got %v", code, p)
	}
}

func TestUnlockTurnsOnEncryptionForAnEncryptedHome(t *testing.T) {
	slots := &memorySlots{values: map[string][]byte{}}
	dir, files := encryptedHome(t, slots)
	if _, p := datahome.Inspect(dir, nil); p == nil || p.Code != "DATA_HOME_LOCKED" {
		t.Fatal("locked Home admitted", p)
	}
	home, p := Unlock(dir, "stable", slotsOf(slots))
	if p != nil || home == nil || home.Vault() == nil {
		t.Fatal("unlock failed", p)
	}
	defer home.Lock()
	if _, p := datahome.Inspect(dir, nil); p != nil {
		t.Fatal("unlocked Home refused", p)
	}

	// Files written through the Home are sealed under the vault's file key.
	root, e := runtimepaths.Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = root.EnsureDirectory("jobs"); e != nil {
		t.Fatal(e)
	}
	if _, e = root.CreateFile("jobs/a.txt", []byte("sealed job")); e != nil {
		t.Fatal(e)
	}
	root.Close()
	raw, err := os.ReadFile(filepath.Join(dir, "jobs", "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	state := home.Vault().State()
	if plain, err := sealedfile.Open(raw, files, sealedfile.Context{DataHomeID: state.DataHomeID, KeyID: state.KeyID}); err != nil || string(plain) != "sealed job" {
		t.Fatal("file not sealed under the vault", err)
	}

	// Databases inside the Home are encrypted.
	database := filepath.Join(dir, "applications", "career_hub.sqlite3")
	if err = os.MkdirAll(filepath.Dir(database), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(database, nil, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := sqlitestore.OpenReadWriteExisting(context.Background(), database)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("CREATE TABLE sample(value TEXT)"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if raw, _ := os.ReadFile(database); bytes.HasPrefix(raw, []byte("SQLite format 3")) {
		t.Fatal("database written plain")
	}

	if _, p := Unlock(dir, "stable", slotsOf(slots)); p == nil || p.Code != "DATA_HOME_UNLOCK_ACTIVE" {
		t.Fatal("second unlock in one process", p)
	}
	home.Lock()
	if home.Vault() != nil {
		t.Fatal("vault kept after Lock")
	}
	if _, p := datahome.Inspect(dir, nil); p == nil || p.Code != "DATA_HOME_LOCKED" {
		t.Fatal("Home admitted after Lock", p)
	}
	if _, err := sqlitestore.OpenReadOnly(context.Background(), database); !errors.Is(err, sqlitestore.ErrInvalidDatabaseKey) {
		t.Fatal("database opened after Lock", err)
	}
}

func TestUnlockLeavesPlainHomesAlone(t *testing.T) {
	plain := t.TempDir()
	marker, p := datahome.MarkerBytes("stable", testHomeID)
	if p != nil {
		t.Fatal(p)
	}
	if err := os.WriteFile(filepath.Join(plain, datahome.MarkerPath), marker, 0600); err != nil {
		t.Fatal(err)
	}
	called := false
	backend := func() (vaultkey.Backend, error) { called = true; return nil, errors.New("unused") }
	for _, dir := range []string{plain, t.TempDir()} {
		if home, p := Unlock(dir, "stable", backend); home != nil || p != nil {
			t.Fatal("plain or new Home unlocked", home, p)
		}
	}
	if called {
		t.Fatal("credential store touched for a plain Home")
	}
}

func TestUnlockRefusals(t *testing.T) {
	slots := &memorySlots{values: map[string][]byte{}}
	dir, _ := encryptedHome(t, slots)
	wantCode(t, mustFail(Unlock(dir, "dev", slotsOf(slots))), "DATA_HOME_CHANNEL_MISMATCH")
	wantCode(t, mustFail(Unlock(dir, "stable", nil)), "DATA_HOME_LOCKED")
	wantCode(t, mustFail(Unlock(dir, "stable", func() (vaultkey.Backend, error) { return nil, errors.New("no store") })), "DATA_HOME_LOCKED")
	// A missing Windows slot leaves the Home locked; the recovery key is next.
	wantCode(t, mustFail(Unlock(dir, "stable", slotsOf(&memorySlots{values: map[string][]byte{}}))), "DATA_HOME_LOCKED")

	stateFile := filepath.Join(dir, runtimepaths.VaultKeyStateFile)
	state, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(stateFile); err != nil {
		t.Fatal(err)
	}
	wantCode(t, mustFail(Unlock(dir, "stable", slotsOf(slots))), "INVALID_DATA_HOME")
	if err = os.WriteFile(stateFile, bytes.Replace(state, []byte(testHomeID), []byte("dh_"+string(bytes.Repeat([]byte("f"), 32))), 1), 0600); err != nil {
		t.Fatal(err)
	}
	wantCode(t, mustFail(Unlock(dir, "stable", slotsOf(slots))), "INVALID_DATA_HOME")
	if _, p := datahome.Inspect(dir, nil); p == nil || p.Code != "DATA_HOME_LOCKED" {
		t.Fatal("refused unlock left the Home admitted", p)
	}
}

func mustFail(home *Unlocked, p *Error) *Error {
	if home != nil {
		home.Lock()
	}
	return p
}

// otherVault creates a vault for homeID in a scratch folder, outside any Home.
func otherVault(t *testing.T, homeID string) *vaultkey.Vault {
	t.Helper()
	manager, err := vaultkey.NewManager("stable", &memorySlots{values: map[string][]byte{}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	vault, recovery, err := manager.Create(homeID, func([]byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	recovery.Forget()
	return vault
}

func TestEnableTakesOnlyTheHomesOwnVault(t *testing.T) {
	slots := &memorySlots{values: map[string][]byte{}}
	dir, _ := encryptedHome(t, slots)
	wantCode(t, mustFail(Enable(dir, otherVault(t, "dh_"+string(bytes.Repeat([]byte("e"), 32))))), "DATA_HOME_VAULT_MISMATCH")
	// The same Home under a key its state does not name.
	wantCode(t, mustFail(Enable(dir, otherVault(t, testHomeID))), "DATA_HOME_VAULT_MISMATCH")
	wantCode(t, mustFail(Enable(t.TempDir(), otherVault(t, testHomeID))), "INVALID_DATA_HOME")

	// A plain Home is enabled only while a migration's journal is there, and
	// only under the key it was prepared with.
	manager, err := vaultkey.NewManager("stable", slots, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, runtimepaths.VaultKeyStateFile))
	if err != nil {
		t.Fatal(err)
	}
	state, err := vaultkey.ParseState(raw)
	if err != nil {
		t.Fatal(err)
	}
	marker, p := datahome.MarkerBytes("stable", testHomeID)
	if p != nil {
		t.Fatal(p)
	}
	if err = os.WriteFile(filepath.Join(dir, datahome.MarkerPath), marker, 0600); err != nil {
		t.Fatal(err)
	}
	vault, err := manager.Unlock(state)
	if err != nil {
		t.Fatal(err)
	}
	wantCode(t, mustFail(Enable(dir, vault)), "INVALID_DATA_HOME")
	if err = os.WriteFile(filepath.Join(dir, runtimepaths.EncryptionJournalFile), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if vault, err = manager.Unlock(state); err != nil {
		t.Fatal(err)
	}
	home, q := Enable(dir, vault)
	if q != nil || home == nil {
		t.Fatal("prepared plain Home", q)
	}
	home.Lock()
	if err = os.Remove(filepath.Join(dir, runtimepaths.VaultKeyStateFile)); err != nil {
		t.Fatal(err)
	}
	vault, err = manager.Unlock(state)
	if err != nil {
		t.Fatal(err)
	}
	wantCode(t, mustFail(Enable(dir, vault)), "INVALID_DATA_HOME")
}

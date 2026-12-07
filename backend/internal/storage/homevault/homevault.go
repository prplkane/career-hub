// Package homevault unlocks an encrypted Data Home for the running process.
//
// An encrypted Home (marker format datahome.EncryptedFormatVersion) keeps its
// vault key state in a plain file beside the marker. Unlock reads it, unwraps
// the vault key from its Windows slot and turns on both layers of encryption
// at rest for this process: file sealing (runtimepaths) and database
// encryption (sqlitestore). Data Home admission refuses an encrypted Home
// until both are on, so a process that skips Unlock cannot read the Home or
// write plaintext into it. A plain Home needs no unlock.
package homevault

import (
	"fmt"
	"io"
	"sync"

	"careerhub.local/backend/internal/storage/datahome"
	"careerhub.local/backend/internal/storage/runtimepaths"
	"careerhub.local/backend/internal/storage/sealedfile"
	"careerhub.local/backend/internal/storage/secretstore"
	"careerhub.local/backend/internal/storage/sqlitestore"
	"careerhub.local/backend/internal/storage/vaultkey"
)

// Error carries a fixed code and never key material or a backend cause.
type Error struct{ Code string }

func (e *Error) Error() string              { return "Data Home unlock failed: " + e.Code }
func (e *Error) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, e.Error()) }

func failure(code string) *Error { return &Error{Code: code} }

// Unlocked is an encrypted Data Home unlocked for this process. Lock turns
// encryption off again; the Home's files and databases then fail closed.
type Unlocked struct {
	vault   *vaultkey.Vault
	disable []func()
}

// Format keeps key material out of formatted output.
func (*Unlocked) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, "[unlocked Data Home]") }

// Vault returns the unlocked vault for owners that need its keys, such as
// encrypted backups. It is nil after Lock. The caller must not Forget it.
func (u *Unlocked) Vault() *vaultkey.Vault {
	if u == nil {
		return nil
	}
	return u.vault
}

// Lock forgets every key and turns encryption off for the Home.
func (u *Unlocked) Lock() {
	if u == nil {
		return
	}
	for i := len(u.disable) - 1; i >= 0; i-- {
		u.disable[i]()
	}
	u.disable = nil
	if u.vault != nil {
		u.vault.Forget()
		u.vault = nil
	}
}

// Unlock prepares the Data Home at dataRoot for this process. A Home without
// a marker or with a plain (format 2) marker needs nothing and returns nil,
// nil; Data Home admission then handles it as before. An encrypted Home is
// unlocked through the vault key's Windows slot in the backend that backend
// returns, which is built only for an encrypted Home. When that slot is
// missing or wrong the Home stays locked (DATA_HOME_LOCKED) until its
// recovery key is used. Call Unlock before anything opens the Home.
func Unlock(dataRoot, channel string, backend func() (vaultkey.Backend, error)) (*Unlocked, *Error) {
	root, e := runtimepaths.Open(dataRoot)
	if e != nil {
		return nil, failure("DATA_HOME_UNAVAILABLE")
	}
	marker, present, e := root.ReadFile(datahome.MarkerPath, datahome.MaxMarkerBytes)
	var raw []byte
	var statePresent bool
	if e == nil && present {
		raw, statePresent, e = root.ReadFile(runtimepaths.VaultKeyStateFile, vaultkey.MaxStateBytes)
	}
	if closeErr := root.Close(); closeErr != nil || e != nil {
		return nil, failure("DATA_HOME_UNAVAILABLE")
	}
	if !present {
		return nil, nil
	}
	info, problem := datahome.ParseMarker(marker)
	if problem != nil {
		return nil, failure(problem.Code)
	}
	if info.Channel != channel {
		return nil, failure("DATA_HOME_CHANNEL_MISMATCH")
	}
	if info.FormatVersion != datahome.EncryptedFormatVersion {
		return nil, nil
	}
	if !statePresent {
		return nil, failure("INVALID_DATA_HOME")
	}
	state, err := vaultkey.ParseState(raw)
	if err != nil || state.DataHomeID != info.DataHomeID {
		return nil, failure("INVALID_DATA_HOME")
	}
	if backend == nil {
		return nil, failure("DATA_HOME_LOCKED")
	}
	slots, err := backend()
	if err != nil {
		return nil, failure("DATA_HOME_LOCKED")
	}
	manager, err := vaultkey.NewManager(channel, slots, nil)
	if err != nil {
		return nil, failure("DATA_HOME_LOCKED")
	}
	vault, err := manager.Unlock(state)
	if err != nil {
		return nil, failure("DATA_HOME_LOCKED")
	}
	return Enable(dataRoot, vault)
}

// Enable turns on encryption at rest for the Data Home at dataRoot under an
// already unlocked vault, such as one opened with the recovery key. Enable
// owns vault from now on and forgets it on failure or Lock.
func Enable(dataRoot string, vault *vaultkey.Vault) (_ *Unlocked, problem *Error) {
	if vault == nil {
		return nil, failure("DATA_HOME_LOCKED")
	}
	out := &Unlocked{vault: vault}
	defer func() {
		if problem != nil {
			out.Lock()
		}
	}()
	state := vault.State()
	files, err := vault.Subkey(vaultkey.PurposeFiles)
	if err != nil {
		return nil, failure("DATA_HOME_LOCKED")
	}
	defer clear(files)
	database, err := vault.Subkey(vaultkey.PurposeDatabase)
	if err != nil {
		return nil, failure("DATA_HOME_LOCKED")
	}
	defer clear(database)
	disableSealing, e := runtimepaths.EnableSealing(dataRoot, files, sealedfile.Context{DataHomeID: state.DataHomeID, KeyID: state.KeyID}, runtimepaths.SealingRequireSealed)
	if e != nil {
		if e.Code == "SEALING_ACTIVE" {
			return nil, failure("DATA_HOME_UNLOCK_ACTIVE")
		}
		return nil, failure("DATA_HOME_UNAVAILABLE")
	}
	out.disable = append(out.disable, disableSealing)
	disableDatabase, err := sqlitestore.EnableHomeEncryption(dataRoot, database)
	if err != nil {
		if err == sqlitestore.ErrHomeEncryptionActive {
			return nil, failure("DATA_HOME_UNLOCK_ACTIVE")
		}
		return nil, failure("DATA_HOME_UNAVAILABLE")
	}
	out.disable = append(out.disable, disableDatabase)
	return out, nil
}

// process holds the Home this process unlocked with UnlockForProcess.
var process struct {
	sync.Mutex
	home *Unlocked
}

// UnlockForProcess unlocks the Data Home at dataRoot through the Windows
// account's credential store and keeps it unlocked for the life of the process.
// A plain Home is left as it is. Process returns what it unlocked.
func UnlockForProcess(dataRoot, channel string) *Error {
	process.Lock()
	defer process.Unlock()
	if process.home != nil {
		return failure("DATA_HOME_UNLOCK_ACTIVE")
	}
	home, problem := Unlock(dataRoot, channel, func() (vaultkey.Backend, error) { return secretstore.NewWindowsBackend() })
	if problem != nil {
		return problem
	}
	process.home = home
	return nil
}

// Process returns the Home this process unlocked, or nil for a plain Home.
func Process() *Unlocked {
	process.Lock()
	defer process.Unlock()
	return process.home
}

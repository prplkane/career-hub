package sqlitestore

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// ErrHomeEncryptionActive reports a second EnableHomeEncryption in one process.
var ErrHomeEncryptionActive = errors.New("SQLite Home encryption is already active")

// homeEncryption is the process's database encryption for one Data Home.
// After disable the Home stays recorded with a forgotten key, so its databases
// fail closed instead of opening as plaintext.
var homeEncryption struct {
	sync.Mutex
	home     os.FileInfo
	key      *DatabaseKey
	disabled bool
}

// EnableHomeEncryption encrypts every database inside the Data Home at home:
// from now on OpenReadOnly, OpenReadWriteExisting and BackupIntoEmpty use key
// for a path whose folder lies inside the Home. The Home is matched by folder
// identity, not by how a path spells it. One Home per process may be enabled.
// disable forgets the key; databases inside the Home then fail closed. The
// *Encrypted functions keep using the key they are given. key is the vault's
// database subkey.
func EnableHomeEncryption(home string, key []byte) (disable func(), err error) {
	info, err := os.Stat(home)
	if err != nil || !info.IsDir() {
		return nil, ErrInvalidPath
	}
	registered, err := RegisterDatabaseKey(key)
	if err != nil {
		return nil, err
	}
	homeEncryption.Lock()
	defer homeEncryption.Unlock()
	if homeEncryption.home != nil && !homeEncryption.disabled {
		registered.Forget()
		return nil, ErrHomeEncryptionActive
	}
	homeEncryption.home, homeEncryption.key, homeEncryption.disabled = info, registered, false
	return func() {
		homeEncryption.Lock()
		if homeEncryption.key == registered {
			homeEncryption.disabled = true
		}
		homeEncryption.Unlock()
		registered.Forget()
	}, nil
}

// homeKey returns the Home key for a database at path, and whether path lies
// inside the encrypted Home at all. A path inside a disabled Home returns its
// forgotten key, which every open refuses.
func homeKey(path string) (*DatabaseKey, bool) {
	homeEncryption.Lock()
	home, key := homeEncryption.home, homeEncryption.key
	homeEncryption.Unlock()
	if home == nil {
		return nil, false
	}
	for dir := filepath.Dir(path); ; {
		if info, err := os.Stat(dir); err == nil && os.SameFile(info, home) {
			return key, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil, false
		}
		dir = parent
	}
}

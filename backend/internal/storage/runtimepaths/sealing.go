package runtimepaths

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"

	"careerhub.local/backend/internal/storage/sealedfile"
)

// SealingMode decides what a sealed path holding plaintext means.
type SealingMode int

const (
	// SealingAcceptPlaintext reads plaintext in a sealed path as-is. It exists
	// for the one-time migration of a plain Data Home; every write is sealed.
	SealingAcceptPlaintext SealingMode = iota + 1
	// SealingRequireSealed refuses plaintext in a sealed path.
	SealingRequireSealed
)

const (
	// MarkerFile and VaultKeyStateFile stay plain: they are read before the
	// vault key is unlocked.
	MarkerFile        = ".career_hub_data_home.json"
	VaultKeyStateFile = ".career_hub_vault_key.json"
	// AgentConnectionFile stays plain: the separate agent client, which holds
	// no vault key, reads the running sidecar's local session token from it.
	AgentConnectionFile = "session/agent-connection.json"
	// RestoreJournalFile and the stored-bytes areas below hold Home files
	// exactly as stored, sealed or not: backup archives, backup and restore
	// staging copies, and restore recovery evidence. Sealing them again would
	// double-seal sealed files and break the stored-bytes digests that backups
	// verify; the backup layer unseals copies explicitly.
	RestoreJournalFile = ".career_hub_restore_journal.json"
	// EncryptionJournalFile records a pending migration of a plain Home to an
	// encrypted one. It stays plain: it is read before the vault is unlocked.
	EncryptionJournalFile = ".career_hub_encryption_journal.json"
)

// storedBytesAreas are Home-relative folders whose files are stored bytes.
var storedBytesAreas = [][]string{
	{".career_hub_staging", "backups"},
	{".career_hub_staging", "restores"},
	{"backups", "restore-recovery"},
	// Copies the format 1 to 2 document migration kept of documents trees.
	// They are older plaintext, listed for removal, never read again.
	{"backups", "document-encryption-migration"},
}

// sealing is the process's active file sealing for one Data Home. It is
// shared by every Root opened inside that Home after EnableSealing.
type sealing struct {
	home    fs.FileInfo
	mode    SealingMode
	context sealedfile.Context

	mu  sync.RWMutex
	key []byte // nil after disable: sealed paths then fail closed
}

var activeSealing struct {
	sync.Mutex
	current *sealing
}

// EnableSealing seals every file in the Data Home at home except the plain
// set (see sealedPath), for every Root opened inside it from now on. Roots
// opened earlier are unaffected, so it must run before the Home is used. One
// Home per process may be sealed; disable clears the key, after which Roots
// still open fail closed on sealed paths. key is the vault's file subkey.
//
// Paths are classified where a file sits, so a tree moved across the plain
// set changes meaning. The caller enables sealing only on a Home with no
// document migration or recovery pending: those move documents trees between
// documents/ and staging folders.
func EnableSealing(home string, key []byte, context sealedfile.Context, mode SealingMode) (disable func(), problem *Error) {
	if len(key) != sealedfile.KeyBytes || (mode != SealingAcceptPlaintext && mode != SealingRequireSealed) {
		return nil, failure("SEALING_INVALID")
	}
	if _, err := sealedfile.Seal(nil, key, context); err != nil {
		return nil, failure("SEALING_INVALID")
	}
	root, e := Open(home)
	if e != nil {
		return nil, e
	}
	identity := root.bindings[len(root.bindings)-1].identity
	if err := root.Close(); err != nil {
		return nil, failure("ROOT_CLOSE")
	}
	s := &sealing{home: identity, mode: mode, context: context, key: bytes.Clone(key)}
	activeSealing.Lock()
	defer activeSealing.Unlock()
	if activeSealing.current != nil {
		s.forget()
		return nil, failure("SEALING_ACTIVE")
	}
	activeSealing.current = s
	return func() {
		activeSealing.Lock()
		if activeSealing.current == s {
			activeSealing.current = nil
		}
		activeSealing.Unlock()
		s.forget()
	}, nil
}

// publicationLimit reports whether limit is a write ceiling a create may
// publish under: a caller's ceiling, or that ceiling plus the sealing overhead.
func publicationLimit(limit int64) bool {
	for _, ceiling := range []int64{MaxReadBytes, MaxObjectReadBytes} {
		if limit == ceiling || limit == ceiling+int64(sealedfile.Overhead) {
			return true
		}
	}
	return false
}

func (s *sealing) forget() {
	s.mu.Lock()
	clear(s.key)
	s.key = nil
	s.mu.Unlock()
}

// attachSealing gives r the active sealing when r lies inside the sealed
// Home, recording r's position below the Home so relative paths can be
// classified. components are r's absolute path components.
func (r *Root) attachSealing(components []string) *Error {
	activeSealing.Lock()
	s := activeSealing.current
	activeSealing.Unlock()
	if s == nil {
		return nil
	}
	for i, b := range r.bindings {
		if !os.SameFile(b.identity, s.home) {
			continue
		}
		prefix := make([]string, 0, len(components)-i-1)
		for _, component := range components[i+1:] {
			name, e := normalizeName(component)
			if e != nil {
				return e
			}
			prefix = append(prefix, name)
		}
		r.seal, r.sealPrefix = s, prefix
		return nil
	}
	return nil
}

// SealingRequired reports whether r lies inside a Home this process sealed
// with SealingRequireSealed and still holds the key for. Data Home admission
// admits an encrypted Home only through such a Root.
func (r *Root) SealingRequired() bool {
	if r == nil || r.seal == nil || r.seal.mode != SealingRequireSealed {
		return false
	}
	r.seal.mu.RLock()
	defer r.seal.mu.RUnlock()
	return r.seal.key != nil
}

// SealedHomePath reports whether a Home-relative path is sealed by the active
// rule. The backup layer uses it to unseal a staged or archived copy by the
// path it has in the Home, not where the copy sits.
func SealedHomePath(relative string) (bool, *Error) {
	parts, e := relativeComponents(relative)
	if e != nil {
		return false, e
	}
	return sealedPath(parts), nil
}

// sealedPath reports whether a Home-relative path (normalized components) is
// sealed. The plain set: the Home marker and key state, which are read before
// unlocking; the agent connection file; the document key state, ledger and
// managed document blobs, which have their own formats; SQLite databases with their journals, which the
// database layer encrypts; and the backup stored-bytes areas, archives under
// backups/, the restore journal and the encryption journal.
func sealedPath(parts []string) bool {
	if len(parts) == 0 {
		return false
	}
	if len(parts) == 1 && (parts[0] == MarkerFile || parts[0] == VaultKeyStateFile || parts[0] == RestoreJournalFile || parts[0] == EncryptionJournalFile) {
		return false
	}
	if strings.Join(parts, "/") == AgentConnectionFile {
		return false
	}
	for _, area := range storedBytesAreas {
		if len(parts) > len(area) && slices.Equal(parts[:len(area)], area) {
			return false
		}
	}
	if parts[0] == "backups" && len(parts) > 1 && strings.HasSuffix(parts[len(parts)-1], ".zip") {
		return false
	}
	if parts[0] == "documents" {
		if len(parts) == 2 && (parts[1] == "key_state.json" || parts[1] == "ledger.chdoc") {
			return false
		}
		if len(parts) == 3 && parts[1] == "files" {
			name := parts[2]
			if len(name) == len("doc_")+32+len(".chdoc") && strings.HasPrefix(name, "doc_") && strings.HasSuffix(name, ".chdoc") {
				id := name[len("doc_") : len(name)-len(".chdoc")]
				return strings.ContainsFunc(id, func(c rune) bool {
					return !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f')
				})
			}
		}
		return true
	}
	last := parts[len(parts)-1]
	for _, suffix := range []string{".sqlite3", ".sqlite3-journal", ".sqlite3-wal", ".sqlite3-shm"} {
		if strings.HasSuffix(last, suffix) {
			return false
		}
	}
	return true
}

// sealFor returns the active sealing when relative names a sealed path in r.
// An invalid relative path returns nil; the caller's own walk reports it.
func (r *Root) sealFor(relative string) *sealing {
	if r.seal == nil {
		return nil
	}
	parts, e := relativeComponents(relative)
	if e != nil {
		return nil
	}
	if !sealedPath(append(append([]string{}, r.sealPrefix...), parts...)) {
		return nil
	}
	return r.seal
}

// childSeal is sealFor for a name inside directory relative ("" for r itself).
func (r *Root) childSeal(relative, name string) *sealing {
	if relative == "" {
		return r.sealFor(name)
	}
	return r.sealFor(relative + "/" + name)
}

func (s *sealing) sealBytes(plain []byte) ([]byte, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.key == nil {
		return nil, failure("SEALING_KEY_UNAVAILABLE")
	}
	sealed, err := sealedfile.Seal(plain, s.key, s.context)
	if err != nil {
		return nil, failure("FILE_SEAL_FAILED")
	}
	return sealed, nil
}

// openBytes returns the plaintext of raw bytes read from a sealed path.
func (s *sealing) openBytes(raw []byte) ([]byte, *Error) {
	if !sealedfile.IsSealed(raw) {
		if s.mode == SealingAcceptPlaintext {
			return raw, nil
		}
		return nil, failure("FILE_NOT_SEALED")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.key == nil {
		return nil, failure("SEALING_KEY_UNAVAILABLE")
	}
	plain, err := sealedfile.Open(raw, s.key, s.context)
	if err != nil {
		return nil, failure("FILE_SEAL_INVALID")
	}
	return plain, nil
}

// plaintextSize reports the plaintext size of a file in a sealed path. A file
// whose size cannot be a sealed file keeps its size. In SealingAcceptPlaintext
// mode the file's first bytes decide, since plaintext and sealed files mix.
func (s *sealing) plaintextSize(parent *os.Root, name string, size int64) int64 {
	plain, ok := sealedfile.PlaintextSize(size)
	if !ok {
		return size
	}
	if s.mode == SealingAcceptPlaintext {
		f, err := parent.OpenFile(name, readOnlyFlags(), 0)
		if err != nil {
			return size
		}
		defer f.Close()
		head := make([]byte, 8)
		if n, _ := io.ReadFull(f, head); !sealedfile.IsSealed(head[:n]) {
			return size
		}
	}
	return plain
}

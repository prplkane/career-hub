package homebackup

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"sort"

	"careerhub.local/backend/internal/storage/vaultkey"
)

// An encrypted Home's archive (format 3) is a format 2 archive whose manifest
// says format_version 3, plus two entries:
//
//	vault.json    the vault key state (with its recovery slot) and the document
//	              keys, each wrapped under the vault's document-key-wrap subkey
//	manifest.mac  HMAC-SHA256 under the vault's backup-mac subkey over the exact
//	              manifest and vault.json bytes
//
// Files stay as the Home stores them: sealed files and the database are
// ciphertext. Inspect and Verify need no key; Authenticate checks the MAC and
// that the archive belongs to the given vault, before anything is extracted.
const (
	EncryptedFormatVersion = 3
	VaultSectionName       = "vault.json"
	MACName                = "manifest.mac"

	maxVaultSectionBytes = 64 << 10
	maxDocumentKeys      = 64
	documentKeyBytes     = 32

	macLabel         = "CareerHub backup v3 mac\x00"
	documentWrapAAD  = "CareerHub backup document key v1\x00"
	vaultSectionVers = 1
)

type wrappedDocumentKey struct {
	KeyID   string `json:"key_id"`
	Nonce   string `json:"nonce"`
	Wrapped string `json:"wrapped"`
}

// vaultSection is vault.json. KeyState holds the vault key state's exact
// canonical bytes as a string, so they survive the archive unchanged.
type vaultSection struct {
	DocumentKeys []wrappedDocumentKey `json:"document_keys"`
	KeyState     string               `json:"key_state"`
	Version      int                  `json:"version"`
}

func documentKeyAAD(homeID, keyID string) []byte {
	return []byte(documentWrapAAD + homeID + "\x00" + keyID)
}

func newDocumentWrap(key []byte) (cipher.AEAD, *Error) {
	if len(key) != 32 {
		return nil, failure("BACKUP_VAULT_INVALID")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, failure("BACKUP_VAULT_INVALID")
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, failure("BACKUP_VAULT_INVALID")
	}
	return aead, nil
}

// encodeVaultSection wraps each document key under v and returns vault.json.
func encodeVaultSection(v *Vault, documentKeys map[string][]byte) ([]byte, *Error) {
	if v == nil || v.documentWrapKey == nil || len(documentKeys) > maxDocumentKeys {
		return nil, failure("BACKUP_VAULT_INVALID")
	}
	aead, p := newDocumentWrap(v.documentWrapKey)
	if p != nil {
		return nil, p
	}
	section := vaultSection{DocumentKeys: []wrappedDocumentKey{}, KeyState: string(v.keyState), Version: vaultSectionVers}
	ids := make([]string, 0, len(documentKeys))
	for id := range documentKeys {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		key := documentKeys[id]
		if len(key) != documentKeyBytes || !validDocumentKeyID(id) {
			return nil, failure("BACKUP_VAULT_INVALID")
		}
		nonce := make([]byte, aead.NonceSize())
		if _, err := rand.Read(nonce); err != nil {
			return nil, failure("BACKUP_VAULT_INVALID")
		}
		wrapped := aead.Seal(nil, nonce, key, documentKeyAAD(v.context.DataHomeID, id))
		section.DocumentKeys = append(section.DocumentKeys, wrappedDocumentKey{id, hex.EncodeToString(nonce), hex.EncodeToString(wrapped)})
	}
	raw, err := json.Marshal(section)
	if err != nil || len(raw) > maxVaultSectionBytes {
		return nil, failure("BACKUP_VAULT_INVALID")
	}
	return raw, nil
}

func validDocumentKeyID(id string) bool {
	return len(id) == 36 && id[:4] == "key_" && lowerHex(id[4:], 32)
}

// parseVaultSection checks vault.json's shape without any key. The key state
// must name the manifest's Data Home.
func parseVaultSection(raw []byte, manifest Manifest) (vaultSection, vaultkey.State, *Error) {
	var section vaultSection
	if len(raw) > maxVaultSectionBytes || !validJSONScalars(raw) {
		return section, vaultkey.State{}, failure("BACKUP_VAULT_INVALID")
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) != 3 || fields["document_keys"] == nil || fields["key_state"] == nil || fields["version"] == nil {
		return section, vaultkey.State{}, failure("BACKUP_VAULT_INVALID")
	}
	if json.Unmarshal(raw, &section) != nil || section.Version != vaultSectionVers || len(section.DocumentKeys) > maxDocumentKeys {
		return section, vaultkey.State{}, failure("BACKUP_VAULT_INVALID")
	}
	state, err := vaultkey.ParseState([]byte(section.KeyState))
	if err != nil || state.DataHomeID != manifest.DataHomeID {
		return section, vaultkey.State{}, failure("BACKUP_VAULT_INVALID")
	}
	if canonical, err := state.CanonicalBytes(); err != nil || string(canonical) != section.KeyState {
		return section, vaultkey.State{}, failure("BACKUP_VAULT_INVALID")
	}
	seen := map[string]bool{}
	for _, item := range section.DocumentKeys {
		if !validDocumentKeyID(item.KeyID) || seen[item.KeyID] || !lowerHex(item.Nonce, 24) || !lowerHex(item.Wrapped, 2*(documentKeyBytes+16)) {
			return section, vaultkey.State{}, failure("BACKUP_VAULT_INVALID")
		}
		seen[item.KeyID] = true
	}
	return section, state, nil
}

// backupMAC authenticates the exact manifest and vault.json bytes. Lengths are
// encoded so no boundary between the two can move.
func backupMAC(key, manifest, section []byte) []byte {
	mac := hmac.New(sha256.New, key)
	var length [8]byte
	_, _ = io.WriteString(mac, macLabel)
	binary.BigEndian.PutUint64(length[:], uint64(len(manifest)))
	mac.Write(length[:])
	mac.Write(manifest)
	binary.BigEndian.PutUint64(length[:], uint64(len(section)))
	mac.Write(length[:])
	mac.Write(section)
	return mac.Sum(nil)
}

// Encrypted reports whether the archive is an encrypted Home's format 3 archive.
func (a *Archive) Encrypted() bool {
	return a != nil && a.manifest.FormatVersion == EncryptedFormatVersion
}

// Authenticate proves the archive was written under v's vault for v's Data
// Home: its MAC verifies and its key state names the same Home and key. It
// reads no payload; call Verify for the file digests.
func (a *Archive) Authenticate(v *Vault) *Error {
	if a == nil {
		return failure("BACKUP_ARCHIVE_INVALID")
	}
	if v == nil {
		if a.Encrypted() {
			return failure("BACKUP_VAULT_REQUIRED")
		}
		return nil
	}
	if !a.Encrypted() {
		return failure("BACKUP_ENCRYPTION_REQUIRED")
	}
	if a.state.DataHomeID != v.context.DataHomeID || a.state.KeyID != v.context.KeyID || a.manifest.DataHomeID != v.context.DataHomeID {
		return failure("BACKUP_VAULT_MISMATCH")
	}
	if v.macKey == nil {
		return failure("BACKUP_VAULT_INVALID")
	}
	want := hex.EncodeToString(backupMAC(v.macKey, a.manifestRaw, a.vaultRaw))
	if !hmac.Equal([]byte(want), a.mac) {
		return failure("BACKUP_AUTHENTICATION_FAILED")
	}
	return nil
}

// DocumentKeys unwraps the archive's document keys under v. The caller owns
// and clears the returned keys. Authenticate the archive first.
func (a *Archive) DocumentKeys(v *Vault) (map[string][]byte, *Error) {
	if p := a.Authenticate(v); p != nil {
		return nil, p
	}
	aead, p := newDocumentWrap(v.documentWrapKey)
	if p != nil {
		return nil, p
	}
	out := map[string][]byte{}
	for _, item := range a.section.DocumentKeys {
		nonce, _ := hex.DecodeString(item.Nonce)
		wrapped, _ := hex.DecodeString(item.Wrapped)
		key, err := aead.Open(nil, nonce, wrapped, documentKeyAAD(a.manifest.DataHomeID, item.KeyID))
		if err != nil {
			for _, k := range out {
				clear(k)
			}
			return nil, failure("BACKUP_AUTHENTICATION_FAILED")
		}
		out[item.KeyID] = key
	}
	return out, nil
}

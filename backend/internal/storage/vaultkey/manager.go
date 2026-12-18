package vaultkey

import (
	"bytes"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"io"
	"reflect"
	"strings"
)

// Backend is the credential store for the Windows slot. Read's found flag
// distinguishes an absent entry from an existing invalid one; errors take
// precedence over the value and flag.
type Backend interface {
	Write(target string, secret []byte) error
	Read(target string) (secret []byte, found bool, err error)
	Delete(target string) (deleted bool, err error)
}

// RandomBytes returns size random bytes. Tests inject it; nil uses crypto/rand.
type RandomBytes func(size int) ([]byte, error)

// OperationError reports a failed backend, randomness or persist call. Its
// text is fixed; the cause is reachable through Unwrap and must never be logged.
type OperationError struct {
	Operation string
	cause     error
}

func (e *OperationError) Error() string { return "The vault key operation failed." }
func (e *OperationError) Unwrap() error { return e.cause }
func (e *OperationError) Format(s fmt.State, _ rune) {
	_, _ = io.WriteString(s, e.Error())
}

func operationError(operation string, cause error) error {
	return &OperationError{Operation: operation, cause: cause}
}

// Purpose names a subkey derived from the vault key.
type Purpose string

const (
	PurposeDatabase  Purpose = "database"
	PurposeFiles     Purpose = "files"
	PurposeBackupMAC Purpose = "backup-mac"
	// PurposeDocumentKeyWrap wraps the document key in encrypted backups, so
	// the recovery key also recovers identity documents.
	PurposeDocumentKeyWrap Purpose = "document-key-wrap"
)

const (
	subkeyInfo      = "CareerHub vault v1 "
	keyCheckInfo    = "CareerHub vault v1 key-check"
	keyCheckLabel   = "CareerHub vault v1 key check\x00"
	keyCheckLabelV2 = "CareerHub vault v2 key check\x00"
)

// keyCheck authenticates the Home and key ids and, for new states, the
// recovery slot. The legacy version keeps its original check for compatibility.
func keyCheck(vaultKey []byte, state State) ([]byte, error) {
	macKey, err := hkdf.Key(sha256.New, vaultKey, nil, keyCheckInfo, KeyBytes)
	if err != nil {
		return nil, err
	}
	defer clear(macKey)
	mac := hmac.New(sha256.New, macKey)
	switch state.Version {
	case LegacyVersion:
		mac.Write([]byte(keyCheckLabel + state.DataHomeID + "\x00" + state.KeyID))
	case Version:
		if len(state.Slots) != 1 {
			return nil, failure(CodeStateInvalid)
		}
		slot := state.Slots[0]
		mac.Write([]byte(keyCheckLabelV2 + strings.Join([]string{state.DataHomeID, state.KeyID, slot.Kind, slot.Nonce, slot.Salt, slot.Wrapped}, "\x00")))
	default:
		return nil, failure(CodeStateUnsupported)
	}
	return mac.Sum(nil), nil
}

// matchesState reports whether key is the vault key state describes.
func matchesState(key []byte, state State) bool {
	want, err := hex.DecodeString(state.Check)
	if err != nil {
		return false
	}
	got, err := keyCheck(key, state)
	return err == nil && hmac.Equal(got, want)
}

// Vault is an unlocked vault key. It formats as fixed text.
type Vault struct {
	state State
	key   []byte
}

// State returns a copy of the key state the vault was unlocked from.
func (v *Vault) State() State { return v.state.clone() }

// Subkey derives the 32-byte key for one purpose. The caller owns the result.
func (v *Vault) Subkey(purpose Purpose) ([]byte, error) {
	switch purpose {
	case PurposeDatabase, PurposeFiles, PurposeBackupMAC, PurposeDocumentKeyWrap:
	default:
		return nil, failure(CodePurposeInvalid)
	}
	if v == nil || len(v.key) != KeyBytes {
		return nil, failure(CodeKeyInvalid)
	}
	return hkdf.Key(sha256.New, v.key, nil, subkeyInfo+string(purpose), KeyBytes)
}

// Forget clears the vault key held by v.
func (v *Vault) Forget() {
	if v != nil {
		clear(v.key)
		v.key = nil
	}
}

func (*Vault) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, "[vault key]") }

// Manager holds configuration and injected adapters only; it caches no key.
type Manager struct {
	channel string
	backend Backend
	random  RandomBytes
}

// NewManager requires an explicit backend and the dev or stable channel.
func NewManager(channel string, backend Backend, random RandomBytes) (*Manager, error) {
	if channel != "dev" && channel != "stable" {
		return nil, failure(CodeInvalidChannel)
	}
	if nilBackend(backend) {
		return nil, failure(CodeBackendRequired)
	}
	if random == nil {
		random = secureRandom
	}
	return &Manager{channel: channel, backend: backend, random: random}, nil
}

func nilBackend(backend Backend) bool {
	if backend == nil {
		return true
	}
	value := reflect.ValueOf(backend)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	}
	return false
}

func secureRandom(size int) ([]byte, error) {
	data := make([]byte, size)
	if _, err := rand.Read(data); err != nil {
		return nil, err
	}
	return data, nil
}

func (m *Manager) target(homeID, keyID string) (string, error) {
	if err := validateIdentity(homeID, keyID); err != nil {
		return "", err
	}
	return "CareerHub/" + m.channel + "/vault-key/" + homeID + "/" + keyID, nil
}

// draw copies exactly size bytes from the injected source.
func (m *Manager) draw(size int) ([]byte, error) {
	data, err := m.random(size)
	if err != nil {
		return nil, operationError("random", err)
	}
	if len(data) != size {
		return nil, failure(CodeGenerationFailed)
	}
	return bytes.Clone(data), nil
}

// Create makes a new vault key for homeID with a recovery slot and a Windows
// slot. persist must store the state bytes durably; it runs before the Windows
// slot is written, and a persist failure writes nothing. The recovery key is
// returned once and stored nowhere else.
func (m *Manager) Create(homeID string, persist func(state []byte) error) (*Vault, *RecoveryKey, error) {
	if err := validateIdentity(homeID, "vk_00000000000000000000000000000000"); err != nil {
		return nil, nil, err
	}
	if persist == nil {
		return nil, nil, operationError("persist", nil)
	}
	var parts [5][]byte
	for i, size := range []int{16, KeyBytes, recoverySecretBytes, saltBytes, nonceBytes} {
		data, err := m.draw(size)
		if err != nil {
			for _, part := range parts {
				clear(part)
			}
			return nil, nil, err
		}
		parts[i] = data
	}
	keyID, vaultKey, secret, salt, nonce := "vk_"+hex.EncodeToString(parts[0]), parts[1], parts[2], parts[3], parts[4]
	fail := func(err error) (*Vault, *RecoveryKey, error) {
		clear(vaultKey)
		clear(secret)
		return nil, nil, err
	}
	wrapped, err := wrapRecovery(vaultKey, secret, salt, nonce, homeID, keyID)
	if err != nil {
		return fail(operationError("wrap", err))
	}
	state := State{
		DataHomeID: homeID,
		KeyID:      keyID,
		Slots: []RecoverySlot{{
			Kind:    SlotRecovery,
			Nonce:   hex.EncodeToString(nonce),
			Salt:    hex.EncodeToString(salt),
			Wrapped: hex.EncodeToString(wrapped),
		}},
		Version: Version,
	}
	check, err := keyCheck(vaultKey, state)
	if err != nil {
		return fail(operationError("check", err))
	}
	state.Check = hex.EncodeToString(check)
	content, err := state.CanonicalBytes()
	if err != nil {
		return fail(err)
	}
	if err := persist(content); err != nil {
		return fail(operationError("persist", err))
	}
	target, err := m.target(homeID, keyID)
	if err != nil {
		return fail(err)
	}
	if err := m.backend.Write(target, bytes.Clone(vaultKey)); err != nil {
		return fail(operationError("write", err))
	}
	return &Vault{state: state.clone(), key: vaultKey}, &RecoveryKey{secret: secret}, nil
}

// Unlock reads the vault key from the Windows slot. It never falls back to
// another slot, key, channel or Data Home.
func (m *Manager) Unlock(state State) (*Vault, error) {
	if err := state.validate(); err != nil {
		return nil, err
	}
	target, err := m.target(state.DataHomeID, state.KeyID)
	if err != nil {
		return nil, err
	}
	key, found, err := m.backend.Read(target)
	if err != nil {
		return nil, operationError("read", err)
	}
	if !found {
		return nil, failure(CodeUnavailable)
	}
	if len(key) != KeyBytes || !matchesState(key, state) {
		return nil, failure(CodeKeyInvalid)
	}
	return &Vault{state: state.clone(), key: bytes.Clone(key)}, nil
}

// Recover unwraps the vault key with the printed recovery key. It writes no
// slot; after the caller has confirmed the key opens the data, StoreWindowsSlot
// restores silent unlocking on this account.
func (m *Manager) Recover(state State, recoveryKey string) (*Vault, error) {
	if err := state.validate(); err != nil {
		return nil, err
	}
	secret, err := parseRecoveryKey(recoveryKey)
	if err != nil {
		return nil, err
	}
	defer clear(secret)
	slot := state.Slots[0]
	nonce, _ := hex.DecodeString(slot.Nonce)
	salt, _ := hex.DecodeString(slot.Salt)
	wrapped, _ := hex.DecodeString(slot.Wrapped)
	key, err := unwrapRecovery(wrapped, secret, salt, nonce, state.DataHomeID, state.KeyID)
	if err != nil {
		return nil, err
	}
	if !matchesState(key, state) {
		clear(key)
		return nil, failure(CodeStateInvalid)
	}
	return &Vault{state: state.clone(), key: key}, nil
}

// StoreWindowsSlot writes the unlocked key to this account's Windows slot.
func (m *Manager) StoreWindowsSlot(v *Vault) error {
	if v == nil || len(v.key) != KeyBytes {
		return failure(CodeKeyInvalid)
	}
	target, err := m.target(v.state.DataHomeID, v.state.KeyID)
	if err != nil {
		return err
	}
	if err := m.backend.Write(target, bytes.Clone(v.key)); err != nil {
		return operationError("write", err)
	}
	return nil
}

// AdoptWindowsSlot writes the unlocked key to this account's Windows slot
// unless that slot already holds it, for a vault opened with the recovery key
// on another PC. A slot holding a different key is never overwritten: it
// returns CodeSlotConflict. created reports whether this call wrote the slot.
func (m *Manager) AdoptWindowsSlot(v *Vault) (created bool, err error) {
	if v == nil || len(v.key) != KeyBytes {
		return false, failure(CodeKeyInvalid)
	}
	target, err := m.target(v.state.DataHomeID, v.state.KeyID)
	if err != nil {
		return false, err
	}
	existing, found, err := m.backend.Read(target)
	if err != nil {
		return false, operationError("read", err)
	}
	if found {
		if subtle.ConstantTimeCompare(existing, v.key) != 1 {
			return false, failure(CodeSlotConflict)
		}
		return false, nil
	}
	if err := m.backend.Write(target, bytes.Clone(v.key)); err != nil {
		return false, operationError("write", err)
	}
	return true, nil
}

// DiscardWindowsSlot deletes the Windows slot of a key that never protected
// any data, such as one whose Create was abandoned. Absence is success. It
// must not be exposed as general key deletion.
func (m *Manager) DiscardWindowsSlot(state State) error {
	if err := state.validate(); err != nil {
		return err
	}
	target, err := m.target(state.DataHomeID, state.KeyID)
	if err != nil {
		return err
	}
	if _, err := m.backend.Delete(target); err != nil {
		return operationError("delete", err)
	}
	return nil
}

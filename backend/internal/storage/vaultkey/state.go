package vaultkey

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"unicode/utf8"
)

const (
	LegacyVersion = 1
	Version       = 2
	KeyBytes      = 32
	MaxStateBytes = 4096

	// SlotRecovery is the only slot kind stored in either supported version.
	SlotRecovery = "recovery"

	saltBytes    = 16
	nonceBytes   = 12
	wrappedBytes = KeyBytes + 16
	checkBytes   = 32

	CodeStateInvalid      = "VAULT_KEY_STATE_INVALID"
	CodeStateUnsupported  = "VAULT_KEY_STATE_UNSUPPORTED"
	CodeUnavailable       = "VAULT_KEY_UNAVAILABLE"
	CodeKeyInvalid        = "VAULT_KEY_INVALID"
	CodeGenerationFailed  = "VAULT_KEY_GENERATION_FAILED"
	CodeInvalidChannel    = "INVALID_CHANNEL"
	CodeBackendRequired   = "VAULT_KEY_BACKEND_REQUIRED"
	CodeRecoveryMalformed = "RECOVERY_KEY_MALFORMED"
	CodeRecoveryIncorrect = "RECOVERY_KEY_INCORRECT"
	CodePurposeInvalid    = "VAULT_KEY_PURPOSE_INVALID"
	CodeSlotConflict      = "VAULT_KEY_SLOT_CONFLICT"
)

// Error carries a stable code and fixed, content-free text.
type Error struct{ Code string }

func (e *Error) Error() string {
	if e != nil {
		switch e.Code {
		case CodeStateUnsupported:
			return "The vault key state was written by a newer version of Career Hub."
		case CodeUnavailable:
			return "The vault key is not available on this Windows account. Use the recovery key."
		case CodeKeyInvalid:
			return "The stored vault key is invalid."
		case CodeGenerationFailed:
			return "Secure random key generation failed."
		case CodeInvalidChannel:
			return "Unsupported Career Hub release channel."
		case CodeBackendRequired:
			return "An explicit vault key credential backend is required."
		case CodeRecoveryMalformed:
			return "The recovery key is not in the expected format. Check it for typing mistakes."
		case CodeRecoveryIncorrect:
			return "The recovery key does not unlock this Data Home."
		case CodePurposeInvalid:
			return "Unknown vault subkey purpose."
		}
	}
	return "The vault key state is invalid."
}

// Format keeps diagnostic formatting fixed.
func (e *Error) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, e.Error()) }

func failure(code string) error { return &Error{Code: code} }

// RecoverySlot holds the vault key wrapped under the recovery key. All fields
// are lowercase hex; none is secret without the recovery key.
type RecoverySlot struct {
	Kind    string `json:"kind"`
	Nonce   string `json:"nonce"`
	Salt    string `json:"salt"`
	Wrapped string `json:"wrapped"`
}

// State is the non-secret key state. Fields are in canonical JSON order.
// Check is a key check value: it confirms a key unlocked from any slot is this
// state's vault key before anything is read or written with it. Version 2
// also authenticates the recovery slot before a Windows-account unlock.
type State struct {
	Check      string         `json:"check"`
	DataHomeID string         `json:"data_home_id"`
	KeyID      string         `json:"key_id"`
	Slots      []RecoverySlot `json:"slots"`
	Version    int            `json:"version"`
}

func (s State) clone() State {
	s.Slots = append([]RecoverySlot(nil), s.Slots...)
	return s
}

func validID(value, prefix string) bool {
	return len(value) == len(prefix)+32 && value[:len(prefix)] == prefix && lowerHex(value[len(prefix):], 16)
}

func lowerHex(value string, size int) bool {
	if len(value) != size*2 {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func validateIdentity(homeID, keyID string) error {
	if !validID(homeID, "dh_") || !validID(keyID, "vk_") {
		return failure(CodeStateInvalid)
	}
	return nil
}

func (s State) validate() error {
	if s.Version != LegacyVersion && s.Version != Version {
		return failure(CodeStateUnsupported)
	}
	if err := validateIdentity(s.DataHomeID, s.KeyID); err != nil {
		return err
	}
	if !lowerHex(s.Check, checkBytes) || len(s.Slots) != 1 {
		return failure(CodeStateInvalid)
	}
	slot := s.Slots[0]
	if slot.Kind != SlotRecovery {
		return failure(CodeStateUnsupported)
	}
	if !lowerHex(slot.Nonce, nonceBytes) || !lowerHex(slot.Salt, saltBytes) || !lowerHex(slot.Wrapped, wrappedBytes) {
		return failure(CodeStateInvalid)
	}
	return nil
}

// CanonicalBytes validates the state and returns compact JSON with sorted
// fields and one final LF. Every value is ASCII, so no escaping is involved.
func (s State) CanonicalBytes() ([]byte, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	data, err := json.Marshal(s)
	if err != nil {
		return nil, failure(CodeStateInvalid)
	}
	return append(data, '\n'), nil
}

// ParseState accepts only canonical, bounded state bytes. A version or slot
// kind it does not know is CodeStateUnsupported; anything else that is not
// exactly canonical is CodeStateInvalid.
func ParseState(content []byte) (State, error) {
	if len(content) > MaxStateBytes || !utf8.Valid(content) {
		return State{}, failure(CodeStateInvalid)
	}
	var probe struct {
		Version json.RawMessage `json:"version"`
		Slots   []struct {
			Kind string `json:"kind"`
		} `json:"slots"`
	}
	if err := json.Unmarshal(content, &probe); err != nil {
		return State{}, failure(CodeStateInvalid)
	}
	if probe.Version == nil {
		return State{}, failure(CodeStateInvalid)
	}
	if !bytes.Equal(probe.Version, []byte("1")) && !bytes.Equal(probe.Version, []byte("2")) {
		return State{}, failure(CodeStateUnsupported)
	}
	for _, slot := range probe.Slots {
		if slot.Kind != SlotRecovery {
			return State{}, failure(CodeStateUnsupported)
		}
	}
	var state State
	if err := json.Unmarshal(content, &state); err != nil {
		return State{}, failure(CodeStateInvalid)
	}
	canonical, err := state.CanonicalBytes()
	if err != nil {
		return State{}, err
	}
	if !bytes.Equal(content, canonical) {
		return State{}, failure(CodeStateInvalid)
	}
	return state, nil
}

package vaultkey

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// Known answers for countingRandom: key id 00..0f, vault key 10..2f, recovery
// secret 30..43, salt 44..53, nonce 54..5f. The subkeys and wrapped key were
// checked against an independent HKDF and AES-GCM implementation. Changing any
// of these values breaks every printed recovery key and every existing Home.
// The check value was checked the same way.
const (
	kaState    = `{"check":"525bc4032742f86a8be21621a57970f335247b9cd8a055c396a73292ad487fd0","data_home_id":"dh_00112233445566778899aabbccddeeff","key_id":"vk_000102030405060708090a0b0c0d0e0f","slots":[{"kind":"recovery","nonce":"5455565758595a5b5c5d5e5f","salt":"4445464748494a4b4c4d4e4f50515253","wrapped":"feb16daeda29cf97d77e1684c426fe3b39287755de293c8f79880301fbcb05f80db241487130f296864834b076621b3f"}],"version":1}` + "\n"
	kaStateV2  = `{"check":"e70919a0c70282747246d829efb17ee54733ef0f1b96c569743c19c6bd9e0b6d","data_home_id":"dh_00112233445566778899aabbccddeeff","key_id":"vk_000102030405060708090a0b0c0d0e0f","slots":[{"kind":"recovery","nonce":"5455565758595a5b5c5d5e5f","salt":"4445464748494a4b4c4d4e4f50515253","wrapped":"feb16daeda29cf97d77e1684c426fe3b39287755de293c8f79880301fbcb05f80db241487130f296864834b076621b3f"}],"version":2}` + "\n"
	kaRecovery = "60RK-4CSM-6MV3-EE1S-78XK-RF9Y-7X04-2GJ3-CJDG"
	kaTarget   = "CareerHub/dev/vault-key/dh_00112233445566778899aabbccddeeff/vk_000102030405060708090a0b0c0d0e0f"
)

var kaSubkeys = map[Purpose]string{
	PurposeDatabase:        "2fc7bc0b1a724615ca034a4fa0e72e80f103209fed6e4f6fc20c001dd0eed261",
	PurposeFiles:           "db0eb609e5fb72a4466d1f71fbaae09abbbac67c93bb97bb6a919b25ffd87304",
	PurposeBackupMAC:       "e08ac15769093b6e3a54bd8042865de8a54d964a89a5c0d76057f0acae398cb2",
	PurposeDocumentKeyWrap: "afac585a53c2be44c701523a23f6cb1c01a572af6d78597a24b4fc6a7ab29f0f",
}

func code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func createKnown(t *testing.T) (*Manager, *fakeBackend, *Vault, *RecoveryKey, []byte) {
	t.Helper()
	backend := newFakeBackend()
	m, err := NewManager("dev", backend, countingRandom())
	if err != nil {
		t.Fatal(err)
	}
	var persisted []byte
	v, rk, err := m.Create(testHome, func(s []byte) error {
		if len(backend.writes) != 0 {
			t.Fatal("Windows slot written before the state was persisted")
		}
		persisted = bytes.Clone(s)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return m, backend, v, rk, persisted
}

func TestCreateKnownAnswers(t *testing.T) {
	_, backend, v, rk, persisted := createKnown(t)
	if string(persisted) != kaStateV2 {
		t.Fatalf("state\n%s", persisted)
	}
	if rk.Text() != kaRecovery {
		t.Fatalf("recovery key %s", rk.Text())
	}
	if len(backend.writes) != 1 || backend.writes[0] != kaTarget {
		t.Fatalf("windows slot %v", backend.writes)
	}
	if want, _ := hex.DecodeString("101112131415161718191a1b1c1d1e1f202122232425262728292a2b2c2d2e2f"); !bytes.Equal(backend.entries[kaTarget], want) {
		t.Fatal("windows slot holds another key")
	}
	for purpose, want := range kaSubkeys {
		got, err := v.Subkey(purpose)
		if err != nil || hex.EncodeToString(got) != want {
			t.Fatalf("%s subkey %x %v", purpose, got, err)
		}
	}
	if _, err := v.Subkey("other"); code(err) != CodePurposeInvalid {
		t.Fatalf("unknown purpose %v", err)
	}
}

func TestUnlockAndRecoverReturnTheSameKey(t *testing.T) {
	m, backend, created, rk, persisted := createKnown(t)
	state, err := ParseState(persisted)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := created.Subkey(PurposeDatabase)

	unlocked, err := m.Unlock(state)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := unlocked.Subkey(PurposeDatabase); !bytes.Equal(got, want) {
		t.Fatal("Windows slot unlocked another key")
	}

	printed := rk.Text()
	variants := []string{
		printed,
		strings.ToLower(printed),
		strings.ReplaceAll(printed, "-", ""),
		strings.ReplaceAll(printed, "-", " "),
		strings.ReplaceAll(strings.ReplaceAll(printed, "0", "O"), "1", "l"),
	}
	for _, text := range variants {
		recovered, err := m.Recover(state, text)
		if err != nil {
			t.Fatalf("recover %q: %v", text, err)
		}
		if got, _ := recovered.Subkey(PurposeDatabase); !bytes.Equal(got, want) {
			t.Fatal("recovery key unlocked another key")
		}
	}

	// A fresh account: no Windows slot until recovery restores it.
	delete(backend.entries, kaTarget)
	if _, err := m.Unlock(state); code(err) != CodeUnavailable {
		t.Fatalf("missing slot %v", err)
	}
	recovered, err := m.Recover(state, printed)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.StoreWindowsSlot(recovered); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Unlock(state); err != nil {
		t.Fatalf("restored slot %v", err)
	}
	if err := m.DiscardWindowsSlot(state); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Unlock(state); code(err) != CodeUnavailable {
		t.Fatalf("discarded slot %v", err)
	}
}

func TestLegacyStateStillUnlocksAndRecovers(t *testing.T) {
	m, _, created, _, _ := createKnown(t)
	state, err := ParseState([]byte(kaState))
	if err != nil {
		t.Fatal(err)
	}
	want, _ := created.Subkey(PurposeDatabase)
	unlocked, err := m.Unlock(state)
	if err != nil {
		t.Fatal(err)
	}
	recovered, err := m.Recover(state, kaRecovery)
	if err != nil {
		t.Fatal(err)
	}
	for _, vault := range []*Vault{unlocked, recovered} {
		got, err := vault.Subkey(PurposeDatabase)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatal("legacy vault key changed", err)
		}
		vault.Forget()
	}
}

func TestCurrentStateAuthenticatesRecoverySlot(t *testing.T) {
	m, _, _, _, persisted := createKnown(t)
	state, err := ParseState(persisted)
	if err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*State){
		"nonce":   func(s *State) { s.Slots[0].Nonce = "0" + s.Slots[0].Nonce[1:] },
		"salt":    func(s *State) { s.Slots[0].Salt = "0" + s.Slots[0].Salt[1:] },
		"wrapped": func(s *State) { s.Slots[0].Wrapped = "0" + s.Slots[0].Wrapped[1:] },
		"version": func(s *State) { s.Version = LegacyVersion },
	} {
		t.Run(name, func(t *testing.T) {
			changed := state.clone()
			mutate(&changed)
			raw, err := changed.CanonicalBytes()
			if err != nil {
				t.Fatal(err)
			}
			changed, err = ParseState(raw)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := m.Unlock(changed); code(err) != CodeKeyInvalid {
				t.Fatalf("modified state unlocked: %v", err)
			}
			if _, err := m.Recover(changed, kaRecovery); err == nil {
				t.Fatal("modified state recovered")
			}
		})
	}
}

func TestRecoverRejectsTyposWrongKeysAndOtherHomes(t *testing.T) {
	m, _, _, rk, persisted := createKnown(t)
	state, _ := ParseState(persisted)
	printed := rk.Text()

	for _, text := range []string{"", "60RK", printed + "-0000", printed[:len(printed)-1], strings.Replace(printed, "6", "U", 1), strings.Repeat("A", 200)} {
		if _, err := m.Recover(state, text); code(err) != CodeRecoveryMalformed {
			t.Fatalf("%q: %v", text, err)
		}
	}
	// Every single-character substitution is caught by the checksum.
	compact := strings.ReplaceAll(printed, "-", "")
	for i := range compact {
		for _, c := range crockford {
			if byte(c) == compact[i] {
				continue
			}
			typo := compact[:i] + string(c) + compact[i+1:]
			if _, err := m.Recover(state, typo); code(err) != CodeRecoveryMalformed {
				t.Fatalf("typo at %d not caught: %v", i, err)
			}
		}
	}
	// A well-formed key for a different vault is incorrect, not malformed.
	other := &RecoveryKey{secret: bytes.Repeat([]byte{0xa5}, recoverySecretBytes)}
	if _, err := m.Recover(state, other.Text()); code(err) != CodeRecoveryIncorrect {
		t.Fatalf("wrong key %v", err)
	}
	// The slot is bound to its Data Home and key id.
	moved := state.clone()
	moved.DataHomeID = "dh_ffeeddccbbaa99887766554433221100"
	if _, err := m.Recover(moved, printed); code(err) != CodeRecoveryIncorrect {
		t.Fatalf("slot moved to another home %v", err)
	}
	moved = state.clone()
	moved.KeyID = "vk_ffeeddccbbaa99887766554433221100"
	if _, err := m.Recover(moved, printed); code(err) != CodeRecoveryIncorrect {
		t.Fatalf("slot moved to another key id %v", err)
	}
	// A slot that unwraps but disagrees with the check value is inconsistent.
	moved = state.clone()
	moved.Check = strings.Repeat("0", 64)
	if _, err := m.Recover(moved, printed); code(err) != CodeStateInvalid {
		t.Fatalf("mismatched check value %v", err)
	}
}

func TestCreateFailuresWriteNoWindowsSlot(t *testing.T) {
	backend := newFakeBackend()
	m, _ := NewManager("stable", backend, countingRandom())
	if _, _, err := m.Create(testHome, func([]byte) error { return errInjected }); !errors.Is(err, errInjected) {
		t.Fatalf("persist failure %v", err)
	}
	if len(backend.writes) != 0 {
		t.Fatal("persist failure still wrote the Windows slot")
	}
	if _, _, err := m.Create(testHome, nil); err == nil {
		t.Fatal("nil persist accepted")
	}
	backend.writeErr = errInjected
	var op *OperationError
	if _, _, err := m.Create(testHome, func([]byte) error { return nil }); !errors.As(err, &op) || op.Operation != "write" {
		t.Fatalf("write failure %v", err)
	}
	for _, home := range []string{"", "dh_short", "DH_00112233445566778899aabbccddeeff", "dh_00112233445566778899AABBCCDDEEFF"} {
		if _, _, err := m.Create(home, func([]byte) error { return nil }); code(err) != CodeStateInvalid {
			t.Fatalf("home %q: %v", home, err)
		}
	}
	short, _ := NewManager("dev", newFakeBackend(), func(size int) ([]byte, error) { return make([]byte, size-1), nil })
	if _, _, err := short.Create(testHome, func([]byte) error { return nil }); code(err) != CodeGenerationFailed {
		t.Fatalf("short random %v", err)
	}
	broken, _ := NewManager("dev", newFakeBackend(), func(int) ([]byte, error) { return nil, errInjected })
	if _, _, err := broken.Create(testHome, func([]byte) error { return nil }); !errors.Is(err, errInjected) {
		t.Fatalf("random failure %v", err)
	}
}

func TestUnlockFailures(t *testing.T) {
	m, backend, _, _, persisted := createKnown(t)
	state, _ := ParseState(persisted)
	backend.entries[kaTarget] = []byte("short")
	if _, err := m.Unlock(state); code(err) != CodeKeyInvalid {
		t.Fatalf("short key %v", err)
	}
	// A full-length key that is not this state's key is refused before use.
	backend.entries[kaTarget] = bytes.Repeat([]byte{0x5a}, KeyBytes)
	if _, err := m.Unlock(state); code(err) != CodeKeyInvalid {
		t.Fatalf("wrong slot key %v", err)
	}
	backend.readErr = errInjected
	if _, err := m.Unlock(state); !errors.Is(err, errInjected) {
		t.Fatalf("read failure %v", err)
	}
	stable, _ := NewManager("stable", newFakeBackend(), nil)
	if _, err := stable.Unlock(state); code(err) != CodeUnavailable {
		t.Fatalf("another channel must not find the dev slot: %v", err)
	}
}

func TestNewManagerValidation(t *testing.T) {
	for _, channel := range []string{"", "beta", "Dev", "prod"} {
		if _, err := NewManager(channel, newFakeBackend(), nil); code(err) != CodeInvalidChannel {
			t.Fatalf("channel %q: %v", channel, err)
		}
	}
	var typedNil *fakeBackend
	if _, err := NewManager("dev", typedNil, nil); code(err) != CodeBackendRequired {
		t.Fatalf("typed nil backend %v", err)
	}
	if _, err := NewManager("dev", nil, nil); code(err) != CodeBackendRequired {
		t.Fatalf("nil backend %v", err)
	}
}

func TestParseStateIsStrict(t *testing.T) {
	if _, err := ParseState([]byte(kaState)); err != nil {
		t.Fatal(err)
	}
	invalid := []string{
		strings.TrimSuffix(kaState, "\n"),
		kaState + "\n",
		strings.Replace(kaState, `{"check"`, `{ "check"`, 1),
		strings.Replace(kaState, `"check":"525b`, `"check":"525B`, 1),
		strings.Replace(kaState, `"check":"525bc403`, `"check":"`, 1),
		strings.Replace(kaState, `"version":1}`, `"version":1,"extra":true}`, 1),
		strings.Replace(kaState, `"key_id"`, `"Key_id"`, 1),
		strings.Replace(kaState, `"nonce":"5455`, `"nonce":"5455AA`, 1),
		strings.Replace(kaState, "feb16dae", "FEB16DAE", 1),
		strings.Replace(kaState, `"vk_`, `"key_`, 1),
		strings.Replace(kaState, `,"version":1}`, `}`, 1),
		strings.Replace(kaState, `"slots":[{`, `"slots":[{"kind":"recovery","nonce":"5455565758595a5b5c5d5e5f","salt":"4445464748494a4b4c4d4e4f50515253","wrapped":"feb16daeda29cf97d77e1684c426fe3b39287755de293c8f79880301fbcb05f80db241487130f296864834b076621b3f"},{`, 1),
		`{"slots":[]}`,
		"not json",
		strings.Repeat(" ", MaxStateBytes+1),
	}
	for _, content := range invalid {
		if _, err := ParseState([]byte(content)); code(err) != CodeStateInvalid {
			t.Fatalf("accepted or misclassified %q: %v", content, err)
		}
	}
	unsupported := []string{
		strings.Replace(kaState, `"version":1}`, `"version":3}`, 1),
		strings.Replace(kaState, `"kind":"recovery"`, `"kind":"passphrase"`, 1),
	}
	for _, content := range unsupported {
		if _, err := ParseState([]byte(content)); code(err) != CodeStateUnsupported {
			t.Fatalf("newer state %q: %v", content, err)
		}
	}
}

func TestSecretsNeverFormat(t *testing.T) {
	_, _, v, rk, _ := createKnown(t)
	printed := rk.Text()
	keyHex := "101112131415161718191a1b1c1d1e1f"
	outputs := []string{
		fmt.Sprintf("%v %+v %#v %s %q", v, v, v, v, v),
		fmt.Sprintf("%v %+v %#v %s %q", rk, rk, rk, rk, rk),
		fmt.Sprintf("%v %+v", &Error{Code: CodeRecoveryIncorrect}, &OperationError{Operation: "write", cause: errors.New(keyHex)}),
	}
	for _, out := range outputs {
		if strings.Contains(out, printed) || strings.Contains(out, strings.ReplaceAll(printed, "-", "")) || strings.Contains(out, keyHex) {
			t.Fatalf("secret in formatted output: %s", out)
		}
	}
	if strings.Contains(kaState, strings.ReplaceAll(printed, "-", "")) || strings.Contains(kaState, keyHex) {
		t.Fatal("secret in the state file")
	}
	v.Forget()
	if _, err := v.Subkey(PurposeDatabase); code(err) != CodeKeyInvalid {
		t.Fatal("forgotten vault still derives keys")
	}
	rk.Forget()
	if rk.Text() != "" {
		t.Fatal("forgotten recovery key still prints")
	}
}

//go:build windows

package datahome

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"careerhub.local/backend/internal/storage/runtimepaths"
	"careerhub.local/backend/internal/storage/sealedfile"
)

func TestEncryptedMarkerBytesAndParsing(t *testing.T) {
	raw, p := MarkerBytesFor("stable", homeID, EncryptedFormatVersion)
	if p != nil || string(raw) != `{"application":"CareerHub","channel":"stable","data_home_id":"`+homeID+`","format_version":3}`+"\n" {
		t.Fatalf("%s %v", raw, p)
	}
	info, p := ParseMarker(raw)
	if p != nil || *info != (Info{EncryptedFormatVersion, "stable", true, homeID}) {
		t.Fatal(info, p)
	}
	for _, format := range []int{0, 1, 4} {
		if _, p := MarkerBytesFor("stable", homeID, format); p == nil {
			t.Fatal("unknown format accepted", format)
		}
	}
	// The document migration never runs on an encrypted Home.
	if _, p := ParseMarkerForDocumentMigration(raw); p == nil || p.Code != "DATA_HOME_NEWER_THAN_APP" {
		t.Fatal("document migration accepted an encrypted Home", p)
	}
}

// Sealing is process-wide: this test must not run in parallel.
func TestAdmissionRequiresAnUnlockedEncryptedHome(t *testing.T) {
	plain, encrypted := t.TempDir(), t.TempDir()
	for dir, format := range map[string]int{plain: 2, encrypted: EncryptedFormatVersion} {
		raw, p := MarkerBytesFor("stable", homeID, format)
		if p != nil {
			t.Fatal(p)
		}
		if err := os.WriteFile(filepath.Join(dir, MarkerPath), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, p := Inspect(encrypted, nil); p == nil || p.Code != "DATA_HOME_LOCKED" {
		t.Fatal("locked Home admitted", p)
	}
	if info, p := Inspect(plain, nil); p != nil || info.FormatVersion != 2 {
		t.Fatal("plain Home refused", p)
	}

	key := bytes.Repeat([]byte{0x42}, sealedfile.KeyBytes)
	context := sealedfile.Context{DataHomeID: homeID, KeyID: "vk_000102030405060708090a0b0c0d0e0f"}
	disable, e := runtimepaths.EnableSealing(encrypted, key, context, runtimepaths.SealingRequireSealed)
	if e != nil {
		t.Fatal(e)
	}
	if info, p := Inspect(encrypted, nil); p != nil || info.FormatVersion != EncryptedFormatVersion {
		t.Fatal("unlocked Home refused", p)
	}
	disable()
	if _, p := Inspect(encrypted, nil); p == nil || p.Code != "DATA_HOME_LOCKED" {
		t.Fatal("Home admitted after its key was forgotten", p)
	}

	// A plain Home is never admitted where sealing is required.
	disable, e = runtimepaths.EnableSealing(plain, key, context, runtimepaths.SealingRequireSealed)
	if e != nil {
		t.Fatal(e)
	}
	defer disable()
	if _, p := Inspect(plain, nil); p == nil || p.Code != "DATA_HOME_UNAVAILABLE" {
		t.Fatal("plain Home admitted in a sealed process", p)
	}
}

// Sealing is process-wide: this test must not run in parallel.
func TestAnEncryptionJournalHoldsTheHomeForItsOwner(t *testing.T) {
	plain, encrypted := t.TempDir(), t.TempDir()
	for dir, format := range map[string]int{plain: 2, encrypted: EncryptedFormatVersion} {
		raw, p := MarkerBytesFor("stable", homeID, format)
		if p != nil {
			t.Fatal(p)
		}
		for name, content := range map[string][]byte{MarkerPath: raw, EncryptionRecoveryPath: []byte("{}")} {
			if err := os.WriteFile(filepath.Join(dir, name), content, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A plain Home midway through encryption is not admitted as plain.
	if _, p := Inspect(plain, nil); p == nil || p.Code != "DATA_HOME_RECOVERY_REQUIRED" {
		t.Fatal("plain Home with an encryption journal admitted", p)
	}
	key := bytes.Repeat([]byte{0x42}, sealedfile.KeyBytes)
	context := sealedfile.Context{DataHomeID: homeID, KeyID: "vk_000102030405060708090a0b0c0d0e0f"}
	disable, e := runtimepaths.EnableSealing(encrypted, key, context, runtimepaths.SealingRequireSealed)
	if e != nil {
		t.Fatal(e)
	}
	defer disable()
	if _, p := Inspect(encrypted, nil); p == nil || p.Code != "DATA_HOME_RECOVERY_REQUIRED" {
		t.Fatal("unlocked Home with an encryption journal admitted", p)
	}
	root, e := runtimepaths.Open(encrypted)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	// The owned form only adds the process claim, which a test cannot release.
	got, p := classifyRecovery(root, nil)
	if p != nil || *got != (RecoveryClassification{RecoverySingle, RecoveryEncryption, RecoveryMarkerInitialized}) {
		t.Fatal(got, p)
	}
}

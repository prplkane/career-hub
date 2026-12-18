package runtimepaths

import (
	"bytes"
	"testing"

	"careerhub.local/backend/internal/storage/sealedfile"
)

var (
	testSealContext = sealedfile.Context{DataHomeID: "dh_00112233445566778899aabbccddeeff", KeyID: "vk_000102030405060708090a0b0c0d0e0f"}
	testSealKey     = bytes.Repeat([]byte{0x42}, sealedfile.KeyBytes)
)

func TestSealedPathKeepsOnlyThePlainSet(t *testing.T) {
	for _, tc := range []struct {
		parts  []string
		sealed bool
	}{
		{nil, false},
		{[]string{MarkerFile}, false},
		{[]string{VaultKeyStateFile}, false},
		{[]string{"documents", "key_state.json"}, false},
		{[]string{"documents", "ledger.chdoc"}, false},
		{[]string{"documents", "files", "doc_0123456789abcdef0123456789abcdef.chdoc"}, false},
		{[]string{"documents", "objects", "ab", "blob"}, true},
		{[]string{"documents", "private.sqlite3"}, true},
		{[]string{"documents", "files", "a.chdoc"}, true},
		{[]string{"database", "career_hub.sqlite3"}, false},
		{[]string{"database", "career_hub.sqlite3-journal"}, false},
		{[]string{"database", "career_hub.sqlite3-wal"}, false},
		{[]string{"database", "career_hub.sqlite3-shm"}, false},
		{[]string{"session", "agent-connection.json"}, false},
		{[]string{"session", "other.json"}, true},
		{[]string{"areas", "session", "agent-connection.json"}, true},
		{[]string{RestoreJournalFile}, false},
		{[]string{EncryptionJournalFile}, false},
		{[]string{"areas", EncryptionJournalFile}, true},
		{[]string{"backups", "document-encryption-migration", "active.json"}, false},
		{[]string{"backups", "document-encryption-migration", "sec240_abc", "documents", "a.pdf"}, false},
		{[]string{"backups", "document-encryption-migration"}, true},
		{[]string{".career_hub_staging", "backups", "abc", "career_vault", "profile.yaml"}, false},
		{[]string{".career_hub_staging", "restores", "abc", "jobs", "a.yaml"}, false},
		{[]string{".career_hub_staging", "other", "a.yaml"}, true},
		{[]string{".career_hub_staging", "backups"}, true},
		{[]string{"backups", "restore-recovery", "restore_abc", "receipt.json"}, false},
		{[]string{"backups", "backup_abc.zip"}, false},
		{[]string{"backups", "nested", "manual.zip"}, false},
		{[]string{"backups", "sqlite-schema-recovery", "x.json"}, true},
		{[]string{"career_vault", "export.zip"}, true},
		{[]string{"areas", RestoreJournalFile}, true},
		{[]string{"profile.yaml"}, true},
		{[]string{"career_vault", MarkerFile}, true},
		{[]string{"career_vault", VaultKeyStateFile}, true},
		{[]string{"career_vault", "documents", "note.md"}, true},
		{[]string{"logs", "events.jsonl"}, true},
		{[]string{"database", "career_hub.sqlite3.bak"}, true},
		{[]string{".career_hub_staging", "x.yaml"}, true},
	} {
		if got := sealedPath(tc.parts); got != tc.sealed {
			t.Errorf("%v: sealed=%v, want %v", tc.parts, got, tc.sealed)
		}
	}
}

func TestSealedHomePathClassifiesHomeRelativePaths(t *testing.T) {
	for relative, want := range map[string]bool{"career_vault/profile.yaml": true, "documents/files/doc_0123456789abcdef0123456789abcdef.chdoc": false, "documents/files/a.chdoc": true, "applications/career_hub.sqlite3": false, MarkerFile: false} {
		if got, e := SealedHomePath(relative); e != nil || got != want {
			t.Errorf("%s: %v %v", relative, got, e)
		}
	}
	if _, e := SealedHomePath("../escape"); e == nil {
		t.Fatal("invalid path classified")
	}
}

func TestPublicationLimitAcceptsOnlyKnownCeilings(t *testing.T) {
	overhead := int64(sealedfile.Overhead)
	for _, limit := range []int64{MaxReadBytes, MaxObjectReadBytes, MaxReadBytes + overhead, MaxObjectReadBytes + overhead} {
		if !publicationLimit(limit) {
			t.Errorf("limit %d refused", limit)
		}
	}
	for _, limit := range []int64{0, MaxReadBytes - 1, MaxReadBytes + 1, MaxObjectReadBytes + overhead + 1} {
		if publicationLimit(limit) {
			t.Errorf("limit %d accepted", limit)
		}
	}
}

func TestEnableSealingRefusesInvalidInput(t *testing.T) {
	home := t.TempDir()
	for _, tc := range []struct {
		key     []byte
		context sealedfile.Context
		mode    SealingMode
	}{
		{testSealKey[:31], testSealContext, SealingRequireSealed},
		{testSealKey, sealedfile.Context{}, SealingRequireSealed},
		{testSealKey, testSealContext, 0},
		{testSealKey, testSealContext, SealingRequireSealed + 1},
	} {
		if disable, e := EnableSealing(home, tc.key, tc.context, tc.mode); e == nil || e.Code != "SEALING_INVALID" {
			if disable != nil {
				disable()
			}
			t.Fatalf("invalid sealing accepted: %v", e)
		}
	}
	if disable, e := EnableSealing(home+"-missing", testSealKey, testSealContext, SealingRequireSealed); e == nil {
		disable()
		t.Fatal("missing home accepted")
	}
}

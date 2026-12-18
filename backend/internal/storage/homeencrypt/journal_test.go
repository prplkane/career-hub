package homeencrypt

import (
	"strings"
	"testing"

	"careerhub.local/backend/internal/storage/runtimepaths"
)

func validJournal() journal {
	return journal{
		Version:    journalVersion,
		DataHomeID: "dh_0123456789abcdef0123456789abcdef",
		Channel:    "stable",
		KeyID:      "vk_000102030405060708090a0b0c0d0e0f",
		Backup:     storedFile{Path: "backups/pre-encryption-" + strings.Repeat("a", 32) + ".zip", Size: 10, SHA256: strings.Repeat("b", 64)},
	}
}

func TestJournalRoundTripsAndRefusesAnythingElse(t *testing.T) {
	trimmed := validJournal()
	size := runtimepaths.MaxObjectReadBytes + 100
	trimmed.Log = &logTrim{Size: size, SHA256: strings.Repeat("c", 64), KeepFrom: size - 10}
	for _, j := range []journal{validJournal(), trimmed} {
		raw, p := encodeJournal(j)
		if p != nil {
			t.Fatal(p)
		}
		got, p := parseJournal(raw)
		if p != nil || got.KeyID != j.KeyID || (got.Log == nil) != (j.Log == nil) {
			t.Fatal(got, p)
		}
	}
	raw, _ := encodeJournal(validJournal())
	for name, bad := range map[string]string{
		"unknown field": strings.Replace(string(raw), `{"version"`, `{"extra":1,"version"`, 1),
		"not canonical": strings.Replace(string(raw), `,"channel"`, `, "channel"`, 1),
		"trailing":      string(raw) + "{}",
		"no newline":    strings.TrimSuffix(string(raw), "\n"),
		"version":       strings.Replace(string(raw), `"version":1`, `"version":2`, 1),
		"channel":       strings.Replace(string(raw), `"stable"`, `"beta"`, 1),
		"backup name":   strings.Replace(string(raw), "pre-encryption-", "manual-", 1),
	} {
		if _, p := parseJournal([]byte(bad)); p == nil {
			t.Errorf("%s accepted", name)
		}
	}
	for name, change := range map[string]func(*journal){
		"small log":      func(j *journal) { j.Log = &logTrim{Size: 10, SHA256: strings.Repeat("c", 64), KeepFrom: 0} },
		"keep too early": func(j *journal) { j.Log = &logTrim{Size: size, SHA256: strings.Repeat("c", 64), KeepFrom: 50} },
		"keep past end":  func(j *journal) { j.Log = &logTrim{Size: size, SHA256: strings.Repeat("c", 64), KeepFrom: size + 1} },
		"empty backup":   func(j *journal) { j.Backup.Size = 0 },
		"bad digest":     func(j *journal) { j.Backup.SHA256 = strings.Repeat("B", 64) },
	} {
		j := validJournal()
		change(&j)
		if _, p := encodeJournal(j); p == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestClassifyDecidesEveryPathOnce(t *testing.T) {
	for path, want := range map[string]class{
		"jobs/a.txt":                                                    classSealed,
		"career_vault/logs/intake.jsonl":                                classSealed,
		".career_hub_registry_transaction.json":                         classSealed,
		runtimepaths.MarkerFile:                                         classPlain,
		runtimepaths.VaultKeyStateFile:                                  classPlain,
		runtimepaths.EncryptionJournalFile:                              classPlain,
		runtimepaths.AgentConnectionFile:                                classPlain,
		"documents/key_state.json":                                      classPlain,
		"documents/ledger.chdoc":                                        classPlain,
		"documents/files/doc_0123456789abcdef0123456789abcdef.chdoc":    classPlain,
		"documents/objects/ab/blob":                                     classSealed,
		databasePath:                                                    classDatabase,
		"applications/Career_Hub.sqlite3":                               classDatabase,
		databasePath + "-journal":                                       classCompanion,
		databasePath + "-wal":                                           classCompanion,
		stagedDatabasePath:                                              classForeign,
		"jobs/other.sqlite3":                                            classForeign,
		"other.sqlite3":                                                 classForeign,
		"backups/old.zip":                                               classRemainder,
		"backups/restore-recovery/restore_1/receipt.json":               classRemainder,
		".career_hub_staging/backups/1/applications/career_hub.sqlite3": classRemainder,
		"backups/document-encryption-migration/sec240_1/documents/a":    classRemainder,
	} {
		got, p := classify(path)
		if p != nil || got != want {
			t.Errorf("%s: class %v %v, want %v", path, got, p, want)
		}
	}
}

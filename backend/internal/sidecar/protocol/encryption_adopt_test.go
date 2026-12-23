package protocol

import (
	"fmt"
	"strings"
	"testing"
)

func adoptPayload(command string) map[string]any {
	p := recoveryMaintenancePayload(command)
	p["confirm_writers_stopped"] = true
	p["archive_relative_path"] = "backups/moving.zip"
	if command == EncryptionAdoptCommand {
		p["recovery_key"] = "m4x9 k2pq-ABCD"
	}
	return p
}

func TestEncryptionAdoptAndImportValidation(t *testing.T) {
	got, err := ParseEncryptionMaintenance(adoptPayload(EncryptionAdoptCommand), PathOptions{Style: Windows})
	requireCode(t, err, "")
	if got.Command != EncryptionAdoptCommand || got.ArchiveRelativePath != "backups/moving.zip" || got.RecoveryKey != "m4x9 k2pq-ABCD" {
		t.Fatal(got)
	}
	got, err = ParseEncryptionMaintenance(adoptPayload(EncryptionImportKeysCommand), PathOptions{Style: Windows})
	requireCode(t, err, "")
	if got.Command != EncryptionImportKeysCommand || got.ArchiveRelativePath != "backups/moving.zip" || got.RecoveryKey != "" {
		t.Fatal(got)
	}
	for _, command := range []string{EncryptionAdoptCommand, EncryptionImportKeysCommand} {
		for _, tc := range []struct {
			field string
			value any
			code  string
		}{
			{"archive_relative_path", "moving.zip", "SIDECAR_BACKUP_DESTINATION_INVALID"},
			{"archive_relative_path", "backups/../moving.zip", "SIDECAR_BACKUP_DESTINATION_INVALID"},
			{"archive_relative_path", `backups\moving.zip`, "SIDECAR_BACKUP_DESTINATION_INVALID"},
			{"archive_relative_path", 7, "SIDECAR_BACKUP_DESTINATION_INVALID"},
			{"confirm_writers_stopped", false, "SIDECAR_MAINTENANCE_CONFIRMATION_INVALID"},
			{"recovery_key_saved_for", "vk_" + strings.Repeat("a", 32), "SIDECAR_RECORD_INVALID_FIELDS"},
		} {
			p := adoptPayload(command)
			p[tc.field] = tc.value
			_, err := ParseEncryptionMaintenance(p, PathOptions{Style: Windows})
			requireCode(t, err, tc.code)
		}
		p := adoptPayload(command)
		delete(p, "archive_relative_path")
		_, err := ParseEncryptionMaintenance(p, PathOptions{Style: Windows})
		requireCode(t, err, "SIDECAR_RECORD_INVALID_FIELDS")
	}
	// Only adopt carries a key, and only a typed one.
	p := adoptPayload(EncryptionImportKeysCommand)
	p["recovery_key"] = "ABCD"
	_, err = ParseEncryptionMaintenance(p, PathOptions{Style: Windows})
	requireCode(t, err, "SIDECAR_RECORD_INVALID_FIELDS")
	p = adoptPayload(EncryptionAdoptCommand)
	delete(p, "recovery_key")
	_, err = ParseEncryptionMaintenance(p, PathOptions{Style: Windows})
	requireCode(t, err, "SIDECAR_RECORD_INVALID_FIELDS")
	for _, key := range []any{"", "  - ", strings.Repeat("A", 129), "ABCD\n", "ABCD\tEFGH", "ÄBCD", 12} {
		p := adoptPayload(EncryptionAdoptCommand)
		p["recovery_key"] = key
		_, err := ParseEncryptionMaintenance(p, PathOptions{Style: Windows})
		requireCode(t, err, "SIDECAR_RECORD_INVALID_FIELDS")
	}
}

func TestEncryptionAdoptRecords(t *testing.T) {
	record, err := EncryptionFinishedRecord(EncryptionAdoptedEvent, 2)
	if err != nil || record["event"] != EncryptionAdoptedEvent || fmt.Sprint(record["remainder_count"]) != "2" || len(record) != 3 {
		t.Fatal(record, err)
	}
	record, err = EncryptionKeysImportedRecord(1)
	if err != nil || record["event"] != EncryptionKeysImportedEvent || fmt.Sprint(record["imported_count"]) != "1" || len(record) != 3 {
		t.Fatal(record, err)
	}
	for _, count := range []int{-1, maxImportedKeys + 1} {
		if _, err := EncryptionKeysImportedRecord(count); err == nil {
			t.Fatal("count", count)
		}
	}
}

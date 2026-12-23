package protocol

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Commands that encrypt a plain Data Home and clean up the plaintext it keeps.
// Each runs in its own maintenance child, which claims the Home until it exits.
const (
	EncryptionPrepareCommand          = "data_home_encryption_prepare"
	EncryptionMigrateCommand          = "data_home_encryption_migrate"
	EncryptionRecoverCommand          = "data_home_encryption_recover"
	EncryptionRemaindersCommand       = "data_home_encryption_remainders"
	EncryptionRemoveRemaindersCommand = "data_home_encryption_remainders_remove"
	EncryptionAdoptCommand            = "data_home_encryption_adopt"
	EncryptionImportKeysCommand       = "data_home_encryption_import_keys"

	EncryptionPreparedEvent          = "data_home_encryption_prepared"
	EncryptionMigratedEvent          = "data_home_encryption_migrated"
	EncryptionRecoveredEvent         = "data_home_encryption_recovered"
	EncryptionRemaindersEvent        = "data_home_encryption_remainders_listed"
	EncryptionRemaindersRemovedEvent = "data_home_encryption_remainders_removed"
	EncryptionAdoptedEvent           = "data_home_encryption_adopted"
	EncryptionKeysImportedEvent      = "data_home_encryption_keys_imported"

	// MaxRemainderRemovals bounds one removal request so that it and its
	// result fit in one record.
	MaxRemainderRemovals = 64
	// maxRemainderPathBytes bounds a listed path; a longer one is listed
	// without it.
	maxRemainderPathBytes = 512
	// maxRemainderOffset bounds where a listing page starts.
	maxRemainderOffset = 1 << 20
	// maxTypedRecoveryKeyBytes bounds a recovery key as the owner typed it.
	maxTypedRecoveryKeyBytes = 128
	// maxImportedKeys bounds the document key count a record reports.
	maxImportedKeys = 1 << 16
)

// EncryptionRequest is one encryption maintenance command. RecoveryKeySavedFor
// is set for migrate, DropOlderLogLines for recover (the owner chose to finish
// without the backup holding the legacy log's older lines), Offset for the
// remainder list (the page starts at that item) and Remove for removal.
// ArchiveRelativePath names the encrypted backup for adopt and key import;
// RecoveryKey is the key the owner typed for adopt. It is never logged,
// returned or placed in an error.
type EncryptionRequest struct {
	Command             string
	Start               StartRecord
	RecoveryKeySavedFor string
	DropOlderLogLines   bool
	Offset              int
	Remove              []string
	ArchiveRelativePath string
	RecoveryKey         string
}

// IsEncryptionCommand reports whether command is an encryption command.
func IsEncryptionCommand(command string) bool {
	return oneOf(command, EncryptionPrepareCommand, EncryptionMigrateCommand, EncryptionRecoverCommand,
		EncryptionRemaindersCommand, EncryptionRemoveRemaindersCommand, EncryptionAdoptCommand, EncryptionImportKeysCommand)
}

// ParseEncryptionMaintenance reads an encryption command. Each one states
// that every writer is stopped. Migrate repeats the key id prepare returned,
// as the owner's confirmation that its recovery key is saved; removal names
// the confirmed remainders by fingerprint. Adopt names an encrypted backup
// under backups/ and carries the recovery key the owner typed; key import
// names the same backup.
func ParseEncryptionMaintenance(payload map[string]any, paths PathOptions) (EncryptionRequest, error) {
	var request EncryptionRequest
	command, ok := payload["command"].(string)
	if !ok || !IsEncryptionCommand(command) {
		return request, failure("SIDECAR_COMMAND_UNSUPPORTED")
	}
	fields := []string{"command", "protocol_version", "data_root", "resource_root", "channel", "confirm_writers_stopped"}
	switch command {
	case EncryptionMigrateCommand:
		fields = append(fields, "recovery_key_saved_for")
	case EncryptionRemoveRemaindersCommand:
		fields = append(fields, "remove")
	case EncryptionRemaindersCommand:
		if _, present := payload["offset"]; present {
			fields = append(fields, "offset")
		}
	case EncryptionRecoverCommand:
		if _, present := payload["confirm_drop_older_log_lines"]; present {
			fields = append(fields, "confirm_drop_older_log_lines")
		}
	case EncryptionAdoptCommand:
		fields = append(fields, "archive_relative_path", "recovery_key")
	case EncryptionImportKeysCommand:
		fields = append(fields, "archive_relative_path")
	}
	if !exactFields(payload, fields...) {
		return request, failure("SIDECAR_RECORD_INVALID_FIELDS")
	}
	base := map[string]any{"confirm": payload["confirm_writers_stopped"]}
	for _, field := range fields[:5] {
		base[field] = payload[field]
	}
	start, err := parseConfirmedRecoveryMaintenance(base, paths, command)
	if err != nil {
		return request, err
	}
	request.Command, request.Start = command, start
	switch command {
	case EncryptionMigrateCommand:
		keyID, ok := payload["recovery_key_saved_for"].(string)
		if !ok || !validVaultKeyID(keyID) {
			return EncryptionRequest{}, failure("SIDECAR_MAINTENANCE_CONFIRMATION_INVALID")
		}
		request.RecoveryKeySavedFor = keyID
	case EncryptionRecoverCommand:
		// Present only as the owner's explicit choice.
		if raw, present := payload["confirm_drop_older_log_lines"]; present {
			if confirmed, ok := raw.(bool); !ok || !confirmed {
				return EncryptionRequest{}, failure("SIDECAR_MAINTENANCE_CONFIRMATION_INVALID")
			}
			request.DropOlderLogLines = true
		}
	case EncryptionRemaindersCommand:
		if raw, present := payload["offset"]; present {
			offset, ok := boundedInteger(raw, maxRemainderOffset)
			if !ok {
				return EncryptionRequest{}, failure("SIDECAR_RECORD_INVALID_FIELDS")
			}
			request.Offset = offset
		}
	case EncryptionAdoptCommand, EncryptionImportKeysCommand:
		archive, ok := payload["archive_relative_path"].(string)
		if !ok || !ValidBackupArchivePath(archive) {
			return EncryptionRequest{}, failure("SIDECAR_BACKUP_DESTINATION_INVALID")
		}
		request.ArchiveRelativePath = archive
		if command == EncryptionAdoptCommand {
			// Checked here only for shape; the vault reads any case, with or
			// without hyphens and spaces, and reports a malformed key itself.
			key, ok := payload["recovery_key"].(string)
			if !ok || !typedRecoveryKey(key) {
				return EncryptionRequest{}, failure("SIDECAR_RECORD_INVALID_FIELDS")
			}
			request.RecoveryKey = key
		}
	case EncryptionRemoveRemaindersCommand:
		values, ok := payload["remove"].([]any)
		if !ok || len(values) == 0 || len(values) > MaxRemainderRemovals {
			return EncryptionRequest{}, failure("SIDECAR_MAINTENANCE_CONFIRMATION_INVALID")
		}
		seen := map[string]bool{}
		for _, raw := range values {
			value, ok := raw.(string)
			if !ok || !lowerHexOf(value, 64) || seen[value] {
				return EncryptionRequest{}, failure("SIDECAR_MAINTENANCE_CONFIRMATION_INVALID")
			}
			seen[value] = true
			request.Remove = append(request.Remove, value)
		}
	}
	return request, nil
}

// EncryptionPreparedRecord carries the recovery key to the app, which shows it
// to the owner once. It is the only record that carries key material: the
// app must show it and never store or log it. KeyID names the key it opens.
func EncryptionPreparedRecord(keyID, recoveryKey string) (map[string]any, error) {
	if !validVaultKeyID(keyID) || !validRecoveryKeyText(recoveryKey) {
		return nil, failure("SIDECAR_OUTPUT_INVALID")
	}
	return map[string]any{
		"event": EncryptionPreparedEvent, "protocol_version": Version,
		"key_id": keyID, "recovery_key": recoveryKey,
	}, nil
}

// EncryptionFinishedRecord reports a finished migration, recovery or adoption
// and how many remainders it left for the owner to review.
func EncryptionFinishedRecord(event string, remainderCount int) (map[string]any, error) {
	if !oneOf(event, EncryptionMigratedEvent, EncryptionRecoveredEvent, EncryptionAdoptedEvent) || remainderCount < 0 {
		return nil, failure("SIDECAR_OUTPUT_INVALID")
	}
	return map[string]any{"event": event, "protocol_version": Version, "remainder_count": remainderCount}, nil
}

// EncryptionKeysImportedRecord reports how many document keys an import
// stored; keys already present are not counted.
func EncryptionKeysImportedRecord(imported int) (map[string]any, error) {
	if imported < 0 || imported > maxImportedKeys {
		return nil, failure("SIDECAR_OUTPUT_INVALID")
	}
	return map[string]any{"event": EncryptionKeysImportedEvent, "protocol_version": Version, "imported_count": imported}, nil
}

// RemainderOutput is one listed remainder. Path is Home-relative.
type RemainderOutput struct {
	Path, Kind, Fingerprint string
	Files                   int
	Bytes                   int64
	OlderLogLines           bool
}

var remainderKinds = []string{"archive", "unrecognised_archive", "restore_copy", "document_copy", "staging", "other"}

// EncryptionRemaindersRecord lists the remainders. Unlike other maintenance
// records it carries Home-relative paths, because the owner decides on each
// item by what it is; they go only to the app that started this child. items
// is the whole listing in its fixed order. The record shows one page: from
// offset, as many items as fit in one record, and next_offset, where the next
// page starts (remainder_count when this page reaches the end). It also
// reports the totals of the whole listing.
func EncryptionRemaindersRecord(items []RemainderOutput, offset, encryptedBackups int) (map[string]any, error) {
	if encryptedBackups < 0 || offset < 0 || offset > maxRemainderOffset {
		return nil, failure("SIDECAR_OUTPUT_INVALID")
	}
	var total int64
	entries := make([]any, 0, len(items))
	for _, item := range items {
		if !oneOf(item.Kind, remainderKinds...) || !lowerHexOf(item.Fingerprint, 64) || item.Files < 0 || item.Bytes < 0 {
			return nil, failure("SIDECAR_OUTPUT_INVALID")
		}
		total += item.Bytes
		entry := map[string]any{
			"kind": item.Kind, "fingerprint": item.Fingerprint, "files": item.Files,
			"bytes": item.Bytes, "older_log_lines": item.OlderLogLines, "path": "",
		}
		if validRemainderPath(item.Path) {
			entry["path"] = item.Path
		}
		entries = append(entries, entry)
	}
	offset = min(offset, len(entries))
	record := map[string]any{
		"event": EncryptionRemaindersEvent, "protocol_version": Version,
		"remainder_count": len(items), "remainder_bytes": total, "encrypted_backup_count": encryptedBackups,
		"offset": offset, "next_offset": len(entries), "remainders": []any{},
	}
	// The page grows while the record, with next_offset at its widest, still
	// fits: each further item costs its encoding and one comma.
	var empty bytes.Buffer
	if err := encodeValue(&empty, record, 0); err != nil {
		return nil, failure("SIDECAR_OUTPUT_INVALID")
	}
	size, shown := empty.Len(), 0
	for _, entry := range entries[offset:] {
		var encoded bytes.Buffer
		if err := encodeValue(&encoded, entry, 0); err != nil {
			return nil, failure("SIDECAR_OUTPUT_INVALID")
		}
		cost := encoded.Len()
		if shown > 0 {
			cost++
		}
		if size+cost > MaxRecordBytes {
			break
		}
		size += cost
		shown++
	}
	record["remainders"] = entries[offset : offset+shown]
	record["next_offset"] = offset + shown
	if _, err := EncodeRecord(record); err != nil {
		return nil, failure("SIDECAR_OUTPUT_INVALID")
	}
	return record, nil
}

// RemovalOutput is one removal's outcome: Code is empty when it was deleted.
type RemovalOutput struct{ Fingerprint, Code string }

// EncryptionRemovedRecord reports each removal in request order, how many
// remainders are left, and errorCode when the removal stopped part way. A
// negative remaining count is unknown and is sent as null. The app lists the
// remainders again to show what is left.
func EncryptionRemovedRecord(outcomes []RemovalOutput, remaining int, errorCode string) (map[string]any, error) {
	if len(outcomes) > MaxRemainderRemovals || (errorCode != "" && !validCode(errorCode)) || (remaining < 0) != (errorCode != "") {
		return nil, failure("SIDECAR_OUTPUT_INVALID")
	}
	listed := []any{}
	for _, outcome := range outcomes {
		if !lowerHexOf(outcome.Fingerprint, 64) || (outcome.Code != "" && !validCode(outcome.Code)) {
			return nil, failure("SIDECAR_OUTPUT_INVALID")
		}
		result := outcome.Code
		if result == "" {
			result = "removed"
		}
		listed = append(listed, map[string]any{"fingerprint": outcome.Fingerprint, "result": result})
	}
	var count any = remaining
	if remaining < 0 {
		count = nil
	}
	return map[string]any{
		"event": EncryptionRemaindersRemovedEvent, "protocol_version": Version,
		"outcomes": listed, "remainder_count": count, "error_code": errorCode,
	}, nil
}

func validVaultKeyID(value string) bool {
	return strings.HasPrefix(value, "vk_") && lowerHexOf(value[len("vk_"):], 32)
}

// validRecoveryKeyText accepts nine hyphenated groups of four characters of
// Crockford's base32 alphabet.
func validRecoveryKeyText(value string) bool {
	if len(value) != 9*4+8 {
		return false
	}
	for i, c := range value {
		if i%5 == 4 {
			if c != '-' {
				return false
			}
			continue
		}
		if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z') || strings.ContainsRune("ILOU", c) {
			return false
		}
	}
	return true
}

// typedRecoveryKey accepts letters, digits, hyphens and spaces, with at least
// one letter or digit.
func typedRecoveryKey(value string) bool {
	if len(value) > maxTypedRecoveryKeyBytes {
		return false
	}
	seen := false
	for _, c := range value {
		switch {
		case c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z':
			seen = true
		case c == '-' || c == ' ':
		default:
			return false
		}
	}
	return seen
}

func validRemainderPath(value string) bool {
	if value == "" || len(value) > maxRemainderPathBytes || !utf8.ValidString(value) || strings.ContainsAny(value, "\\:\x00") {
		return false
	}
	if !strings.HasPrefix(value, "backups/") && !strings.HasPrefix(value, ".career_hub_staging/") {
		return false
	}
	for _, part := range strings.Split(value, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func validCode(value string) bool {
	if value == "" || len(value) > 128 || value[0] < 'A' || value[0] > 'Z' {
		return false
	}
	for _, c := range value {
		if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// boundedInteger reads a non-negative integer no larger than limit, written
// in canonical decimal on the wire.
func boundedInteger(value any, limit int) (int, bool) {
	var n int
	switch v := value.(type) {
	case json.Number:
		parsed, err := strconv.Atoi(string(v))
		if err != nil || strconv.Itoa(parsed) != string(v) {
			return 0, false
		}
		n = parsed
	case int:
		n = v
	default:
		return 0, false
	}
	return n, n >= 0 && n <= limit
}

func lowerHexOf(value string, size int) bool {
	if len(value) != size {
		return false
	}
	for _, c := range value {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

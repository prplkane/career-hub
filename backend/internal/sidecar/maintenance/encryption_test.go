package maintenance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"careerhub.local/backend/internal/sidecar/protocol"
	"careerhub.local/backend/internal/sidecar/startup"
	"careerhub.local/backend/internal/storage/homeencrypt"
	"careerhub.local/backend/internal/storage/vaultkey"
)

type memoryVaultSlots map[string][]byte

func (m memoryVaultSlots) Write(target string, secret []byte) error {
	m[target] = bytes.Clone(secret)
	return nil
}
func (m memoryVaultSlots) Read(target string) ([]byte, bool, error) {
	value, ok := m[target]
	return bytes.Clone(value), ok, nil
}
func (m memoryVaultSlots) Delete(target string) (bool, error) {
	_, ok := m[target]
	delete(m, target)
	return ok, nil
}

func encryptionRequest(command string) string {
	payload := map[string]any{"command": command, "protocol_version": 1, "data_root": fixtureDataRoot,
		"resource_root": fixtureResourceRoot, "channel": "dev", "confirm_writers_stopped": true}
	switch command {
	case protocol.EncryptionMigrateCommand:
		payload["recovery_key_saved_for"] = "vk_" + strings.Repeat("a", 32)
	case protocol.EncryptionRemoveRemaindersCommand:
		payload["remove"] = []string{strings.Repeat("b", 64), strings.Repeat("c", 64)}
	case protocol.EncryptionAdoptCommand:
		payload["archive_relative_path"] = "backups/moving.zip"
		payload["recovery_key"] = "M4X9-K2PQ"
	case protocol.EncryptionImportKeysCommand:
		payload["archive_relative_path"] = "backups/moving.zip"
	}
	raw, _ := json.Marshal(payload)
	return string(raw) + "\n"
}

func runEncryption(t *testing.T, command string, execute executeEncryption) (map[string]any, int, string) {
	t.Helper()
	var output bytes.Buffer
	unlocked := ""
	status := runProcess(context.Background(), strings.NewReader(encryptionRequest(command)), &output, processDependencies{
		encryption: execute,
		unlock:     func(dataRoot, channel string) { unlocked = dataRoot + "|" + channel },
	})
	// Every command unlocks the Home first, so the remainder commands see
	// an encrypted Home's vault.
	if unlocked != fixtureDataRoot+"|dev" {
		t.Fatalf("%s: unlock %q", command, unlocked)
	}
	return decodeOutput(t, &output), status, output.String()
}

func TestEncryptionMaintenanceRecords(t *testing.T) {
	manager, err := vaultkey.NewManager("dev", memoryVaultSlots{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	vault, recovery, err := manager.Create("dh_"+strings.Repeat("a", 32), func([]byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	keyID, keyText := vault.State().KeyID, recovery.Text()
	vault.Forget()

	record, status, _ := runEncryption(t, protocol.EncryptionPrepareCommand, func(_ context.Context, request protocol.EncryptionRequest) (startup.EncryptionOutcome, error) {
		if request.Command != protocol.EncryptionPrepareCommand || request.Start.DataRoot != fixtureDataRoot {
			t.Fatal(request)
		}
		return startup.EncryptionOutcome{Prepared: homeencrypt.Prepared{RecoveryKey: recovery, KeyID: keyID}}, nil
	})
	if status != 0 || record["event"] != protocol.EncryptionPreparedEvent || record["recovery_key"] != keyText || record["key_id"] != keyID {
		t.Fatal(status, record)
	}
	if recovery.Text() != "" {
		t.Fatal("the child kept the recovery key after sending it")
	}

	record, status, raw := runEncryption(t, protocol.EncryptionMigrateCommand, func(_ context.Context, request protocol.EncryptionRequest) (startup.EncryptionOutcome, error) {
		if request.RecoveryKeySavedFor != "vk_"+strings.Repeat("a", 32) {
			t.Fatal(request)
		}
		return startup.EncryptionOutcome{Result: homeencrypt.Result{BackupRelativePath: "backups/pre-encryption-x.zip", Remainders: []string{"backups/pre-encryption-x.zip", "backups/old.zip"}}}, nil
	})
	if status != 0 || record["event"] != protocol.EncryptionMigratedEvent || fmt.Sprint(record["remainder_count"]) != "2" || strings.Contains(raw, "backups/") {
		t.Fatal(status, record)
	}

	record, status, _ = runEncryption(t, protocol.EncryptionRemaindersCommand, func(context.Context, protocol.EncryptionRequest) (startup.EncryptionOutcome, error) {
		return startup.EncryptionOutcome{Listing: homeencrypt.Listing{
			Remainders:       []homeencrypt.Remainder{{Path: "backups/old.zip", Kind: homeencrypt.RemainderArchive, Files: 1, Bytes: 10, Fingerprint: strings.Repeat("d", 64), OlderLogLines: true}},
			EncryptedBackups: []string{"backups/encrypted.zip"},
		}}, nil
	})
	listed := record["remainders"].([]any)
	if status != 0 || len(listed) != 1 || listed[0].(map[string]any)["path"] != "backups/old.zip" || listed[0].(map[string]any)["older_log_lines"] != true || fmt.Sprint(record["encrypted_backup_count"]) != "1" {
		t.Fatal(status, record)
	}

	// A removal that stops part way still reports what it removed.
	record, status, _ = runEncryption(t, protocol.EncryptionRemoveRemaindersCommand, func(_ context.Context, request protocol.EncryptionRequest) (startup.EncryptionOutcome, error) {
		if len(request.Remove) != 2 {
			t.Fatal(request)
		}
		return startup.EncryptionOutcome{Removed: homeencrypt.RemoveResult{Outcomes: []homeencrypt.RemovalOutcome{{Fingerprint: request.Remove[0], Path: "backups/old.zip"}}}}, &homeencrypt.Error{Code: "ENCRYPTION_CANCELED"}
	})
	outcomes := record["outcomes"].([]any)
	if status != 4 || record["event"] != protocol.EncryptionRemaindersRemovedEvent || record["error_code"] != "ENCRYPTION_CANCELED" || record["remainder_count"] != nil ||
		len(outcomes) != 1 || outcomes[0].(map[string]any)["result"] != "removed" {
		t.Fatal(status, record)
	}
}

func TestEncryptionAdoptRecordsNeverCarryTheKey(t *testing.T) {
	record, status, raw := runEncryption(t, protocol.EncryptionAdoptCommand, func(_ context.Context, request protocol.EncryptionRequest) (startup.EncryptionOutcome, error) {
		if request.RecoveryKey != "M4X9-K2PQ" || request.ArchiveRelativePath != "backups/moving.zip" {
			t.Fatal(request)
		}
		return startup.EncryptionOutcome{Result: homeencrypt.Result{Remainders: []string{"backups/pre-encryption-x.zip"}}}, nil
	})
	if status != 0 || record["event"] != protocol.EncryptionAdoptedEvent || fmt.Sprint(record["remainder_count"]) != "1" || strings.Contains(raw, "M4X9") || strings.Contains(raw, "backups/") {
		t.Fatal(status, record)
	}
	for _, code := range []string{"ENCRYPTION_RECOVERY_KEY_INCORRECT", "ENCRYPTION_ADOPT_HOME_NOT_FRESH", "ENCRYPTION_ARCHIVE_PLAIN"} {
		record, status, raw = runEncryption(t, protocol.EncryptionAdoptCommand, func(context.Context, protocol.EncryptionRequest) (startup.EncryptionOutcome, error) {
			return startup.EncryptionOutcome{}, &homeencrypt.Error{Code: code}
		})
		if status != 4 || record["error_code"] != code || strings.Contains(raw, "M4X9") {
			t.Fatal(code, status, record)
		}
	}
	record, status, _ = runEncryption(t, protocol.EncryptionImportKeysCommand, func(_ context.Context, request protocol.EncryptionRequest) (startup.EncryptionOutcome, error) {
		if request.RecoveryKey != "" || request.ArchiveRelativePath != "backups/moving.zip" {
			t.Fatal(request)
		}
		return startup.EncryptionOutcome{Imported: 3}, nil
	})
	if status != 0 || record["event"] != protocol.EncryptionKeysImportedEvent || fmt.Sprint(record["imported_count"]) != "3" {
		t.Fatal(status, record)
	}
}

func TestEncryptionMaintenanceCodes(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&homeencrypt.Error{Code: "ENCRYPTION_BACKUP_MISSING"}, "ENCRYPTION_BACKUP_MISSING"},
		{&homeencrypt.Error{Code: "ENCRYPTION_RECOVERY_KEY_CONFIRMATION_STALE"}, "ENCRYPTION_RECOVERY_KEY_CONFIRMATION_STALE"},
		{&homeencrypt.Error{Code: "DATA_HOME_LOCKED"}, "DATA_HOME_LOCKED"},
		{&homeencrypt.Error{Code: "ENCRYPTION_PRIVATE_DETAIL"}, "ENCRYPTION_FAILED"},
		{&startup.Error{Code: "DATA_HOME_IN_USE"}, "DATA_HOME_IN_USE"},
		{errors.New("D:\\data\\fixture private"), "ENCRYPTION_FAILED"},
	} {
		err := tc.err
		record, status, raw := runEncryption(t, protocol.EncryptionRecoverCommand, func(context.Context, protocol.EncryptionRequest) (startup.EncryptionOutcome, error) {
			return startup.EncryptionOutcome{}, err
		})
		if status != 4 || record["event"] != "error" || record["error_code"] != tc.want || strings.Contains(raw, "private") || strings.Contains(raw, "fixture") {
			t.Fatal(tc.want, status, record)
		}
	}
	record, status, raw := runEncryption(t, protocol.EncryptionPrepareCommand, func(context.Context, protocol.EncryptionRequest) (startup.EncryptionOutcome, error) {
		panic("private native detail")
	})
	if status != 4 || record["error_code"] != "ENCRYPTION_FAILED" || strings.Contains(raw, "private") {
		t.Fatal(status, record)
	}
}

// Every fixed code the encryption owner can return reaches the app as itself.
func TestEncryptionCodesAreAllowed(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "storage", "homeencrypt", "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	pattern := regexp.MustCompile(`failure\("([A-Z_]+)"\)|Code: "([A-Z_]+)"|"((?:ENCRYPTION|REMAINDER)_[A-Z_]+)"`)
	found := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range pattern.FindAllStringSubmatch(string(raw), -1) {
			code := match[1] + match[2] + match[3]
			if strings.HasPrefix(code, "REMAINDER_") {
				continue // per-item outcomes, not command errors
			}
			found++
			if encryptionCode(&homeencrypt.Error{Code: code}) != code {
				t.Errorf("%s does not reach the app", code)
			}
		}
	}
	if found < 40 {
		t.Fatal("too few codes found", found)
	}
}

// The app asks for the next page of the remainder list by offset.
func TestEncryptionRemainderPageOffset(t *testing.T) {
	payload := map[string]any{"command": protocol.EncryptionRemaindersCommand, "protocol_version": 1, "data_root": fixtureDataRoot,
		"resource_root": fixtureResourceRoot, "channel": "dev", "confirm_writers_stopped": true, "offset": 1}
	raw, _ := json.Marshal(payload)
	var output bytes.Buffer
	status := runProcess(context.Background(), strings.NewReader(string(raw)+"\n"), &output, processDependencies{
		encryption: func(_ context.Context, request protocol.EncryptionRequest) (startup.EncryptionOutcome, error) {
			if request.Offset != 1 {
				t.Fatal("offset", request.Offset)
			}
			return startup.EncryptionOutcome{Listing: homeencrypt.Listing{Remainders: []homeencrypt.Remainder{
				{Path: "backups/a.zip", Kind: homeencrypt.RemainderArchive, Files: 1, Bytes: 1, Fingerprint: strings.Repeat("a", 64)},
				{Path: "backups/b.zip", Kind: homeencrypt.RemainderArchive, Files: 1, Bytes: 1, Fingerprint: strings.Repeat("b", 64)},
			}}}, nil
		},
	})
	record := decodeOutput(t, &output)
	shown := record["remainders"].([]any)
	if status != 0 || len(shown) != 1 || shown[0].(map[string]any)["path"] != "backups/b.zip" || fmt.Sprint(record["next_offset"]) != "2" {
		t.Fatal(status, record)
	}
}

package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func encryptionPayload(command string) map[string]any {
	p := recoveryMaintenancePayload(command)
	p["confirm_writers_stopped"] = true
	switch command {
	case EncryptionMigrateCommand:
		p["recovery_key_saved_for"] = "vk_" + strings.Repeat("a", 32)
	case EncryptionRemoveRemaindersCommand:
		p["remove"] = []any{strings.Repeat("b", 64)}
	}
	return p
}

func TestEncryptionMaintenanceValidation(t *testing.T) {
	for _, command := range []string{EncryptionPrepareCommand, EncryptionMigrateCommand, EncryptionRecoverCommand,
		EncryptionRemaindersCommand, EncryptionRemoveRemaindersCommand} {
		got, err := ParseEncryptionMaintenance(encryptionPayload(command), PathOptions{Style: Windows})
		requireCode(t, err, "")
		if got.Command != command || got.Start.DataRoot != `C:\data` || got.Start.ResourceRoot != `C:\resources` || got.Start.Channel != "dev" {
			t.Fatal(command, got)
		}
		for _, tc := range []struct {
			field string
			value any
			code  string
		}{
			{"command", "data_home_encryption_disable", "SIDECAR_COMMAND_UNSUPPORTED"},
			{"confirm_writers_stopped", false, "SIDECAR_MAINTENANCE_CONFIRMATION_INVALID"},
			{"confirm_writers_stopped", "true", "SIDECAR_MAINTENANCE_CONFIRMATION_INVALID"},
			{"recovery_key", "0000-0000", "SIDECAR_RECORD_INVALID_FIELDS"},
			{"protocol_version", true, "SIDECAR_PROTOCOL_UNSUPPORTED"},
			{"data_root", "relative", "SIDECAR_START_INVALID_PATH"},
			{"channel", "beta", "SIDECAR_START_INVALID_CHANNEL"},
		} {
			p := encryptionPayload(command)
			p[tc.field] = tc.value
			_, err := ParseEncryptionMaintenance(p, PathOptions{Style: Windows})
			requireCode(t, err, tc.code)
		}
		p := encryptionPayload(command)
		delete(p, "confirm_writers_stopped")
		_, err = ParseEncryptionMaintenance(p, PathOptions{Style: Windows})
		requireCode(t, err, "SIDECAR_RECORD_INVALID_FIELDS")
	}
	// Each command carries only its own confirmation.
	p := encryptionPayload(EncryptionPrepareCommand)
	p["recovery_key_saved_for"] = "vk_" + strings.Repeat("a", 32)
	_, err := ParseEncryptionMaintenance(p, PathOptions{Style: Windows})
	requireCode(t, err, "SIDECAR_RECORD_INVALID_FIELDS")
	p = encryptionPayload(EncryptionRemaindersCommand)
	p["remove"] = []any{strings.Repeat("b", 64)}
	_, err = ParseEncryptionMaintenance(p, PathOptions{Style: Windows})
	requireCode(t, err, "SIDECAR_RECORD_INVALID_FIELDS")

	for _, keyID := range []any{nil, true, "", "vk_" + strings.Repeat("A", 32), "vk_" + strings.Repeat("a", 31), "dh_" + strings.Repeat("a", 32)} {
		p := encryptionPayload(EncryptionMigrateCommand)
		p["recovery_key_saved_for"] = keyID
		_, err := ParseEncryptionMaintenance(p, PathOptions{Style: Windows})
		requireCode(t, err, "SIDECAR_MAINTENANCE_CONFIRMATION_INVALID")
	}
	// Recover may carry the owner's choice to drop the log's older lines:
	// only as true, and only on recover.
	p = encryptionPayload(EncryptionRecoverCommand)
	p["confirm_drop_older_log_lines"] = true
	got, err := ParseEncryptionMaintenance(p, PathOptions{Style: Windows})
	requireCode(t, err, "")
	if !got.DropOlderLogLines {
		t.Fatal("drop choice lost")
	}
	if got, err = ParseEncryptionMaintenance(encryptionPayload(EncryptionRecoverCommand), PathOptions{Style: Windows}); err != nil || got.DropOlderLogLines {
		t.Fatal("drop choice without asking", err)
	}
	for _, value := range []any{false, nil, "true", 1} {
		p = encryptionPayload(EncryptionRecoverCommand)
		p["confirm_drop_older_log_lines"] = value
		_, err = ParseEncryptionMaintenance(p, PathOptions{Style: Windows})
		requireCode(t, err, "SIDECAR_MAINTENANCE_CONFIRMATION_INVALID")
	}
	p = encryptionPayload(EncryptionMigrateCommand)
	p["confirm_drop_older_log_lines"] = true
	_, err = ParseEncryptionMaintenance(p, PathOptions{Style: Windows})
	requireCode(t, err, "SIDECAR_RECORD_INVALID_FIELDS")
	// The remainder list may start a page at an offset; only it may.
	for _, offset := range []any{json.Number("0"), json.Number("35"), 70} {
		p := encryptionPayload(EncryptionRemaindersCommand)
		p["offset"] = offset
		got, err := ParseEncryptionMaintenance(p, PathOptions{Style: Windows})
		requireCode(t, err, "")
		if fmt.Sprint(got.Offset) != fmt.Sprint(offset) {
			t.Fatal(offset, got.Offset)
		}
	}
	for _, offset := range []any{nil, -1, "1", 1.5, json.Number("-0"), json.Number("01"), json.Number("1e2"), json.Number("2000000")} {
		p := encryptionPayload(EncryptionRemaindersCommand)
		p["offset"] = offset
		_, err := ParseEncryptionMaintenance(p, PathOptions{Style: Windows})
		requireCode(t, err, "SIDECAR_RECORD_INVALID_FIELDS")
	}
	p = encryptionPayload(EncryptionRecoverCommand)
	p["offset"] = 0
	_, err = ParseEncryptionMaintenance(p, PathOptions{Style: Windows})
	requireCode(t, err, "SIDECAR_RECORD_INVALID_FIELDS")
	got, err = ParseEncryptionMaintenance(encryptionPayload(EncryptionMigrateCommand), PathOptions{Style: Windows})
	requireCode(t, err, "")
	if got.RecoveryKeySavedFor != "vk_"+strings.Repeat("a", 32) {
		t.Fatal(got)
	}

	many := []any{}
	for i := 0; i <= MaxRemainderRemovals; i++ {
		many = append(many, strings.Repeat(string("0123456789abcdef"[i%16]), 63)+string("0123456789abcdef"[i/16]))
	}
	for _, remove := range []any{nil, []any{}, []any{"backups/old.zip"}, []any{strings.Repeat("B", 64)}, []any{strings.Repeat("b", 64), strings.Repeat("b", 64)}, many} {
		p := encryptionPayload(EncryptionRemoveRemaindersCommand)
		p["remove"] = remove
		_, err := ParseEncryptionMaintenance(p, PathOptions{Style: Windows})
		requireCode(t, err, "SIDECAR_MAINTENANCE_CONFIRMATION_INVALID")
	}
	// The largest removal request fits in one record with realistic roots.
	p = encryptionPayload(EncryptionRemoveRemaindersCommand)
	p["remove"] = many[:MaxRemainderRemovals]
	p["data_root"] = `D:\CareerHubData\dev\home\with\a\longer\nested\path`
	p["resource_root"] = `D:\CareerHubApps\Programs\Career Hub\resources\nested`
	raw, err := EncodeRecord(p)
	if err != nil {
		t.Fatal("largest removal request does not fit", err)
	}
	read, err := ReadRecord(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	got, err = ParseEncryptionMaintenance(read, PathOptions{Style: Windows})
	requireCode(t, err, "")
	if len(got.Remove) != MaxRemainderRemovals {
		t.Fatal(len(got.Remove))
	}
}

func TestEncryptionPreparedRecord(t *testing.T) {
	keyID, key := "vk_"+strings.Repeat("a", 32), "0123-4567-89AB-CDEF-GHJK-MNPQ-RSTV-WXYZ-0123"
	record, err := EncryptionPreparedRecord(keyID, key)
	if err != nil || record["recovery_key"] != key || record["key_id"] != keyID || record["event"] != EncryptionPreparedEvent {
		t.Fatal(record, err)
	}
	for _, bad := range [][2]string{
		{"vk_x", key}, {keyID, ""}, {keyID, strings.ToLower(key)}, {keyID, strings.Replace(key, "0", "O", 1)},
		{keyID, strings.ReplaceAll(key, "-", " ")}, {keyID, key + "-0000"},
	} {
		if _, err := EncryptionPreparedRecord(bad[0], bad[1]); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestEncryptionRemaindersRecordPages(t *testing.T) {
	item := func(i int, path string) RemainderOutput {
		hex := "0123456789abcdef"
		return RemainderOutput{Path: path, Kind: "restore_copy", Fingerprint: strings.Repeat(string(hex[i%16]), 62) + string(hex[i/16%16]) + string(hex[i/256]), Files: 3, Bytes: 1 << 20}
	}
	var items []RemainderOutput
	for i := 0; i < 200; i++ {
		items = append(items, item(i, "backups/restore-recovery/restore_"+strings.Repeat("c", 32)))
	}
	// Every item is reachable page by page, and each page fits in a record.
	seen, pages := map[string]bool{}, 0
	for offset := 0; offset < len(items); pages++ {
		record, err := EncryptionRemaindersRecord(items, offset, 1)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := EncodeRecord(record)
		if err != nil || len(raw) > MaxRecordBytes+1 {
			t.Fatal("page does not fit", len(raw), err)
		}
		shown := record["remainders"].([]any)
		next := record["next_offset"].(int)
		if record["offset"] != offset || len(shown) == 0 || next != offset+len(shown) || record["remainder_count"] != 200 || record["remainder_bytes"] != int64(200<<20) {
			t.Fatal("page", offset, len(shown), next)
		}
		// The page is as full as a record allows.
		if next < len(items) {
			record["remainders"] = append(shown, shown[0])
			if _, err := EncodeRecord(record); err == nil {
				t.Fatal("page stopped early at", offset)
			}
		}
		for _, entry := range shown {
			seen[entry.(map[string]any)["fingerprint"].(string)] = true
		}
		offset = next
	}
	if len(seen) != len(items) || pages < 2 {
		t.Fatal("reachable", len(seen), "pages", pages)
	}
	record, err := EncryptionRemaindersRecord(items[:3], 10, 0)
	if err != nil || len(record["remainders"].([]any)) != 0 || record["offset"] != 3 || record["next_offset"] != 3 {
		t.Fatal("past the end", record, err)
	}
	if _, err := EncryptionRemaindersRecord(items, -1, 0); err == nil {
		t.Fatal("negative offset")
	}

	// A path the app cannot show safely is listed without it.
	for _, path := range []string{"jobs/a.txt", "backups/../jobs/a.txt", "backups/" + strings.Repeat("x", 600) + ".zip", `backups\old.zip`} {
		record, err := EncryptionRemaindersRecord([]RemainderOutput{item(0, path)}, 0, 0)
		if err != nil || record["remainders"].([]any)[0].(map[string]any)["path"] != "" {
			t.Fatal("path shown", path, err)
		}
	}
	for _, bad := range []RemainderOutput{
		{Path: "backups/a.zip", Kind: "secret", Fingerprint: strings.Repeat("a", 64)},
		{Path: "backups/a.zip", Kind: "archive", Fingerprint: "short"},
		{Path: "backups/a.zip", Kind: "archive", Fingerprint: strings.Repeat("a", 64), Bytes: -1},
	} {
		if _, err := EncryptionRemaindersRecord([]RemainderOutput{bad}, 0, 0); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestEncryptionRemovedRecord(t *testing.T) {
	var outcomes []RemovalOutput
	for i := 0; i < MaxRemainderRemovals; i++ {
		outcomes = append(outcomes, RemovalOutput{Fingerprint: strings.Repeat(string("0123456789abcdef"[i%16]), 64), Code: "REMAINDER_REMOVE_FAILED"})
	}
	record, err := EncryptionRemovedRecord(outcomes, 3, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := EncodeRecord(record); err != nil {
		t.Fatal("largest removal result does not fit", err)
	}
	record, err = EncryptionRemovedRecord(outcomes[:1], -1, "ENCRYPTION_CANCELED")
	if err != nil || record["remainder_count"] != nil || record["error_code"] != "ENCRYPTION_CANCELED" {
		t.Fatal(record, err)
	}
	record, err = EncryptionRemovedRecord([]RemovalOutput{{Fingerprint: strings.Repeat("a", 64)}}, 0, "")
	if err != nil || record["outcomes"].([]any)[0].(map[string]any)["result"] != "removed" {
		t.Fatal(record, err)
	}
	for _, bad := range []struct {
		outcomes  []RemovalOutput
		remaining int
		code      string
	}{
		{append(outcomes, outcomes[0]), 0, ""},
		{outcomes[:1], -1, ""},
		{outcomes[:1], 0, "ENCRYPTION_CANCELED"},
		{outcomes[:1], -1, "lower"},
		{[]RemovalOutput{{Fingerprint: "x"}}, 0, ""},
	} {
		if _, err := EncryptionRemovedRecord(bad.outcomes, bad.remaining, bad.code); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

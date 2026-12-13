package maintenance

import (
	"context"
	"errors"
	"strings"
	"time"

	"careerhub.local/backend/internal/sidecar/protocol"
	"careerhub.local/backend/internal/sidecar/startup"
	"careerhub.local/backend/internal/storage/homeencrypt"
)

type executeEncryption func(context.Context, protocol.EncryptionRequest) (startup.EncryptionOutcome, error)

// encryptionTimeout bounds one command. Migration and recovery back up and
// convert the whole Home; listing and removal verify a full encrypted backup.
func encryptionTimeout(command string) time.Duration {
	// Prepare surveys the whole Home before it creates the key.
	if command == protocol.EncryptionPrepareCommand {
		return 10 * time.Minute
	}
	return 30 * time.Minute
}

func executeEncryptionPayload(ctx context.Context, payload map[string]any, execute executeEncryption) (record map[string]any, code string, status int) {
	request, err := protocol.ParseEncryptionMaintenance(payload, protocol.PathOptions{})
	if err != nil {
		return nil, requestErrorCode(err), 3
	}
	if ctx == nil || execute == nil {
		return nil, "SIDECAR_MAINTENANCE_FAILED", 4
	}
	defer func() {
		if recover() != nil {
			record, code, status = nil, "ENCRYPTION_FAILED", 4
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, encryptionTimeout(request.Command))
	defer cancel()
	out, err := execute(ctx, request)
	defer out.Prepared.RecoveryKey.Forget()
	if err != nil {
		code = encryptionCode(err)
		if request.Command == protocol.EncryptionRemoveRemaindersCommand && len(out.Removed.Outcomes) > 0 {
			// Some remainders may be gone: report each outcome with the code.
			record, recordErr := protocol.EncryptionRemovedRecord(removalOutputs(out.Removed), -1, code)
			if recordErr != nil {
				return nil, code, 4
			}
			return record, code, 4
		}
		return nil, code, 4
	}
	switch request.Command {
	case protocol.EncryptionPrepareCommand:
		record, err = protocol.EncryptionPreparedRecord(out.Prepared.KeyID, out.Prepared.RecoveryKey.Text())
	case protocol.EncryptionMigrateCommand:
		record, err = protocol.EncryptionFinishedRecord(protocol.EncryptionMigratedEvent, len(out.Result.Remainders))
	case protocol.EncryptionRecoverCommand:
		record, err = protocol.EncryptionFinishedRecord(protocol.EncryptionRecoveredEvent, len(out.Result.Remainders))
	case protocol.EncryptionAdoptCommand:
		record, err = protocol.EncryptionFinishedRecord(protocol.EncryptionAdoptedEvent, len(out.Result.Remainders))
	case protocol.EncryptionImportKeysCommand:
		record, err = protocol.EncryptionKeysImportedRecord(out.Imported)
	case protocol.EncryptionRemaindersCommand:
		record, err = protocol.EncryptionRemaindersRecord(remainderOutputs(out.Listing.Remainders), request.Offset, len(out.Listing.EncryptedBackups))
	default:
		record, err = protocol.EncryptionRemovedRecord(removalOutputs(out.Removed), len(out.Removed.Remaining.Remainders), "")
	}
	if err != nil {
		return nil, "ENCRYPTION_FAILED", 4
	}
	return record, "", 0
}

func remainderOutputs(items []homeencrypt.Remainder) []protocol.RemainderOutput {
	out := make([]protocol.RemainderOutput, 0, len(items))
	for _, item := range items {
		out = append(out, protocol.RemainderOutput{
			Path: item.Path, Kind: item.Kind, Fingerprint: item.Fingerprint,
			Files: item.Files, Bytes: item.Bytes, OlderLogLines: item.OlderLogLines,
		})
	}
	return out
}

func removalOutputs(result homeencrypt.RemoveResult) []protocol.RemovalOutput {
	out := make([]protocol.RemovalOutput, 0, len(result.Outcomes))
	for _, outcome := range result.Outcomes {
		out = append(out, protocol.RemovalOutput{Fingerprint: outcome.Fingerprint, Code: outcome.Code})
	}
	return out
}

// encryptionCode passes through the fixed codes of the encryption owner and
// of Data Home admission. Anything else is ENCRYPTION_FAILED.
func encryptionCode(err error) string {
	var admission *startup.Error
	if errors.As(err, &admission) && allowedStartupCode(admission.Code) {
		return admission.Code
	}
	var problem *homeencrypt.Error
	if !errors.As(err, &problem) {
		return "ENCRYPTION_FAILED"
	}
	if allowedStartupCode(problem.Code) || allowedEncryptionCodes[problem.Code] {
		return problem.Code
	}
	return "ENCRYPTION_FAILED"
}

var allowedEncryptionCodes = func() map[string]bool {
	codes := map[string]bool{}
	for _, code := range strings.Fields(`
		ENCRYPTION_BACKUP_FAILED ENCRYPTION_BACKUP_INCOMPLETE ENCRYPTION_BACKUP_MISSING
		ENCRYPTION_BACKUP_UNVERIFIED ENCRYPTION_CANCELED ENCRYPTION_CLEANUP_FAILED
		ENCRYPTION_DATABASE_BUSY ENCRYPTION_DATABASE_COPY_FAILED ENCRYPTION_DATABASE_INVALID
		ENCRYPTION_DATABASE_NOT_ENCRYPTED ENCRYPTION_DATABASE_NOT_PLAIN ENCRYPTION_DATABASE_STAGE_FAILED
		ENCRYPTION_DATABASE_UNPUBLISHED ENCRYPTION_FILE_ALREADY_SEALED ENCRYPTION_FILE_CHANGED
		ENCRYPTION_FILE_NOT_SEALED ENCRYPTION_FILE_READ_ONLY ENCRYPTION_FILE_TOO_LARGE
		ENCRYPTION_FILE_UNAVAILABLE ENCRYPTION_FILE_UNSEALED ENCRYPTION_HOME_NOT_ENCRYPTED
		ENCRYPTION_HOME_TOO_LARGE ENCRYPTION_HOME_UNAVAILABLE ENCRYPTION_JOURNAL_INVALID
		ENCRYPTION_JOURNAL_UNREMOVED ENCRYPTION_JOURNAL_UNWRITTEN ENCRYPTION_MARKER_UNWRITTEN
		ENCRYPTION_NOT_PENDING ENCRYPTION_NOT_PREPARED ENCRYPTION_NOT_REQUIRED
		ENCRYPTION_NO_ENCRYPTED_BACKUP ENCRYPTION_OWNERSHIP_REQUIRED ENCRYPTION_PATH_INVALID
		ENCRYPTION_RECOVERY_KEY_CONFIRMATION_REQUIRED ENCRYPTION_RECOVERY_KEY_CONFIRMATION_STALE
		ENCRYPTION_REQUEST_INVALID ENCRYPTION_SEALING_UNAVAILABLE ENCRYPTION_UNEXPECTED_DATABASE
		ENCRYPTION_VAULT_MISMATCH ENCRYPTION_VAULT_STATE_INVALID ENCRYPTION_VAULT_STATE_UNWRITTEN
		ENCRYPTION_VAULT_UNAVAILABLE ENCRYPTION_WRITER_CONFIRMATION_REQUIRED
		ENCRYPTION_RECOVERY_KEY_MALFORMED ENCRYPTION_RECOVERY_KEY_INCORRECT
		ENCRYPTION_ADOPT_HOME_NOT_FRESH ENCRYPTION_ADOPT_CHANNEL_MISMATCH ENCRYPTION_CREDENTIAL_CONFLICT
		ENCRYPTION_ARCHIVE_PLAIN ENCRYPTION_ARCHIVE_UNAVAILABLE ENCRYPTION_ARCHIVE_INVALID ENCRYPTION_ARCHIVE_MISMATCH
		DATA_HOME_UNREADABLE DATA_HOME_UNWRITABLE DATA_HOME_PERMISSIONS_UNSAFE DATA_HOME_ID_UNAVAILABLE
		DATA_HOME_BOOTSTRAP_UNSUPPORTED INVALID_CHANNEL`) {
		codes[code] = true
	}
	return codes
}()

"use strict";

const { archivePath } = require("./backup_protocol");

// Data Home encryption maintenance: one command per child process. The native
// side owns every decision; these checks only make sure the app acts on a
// well-formed answer and never on anything else.

const ENCRYPTION_COMMANDS = Object.freeze({
  prepare: Object.freeze({ command: "data_home_encryption_prepare", event: "data_home_encryption_prepared" }),
  migrate: Object.freeze({ command: "data_home_encryption_migrate", event: "data_home_encryption_migrated" }),
  recover: Object.freeze({ command: "data_home_encryption_recover", event: "data_home_encryption_recovered" }),
  remainders: Object.freeze({ command: "data_home_encryption_remainders", event: "data_home_encryption_remainders_listed" }),
  remove: Object.freeze({ command: "data_home_encryption_remainders_remove", event: "data_home_encryption_remainders_removed" }),
  adopt: Object.freeze({ command: "data_home_encryption_adopt", event: "data_home_encryption_adopted" }),
  importKeys: Object.freeze({ command: "data_home_encryption_import_keys", event: "data_home_encryption_keys_imported" }),
});

const ENCRYPTION_RESULT_FIELDS = Object.freeze({
  data_home_encryption_prepared: Object.freeze(["event", "key_id", "protocol_version", "recovery_key"]),
  data_home_encryption_migrated: Object.freeze(["event", "protocol_version", "remainder_count"]),
  data_home_encryption_recovered: Object.freeze(["event", "protocol_version", "remainder_count"]),
  data_home_encryption_remainders_listed: Object.freeze([
    "encrypted_backup_count", "event", "next_offset", "offset", "protocol_version",
    "remainder_bytes", "remainder_count", "remainders",
  ]),
  data_home_encryption_remainders_removed: Object.freeze(["error_code", "event", "outcomes", "protocol_version", "remainder_count"]),
  data_home_encryption_adopted: Object.freeze(["event", "protocol_version", "remainder_count"]),
  data_home_encryption_keys_imported: Object.freeze(["event", "imported_count", "protocol_version"]),
});

const REMAINDER_FIELDS = Object.freeze(["bytes", "files", "fingerprint", "kind", "older_log_lines", "path"]);
const REMAINDER_KINDS = new Set(["archive", "unrecognised_archive", "restore_copy", "document_copy", "staging", "other"]);
const MAX_REMAINDER_REMOVALS = 64;
const MAX_REMAINDER_PATH_BYTES = 512;
const KEY_ID_PATTERN = /^vk_[0-9a-f]{32}$/;
// Nine groups of four Crockford base32 characters.
const RECOVERY_KEY_PATTERN = /^[0-9A-HJKMNP-TV-Z]{4}(?:-[0-9A-HJKMNP-TV-Z]{4}){8}$/;
const FINGERPRINT_PATTERN = /^[0-9a-f]{64}$/;
const CODE_PATTERN = /^[A-Z][A-Z0-9_]{0,127}$/;
// A recovery key as the owner typed it: the native side reads any case, with
// or without hyphens and spaces, and reports a malformed one itself.
const MAX_TYPED_RECOVERY_KEY = 128;
const TYPED_RECOVERY_KEY_PATTERN = /^[0-9A-Za-z \-]+$/;

function typedRecoveryKey(value) {
  return typeof value === "string" && value.length <= MAX_TYPED_RECOVERY_KEY && TYPED_RECOVERY_KEY_PATTERN.test(value) &&
    /[0-9A-Za-z]/.test(value);
}

function isEncryptionEvent(event) {
  return Object.hasOwn(ENCRYPTION_RESULT_FIELDS, event);
}

function count(value) {
  return Number.isSafeInteger(value) && value >= 0;
}

function exact(value, fields) {
  if (!value || typeof value !== "object" || Array.isArray(value)) return false;
  const keys = Object.keys(value).sort();
  return keys.length === fields.length && keys.every((key, index) => key === fields[index]);
}

// A listed path is Home-relative under backups/ or the staging folder; the
// native side sends "" for one it cannot show safely.
function remainderPath(value) {
  if (value === "") return true;
  if (typeof value !== "string" || Buffer.byteLength(value, "utf8") > MAX_REMAINDER_PATH_BYTES ||
      /[\\:\0]/.test(value) || !(value.startsWith("backups/") || value.startsWith(".career_hub_staging/"))) {
    return false;
  }
  return value.split("/").every((part) => part !== "" && part !== "." && part !== "..");
}

function remainder(value) {
  if (!exact(value, REMAINDER_FIELDS) || !remainderPath(value.path) || !REMAINDER_KINDS.has(value.kind) ||
      typeof value.fingerprint !== "string" || !FINGERPRINT_PATTERN.test(value.fingerprint) || !count(value.files) || !count(value.bytes) ||
      typeof value.older_log_lines !== "boolean") {
    return null;
  }
  return Object.freeze({ path: value.path, kind: value.kind, fingerprint: value.fingerprint,
    files: value.files, bytes: value.bytes, olderLogLines: value.older_log_lines });
}

// encryptionResult checks a payload whose event and field names the caller
// has already matched to ENCRYPTION_RESULT_FIELDS, and returns its facts, or
// null when any of them is out of contract.
function encryptionResult(payload) {
  switch (payload.event) {
    case "data_home_encryption_prepared":
      if (typeof payload.key_id !== "string" || typeof payload.recovery_key !== "string" ||
          !KEY_ID_PATTERN.test(payload.key_id) || !RECOVERY_KEY_PATTERN.test(payload.recovery_key)) return null;
      // The recovery key is shown to the owner once; it is never stored,
      // logged or placed in an error.
      return Object.freeze({ keyId: payload.key_id, recoveryKey: payload.recovery_key });
    case "data_home_encryption_migrated":
    case "data_home_encryption_recovered":
    case "data_home_encryption_adopted":
      return count(payload.remainder_count) ? Object.freeze({ remainderCount: payload.remainder_count }) : null;
    case "data_home_encryption_remainders_listed": {
      const { offset, next_offset: next, remainder_count: total } = payload;
      if (![offset, next, total, payload.remainder_bytes, payload.encrypted_backup_count].every(count) ||
          !Array.isArray(payload.remainders) || offset > next || next > total ||
          payload.remainders.length !== next - offset) {
        return null;
      }
      const items = payload.remainders.map(remainder);
      if (items.includes(null)) return null;
      return Object.freeze({ offset, nextOffset: next, remainderCount: total, remainderBytes: payload.remainder_bytes,
        encryptedBackupCount: payload.encrypted_backup_count, remainders: Object.freeze(items) });
    }
    case "data_home_encryption_remainders_removed": {
      const stopped = payload.error_code !== "";
      if (typeof payload.error_code !== "string" || (stopped && !CODE_PATTERN.test(payload.error_code)) ||
          (stopped ? payload.remainder_count !== null : !count(payload.remainder_count)) ||
          !Array.isArray(payload.outcomes) || payload.outcomes.length > MAX_REMAINDER_REMOVALS) {
        return null;
      }
      const outcomes = payload.outcomes.map((outcome) => exact(outcome, ["fingerprint", "result"]) &&
        typeof outcome.fingerprint === "string" && FINGERPRINT_PATTERN.test(outcome.fingerprint) && typeof outcome.result === "string" &&
        (outcome.result === "removed" || CODE_PATTERN.test(outcome.result))
        ? Object.freeze({ fingerprint: outcome.fingerprint, result: outcome.result }) : null);
      if (outcomes.includes(null) || new Set(outcomes.map((outcome) => outcome.fingerprint)).size !== outcomes.length) return null;
      return Object.freeze({ outcomes: Object.freeze(outcomes), remainderCount: payload.remainder_count,
        errorCode: payload.error_code });
    }
    case "data_home_encryption_keys_imported":
      return count(payload.imported_count) ? Object.freeze({ importedCount: payload.imported_count }) : null;
    default:
      return null;
  }
}

// encryptionRequestFields checks the command-specific fields the app adds to
// an encryption command; it returns null when they are out of contract.
function encryptionRequestFields(command, fields = {}) {
  if (!fields || typeof fields !== "object" || Array.isArray(fields)) return null;
  const keys = Object.keys(fields);
  switch (command) {
    case ENCRYPTION_COMMANDS.prepare.command:
      return keys.length === 0 ? {} : null;
    case ENCRYPTION_COMMANDS.migrate.command:
      return keys.length === 1 && typeof fields.recovery_key_saved_for === "string" && KEY_ID_PATTERN.test(fields.recovery_key_saved_for)
        ? { recovery_key_saved_for: fields.recovery_key_saved_for } : null;
    case ENCRYPTION_COMMANDS.recover.command:
      if (keys.length === 0) return {};
      return keys.length === 1 && fields.confirm_drop_older_log_lines === true ? { confirm_drop_older_log_lines: true } : null;
    case ENCRYPTION_COMMANDS.remainders.command:
      if (keys.length === 0) return {};
      return keys.length === 1 && count(fields.offset) ? { offset: fields.offset } : null;
    case ENCRYPTION_COMMANDS.remove.command: {
      const list = fields.remove;
      return keys.length === 1 && Array.isArray(list) && list.length > 0 && list.length <= MAX_REMAINDER_REMOVALS &&
        list.every((value) => typeof value === "string" && FINGERPRINT_PATTERN.test(value)) &&
        new Set(list).size === list.length ? { remove: [...list] } : null;
    }
    case ENCRYPTION_COMMANDS.adopt.command:
      // The recovery key goes only into this request record, on the child's
      // stdin. It is never stored, logged or placed in an error.
      return keys.length === 2 && archivePath(fields.archive_relative_path) && typedRecoveryKey(fields.recovery_key)
        ? { archive_relative_path: fields.archive_relative_path, recovery_key: fields.recovery_key } : null;
    case ENCRYPTION_COMMANDS.importKeys.command:
      return keys.length === 1 && archivePath(fields.archive_relative_path)
        ? { archive_relative_path: fields.archive_relative_path } : null;
    default:
      return null;
  }
}

module.exports = {
  ENCRYPTION_COMMANDS,
  ENCRYPTION_RESULT_FIELDS,
  MAX_REMAINDER_REMOVALS,
  MAX_TYPED_RECOVERY_KEY,
  encryptionRequestFields,
  encryptionResult,
  isEncryptionEvent,
};

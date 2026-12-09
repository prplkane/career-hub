package homeencrypt

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"

	"careerhub.local/backend/internal/storage/runtimepaths"
)

const journalVersion = 1

var (
	homeIDPattern = regexp.MustCompile(`^dh_[0-9a-f]{32}$`)
	keyIDPattern  = regexp.MustCompile(`^vk_[0-9a-f]{32}$`)
	digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
	backupPattern = regexp.MustCompile(`^backups/pre-encryption-[0-9a-f]{32}\.zip$`)
)

// journal is the plain record of a migration in progress. It names the vault
// key, the verified pre-migration backup and, when the legacy log is too large
// to seal whole, the log's stored bytes and the offset its kept tail starts at.
type journal struct {
	Version    int        `json:"version"`
	DataHomeID string     `json:"data_home_id"`
	Channel    string     `json:"channel"`
	KeyID      string     `json:"key_id"`
	Backup     storedFile `json:"backup"`
	Log        *logTrim   `json:"log"`

	// dropOlderLines is the owner's choice, for this recovery only, to cut
	// the log without the backup that holds its older lines.
	dropOlderLines bool
}

type storedFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type logTrim struct {
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
	KeepFrom int64  `json:"keep_from"`
}

func (j journal) valid() bool {
	if j.Version != journalVersion || !homeIDPattern.MatchString(j.DataHomeID) || (j.Channel != "dev" && j.Channel != "stable") ||
		!keyIDPattern.MatchString(j.KeyID) || !backupPattern.MatchString(j.Backup.Path) || j.Backup.Size <= 0 ||
		j.Backup.Size > runtimepaths.MaxBackupReadBytes || !digestPattern.MatchString(j.Backup.SHA256) {
		return false
	}
	if j.Log == nil {
		return true
	}
	return j.Log.Size > runtimepaths.MaxObjectReadBytes && j.Log.Size <= runtimepaths.MaxLegacyLogBytes &&
		digestPattern.MatchString(j.Log.SHA256) && j.Log.KeepFrom >= j.Log.Size-runtimepaths.MaxObjectReadBytes && j.Log.KeepFrom <= j.Log.Size
}

func encodeJournal(j journal) ([]byte, *Error) {
	if !j.valid() {
		return nil, failure("ENCRYPTION_JOURNAL_INVALID")
	}
	raw, err := json.Marshal(j)
	if err != nil {
		return nil, failure("ENCRYPTION_JOURNAL_INVALID")
	}
	return append(raw, '\n'), nil
}

// parseJournal accepts exactly what encodeJournal writes.
func parseJournal(raw []byte) (journal, *Error) {
	var j journal
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&j) != nil {
		return journal{}, failure("ENCRYPTION_JOURNAL_INVALID")
	}
	if _, err := decoder.Token(); err != io.EOF || !j.valid() {
		return journal{}, failure("ENCRYPTION_JOURNAL_INVALID")
	}
	if canonical, p := encodeJournal(j); p != nil || !bytes.Equal(canonical, raw) {
		return journal{}, failure("ENCRYPTION_JOURNAL_INVALID")
	}
	return j, nil
}

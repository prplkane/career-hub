package homeencrypt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"

	"careerhub.local/backend/internal/storage/datahome"
	"careerhub.local/backend/internal/storage/homebackup"
	"careerhub.local/backend/internal/storage/runtimepaths"
)

// Kinds of remainder, as the owner is shown them.
const (
	// RemainderArchive is a plain backup ZIP.
	RemainderArchive = "archive"
	// RemainderUnrecognisedArchive is a ZIP under backups/ that is neither a
	// plain backup nor one written under this Home's vault: it does not open
	// as a backup, or claims encryption this vault cannot authenticate.
	RemainderUnrecognisedArchive = "unrecognised_archive"
	// RemainderRestoreCopy is the folder a restore made before encryption
	// kept of the Home it replaced.
	RemainderRestoreCopy = "restore_copy"
	// RemainderDocumentCopy is the folder the document migration kept of the
	// documents it replaced.
	RemainderDocumentCopy = "document_copy"
	// RemainderStaging is the working folder an interrupted backup or restore
	// left behind.
	RemainderStaging = "staging"
	// RemainderOther is any other file in those areas.
	RemainderOther = "other"
)

// maxRemovals bounds one RemoveRemainders call.
const maxRemovals = 4096

// Remainder is one file or folder of an encrypted Home that still holds
// plaintext encryption at rest does not cover. The owner decides whether to
// delete it.
type Remainder struct {
	Path  string // Home-relative file, or folder for the folder kinds
	Kind  string
	Files int
	Bytes int64 // stored bytes
	// Fingerprint names exactly the files the owner was shown, by path,
	// size and stored digest. Deletion requires the same bytes.
	Fingerprint string
	// OlderLogLines marks a plain archive whose intake log is longer than an
	// encrypted Home keeps: it may hold the only copy of the older lines.
	OlderLogLines bool
}

// Listing is what ListRemainders finds.
type Listing struct {
	Remainders []Remainder
	// EncryptedBackups are full backups of this Home written under its vault.
	// They are authenticated, not yet verified.
	EncryptedBackups []string
}

// Removal is one remainder the owner confirmed, named by the fingerprint it
// was listed with. A fingerprint covers the remainder's Home-relative paths,
// so it names one remainder.
type Removal struct {
	Fingerprint string
}

// RemoveRequest names the confirmed remainders.
type RemoveRequest struct {
	Request
	Remove []Removal
}

// RemovalOutcome reports one Removal. Code is empty when it was deleted.
// Path is empty when the fingerprint is not listed any more.
type RemovalOutcome struct {
	Fingerprint string
	Path        string
	Code        string
}

// RemoveResult reports every Removal in order and lists what remains. A
// failed removal may have deleted part of a folder; Remaining shows the rest.
type RemoveResult struct {
	Outcomes  []RemovalOutcome
	Remaining Listing
}

// ListRemainders lists the plaintext an encrypted Home still holds: plain
// backup archives, including the pre-migration backup, and the folders older
// restores, the document migration and interrupted operations left in the
// stored-bytes areas. It works from what is on disk, at any time after the
// migration. vault is the Home's own, unlocked; the caller owns it.
func ListRemainders(ctx context.Context, request Request, vault *homebackup.Vault) (listing Listing, problem *Error) {
	problem = withEncryptedHome(ctx, request, vault, func(root *runtimepaths.Root) *Error {
		var p *Error
		listing, _, p = listRemainders(ctx, root, vault)
		return p
	})
	if problem != nil {
		return Listing{}, problem
	}
	return listing, nil
}

// RemoveRemainders deletes the confirmed remainders. It lists the Home again
// and deletes a remainder only while it is still listed with the same
// fingerprint. Nothing is deleted unless the Home has a full encrypted backup
// that verifies under its vault: the plain archives may be the only other
// copy of the Home.
func RemoveRemainders(ctx context.Context, request RemoveRequest, vault *homebackup.Vault) (result RemoveResult, problem *Error) {
	if len(request.Remove) == 0 || len(request.Remove) > maxRemovals {
		return result, failure("ENCRYPTION_REQUEST_INVALID")
	}
	seen := map[string]bool{}
	for _, removal := range request.Remove {
		if !validFingerprint(removal.Fingerprint) || seen[removal.Fingerprint] {
			return result, failure("ENCRYPTION_REQUEST_INVALID")
		}
		seen[removal.Fingerprint] = true
	}
	problem = withEncryptedHome(ctx, request.Request, vault, func(root *runtimepaths.Root) *Error {
		listing, files, p := listRemainders(ctx, root, vault)
		if p != nil {
			return p
		}
		if p := requireEncryptedBackup(ctx, root, vault, listing.EncryptedBackups); p != nil {
			return p
		}
		offered := map[string]Remainder{}
		for _, item := range listing.Remainders {
			offered[item.Fingerprint] = item
		}
		for _, removal := range request.Remove {
			if ctx.Err() != nil {
				return failure("ENCRYPTION_CANCELED")
			}
			// A remainder that changed since it was listed has a new
			// fingerprint, so it is no longer offered under the old one.
			item, ok := offered[removal.Fingerprint]
			code := ""
			switch {
			case !ok:
				code = "REMAINDER_NOT_OFFERED"
			case folderKind(item.Kind):
				if removeFolder(ctx, root, item.Path, files[item.Path]) != nil {
					code = "REMAINDER_REMOVE_FAILED"
				}
			default:
				group := files[item.Path]
				if len(group) != 1 || removeConfirmed(ctx, root, group[0]) != nil {
					code = "REMAINDER_REMOVE_FAILED"
				}
			}
			result.Outcomes = append(result.Outcomes, RemovalOutcome{Fingerprint: removal.Fingerprint, Path: item.Path, Code: code})
		}
		result.Remaining, _, p = listRemainders(ctx, root, vault)
		return p
	})
	if problem != nil {
		return RemoveResult{Outcomes: result.Outcomes}, problem
	}
	return result, nil
}

// withEncryptedHome runs use on the owned, unlocked encrypted Home with no
// recovery pending, under the Home's own vault.
func withEncryptedHome(ctx context.Context, request Request, vault *homebackup.Vault, use func(*runtimepaths.Root) *Error) *Error {
	if ctx == nil || ctx.Err() != nil {
		return failure("ENCRYPTION_CANCELED")
	}
	if p := request.valid(); p != nil {
		return p
	}
	return withRoot(request, func(root *runtimepaths.Root) *Error {
		classification, admission := datahome.ClassifyOwnedRecovery(root, &request.Channel)
		if admission != nil {
			return failure(admission.Code)
		}
		if classification.Marker != datahome.RecoveryMarkerInitialized {
			return failure("DATA_HOME_UNAVAILABLE")
		}
		if classification.Cardinality != datahome.RecoveryNone {
			return failure("DATA_HOME_RECOVERY_REQUIRED")
		}
		info, p := readMarker(root)
		if p != nil {
			return p
		}
		if info.FormatVersion != datahome.EncryptedFormatVersion {
			return failure("ENCRYPTION_HOME_NOT_ENCRYPTED")
		}
		if !root.SealingRequired() {
			return failure("ENCRYPTION_SEALING_UNAVAILABLE")
		}
		if vault == nil {
			return failure("ENCRYPTION_VAULT_UNAVAILABLE")
		}
		if vault.MatchHome(*info) != nil {
			return failure("ENCRYPTION_VAULT_MISMATCH")
		}
		return use(root)
	})
}

// listRemainders groups the survey's remainder files into what the owner is
// shown and keeps the ones holding plaintext. It also returns each folder
// remainder's files.
func listRemainders(ctx context.Context, root *runtimepaths.Root, vault *homebackup.Vault) (Listing, map[string][]homeFile, *Error) {
	s, p := surveyHome(ctx, root)
	if p != nil {
		return Listing{}, nil, p
	}
	groups := map[string][]homeFile{}
	kinds := map[string]string{}
	for _, file := range s.remainders {
		item, kind := remainderItem(file.path)
		groups[item] = append(groups[item], file)
		kinds[item] = kind
	}
	listing := Listing{Remainders: []Remainder{}, EncryptedBackups: []string{}}
	var homeRoots []string
	for item, files := range groups {
		if ctx.Err() != nil {
			return Listing{}, nil, failure("ENCRYPTION_CANCELED")
		}
		kind := kinds[item]
		olderLog := false
		keep := true
		switch kind {
		case RemainderArchive:
			facts, p := inspectArchive(ctx, root, item, vault, false)
			if p != nil {
				return Listing{}, nil, p
			}
			switch {
			case !facts.readable, facts.encrypted && !facts.ours:
				kind = RemainderUnrecognisedArchive
			case facts.encrypted:
				keep = false
				if homeRoots == nil {
					if homeRoots, p = rootsWithFiles(ctx, root); p != nil {
						return Listing{}, nil, p
					}
				}
				if covers(facts.manifest, homeRoots) {
					listing.EncryptedBackups = append(listing.EncryptedBackups, item)
				}
			default:
				olderLog = facts.olderLog
			}
		case RemainderRestoreCopy:
			encrypted, p := restoredUnderEncryption(ctx, root, item, files)
			if p != nil {
				return Listing{}, nil, p
			}
			keep = !encrypted
		case RemainderStaging:
			plain, p := stagingHoldsPlaintext(ctx, root, item, files)
			if p != nil {
				return Listing{}, nil, p
			}
			keep = plain
		}
		if keep {
			for i := range files {
				size, digest, p := digestStored(ctx, root, files[i].path)
				if p != nil && p.Code == "ENCRYPTION_CANCELED" {
					return Listing{}, nil, p
				}
				// Keep unreadable or changed copies visible, without granting
				// authority to delete bytes we could not verify.
				if p == nil && size == files[i].size {
					files[i].digest = digest
				}
			}
			remainder := describe(item, kind, files)
			remainder.OlderLogLines = olderLog
			listing.Remainders = append(listing.Remainders, remainder)
		}
	}
	slices.SortFunc(listing.Remainders, func(a, b Remainder) int { return strings.Compare(a.Path, b.Path) })
	slices.Sort(listing.EncryptedBackups)
	return listing, groups, nil
}

// remainderItem names the remainder a remainder file belongs to: its folder
// for the folder kinds, else the file itself.
func remainderItem(relative string) (string, string) {
	parts := strings.Split(relative, "/")
	folder := func(kind string) (string, string) { return strings.Join(parts[:3], "/"), kind }
	switch {
	case len(parts) > 3 && parts[0] == "backups" && parts[1] == "restore-recovery" && strings.HasPrefix(parts[2], "restore_"):
		return folder(RemainderRestoreCopy)
	case len(parts) > 3 && parts[0] == "backups" && parts[1] == "document-encryption-migration" && strings.HasPrefix(parts[2], "sec240_"):
		return folder(RemainderDocumentCopy)
	case len(parts) > 3 && parts[0] == ".career_hub_staging" && (parts[1] == "backups" || parts[1] == "restores"):
		return folder(RemainderStaging)
	case parts[0] == "backups" && strings.HasSuffix(strings.ToLower(relative), ".zip"):
		return relative, RemainderArchive
	}
	return relative, RemainderOther
}

func validFingerprint(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, c := range value {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func folderKind(kind string) bool {
	return kind == RemainderRestoreCopy || kind == RemainderDocumentCopy || kind == RemainderStaging
}

func describe(item, kind string, files []homeFile) Remainder {
	lines := make([]string, 0, len(files))
	out := Remainder{Path: item, Kind: kind, Files: len(files)}
	for _, file := range files {
		out.Bytes += file.size
		lines = append(lines, file.path+"\x00"+strconv.FormatInt(file.size, 10)+"\x00"+file.digest+"\n")
	}
	slices.Sort(lines)
	digest := sha256.New()
	for _, line := range lines {
		digest.Write([]byte(line))
	}
	out.Fingerprint = hex.EncodeToString(digest.Sum(nil))
	return out
}

type archiveFacts struct {
	readable  bool
	encrypted bool
	ours      bool // authenticates under the Home's vault
	olderLog  bool
	manifest  homebackup.Manifest
}

// inspectArchive reads an archive's metadata and, with verify, every entry.
// An archive that cannot be opened or read is not readable; that is not an
// error, so one such file does not hide the rest.
func inspectArchive(ctx context.Context, root *runtimepaths.Root, relative string, vault *homebackup.Vault, verify bool) (facts archiveFacts, problem *Error) {
	lease, e := root.OpenBackupRead(ctx, relative, homebackup.MaxArchiveBytes)
	if e != nil {
		if ctx.Err() != nil {
			return facts, failure("ENCRYPTION_CANCELED")
		}
		return facts, nil
	}
	defer func() {
		if lease.Close() != nil && problem == nil {
			problem = failure("ENCRYPTION_FILE_UNAVAILABLE")
		}
	}()
	archive, q := homebackup.Inspect(ctx, lease, lease.Size())
	if ctx.Err() != nil {
		return facts, failure("ENCRYPTION_CANCELED")
	}
	if q != nil {
		return facts, nil
	}
	facts.readable, facts.encrypted, facts.manifest = true, archive.Encrypted(), archive.Manifest()
	facts.ours = facts.encrypted && archive.Authenticate(vault) == nil
	for _, file := range facts.manifest.Files {
		if file.RelativePath == legacyLogPath && file.SizeBytes > runtimepaths.MaxObjectReadBytes {
			facts.olderLog = true
		}
	}
	if verify && facts.ours && archive.Verify(ctx) != nil {
		facts.ours = false
	}
	if ctx.Err() != nil {
		return archiveFacts{}, failure("ENCRYPTION_CANCELED")
	}
	return facts, nil
}

// requireEncryptedBackup finds a full encrypted backup of the Home that
// verifies under its vault.
func requireEncryptedBackup(ctx context.Context, root *runtimepaths.Root, vault *homebackup.Vault, candidates []string) *Error {
	for i := len(candidates) - 1; i >= 0; i-- {
		facts, p := inspectArchive(ctx, root, candidates[i], vault, true)
		if p != nil {
			return p
		}
		if facts.ours {
			return nil
		}
	}
	return failure("ENCRYPTION_NO_ENCRYPTED_BACKUP")
}

// rootsWithFiles lists the backup roots that hold at least one file now.
func rootsWithFiles(ctx context.Context, root *runtimepaths.Root) ([]string, *Error) {
	out := []string{}
	for _, name := range homebackup.Roots() {
		found, p := holdsFile(ctx, root, name)
		if p != nil {
			return nil, p
		}
		if found {
			out = append(out, name)
		}
	}
	return out, nil
}

func holdsFile(ctx context.Context, root *runtimepaths.Root, relative string) (bool, *Error) {
	if ctx.Err() != nil {
		return false, failure("ENCRYPTION_CANCELED")
	}
	entries, present, e := root.ListDirectoryEntries(relative)
	if e != nil {
		return false, failure("ENCRYPTION_HOME_UNAVAILABLE")
	}
	if !present {
		return false, nil
	}
	for _, entry := range entries {
		if !entry.IsDirectory {
			return true, nil
		}
	}
	for _, entry := range entries {
		found, p := holdsFile(ctx, root, relative+"/"+entry.Name)
		if p != nil || found {
			return found, p
		}
	}
	return false, nil
}

// covers reports whether the archive holds files under every root that holds
// files now, so a partial export does not count as a full backup.
func covers(manifest homebackup.Manifest, roots []string) bool {
	for _, name := range roots {
		if !slices.ContainsFunc(manifest.Files, func(f homebackup.File) bool { return strings.HasPrefix(f.RelativePath, name+"/") }) {
			return false
		}
	}
	return true
}

// restoredUnderEncryption reports whether a restore folder was made while the
// Home was encrypted: both of its markers are encrypted ones. Its copies are
// then stored bytes of an encrypted Home. A folder without readable markers
// is listed: nothing proves it holds no plaintext.
func restoredUnderEncryption(ctx context.Context, root *runtimepaths.Root, folder string, files []homeFile) (bool, *Error) {
	for _, name := range []string{"original_marker.json", "target_marker.json"} {
		path := folder + "/" + name
		if !slices.ContainsFunc(files, func(f homeFile) bool { return f.path == path && f.size <= datahome.MaxMarkerBytes }) {
			return false, nil
		}
		raw, _, p := readStored(ctx, root, path, 0, datahome.MaxMarkerBytes)
		if p != nil {
			return false, canceledOnly(p)
		}
		info, q := datahome.ParseMarker(raw)
		if q != nil || info.FormatVersion != datahome.EncryptedFormatVersion {
			return false, nil
		}
	}
	return true, nil
}

// stagingHoldsPlaintext reports whether a staging folder holds a copy of a
// sealed-class file that is not sealed, or a plain database. Its files mirror
// Home paths below the folder. A file that cannot be read counts as plaintext.
func stagingHoldsPlaintext(ctx context.Context, root *runtimepaths.Root, folder string, files []homeFile) (bool, *Error) {
	for _, file := range files {
		mirrored := strings.TrimPrefix(file.path, folder+"/")
		sealedClass, e := runtimepaths.SealedHomePath(mirrored)
		if e != nil {
			return true, nil
		}
		switch {
		case sealedClass:
			sealed, p := isSealed(ctx, root, file.path)
			if p != nil {
				return true, canceledOnly(p)
			}
			if !sealed {
				return true, nil
			}
		case strings.HasSuffix(strings.ToLower(mirrored), ".sqlite3"):
			head, _, p := readStored(ctx, root, file.path, 0, int64(len(plainHeader)))
			if p != nil {
				return true, canceledOnly(p)
			}
			if bytes.Equal(head, []byte(plainHeader)) {
				return true, nil
			}
		default:
			for _, suffix := range []string{"-wal", "-journal", "-shm"} {
				if strings.HasSuffix(strings.ToLower(mirrored), ".sqlite3"+suffix) {
					database := file.path[:len(file.path)-len(suffix)]
					if !slices.ContainsFunc(files, func(f homeFile) bool { return strings.EqualFold(f.path, database) }) {
						return true, nil
					}
				}
			}
		}
	}
	return false, nil
}

// canceledOnly keeps a cancellation and drops any other read problem: the
// file is then listed, since nothing proves what it holds.
func canceledOnly(p *Error) *Error {
	if p != nil && p.Code == "ENCRYPTION_CANCELED" {
		return p
	}
	return nil
}

// removeFolder deletes a folder remainder: every file, which must be one the
// owner was shown, then every folder below it, deepest first.
func removeFolder(ctx context.Context, root *runtimepaths.Root, folder string, files []homeFile) *Error {
	shown := map[string]homeFile{}
	for _, file := range files {
		shown[file.path] = file
	}
	var remove func(string) *Error
	remove = func(relative string) *Error {
		entries, present, e := root.ListDirectoryEntries(relative)
		if e != nil || !present {
			return failure("ENCRYPTION_CLEANUP_FAILED")
		}
		for _, entry := range entries {
			name := relative + "/" + entry.Name
			if entry.IsDirectory {
				if p := remove(name); p != nil {
					return p
				}
				continue
			}
			file, ok := shown[name]
			if !ok {
				return failure("ENCRYPTION_CLEANUP_FAILED")
			}
			if p := removeConfirmed(ctx, root, file); p != nil {
				return p
			}
		}
		outcome, e := root.RemoveEmptyBackupDirectory(ctx, relative)
		if e != nil || outcome != runtimepaths.BackupRemoved {
			return failure("ENCRYPTION_CLEANUP_FAILED")
		}
		return nil
	}
	return remove(folder)
}

func removeConfirmed(ctx context.Context, root *runtimepaths.Root, file homeFile) *Error {
	if file.digest == "" {
		return failure("ENCRYPTION_CLEANUP_FAILED")
	}
	outcome, e := root.RemoveBackupFile(ctx, file.path, file.size, file.digest)
	if e != nil || outcome != runtimepaths.BackupRemoved {
		return failure("ENCRYPTION_CLEANUP_FAILED")
	}
	return nil
}

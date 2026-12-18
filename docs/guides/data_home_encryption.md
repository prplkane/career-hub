# Data Home encryption and recovery

Career Hub offers optional encryption at rest on Windows. The Data Home
format changes from 2 to 3 when the migration completes. Use an encryption-aware
Career Hub build to open a format 3 Home.

## Enable encryption

1. Save your work and close any other tools that write to the Data Home.
2. Open Settings, find **Encryption at rest**, confirm the writers are stopped
   and choose **Encrypt this workspace**.
3. Save the recovery key somewhere outside the PC before confirming. It is
   displayed once. Losing both the Windows account key and the recovery key
   makes the encrypted data unrecoverable.
4. Career Hub makes and verifies a plain backup of the managed backup roots
   before migrating the database and files. Keep the pre-encryption backup
   until you have verified an encrypted replacement. If migration stops part
   way, follow the recovery screen on the next launch.
5. In Settings, choose **Create local backup**. Keep a copy of the verified
   encrypted ZIP away from this PC and store its recovery key separately.
   Repeat the backup when important career data or saved documents change.
6. Open **Review plain copies** to inspect pre-encryption and interrupted
   backup or restore files. Career Hub requires a verified full encrypted
   backup before deleting confirmed copies. Review any log-retention warning
   before deleting the older backup.

The database and managed career files are encrypted, and the Documents
store retains its authenticated document format. Pre-encryption backups,
explicit readable exports (including `.chvault`) and copies outside the
managed Data Home can contain readable information. File and folder names,
sizes and some technical metadata remain visible. Deleting a plain file
does not securely erase every previous disk copy.

## Restore on another PC

Use an encrypted backup created after enabling encryption. The recovery key
alone cannot replace missing data.

1. Start a fresh Career Hub installation of the same release channel. Its
   Data Home must be plain and have no saved document keys or pending recovery.
2. Copy the encrypted ZIP into the new Home's `backups` directory. Settings
   shows the active Data Home path.
3. Under **Encryption at rest**, confirm writers are stopped and choose
   **Restore from another PC**. Select the ZIP, type its recovery key and
   confirm replacement of the new Home's data.
4. Return to Career Hub and check the Career Vault, applications, saved
   documents and other restored records. The new Windows account unlocks the
   adopted Home on subsequent starts. Reconnect email and the browser
   extension as needed.

The restore authenticates the format 3 archive and imports document keys
wrapped in the archive under the vault key. For a same-Home restore, use
**Restore local backup** with an encrypted backup of that Home. A plain
pre-encryption ZIP is a retained fallback copy which requires a reviewed
recovery procedure and its original document keys.

If startup reports `DATA_HOME_LOCKED`, keep the intact Data Home, key-state
file and backups. Retry after restoring access to the original Windows
account key, or restore a verified encrypted backup in a fresh Home with the
recovery key. The current recovery workflow uses the archive. Direct
in-place recovery of an existing locked Home using its printable key is
still outstanding, so records changed since the last encrypted backup require
particular care.

## Protection and design

- Each Home has a random 256-bit vault key. Windows Credential Manager holds
  the key for the current user's logon. A separate 160-bit random printable
  recovery secret wraps it with AES-256-GCM. HKDF-SHA256 derives separate keys
  for file encryption, database encryption, backup authentication and document
  key wrapping. Key-state version 2 authenticates the wrapped recovery slot
  as well as the Home identity. Legacy version 1 state remains readable.
- `github.com/ncruces/go-sqlite3` works without cgo and supports the Adiantum
  VFS used for the encrypted SQLite image and its journal. Adiantum provides
  confidentiality of database contents at rest. Live database pages lack
  authentication tags. SQLite integrity checks validate database structure.
  The WAL index and filesystem metadata can reveal structural information.
- Managed files use authenticated AES-256-GCM envelopes with fresh nonces.
  Their authentication binds the Home and key identity. It does not detect all
  swaps of whole envelopes within a Home or rollback to an older valid copy.
  Format 3 backups authenticate their manifest and vault section with
  HMAC-SHA256 and verify the stored payload digests before restore.
- The intended boundary is a copied Data Home or encrypted backup whose
  reader lacks the Windows key and recovery key. An unlocked workspace, a
  compromised account with credential access, or an administrator controlling
  the running PC can expose the record. Encryption is not secure deletion,
  an anti-rollback mechanism or a substitute for Windows account security.
- A passphrase, scheduled backups and remote backup destinations are later
  work. Portable recovery must be exercised with a verified encrypted ZIP
  and the matching recovery key on a fresh Windows installation before an
  owner adopts the feature for important data.

The Windows key-store behavior is described in the [CredRead documentation](https://learn.microsoft.com/en-us/windows/win32/api/wincred/nf-wincred-credreadw).
The driver's [Adiantum documentation](https://github.com/ncruces/go-sqlite3/tree/v0.38.2/vfs/adiantum)
describes its confidentiality and integrity limits.

// Package vaultkey owns the Data Home vault key and the slots that unlock it.
// It performs no filesystem or network operation and never logs.
//
// Each Data Home has one random 256-bit vault key. Purpose subkeys are derived
// from it with HKDF-SHA256 (info "CareerHub vault v1 " + purpose) for the
// database cipher, sealed files and backup integrity tags. Nothing is
// encrypted with the vault key itself.
//
// Two slots unlock the key in this version:
//
//   - Windows slot: the vault key in Windows Credential Manager, addressed as
//     CareerHub/{channel}/vault-key/{data_home_id}/{key_id}. Windows protects
//     the entry under the owner's logon, so normal starts unlock silently.
//   - Recovery slot: a printable recovery key wraps the vault key with
//     AES-256-GCM. The recovery key is 160 random bits written as 32 Crockford
//     base32 characters plus a 4-character checksum, in nine groups of four.
//     The checksum tells a typing mistake apart from a wrong key. The wrapping
//     key is HKDF-SHA256(recovery secret, slot salt, "CareerHub vault v1
//     recovery wrap"); the additional data binds the slot to its Data Home
//     and key id. A random 160-bit secret needs no slow password hash.
//
// The key state is a small non-secret file: canonical compact JSON with
// sorted fields and one final LF, at most 4,096 bytes. It holds the version,
// data_home_id, key_id, a key check value and a slots list whose entries are
// tagged by kind. The check value is HMAC-SHA256 over both ids under a
// dedicated subkey; Unlock and Recover refuse a key that does not match it, so
// a wrong key is never used to read or write anything.
// Version 1 requires exactly one recovery slot. A file with another version
// or slot kind is reported as unsupported, not invalid, so a later version
// can add a passphrase slot and an older build refuses it clearly.
//
// Create draws, in order: a 16-byte key id, the 32-byte vault key, the 20-byte
// recovery secret, a 16-byte salt and a 12-byte nonce. It passes the state
// bytes to the caller's persist callback before writing the Windows slot, so
// the recovery slot is durable first. Nothing is encrypted under the key until
// Create returns; if the Windows write fails the caller discards the state.
//
// These formats are permanent once an owner has printed a recovery key.
// Known-answer tests pin every one of them.
//
// Vault, RecoveryKey and errors format as fixed text and never reveal key
// material through fmt. Garbage collection is not secret zeroization; Forget
// clears the key bytes this package holds.
package vaultkey

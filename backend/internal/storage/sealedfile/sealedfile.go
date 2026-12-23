// Package sealedfile implements the authenticated format for Data Home files
// encrypted at rest. It performs no filesystem or key-store operation.
//
// Layout, all fixed-length except the payload:
//
//	magic       7 bytes  "CHSEAL\x00"
//	version     1 byte   1
//	data_home   35 bytes dh_ + 32 lowercase hex
//	key_id      35 bytes vk_ + 32 lowercase hex
//	nonce       12 bytes fresh random per seal
//	ciphertext  n bytes  AES-256-GCM
//	tag         16 bytes
//
// The first 78 bytes, prefixed with a domain label, are the additional data.
// The overhead is a constant 106 bytes, so the plaintext size of a sealed
// file follows from its size on disk without reading it.
//
// A sealed file is bound to its Data Home and vault key, not to its path:
// files move between folders, staging areas and restored copies, so a path
// binding would break them. Authentication therefore detects any change to a
// file's bytes, but not a whole sealed file swapped for, or rolled back to,
// another file sealed under the same key.
//
// The key is the vault's file subkey. Errors carry fixed codes and never
// include content, identifiers or key bytes.
package sealedfile

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"fmt"
	"io"
)

const (
	Version    = 1
	KeyBytes   = 32
	NonceBytes = 12
	TagBytes   = 16
	idBytes    = 35

	magic       = "CHSEAL\x00"
	headerBytes = len(magic) + 1 + 2*idBytes
	aadLabel    = "CareerHub sealed file v1\x00"

	// Overhead is the constant size difference between a sealed file and its
	// plaintext.
	Overhead = headerBytes + NonceBytes + TagBytes

	// MaxPlaintextBytes bounds one sealed file's content.
	MaxPlaintextBytes = 32 << 20

	CodeNotSealed            = "SEALED_FILE_NOT_SEALED"
	CodeInvalid              = "SEALED_FILE_INVALID"
	CodeKeyInvalid           = "SEALED_FILE_KEY_INVALID"
	CodeSizeInvalid          = "SEALED_FILE_SIZE_INVALID"
	CodeContextInvalid       = "SEALED_FILE_CONTEXT_INVALID"
	CodeContextMismatch      = "SEALED_FILE_CONTEXT_MISMATCH"
	CodeAuthenticationFailed = "SEALED_FILE_AUTHENTICATION_FAILED"
)

// Error carries a stable code and fixed text.
type Error struct{ Code string }

func (e *Error) Error() string {
	if e != nil {
		switch e.Code {
		case CodeNotSealed:
			return "The file is not sealed."
		case CodeKeyInvalid:
			return "The file encryption key must be exactly 32 bytes."
		case CodeSizeInvalid:
			return "The file exceeds the supported sealed size."
		case CodeContextInvalid:
			return "The sealed file context is invalid."
		case CodeContextMismatch:
			return "The sealed file belongs to another Data Home or key."
		case CodeAuthenticationFailed:
			return "The sealed file failed authentication."
		}
	}
	return "The sealed file is invalid."
}

func (e *Error) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, e.Error()) }

func failure(code string) error { return &Error{Code: code} }

// Context names the Data Home and vault key a file is sealed under.
type Context struct {
	DataHomeID string
	KeyID      string
}

func opaqueID(value, prefix string) bool {
	if len(value) != idBytes || value[:len(prefix)] != prefix {
		return false
	}
	for i := len(prefix); i < len(value); i++ {
		c := value[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func (c Context) header() ([]byte, error) {
	if !opaqueID(c.DataHomeID, "dh_") || !opaqueID(c.KeyID, "vk_") {
		return nil, failure(CodeContextInvalid)
	}
	header := make([]byte, 0, headerBytes)
	header = append(header, magic...)
	header = append(header, Version)
	header = append(header, c.DataHomeID...)
	return append(header, c.KeyID...), nil
}

// IsSealed reports whether data begins with the sealed-file magic and version.
// It does not authenticate anything.
func IsSealed(data []byte) bool {
	return len(data) > len(magic) && string(data[:len(magic)]) == magic && data[len(magic)] == Version
}

// PlaintextSize returns the plaintext length of a sealed file of diskSize
// bytes, or false when diskSize cannot be a sealed file.
func PlaintextSize(diskSize int64) (int64, bool) {
	if diskSize < int64(Overhead) || diskSize-int64(Overhead) > MaxPlaintextBytes {
		return 0, false
	}
	return diskSize - int64(Overhead), true
}

func newGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != KeyBytes {
		return nil, failure(CodeKeyInvalid)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, failure(CodeKeyInvalid)
	}
	return cipher.NewGCM(block)
}

// Seal encrypts plaintext with a fresh random nonce.
func Seal(plaintext, key []byte, context Context) ([]byte, error) {
	var nonce [NonceBytes]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, failure(CodeInvalid)
	}
	return seal(plaintext, key, context, nonce[:])
}

func seal(plaintext, key []byte, context Context, nonce []byte) ([]byte, error) {
	if len(plaintext) > MaxPlaintextBytes {
		return nil, failure(CodeSizeInvalid)
	}
	header, err := context.header()
	if err != nil {
		return nil, err
	}
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(plaintext)+Overhead)
	out = append(out, header...)
	out = append(out, nonce...)
	return gcm.Seal(out, nonce, plaintext, additionalData(header)), nil
}

func additionalData(header []byte) []byte {
	return append([]byte(aadLabel), header...)
}

// Open authenticates and decrypts a sealed file. Data without the magic is
// CodeNotSealed, so a caller can tell plaintext from a damaged sealed file.
// Failure never returns partial plaintext.
func Open(data, key []byte, context Context) ([]byte, error) {
	if !IsSealed(data) {
		return nil, failure(CodeNotSealed)
	}
	want, err := context.header()
	if err != nil {
		return nil, err
	}
	if _, ok := PlaintextSize(int64(len(data))); !ok {
		return nil, failure(CodeInvalid)
	}
	if string(data[:headerBytes]) != string(want) {
		return nil, failure(CodeContextMismatch)
	}
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	nonce := data[headerBytes : headerBytes+NonceBytes]
	plaintext, err := gcm.Open(nil, nonce, data[headerBytes+NonceBytes:], additionalData(data[:headerBytes]))
	if err != nil {
		return nil, failure(CodeAuthenticationFailed)
	}
	if plaintext == nil {
		plaintext = []byte{}
	}
	return plaintext, nil
}

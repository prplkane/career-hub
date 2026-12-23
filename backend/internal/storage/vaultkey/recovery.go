package vaultkey

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"fmt"
	"io"
	"strings"
)

const (
	recoverySecretBytes = 20
	recoveryDataChars   = 32 // 160 bits in 5-bit characters
	recoveryCheckChars  = 4  // 20 checksum bits
	recoveryChars       = recoveryDataChars + recoveryCheckChars

	// crockford is Crockford's base32 alphabet: no I, L, O or U.
	crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

	recoveryChecksumLabel = "CareerHub vault v1 recovery key\x00"
	recoveryWrapInfo      = "CareerHub vault v1 recovery wrap"
	recoverySlotLabel     = "CareerHub vault v1 recovery slot\x00"
)

// RecoveryKey is the printable recovery key returned once by Create. Show it
// with Text; fmt prints only a fixed placeholder.
type RecoveryKey struct{ secret []byte }

// Text returns the key as nine groups of four characters joined by hyphens.
func (k *RecoveryKey) Text() string {
	if k == nil || len(k.secret) != recoverySecretBytes {
		return ""
	}
	chars := encodeRecovery(k.secret)
	var b strings.Builder
	for i := 0; i < len(chars); i += 4 {
		if i > 0 {
			b.WriteByte('-')
		}
		b.WriteString(chars[i : i+4])
	}
	return b.String()
}

// Forget clears the recovery secret held by k.
func (k *RecoveryKey) Forget() {
	if k != nil {
		clear(k.secret)
		k.secret = nil
	}
}

func (*RecoveryKey) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, "[recovery key]") }

func encodeRecovery(secret []byte) string {
	out := make([]byte, 0, recoveryChars)
	out = appendBase32(out, secret, recoveryDataChars)
	return string(appendBase32(out, recoveryChecksum(secret), recoveryCheckChars))
}

// appendBase32 writes the first count*5 bits of data, most significant first.
func appendBase32(out, data []byte, count int) []byte {
	for i := 0; i < count; i++ {
		var v byte
		for bit := i * 5; bit < i*5+5; bit++ {
			v = v<<1 | (data[bit/8]>>(7-bit%8))&1
		}
		out = append(out, crockford[v])
	}
	return out
}

func recoveryChecksum(secret []byte) []byte {
	sum := sha256.Sum256(append([]byte(recoveryChecksumLabel), secret...))
	return sum[:3] // only the first 20 bits are encoded
}

// parseRecoveryKey accepts the printed form in any case, with or without
// hyphens and spaces, and reads O as 0 and I or L as 1.
func parseRecoveryKey(text string) ([]byte, error) {
	if len(text) > 128 {
		return nil, failure(CodeRecoveryMalformed)
	}
	values := make([]byte, 0, recoveryChars)
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case c == '-' || c == ' ' || c == '\t':
			continue
		case c >= 'a' && c <= 'z':
			c -= 'a' - 'A'
		}
		switch c {
		case 'O':
			c = '0'
		case 'I', 'L':
			c = '1'
		}
		index := strings.IndexByte(crockford, c)
		if index < 0 {
			return nil, failure(CodeRecoveryMalformed)
		}
		values = append(values, byte(index))
	}
	if len(values) != recoveryChars {
		return nil, failure(CodeRecoveryMalformed)
	}
	secret := make([]byte, recoverySecretBytes)
	for i, v := range values[:recoveryDataChars] {
		for b := 0; b < 5; b++ {
			bit := i*5 + b
			secret[bit/8] |= ((v >> (4 - b)) & 1) << (7 - bit%8)
		}
	}
	if encodeRecovery(secret)[recoveryDataChars:] != string(crockfordChars(values[recoveryDataChars:])) {
		clear(secret)
		return nil, failure(CodeRecoveryMalformed)
	}
	return secret, nil
}

func crockfordChars(values []byte) []byte {
	out := make([]byte, len(values))
	for i, v := range values {
		out[i] = crockford[v]
	}
	return out
}

func recoveryAAD(homeID, keyID string) []byte {
	return []byte(recoverySlotLabel + homeID + "\x00" + keyID)
}

func recoveryAEAD(secret, salt []byte) (cipher.AEAD, error) {
	wrapKey, err := hkdf.Key(sha256.New, secret, salt, recoveryWrapInfo, KeyBytes)
	if err != nil {
		return nil, err
	}
	defer clear(wrapKey)
	block, err := aes.NewCipher(wrapKey)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func wrapRecovery(vaultKey, secret, salt, nonce []byte, homeID, keyID string) ([]byte, error) {
	aead, err := recoveryAEAD(secret, salt)
	if err != nil {
		return nil, err
	}
	return aead.Seal(nil, nonce, vaultKey, recoveryAAD(homeID, keyID)), nil
}

func unwrapRecovery(wrapped, secret, salt, nonce []byte, homeID, keyID string) ([]byte, error) {
	aead, err := recoveryAEAD(secret, salt)
	if err != nil {
		return nil, failure(CodeRecoveryIncorrect)
	}
	key, err := aead.Open(nil, nonce, wrapped, recoveryAAD(homeID, keyID))
	if err != nil || len(key) != KeyBytes {
		clear(key)
		return nil, failure(CodeRecoveryIncorrect)
	}
	return key, nil
}

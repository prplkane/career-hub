package sealedfile

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
)

var (
	testContext = Context{DataHomeID: "dh_00112233445566778899aabbccddeeff", KeyID: "vk_000102030405060708090a0b0c0d0e0f"}
	testKey     = bytes.Repeat([]byte{0x42}, KeyBytes)
)

// kaSealed is "career record\n" sealed under testKey and testContext with the
// nonce 00..0b. It was checked against an independent AES-GCM implementation.
// Changing it breaks every sealed file already on disk.
const kaSealed = "43485345414c000164685f3030313132323333343435353636373738383939616162626363646465656666766b5f3030303130323033303430353036303730383039306130623063306430653066000102030405060708090a0b66bfe3b8d45ed279f8652b61b5d78eb126d6ae173794fe68a877fc4b71b5"

func code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func TestSealKnownAnswer(t *testing.T) {
	nonce := make([]byte, NonceBytes)
	for i := range nonce {
		nonce[i] = byte(i)
	}
	sealed, err := seal([]byte("career record\n"), testKey, testContext, nonce)
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(sealed); got != kaSealed {
		t.Fatalf("sealed bytes changed: %s", got)
	}
	if Overhead != 106 || len(sealed) != len("career record\n")+Overhead {
		t.Fatalf("overhead %d, sealed %d", Overhead, len(sealed))
	}
	plain, err := Open(sealed, testKey, testContext)
	if err != nil || string(plain) != "career record\n" {
		t.Fatalf("open %q %v", plain, err)
	}
}

func TestSealUsesFreshNoncesAndRoundTrips(t *testing.T) {
	for _, plaintext := range [][]byte{nil, {}, []byte("x"), bytes.Repeat([]byte("data "), 10000)} {
		a, err := Seal(plaintext, testKey, testContext)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := Seal(plaintext, testKey, testContext)
		if bytes.Equal(a, b) {
			t.Fatal("two seals of the same content are identical")
		}
		if !IsSealed(a) {
			t.Fatal("sealed output not recognised")
		}
		if size, ok := PlaintextSize(int64(len(a))); !ok || size != int64(len(plaintext)) {
			t.Fatalf("plaintext size %d %v", size, ok)
		}
		got, err := Open(a, testKey, testContext)
		if err != nil || !bytes.Equal(got, plaintext) || got == nil {
			t.Fatalf("round trip %v", err)
		}
		if len(plaintext) > 0 && bytes.Contains(a, plaintext[:1+len(plaintext)/2]) {
			t.Fatal("plaintext visible in sealed bytes")
		}
	}
}

func TestOpenFailsClosed(t *testing.T) {
	sealed, err := Seal([]byte("profile: private\n"), testKey, testContext)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Open([]byte("profile: private\n"), testKey, testContext); code(err) != CodeNotSealed {
		t.Fatalf("plaintext %v", err)
	}
	if _, err = Open(sealed, bytes.Repeat([]byte{1}, KeyBytes), testContext); code(err) != CodeAuthenticationFailed {
		t.Fatalf("wrong key %v", err)
	}
	if _, err = Open(sealed, testKey[:31], testContext); code(err) != CodeKeyInvalid {
		t.Fatalf("short key %v", err)
	}
	other := testContext
	other.DataHomeID = "dh_ffeeddccbbaa99887766554433221100"
	if _, err = Open(sealed, testKey, other); code(err) != CodeContextMismatch {
		t.Fatalf("other home %v", err)
	}
	other = testContext
	other.KeyID = "vk_ffeeddccbbaa99887766554433221100"
	if _, err = Open(sealed, testKey, other); code(err) != CodeContextMismatch {
		t.Fatalf("other key id %v", err)
	}
	// Every single-byte change is detected.
	for i := range sealed {
		changed := bytes.Clone(sealed)
		changed[i] ^= 0x01
		if _, err = Open(changed, testKey, testContext); err == nil {
			t.Fatalf("change at byte %d went undetected", i)
		}
	}
	for _, cut := range []int{0, 7, 8, Overhead - 1, len(sealed) - 1} {
		if _, err = Open(sealed[:cut], testKey, testContext); err == nil {
			t.Fatalf("truncation to %d accepted", cut)
		}
	}
	for _, bad := range []Context{{}, {DataHomeID: testContext.DataHomeID, KeyID: "key_000102030405060708090a0b0c0d0e0f"}, {DataHomeID: strings.ToUpper(testContext.DataHomeID), KeyID: testContext.KeyID}} {
		if _, err = Seal(nil, testKey, bad); code(err) != CodeContextInvalid {
			t.Fatalf("context %+v: %v", bad, err)
		}
	}
	if _, err = Seal(make([]byte, MaxPlaintextBytes+1), testKey, testContext); code(err) != CodeSizeInvalid {
		t.Fatalf("oversize %v", err)
	}
	if _, ok := PlaintextSize(int64(Overhead) - 1); ok {
		t.Fatal("size below overhead accepted")
	}
	if out := fmt.Sprintf("%v %+v", &Error{Code: CodeAuthenticationFailed}, &Error{}); strings.Contains(out, "dh_") {
		t.Fatal("error text names an id")
	}
}

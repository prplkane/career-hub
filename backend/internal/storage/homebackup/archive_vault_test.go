package homebackup

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"careerhub.local/backend/internal/storage/datahome"
	"careerhub.local/backend/internal/storage/vaultkey"
)

type memoryVaultKeys struct{ values map[string][]byte }

func (b *memoryVaultKeys) Write(target string, secret []byte) error {
	b.values[target] = bytes.Clone(secret)
	return nil
}

func (b *memoryVaultKeys) Read(target string) ([]byte, bool, error) {
	value, ok := b.values[target]
	return bytes.Clone(value), ok, nil
}

func (b *memoryVaultKeys) Delete(target string) (bool, error) {
	_, ok := b.values[target]
	delete(b.values, target)
	return ok, nil
}

// testBackupVault makes a backup vault for homeID whose every random byte is
// seed, so separate processes derive the same keys from the same seed.
func testBackupVault(t testing.TB, homeID string, seed byte) *Vault {
	t.Helper()
	manager, err := vaultkey.NewManager("stable", &memoryVaultKeys{values: map[string][]byte{}}, func(size int) ([]byte, error) {
		return bytes.Repeat([]byte{seed}, size), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	key, recovery, err := manager.Create(homeID, func([]byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	recovery.Forget()
	defer key.Forget()
	vault, p := NewVault(key)
	if p != nil {
		t.Fatal(p)
	}
	t.Cleanup(vault.Forget)
	return vault
}

var testDocumentKeyID = "key_" + strings.Repeat("a", 32)

func encryptedManifest(files ...File) Manifest {
	manifest := testManifest(files...)
	manifest.FormatVersion = EncryptedFormatVersion
	manifest.DataHomeFormatVersion = datahome.EncryptedFormatVersion
	return manifest
}

// encryptedZIP builds a format 3 archive whose vault.json and MAC come from v,
// letting edit change vault.json or the MAC before they are written.
func encryptedZIP(t *testing.T, v *Vault, manifest Manifest, edit func(section []byte, mac string) ([]byte, string), entries ...fixtureEntry) []byte {
	t.Helper()
	raw := manifestJSON(t, manifest)
	section, p := encodeVaultSection(v, map[string][]byte{testDocumentKeyID: bytes.Repeat([]byte{7}, documentKeyBytes)})
	if p != nil {
		t.Fatal(p)
	}
	mac := hex.EncodeToString(backupMAC(v.macKey, raw, section))
	if edit != nil {
		section, mac = edit(section, mac)
	}
	return fixtureZIP(t, raw, append([]fixtureEntry{{VaultSectionName, string(section), 0600}, {MACName, mac, 0600}}, entries...)...)
}

func wantProblem(t *testing.T, p *Error, code string) {
	t.Helper()
	if p == nil || p.Code != code {
		t.Fatalf("want %s, got %v", code, p)
	}
}

func TestBackupMACKnownAnswer(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	got := hex.EncodeToString(backupMAC(key, []byte(`{"format_version":3}`), []byte(`{"version":1}`)))
	if got != "b65dd285f31010652b914643214313dd2b57e56ccf65d1f68d55b7310c7b0dca" {
		t.Fatalf("backup MAC changed: %s", got)
	}
}

func TestEncryptedArchiveAuthentication(t *testing.T) {
	ctx := context.Background()
	vault := testBackupVault(t, testHomeID, 0x21)
	other := testBackupVault(t, testHomeID, 0x22)
	foreign := testBackupVault(t, "dh_"+strings.Repeat("f", 32), 0x23)
	file := testFile("jobs/a.txt", "stored bytes")
	raw := encryptedZIP(t, vault, encryptedManifest(file), nil, fixtureEntry{"jobs/a.txt", "stored bytes", 0600})
	archive, p := inspectBytes(raw)
	if p != nil || !archive.Encrypted() {
		t.Fatal("format 3 archive refused", p)
	}
	if p = archive.Verify(ctx); p != nil {
		t.Fatal(p)
	}
	if p = archive.Authenticate(vault); p != nil {
		t.Fatal(p)
	}
	wantProblem(t, archive.Authenticate(nil), "BACKUP_VAULT_REQUIRED")
	wantProblem(t, archive.Authenticate(other), "BACKUP_VAULT_MISMATCH")
	wantProblem(t, archive.Authenticate(foreign), "BACKUP_VAULT_MISMATCH")

	keys, p := archive.DocumentKeys(vault)
	if p != nil || len(keys) != 1 || !bytes.Equal(keys[testDocumentKeyID], bytes.Repeat([]byte{7}, documentKeyBytes)) {
		t.Fatal("document key did not unwrap", p)
	}
	clear(keys[testDocumentKeyID])
	if _, p = archive.DocumentKeys(other); p == nil {
		t.Fatal("another vault unwrapped the document key")
	}

	flip := func(value string, at int) string {
		b := []byte(value)
		if b[at] == '0' {
			b[at] = '1'
		} else {
			b[at] = '0'
		}
		return string(b)
	}
	for name, edit := range map[string]func([]byte, string) ([]byte, string){
		"mac": func(section []byte, mac string) ([]byte, string) { return section, flip(mac, 0) },
		"wrapped key": func(section []byte, mac string) ([]byte, string) {
			var s vaultSection
			if json.Unmarshal(section, &s) != nil {
				t.Fatal("section")
			}
			s.DocumentKeys[0].Wrapped = flip(s.DocumentKeys[0].Wrapped, 0)
			out, _ := json.Marshal(s)
			return out, mac
		},
	} {
		tampered, p := inspectBytes(encryptedZIP(t, vault, encryptedManifest(), edit))
		if p != nil {
			t.Fatal(name, p)
		}
		wantProblem(t, tampered.Authenticate(vault), "BACKUP_AUTHENTICATION_FAILED")
		if _, p = tampered.DocumentKeys(vault); p == nil {
			t.Fatal(name, "tampered archive unwrapped keys")
		}
	}

	plain, p := inspectBytes(fixtureZIP(t, manifestJSON(t, testManifest())))
	if p != nil || plain.Encrypted() {
		t.Fatal("format 2 archive", p)
	}
	if p = plain.Authenticate(nil); p != nil {
		t.Fatal(p)
	}
	wantProblem(t, plain.Authenticate(vault), "BACKUP_ENCRYPTION_REQUIRED")

	forgotten := testBackupVault(t, testHomeID, 0x21)
	forgotten.Forget()
	wantProblem(t, archive.Authenticate(forgotten), "BACKUP_VAULT_INVALID")
}

func TestInspectRefusesMalformedEncryptedArchives(t *testing.T) {
	vault := testBackupVault(t, testHomeID, 0x21)
	foreign := testBackupVault(t, "dh_"+strings.Repeat("f", 32), 0x23)
	reshape := func(change func(map[string]any)) func([]byte, string) ([]byte, string) {
		return func(section []byte, mac string) ([]byte, string) {
			var fields map[string]any
			if json.Unmarshal(section, &fields) != nil {
				t.Fatal("section")
			}
			change(fields)
			out, _ := json.Marshal(fields)
			return out, mac
		}
	}
	firstKey := func(fields map[string]any) map[string]any {
		return fields["document_keys"].([]any)[0].(map[string]any)
	}
	manifest := manifestJSON(t, encryptedManifest())
	mac := strings.Repeat("0", 64)
	for name, tc := range map[string]struct {
		raw  []byte
		code string
	}{
		"missing mac":   {fixtureZIP(t, manifest, fixtureEntry{VaultSectionName, "{}", 0600}), "BACKUP_VAULT_INVALID"},
		"missing vault": {fixtureZIP(t, manifest, fixtureEntry{MACName, mac, 0600}), "BACKUP_VAULT_INVALID"},
		"format 2 with vault": {fixtureZIP(t, manifestJSON(t, testManifest()), fixtureEntry{VaultSectionName, "{}", 0600}, fixtureEntry{MACName, mac, 0600}),
			"BACKUP_MEMBERSHIP_INVALID"},
		"uppercase mac": {encryptedZIP(t, vault, encryptedManifest(), func(s []byte, m string) ([]byte, string) { return s, strings.ToUpper(m) }), "BACKUP_VAULT_INVALID"},
		"short mac":     {encryptedZIP(t, vault, encryptedManifest(), func(s []byte, m string) ([]byte, string) { return s, m[:62] }), "BACKUP_VAULT_INVALID"},
		"extra field":   {encryptedZIP(t, vault, encryptedManifest(), reshape(func(f map[string]any) { f["extra"] = 1 })), "BACKUP_VAULT_INVALID"},
		"version":       {encryptedZIP(t, vault, encryptedManifest(), reshape(func(f map[string]any) { f["version"] = 2 })), "BACKUP_VAULT_INVALID"},
		"foreign home": {encryptedZIP(t, vault, encryptedManifest(), reshape(func(f map[string]any) { f["key_state"] = string(foreign.keyState) })),
			"BACKUP_VAULT_INVALID"},
		"noncanonical state": {encryptedZIP(t, vault, encryptedManifest(), reshape(func(f map[string]any) { f["key_state"] = " " + f["key_state"].(string) })),
			"BACKUP_VAULT_INVALID"},
		"key id": {encryptedZIP(t, vault, encryptedManifest(), reshape(func(f map[string]any) { firstKey(f)["key_id"] = "dk_" + strings.Repeat("a", 32) })),
			"BACKUP_VAULT_INVALID"},
		"duplicate key": {encryptedZIP(t, vault, encryptedManifest(), reshape(func(f map[string]any) {
			f["document_keys"] = append(f["document_keys"].([]any), firstKey(f))
		})), "BACKUP_VAULT_INVALID"},
		"short wrapped key": {encryptedZIP(t, vault, encryptedManifest(), reshape(func(f map[string]any) { firstKey(f)["wrapped"] = "00" })), "BACKUP_VAULT_INVALID"},
	} {
		if _, p := inspectBytes(tc.raw); p == nil || p.Code != tc.code {
			t.Errorf("%s: want %s, got %v", name, tc.code, p)
		}
	}
}

func TestEncodeVaultSectionRefusals(t *testing.T) {
	vault := testBackupVault(t, testHomeID, 0x21)
	key := bytes.Repeat([]byte{7}, documentKeyBytes)
	if _, p := encodeVaultSection(nil, nil); p == nil {
		t.Fatal("nil vault encoded")
	}
	if _, p := encodeVaultSection(vault, map[string][]byte{testDocumentKeyID: key[:31]}); p == nil {
		t.Fatal("short document key encoded")
	}
	if _, p := encodeVaultSection(vault, map[string][]byte{"key_" + strings.Repeat("A", 32): key}); p == nil {
		t.Fatal("invalid key ID encoded")
	}
	many := map[string][]byte{}
	for i := 0; i <= maxDocumentKeys; i++ {
		many["key_"+strings.Repeat("0", 30)+hex.EncodeToString([]byte{byte(i)})] = key
	}
	if _, p := encodeVaultSection(vault, many); p == nil {
		t.Fatal("too many document keys encoded")
	}
	empty, p := encodeVaultSection(vault, nil)
	if p != nil || !bytes.Contains(empty, []byte(`"document_keys":[]`)) {
		t.Fatalf("empty section %s %v", empty, p)
	}
}

// The wrap subkey, label and AAD are pinned: this wrapped key was computed
// independently from the seeded vault key (0x21 repeated) and must unwrap.
func TestDocumentKeyWrapKnownAnswer(t *testing.T) {
	vault := testBackupVault(t, testHomeID, 0x21)
	section, err := json.Marshal(vaultSection{
		DocumentKeys: []wrappedDocumentKey{{testDocumentKeyID, "000102030405060708090a0b",
			"69a4ba2985cbdd369438f8af2ac5ad9c6e2ad300cd1ebae6f64faeb107c1ea5214700d2cd8026a190e7f076a48d0d174"}},
		KeyState: string(vault.keyState),
		Version:  vaultSectionVers,
	})
	if err != nil {
		t.Fatal(err)
	}
	manifest := manifestJSON(t, encryptedManifest())
	mac := hex.EncodeToString(backupMAC(vault.macKey, manifest, section))
	archive, p := inspectBytes(fixtureZIP(t, manifest, fixtureEntry{VaultSectionName, string(section), 0600}, fixtureEntry{MACName, mac, 0600}))
	if p != nil {
		t.Fatal(p)
	}
	keys, p := archive.DocumentKeys(vault)
	if p != nil || !bytes.Equal(keys[testDocumentKeyID], bytes.Repeat([]byte{7}, documentKeyBytes)) {
		t.Fatal("known wrapped key did not unwrap", p)
	}
}

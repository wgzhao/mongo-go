package config

import (
	"errors"
	"strings"
	"testing"
)

func TestEncryptDecryptProfilePasswordRoundTrip(t *testing.T) {
	origSeed := profileKeySeedFunc
	t.Cleanup(func() { profileKeySeedFunc = origSeed })
	profileKeySeedFunc = func() ([]string, error) {
		return []string{"darwin", "machine-A", "501", "alice"}, nil
	}

	plain := "p@ss:w/rd#2026!中文"
	enc1, err := EncryptProfilePassword(plain)
	if err != nil {
		t.Fatalf("EncryptProfilePassword(1): %v", err)
	}
	if !strings.HasPrefix(enc1, encryptedPasswordPrefix) {
		t.Fatalf("expected prefix %q, got %q", encryptedPasswordPrefix, enc1)
	}
	if strings.Contains(enc1, plain) {
		t.Fatalf("encrypted value leaked plaintext: %q", enc1)
	}

	enc2, err := EncryptProfilePassword(plain)
	if err != nil {
		t.Fatalf("EncryptProfilePassword(2): %v", err)
	}
	if enc1 == enc2 {
		t.Fatal("expected random nonce to produce distinct ciphertexts")
	}

	dec, err := DecryptProfilePassword(enc1)
	if err != nil {
		t.Fatalf("DecryptProfilePassword: %v", err)
	}
	if dec != plain {
		t.Fatalf("decrypted = %q, want %q", dec, plain)
	}

	// Empty plaintext / ciphertext pass through as empty.
	if encEmpty, err := EncryptProfilePassword(""); err != nil || encEmpty != "" {
		t.Fatalf("EncryptProfilePassword empty = (%q, %v), want (\"\", nil)", encEmpty, err)
	}
	if decEmpty, err := DecryptProfilePassword(""); err != nil || decEmpty != "" {
		t.Fatalf("DecryptProfilePassword empty = (%q, %v), want (\"\", nil)", decEmpty, err)
	}
}

func TestDecryptProfilePasswordCrossMachineFailsCleanly(t *testing.T) {
	origSeed := profileKeySeedFunc
	t.Cleanup(func() { profileKeySeedFunc = origSeed })

	profileKeySeedFunc = func() ([]string, error) {
		return []string{"darwin", "machine-A", "501", "alice"}, nil
	}
	enc, err := EncryptProfilePassword("superSecret")
	if err != nil {
		t.Fatalf("EncryptProfilePassword: %v", err)
	}

	// Simulate copying profiles.json to another machine.
	profileKeySeedFunc = func() ([]string, error) {
		return []string{"linux", "machine-B", "1000", "bob"}, nil
	}
	_, err = DecryptProfilePassword(enc)
	if err == nil {
		t.Fatal("expected decryption failure on different machine")
	}
	if !errors.Is(err, ErrProfilePasswordDecrypt) {
		t.Fatalf("expected ErrProfilePasswordDecrypt, got %v", err)
	}
	for _, want := range []string{"bound to the machine", "--save-profile --save-password", "-p"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q missing guidance %q", err.Error(), want)
		}
	}
}

func TestDecryptProfilePasswordInvalidInputs(t *testing.T) {
	cases := []struct {
		name string
		val  string
	}{
		{"missing_prefix", "not-prefixed"},
		{"invalid_base64", "v1:!!!not-base64!!!"},
		{"truncated", "v1:AAAA"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecryptProfilePassword(tc.val)
			if !errors.Is(err, ErrProfilePasswordDecrypt) {
				t.Fatalf("DecryptProfilePassword(%q) err = %v, want ErrProfilePasswordDecrypt", tc.val, err)
			}
		})
	}
}

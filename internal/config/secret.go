package config

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"runtime"
	"strings"
	"sync"
)

const (
	encryptedPasswordPrefix = "v1:"
	profileKeyDomain        = "mongo-go/profile-password/v1"
)

// ErrProfilePasswordDecrypt is returned when a profile's encrypted password
// cannot be decrypted (for example because the profile was copied from another
// machine or user account, or the ciphertext was modified).
var ErrProfilePasswordDecrypt = errors.New("cannot decrypt saved profile password")

var (
	cachedMachineIDOnce sync.Once
	cachedMachineID     string

	// profileKeySeedFunc allows tests to simulate key derivation on a different
	// machine/user without mutating host state.
	profileKeySeedFunc = defaultProfileKeySeed
)

// EncryptProfilePassword encrypts plaintext using AES-256-GCM with a key
// derived from the current machine and OS user. An empty plaintext returns "".
func EncryptProfilePassword(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	key, err := deriveProfileKey()
	if err != nil {
		return "", fmt.Errorf("derive profile encryption key: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("init cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("init gcm: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("generate nonce: %w", err)
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), []byte(profileKeyDomain))
	return encryptedPasswordPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptProfilePassword decrypts a value produced by EncryptProfilePassword.
func DecryptProfilePassword(encoded string) (string, error) {
	if encoded == "" {
		return "", nil
	}
	if !strings.HasPrefix(encoded, encryptedPasswordPrefix) {
		return "", fmt.Errorf("%w (unsupported format); pass -p to authenticate or re-save with --save-profile --save-password", ErrProfilePasswordDecrypt)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, encryptedPasswordPrefix))
	if err != nil {
		return "", fmt.Errorf("%w (invalid encoding); pass -p to authenticate or re-save with --save-profile --save-password", ErrProfilePasswordDecrypt)
	}
	key, err := deriveProfileKey()
	if err != nil {
		return "", fmt.Errorf("derive profile encryption key: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("init cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("init gcm: %w", err)
	}
	nonceSize := gcm.NonceSize()
	if len(raw) < nonceSize+gcm.Overhead() {
		return "", fmt.Errorf("%w (truncated ciphertext); pass -p to authenticate or re-save with --save-profile --save-password", ErrProfilePasswordDecrypt)
	}
	nonce, ciphertext := raw[:nonceSize], raw[nonceSize:]
	plain, err := gcm.Open(nil, nonce, ciphertext, []byte(profileKeyDomain))
	if err != nil {
		return "", fmt.Errorf("%w (credentials are bound to the machine and user that saved them); pass -p to authenticate or re-save with --save-profile --save-password", ErrProfilePasswordDecrypt)
	}
	return string(plain), nil
}

func deriveProfileKey() ([]byte, error) {
	parts, err := profileKeySeedFunc()
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	writeLenPrefixed(h, profileKeyDomain)
	for _, p := range parts {
		writeLenPrefixed(h, p)
	}
	sum := h.Sum(nil)
	return sum, nil
}

func writeLenPrefixed(w io.Writer, s string) {
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(s)))
	_, _ = w.Write(lenBuf[:])
	_, _ = io.WriteString(w, s)
}

func defaultProfileKeySeed() ([]string, error) {
	mid := resolveMachineID()
	uid, uname := resolveUserIdentity()
	if mid == "" && uid == "" && uname == "" {
		return nil, errors.New("unable to determine machine or user identity")
	}
	return []string{runtime.GOOS, mid, uid, uname}, nil
}

func resolveMachineID() string {
	cachedMachineIDOnce.Do(func() {
		cachedMachineID = readMachineID()
	})
	return cachedMachineID
}

func readMachineID() string {
	switch runtime.GOOS {
	case "darwin":
		if id := readDarwinPlatformUUID(); id != "" {
			return id
		}
	case "linux":
		for _, p := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
			if data, err := os.ReadFile(p); err == nil {
				if id := strings.TrimSpace(string(data)); id != "" {
					return id
				}
			}
		}
	case "windows":
		if id := readWindowsMachineGUID(); id != "" {
			return id
		}
	}
	if host, err := os.Hostname(); err == nil {
		return strings.TrimSpace(host)
	}
	return ""
}

func readDarwinPlatformUUID() string {
	out, err := exec.Command("ioreg", "-rd1", "-c", "IOPlatformExpertDevice").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.Contains(line, "IOPlatformUUID") {
			continue
		}
		parts := strings.Split(line, `"`)
		if len(parts) >= 4 {
			if id := strings.TrimSpace(parts[3]); id != "" {
				return id
			}
		}
	}
	return ""
}

func readWindowsMachineGUID() string {
	out, err := exec.Command("reg", "query", `HKLM\SOFTWARE\Microsoft\Cryptography`, "/v", "MachineGuid").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && strings.EqualFold(fields[0], "MachineGuid") {
			return fields[len(fields)-1]
		}
	}
	return ""
}

func resolveUserIdentity() (uid, username string) {
	if u, err := user.Current(); err == nil {
		return u.Uid, u.Username
	}
	if home, err := os.UserHomeDir(); err == nil {
		return "", home
	}
	return "", ""
}

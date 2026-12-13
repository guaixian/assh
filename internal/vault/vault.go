// Package vault keeps credentials on this machine, encrypted at rest, and
// never returns them through an API that a browser can read.
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type Vault struct {
	mu   sync.RWMutex
	aead cipher.AEAD
	mac  []byte
}

// Open loads the 32-byte local key, creating it with 0600 on first run.
func Open(keyPath string) (*Vault, error) {
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return nil, err
	}
	key, err := os.ReadFile(keyPath)
	if errors.Is(err, os.ErrNotExist) {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		if err := os.WriteFile(keyPath, key, 0o600); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, errors.New("vault: key file must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	m := hmac.New(sha256.New, key)
	_, _ = m.Write([]byte("assh/placeholder/v1"))
	return &Vault{aead: aead, mac: m.Sum(nil)}, nil
}

func (v *Vault) Encrypt(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	nonce := make([]byte, v.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	out := v.aead.Seal(nonce, nonce, []byte(plain), nil)
	return base64.RawStdEncoding.EncodeToString(out), nil
}

func (v *Vault) Decrypt(enc string) (string, error) {
	if enc == "" {
		return "", nil
	}
	raw, err := base64.RawStdEncoding.DecodeString(enc)
	if err != nil {
		return "", err
	}
	if len(raw) < v.aead.NonceSize() {
		return "", errors.New("vault: short ciphertext")
	}
	nonce, body := raw[:v.aead.NonceSize()], raw[v.aead.NonceSize():]
	plain, err := v.aead.Open(nil, nonce, body, nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// Tag is a stable, keyed surrogate for a value. The same secret always gets
// the same tag, so a conversation stays cacheable and readable turn after turn.
func (v *Vault) Tag(kind, value string) string {
	m := hmac.New(sha256.New, v.mac)
	_, _ = m.Write([]byte(strings.ToUpper(kind) + "\x00" + value))
	sum := m.Sum(nil)
	enc := base32NoPad(sum[:7])
	return strings.ToUpper(kind) + "_" + enc
}

func base32NoPad(b []byte) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	var out strings.Builder
	bits, buf := 0, 0
	for _, x := range b {
		buf = (buf << 8) | int(x)
		bits += 8
		for bits >= 5 {
			bits -= 5
			out.WriteByte(alphabet[(buf>>bits)&31])
		}
	}
	if bits > 0 {
		out.WriteByte(alphabet[(buf<<(5-bits))&31])
	}
	return out.String()
}

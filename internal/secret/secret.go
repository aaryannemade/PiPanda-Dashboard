// Package secret encrypts credentials before they are stored in the database.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

const prefix = "enc1:"

// Box seals values with AES-256-GCM. The label binds a sealed value to the
// column it was written for, so values cannot be swapped between columns.
type Box struct{ aead cipher.AEAD }

func New(key []byte) (*Box, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("secret key is %d bytes, want 32", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead}, nil
}

// Load reads the key file, creating it on first use.
func Load(path string) (*Box, error) {
	key, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		key = make([]byte, 32)
		_, _ = rand.Read(key)
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, err
		}
		_, err = file.Write(key)
		if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
			return nil, err
		}
		return New(key)
	}
	if err != nil {
		return nil, err
	}
	return New(key)
}

func Sealed(value string) bool { return strings.HasPrefix(value, prefix) }

// Seal encrypts value. Empty and already sealed values are returned unchanged.
func (b *Box) Seal(label, value string) string {
	if value == "" || Sealed(value) {
		return value
	}
	nonce := make([]byte, b.aead.NonceSize())
	_, _ = rand.Read(nonce)
	return prefix + base64.RawStdEncoding.EncodeToString(b.aead.Seal(nonce, nonce, []byte(value), []byte(label)))
}

func (b *Box) Open(label, value string) (string, error) {
	if value == "" {
		return "", nil
	}
	encoded, ok := strings.CutPrefix(value, prefix)
	if !ok {
		return "", errors.New("value is not encrypted")
	}
	raw, err := base64.RawStdEncoding.DecodeString(encoded)
	if err != nil || len(raw) < b.aead.NonceSize() {
		return "", errors.New("encrypted value is damaged")
	}
	n := b.aead.NonceSize()
	plain, err := b.aead.Open(nil, raw[:n], raw[n:], []byte(label))
	if err != nil {
		return "", errors.New("value cannot be decrypted with this secret key")
	}
	return string(plain), nil
}

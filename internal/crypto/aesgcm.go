package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const keySize = 32

// Cipher provides AES-256-GCM authenticated encryption for stored secrets.
type Cipher struct {
	aead cipher.AEAD
}

// NewCipher constructs an AES-256-GCM cipher from a 32-byte key.
func NewCipher(key []byte) (*Cipher, error) {
	if len(key) != keySize {
		return nil, fmt.Errorf("invalid master key length: got %d, want %d", len(key), keySize)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create aes cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create gcm aead: %w", err)
	}
	return &Cipher{aead: aead}, nil
}

// LoadOrCreateKey loads a 32-byte master key from masterKeyHex or keyFile,
// creating a 0600 hex-encoded key file if neither exists yet.
func LoadOrCreateKey(masterKeyHex, keyFile string) ([]byte, error) {
	if strings.TrimSpace(masterKeyHex) != "" {
		key, err := hex.DecodeString(strings.TrimSpace(masterKeyHex))
		if err != nil {
			return nil, fmt.Errorf("decode TESTBENCH_MASTER_KEY: %w", err)
		}
		if len(key) != keySize {
			return nil, fmt.Errorf("TESTBENCH_MASTER_KEY must decode to %d bytes, got %d", keySize, len(key))
		}
		return key, nil
	}

	if strings.TrimSpace(keyFile) == "" {
		return nil, errors.New("key-file path cannot be empty when TESTBENCH_MASTER_KEY is unset")
	}

	readKeyFile := func() ([]byte, error) {
		raw, err := os.ReadFile(keyFile)
		if err != nil {
			return nil, err
		}
		if len(raw) == keySize {
			return raw, nil
		}
		trimmed := strings.TrimSpace(string(raw))
		decoded, decErr := hex.DecodeString(trimmed)
		if decErr != nil || len(decoded) != keySize {
			return nil, fmt.Errorf("invalid key material in %s", keyFile)
		}
		return decoded, nil
	}

	if key, err := readKeyFile(); err == nil {
		return key, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read key file %s: %w", keyFile, err)
	}

	if dir := filepath.Dir(keyFile); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create key dir: %w", err)
		}
	}

	key := make([]byte, keySize)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, fmt.Errorf("generate random key: %w", err)
	}

	encoded := hex.EncodeToString(key) + "\n"
	f, err := os.OpenFile(keyFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			// Another concurrent caller won O_CREATE|O_EXCL; wait briefly if it is still flushing bytes.
			var readErr error
			for attempt := 0; attempt < 10; attempt++ {
				var existing []byte
				existing, readErr = readKeyFile()
				if readErr == nil {
					return existing, nil
				}
				time.Sleep(2 * time.Millisecond)
			}
			return nil, fmt.Errorf("read key file %s: %w", keyFile, readErr)
		}
		return nil, fmt.Errorf("create key file %s: %w", keyFile, err)
	}
	if _, err := f.WriteString(encoded); err != nil {
		_ = f.Close()
		_ = os.Remove(keyFile)
		return nil, fmt.Errorf("write key file %s: %w", keyFile, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(keyFile)
		return nil, fmt.Errorf("close key file %s: %w", keyFile, err)
	}
	return key, nil
}

// Encrypt encrypts plaintext with a fresh random 12-byte nonce prepended to the ciphertext.
func (c *Cipher) Encrypt(plaintext []byte) ([]byte, error) {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("generate nonce: %w", err)
	}
	return c.aead.Seal(nonce, nonce, plaintext, nil), nil
}

// Decrypt decrypts a blob produced by Encrypt.
func (c *Cipher) Decrypt(blob []byte) ([]byte, error) {
	nonceSize := c.aead.NonceSize()
	if len(blob) < nonceSize {
		return nil, errors.New("ciphertext too short")
	}
	nonce, ciphertext := blob[:nonceSize], blob[nonceSize:]
	plain, err := c.aead.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, fmt.Errorf("decrypt ciphertext: %w", err)
	}
	return plain, nil
}

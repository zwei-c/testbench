package crypto

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func TestLoadOrCreateKey(t *testing.T) {
	t.Run("from hex env", func(t *testing.T) {
		want := bytes.Repeat([]byte{0xab}, keySize)
		hexKey := "  " + hex.EncodeToString(want) + "\n"
		got, err := LoadOrCreateKey(hexKey, "")
		if err != nil {
			t.Fatalf("LoadOrCreateKey hex env: %v", err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("got %x, want %x", got, want)
		}
	})

	t.Run("invalid hex env rejected", func(t *testing.T) {
		if _, err := LoadOrCreateKey("not-hex", ""); err == nil {
			t.Fatal("expected error for invalid hex")
		}
		shortHex := hex.EncodeToString([]byte{1, 2, 3, 4})
		if _, err := LoadOrCreateKey(shortHex, ""); err == nil {
			t.Fatal("expected error for wrong key length")
		}
	})

	t.Run("empty keyFile rejected when env unset", func(t *testing.T) {
		if _, err := LoadOrCreateKey("", "   "); err == nil {
			t.Fatal("expected error for empty keyFile")
		}
	})

	t.Run("reads raw 32-byte key file", func(t *testing.T) {
		keyFile := filepath.Join(t.TempDir(), "raw.key")
		want := bytes.Repeat([]byte{0x42}, keySize)
		if err := os.WriteFile(keyFile, want, 0o600); err != nil {
			t.Fatalf("write raw key: %v", err)
		}
		got, err := LoadOrCreateKey("", keyFile)
		if err != nil {
			t.Fatalf("LoadOrCreateKey raw file: %v", err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("got %x, want %x", got, want)
		}
	})

	t.Run("reads hex key file", func(t *testing.T) {
		keyFile := filepath.Join(t.TempDir(), "hex.key")
		want := bytes.Repeat([]byte{0xcd}, keySize)
		if err := os.WriteFile(keyFile, []byte(" "+hex.EncodeToString(want)+"\n"), 0o600); err != nil {
			t.Fatalf("write hex key: %v", err)
		}
		got, err := LoadOrCreateKey("", keyFile)
		if err != nil {
			t.Fatalf("LoadOrCreateKey hex file: %v", err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("got %x, want %x", got, want)
		}
	})

	t.Run("rejects invalid key file content", func(t *testing.T) {
		keyFile := filepath.Join(t.TempDir(), "bad.key")
		if err := os.WriteFile(keyFile, []byte("corrupt"), 0o600); err != nil {
			t.Fatalf("write bad key: %v", err)
		}
		if _, err := LoadOrCreateKey("", keyFile); err == nil {
			t.Fatal("expected error for corrupt key file")
		}
	})

	t.Run("atomic create creates file and reloads same key", func(t *testing.T) {
		keyFile := filepath.Join(t.TempDir(), "nested", "master.key")
		k1, err := LoadOrCreateKey("", keyFile)
		if err != nil {
			t.Fatalf("first LoadOrCreateKey: %v", err)
		}
		if len(k1) != keySize {
			t.Fatalf("got len %d, want %d", len(k1), keySize)
		}
		if runtime.GOOS != "windows" {
			info, err := os.Stat(keyFile)
			if err != nil {
				t.Fatalf("stat key file: %v", err)
			}
			if perm := info.Mode().Perm(); perm != 0o600 {
				t.Fatalf("got file perm %o, want 0600", perm)
			}
		}
		k2, err := LoadOrCreateKey("", keyFile)
		if err != nil {
			t.Fatalf("second LoadOrCreateKey: %v", err)
		}
		if !bytes.Equal(k1, k2) {
			t.Fatalf("reloaded key mismatch: %x vs %x", k1, k2)
		}
	})

	t.Run("concurrent creation safety", func(t *testing.T) {
		keyFile := filepath.Join(t.TempDir(), "race", "master.key")
		const workers = 16
		keys := make([][]byte, workers)
		errs := make([]error, workers)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				keys[idx], errs[idx] = LoadOrCreateKey("", keyFile)
			}(i)
		}
		close(start)
		wg.Wait()

		for i, err := range errs {
			if err != nil {
				t.Fatalf("worker %d failed: %v", i, err)
			}
			if len(keys[i]) != keySize {
				t.Fatalf("worker %d returned key len %d", i, len(keys[i]))
			}
			if !bytes.Equal(keys[i], keys[0]) {
				t.Fatalf("worker %d got different key than worker 0", i)
			}
		}
		diskKey, err := LoadOrCreateKey("", keyFile)
		if err != nil {
			t.Fatalf("reload after concurrent create: %v", err)
		}
		if !bytes.Equal(diskKey, keys[0]) {
			t.Fatal("disk key does not match returned concurrent key")
		}
	})
}

func TestCipherEncryptDecrypt(t *testing.T) {
	if _, err := NewCipher([]byte("short")); err == nil {
		t.Fatal("expected error for short key")
	}
	if _, err := NewCipher(make([]byte, keySize+1)); err == nil {
		t.Fatal("expected error for long key")
	}

	key := bytes.Repeat([]byte{0x5a}, keySize)
	c, err := NewCipher(key)
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}

	for _, plain := range [][]byte{
		{},
		[]byte("super-secret-password"),
		bytes.Repeat([]byte{0xff, 0x00, 0x7f}, 128),
	} {
		blob1, err := c.Encrypt(plain)
		if err != nil {
			t.Fatalf("Encrypt: %v", err)
		}
		blob2, err := c.Encrypt(plain)
		if err != nil {
			t.Fatalf("Encrypt 2: %v", err)
		}
		if bytes.Equal(blob1, blob2) {
			t.Fatal("expected distinct nonces for repeated encryptions")
		}
		got, err := c.Decrypt(blob1)
		if err != nil {
			t.Fatalf("Decrypt: %v", err)
		}
		if !bytes.Equal(got, plain) {
			t.Fatalf("round-trip mismatch: got %x, want %x", got, plain)
		}
	}

	t.Run("rejects short and tampered blobs", func(t *testing.T) {
		if _, err := c.Decrypt(nil); err == nil {
			t.Fatal("expected error for nil blob")
		}
		if _, err := c.Decrypt(make([]byte, 11)); err == nil {
			t.Fatal("expected error for <12 byte blob")
		}
		if _, err := c.Decrypt(make([]byte, 12)); err == nil {
			t.Fatal("expected error for nonce-only blob")
		}

		blob, err := c.Encrypt([]byte("integrity-check"))
		if err != nil {
			t.Fatalf("Encrypt: %v", err)
		}
		tampered := append([]byte(nil), blob...)
		tampered[len(tampered)-1] ^= 0x01
		if _, err := c.Decrypt(tampered); err == nil {
			t.Fatal("expected error for tampered ciphertext")
		}

		otherCipher, err := NewCipher(bytes.Repeat([]byte{0x11}, keySize))
		if err != nil {
			t.Fatalf("NewCipher other: %v", err)
		}
		if _, err := otherCipher.Decrypt(blob); err == nil {
			t.Fatal("expected error decrypting with wrong key")
		}
	})
}

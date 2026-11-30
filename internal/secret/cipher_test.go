package secret_test

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/xinnj/k8s-access/internal/secret"
)

func TestCipherRoundTrip(t *testing.T) {
	c, err := secret.NewCipher(bytes.Repeat([]byte{0x42}, 32))
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}

	for _, plaintext := range [][]byte{
		nil,
		[]byte("hello"),
		[]byte(strings.Repeat("0123456789", 100)),
	} {
		encrypted, err := c.Encrypt(plaintext)
		if err != nil {
			t.Fatalf("Encrypt(%d bytes): %v", len(plaintext), err)
		}
		decrypted, err := c.Decrypt(encrypted)
		if err != nil {
			t.Fatalf("Decrypt(%d bytes): %v", len(plaintext), err)
		}
		if !bytes.Equal(decrypted, plaintext) {
			t.Fatalf("round trip mismatch: got %q want %q", decrypted, plaintext)
		}
	}
}

func TestCipherUsesFreshNonce(t *testing.T) {
	c, err := secret.NewCipher(bytes.Repeat([]byte{0x42}, 32))
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}

	first, err := c.Encrypt([]byte("same plaintext"))
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	second, err := c.Encrypt([]byte("same plaintext"))
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if first == second {
		t.Fatal("two encryptions of the same plaintext produced identical output")
	}
}

func TestCipherRejectsWrongKey(t *testing.T) {
	first, err := secret.NewCipher(bytes.Repeat([]byte{0x42}, 32))
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	second, err := secret.NewCipher(bytes.Repeat([]byte{0x43}, 32))
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}

	encrypted, err := first.Encrypt([]byte("secret"))
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if _, err := second.Decrypt(encrypted); err == nil {
		t.Fatal("Decrypt with the wrong key succeeded")
	}
}

func TestCipherRejectsTamperedCiphertext(t *testing.T) {
	c, err := secret.NewCipher(bytes.Repeat([]byte{0x42}, 32))
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}

	encrypted, err := c.Encrypt([]byte("secret"))
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}

	const prefix = "v1:"
	if !strings.HasPrefix(encrypted, prefix) {
		t.Fatalf("encrypted value does not start with %q: %q", prefix, encrypted)
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(encrypted, prefix))
	if err != nil {
		t.Fatalf("decode ciphertext: %v", err)
	}
	raw[len(raw)-1] ^= 0x01
	tampered := prefix + base64.RawStdEncoding.EncodeToString(raw)

	if _, err := c.Decrypt(tampered); err == nil {
		t.Fatal("Decrypt accepted tampered ciphertext")
	}
}

func TestNewCipherRejectsBadKeyLength(t *testing.T) {
	for _, size := range []int{0, 16, 31, 33} {
		if _, err := secret.NewCipher(bytes.Repeat([]byte{0x42}, size)); err == nil {
			t.Errorf("NewCipher accepted a %d-byte key", size)
		}
	}
}

func TestDecryptRejectsMalformedValues(t *testing.T) {
	c, err := secret.NewCipher(bytes.Repeat([]byte{0x42}, 32))
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}

	for _, value := range []string{"", "v1:", "v2:abc", "v1:not-base64!"} {
		if _, err := c.Decrypt(value); err == nil {
			t.Errorf("Decrypt accepted malformed value %q", value)
		}
	}
}

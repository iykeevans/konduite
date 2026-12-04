package integrations_test

import (
	"bytes"
	"testing"

	"github.com/iykeevans/konduite/backend/internal/integrations"
)

func testCipher(t *testing.T, fill byte) *integrations.Cipher {
	t.Helper()
	c, err := integrations.NewCipher(bytes.Repeat([]byte{fill}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCipherRoundTripsAndHidesThePlaintext(t *testing.T) {
	c := testCipher(t, 1)
	sealed, err := c.Seal([]byte("xoxb-secret-token"), []byte("ctx"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("xoxb")) {
		t.Fatal("ciphertext contains the plaintext")
	}
	got, err := c.Open(sealed, []byte("ctx"))
	if err != nil || string(got) != "xoxb-secret-token" {
		t.Fatalf("Open = %q, %v", got, err)
	}
}

func TestCipherUsesAFreshNonceEachTime(t *testing.T) {
	c := testCipher(t, 1)
	a, _ := c.Seal([]byte("same"), nil)
	b, _ := c.Seal([]byte("same"), nil)
	if bytes.Equal(a, b) {
		t.Error("two seals of the same plaintext are identical")
	}
}

func TestCipherRejectsTamperingWrongContextAndWrongKey(t *testing.T) {
	c := testCipher(t, 1)
	sealed, _ := c.Seal([]byte("token"), []byte("ctx"))
	flipped := bytes.Clone(sealed)
	flipped[len(flipped)-1] ^= 1
	tests := map[string]struct {
		c      *integrations.Cipher
		sealed []byte
		aad    []byte
	}{
		"tampered":      {c, flipped, []byte("ctx")},
		"wrong context": {c, sealed, []byte("other")},
		"wrong key":     {testCipher(t, 2), sealed, []byte("ctx")},
		"too short":     {c, []byte{1, 2}, []byte("ctx")},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := tt.c.Open(tt.sealed, tt.aad); err == nil {
				t.Error("Open succeeded, want an error")
			}
		})
	}
}

func TestNewCipherRequiresA32ByteKey(t *testing.T) {
	if _, err := integrations.NewCipher(make([]byte, 16)); err == nil {
		t.Error("16-byte key accepted")
	}
}

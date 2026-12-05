package integrations

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"testing"
	"time"
)

func sign(secret, ts string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte("v0:" + ts + ":"))
	m.Write(body)
	return "v0=" + hex.EncodeToString(m.Sum(nil))
}

func TestVerifySignature(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	at := func(d time.Duration) string { return strconv.FormatInt(now.Add(d).Unix(), 10) }
	body := []byte(`{"type":"event_callback"}`)
	secret := "s3cret"
	valid := at(0)
	good := sign(secret, valid, body)
	tests := []struct {
		name         string
		secret       string
		ts, sig      string
		body         []byte
		wantVerified bool
	}{
		{"valid", secret, valid, good, body, true},
		{"valid at the edge of the window", secret, at(-5 * time.Minute), sign(secret, at(-5*time.Minute), body), body, true},
		{"tampered body", secret, valid, good, []byte(`{"type":"x"}`), false},
		{"wrong secret", "other", valid, good, body, false},
		{"bad prefix", secret, valid, "v1=" + good[3:], body, false},
		{"no prefix", secret, valid, good[3:], body, false},
		{"short signature", secret, valid, good[:len(good)-2], body, false},
		{"non-hex signature", secret, valid, "v0=" + "zz" + good[5:], body, false},
		{"missing timestamp", secret, "", good, body, false},
		{"missing signature", secret, valid, "", body, false},
		{"non-integer timestamp", secret, "12.5", sign(secret, "12.5", body), body, false},
		{"signed but 6 minutes old", secret, at(-6 * time.Minute), sign(secret, at(-6*time.Minute), body), body, false},
		{"signed but 6 minutes in the future", secret, at(6 * time.Minute), sign(secret, at(6*time.Minute), body), body, false},
		{"empty secret never verifies", "", valid, sign("", valid, body), body, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := VerifySignature([]byte(tt.secret), tt.ts, tt.sig, tt.body, now)
			if (err == nil) != tt.wantVerified {
				t.Errorf("err = %v, want verified %v", err, tt.wantVerified)
			}
		})
	}
}

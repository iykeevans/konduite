package integrations

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
)

const signatureWindow = 5 * time.Minute

var errBadSignature = errors.New("slack signature not verified")

// VerifySignature checks Slack's request signature over the raw body: an
// HMAC-SHA256 of "v0:<timestamp>:<body>" compared in constant time, with the
// timestamp within five minutes of now. Every failure is the same error, so a
// caller can't tell a forger which check failed. An empty secret never
// verifies.
func VerifySignature(secret []byte, timestamp, signature string, body []byte, now time.Time) error {
	if len(secret) == 0 {
		return errBadSignature
	}
	sec, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return errBadSignature
	}
	if d := now.Sub(time.Unix(sec, 0)); d > signatureWindow || d < -signatureWindow {
		return errBadSignature
	}
	hexSig, ok := strings.CutPrefix(signature, "v0=")
	if !ok {
		return errBadSignature
	}
	got, err := hex.DecodeString(hexSig)
	if err != nil {
		return errBadSignature
	}
	m := hmac.New(sha256.New, secret)
	m.Write([]byte("v0:" + timestamp + ":"))
	m.Write(body)
	if !hmac.Equal(got, m.Sum(nil)) {
		return errBadSignature
	}
	return nil
}

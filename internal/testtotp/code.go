// Package testtotp acts as an authenticator app in integration tests.
package testtotp

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"testing"
	"time"
)

func Code(t testing.TB, secret string, at time.Time) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil || len(key) == 0 {
		t.Fatal("invalid authenticator setup key")
	}
	mac := hmac.New(sha1.New, key)
	mac.Write(binary.BigEndian.AppendUint64(nil, uint64(at.Unix()/30)))
	msg := mac.Sum(nil)
	pos := msg[19] % 16
	value := binary.BigEndian.Uint32(msg[pos:]) % (1 << 31)
	return fmt.Sprintf("%06d", value%1_000_000)
}

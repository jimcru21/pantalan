package service

import (
	"crypto/hmac"
	"crypto/sha1" // RFC 6238's interoperable default for authenticator apps.
	"crypto/subtle"
	"encoding/binary"
	"fmt"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

func (s *AdminService) openSeed(sealed []byte) ([]byte, error) {
	if len(sealed) == 0 || s.seeds == nil {
		return nil, ErrMFAUnavailable
	}
	seed, err := s.seeds.Open(sealed)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMFAUnavailable, err)
	}
	return seed, nil
}

// verifyTOTP accepts the current 30-second step and one either side. The
// write transaction compares and advances the stored step, so even concurrent
// requests cannot reuse an accepted code or move the replay boundary back.
func (s *AdminService) verifyTOTP(sealed []byte, last int64, code, field string, now time.Time) (int64, error) {
	invalid := func() (int64, error) {
		return 0, domain.InvalidField(field, "authenticator code is incorrect, expired or already used")
	}
	if len(code) != 6 {
		return invalid()
	}
	var submitted int32
	for _, c := range []byte(code) {
		if c < '0' || c > '9' {
			return invalid()
		}
		submitted = submitted*10 + int32(c-'0')
	}
	seed, err := s.openSeed(sealed)
	if err != nil {
		return 0, err
	}
	current := now.Unix() / 30
	var message [8]byte
	mac := hmac.New(sha1.New, seed)
	for step := current - 1; step <= current+1; step++ {
		binary.BigEndian.PutUint64(message[:], uint64(step))
		mac.Reset()
		mac.Write(message[:])
		sum := mac.Sum(nil)
		offset := sum[len(sum)-1] & 15
		n := (binary.BigEndian.Uint32(sum[offset:]) & 0x7fffffff) % 1_000_000
		if subtle.ConstantTimeEq(int32(n), submitted) == 1 {
			if step <= last {
				return invalid()
			}
			return step, nil
		}
	}
	return invalid()
}

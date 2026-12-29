package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// ChangePassword requires a live session, the current password and an unused
// current TOTP. It keeps this session and ends all others.
func (s *AdminService) ChangePassword(ctx context.Context, token, current, next, code string) error {
	if _, _, err := s.liveSession(ctx, token); err != nil {
		return err
	}
	if err := domain.CheckNewPassword(next); err != nil {
		return err
	}
	proof, release, err := s.checkPassword(ctx, nil, current)
	if err != nil {
		return wrongCurrentPassword(err)
	}
	hash, err := s.hasher.Hash(next)
	release()
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	return s.withCurrentTOTP(ctx, token, code, proof, func(admin *domain.Admin, auth *domain.AdminAuth, sess domain.Session, now time.Time) (domain.AdminSessionChange, error) {
		admin.PasswordHash, admin.PasswordChangedAt = hash, now
		auth.Epoch++
		auth.Pending = nil
		n := domain.AdminPasswordChanged.Notification(domain.NewID(), now)
		return domain.AdminSessionChange{Keep: &sess.TokenHash, Notification: &n}, nil
	})
}

// ReplaceAuthenticator starts a setup bound to this session. The old seed and
// codes remain valid until the replacement is verified and confirmed.
func (s *AdminService) ReplaceAuthenticator(ctx context.Context, token, current, code string) (AuthenticatorSetup, error) {
	proof, err := s.accountProof(ctx, token, current)
	if err != nil {
		return AuthenticatorSetup{}, err
	}
	var result AuthenticatorSetup
	err = s.withCurrentTOTP(ctx, token, code, proof, func(admin *domain.Admin, auth *domain.AdminAuth, sess domain.Session, now time.Time) (domain.AdminSessionChange, error) {
		var err error
		result, err = s.beginSetup(admin.Username, auth, sess.TokenHash, now)
		return domain.AdminSessionChange{}, err
	})
	return result, err
}

// RegenerateRecoveryCodes immediately revokes the previous set and returns
// the new plaintext codes once. Existing sessions and the seed remain valid.
func (s *AdminService) RegenerateRecoveryCodes(ctx context.Context, token, current, code string) (RecoveryCodeSet, error) {
	proof, err := s.accountProof(ctx, token, current)
	if err != nil {
		return RecoveryCodeSet{}, err
	}
	var result RecoveryCodeSet
	err = s.withCurrentTOTP(ctx, token, code, proof, func(_ *domain.Admin, auth *domain.AdminAuth, _ domain.Session, now time.Time) (domain.AdminSessionChange, error) {
		result.Codes, auth.RecoveryHashes = newRecoveryCodes()
		auth.Epoch++
		auth.Pending = nil // a recovery authorization based on the old set must not survive
		n := domain.AdminRecoveryCodesRenewed.Notification(domain.NewID(), now)
		return domain.AdminSessionChange{Notification: &n}, nil
	})
	return result, err
}

func (s *AdminService) accountProof(ctx context.Context, token, current string) (passwordProof, error) {
	if _, _, err := s.liveSession(ctx, token); err != nil {
		return passwordProof{}, err
	}
	proof, release, err := s.checkPassword(ctx, nil, current)
	if err != nil {
		return passwordProof{}, wrongCurrentPassword(err)
	}
	release()
	return proof, nil
}

func (s *AdminService) withCurrentTOTP(ctx context.Context, token, code string, proof passwordProof, update authUpdate) error {
	return s.updateAuth(ctx, sessionHash(token), func(admin *domain.Admin, auth *domain.AdminAuth, sess domain.Session, now time.Time) (domain.AdminSessionChange, error) {
		if sess.TokenHash == "" || sess.ExpiredAt(now) {
			return domain.AdminSessionChange{}, ErrNoSession
		}
		if proof.epoch != auth.Epoch {
			return domain.AdminSessionChange{}, ErrStaleChallenge
		}
		step, err := s.verifyTOTP(auth.Seed, auth.LastStep, code, "currentCode", now)
		if err != nil {
			return domain.AdminSessionChange{}, err
		}
		auth.LastStep = step
		clearFailures(admin, auth)
		return update(admin, auth, sess, now)
	})
}

func wrongCurrentPassword(err error) error {
	if errors.Is(err, ErrBadCredentials) {
		return domain.InvalidField("currentPassword", "current password is incorrect")
	}
	return err
}

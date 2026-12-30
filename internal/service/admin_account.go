package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// ChangePassword requires the current password and, if enabled, a fresh TOTP.
// It keeps the current session and ends all others.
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
	return s.withAccountProof(ctx, token, code, proof, false, func(admin *domain.Admin, auth *domain.AdminAuth, sess domain.Session, now time.Time) (domain.AdminSessionChange, error) {
		admin.PasswordHash, admin.PasswordChangedAt = hash, now
		auth.Epoch++
		auth.Pending = nil
		n := domain.AdminPasswordChanged.Notification(domain.NewID(), now)
		return domain.AdminSessionChange{Keep: &sess.TokenHash, Notification: &n}, nil
	})
}

// SetupAuthenticator starts enrollment or replacement bound to this session.
// A working authenticator remains active until the new setup is confirmed.
func (s *AdminService) SetupAuthenticator(ctx context.Context, token, current, code string) (AuthenticatorSetup, error) {
	proof, err := s.accountProof(ctx, token, current)
	if err != nil {
		return AuthenticatorSetup{}, err
	}
	var result AuthenticatorSetup
	err = s.withAccountProof(ctx, token, code, proof, false, func(admin *domain.Admin, auth *domain.AdminAuth, sess domain.Session, now time.Time) (domain.AdminSessionChange, error) {
		var err error
		result, err = s.beginSetup(admin.Username, auth, sess.TokenHash, now)
		return domain.AdminSessionChange{}, err
	})
	return result, err
}

// DisableAuthenticator revokes the factor, its recovery codes, and all other sessions.
func (s *AdminService) DisableAuthenticator(ctx context.Context, token, current, code string) error {
	proof, err := s.accountProof(ctx, token, current)
	if err != nil {
		return err
	}
	return s.withAccountProof(ctx, token, code, proof, true, func(_ *domain.Admin, auth *domain.AdminAuth, sess domain.Session, now time.Time) (domain.AdminSessionChange, error) {
		*auth = domain.AdminAuth{Epoch: auth.Epoch + 1}
		n := domain.AdminAuthenticatorDisabled.Notification(domain.NewID(), now)
		return domain.AdminSessionChange{Keep: &sess.TokenHash, Notification: &n}, nil
	})
}

// RegenerateRecoveryCodes immediately revokes the previous set and returns
// the new plaintext codes once. Existing sessions and the seed remain valid.
func (s *AdminService) RegenerateRecoveryCodes(ctx context.Context, token, current, code string) (RecoveryCodeSet, error) {
	proof, err := s.accountProof(ctx, token, current)
	if err != nil {
		return RecoveryCodeSet{}, err
	}
	var result RecoveryCodeSet
	err = s.withAccountProof(ctx, token, code, proof, true, func(_ *domain.Admin, auth *domain.AdminAuth, _ domain.Session, now time.Time) (domain.AdminSessionChange, error) {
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

func (s *AdminService) withAccountProof(ctx context.Context, token, code string, proof passwordProof, requireEnabled bool, update authUpdate) error {
	return s.updateAuth(ctx, sessionHash(token), func(admin *domain.Admin, auth *domain.AdminAuth, sess domain.Session, now time.Time) (domain.AdminSessionChange, error) {
		if sess.TokenHash == "" || sess.ExpiredAt(now) {
			return domain.AdminSessionChange{}, ErrNoSession
		}
		if proof.epoch != auth.Epoch {
			return domain.AdminSessionChange{}, ErrStaleChallenge
		}
		if len(auth.Seed) != 0 {
			step, err := s.verifyTOTP(auth.Seed, auth.LastStep, code, "currentCode", now)
			if err != nil {
				return domain.AdminSessionChange{}, err
			}
			auth.LastStep = step
		} else if requireEnabled {
			return domain.AdminSessionChange{}, fmt.Errorf("%w: two-factor sign-in is off", domain.ErrConflict)
		}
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

package service

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base32"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

var (
	ErrStaleChallenge = errors.New("sign-in or setup expired or was superseded; start again")
	ErrMFAUnavailable = errors.New("authenticator key unavailable")
)

const (
	challengeLife  = 5 * time.Minute
	enrollmentLife = 15 * time.Minute
	stageVerify    = "verify-setup"
	stageConfirm   = "confirm-safekeeping"
)

// SignInChallenge carries either a pending challenge or a completed session.
type SignInChallenge struct {
	Challenge string
	Next      string // totp or enrollment
	Session   string
}

// AuthenticatorSetup is returned once after authorizing a new secret.
type AuthenticatorSetup struct {
	Challenge string
	Secret    string
	URI       string
}

// RecoveryCodeSet contains plaintext codes, returned only on creation.
type RecoveryCodeSet struct {
	Challenge string // required to confirm setup; empty on regeneration
	Codes     []string
}

// SignIn creates a session after password verification unless enrollment or a second factor is required.
func (s *AdminService) SignIn(ctx context.Context, username, password string) (SignInChallenge, error) {
	proof, release, err := s.checkPassword(ctx, &username, password)
	if err != nil {
		return SignInChallenge{}, err
	}
	defer release()
	var rehash string
	if s.hasher.NeedsRehash(proof.hash) {
		rehash, err = s.hasher.Hash(password)
		if err != nil {
			return SignInChallenge{}, fmt.Errorf("rehash password: %w", err)
		}
	}
	var result SignInChallenge
	err = s.updateAuth(ctx, "", func(admin *domain.Admin, auth *domain.AdminAuth, _ domain.Session, now time.Time) (domain.AdminSessionChange, error) {
		if auth.Epoch != proof.epoch {
			return domain.AdminSessionChange{}, ErrBadCredentials
		}
		if admin.PasswordHash != proof.hash {
			rehash = "" // another full sign-in already rehashed this password
		}
		switch {
		case len(auth.Seed) != 0:
			result.Next = AdminAuthTOTP
		case auth.EnrollmentRequired || !auth.EnrollmentExpires.IsZero():
			result.Next = AdminAuthEnrollment
		default:
			clearFailures(admin, auth)
			result.Session = rand.Text()
			return startAdminSession(admin, rehash, result.Session, now), nil
		}
		result.Challenge = newChallenge(auth, now, domain.AdminChallenge{Stage: result.Next, Attempt: proof.attempt, Rehash: rehash})
		return domain.AdminSessionChange{}, nil
	})
	return result, err
}

// IssueEnrollmentCode authorizes setup only while no authenticator is active.
// A reissue supersedes both the previous code and any unfinished enrollment.
func (s *AdminService) IssueEnrollmentCode(ctx context.Context) (string, error) {
	code := rand.Text()
	err := s.updateAuth(ctx, "", func(_ *domain.Admin, auth *domain.AdminAuth, _ domain.Session, now time.Time) (domain.AdminSessionChange, error) {
		if len(auth.Seed) != 0 {
			return domain.AdminSessionChange{}, fmt.Errorf("%w: an authenticator is already active", domain.ErrConflict)
		}
		auth.Epoch++
		auth.Pending = nil
		auth.EnrollmentRequired = true
		auth.EnrollmentHash, auth.EnrollmentExpires = tokenHash(code), now.Add(enrollmentLife)
		keep := ""
		return domain.AdminSessionChange{Keep: &keep}, nil
	})
	if err != nil {
		return "", err
	}
	return code, nil
}

// ResetMFA revokes the authenticator, recovery codes, challenges and sessions,
// leaves the password unchanged, and returns a fresh Enrollment code.
func (s *AdminService) ResetMFA(ctx context.Context) (string, error) {
	code := rand.Text()
	if err := s.discardMFA(ctx, code); err != nil {
		return "", err
	}
	return code, nil
}

// DiscardMFA is for restore adapters, before serving a restored database.
// It revokes restored authenticators without turning off their requirement.
// No Admin is a no-op.
func (s *AdminService) DiscardMFA(ctx context.Context) error {
	err := s.discardMFA(ctx, "")
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	return err
}

func (s *AdminService) discardMFA(ctx context.Context, code string) error {
	return s.updateAuth(ctx, "", func(admin *domain.Admin, auth *domain.AdminAuth, _ domain.Session, now time.Time) (domain.AdminSessionChange, error) {
		required := code != "" || len(auth.Seed) != 0 || auth.EnrollmentRequired || !auth.EnrollmentExpires.IsZero()
		*auth = domain.AdminAuth{Epoch: auth.Epoch + 1, EnrollmentRequired: required}
		clearFailures(admin, auth)
		keep := ""
		change := domain.AdminSessionChange{Keep: &keep}
		if code != "" {
			auth.EnrollmentHash, auth.EnrollmentExpires = tokenHash(code), now.Add(enrollmentLife)
			n := domain.AdminAuthenticatorReset.Notification(domain.NewID(), now)
			change.Notification = &n
		}
		return change, nil
	})
}

// AuthorizeSetup consumes an Enrollment or Sign-in recovery code. A recovery
// code grants replacement only; the working authenticator and its sessions
// remain in place until the replacement has been verified and confirmed.
func (s *AdminService) AuthorizeSetup(ctx context.Context, challenge, method, code string) (AuthenticatorSetup, error) {
	var result AuthenticatorSetup
	err := s.useChallenge(ctx, "", challenge, func(admin *domain.Admin, auth *domain.AdminAuth, p domain.AdminChallenge, now time.Time) (domain.AdminSessionChange, error) {
		if !((method == AdminAuthEnrollment && p.Stage == AdminAuthEnrollment) || (method == AdminAuthRecovery && p.Stage == AdminAuthTOTP)) {
			return domain.AdminSessionChange{}, ErrStaleChallenge
		}
		if err := s.admitFactor(*admin, auth, p, now); err != nil {
			return domain.AdminSessionChange{}, err
		}
		hash := tokenHash(strings.ToUpper(strings.TrimSpace(code)))
		if method == AdminAuthEnrollment {
			if !now.Before(auth.EnrollmentExpires) || subtle.ConstantTimeCompare([]byte(hash), []byte(auth.EnrollmentHash)) != 1 {
				return domain.AdminSessionChange{}, domain.InvalidField("code", "Enrollment code is incorrect or expired")
			}
			// Keep the expiry as an issuance marker so a reissue supersedes unfinished setup.
			auth.EnrollmentHash = ""
		} else {
			i := slices.IndexFunc(auth.RecoveryHashes, func(h string) bool { return subtle.ConstantTimeCompare([]byte(h), []byte(hash)) == 1 })
			if i < 0 {
				return domain.AdminSessionChange{}, domain.InvalidField("code", "Sign-in recovery code is incorrect or already used")
			}
			auth.RecoveryHashes = slices.Delete(auth.RecoveryHashes, i, i+1)
		}
		var err error
		result, err = s.beginSetup(admin.Username, auth, "", now)
		if err != nil {
			return domain.AdminSessionChange{}, err
		}
		clearFailures(admin, auth)
		delete(auth.Pending, tokenHash(challenge))
		if method == AdminAuthRecovery {
			n := domain.AdminRecoveryCodeConsumed.Notification(domain.NewID(), now)
			return domain.AdminSessionChange{Notification: &n}, nil
		}
		return domain.AdminSessionChange{}, nil
	})
	return result, err
}

// VerifyAuthenticator issues a session for ordinary sign-in, or a one-time
// recovery code set for a verified setup. Setup never issues a session.
func (s *AdminService) VerifyAuthenticator(ctx context.Context, token, challenge, code string) (string, RecoveryCodeSet, error) {
	var session string
	var result RecoveryCodeSet
	err := s.useChallenge(ctx, token, challenge, func(admin *domain.Admin, auth *domain.AdminAuth, p domain.AdminChallenge, now time.Time) (domain.AdminSessionChange, error) {
		if p.Stage != AdminAuthTOTP && p.Stage != stageVerify {
			return domain.AdminSessionChange{}, ErrStaleChallenge
		}
		if err := s.admitFactor(*admin, auth, p, now); err != nil {
			return domain.AdminSessionChange{}, err
		}
		seed, last := auth.Seed, auth.LastStep
		if p.Stage == stageVerify {
			seed, last = p.Seed, 0
		}
		step, err := s.verifyTOTP(seed, last, code, "code", now)
		if err != nil {
			return domain.AdminSessionChange{}, err
		}
		clearFailures(admin, auth)
		delete(auth.Pending, tokenHash(challenge))
		if p.Stage == stageVerify {
			p.Stage, p.Step = stageConfirm, step
			result.Codes, p.RecoveryHashes = newRecoveryCodes()
			result.Challenge = newChallenge(auth, now, p)
			return domain.AdminSessionChange{}, nil
		}
		auth.LastStep = step
		session = rand.Text()
		return startAdminSession(admin, p.Rehash, session, now), nil
	})
	return session, result, err
}

func startAdminSession(admin *domain.Admin, rehash, token string, now time.Time) domain.AdminSessionChange {
	if rehash != "" {
		admin.PasswordHash = rehash
	}
	return domain.AdminSessionChange{Start: &domain.Session{TokenHash: tokenHash(token), CreatedAt: now, LastSeenAt: now}}
}

// ConfirmAuthenticator activates the new factor only after safekeeping is
// confirmed. It retains only the session that authorized an Account change,
// if any. Enrollment and recovery require a separate full sign-in afterward.
func (s *AdminService) ConfirmAuthenticator(ctx context.Context, token, challenge string, saved bool) error {
	if !saved {
		return domain.InvalidField("saved", "confirm that you saved the Sign-in recovery codes")
	}
	return s.useChallenge(ctx, token, challenge, func(_ *domain.Admin, auth *domain.AdminAuth, p domain.AdminChallenge, now time.Time) (domain.AdminSessionChange, error) {
		if p.Stage != stageConfirm {
			return domain.AdminSessionChange{}, ErrStaleChallenge
		}
		// Check the encrypted seed again: key loss during setup must not activate it.
		if _, err := s.openSeed(p.Seed); err != nil {
			return domain.AdminSessionChange{}, err
		}
		event := domain.AdminAuthenticatorEnrolled
		if len(auth.Seed) != 0 {
			event = domain.AdminAuthenticatorReplaced
		}
		auth.Seed, auth.LastStep, auth.RecoveryHashes = p.Seed, p.Step, p.RecoveryHashes
		auth.EnrollmentHash, auth.EnrollmentExpires = "", time.Time{}
		auth.EnrollmentRequired = false
		auth.Epoch++
		auth.Pending = nil
		n := event.Notification(domain.NewID(), now)
		return domain.AdminSessionChange{Keep: &p.SessionHash, Notification: &n}, nil
	})
}

func (s *AdminService) beginSetup(username string, auth *domain.AdminAuth, sessionHash string, now time.Time) (AuthenticatorSetup, error) {
	if s.seeds == nil {
		return AuthenticatorSetup{}, ErrMFAUnavailable
	}
	if len(auth.Seed) != 0 && sessionHash == "" {
		if _, err := s.openSeed(auth.Seed); err != nil {
			return AuthenticatorSetup{}, err
		}
	}
	var seed [20]byte
	rand.Read(seed[:])
	sealed, err := s.seeds.Seal(seed[:], len(auth.Seed) == 0)
	if err != nil {
		return AuthenticatorSetup{}, fmt.Errorf("%w: %w", ErrMFAUnavailable, err)
	}
	for key, p := range auth.Pending {
		if p.Stage == stageVerify || p.Stage == stageConfirm {
			delete(auth.Pending, key)
		}
	}
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(seed[:])
	params := url.Values{"secret": {secret}, "issuer": {"Pantalan"}}
	uri := "otpauth://totp/Pantalan:" + url.PathEscape(username) + "?" + params.Encode()
	return AuthenticatorSetup{Challenge: newChallenge(auth, now, domain.AdminChallenge{Stage: stageVerify, Seed: sealed, SessionHash: sessionHash}), Secret: secret, URI: uri}, nil
}

func newRecoveryCodes() (codes, hashes []string) {
	codes, hashes = make([]string, 10), make([]string, 10)
	for i := range codes {
		codes[i] = rand.Text()
		hashes[i] = tokenHash(codes[i])
	}
	return codes, hashes
}

func newChallenge(auth *domain.AdminAuth, now time.Time, p domain.AdminChallenge) string {
	for key, prev := range auth.Pending {
		if !now.Before(prev.Expires) {
			delete(auth.Pending, key)
		}
	}
	if auth.Pending == nil {
		auth.Pending = make(map[string]domain.AdminChallenge)
	}
	token := rand.Text()
	p.Expires = now.Add(challengeLife)
	auth.Pending[tokenHash(token)] = p
	return token
}

type authUpdate func(*domain.Admin, *domain.AdminAuth, domain.Session, time.Time) (domain.AdminSessionChange, error)

func (s *AdminService) updateAuth(ctx context.Context, sessionHash string, fn authUpdate) error {
	return s.creds.UpdateAdminAuth(ctx, sessionHash, func(admin *domain.Admin, auth *domain.AdminAuth, sess domain.Session) (domain.AdminSessionChange, error) {
		return fn(admin, auth, sess, s.now().UTC())
	})
}

func (s *AdminService) useChallenge(ctx context.Context, token, challenge string, fn func(*domain.Admin, *domain.AdminAuth, domain.AdminChallenge, time.Time) (domain.AdminSessionChange, error)) error {
	var refused *domain.FieldError
	err := s.updateAuth(ctx, sessionHash(token), func(admin *domain.Admin, auth *domain.AdminAuth, sess domain.Session, now time.Time) (domain.AdminSessionChange, error) {
		p, ok := auth.Pending[tokenHash(challenge)]
		if !ok || !now.Before(p.Expires) {
			return domain.AdminSessionChange{}, ErrStaleChallenge
		}
		if p.SessionHash != "" && (p.SessionHash != sess.TokenHash || sess.ExpiredAt(now)) {
			return domain.AdminSessionChange{}, ErrNoSession
		}
		change, err := fn(admin, auth, p, now)
		if errors.As(err, &refused) {
			// Commit the failed attempt. Each password reservation covers at most
			// one second-factor check, even when two submissions race.
			countFailure(admin, auth, now, p.Attempt == 0 || p.Attempt != auth.Attempt)
			return domain.AdminSessionChange{}, nil
		}
		return change, err
	})
	if err == nil && refused != nil {
		return refused
	}
	return err
}

func (s *AdminService) admitFactor(admin domain.Admin, auth *domain.AdminAuth, p domain.AdminChallenge, now time.Time) error {
	if p.Attempt != 0 && p.Attempt == auth.Attempt {
		return nil // this challenge may use the attempt just reserved for its password
	}
	return s.admit(admin, now)
}

func sessionHash(token string) string {
	if token == "" {
		return ""
	}
	return tokenHash(token)
}

package domain

import "time"

// AdminAuth is persisted under the same write lock as the Admin and sessions.
// Tokens and codes are hashes; only the Node can decrypt the seeds.
type AdminAuth struct {
	Epoch              uint64                    `json:"epoch,omitempty"`
	Attempt            uint64                    `json:"attempt,omitempty"`
	Seed               []byte                    `json:"seed,omitempty"`
	LastStep           int64                     `json:"last_step,omitempty"`
	EnrollmentRequired bool                      `json:"enrollment_required,omitempty"`
	EnrollmentHash     string                    `json:"enrollment_hash,omitempty"`
	EnrollmentExpires  time.Time                 `json:"enrollment_expires,omitzero"`
	RecoveryHashes     []string                  `json:"recovery_hashes,omitempty"`
	Pending            map[string]AdminChallenge `json:"pending,omitempty"`
}

// AdminChallenge is a proof limited to the indicated stage, and optionally
// bound to the Dashboard session that started a working authenticator change.
type AdminChallenge struct {
	Stage          string    `json:"stage"`
	Expires        time.Time `json:"expires"`
	Attempt        uint64    `json:"attempt,omitempty"`
	Rehash         string    `json:"rehash,omitempty"`
	SessionHash    string    `json:"session_hash,omitempty"`
	Seed           []byte    `json:"seed,omitempty"`
	Step           int64     `json:"step,omitempty"`
	RecoveryHashes []string  `json:"recovery_hashes,omitempty"`
}

// AdminSessionChange holds session changes and a Notification to commit atomically with the auth transition.
// A non-nil Keep deletes all sessions except the given hash (empty means all).
type AdminSessionChange struct {
	Keep         *string
	Start        *Session
	Notification *Notification
}

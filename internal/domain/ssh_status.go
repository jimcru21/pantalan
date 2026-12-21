package domain

import "time"

// SSHStatus is a live read, not a stored configuration or a login test.
type SSHStatus struct {
	State           SSHState   `json:"state"`
	Ports           *[]int     `json:"ports,omitempty"` // nil when listeners couldn't be verified
	Password        SSHPolicy  `json:"password,omitempty"`
	Root            SSHPolicy  `json:"root,omitempty"`
	RootManaged     *bool      `json:"root_managed,omitempty"` // nil when changes can't be verified
	PasswordManaged *bool      `json:"password_managed,omitempty"`
	Change          *SSHChange `json:"change,omitempty"`
}

type SSHChange struct {
	ID       string         `json:"id"`
	State    SSHChangeState `json:"state"`
	Deadline *time.Time     `json:"deadline,omitempty"`
	Reason   string         `json:"reason,omitempty"`
}

type SSHChangeAction string

const (
	SSHApply   SSHChangeAction = "apply"
	SSHConfirm SSHChangeAction = "confirm"
	SSHRevert  SSHChangeAction = "revert"
)

type SSHRestriction string

const (
	SSHDisable           SSHRestriction = "disable"
	SSHRemoveRestriction SSHRestriction = "remove_restriction"
)

type SSHChangeState string

const (
	SSHChangePending        SSHChangeState = "pending"
	SSHChangeConfirmed      SSHChangeState = "confirmed"
	SSHChangeReverted       SSHChangeState = "reverted"
	SSHChangeRollbackFailed SSHChangeState = "rollback_failed"
)

type SSHState string

const (
	SSHAvailable   SSHState = "available"
	SSHUnavailable SSHState = "unavailable"
)

type SSHPolicy string

const (
	SSHAllowed     SSHPolicy = "allowed"
	SSHDisabled    SSHPolicy = "disabled"
	SSHKeyOnly     SSHPolicy = "key_only"
	SSHConditional SSHPolicy = "conditional"
	SSHUnverified  SSHPolicy = "unverified"
)

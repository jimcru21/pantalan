package httpapi

import (
	"net/http"

	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/sessioncookie"
)

// SetupAuthorizationRequest uses method "enrollment" or "recovery" and
// the matching CLI Enrollment code or Sign-in recovery code.
type SetupAuthorizationRequest struct {
	Challenge string `json:"challenge"`
	Method    string `json:"method"`
	Code      string `json:"code"`
}

// AuthenticatorSetupResponse gives browser-local QR input and a manual key.
type AuthenticatorSetupResponse struct {
	Challenge  string `json:"challenge"`
	Secret     string `json:"secret"`
	OTPAuthURI string `json:"otpauth_uri"`
}

// AuthenticatorVerificationRequest proves a six-digit TOTP for sign-in or setup.
type AuthenticatorVerificationRequest struct {
	Challenge string `json:"challenge"`
	Code      string `json:"code"`
}

// RecoveryCodesResponse is shown once. A challenge is returned for setup
// and must be confirmed; regeneration replaces the old codes immediately.
type RecoveryCodesResponse struct {
	Challenge string   `json:"challenge,omitempty"`
	Codes     []string `json:"codes"`
}

// RecoveryCodesConfirmationRequest confirms safekeeping and activates setup.
type RecoveryCodesConfirmationRequest struct {
	Challenge string `json:"challenge"`
	Saved     bool   `json:"saved"`
}

// AuthenticatorProofRequest requires fresh proof for an Account change.
type AuthenticatorProofRequest struct {
	CurrentPassword string `json:"currentPassword"`
	CurrentCode     string `json:"currentCode"`
}

func dashboardOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			unauthorized(w)
			return
		}
		next(w, r)
	}
}

func (h *handler) authorizeSetup(w http.ResponseWriter, r *http.Request) {
	var req SetupAuthorizationRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	setup, err := h.deps.Sessions.AuthorizeSetup(r.Context(), req.Challenge, req.Method, req.Code)
	h.writeSetup(w, setup, err)
}

func (h *handler) verifyAuthenticator(w http.ResponseWriter, r *http.Request) {
	var req AuthenticatorVerificationRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	token, codes, err := h.deps.Sessions.VerifyAuthenticator(r.Context(), sessioncookie.Token(r), req.Challenge, req.Code)
	switch {
	case err != nil:
		h.writeError(w, err)
	case token != "":
		h.setNewSession(w, r, token)
	default:
		h.writeJSON(w, http.StatusOK, RecoveryCodesResponse{Challenge: codes.Challenge, Codes: codes.Codes})
	}
}

func (h *handler) confirmAuthenticator(w http.ResponseWriter, r *http.Request) {
	var req RecoveryCodesConfirmationRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	if err := h.deps.Sessions.ConfirmAuthenticator(r.Context(), sessioncookie.Token(r), req.Challenge, req.Saved); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) setupAuthenticator(w http.ResponseWriter, r *http.Request) {
	var proof AuthenticatorProofRequest
	if err := decodeJSON(w, r, &proof); err != nil {
		h.writeError(w, err)
		return
	}
	setup, err := h.deps.Sessions.SetupAuthenticator(r.Context(), sessioncookie.Token(r), proof.CurrentPassword, proof.CurrentCode)
	h.writeSetup(w, setup, err)
}

func (h *handler) disableAuthenticator(w http.ResponseWriter, r *http.Request) {
	var proof AuthenticatorProofRequest
	if err := decodeJSON(w, r, &proof); err != nil {
		h.writeError(w, err)
		return
	}
	if err := h.deps.Sessions.DisableAuthenticator(r.Context(), sessioncookie.Token(r), proof.CurrentPassword, proof.CurrentCode); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) writeSetup(w http.ResponseWriter, setup service.AuthenticatorSetup, err error) {
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, AuthenticatorSetupResponse{Challenge: setup.Challenge, Secret: setup.Secret, OTPAuthURI: setup.URI})
}

func (h *handler) regenerateRecoveryCodes(w http.ResponseWriter, r *http.Request) {
	var proof AuthenticatorProofRequest
	if err := decodeJSON(w, r, &proof); err != nil {
		h.writeError(w, err)
		return
	}
	codes, err := h.deps.Sessions.RegenerateRecoveryCodes(r.Context(), sessioncookie.Token(r), proof.CurrentPassword, proof.CurrentCode)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, RecoveryCodesResponse{Codes: codes.Codes})
}

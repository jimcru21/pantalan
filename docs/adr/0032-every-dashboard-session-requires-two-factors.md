# Every Dashboard session requires two factors

The Dashboard Domain and the Node address reach the same installation, and Pantalan cannot reliably tell which is public. For v1.0, require a password and an authenticator app code (TOTP) for every new Dashboard session, including after an Upgrade, without trusted-device exceptions or an external identity provider. A single-use Sign-in recovery code or privileged access to the Node allows recovery without making password-only sign-in available.

Database admin tools require the same session. The Admin Token remains an independent automation credential, never a way to create a Dashboard session or manage two-factor sign-in; GitHub webhooks retain their own signature checks.

## Enrollment and recovery

A leaked password must not let the first visitor register an authenticator. First enrollment, including the Upgrade that introduces two-factor sign-in, requires the password and a short-lived, single-use Enrollment code from the privileged CLI before showing the setup secret. That Upgrade invalidates password-only sessions without waiting for an interactive prompt. Later routine Upgrades do not force re-enrollment.

Enrollment issues ten single-use Sign-in recovery codes, shown once for copying or download and stored only as hashes. The Admin confirms safekeeping. A password and an unused code authorize only authenticator replacement; completing replacement ends existing sessions and replaces the entire code set. Regenerating codes also invalidates the previous set.

`admin reset-mfa` ends all sessions, revokes the authenticator and recovery codes, and issues an Enrollment code without changing the password. `admin reset-password` preserves two-factor sign-in. Losing both requires both commands.

Restoring an Installation Backup or Local recovery point discards the restored authenticator, recovery codes and sessions and requires fresh CLI-authorized enrollment, even in Recovery Mode. This exception to identity preservation (ADR 0025) prevents a restore from reviving a revoked authenticator or spent recovery code.

## Verification and account changes

Enrollment codes expire after 15 minutes and issuing one revokes its predecessor. Pending sign-in challenges expire after five minutes and are single-use. Expiry requires starting over. Show a locally generated QR code and manual setup key only during enrollment; require a valid six-digit code before activation.

Share the sign-in backoff across factors. A correct password alone must not clear failures, or someone who knows it could guess authenticator codes indefinitely. Accept each valid authenticator code only once within its validity window, even across concurrent requests.

Changing the password, replacing a working authenticator or regenerating recovery codes requires fresh proof of the password and current authenticator, not just a live session. Keep the working authenticator until its replacement is verified, then end other sessions and replace all recovery codes. Regeneration immediately revokes the old set. There is no disable option.

Encrypt authenticator secrets with a dedicated key in a restricted file separate from SQLite. Keep that key out of recovery copies that do not need it, since restoration requires fresh enrollment. Never log setup secrets, Enrollment codes, Sign-in recovery codes or submitted verification codes.

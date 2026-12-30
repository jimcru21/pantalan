# Two-factor sign-in is an Admin opt-in

Both Dashboard addresses use the same sign-in policy. The Admin signs in with a password by default and can enable two-factor sign-in in Account settings. When enabled, every new session needs a password and authenticator code (TOTP), without trusted-device exceptions. Upgrades keep a working authenticator.

Database admin tools require the same session. The Admin Token remains an independent automation credential, never a way to create a Dashboard session or manage two-factor sign-in; GitHub webhooks retain their own signature checks.

## Enrollment and recovery

Dashboard enrollment requires a live session and fresh proof of the password. It takes effect only after verification and recovery-code safekeeping, and revokes the other sessions. The privileged CLI can also initiate enrollment directly; issuing an Enrollment code revokes existing sessions and requires completion before a new sign-in.

Enrollment issues ten single-use Sign-in recovery codes, shown once for copying or download and stored only as hashes. The Admin confirms safekeeping. A password and an unused code authorize only authenticator replacement; completing replacement ends existing sessions and replaces the entire code set. Regenerating codes also invalidates the previous set.

`admin reset-mfa` ends all sessions, revokes the authenticator and recovery codes, and issues an Enrollment code without changing the password. `admin reset-password` preserves two-factor sign-in. Losing both requires both commands.

Restoring an Installation Backup or Local recovery point discards the restored authenticator, recovery codes and sessions. If two-factor sign-in was active or CLI enrollment was required in the restored state, require fresh CLI-authorized enrollment even in Recovery Mode. This prevents a restore from reviving a revoked authenticator or spent recovery code.

## Verification and account changes

Enrollment codes expire after 15 minutes and issuing one revokes its predecessor. Pending sign-in challenges expire after five minutes and are single-use. Expiry requires starting over. Show a locally generated QR code and manual setup key only during enrollment; require a valid six-digit code before activation.

Share the sign-in backoff across factors. Clear failures only after all required proofs succeed. Accept each valid authenticator code only once within its validity window, even across concurrent requests.

Changing the password requires fresh proof of the password, and of the authenticator when two-factor sign-in is on. Replacing or turning off an active authenticator and regenerating recovery codes requires both proofs. Keep the working authenticator until its replacement is verified. Replacement and disabling revoke the other sessions and old recovery codes; regeneration immediately revokes the old set.

Encrypt authenticator secrets with a dedicated key in a restricted file separate from SQLite. Keep that key out of recovery copies that do not need it, since restoration requires fresh enrollment. Never log setup secrets, Enrollment codes, Sign-in recovery codes or submitted verification codes.

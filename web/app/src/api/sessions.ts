import { useQuery, useQueryClient } from "@tanstack/react-query";
import type {
  AuthenticatorProofRequest,
  AuthenticatorSetupResponse,
  AuthenticatorVerificationRequest,
  CurrentSession,
  LoginInfo,
  PasswordChangeRequest,
  RecoveryCodesConfirmationRequest,
  RecoveryCodesResponse,
  SetupAuthorizationRequest,
  SignInRequest,
  SignInResponse,
} from "@/api/generated/httpapi";
import { ApiError, request, requestPublic } from "@/api/client";

const sessions = "/api/v1/sessions";
const currentSession = `${sessions}/current`;
const currentSessionKey = ["session", "current"] as const;

export function fetchLoginInfo(): Promise<LoginInfo> {
  return requestPublic<LoginInfo>("/api/v1/login-info");
}

export function signIn(json: SignInRequest, signal: AbortSignal) {
  return requestPublic<SignInResponse | undefined>(sessions, { method: "POST", json, signal });
}

export function authorizeSetup(json: SetupAuthorizationRequest, signal: AbortSignal) {
  return requestPublic<AuthenticatorSetupResponse>(`${sessions}/authorize`, {
    method: "POST",
    json,
    signal,
  });
}

export function verifyAuthenticator(
  json: AuthenticatorVerificationRequest,
  signal: AbortSignal,
  account = false,
) {
  const send = account ? request : requestPublic;
  return send<RecoveryCodesResponse | undefined>(`${sessions}/verify`, {
    method: "POST",
    json,
    signal,
  });
}

export function confirmAuthenticator(
  json: RecoveryCodesConfirmationRequest,
  signal: AbortSignal,
  account = false,
) {
  const send = account ? request : requestPublic;
  return send<void>(`${sessions}/confirm`, { method: "POST", json, signal });
}

export function changePassword(json: PasswordChangeRequest, signal: AbortSignal) {
  return request<void>(`${currentSession}/password`, { method: "PUT", json, signal });
}

export function setupAuthenticator(json: AuthenticatorProofRequest, signal: AbortSignal) {
  return request<AuthenticatorSetupResponse>(`${currentSession}/authenticator`, {
    method: "POST",
    json,
    signal,
  });
}

export function disableAuthenticator(json: AuthenticatorProofRequest, signal: AbortSignal) {
  return request<void>(`${currentSession}/authenticator`, { method: "DELETE", json, signal });
}

export function regenerateRecoveryCodes(json: AuthenticatorProofRequest, signal: AbortSignal) {
  return request<RecoveryCodesResponse>(`${currentSession}/recovery-codes`, {
    method: "POST",
    json,
    signal,
  });
}

/** Ends this browser's session on the server and clears its cookie. */
export function signOut(): Promise<void> {
  return requestPublic<void>(currentSession, { method: "DELETE" });
}

/**
 * How often an open Dashboard page checks that its session is still live.
 * Often enough that the Dashboard's Live indicator has an answer to go by on a
 * page that reads nothing else.
 */
export const sessionCheckMs = 10_000;

/**
 * Checks the session every 10 s while the tab is shown, and again as soon
 * as it's shown after being hidden, so a page that never polls (the env
 * editor, a finished Deployment) still goes to sign in within a minute of
 * its session ending: signed out elsewhere, expired, or ended by `admin
 * reset-password`. A 401 goes through `request`'s redirect to /login. The
 * check (GET /api/v1/sessions/current) never extends the session, so an
 * idle tab still signs out after an hour. The shell runs it for every
 * page behind sign-in.
 */
export function useSessionCheck() {
  useQuery({
    queryKey: ["session"],
    queryFn: () => checkSession().then(() => null),
    // The page gate checked the session to serve this page: no check on
    // mount, the first one is 10 s in.
    initialData: null,
    refetchOnMount: false,
    refetchInterval: sessionCheckMs,
    refetchOnWindowFocus: "always",
    retry: false,
  });
}

/** Account details, including whether two-factor sign-in is on. */
export function useCurrentSession() {
  return useQuery({
    queryKey: currentSessionKey,
    queryFn: () => request<CurrentSession>(currentSession),
  });
}

export function useSetAuthenticatorEnabled() {
  const client = useQueryClient();
  return (enabled: boolean) => {
    client.setQueryData<CurrentSession>(
      currentSessionKey,
      (session) => session && { ...session, authenticator_enabled: enabled },
    );
  };
}

/** Checks the session; a 401 goes through `request`'s redirect to /login. */
export function checkSession(): Promise<void> {
  return request<void>(currentSession);
}

/**
 * Whether this browser's session is live, for a caller that says what it
 * means itself: no redirect to /login on a 401. "unreachable" when the
 * server didn't answer, or answered something else. Like the shell's
 * check, it doesn't extend the session.
 */
export async function sessionState(): Promise<"live" | "signed-out" | "unreachable"> {
  try {
    await requestPublic<void>(currentSession);
    return "live";
  } catch (err) {
    return err instanceof ApiError && err.status === 401 ? "signed-out" : "unreachable";
  }
}

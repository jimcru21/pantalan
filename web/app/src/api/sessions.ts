// The sign-in API (`GET /api/v1/login-info`, `POST /api/v1/sessions`,
// `GET` and `DELETE /api/v1/sessions/current`) and the Password change
// (`PUT /api/v1/sessions/current/password`). Every sign-in rule is the
// server's.
import { useMutation, useQuery } from "@tanstack/react-query";
import type {
  CurrentSession,
  LoginInfo,
  PasswordChangeRequest,
  SignInRequest,
} from "@/api/generated/httpapi";
import { ApiError, request, requestPublic } from "@/api/client";

const currentSession = "/api/v1/sessions/current";

export function fetchLoginInfo(): Promise<LoginInfo> {
  return requestPublic<LoginInfo>("/api/v1/login-info");
}

/**
 * Starts a session; the server sets its cookie. Rejects with an ApiError:
 * 401 wrong username or password, 429 throttled (retryAfter), 403 no
 * Admin, 503 too many sign-ins at once.
 */
export function signIn(credentials: SignInRequest): Promise<void> {
  return requestPublic<void>("/api/v1/sessions", { method: "POST", json: credentials });
}

/**
 * A Password change by this browser's session, which stays signed in while
 * every other session is signed out. A wrong current password or a refused
 * new one fails with an ApiError on field "currentPassword" or
 * "newPassword" (a 400, never the 401 that means the session ended).
 */
export function useChangePassword() {
  return useMutation({
    mutationFn: (json: PasswordChangeRequest) =>
      request<void>(`${currentSession}/password`, { method: "PUT", json }),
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

/** Whose session this is: the Admin's username, for the Password panel. */
export function useCurrentSession() {
  return useQuery({
    queryKey: ["session", "current"],
    queryFn: () => request<CurrentSession>(currentSession),
  });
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

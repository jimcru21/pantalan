import { useState, type FormEvent, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Lock } from "lucide-react";
import { useLocation, useNavigate, useNavigation } from "react-router";
import { ApiError } from "@/api/client";
import { fetchLoginInfo, signIn } from "@/api/sessions";
import { buttonClass, focusRing, FormAlert, inputClass } from "@/components/form";
import { Spinner } from "@/components/spinner";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { returnPath } from "@/lib/return-to";
import { formatWait, useCountdown } from "@/use-countdown";
import { useTheme } from "@/use-theme";
import favicon from "@/favicon.svg";

/**
 * The sign-in screen: which Node this is, the username and password form
 * (or, with no Admin yet, the command that creates one), and the
 * certificate fingerprint hint.
 */
export function SignInPage() {
  // Without login-info the form still shows, only without the Node's name:
  // don't hold it back for retries.
  const info = useQuery({ queryKey: ["login-info"], queryFn: fetchLoginInfo, retry: false });
  // The Admin can also be deleted between loading the screen and signing in.
  const [adminGone, setAdminGone] = useState(false);
  const noAdmin = info.data?.admin_exists === false || adminGone;

  return (
    <main className="grid min-h-dvh place-items-center px-4 py-6">
      <div className="grid w-full max-w-sm gap-3">
        <div className="flex items-center justify-between gap-3 rounded-lg border bg-card py-1 ps-4 pe-1">
          <div className="flex items-center gap-2.5 font-extrabold">
            <img src={favicon} alt="" className="size-8 flex-none" />
            Pantalan
          </div>
          <ThemeToggle />
        </div>
        <div className="grid gap-5 rounded-lg border bg-card p-6 max-sm:p-4">
          <div className="grid gap-1">
            <h1 className="text-xl font-semibold">Sign in to the Dashboard</h1>
            {info.data && (
              <p className="text-meta wrap-anywhere text-muted-foreground">
                <span className="font-mono">{info.data.hostname}</span> ·{" "}
                <span className="font-mono">{info.data.address}</span>
              </p>
            )}
          </div>
          {info.isPending ? null : noAdmin ? (
            <FormAlert>
              No Admin has been created on this Node yet. On the server, run{" "}
              <Code>sudo pantalan admin create --username NAME</Code>, then sign in with the
              password it prints.
            </FormAlert>
          ) : (
            <SignInForm onNoAdmin={() => setAdminGone(true)} />
          )}
          <div className="grid gap-2 border-t pt-4 text-xs text-muted-foreground">
            <p>
              <Lock aria-hidden className="inline size-3.25 align-[-2px]" /> Before signing in,
              check that your browser shows the certificate fingerprint that{" "}
              <Code>sudo pantalan tls fingerprint</Code> prints on the server.
            </p>
            <p>
              Forgot the password? Run <Code>sudo pantalan admin reset-password</Code> on the
              server.
            </p>
          </div>
        </div>
      </div>
    </main>
  );
}

function SignInForm({ onNoAdmin }: { onNoAdmin: () => void }) {
  const navigate = useNavigate();
  const location = useLocation();
  const opening = useNavigation().state === "loading";
  const queryClient = useQueryClient();
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [throttledFor, throttle] = useCountdown();

  const mutation = useMutation({
    mutationFn: signIn,
    onError: (err) => {
      setPassword("");
      if (isThrottled(err)) throttle(err.retryAfter ?? 60);
      if (err instanceof ApiError && err.status === 403) onNoAdmin();
    },
    onSuccess: () => {
      // Forget what the pages cached before the session ended.
      queryClient.removeQueries({ predicate: (q) => q.getObserversCount() === 0 });
      return navigate(returnPath(location.search), { replace: true });
    },
  });

  function submit(event: FormEvent) {
    event.preventDefault();
    if (!mutation.isPending && !opening && throttledFor === 0)
      mutation.mutate({ username, password });
  }

  return (
    <form className="grid gap-4" method="post" onSubmit={submit}>
      {throttledFor > 0 ? (
        <FormAlert>
          Too many attempts. Try again in {formatWait(throttledFor)}, or run{" "}
          <Code>sudo pantalan admin reset-password</Code> on the server.
        </FormAlert>
      ) : (
        mutation.error &&
        !isThrottled(mutation.error) && <FormAlert>{failureMessage(mutation.error)}</FormAlert>
      )}
      <Field label="Username" htmlFor="username">
        <input
          id="username"
          name="username"
          className={inputClass}
          autoComplete="username"
          autoCapitalize="none"
          spellCheck={false}
          required
          autoFocus
          disabled={opening}
          value={username}
          onChange={(e) => setUsername(e.target.value)}
        />
      </Field>
      <Field label="Password" htmlFor="password">
        <input
          id="password"
          name="password"
          type="password"
          className={inputClass}
          autoComplete="current-password"
          required
          disabled={opening}
          value={password}
          onChange={(e) => setPassword(e.target.value)}
        />
      </Field>
      <button
        type="submit"
        disabled={mutation.isPending || opening || throttledFor > 0}
        className={`${buttonClass.primary} min-h-11`}
      >
        {mutation.isPending && <Spinner />}
        Sign in
      </button>
      {opening && (
        <p role="status" className="text-meta text-muted-foreground">
          Opening the Dashboard…
        </p>
      )}
    </form>
  );
}

function ThemeToggle() {
  const { switchTheme, name, Icon } = useTheme();
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <button
            type="button"
            aria-label={name}
            onClick={switchTheme}
            className={`grid size-11 shrink-0 cursor-pointer place-items-center rounded-sm border text-muted-foreground hover:bg-secondary hover:text-foreground ${focusRing}`}
          />
        }
      >
        <Icon aria-hidden className="size-4.5" />
      </TooltipTrigger>
      <TooltipContent side="left">{name}</TooltipContent>
    </Tooltip>
  );
}

function isThrottled(err: Error): err is ApiError {
  return err instanceof ApiError && err.status === 429;
}

// What a refused sign-in says. Any wrong username or password gets the one
// message, so nobody can probe which usernames exist.
function failureMessage(err: Error): string {
  if (err instanceof ApiError && err.status === 401) return "Incorrect username or password.";
  if (err instanceof ApiError && err.status === 503) {
    return "The Node is busy checking other sign-ins. Try again in a few seconds.";
  }
  return "Sign-in failed. Try again.";
}

function Field({
  label,
  htmlFor,
  children,
}: {
  label: string;
  htmlFor: string;
  children: ReactNode;
}) {
  return (
    <div className="grid gap-1.5">
      <label htmlFor={htmlFor} className="text-meta font-medium">
        {label}
      </label>
      {children}
    </div>
  );
}

function Code({ children }: { children: ReactNode }) {
  return <code className="font-mono text-code wrap-anywhere">{children}</code>;
}

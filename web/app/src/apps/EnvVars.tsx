import { useState } from "react";
import { Eye, EyeOff } from "lucide-react";
import { useEnv } from "@/api/env";
import { Alert, Table, Td } from "@/components/panel";

// shortcut: Pantalan stores no secret flag, so a name or value that looks
// like a credential is masked; add a per-var flag if this guesses wrong.
const secretName = /KEY|SECRET|TOKEN|PASS|PWD|PRIVATE|CREDENTIAL|AUTH|SALT|DSN|COOKIE|SESSION/i;
const urlPassword = /:\/\/[^/@\s:]*:[^/@\s]+@/; // scheme://user:password@host

/** Whether an env var's value should stay hidden until asked for. */
export function isSecret(name: string, value: string) {
  return secretName.test(name) || urlPassword.test(value);
}

// FormatEnv's text: one NAME=value per line, values without line breaks.
function parse(text: string) {
  return new Map(
    text
      .split("\n")
      .filter(Boolean)
      .map((line) => {
        const i = line.indexOf("=");
        return [line.slice(0, i), line.slice(i + 1)] as const;
      }),
  );
}

/**
 * An App's env vars as a table of names and values. Names show at once
 * (the App carries them); values follow, secrets masked until revealed.
 */
export function EnvVars({ appId, names }: { appId: string; names: string[] }) {
  const env = useEnv(appId);
  const values = env.data && parse(env.data.env);
  return (
    <>
      {env.error && <Alert>{env.error.message}</Alert>}
      <Table
        bare
        label="Env vars"
        head={["Name", "Value"]}
        empty={names.length === 0 && "No env vars."}
      >
        {names.map((name) => (
          <tr key={name}>
            <Td mono>{name}</Td>
            <Td>
              <Value name={name} value={values?.get(name)} />
            </Td>
          </tr>
        ))}
      </Table>
    </>
  );
}

function Value({ name, value }: { name: string; value?: string }) {
  const [shown, setShown] = useState(false);
  if (value === undefined) return <span className="text-muted-foreground">…</span>;
  if (value === "") return <span className="text-muted-foreground">empty</span>;
  const text = (
    <span className="font-mono text-code whitespace-pre-wrap [overflow-wrap:anywhere]">
      {value}
    </span>
  );
  if (!isSecret(name, value)) return text;
  const Icon = shown ? EyeOff : Eye;
  return (
    <span className="flex items-start gap-2">
      {shown ? (
        text
      ) : (
        // Fixed length, so the mask says nothing about the value's.
        <span
          aria-label="Hidden"
          className="font-mono text-code tracking-widest text-muted-foreground"
        >
          ••••••••
        </span>
      )}
      <button
        type="button"
        onClick={() => setShown(!shown)}
        aria-label={`${shown ? "Hide" : "Show"} ${name}`}
        aria-pressed={shown}
        className="-my-0.5 rounded p-0.5 text-muted-foreground outline-none hover:text-foreground focus-visible:ring-3 focus-visible:ring-accent"
      >
        <Icon aria-hidden className="size-4" />
      </button>
    </span>
  );
}

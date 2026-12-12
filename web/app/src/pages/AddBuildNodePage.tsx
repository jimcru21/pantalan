import { useRef, useState, type FormEvent } from "react";
import { useNavigate, useParams, useSearchParams } from "react-router";
import type { AddBuildNode } from "@/api/generated/httpapi";
import { useAddBuildNode, useNewBuildNode, useNodeDetail, useSetUpNodeAgain } from "@/api/nodes";
import { nodePaths } from "@/api/paths";
import { useLogStream } from "@/api/streams";
import { CopyButton } from "@/components/copy-button";
import {
  buttonClass,
  errorsFor,
  Field,
  FormAlert,
  focusFieldOf,
  inputClass,
} from "@/components/form";
import { ErrorCard } from "@/components/panel";
import { Loading } from "@/components/spinner";
import { LogView } from "@/logs/LogView";
import { Page } from "@/shell/Page";

const fields = ["host", "ssh_port", "ssh_user", "agent_address", "private_key"] as const;
const crumbs = [{ to: "/nodes", label: "Nodes" }];

/**
 * Add Build Node: the key to sign in with (Pantalan's, whose public key to
 * put in the server's authorized_keys, or one the Admin pastes), and where
 * to reach the server. Adding it opens its
 * setup log.
 */
export function AddBuildNodePage() {
  const { data, error } = useNewBuildNode();
  const add = useAddBuildNode();
  return (
    <Page title="Add Build Node" crumbs={crumbs}>
      {!data && !error && <Loading />}
      {error && !data && <ErrorCard error={error} />}
      {data && (
        <BuildNodeForm
          publicKey={data.public_key}
          start={{ host: "", ssh_port: 22, ssh_user: "root", agent_address: data.agent_address }}
          add={add}
          submitLabel="Add Build Node"
        />
      )}
    </Page>
  );
}

/**
 * Set up again: the Add Build Node form, filled in with how the Node was
 * last set up. Setting it up opens its setup log.
 */
export function SetUpAgainPage() {
  const nodeId = useParams().nodeId ?? "";
  const node = useNodeDetail(nodeId);
  const keys = useNewBuildNode();
  const setUp = useSetUpNodeAgain(nodeId);
  const error = node.error ?? keys.error;
  const n = node.data;
  const here = [
    ...crumbs,
    { to: `/nodes/${encodeURIComponent(nodeId)}`, label: n?.hostname || n?.address || "Node" },
  ];
  return (
    <Page title="Set up again" crumbs={here}>
      {n && keys.data ? (
        <>
          <p className="m-0 max-w-160 text-muted-foreground">
            Pantalan signs in over SSH again and sets the Node up as when it was added, with a new
            secret. The Node keeps its Usage. If setup fails, the Node is left as it was.
          </p>
          <BuildNodeForm
            publicKey={keys.data.public_key}
            start={{
              host: n.address ?? "",
              ssh_port: n.ssh_port ?? 22,
              ssh_user: n.ssh_user ?? "root",
              agent_address: n.agent_address ?? keys.data.agent_address,
            }}
            add={setUp}
            submitLabel="Set up again"
            again
          />
        </>
      ) : error ? (
        <ErrorCard error={error} />
      ) : (
        <Loading />
      )}
    </Page>
  );
}

function BuildNodeForm({
  publicKey,
  start,
  add,
  submitLabel,
  again = false,
}: {
  publicKey: string;
  start: AddBuildNode;
  add: ReturnType<typeof useAddBuildNode>;
  submitLabel: string;
  again?: boolean;
}) {
  const navigate = useNavigate();
  const form = useRef<HTMLFormElement>(null);
  const [host, setHost] = useState(start.host);
  const [port, setPort] = useState(String(start.ssh_port));
  const [user, setUser] = useState(start.ssh_user);
  const [address, setAddress] = useState(start.agent_address);
  const [ownKey, setOwnKey] = useState(false);
  const [privateKey, setPrivateKey] = useState("");
  const { byField, other } = errorsFor(add.error, fields);

  const submit = (e: FormEvent) => {
    e.preventDefault();
    add.mutate(
      {
        host: host.trim(),
        ssh_port: Number(port),
        ssh_user: user.trim(),
        agent_address: address.trim(),
        ...(ownKey && { private_key: privateKey }),
      },
      {
        onSuccess: (node) =>
          navigate(`/nodes/${encodeURIComponent(node.id)}/setup${again ? "?again" : ""}`),
        onError: (err) => focusFieldOf(form.current, err),
      },
    );
  };

  return (
    <form ref={form} onSubmit={submit} className="grid max-w-160 gap-5">
      <fieldset className="m-0 grid gap-2 border-0 p-0">
        <legend className="mb-2 p-0 text-base font-semibold">Key to sign in with</legend>
        <p className="m-0 text-meta text-muted-foreground">
          Pantalan signs in to the server once, over SSH, to set it up, as a user who must be root
          or able to run sudo without a password.
        </p>
        <div className="flex flex-wrap gap-x-5 gap-y-1">
          <label className="flex items-center gap-2">
            <input type="radio" name="key" checked={!ownKey} onChange={() => setOwnKey(false)} />
            Pantalan's key
          </label>
          <label className="flex items-center gap-2">
            <input type="radio" name="key" checked={ownKey} onChange={() => setOwnKey(true)} />A
            private key of my own
          </label>
        </div>
      </fieldset>
      {ownKey ? (
        <Field
          label="Private key"
          error={byField.private_key}
          hint="A key the server already trusts, with no passphrase. It is used for this setup only and never kept."
        >
          {(c) => (
            <textarea
              {...c}
              name="private_key"
              required
              rows={6}
              spellCheck={false}
              autoComplete="off"
              value={privateKey}
              onChange={(e) => setPrivateKey(e.target.value)}
              className={`${inputClass} font-mono text-code`}
            />
          )}
        </Field>
      ) : (
        <section className="grid gap-2">
          <h2 className="text-base font-semibold">Pantalan's public key</h2>
          <p className="m-0 text-meta text-muted-foreground">
            Add it to <code className="font-mono text-code">~/.ssh/authorized_keys</code> of the
            user Pantalan signs in as. You can delete it once the Node is ready.
          </p>
          <div className="flex items-start gap-2 rounded-sm border bg-card px-3 py-2">
            <code className="min-w-0 flex-1 font-mono text-code break-all">{publicKey}</code>
            <CopyButton text={publicKey} />
          </div>
        </section>
      )}
      {other && <FormAlert>{other}</FormAlert>}
      <Field label="Host" error={byField.host} hint="The server's hostname or IP address.">
        {(c) => (
          <input
            {...c}
            name="host"
            required
            value={host}
            onChange={(e) => setHost(e.target.value)}
            className={inputClass}
          />
        )}
      </Field>
      <div className="grid gap-5 sm:grid-cols-2">
        <Field label="SSH port" error={byField.ssh_port}>
          {(c) => (
            <input
              {...c}
              name="ssh_port"
              inputMode="numeric"
              value={port}
              onChange={(e) => setPort(e.target.value)}
              className={inputClass}
            />
          )}
        </Field>
        <Field label="SSH user" error={byField.ssh_user}>
          {(c) => (
            <input
              {...c}
              name="ssh_user"
              value={user}
              onChange={(e) => setUser(e.target.value)}
              className={inputClass}
            />
          )}
        </Field>
      </div>
      <Field
        label="Address the Node agent connects to"
        error={byField.agent_address}
        hint="Host and port of this Dashboard as the server reaches it: the Public IP and the Dashboard port, or an address on a private network the two servers share."
      >
        {(c) => (
          <input
            {...c}
            name="agent_address"
            required
            value={address}
            onChange={(e) => setAddress(e.target.value)}
            className={inputClass}
          />
        )}
      </Field>
      <div>
        <button type="submit" disabled={add.isPending} className={buttonClass.primary}>
          {submitLabel}
        </button>
      </div>
    </form>
  );
}

/**
 * A Build Node's setup log, live. A failed setup leaves no Node, and a
 * failed setup again (?again) leaves the Node as it was: the failure line
 * names the step and the reason.
 */
export function NodeSetupPage() {
  const nodeId = useParams().nodeId ?? "";
  const again = useSearchParams()[0].has("again");
  const stream = useLogStream(nodePaths.setupStream(nodeId), { keepRunning: true });
  const failure = stream.text
    .split("\n")
    .findLast((line) => line.startsWith("==> Setup failed"))
    ?.slice(4);
  return (
    <Page title="Build Node setup" crumbs={crumbs}>
      {stream.done === "failed" && (
        <FormAlert>
          <b className="block font-semibold">{failure ?? "Setup failed."}</b>
          {again
            ? "The Node is as it was: setup put the Node agent's old settings back and removed nothing."
            : "So no Node was added. Setup removed what it had added to the server where it could; it never removes Docker."}
        </FormAlert>
      )}
      <LogView
        stream={stream}
        label="Setup log"
        end={stream.done === "ready" ? "The Build Node is ready." : undefined}
      />
    </Page>
  );
}

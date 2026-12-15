import { useRef, useState, type FormEvent } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router";
import {
  NodeRoleApp,
  NodeRoleBuild,
  PantalanSSHKeyID,
  type NodeRole,
} from "@/api/generated/domain";
import type { AddNode } from "@/api/generated/httpapi";
import { useAddNode, useNewBuildNode, useNodeDetail, useSetUpNodeAgain } from "@/api/nodes";
import { nodePaths } from "@/api/paths";
import { useSSHKeys } from "@/api/ssh-keys";
import { useLogStream } from "@/api/streams";
import { CopyButton } from "@/components/copy-button";
import { Dialog, type DialogParts } from "@/components/dialog";
import {
  buttonClass,
  errorsFor,
  Field,
  FormAlert,
  focusFieldOf,
  inputClass,
} from "@/components/form";
import { ReadError } from "@/components/read-error";
import { Loading, Spinner } from "@/components/spinner";
import { LogView } from "@/logs/LogView";
import { cn } from "@/lib/utils";
import { Page } from "@/shell/Page";

const fields = [
  "role",
  "host",
  "ssh_port",
  "ssh_user",
  "agent_address",
  "ssh_key_id",
  "private_key",
] as const;
const crumbs = [{ to: "/nodes", label: "Nodes" }];

// The key choice that pastes a private key for this setup only.
const pasted = "pasted";

/**
 * Add Node, in a dialog: its role (an App Node, or the Build Node while
 * there is none), where to reach the server, the key to sign in with
 * (Pantalan's, a saved one, or one pasted for this setup only) and the
 * address its Node agent connects to. Adding it opens its setup log.
 */
export function AddNodeButton({ buildNode }: { buildNode: boolean }) {
  return (
    <Dialog label="Add Node" openerClass={buttonClass.primary} width="lg" lazy described>
      {(parts) => <AddNodeDialog {...parts} buildNode={buildNode} />}
    </Dialog>
  );
}

/** What a Node's server needs, as a list: here and on the Nodes page. */
export function NodeNeeds({ appNode }: { appNode?: boolean }) {
  return (
    <ul className="m-0 grid gap-0.5 pl-5 list-disc">
      <li>Debian or Ubuntu</li>
      <li>The same CPU architecture as the Node Pantalan is installed on</li>
      <li>SSH sign-in as root, or as a user who can sudo without a password</li>
      {appNode && <li>Ports 80 and 443 free, for an App Node's proxy</li>}
    </ul>
  );
}

function AddNodeDialog({
  titleId,
  descriptionId,
  close,
  buildNode,
}: DialogParts & { buildNode: boolean }) {
  const defaults = useNewBuildNode();
  const { data, error } = defaults;
  const add = useAddNode();
  return (
    <div className="grid gap-5 p-5">
      <div className="grid gap-1">
        <h2 id={titleId} className="m-0 text-base font-semibold">
          Add Node
        </h2>
        <div id={descriptionId} className="grid gap-1 text-meta text-muted-foreground">
          <p className="m-0">
            An App Node runs Apps and Databases; the Build Node runs builds, off the App Nodes.
            Pantalan signs in to the server once, over SSH, to install its Node agent. The server
            needs:
          </p>
          <NodeNeeds appNode />
        </div>
      </div>
      {!data && !error && <Loading what="Pantalan's SSH key and address" />}
      <ReadError query={defaults} what="Pantalan's SSH key and address" />
      {data && (
        <NodeForm
          start={{
            role: NodeRoleApp,
            host: "",
            ssh_port: 22,
            ssh_user: "root",
            agent_address: data.agent_address,
          }}
          add={add}
          submitLabel="Add Node"
          buildNode={buildNode}
          onCancel={close}
        />
      )}
    </div>
  );
}

/**
 * Set up again: the Add Node form, without its role, filled in with how the Node was
 * last set up. Setting it up opens its setup log.
 */
export function SetUpAgainPage() {
  const nodeId = useParams().nodeId ?? "";
  const node = useNodeDetail(nodeId);
  const defaults = useNewBuildNode();
  const setUp = useSetUpNodeAgain(nodeId);
  const error = node.error ?? defaults.error;
  const n = node.data;
  const here = [
    ...crumbs,
    { to: `/nodes/${encodeURIComponent(nodeId)}`, label: n?.hostname || n?.address || "Node" },
  ];
  return (
    <Page title="Set up again" crumbs={here}>
      {n && defaults.data ? (
        <>
          <p className="m-0 max-w-160 text-muted-foreground">
            Pantalan signs in over SSH again and sets the Node up as when it was added, with a new
            secret. The Node keeps its Usage. If setup fails, the Node is left as it was.
          </p>
          <div className="max-w-160">
            <NodeForm
              start={{
                host: n.address ?? "",
                ssh_port: n.ssh_port ?? 22,
                ssh_user: n.ssh_user ?? "root",
                agent_address: n.agent_address ?? defaults.data.agent_address,
              }}
              add={setUp}
              submitLabel="Set up again"
              again
            />
          </div>
        </>
      ) : error ? (
        <ReadError
          query={node.error ? node : defaults}
          what={node.error ? "the Node" : "Pantalan's SSH key and address"}
        />
      ) : (
        <Loading />
      )}
    </Page>
  );
}

function NodeForm({
  start,
  add,
  submitLabel,
  again = false,
  buildNode = false,
  onCancel,
}: {
  start: AddNode;
  add: ReturnType<typeof useAddNode>;
  submitLabel: string;
  /** Setting a Node up again, which keeps its role. */
  again?: boolean;
  /** Whether there is a Build Node already, the most there can be. */
  buildNode?: boolean;
  onCancel?: () => void;
}) {
  const navigate = useNavigate();
  const keys = useSSHKeys();
  const form = useRef<HTMLFormElement>(null);
  const [role, setRole] = useState<NodeRole | undefined>(start.role);
  const [host, setHost] = useState(start.host);
  const [port, setPort] = useState(String(start.ssh_port));
  const [user, setUser] = useState(start.ssh_user);
  const [address, setAddress] = useState(start.agent_address);
  const [keyId, setKeyId] = useState<string>(PantalanSSHKeyID);
  const [privateKey, setPrivateKey] = useState("");
  const { byField, other } = errorsFor(add.error, fields);
  const chosen = keys.data?.find((k) => k.id === keyId);

  const submit = (e: FormEvent) => {
    e.preventDefault();
    add.mutate(
      {
        role,
        host: host.trim(),
        ssh_port: Number(port),
        ssh_user: user.trim(),
        agent_address: address.trim(),
        ...(keyId === pasted ? { private_key: privateKey } : { ssh_key_id: keyId }),
      },
      {
        onSuccess: (node) => {
          onCancel?.(); // the dialog, if any, closes on the way to the log
          void navigate(`/nodes/${encodeURIComponent(node.id)}/setup${again ? "?again" : ""}`);
        },
        onError: (err) => focusFieldOf(form.current, err),
      },
    );
  };

  return (
    <form ref={form} onSubmit={submit} className="grid gap-5">
      {other && <FormAlert>{other}</FormAlert>}
      {!again && (
        <Field label="Role" error={byField.role}>
          {(c) => (
            <select
              {...c}
              name="role"
              value={role}
              onChange={(e) => setRole(e.target.value)}
              className={inputClass}
            >
              <option value={NodeRoleApp}>App Node</option>
              <option value={NodeRoleBuild} disabled={buildNode}>
                {buildNode
                  ? "Build Node: there is one, the most this version supports"
                  : "Build Node"}
              </option>
            </select>
          )}
        </Field>
      )}
      <div className="grid gap-4 sm:grid-cols-[minmax(0,1fr)_6rem_8rem]">
        <Field label="Host" error={byField.host} hint="The server's hostname or IP address.">
          {(c) => (
            <input
              {...c}
              name="host"
              required
              autoFocus={!again} // in the dialog, Host first; it mounts once its defaults load
              autoComplete="off"
              spellCheck={false}
              value={host}
              onChange={(e) => setHost(e.target.value)}
              className={cn(inputClass, "font-mono text-code")}
            />
          )}
        </Field>
        <Field label="SSH port" error={byField.ssh_port}>
          {(c) => (
            <input
              {...c}
              name="ssh_port"
              inputMode="numeric"
              value={port}
              onChange={(e) => setPort(e.target.value)}
              className={cn(inputClass, "font-mono text-code")}
            />
          )}
        </Field>
        <Field label="SSH user" error={byField.ssh_user}>
          {(c) => (
            <input
              {...c}
              name="ssh_user"
              autoComplete="off"
              spellCheck={false}
              value={user}
              onChange={(e) => setUser(e.target.value)}
              className={cn(inputClass, "font-mono text-code")}
            />
          )}
        </Field>
      </div>
      <div className="grid gap-3">
        <Field
          label="Sign in with"
          error={byField.ssh_key_id}
          hint={
            <>
              Keys are kept on the{" "}
              {/* A new tab, so the form keeps what is typed; the keys refetch on return. */}
              <Link
                to="/ssh-keys"
                target="_blank"
                rel="noopener"
                className="text-primary hover:underline"
              >
                SSH keys
              </Link>{" "}
              page.
            </>
          }
        >
          {(c) => (
            <select
              {...c}
              name="ssh_key_id"
              value={keyId}
              onChange={(e) => setKeyId(e.target.value)}
              className={inputClass}
            >
              {(
                keys.data ?? [{ id: PantalanSSHKeyID, name: "Pantalan's key", public_key: "" }]
              ).map((k) => (
                <option key={k.id} value={k.id}>
                  {k.name}
                </option>
              ))}
              <option value={pasted}>A private key pasted for this setup only</option>
            </select>
          )}
        </Field>
        {keyId === pasted ? (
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
                className={cn(inputClass, "font-mono text-code")}
              />
            )}
          </Field>
        ) : keys.error ? (
          <ReadError query={keys} what="the SSH keys" />
        ) : !chosen ? (
          <Loading what="the SSH keys" />
        ) : (
          <div className="grid gap-1.5">
            <p className="m-0 text-meta text-muted-foreground">
              The server must have this public key in{" "}
              <code className="font-mono text-code">~/.ssh/authorized_keys</code> of the user
              Pantalan signs in as.
            </p>
            <div className="flex items-start gap-2 rounded-sm border bg-secondary px-3 py-2">
              <code className="min-w-0 flex-1 font-mono text-code break-all">
                {chosen.public_key}
              </code>
              <CopyButton text={chosen.public_key} />
            </div>
          </div>
        )}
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
            autoComplete="off"
            spellCheck={false}
            value={address}
            onChange={(e) => setAddress(e.target.value)}
            className={cn(inputClass, "font-mono text-code")}
          />
        )}
      </Field>
      <div className={cn("flex gap-2", onCancel && "justify-end")}>
        {onCancel && (
          <button type="button" onClick={onCancel} className={buttonClass.secondary}>
            Cancel
          </button>
        )}
        <button type="submit" disabled={add.isPending} className={buttonClass.primary}>
          {add.isPending && <Spinner />}
          {submitLabel}
        </button>
      </div>
    </form>
  );
}

/**
 * A Node's setup log, live. A failed setup leaves no Node, and a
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
    <Page title="Node setup" crumbs={crumbs}>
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
        end={stream.done === "ready" ? "The Node is ready." : undefined}
      />
    </Page>
  );
}

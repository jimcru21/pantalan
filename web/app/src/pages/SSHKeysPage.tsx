import { useRef, useState, type FormEvent } from "react";
import { PantalanSSHKeyID, type SSHKey } from "@/api/generated/domain";
import { useDeleteSSHKey, useSaveSSHKey, useSSHKeys } from "@/api/ssh-keys";
import { CopyButton } from "@/components/copy-button";
import { Dialog, type DialogParts } from "@/components/dialog";
import {
  buttonClass,
  errorsFor,
  Field,
  focusFieldOf,
  FormAlert,
  inputClass,
} from "@/components/form";
import { Table, Td } from "@/components/panel";
import { ReadError } from "@/components/read-error";
import { Loading, Spinner } from "@/components/spinner";
import { Time } from "@/components/time";
import { cn } from "@/lib/utils";
import { Page } from "@/shell/Page";

/**
 * The SSH keys setup signs in to a server with: Pantalan's own, which
 * can't be deleted, then the ones the Admin saved. Adding a Build Node
 * picks one of them.
 */
export function SSHKeysPage() {
  const query = useSSHKeys();
  const { data, error } = query;
  return (
    <Page title="SSH keys" actions={<SaveKeyButton />}>
      <p className="m-0 max-w-[70ch] text-muted-foreground">
        Pantalan signs in to a server over SSH once, with one of these keys, to set it up as a Node.
        The server must have the key's public key in the signing-in user's{" "}
        <code className="font-mono text-code">~/.ssh/authorized_keys</code>.
      </p>
      {!data && !error && <Loading what="SSH keys" />}
      <ReadError query={query} what="the SSH keys" />
      {data && (
        <Table label="SSH keys" head={["Name", "Public key", "Added", ""]}>
          {data.map((key) => (
            <KeyRow key={key.id} sshKey={key} />
          ))}
        </Table>
      )}
    </Page>
  );
}

function KeyRow({ sshKey }: { sshKey: SSHKey }) {
  const own = sshKey.id === PantalanSSHKeyID;
  return (
    <tr>
      <Td>
        <span className="font-medium">{sshKey.name}</span>
        {own && <span className="block text-xs text-muted-foreground">Made by Pantalan</span>}
      </Td>
      <Td mono>
        <span className="flex items-center gap-1">
          <span className="block max-w-[28rem] truncate" title={sshKey.public_key}>
            {sshKey.public_key}
          </span>
          <CopyButton text={sshKey.public_key} />
        </span>
      </Td>
      <Td muted>{sshKey.created_at ? <Time at={sshKey.created_at} /> : "With the install"}</Td>
      <Td>{!own && <DeleteKeyButton sshKey={sshKey} />}</Td>
    </tr>
  );
}

const fields = ["name", "private_key"] as const;

/** Add SSH key: a name and a private key, in a dialog. */
function SaveKeyButton() {
  const save = useSaveSSHKey();
  return (
    <Dialog
      label="Add SSH key"
      openerClass={buttonClass.primary}
      width="lg"
      lazy
      onOpen={() => save.reset()}
    >
      {(parts) => <SaveKeyForm save={save} {...parts} />}
    </Dialog>
  );
}

function SaveKeyForm({
  save,
  titleId,
  close,
}: { save: ReturnType<typeof useSaveSSHKey> } & DialogParts) {
  const form = useRef<HTMLFormElement>(null);
  const [name, setName] = useState("");
  const [privateKey, setPrivateKey] = useState("");
  const { byField, other } = errorsFor(save.error, fields);

  const submit = (e: FormEvent) => {
    e.preventDefault();
    save.mutate(
      { name: name.trim(), private_key: privateKey },
      { onSuccess: close, onError: (err) => focusFieldOf(form.current, err) },
    );
  };

  return (
    <form ref={form} onSubmit={submit} className="grid gap-5 p-5">
      <h2 id={titleId} className="m-0 text-base font-semibold">
        Add SSH key
      </h2>
      {other && <FormAlert>{other}</FormAlert>}
      <Field
        label="Name"
        error={byField.name}
        hint="What the key is, such as the laptop it's from."
      >
        {(c) => (
          <input
            {...c}
            name="name"
            required
            autoComplete="off"
            value={name}
            onChange={(e) => setName(e.target.value)}
            className={inputClass}
          />
        )}
      </Field>
      <Field
        label="Private key"
        error={byField.private_key}
        hint="A key with no passphrase, from its BEGIN line to its END line. Pantalan keeps it in its database, to sign in to the servers you add with it."
      >
        {(c) => (
          <textarea
            {...c}
            name="private_key"
            required
            rows={8}
            spellCheck={false}
            autoComplete="off"
            value={privateKey}
            onChange={(e) => setPrivateKey(e.target.value)}
            className={cn(inputClass, "font-mono text-code")}
          />
        )}
      </Field>
      <div className="flex justify-end gap-2">
        <button type="button" onClick={close} className={buttonClass.secondary}>
          Cancel
        </button>
        <button type="submit" disabled={save.isPending} className={buttonClass.primary}>
          {save.isPending && <Spinner />}
          {save.isPending ? "Saving…" : "Save key"}
        </button>
      </div>
    </form>
  );
}

function DeleteKeyButton({ sshKey }: { sshKey: SSHKey }) {
  const remove = useDeleteSSHKey(sshKey.id);
  return (
    <Dialog
      label="Delete"
      openerClass={buttonClass.dangerSmall}
      width="md"
      described
      onOpen={() => remove.reset()}
    >
      {({ titleId, descriptionId, close }) => (
        <div className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Delete {sshKey.name}?
          </h2>
          <p id={descriptionId} className="m-0 text-meta">
            Pantalan forgets the key. Nodes set up with it keep running: a key is used only while a
            Node is set up. Servers still trust it until you take its public key out of their{" "}
            <code className="font-mono text-code">authorized_keys</code>.
          </p>
          {remove.error && (
            <FormAlert>
              Couldn't delete {sshKey.name}: {remove.error.message}
            </FormAlert>
          )}
          <div className="flex justify-end gap-2">
            <button type="button" onClick={close} className={buttonClass.secondary}>
              Cancel
            </button>
            <button
              type="button"
              disabled={remove.isPending}
              onClick={() => remove.mutate(undefined, { onSuccess: close })}
              className={cn(buttonClass.primary, "bg-destructive")}
            >
              {remove.isPending && <Spinner />}
              {remove.isPending ? "Deleting…" : "Delete key"}
            </button>
          </div>
        </div>
      )}
    </Dialog>
  );
}

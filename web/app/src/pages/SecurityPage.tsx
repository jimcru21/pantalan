import { FirewallPanel } from "@/components/firewall";
import { SSHStatusPanel } from "@/components/ssh-status";
import { FirstNodeID } from "@/api/generated/domain";
import { Page } from "@/shell/Page";

/** Read or manage security on the Node Pantalan is installed on. */
export function SecurityPage() {
  return (
    <Page
      title="Security"
      meta={
        <p className="m-0 text-meta text-muted-foreground">
          Firewall and SSH sign-in settings for the Node Pantalan is installed on
        </p>
      }
    >
      <FirewallPanel nodeId={FirstNodeID} />
      <SSHStatusPanel nodeId={FirstNodeID} />
    </Page>
  );
}

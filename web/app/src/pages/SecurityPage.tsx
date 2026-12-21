import { FirewallPanel } from "@/components/firewall";
import { SSHProtectionPanel } from "@/components/ssh-protection";
import { SSHSignInNotice, SSHStatusPanel } from "@/components/ssh-status";
import { FirstNodeID } from "@/api/generated/domain";
import { Page } from "@/shell/Page";

/** Read or manage security on the Node Pantalan is installed on. */
export function SecurityPage() {
  return (
    <Page
      title="Security"
      meta={
        <>
          <p className="m-0 text-meta text-muted-foreground">
            Firewall and SSH security for the Node Pantalan is installed on
          </p>
          <SSHSignInNotice nodeId={FirstNodeID} />
        </>
      }
    >
      <FirewallPanel nodeId={FirstNodeID} />
      <SSHProtectionPanel nodeId={FirstNodeID} />
      <SSHStatusPanel nodeId={FirstNodeID} />
    </Page>
  );
}

import { FirewallPanel } from "@/components/firewall";
import { FirstNodeID } from "@/api/generated/domain";
import { Page } from "@/shell/Page";

/** What guards the Node Pantalan is installed on: its Firewall. */
export function SecurityPage() {
  return (
    <Page title="Security">
      <FirewallPanel nodeId={FirstNodeID} />
    </Page>
  );
}

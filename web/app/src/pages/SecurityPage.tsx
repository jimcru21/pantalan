import { FirewallPanel } from "@/components/firewall";
import { FirstNodeID } from "@/api/generated/domain";
import { Page } from "@/shell/Page";

/** What guards the Node Pantalan is installed on: its Firewall. */
export function SecurityPage() {
  return (
    <Page
      title="Security"
      meta={
        <p className="m-0 text-meta text-muted-foreground">
          Firewall of the Node Pantalan is installed on
        </p>
      }
    >
      <FirewallPanel nodeId={FirstNodeID} />
    </Page>
  );
}

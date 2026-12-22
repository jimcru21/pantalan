import { useMatch } from "react-router";
import { BansPanel } from "@/components/bans";
import { FirewallPanel } from "@/components/firewall";
import { SSHProtectionPanel } from "@/components/ssh-protection";
import { SSHSignInNotice, SSHStatusPanel } from "@/components/ssh-status";
import { FirstNodeID } from "@/api/generated/domain";
import { Page } from "@/shell/Page";
import { Tabs, type Tab } from "@/shell/Tabs";

const sshPath = "/security/ssh";
const bansPath = "/security/bans";
const securityTabs: Tab[] = [
  ["/security", "Firewall"],
  [sshPath, "SSH"],
  [bansPath, "Bans"],
];

export function SecurityPage() {
  const onSSH = useMatch(sshPath) !== null;
  const onBans = useMatch(bansPath) !== null;
  const onFirewall = !onSSH && !onBans;
  return (
    <Page
      title="Security"
      meta={
        <>
          <p className="m-0 text-meta text-muted-foreground">
            {onBans
              ? "Service-scoped bans across Nodes"
              : "Firewall and SSH security for the Node Pantalan is installed on"}
          </p>
          <SSHSignInNotice nodeId={FirstNodeID} to={onSSH ? undefined : sshPath} />
        </>
      }
      tabs={<Tabs label="Security" tabs={securityTabs} />}
    >
      {/* Keep in-progress changes and uncertain outcomes across tab switches. */}
      <div
        hidden={!onFirewall}
        data-agent-hidden={!onFirewall || undefined}
        className={onFirewall ? "contents" : undefined}
      >
        <FirewallPanel nodeId={FirstNodeID} />
      </div>
      <div
        hidden={!onSSH}
        data-agent-hidden={!onSSH || undefined}
        className={onSSH ? "contents" : undefined}
      >
        <SSHStatusPanel nodeId={FirstNodeID} />
        <SSHProtectionPanel nodeId={FirstNodeID} />
      </div>
      {onBans && <BansPanel />}
    </Page>
  );
}

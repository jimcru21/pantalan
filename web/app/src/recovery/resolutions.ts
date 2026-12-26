import {
  RecoveryAppPrefix,
  RecoveryCertificatePrefix,
  RecoveryDNSPrefix,
  RecoveryDatabasePrefix,
  RecoveryDomainPrefix,
  RecoveryNodePrefix,
  RecoveryRoutesPrefix,
  type RecoveryResolutionPrefix,
  type RecoveryState,
} from "@/api/generated/domain";

function lookup(prefix: RecoveryResolutionPrefix) {
  return (state: RecoveryState, id: string): string | undefined => state.resolutions[prefix + id];
}

export const appResolution = lookup(RecoveryAppPrefix);
export const databaseResolution = lookup(RecoveryDatabasePrefix);
export const nodeResolution = lookup(RecoveryNodePrefix);
export const routesResolution = lookup(RecoveryRoutesPrefix);
export const domainResolution = lookup(RecoveryDomainPrefix);
export const dnsResolution = lookup(RecoveryDNSPrefix);
export const certificateResolution = lookup(RecoveryCertificatePrefix);

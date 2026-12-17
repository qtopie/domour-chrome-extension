import type { SiteRules } from './siteRules';

export type ProxyScheme = 'socks5' | 'http' | 'https';
export type ProxyMode = 'direct' | 'system' | 'fixed_servers' | 'pac_script';
export type PacType = 'url' | 'script';

/**
 * Canonical list of loopback / LAN hosts that must never go through a proxy.
 * Used by the background (fixed_servers bypassList + PAC wrapper) and by the
 * UI so profiles store a bypass list that matches what is actually applied.
 * Kept in the shared types module (no chrome dependency) so both the
 * background worker and the React side panel can import it.
 */
export const DEFAULT_LAN_BYPASS = [
  "localhost",
  "localhost:*",
  "127.0.0.1",
  "127.0.0.1:*",
  "[::1]",
  "[::1]:*",
  "192.168.0.0/16",
  "192.168.*",
  "10.0.0.0/8",
  "10.*",
  "172.16.0.0/12",
  "169.254.0.0/16",
  "*.local",
  "*.lan",
  "*.home.arpa"
];

export interface ProxyProfile {
  id: string;
  name: string;
  color?: string;
  mode: ProxyMode;
  scheme?: ProxyScheme;
  host?: string;
  port?: number;
  bypassList?: string[];
  pacType?: PacType;
  pacUrl?: string;
  pacScript?: string;
  isVproxy?: boolean;
  updatedAt?: number;
}

export interface ProxyStateResponse {
  profiles: ProxyProfile[];
  activeProfileId: string;
  activeProfile: ProxyProfile | null;
  effectiveConfig?: any;
}

/**
 * Extracts normalized bypass hosts and global bypass flag from site_rules.
 */
export function collectSiteRuleBypassHosts(siteRules?: SiteRules | null): {
  globalBypass: boolean;
  hosts: string[];
} {
  const globalBypass = Boolean(siteRules?.global?.bypassProxy);
  const perHost = siteRules?.perHost ?? {};
  const seen = new Set<string>();
  const hosts: string[] = [];

  for (const [key, rule] of Object.entries(perHost)) {
    if (!rule || rule.bypassProxy !== true) continue;
    const raw = (rule.host || key || '').trim().toLowerCase()
      .replace(/^https?:\/\//, '')
      .replace(/\/.*$/, '')
      .replace(/:\d+$/, '');
    if (!raw || raw === '*' || raw === '<-loopback>' || raw === '<local>') continue;
    if (!seen.has(raw)) {
      seen.add(raw);
      hosts.push(raw);
    }
  }

  return { globalBypass, hosts };
}

/**
 * Builds the effective Chrome fixed_servers bypassList by combining DEFAULT_LAN_BYPASS,
 * profile-level bypass entries, and site_rules perHost entries with bypassProxy=true.
 */
export function buildFixedServersBypassList(
  customBypass?: string[],
  siteRules?: SiteRules | null
): string[] {
  const cleanCustom = Array.isArray(customBypass)
    ? customBypass
        .map((s) => s.trim())
        .filter((s) => s.length > 0 && s !== '<-loopback>' && s !== '<local>')
    : [];

  const { hosts } = collectSiteRuleBypassHosts(siteRules);
  const siteBypassEntries: string[] = [];
  for (const host of hosts) {
    siteBypassEntries.push(host);
    if (!host.startsWith('*.') && !host.includes(':')) {
      siteBypassEntries.push(`*.${host}`);
    }
  }

  return Array.from(new Set([...DEFAULT_LAN_BYPASS, ...cleanCustom, ...siteBypassEntries]));
}

/**
 * Wraps a PAC script so localhost/LAN hosts and any site_rules bypassProxy hosts
 * always resolve to DIRECT before delegating to the underlying FindProxyForURL.
 */
export function wrapPacWithBypass(pacScript: string, extraBypassHosts: string[] = []): string {
  const serializedExtra = JSON.stringify(
    extraBypassHosts.map((h) => h.trim().toLowerCase()).filter(Boolean)
  );
  return `${pacScript}
var __domourExtraBypassHosts = ${serializedExtra};
var __domourMatchesExtraBypass = function(host) {
  if (!host || !__domourExtraBypassHosts.length) return false;
  var h = String(host).toLowerCase().replace(/^\\[|\\]$/g, '');
  for (var i = 0; i < __domourExtraBypassHosts.length; i++) {
    var pat = __domourExtraBypassHosts[i];
    if (pat.indexOf('*.') === 0) {
      var suffix = pat.slice(1);
      if (h === pat.slice(2) || h.slice(-suffix.length) === suffix) return true;
    } else if (h === pat || h.slice(-(pat.length + 1)) === '.' + pat) {
      return true;
    }
  }
  return false;
};
var __domourIsLocalHost = function(host) {
  if (!host) return true;
  host = String(host).toLowerCase().replace(/^\\[|\\]$/g, '');
  if (host === 'localhost' || host.endsWith('.localhost') || host.endsWith('.local') || host.endsWith('.lan') || host === 'home.arpa' || host.endsWith('.home.arpa')) return true;
  if (host.indexOf(':') >= 0) {
    if (host === '::1' || host === '::') return true;
    if (host.indexOf('fe80:') === 0) return true;
    if (host.indexOf('::ffff:') === 0) host = host.slice(7);
    else return false;
  }
  if (/^(127|10)\\./.test(host)) return true;
  if (/^192\\.168\\./.test(host)) return true;
  if (/^172\\.(1[6-9]|2[0-9]|3[01])\\./.test(host)) return true;
  return false;
};
var __domourOriginalFindProxyForURL = FindProxyForURL;
FindProxyForURL = function(url, host) {
  if (__domourIsLocalHost(host) || __domourMatchesExtraBypass(host)) return 'DIRECT';
  return __domourOriginalFindProxyForURL(url, host);
};
`;
}

import type { ProxyProfile } from "../background/types.ts";
import {
  createEmptyRequestHeaders,
  validateHeader,
  type RequestHeadersConfig,
  type HostHeaderRule,
} from "./requestHeaders.ts";
import { createEmptySiteRules, type SiteRules } from "./siteRules.ts";

const FORBIDDEN_SETTINGS_KEYS = [
  "allow_cookie_extraction",
  "allow_cdp_debugger",
  "api_token",
] as const;

export interface ExtensionSettingsSnapshot {
  active_proxy_id: string;
  allow_cookie_extraction: boolean;
  allow_cdp_debugger: boolean;
  notify_enabled: boolean;
  site_rules: SiteRules;
  request_headers: RequestHeadersConfig;
  traffic_analysis: Record<string, unknown>;
}

export function resolveSwitchProfileTarget(
  profiles: ProxyProfile[],
  profileId: string
): ProxyProfile {
  const id = (profileId || "").trim();
  if (!id) {
    throw new Error("Missing 'profile_id' argument");
  }
  const target = (profiles || []).find((p) => p.id === id);
  if (!target) {
    throw new Error(`Proxy profile '${id}' not found`);
  }
  return target;
}

export function buildExtensionSettingsSnapshot(
  storage: Record<string, any>
): ExtensionSettingsSnapshot {
  return {
    active_proxy_id:
      typeof storage.active_proxy_id === "string"
        ? storage.active_proxy_id
        : "vproxy_pac_default",
    allow_cookie_extraction: storage.allow_cookie_extraction !== false,
    allow_cdp_debugger: storage.allow_cdp_debugger !== false,
    notify_enabled: storage.notify_enabled !== false,
    site_rules:
      storage.site_rules && typeof storage.site_rules === "object"
        ? (storage.site_rules as SiteRules)
        : createEmptySiteRules(),
    request_headers:
      storage.request_headers && typeof storage.request_headers === "object"
        ? (storage.request_headers as RequestHeadersConfig)
        : createEmptyRequestHeaders(),
    traffic_analysis:
      storage.traffic_analysis && typeof storage.traffic_analysis === "object"
        ? (storage.traffic_analysis as Record<string, unknown>)
        : { enabled: false, upstreams: [], rules: [] },
  };
}

function validateHeaderRule(rule: HostHeaderRule): void {
  if (!rule || typeof rule !== "object" || !Array.isArray(rule.headers)) {
    throw new Error("Invalid request_headers rule structure");
  }
  for (const kv of rule.headers) {
    const err = validateHeader(kv);
    if (err) {
      throw new Error(`Invalid header '${kv?.key ?? ""}': ${err}`);
    }
  }
}

export function validateAndApplySettingsPatch(patch: Record<string, any>): {
  storagePatch: Record<string, any>;
  updatedKeys: string[];
} {
  if (!patch || typeof patch !== "object" || Array.isArray(patch)) {
    throw new Error("Invalid settings patch object");
  }

  for (const key of FORBIDDEN_SETTINGS_KEYS) {
    if (key in patch) {
      throw new Error(
        `Security policy: '${key}' can only be changed by the user in the extension UI`
      );
    }
  }

  const storagePatch: Record<string, any> = {};
  const updatedKeys: string[] = [];

  if ("notify_enabled" in patch) {
    if (typeof patch.notify_enabled !== "boolean") {
      throw new Error("notify_enabled must be a boolean");
    }
    storagePatch.notify_enabled = patch.notify_enabled;
    updatedKeys.push("notify_enabled");
  }

  if ("site_rules" in patch) {
    if (!patch.site_rules || typeof patch.site_rules !== "object" || Array.isArray(patch.site_rules)) {
      throw new Error("site_rules must be an object");
    }
    storagePatch.site_rules = patch.site_rules;
    updatedKeys.push("site_rules");
  }

  if ("request_headers" in patch) {
    const rh = patch.request_headers as RequestHeadersConfig;
    if (!rh || typeof rh !== "object" || Array.isArray(rh)) {
      throw new Error("request_headers must be an object");
    }
    if (rh.global) {
      validateHeaderRule(rh.global);
    }
    if (rh.perHost && typeof rh.perHost === "object") {
      for (const rule of Object.values(rh.perHost)) {
        validateHeaderRule(rule);
      }
    }
    storagePatch.request_headers = rh;
    updatedKeys.push("request_headers");
  }

  if (updatedKeys.length === 0) {
    throw new Error("No valid updatable settings provided");
  }

  return { storagePatch, updatedKeys };
}

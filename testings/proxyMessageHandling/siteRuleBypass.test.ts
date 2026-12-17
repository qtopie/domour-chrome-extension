import test from "node:test";
import assert from "node:assert/strict";
import vm from "node:vm";
import {
  DEFAULT_LAN_BYPASS,
  collectSiteRuleBypassHosts,
  buildFixedServersBypassList,
  wrapPacWithBypass,
} from "../../frontend/src/types/proxy.ts";
import type { SiteRules } from "../../frontend/src/types/siteRules.ts";

function makeSiteRules(overrides: Partial<SiteRules> = {}): SiteRules {
  return {
    global: { host: "", inject: true, bypassProxy: false, cookies: false, source: "global" },
    perHost: {},
    ...overrides,
  };
}

test("SPEC-PROXY-MSG-009: collectSiteRuleBypassHosts extracts only bypassProxy=true hosts and global flag", () => {
  const rules = makeSiteRules({
    global: { host: "", inject: true, bypassProxy: true, cookies: false, source: "global" },
    perHost: {
      "laicai.lan.domour.space": {
        host: "laicai.lan.domour.space",
        inject: true,
        bypassProxy: true,
        cookies: false,
        source: "allowlist",
      },
      "google.com": {
        host: "google.com",
        inject: true,
        bypassProxy: false,
        cookies: false,
        source: "allowlist",
      },
    },
  });

  const result = collectSiteRuleBypassHosts(rules);
  assert.equal(result.globalBypass, true);
  assert.deepEqual(result.hosts, ["laicai.lan.domour.space"]);
});

test("SPEC-PROXY-MSG-009: buildFixedServersBypassList merges DEFAULT_LAN_BYPASS, customBypass, and site_rules hosts", () => {
  const rules = makeSiteRules({
    perHost: {
      "laicai.lan.domour.space": {
        host: "laicai.lan.domour.space",
        inject: true,
        bypassProxy: true,
        cookies: false,
        source: "allowlist",
      },
    },
  });

  const list = buildFixedServersBypassList(["<-loopback>", "<local>", "custom.internal"], rules);
  for (const entry of DEFAULT_LAN_BYPASS) {
    assert.ok(list.includes(entry), `expected DEFAULT_LAN_BYPASS entry ${entry}`);
  }
  assert.ok(list.includes("custom.internal"));
  assert.ok(list.includes("laicai.lan.domour.space"));
  assert.ok(list.includes("*.laicai.lan.domour.space"));
  assert.equal(list.includes("<-loopback>"), false);
  assert.equal(list.includes("<local>"), false);
});

test("SPEC-PROXY-MSG-009: wrapPacWithBypass returns DIRECT for site_rules bypassProxy hosts and delegates others", () => {
  const basePac = `function FindProxyForURL(url, host) { return "SOCKS5 192.168.50.189:1080"; }`;
  const wrapped = wrapPacWithBypass(basePac, ["laicai.lan.domour.space", "*.corp.internal"]);

  const sandbox: Record<string, unknown> = {};
  vm.runInNewContext(wrapped, sandbox);
  const findProxy = sandbox.FindProxyForURL as (url: string, host: string) => string;

  assert.equal(findProxy("https://laicai.lan.domour.space/healthz", "laicai.lan.domour.space"), "DIRECT");
  assert.equal(findProxy("https://sub.laicai.lan.domour.space/", "sub.laicai.lan.domour.space"), "DIRECT");
  assert.equal(findProxy("https://app.corp.internal/", "app.corp.internal"), "DIRECT");
  assert.equal(findProxy("https://localhost:3000/", "localhost"), "DIRECT");
  assert.equal(findProxy("https://api.schwabapi.com/", "api.schwabapi.com"), "SOCKS5 192.168.50.189:1080");
});

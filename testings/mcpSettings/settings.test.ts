import test from "node:test";
import assert from "node:assert/strict";
import {
  buildExtensionSettingsSnapshot,
  validateAndApplySettingsPatch,
  resolveSwitchProfileTarget,
} from "../../frontend/src/types/mcpSettings.ts";

test("SPEC-MCP-001: resolveSwitchProfileTarget finds matching profile", () => {
  const profiles = [
    { id: "direct", name: "Direct", mode: "direct" },
    { id: "vproxy_pac_default", name: "vproxy PAC", mode: "pac_script" },
  ];
  const target = resolveSwitchProfileTarget(profiles, "direct");
  assert.equal(target.id, "direct");
  assert.equal(target.mode, "direct");
});

test("SPEC-MCP-002: resolveSwitchProfileTarget rejects unknown or empty profile_id", () => {
  const profiles = [{ id: "direct", name: "Direct", mode: "direct" }];
  assert.throws(() => resolveSwitchProfileTarget(profiles, ""), /missing 'profile_id'/i);
  assert.throws(() => resolveSwitchProfileTarget(profiles, "non_existent"), /not found/i);
});

test("SPEC-MCP-004: buildExtensionSettingsSnapshot omits api_token and applies defaults", () => {
  const storage = {
    api_token: "super-secret-token",
    active_proxy_id: "vproxy_pac_default",
    notify_enabled: false,
    site_rules: { "example.com": { inject: false, cookies: true } },
  };
  const snapshot = buildExtensionSettingsSnapshot(storage);
  assert.equal("api_token" in snapshot, false);
  assert.equal(snapshot.active_proxy_id, "vproxy_pac_default");
  assert.equal(snapshot.allow_cookie_extraction, true);
  assert.equal(snapshot.allow_cdp_debugger, true);
  assert.equal(snapshot.notify_enabled, false);
  assert.deepEqual(snapshot.site_rules, storage.site_rules);
});

test("SPEC-MCP-005: validateAndApplySettingsPatch rejects sensitive toggles and accepts allowed keys", () => {
  assert.throws(
    () => validateAndApplySettingsPatch({ allow_cookie_extraction: false }),
    /Security policy/i
  );
  assert.throws(
    () => validateAndApplySettingsPatch({ allow_cdp_debugger: false }),
    /Security policy/i
  );
  assert.throws(
    () => validateAndApplySettingsPatch({ api_token: "hacked" }),
    /Security policy/i
  );

  const res = validateAndApplySettingsPatch({
    notify_enabled: false,
    site_rules: { "github.com": { inject: true, cookies: false } },
  });
  assert.deepEqual(res.updatedKeys.sort(), ["notify_enabled", "site_rules"]);
  assert.equal(res.storagePatch.notify_enabled, false);
});

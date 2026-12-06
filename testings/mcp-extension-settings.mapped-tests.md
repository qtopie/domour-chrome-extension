# Mapped Tests: MCP Exposure for Extension Settings & Proxy Controls

Mapping between `specs/modules/mcp-extension-settings.spec.md` scenarios and implementation verification.

## Scenarios
- `SPEC-MCP-001`: List and Switch Proxy Profiles via MCP
  - Test / Verification: `main_test.go::TestMCPExtensionSettingsToolsRegistered` and `testings/mcpSettings/settings.test.ts` verify `proxy_list_profiles` returns profiles + `active_proxy_id`, and `proxy_switch_profile` applies the selected profile and persists `active_proxy_id`.
- `SPEC-MCP-002`: Reject Unknown Proxy Profile ID
  - Test / Verification: `main_test.go::TestMCPExtensionSettingsValidation` and `testings/mcpSettings/settings.test.ts` verify missing or unknown `profile_id` returns an error without mutating `active_proxy_id` or `chrome.proxy.settings`.
- `SPEC-MCP-003`: Two-Stage Google Status Upstream Probing via MCP
  - Test / Verification: `main_test.go::TestProxyProbeUpstreamsTwoStageGoogleStatus` verifies L4+L7 two-stage probing through HTTP/SOCKS5 proxies against a target status URL (`generate_204`), catching L4-open/L7-broken fake-alive proxies and sorting live nodes by L7 RTT ascending.
- `SPEC-MCP-004`: Read Settings Without Secret Leakage
  - Test / Verification: `testings/mcpSettings/settings.test.ts` verifies `buildExtensionSettingsSnapshot` returns `active_proxy_id`, `allow_cookie_extraction`, `allow_cdp_debugger`, `notify_enabled`, `site_rules`, `request_headers`, `traffic_analysis`, and strictly omits `api_token`.
- `SPEC-MCP-005`: Guarded Settings Update Rejects Sensitive Toggles
  - Test / Verification: `main_test.go::TestMCPExtensionSettingsValidation` and `testings/mcpSettings/settings.test.ts` verify any attempt to update `allow_cookie_extraction`, `allow_cdp_debugger`, or `api_token` is rejected with a security policy error and leaves storage untouched.

# Module Spec: MCP Exposure for Extension Settings & Proxy Controls

- **Module Name:** `mcp-extension-settings`
- **Scope:** Native Bridge (`main.go`) MCP Tool Declarations & Dispatcher, Chrome Extension Background Service Worker (`frontend/src/background/automation.ts`, `frontend/src/background/proxy.ts`), and MCP Skill/Schema Docs
- **Status:** APPROVED

---

## 1. Background & Problem Statement

Currently, `domour-chrome-mcp` (`main.go`) only exposes 14 browser page automation and debugging tools (`browser_navigate`, `browser_snapshot`, `browser_get_console_logs`, `browser_get_network_logs`, etc.). None of the extension's own configuration, proxy profile state, or upstream health probe results are accessible to AI agents via MCP.

When an agent is debugging a site behind a proxy or diagnosing connectivity issues, it cannot:
1. Inspect which proxy profile is currently active or switch between profiles (e.g., `direct`, `vproxy_pac_default`, or a custom `fixed_servers` profile).
2. Query the live health/latency of configured `vproxy` upstreams or trigger an upstream probe refresh.
3. Read or adjust non-sensitive extension settings (such as `notify_enabled`, `site_rules`, or `request_headers`).

This module exposes extension proxy controls, upstream probing, and safe settings management as first-class MCP tools while enforcing strict security boundaries on sensitive privacy and authentication settings.

---

## 2. Architecture & Invariants

1. **Five New MCP Tools:**
   - `proxy_list_profiles` (read-only, Chrome extension storage)
   - `proxy_switch_profile` (mutates `active_proxy_id` and applies `chrome.proxy.settings` via `applyProxyConfig`)
   - `proxy_probe_upstreams` (executes directly in `main.go` using `probeUpstream`, no Chrome tab required)
   - `extension_get_settings` (read-only snapshot of extension settings from `chrome.storage.local`)
   - `extension_update_settings` (allowlist-guarded update of safe extension settings)
2. **Strict Security & Privacy Boundary (Non-Bypassable):**
   - `api_token` MUST NEVER be returned by `extension_get_settings` or accepted by `extension_update_settings`.
   - `allow_cookie_extraction` and `allow_cdp_debugger` are user-only privacy toggles in the extension UI. `extension_get_settings` MAY report their boolean values (read-only), and `extension_update_settings` MUST reject any attempt to modify them.
   - `site_rules` and `request_headers` updates MUST pass existing schema/header validation before persisting or syncing DNR rules.
3. **Upstream Probe Cache Consistency:**
   - `proxy_probe_upstreams` reuses `probeUpstream` in `main.go`. When probing `~/.vproxy/config.json` upstreams (without a custom `upstreams` override), it refreshes the shared `cachedUpstreamResult` / `cachedUpstreamExpires` so subsequent `/proxy.pac` requests immediately benefit from the fresh probe.
4. **LAN Bypass Integrity:**
   - Switching proxy profiles via `proxy_switch_profile` MUST go through `applyProxyConfig` in `frontend/src/background/proxy.ts` so `DEFAULT_LAN_BYPASS` and `PAC_LAN_BYPASS_WRAPPER` invariants remain intact.
5. **No Unused Permissions:**
   - All 5 tools reuse existing `storage`, `proxy`, and `declarativeNetRequest` permissions; no new permissions are added to `manifest.json`.

---

## 3. Interface & MCP API Contract

### Tool 1: `proxy_list_profiles`
- **Description:** List all configured Chrome proxy profiles and the currently active profile ID.
- **Parameters:** None (`{}`).
- **Output (JSON string):**
  ```json
  {
    "active_proxy_id": "vproxy_pac_default",
    "profiles": [
      {
        "id": "direct",
        "name": "Direct Connection",
        "mode": "direct"
      },
      {
        "id": "vproxy_pac_default",
        "name": "vproxy Auto PAC (Default)",
        "mode": "pac_script",
        "pacUrl": "http://127.0.0.1:26888/proxy.pac",
        "isVproxy": true
      }
    ]
  }
  ```

### Tool 2: `proxy_switch_profile`
- **Description:** Switch the active Chrome proxy profile by `profile_id` and apply its proxy settings immediately.
- **Parameters:**
  - `profile_id` (string, required): Target profile ID from `proxy_list_profiles` (e.g., `"direct"`, `"system"`, `"vproxy_pac_default"`).
- **Output (JSON string):**
  ```json
  {
    "success": true,
    "active_proxy_id": "direct",
    "profile": {
      "id": "direct",
      "name": "Direct Connection",
      "mode": "direct"
    }
  }
  ```
- **Error Behavior:** Returns an error if `profile_id` is empty or does not match any profile in `proxy_profiles`.

### Tool 3: `proxy_probe_upstreams`
- **Description:** Concurrently probe configured proxy upstreams (from `~/.vproxy/config.json` or an optional `upstreams` override) using a **two-stage health check** (L4 TCP/proxy handshake + L7 HTTP/HTTPS request through the proxy to Google status `https://www.google.com/generate_204`), returning per-node reachability, actual end-to-end latency (ms), HTTP status, and the latency-sorted PAC directive string.
- **Parameters:**
  - `upstreams` (array of strings, optional): Optional list of upstream URLs (e.g., `["socks5://192.168.50.31:1080"]`) to probe instead of `~/.vproxy/config.json`.
  - `probe_url` (string, optional, default: `"https://www.google.com/generate_204"`): Target URL probed through each upstream proxy to measure real L7 latency (expects HTTP 204 / 200 / 3xx).
  - `timeout_ms` (integer, optional, default: `3000`, clamped `200..10000`): Per-upstream end-to-end probe timeout in milliseconds.
- **Output (JSON string):**
  ```json
  {
    "source": "~/.vproxy/config.json",
    "probe_url": "https://www.google.com/generate_204",
    "pac_proxy_string": "SOCKS5 192.168.50.31:1080; SOCKS 192.168.50.31:1080",
    "results": [
      {
        "upstream": "socks5://192.168.50.31:1080",
        "pac_directive": "SOCKS5 192.168.50.31:1080; SOCKS 192.168.50.31:1080",
        "ok": true,
        "l4_ok": true,
        "l7_ok": true,
        "http_status": 204,
        "latency_ms": 185
      },
      {
        "upstream": "socks5://192.168.50.188:1080",
        "pac_directive": "SOCKS5 192.168.50.188:1080; SOCKS 192.168.50.188:1080",
        "ok": false,
        "l4_ok": true,
        "l7_ok": false,
        "http_status": 0,
        "latency_ms": 0,
        "error": "L7 probe timeout"
      }
    ]
  }
  ```

### Tool 4: `extension_get_settings`
- **Description:** Read the extension's current non-secret configuration and privacy toggle states (excluding `api_token`).
- **Parameters:** None (`{}`).
- **Output (JSON string):**
  ```json
  {
    "active_proxy_id": "vproxy_pac_default",
    "allow_cookie_extraction": true,
    "allow_cdp_debugger": true,
    "notify_enabled": true,
    "site_rules": {},
    "request_headers": { "enabled": false, "rules": [] },
    "traffic_analysis": { "enabled": false, "upstreams": [], "rules": [] }
  }
  ```

### Tool 5: `extension_update_settings`
- **Description:** Update allowed extension settings (`notify_enabled`, `site_rules`, `request_headers`). Sensitive security/privacy settings (`allow_cookie_extraction`, `allow_cdp_debugger`, `api_token`) are strictly rejected.
- **Parameters:**
  - `notify_enabled` (boolean, optional): Enable or disable desktop/badge notifications.
  - `site_rules` (object, optional): Per-host site rules map.
  - `request_headers` (object, optional): DeclarativeNetRequest header injection config (`{ enabled, rules }`).
- **Output (JSON string):**
  ```json
  {
    "success": true,
    "updated_keys": ["notify_enabled"]
  }
  ```

---

## 4. Acceptance Criteria (BDD)

### SPEC-MCP-001: List and Switch Proxy Profiles via MCP
- **Given** `proxy_profiles` in `chrome.storage.local` contains `direct`, `system`, and `vproxy_pac_default`
- **When** The agent calls `proxy_list_profiles` and then `proxy_switch_profile` with `profile_id: "direct"`
- **Then** `proxy_list_profiles` returns all profiles with `active_proxy_id`, and `proxy_switch_profile` applies the `direct` profile via `applyProxyConfig` and persists `active_proxy_id: "direct"`.

### SPEC-MCP-002: Reject Unknown Proxy Profile ID
- **Given** `profile_id: "non_existent"` is passed to `proxy_switch_profile`
- **When** The extension handles `PROXY_SWITCH_PROFILE`
- **Then** It returns an error without mutating `active_proxy_id` or `chrome.proxy.settings`.

### SPEC-MCP-003: Two-Stage Google Status Upstream Probing via MCP
- **Given** Two upstreams are configured or passed in `upstreams`, where one completes both L4 proxy handshake and L7 `probe_url` (`https://www.google.com/generate_204`) returning HTTP 204, and another accepts L4 TCP but fails L7 (or times out)
- **When** The agent calls `proxy_probe_upstreams`
- **Then** The response marks only the L7-verified upstream as `ok: true` with its real end-to-end `latency_ms` and `http_status: 204`, marks the fake-alive/broken upstream as `ok: false` (`l7_ok: false`), and `pac_proxy_string` places verified live nodes first sorted by `latency_ms` ascending.

### SPEC-MCP-004: Read Settings Without Secret Leakage
- **Given** `chrome.storage.local` contains `api_token`, `allow_cookie_extraction`, `notify_enabled`, `site_rules`, and `request_headers`
- **When** The agent calls `extension_get_settings`
- **Then** The response includes the configuration fields and NEVER contains `api_token`.

### SPEC-MCP-005: Guarded Settings Update Rejects Sensitive Toggles
- **Given** An agent calls `extension_update_settings` attempting to set `allow_cookie_extraction`, `allow_cdp_debugger`, or `api_token`
- **When** The bridge or extension validates the update payload
- **Then** The request is rejected with a security policy error and no storage keys are modified.

# Module Spec: Best Upstream Indicator & Dynamic PAC Refresh

- **Module Name:** `upstream-best-selection`
- **Scope:** Native Bridge (`main.go` `/api/upstreams/best`), Background Service Worker (`frontend/src/background/proxy.ts`, `frontend/src/background/index.ts`), and ProxyManager UI (`frontend/src/components/ProxyManager/index.tsx`)
- **Status:** APPROVED

---

## 1. Background & Problem Statement

Currently, `main.go` probes multiple upstreams via Google status (`https://www.google.com/generate_204`) when serving `/proxy.pac`, but:
1. `frontend/src/background/proxy.ts` fetches `/proxy.pac` once when applying a PAC profile and stores it as a static inline `data` script in `chrome.proxy.settings`. If the active upstream becomes unreachable later, Chrome never re-fetches `/proxy.pac` unless the user manually re-applies the profile.
2. The extension UI (`ProxyManager`) does not show which upstream node is currently selected as `best`. Per user preference, the UI should stay minimal and **only display the `best` upstream** (no per-node latency numbers).

---

## 2. Architecture & Invariants

1. **Bridge Endpoint (`GET /api/upstreams/best`):**
   - `main.go` exposes `GET http://127.0.0.1:26888/api/upstreams/best` (with optional `?refresh=1` to bypass the 15s cache).
   - Reads `~/.vproxy/config.json` `upstreams`, runs the two-stage Google status probe (`probeAllUpstreamsWithURL`), and returns JSON:
     ```json
     {
       "best": "socks5://192.168.50.31:1080",
       "best_host": "192.168.50.31:1080",
       "ok": true
     }
     ```
   - If no upstream passes L7 Google status, `ok` is `false`, `best` is `""`, and `best_host` is `""`.
   - **No latency fields** are required in the UI display.
2. **Minimalist UI (`ProxyManager`):**
   - On `vproxy` PAC profile cards (`profile.isVproxy && profile.mode === "pac_script"`), display a single compact badge: `best: <best_host>` when `ok: true`, or `best: unavailable` when `ok: false` (omitted if Bridge is unreachable).
   - Clicking `🔄 vproxy Sync` triggers both `vproxy_sync` and a forced `GET /api/upstreams/best?refresh=1`, updating the `best` badge and re-applying the active PAC profile if it is currently active.
3. **Automatic PAC Refresh:**
   - When the active profile is a bridge PAC profile (`pac_script` pointing to `127.0.0.1:26888/proxy.pac`), `background` schedules a periodic refresh (every 1 minute via `chrome.alarms` or `setInterval` fallback) that re-fetches `/proxy.pac` and re-applies `chrome.proxy.settings` only if the `best` upstream or PAC text changed (avoiding redundant `chrome.proxy.settings.set` calls and log spam).

---

## 3. Acceptance Criteria (BDD)

### SPEC-BEST-001: Bridge `/api/upstreams/best` Returns Best Upstream Only
- **Given** `~/.vproxy/config.json` has multiple upstreams and one passes two-stage Google status probe with lowest RTT
- **When** `GET /api/upstreams/best` is requested
- **Then** It returns HTTP 200 JSON with `best`, `best_host`, and `ok: true` for the winning upstream.

### SPEC-BEST-002: All Upstreams Unreachable State
- **Given** All configured upstreams fail two-stage Google status probe
- **When** `GET /api/upstreams/best` is requested
- **Then** It returns HTTP 200 JSON with `ok: false`, `best: ""`, `best_host: ""`.

### SPEC-BEST-003: UI Displays Only `best` Badge Without Latency
- **Given** `ProxyManager` receives `{ ok: true, best_host: "192.168.50.31:1080" }`
- **When** Rendering the `vproxy` PAC profile card
- **Then** It renders `best: 192.168.50.31:1080` without displaying any millisecond latency numbers.

### SPEC-BEST-004: Conditional PAC Re-Apply on Change
- **Given** The active profile is `vproxy_pac_default` and the periodic refresh fetches `/proxy.pac`
- **When** The fetched PAC script is identical to the last applied script
- **Then** `chrome.proxy.settings.set` is NOT called again; when the PAC script changes (e.g. `best` upstream switched), it is re-applied automatically.

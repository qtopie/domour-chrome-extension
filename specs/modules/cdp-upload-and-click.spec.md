# Module Spec: CDP File Upload & Trusted Mouse Click Hardening

- **Module Name:** `cdp-upload-and-click`
- **Scope:** Native Bridge (`main.go`, `main_test.go`) and Extension Background Automation (`frontend/src/background/automation.ts`)
- **Status:** APPROVED

---

## 1. Background & Problem Statement

The local workspace adds `browser_upload_file` (`UPLOAD_FILE` via CDP `DOM.setFileInputFiles`) and upgrades `CLICK_ELEMENT` to dispatch trusted mouse events via CDP `Input.dispatchMouseEvent`.

Because `DOM.setFileInputFiles` can bind arbitrary local filesystem paths to `<input type="file">` elements without a native file picker, it introduces a **local file exfiltration risk** if invoked on untrusted pages or via prompt injection. In addition, the current local draft lacks:
1. Host-side path validation and sensitive-path blocking in `main.go`.
2. `site_rules.inject` enforcement for `UPLOAD_FILE` and `CLICK_ELEMENT` (and aligned action names in `injectionActions`).
3. `isRestrictedUrl` pre-check and concurrent badge reference counting in `withCdpDebugger`.
4. Audit logging (`appendLog`) and `<input type="file">` node verification for `UPLOAD_FILE`.

---

## 2. Architecture & Invariants

### 2.1 Host-Side File Path Validation (`main.go`)
1. `validateUploadFilePath(filePath string) (string, error)` validates `file_path` before dispatching `UPLOAD_FILE` to the extension:
   - Must be non-empty and an absolute path (`filepath.IsAbs`).
   - Resolves symlinks (`filepath.EvalSymlinks`, falling back to `filepath.Clean` if `EvalSymlinks` fails before `os.Stat` error reporting) so symlinked sensitive files cannot bypass path checks.
   - Target must exist and be a regular file (`os.Stat` -> `info.Mode().IsRegular()`). Directories, sockets, and devices are rejected.
   - Rejects sensitive paths/segments (case-insensitive segment/basename match):
     - Sensitive path segments: `.ssh`, `.gnupg`, `.aws`, `.kube`, `.docker`, `.azure`, `.config/gcloud`, `/etc/shadow`, `/etc/passwd`, `/etc/sudoers`, `/proc`, `/sys`
     - Sensitive basenames: `.env`, `.env.local`, `.env.production`, `.netrc`, `.npmrc`, `.pypirc`, `id_rsa`, `id_ed25519`, `credentials`, `secrets.json`
2. `browser_upload_file` MCP schema description is aligned to singular `file_path` (`"Set a local file on a <input type=\"file\"> element matching the CSS selector via Chrome DevTools Protocol (CDP)."`).

### 2.2 Extension-Side Guards & `withCdpDebugger` (`automation.ts`)
1. **Site Rules Guard (`injectionActions`):**
   - `injectionActions` includes `"OPEN_AND_AUTOMATE"`, `"CLICK_ELEMENT"`, `"UPLOAD_FILE"`, `"TYPE_TEXT"`, `"FILL_FORM"`, `"SELECT_OPTION"`, `"PRESS_KEY"`, `"HOVER_ELEMENT"`, `"DOM_SNAPSHOT"`, `"EVALUATE_JS"` (plus legacy aliases if any), so `site_rules.inject === false` blocks `UPLOAD_FILE` and `CLICK_ELEMENT` on restricted hosts.
2. **Restricted URL Pre-Check (`withCdpDebugger`):**
   - Rejects `isRestrictedUrl(url)` immediately with `"Blocked: Cannot attach CDP debugger to restricted browser URL."` before `findOrCreateTab`.
3. **Concurrent Badge Reference Counting:**
   - Maintain `activeCdpSessions` counter in `automation.ts`. Call `setSensitiveActionBadge(true, "CDP")` on `0 -> 1` and `setSensitiveActionBadge(false)` only when `activeCdpSessions` decrements back to `0`.
4. **`UPLOAD_FILE` Validation & Audit Log:**
   - Use `DOM.describeNode` on `qRes.nodeId` to verify the matched element is an `<input>` with `type="file"` (case-insensitive) before calling `DOM.setFileInputFiles`.
   - Call `appendLog` on both successful file attachment and blocked/failed attempts (logging URL, selector, and file basename).
5. **`CLICK_ELEMENT` Trusted Click:**
   - Keep `allow_cdp_debugger === false` fallback to `runDomScript`.
   - When `allow_cdp_debugger !== false`, use `withCdpDebugger` + `Runtime.evaluate` + `Input.dispatchMouseEvent` (`mouseMoved`, `mousePressed`, `mouseReleased`).

---

## 3. Acceptance Criteria (BDD)

### SPEC-UPLOAD-001: Reject Non-Absolute, Non-Regular, or Sensitive Local Paths
- **Given** `validateUploadFilePath` is called with a relative path, a directory path, or a sensitive path (e.g. `~/.ssh/id_rsa`, `/etc/passwd`, `/app/.env`)
- **When** `browser_upload_file` processes the argument in `main.go`
- **Then** It returns a descriptive error and does NOT dispatch `UPLOAD_FILE` to the browser extension.

### SPEC-UPLOAD-002: Allow Valid Regular Non-Sensitive Files
- **Given** `validateUploadFilePath` is called with an existing temporary regular file (e.g. `/tmp/report.pdf` or test fixture `.txt`)
- **When** `browser_upload_file` validates the path
- **Then** It returns the cleaned/resolved path with `nil` error.

### SPEC-UPLOAD-003: Site Rule & Restricted URL Enforcement
- **Given** `site_rules` disables `inject` for `example.com`, OR target `url` starts with `chrome://`
- **When** `executeAutomationJob` receives `UPLOAD_FILE` or `CLICK_ELEMENT`
- **Then** It blocks execution and responds with an `"error"` status without attaching `chrome.debugger`.

### SPEC-UPLOAD-004: File Input Node Verification & Audit Logging
- **Given** `UPLOAD_FILE` matches a non-file element (e.g. `<div>` or `<input type="text">`)
- **When** `DOM.describeNode` inspects the resolved `nodeId`
- **Then** It throws an error indicating the element is not an `<input type="file">`, detaches the debugger, and records an audit log entry.

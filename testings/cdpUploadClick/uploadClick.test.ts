import test from "node:test";
import assert from "node:assert/strict";
import {
  isInjectionAction,
  isRestrictedAutomationUrl,
  isValidFileInputNode,
  createCdpSessionTracker,
} from "../../frontend/src/types/cdpUploadClick.ts";

test("SPEC-UPLOAD-003: isInjectionAction and isRestrictedAutomationUrl guard UPLOAD_FILE and CLICK_ELEMENT", () => {
  assert.equal(isInjectionAction("UPLOAD_FILE"), true);
  assert.equal(isInjectionAction("CLICK_ELEMENT"), true);
  assert.equal(isInjectionAction("TYPE_TEXT"), true);
  assert.equal(isInjectionAction("EVALUATE_JS"), true);
  assert.equal(isInjectionAction("PROXY_LIST_PROFILES"), false);

  assert.equal(isRestrictedAutomationUrl("chrome://settings"), true);
  assert.equal(isRestrictedAutomationUrl("edge://extensions"), true);
  assert.equal(isRestrictedAutomationUrl("chrome-extension://abc/index.html"), true);
  assert.equal(isRestrictedAutomationUrl("https://example.com/upload"), false);
});

test("SPEC-UPLOAD-004: isValidFileInputNode and createCdpSessionTracker enforce file input check and badge refcount", () => {
  assert.equal(
    isValidFileInputNode({ nodeName: "INPUT", attributes: ["id", "file", "type", "file"] }),
    true
  );
  assert.equal(
    isValidFileInputNode({ nodeName: "input", attributes: ["type", "FILE"] }),
    true
  );
  assert.equal(
    isValidFileInputNode({ nodeName: "INPUT", attributes: ["type", "text"] }),
    false
  );
  assert.equal(
    isValidFileInputNode({ nodeName: "DIV", attributes: ["class", "dropzone"] }),
    false
  );
  assert.equal(isValidFileInputNode(null), false);

  const events: string[] = [];
  const tracker = createCdpSessionTracker(
    () => events.push("on"),
    () => events.push("off")
  );
  tracker.acquire();
  tracker.acquire();
  tracker.release();
  assert.deepEqual(events, ["on"]);
  tracker.release();
  assert.deepEqual(events, ["on", "off"]);
  tracker.release();
  assert.deepEqual(events, ["on", "off"]);
});

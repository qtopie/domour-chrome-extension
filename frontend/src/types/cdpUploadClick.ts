export const INJECTION_ACTIONS = new Set([
  "OPEN_AND_AUTOMATE",
  "CLICK_ELEMENT",
  "UPLOAD_FILE",
  "TYPE_TEXT",
  "FILL_FORM",
  "SELECT_OPTION",
  "PRESS_KEY",
  "HOVER_ELEMENT",
  "DOM_SNAPSHOT",
  "EVALUATE_JS",
  // Legacy aliases kept for backwards compatibility
  "CLICK",
  "TYPE",
  "FILL",
  "SELECT",
  "PRESS",
  "HOVER",
  "SNAPSHOT",
]);

export function isInjectionAction(action: string): boolean {
  return INJECTION_ACTIONS.has(action);
}

export const RESTRICTED_AUTOMATION_URL_PREFIXES = [
  "chrome-extension://",
  "chrome://",
  "chrome-untrusted://",
  "edge://",
  "about:",
  "devtools://",
  "view-source:",
  "https://chrome.google.com/webstore",
  "https://microsoftedge.microsoft.com/addons",
];

export function isRestrictedAutomationUrl(targetUrl: string): boolean {
  return RESTRICTED_AUTOMATION_URL_PREFIXES.some((prefix) =>
    targetUrl.startsWith(prefix)
  );
}

export interface DescribedDomNode {
  nodeName?: string;
  attributes?: string[];
}

export function isValidFileInputNode(
  node: DescribedDomNode | null | undefined
): boolean {
  if (!node || typeof node.nodeName !== "string") {
    return false;
  }
  if (node.nodeName.toUpperCase() !== "INPUT") {
    return false;
  }
  const attrs = Array.isArray(node.attributes) ? node.attributes : [];
  for (let i = 0; i + 1 < attrs.length; i += 2) {
    if (
      String(attrs[i]).toLowerCase() === "type" &&
      String(attrs[i + 1]).toLowerCase() === "file"
    ) {
      return true;
    }
  }
  return false;
}

export interface CdpSessionTracker {
  acquire: () => void;
  release: () => void;
  count: () => number;
}

export function createCdpSessionTracker(
  onActivate: () => void,
  onDeactivate: () => void
): CdpSessionTracker {
  let activeCount = 0;
  return {
    acquire() {
      activeCount += 1;
      if (activeCount === 1) {
        onActivate();
      }
    },
    release() {
      if (activeCount <= 0) {
        activeCount = 0;
        return;
      }
      activeCount -= 1;
      if (activeCount === 0) {
        onDeactivate();
      }
    },
    count() {
      return activeCount;
    },
  };
}

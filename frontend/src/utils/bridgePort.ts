export const PROD_EXTENSION_ID = "ndbhggifgbebojmidnoenkfpiiknkggc";
export const EDGE_DEV_EXTENSION_ID = "aabmgfmibdaooldioiblchkfaoffmjki";

export function getBridgePort(): number {
  if (
    typeof chrome !== "undefined" &&
    chrome.runtime &&
    chrome.runtime.id === EDGE_DEV_EXTENSION_ID
  ) {
    return 26889;
  }
  return 26888;
}

export function getBridgeBaseUrl(host: "127.0.0.1" | "localhost" = "127.0.0.1"): string {
  return `http://${host}:${getBridgePort()}`;
}

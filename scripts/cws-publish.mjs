#!/usr/bin/env node
/**
 * Chrome Web Store upload & publish CLI (zero external dependencies, Node 18+).
 *
 * Required environment variables:
 *   CWS_EXTENSION_ID   Chrome Web Store item ID
 *   CWS_CLIENT_ID      Google Cloud OAuth2 Client ID
 *   CWS_CLIENT_SECRET  Google Cloud OAuth2 Client Secret
 *   CWS_REFRESH_TOKEN  OAuth2 Refresh Token (scope: https://www.googleapis.com/auth/chromewebstore)
 *
 * Usage:
 *   node scripts/cws-publish.mjs [--zip path/to/ext.zip] [--upload-only] [--target default|trustedTesters]
 *   node scripts/cws-publish.mjs --auth-url
 */

import fs from "node:fs";
import path from "node:path";

const args = process.argv.slice(2);

function getArg(flag, fallback = undefined) {
  const idx = args.indexOf(flag);
  if (idx !== -1 && idx + 1 < args.length) return args[idx + 1];
  return fallback;
}

if (args.includes("--help") || args.includes("-h")) {
  console.log(`Chrome Web Store Publish CLI

Usage:
  node scripts/cws-publish.mjs [options]

Options:
  --zip <path>        Path to extension zip (default: domour-chrome-extension.zip)
  --upload-only       Upload draft package without submitting for review
  --target <target>   Publish target: default | trustedTesters (default: default)
  --auth-url          Print OAuth2 authorization URL using CWS_CLIENT_ID
  -h, --help          Show this help
`);
  process.exit(0);
}

if (args.includes("--auth-url")) {
  const clientId = process.env.CWS_CLIENT_ID || "<YOUR_CLIENT_ID>";
  const redirectUri = encodeURIComponent("http://localhost:8080");
  const scope = encodeURIComponent("https://www.googleapis.com/auth/chromewebstore");
  const url =
    `https://accounts.google.com/o/oauth2/v2/auth?response_type=code` +
    `&client_id=${encodeURIComponent(clientId)}` +
    `&redirect_uri=${redirectUri}` +
    `&scope=${scope}` +
    `&access_type=offline&prompt=consent`;
  console.log("Open this URL in a browser to authorize and obtain the 'code' param:\n");
  console.log(url);
  console.log("\nThen exchange the code for a refresh_token:");
  console.log(
    `curl -s -X POST https://oauth2.googleapis.com/token \\\n` +
      `  -d client_id="${clientId}" \\\n` +
      `  -d client_secret="<YOUR_CLIENT_SECRET>" \\\n` +
      `  -d code="<AUTH_CODE>" \\\n` +
      `  -d grant_type=authorization_code \\\n` +
      `  -d redirect_uri="http://localhost:8080"`
  );
  process.exit(0);
}

const DEFAULT_EXTENSION_ID = "ndbhggifgbebojmidnoenkfpiiknkggc";
const CWS_EXTENSION_ID = process.env.CWS_EXTENSION_ID || DEFAULT_EXTENSION_ID;
const { CWS_CLIENT_ID, CWS_CLIENT_SECRET, CWS_REFRESH_TOKEN } = process.env;
const missing = ["CWS_CLIENT_ID", "CWS_CLIENT_SECRET", "CWS_REFRESH_TOKEN"].filter(
  (k) => !process.env[k]
);
if (missing.length > 0) {
  console.error(`Missing required environment variables: ${missing.join(", ")}`);
  process.exit(1);
}

const zipPath = path.resolve(getArg("--zip", "domour-chrome-extension.zip"));
if (!fs.existsSync(zipPath)) {
  console.error(`Extension zip not found: ${zipPath}`);
  process.exit(1);
}

const uploadOnly = args.includes("--upload-only");
const publishTarget = getArg("--target", "default");

async function getAccessToken() {
  const body = new URLSearchParams({
    client_id: CWS_CLIENT_ID,
    client_secret: CWS_CLIENT_SECRET,
    refresh_token: CWS_REFRESH_TOKEN,
    grant_type: "refresh_token",
  });
  const res = await fetch("https://oauth2.googleapis.com/token", {
    method: "POST",
    headers: { "Content-Type": "application/x-www-form-urlencoded" },
    body,
  });
  const data = await res.json();
  if (!res.ok || !data.access_token) {
    throw new Error(`Failed to obtain OAuth access_token: ${JSON.stringify(data)}`);
  }
  return data.access_token;
}

function isIdempotentCwsError(payload) {
  const text = JSON.stringify(payload || {}).toLowerCase();
  return (
    text.includes("item_pending_review") ||
    text.includes("pending review") ||
    text.includes("cannot upload when item is in review") ||
    text.includes("version number must be larger") ||
    text.includes("must be greater than") ||
    text.includes("already exists") ||
    text.includes("already published")
  );
}

function logNotice(msg) {
  if (process.env.GITHUB_ACTIONS === "true") {
    console.log(`::warning::${msg}`);
  } else {
    console.log(`[CWS] Notice: ${msg}`);
  }
}

async function uploadPackage(accessToken) {
  const zipBytes = fs.readFileSync(zipPath);
  const url = `https://www.googleapis.com/upload/chromewebstore/v1.1/items/${CWS_EXTENSION_ID}`;
  const res = await fetch(url, {
    method: "PUT",
    headers: {
      Authorization: `Bearer ${accessToken}`,
      "x-goog-api-version": "2",
      "Content-Type": "application/zip",
    },
    body: zipBytes,
  });
  const data = await res.json();
  if (!res.ok || data.uploadState === "FAILURE") {
    if (isIdempotentCwsError(data)) {
      logNotice(`Skipping CWS upload (already uploaded or pending review): ${JSON.stringify(data)}`);
      return { skipped: true, data };
    }
    throw new Error(`Upload failed: ${JSON.stringify(data)}`);
  }
  return data;
}

async function publishPackage(accessToken) {
  const url = `https://www.googleapis.com/chromewebstore/v1.1/items/${CWS_EXTENSION_ID}/publish?publishTarget=${encodeURIComponent(publishTarget)}`;
  const res = await fetch(url, {
    method: "POST",
    headers: {
      Authorization: `Bearer ${accessToken}`,
      "x-goog-api-version": "2",
      "Content-Length": "0",
    },
  });
  const data = await res.json();
  if (!res.ok || (Array.isArray(data.status) && !data.status.includes("OK"))) {
    if (isIdempotentCwsError(data)) {
      logNotice(`Skipping CWS publish (already published or pending review): ${JSON.stringify(data)}`);
      return { skipped: true, data };
    }
    throw new Error(`Publish failed: ${JSON.stringify(data)}`);
  }
  return data;
}

(async () => {
  console.log(`[CWS] Authenticating for extension ${CWS_EXTENSION_ID}...`);
  const token = await getAccessToken();

  console.log(`[CWS] Uploading ${zipPath}...`);
  const uploadRes = await uploadPackage(token);
  if (uploadRes.skipped) {
    return;
  }
  console.log(`[CWS] Upload result:`, JSON.stringify(uploadRes));

  if (uploadOnly) {
    console.log("[CWS] --upload-only set; skipping publish.");
    return;
  }

  console.log(`[CWS] Submitting for review (target=${publishTarget})...`);
  const publishRes = await publishPackage(token);
  if (publishRes.skipped) {
    return;
  }
  console.log(`[CWS] Publish result:`, JSON.stringify(publishRes));
})().catch((err) => {
  console.error(`[CWS] Error:`, err.message || err);
  process.exit(1);
});

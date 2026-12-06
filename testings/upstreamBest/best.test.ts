import test from "node:test";
import assert from "node:assert/strict";
import {
  formatBestUpstreamBadge,
  hasPacContentChanged,
} from "../../frontend/src/types/upstreamBest.ts";

test("SPEC-BEST-003: formatBestUpstreamBadge shows only best host without latency", () => {
  assert.equal(
    formatBestUpstreamBadge({ ok: true, best: "socks5://192.168.50.31:1080", best_host: "192.168.50.31:1080" }),
    "best: 192.168.50.31:1080"
  );
  assert.equal(
    formatBestUpstreamBadge({ ok: false, best: "", best_host: "" }),
    "best: unavailable"
  );
  assert.equal(formatBestUpstreamBadge(null), null);
});

test("SPEC-BEST-004: hasPacContentChanged detects PAC text changes accurately", () => {
  assert.equal(hasPacContentChanged("abc", "abc"), false);
  assert.equal(hasPacContentChanged("abc", "def"), true);
  assert.equal(hasPacContentChanged(null, "abc"), true);
  assert.equal(hasPacContentChanged("abc", ""), false);
});

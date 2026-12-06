# Mapped Tests: Best Upstream Indicator & Dynamic PAC Refresh

Mapping between `specs/modules/upstream-best-selection.spec.md` scenarios and implementation verification.

## Scenarios
- `SPEC-BEST-001`: Bridge `/api/upstreams/best` Returns Best Upstream Only
  - Test / Verification: `main_test.go::TestBestUpstreamEndpoint` verifies `GET /api/upstreams/best` returns `{ ok: true, best, best_host }` for the winning upstream without latency fields.
- `SPEC-BEST-002`: All Upstreams Unreachable State
  - Test / Verification: `main_test.go::TestBestUpstreamEndpointAllDead` verifies `GET /api/upstreams/best` returns `{ ok: false, best: "", best_host: "" }` when all upstreams fail L7 Google status.
- `SPEC-BEST-003`: UI Displays Only `best` Badge Without Latency
  - Test / Verification: `testings/upstreamBest/best.test.ts` verifies `formatBestUpstreamBadge` formats `best: <best_host>` or `best: unavailable` without any latency numbers.
- `SPEC-BEST-004`: Conditional PAC Re-Apply on Change
  - Test / Verification: `testings/upstreamBest/best.test.ts` verifies `hasPacContentChanged` skips re-apply when PAC text is unchanged and triggers re-apply when PAC text changes.

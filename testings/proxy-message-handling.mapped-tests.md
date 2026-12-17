# Mapped Tests: Background Message Handling & Site Rules Bypass

- **Spec:** `specs/modules/proxy-message-handling.spec.md`
- **Test File:** `testings/proxyMessageHandling/siteRuleBypass.test.ts`

| Spec ID | Test Case | Coverage |
|---------|-----------|----------|
| `SPEC-PROXY-MSG-009` | `collectSiteRuleBypassHosts` | Extracts `global.bypassProxy` and `perHost[*].bypassProxy === true` hosts |
| `SPEC-PROXY-MSG-009` | `buildFixedServersBypassList` | Merges `DEFAULT_LAN_BYPASS`, custom bypasses, and `site_rules` bypass hosts (with `*.` subdomain wildcard), filtering `<-loopback>`/`<local>` |
| `SPEC-PROXY-MSG-009` | `wrapPacWithBypass` | Evaluates wrapped PAC in `node:vm`: returns `DIRECT` for `site_rules` hosts, subdomains, and LAN/localhost, while delegating external hosts |

# Mapped Tests: `cdp-upload-and-click`

Mapping from `specs/modules/cdp-upload-and-click.spec.md` BDD scenarios to automated test cases:

| Spec ID | Test File | Test Function / Case | Status |
|---|---|---|---|
| `SPEC-UPLOAD-001` | `main_test.go` | `TestValidateUploadFilePathRejectsUnsafe` | Passing |
| `SPEC-UPLOAD-002` | `main_test.go` | `TestValidateUploadFilePathAllowsRegularFile` | Passing |
| `SPEC-UPLOAD-003` | `testings/cdpUploadClick/uploadClick.test.ts` | `SPEC-UPLOAD-003: isInjectionAction and isRestrictedAutomationUrl guard UPLOAD_FILE and CLICK_ELEMENT` | Passing |
| `SPEC-UPLOAD-004` | `testings/cdpUploadClick/uploadClick.test.ts` | `SPEC-UPLOAD-004: isValidFileInputNode and createCdpSessionTracker enforce file input check and badge refcount` | Passing |

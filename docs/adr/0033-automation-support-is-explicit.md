# Automation support is explicit

The Dashboard and scripts share `/api/v1`, but accepting an Admin Token answers who may call an operation, not whether scripts can rely on it across Releases. Classify each method and path as part of the Automation API, Dashboard-only or explicitly unsupported, so operators can rely on all intended automation workflows without freezing Dashboard internals or weakening session-only safeguards.

The published OpenAPI document and behavioral guarantees define compatibility throughout v1.x. Deprecation alone never permits a breaking change within v1.x; only an urgent security fix with no compatible alternative may do so, with explicit maintainer approval, a security notice and migration guidance.

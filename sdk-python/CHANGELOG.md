# Changelog

All notable changes to **apip-sdk-core** will be documented here.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).
This project uses [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

---

## [Unreleased]

### Added

- Caller context for agent identity: `CallerContext` and `ActorInfo` on
  `AuthContext.caller`. The caller holds the subject's id and issuer, the subject and actor
  types with their sources, the delegation chain, `delegation_depth`, `external_in_chain`,
  `trust_tier` and `key_manager`, and works out `acting_type`, `agent`, `user`,
  `external_actor` and `delegation` as properties. The closed value sets are enums
  (`CallerType`, `TypeSource`, `LookupOutcome`, `Delegation`; `str` subclasses, so comparing
  with `"agent"` still works). `resolve_caller` returns a copy of the caller of the newest
  authenticated layer that carries one (`caller_layer`): a later layer without a caller, such
  as api-key-auth, does not hide it. Filled by `jwt-auth`, `mcp-auth` and
  `opaque-token-auth` and carried across the Python bridge; `None` for auth policies that do
  not set it. The gateway runtime that sends it needs this release (`apip-sdk-core~=0.3.0`).
- `SharedContext.resolved_operation` — the canonical protocol operation the request
  resolved to, for an API kind whose operation cannot be read off the route
  (`operation_path` is identical for every operation on a multiplexed endpoint).
- `SharedContext.resolution_attributes` — the protocol-derived request facts the
  route's resolver captured while identifying that operation, so a policy does not
  re-parse the request body and a request-header-phase policy can read a body-sourced
  value at all.

Both are empty for every API kind released before Agent, so existing policies are
unaffected.
- `FaultCode.PROVIDER_STREAM_FAILED` (`960002`) — a provider ending a streamed
  response with a failure after it began, such as an error event or exception frame.
  Shared by every policy that translates a provider stream.
- `FaultCode.NO_MODEL_AVAILABLE` (`960003`) — a model-routing policy with no model
  left to send the request to.
- `FaultCode.INVALID_REQUEST_HEADER` (`960004`) — a request header a policy needed and
  could not use: missing, malformed, or contradicting the body.
- `FaultCode.INVALID_REQUEST_URI` (`960005`) — a request path or query string a policy
  needed and could not use.

---

## [0.1.0] — 2026-04-23

### Added

- Initial release of the `apip-sdk-core` Python SDK.
- `policy.v1alpha2` contract — a Python mirror of the Go `sdk/core/policy/v1alpha2` package.
- **Policy interfaces**: `Policy`, `RequestHeaderPolicy`, `RequestPolicy`,
  `ResponseHeaderPolicy`, `ResponsePolicy`, `StreamingRequestPolicy`,
  `StreamingResponsePolicy`.
- **Action types**: `UpstreamRequestHeaderModifications`,
  `UpstreamRequestModifications`, `DownstreamResponseHeaderModifications`,
  `DownstreamResponseModifications`, `ImmediateResponse`, `ForwardRequestChunk`,
  `ForwardResponseChunk`, `TerminateResponseChunk`.
- **Context types**: `RequestHeaderContext`, `RequestContext`,
  `ResponseHeaderContext`, `ResponseContext`, `RequestStreamContext`,
  `ResponseStreamContext`, `SharedContext`, `AuthContext`, `ExecutionContext`,
  `PolicyMetadata`.
- **Value types**: `Headers` (case-insensitive, read-only, multi-value),
  `Body`, `StreamBody`, `ProcessingMode`, `HeaderProcessingMode`,
  `BodyProcessingMode`, `ExecutionPhase`.
- `py.typed` marker for full PEP 561 type-checker support.
- Top-level re-exports so `from apip_sdk_core import RequestPolicy` works
  without importing the versioned subpackage.
- `__version__` attribute on the root package.
- Zero runtime dependencies — standard library only.
- Python 3.10–3.13 support.
- Apache 2.0 licence.

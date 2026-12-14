module github.com/wso2/api-platform/gateway/system-policies/model

go 1.26.5

// Pinned to the version the policy engine itself requires, never ahead of it.
// The gateway builder compiles this module into the engine's plugin registry,
// so a higher requirement here would raise the engine's own SDK version as a
// side effect of adding a policy.
//
// v0.5.0 is the version the policy engine requires, and the first sdk/core
// release with ImmediateResponse.Fault, which the answers this policy writes
// describe themselves with. Fault codes newer than it are spelled in format.go.
require github.com/wso2/api-platform/sdk/core v0.5.0

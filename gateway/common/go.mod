module github.com/wso2/api-platform/gateway/common

go 1.26.11

// go-redis is kept at the gateway-controller's version: both gateway processes share one
// counter store, and the policy engine build resolves a newer one from the bundled policies.
require github.com/redis/go-redis/v9 v9.17.3

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/dgryski/go-rendezvous v0.0.0-20200823014737-9f7001d12a5f // indirect
)

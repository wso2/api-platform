---
paths:
  - "**/*.go"
---

# Rule: Go Network Service Hardening (Timeouts, Limits, Resilience)

Go code standing up an HTTP or gRPC server (management, admin, metrics), a poll loop against a shared control plane (EventHub, Platform API), or a bounded worker pool (Python/gRPC executors, `ext_proc`). Directive numbers are cited from code; keep them stable.

1. **Explicit HTTP timeouts and size ceilings.** Never bare `http.ListenAndServe`. Build `http.Server{ReadTimeout, WriteTimeout, IdleTimeout, MaxHeaderBytes}` from config with non-zero defaults, and wrap bodies in `http.MaxBytesReader`. Plaintext `ListenAndServe` and `ListenAndServeTLS` are both normal, config-selected modes. Plaintext is not a dev-only opt-out.
2. **Bound every gRPC server.** Set `grpc.MaxRecvMsgSize`, `grpc.MaxSendMsgSize` and `grpc.MaxConcurrentStreams` on every `grpc.NewServer`, including internal xDS/control-plane servers.
3. **Bound the queue in front of a bounded pool.** Cap pending work and reject immediately once it's full (gRPC `RESOURCE_EXHAUSTED`, HTTP `503`). Workers running semi-trusted logic also get per-process memory/CPU limits (`setrlimit`). That limit is per process, so use a short-lived sandboxed process when a hard per-request budget is needed.
4. **Jitter shared-upstream polls.** A poll loop replicated across instances waits a random jitter *before* each fetch, so simultaneous restarts don't stampede. Validate `interval > 0` and that `interval/2 > 0` before using `rand.N`.
5. **Chained timeouts.** An outer timeout sits modestly above the inner one it wraps (e.g. `ext_proc` message timeout over the policy chain), never many multiples looser.
6. **A remote control plane can't kill the process.** A "permanent failure" from a peer moves the client to a degraded/backoff state shown on a local health endpoint. `os.Exit` is reserved for conditions verified locally at startup (GO-AUTH-011).

# Reference YAML — upstream policies, and every failover parameter

**Not deployed by `demo.sh`.** These are here to read, not to run.

| file | shows |
|---|---|
| `01-proxy-same-vendor.yaml` | per-attempt policies on a proxy, including on the **primary** entry |
| `02-proxy-cross-vendor.yaml` | different shaping per vendor — the case that earns them |
| `03-provider-no-upstream-policies.yaml` | counter-example: an `LlmProvider` cannot carry them |
| `04-all-parameters.yaml` | **every** `model-failover` parameter, annotated with its default |
| `05-restapi-failover-no-upstream-policies.yaml` | a `RestApi` fails over — and cannot carry them either |

Upstream policies run **once per upstream attempt**, and only on attempts routed to
that provider — including a failover retry that lands there. They are the place for
work that must differ between attempts; operation policies cannot do it, because the
proxy does not re-run that chain on a retry.

## Where they go

| kind | field | supported |
|---|---|---|
| `LlmProxy` | `providers[].policies` | **yes** — on any entry, primary included |
| `LlmProvider` | `upstream.policies` | **no** — see `03-provider-no-upstream-policies.yaml` |
| `RestApi` | `upstream.main.policies`, `upstream.sandbox.policies` | **no** — see `05-restapi-failover-no-upstream-policies.yaml` |
| any kind | `upstreamDefinitions[].policies` | **no**, and not yet required — see below |

FR-036 asks for upstream policies on every kind that has an upstream. One of the three
is built. On the other two the controller does compile a per-attempt chain for every
resolved target, but it holds exactly one policy — the controller's own per-attempt
`model-failover` instance — and the same list for every target, so there is nothing an
author can feed it (T113).

**The three fields FR-036 names are each the API's PRIMARY upstream.** A failover
fallback on a non-proxy kind does not resolve through them: it names an
`upstreamDefinitions[]` entry, which carries no `policies` (nor `auth`, nor
`transformer`). Building FR-036 exactly as written would give the primary attempt an
authoring surface and leave every fallback attempt without one — the case the
requirement exists for. The last row is the gap that closes it.

**Failover itself is NOT limited this way.** It works on all three kinds; applicability
is decided by whether a target resolves, not by a list of permitted kinds. Only the
authoring of per-attempt policies is proxy-only.

## The generated order, per provider cluster

```
1  your policies        (this list)
2  that provider's transformer      ← appended by the gateway
3  that provider's credential       ← appended by the gateway, always last
```

Two consequences worth knowing:

- **A policy here never observes the credential.** It is appended after you, so there
  is nothing yet to read. The order is the gateway's, not the author's.
- **A policy here sees the request in the proxy's INBOUND shape**, not the provider's
  — the transformer runs after you. If you need to touch the vendor-specific payload,
  you are in the wrong position.

## Two rules

- **Never list `model-failover` here.** It is attached once, in `operationPolicies` or
  at the API level, and the gateway installs whatever per-attempt half it needs. A
  policy in this list runs *after* the attempt's target is chosen, so failover could
  not steer from this position anyway.
- **On a proxy with exactly one provider and no failover**, these run on the ordinary
  request chain instead, and the reserved `wso2.attempt` namespace is absent — there
  is one attempt and one possible target, so the two placements say the same thing and
  the cheaper one is used.

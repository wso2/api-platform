# Caller identity on LLM proxy and LLM provider traffic (parked)

**Status.** Parked, 12 December 2026. Not part of this increment (spec N11). This note records what was found, so the question can be picked up later without redoing the investigation.

## The question

When an agent calls an LLM through the gateway (an LLM proxy, which forwards to an LLM provider), can the gateway tell whether an agent or a person is calling, which agent it is, and for which user? Can metrics, analytics and `caller.*` conditions use that?

Running example: the Travel Assistant agent calls the gateway's LLM proxy to plan Alice's trip.

```
Travel Assistant ──API key──► LLM proxy ──loopback + proxy's own key──► LLM provider ──► OpenAI
                               api-key-auth                              api-key-auth
                               knows: application "Travel Assistant"     knows: the proxy only
```

## What the platform does today

1. **API key is the only security option for LLM proxies and providers.** The Platform API `SecurityConfig` has one property, `apiKey` (`platform-api/resources/openapi.yaml:10802-10812`). Its description mentions OAuth2, but no OAuth2 property exists.
2. **An API key identifies an application, not a caller.** `api-key-auth` sets an authenticated layer with `ApplicationID`, `ApplicationName`, the key's operations and a key fingerprint, and no subject and no caller (`gateway-controllers/policies/api-key-auth/apikey.go:265-277`). So `caller.*` is `unknown` (spec N5, §3.2.4).
3. **The key record holds little else.** `common/apikey/store.go:32-65`: key id and names, API id, application id and name, operations, status, created and expiry times, `CreatedBy` (the person who created the key, not the caller), source, issuer portal, allowed gateways. Only the application id and name reach the request.
4. **An application is the API Platform's own record, not an IdP client.** The `applications` table (`platform-api/internal/database/schema.sqlite.sql:50-65`) has no client id, issuer or key manager. Applications are created in AI Workspace, through the Platform API, or copied from the API Portal by webhook (`platform-api/internal/webhook/handlers_application.go:30-50`). Its `type` allows only `genai` (`platform-api/resources/openapi.yaml:10372-10377`), which says the application uses an LLM, not that it is an agent.
5. **The provider hop loses the original caller.** A proxy reaches its provider over an internal loopback upstream (`gateway/gateway-controller/pkg/utils/llm_transformer.go:119`, marker policy at `:1044`), authenticated with the proxy's own key.
6. **Per-application reporting and limits already exist.** Analytics records tokens, model and cost per call against the application, and the per-consumer token, cost and request limits are keyed by application.
7. **`jwt-auth` can be added only by hand**, as a global policy or under Guardrails & Policies. No product flow offers it on LLM routes.

## Conclusion

With today's data the gateway cannot tell an agent from a person on LLM traffic, and should not try:

- Nothing marks an application as an agent, and nothing records who creates applications for what purpose.
- One key serves every caller that holds it (an agent, a backend, a script, a developer testing), so a per-request distinction does not exist.
- An API key has no "acting for" concept, so the user is never known.

A label derived from this would be a guess, and policies and reports would trust it. `unknown` is the honest value, and protections written to fail safe (`caller.ActingType != 'user'`) already cover these requests.

"Agent or user" also matters less here than on ordinary APIs: an LLM proxy is almost always called by a program. The question that matters is "which application", and per-application reporting and limits already answer it.

## What would change this

Either needs a product decision; neither is a gateway fix.

| Option | Gives | Needs | Limits |
|---|---|---|---|
| An `agent` application type, carried with the key to the gateway; `api-key-auth` builds a caller (`ActingType = agent`, `Agent = application id`) | Per-agent `caller.*` conditions, metrics and analytics on LLM routes, with no change for the customer's agent | Platform API type value, key snapshot field, controller to policy-engine plumbing, `api-key-auth` change | Self-declared, not verified. Never gives the user. The agent's id is the platform's, not its IdP id, unless an application can be linked to an IdP agent id |
| OAuth or JWT as an LLM security option (`jwt-auth` or `opaque-token-auth` on LLM routes) | Verified agent and user, the same caller context as other APIs | A security option in the Platform API and AI Workspace, and agents that can send IdP access tokens as their bearer credential | Agent frameworks send the credential as `Authorization: Bearer`; whether customers' agents can obtain IdP tokens for it is unverified |

Related open point for either option: whether the provider hop should carry the original caller, or the proxy's view is enough (analytics already reports the proxy hop).

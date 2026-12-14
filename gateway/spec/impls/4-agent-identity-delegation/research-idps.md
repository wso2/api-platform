# How IdPs represent AI agents and delegation in tokens and introspection (Dec 2026)

Research date: 2026-12-10. Every external claim carries a URL plus a short quote. Earlier internal notes were used as a starting point and verified here, not trusted. Where this file contradicts them, the row is marked **CONTRADICTS PRIOR**.

**ThunderID source pin:**
- `github.com/asgardeo/thunder` now redirects to `github.com/thunder-id/thunderid`.
- Main is at **`a3767f976e1b089cbb6f71171b0dbde18bed489b`** (2026-12-10 07:43 UTC).
- Below, `TID` = `https://github.com/thunder-id/thunderid/blob/a3767f976e1b089cbb6f71171b0dbde18bed489b/`.
- Latest pre-release: v2.0.0-m2 (2026-11-27); latest stable: v1.1.1 (2026-11-18).

**WSO2 IS source pins:**
- `OAUTH` = `https://github.com/wso2-extensions/identity-inbound-auth-oauth/blob/b3b56f2535cdb9d9391aab647e0cea6ec942032e/components/`
- `TX` = `https://github.com/wso2-extensions/identity-oauth2-grant-token-exchange/blob/5cb329bcec5485ca757a922f6dd146614a052ad0/component/org.wso2.carbon.identity.oauth2.grant.token.exchange/src/main/java/org/wso2/carbon/identity/oauth2/grant/token/exchange/TokenExchangeGrantHandler.java`
- `DOCS` = `https://github.com/wso2/docs-is/blob/37c8411eade641ac2ef7766e6397f9f727087435/en/includes/guides/agentic-ai/ai-agents/`
- The is.docs.wso2.com and Asgardeo doc URLs 301-redirect today, so the docs-is GitHub source is quoted instead.

WSO2 IS / Asgardeo and ThunderID put no type in `act` today; both teams have said they will add the actor's type to `act`, as Auth0 does. Column (d) records each IdP's agent API for reference; the gateway types callers from token claims only (`spec.md` D9).

---

## 0. Summary matrix

| IdP | (a) Agent / user / app marker | (b) RFC 8693 `act`, nested? Inside `act` | (c) Opaque + RFC 7662 introspection; what it returns for agents | (d) Agent lookup API | (e) CIBA / async | (f) AT `typ` | (h) Confidence |
|---|---|---|---|---|---|---|---|
| **ThunderID** (main a3767f9) | `sub_type` = `agent` \| `application`, on **client_credentials only** and removable. No `ent_type`, `sub_profile` or `aut`. | Yes, nested. `sub`, `iss` (external actor or exchange), nested `act`; **`sub_valid_until` since 2026-12-07** (PR #6734). No type. | **JWT only** (no opaque). `POST /oauth2/introspect` (client auth) returns `sub_type` and the full nested `act`. | `GET /agents/{id}`, permission `system:agent:view` | Yes: `POST /oauth2/bc-authorize` plus RFC 9396 RAR | `at+jwt` | High (source) |
| **Auth0** | `sub_profile` / `client_profile` (`user`, `ai_agent`, `service`, `browser_app`, `native_app`). Early Access, per-API opt-in. | Yes, nested (max 4 nested levels). Inside: `sub`, `sub_profile`, `client_id` (docs table also lists `iss`, `client_profile`, `cnf`; examples don't show them) | Custom-API ATs are **always JWT**. No RFC 7662 endpoint documented; opaque only for `/userinfo`. | `GET /api/v2/agents/{id}`, scope `read:agents` | Yes: CIBA / Async Authorization (GA), Guardian push | `JWT` (Auth0 profile) or `at+jwt` (RFC 9068 profile) | High |
| **WSO2 IS 7.2+ / Asgardeo** | `aut` = `AGENT` \| `APPLICATION` \| `APPLICATION_USER` on every JWT AT | Yes. `{sub}` on OBO; nested on token exchange (7.2.0.44+ / 7.3.0.18+). Only `sub` + inner `act`. | Opaque or JWT. `/oauth2/introspect` returns `aut` from the stored token type (**never `AGENT`**) and **no delegation `act`**. | SCIM2 `GET /t/{tenant}/scim2/Agents/{id}`, scope `internal_agent_mgt_view` | Yes. CIBA OBO with `actor_token` from 7.3.0 / Asgardeo. | `at+jwt` | High (source); medium for introspection |
| **Entra Agent ID** | `xms_sub_fct` / `xms_act_fct` contain `11` (agent identity) or `13` (agent's user account); `idtyp`. These are **optional claims**. | **No `act`.** Actor = `azp` / `appid`; no chain. | No RFC 7662 endpoint; JWT validated locally | Graph v1.0 `GET /servicePrincipals/{id}/microsoft.graph.agentIdentity`, `AgentIdentity.Read.All` | No CIBA found | `JWT` (always) | High for a/d/f; medium for b/c/e (absence) |
| **Okta** (AI Agents, XAA) | `sub_profile` at the top level and **`act.sub_profile: "ai_agent"`** | Yes, **nested per hop**. Each level has only `sub` and `sub_profile`. | `/oauth2/{asId}/v1/introspect`. Whether `act` comes back is undocumented. | `GET /workload-principals/api/v1/ai-agents/{agentId}`, `okta.aiAgents.readAdmin` (Beta) | Yes: CIBA, poll mode, Custom Authenticator | Not documented (sample header has no `typ`) | High for a/b/d/e; medium for c/f |
| **Keycloak** 26.8.x | None. An agent is a client with a service-account user. | Yes (preview, 26.8.0+): `{sub, client_id}`. Chains not documented. **Impersonation also emits `act`.** | Introspection `/token/introspect`. **`act` missing there until 26.8.1.** Lightweight ATs are still JWTs. | Admin REST `GET /admin/realms/{r}/clients/{uuid}` or `?clientId=`, role `view-clients` | Yes: CIBA, poll mode only | `JWT` default; `at+jwt` per client since 26.2 | High; medium for chains |

---

## 1. ThunderID (WSO2 Thunder)

| Q | Finding | Source (URL + quote) |
|---|---|---|
| (a) Marker | Top-level `sub_type`, values `agent` / `application`. Emitted **only** for `client_credentials` and **only** if `sub_type` is in the client's selected attributes. | `TID`backend/internal/oauth/oauth2/tokenservice/builder.go#L460: "set sub_type claim to the token if conditions are met. This is used to distinguish between an agent and an M2M application." … `if ctx.GrantType == string(providers.GrantTypeClientCredentials) && slices.Contains(clientConfigAttributeNames(ctx.OAuthApp), constants.ClaimSubType)`. `TID`backend/internal/oauth/oauth2/constants/constants.go: `SubTypeApp string = "application"` / `SubTypeAgent string = "agent"` |
| (a) Removable | Seeded on create; can be removed. | `TID`docs/content/guides/agents/authentication/agent-own-token.mdx L69: "`sub_type` is the one claim above that the **Tokens** tab can remove" |
| (a) Entity categories | Internal categories are `user` / `app` / `agent`. Note the token value is `application`, not `app`. | `TID`backend/pkg/thunderidengine/providers/constants.go#L264-L268: `EntityCategoryUser EntityCategory = "user"` … `EntityCategoryApp EntityCategory = "app"` … `EntityCategoryAgent EntityCategory = "agent"` |
| (a) Absent claims | Main has no `ent_type`, `sub_profile`, `client_profile` or `aut`. | `grep` over `backend/` at a3767f9 finds no match. |
| (b) `act` presence | Implicit OBO `act` is added on authorization_code, CIBA, device_code, refresh, jwt-bearer and token_exchange **when the client is an agent, or an app with `includeActClaim`**. | `TID`backend/pkg/thunderidengine/providers/oauth_client.go#L70-L75: "Agents always do; applications opt in." `return o.EntityCategory == EntityCategoryAgent \|\| (o.EntityCategory == EntityCategoryApp && o.IncludeActClaim)` |
| (b) `act` content | `sub`, `iss` (external IdP or actor-token issuer), nested `act`. **Plus `sub_valid_until` for the acting agent** when its lifespan is bounded. **CONTRADICTS PRIOR:** 05-thunder said PR #6734 was open; it **merged 2026-12-07**, so it is on main, not in 2.0.0-m2. | `TID`backend/internal/oauth/oauth2/tokenservice/builder.go#L567 `buildActorClaim`: `actClaim := map[string]interface{}{"sub": actorClaims.Sub}` … `actClaim["iss"] = iss` … `actClaim["act"] = actorClaims.NestedAct`. L487: `actClaim[constants.ClaimSubValidUntil] = end.Unix()`. PR: https://github.com/thunder-id/thunderid/pull/6734 ("Carry the acting agent's sub_valid_until in the act claim", mergedAt 2026-12-07T05:23:14Z) |
| (b) Type in `act` | **No.** Issue #7258 ("Carry the actor's sub_type in the act claim of on-behalf-of tokens") is still **OPEN** (updated 2026-12-07). | https://github.com/thunder-id/thunderid/issues/7258 |
| (b) Token exchange | Supported: `urn:ietf:params:oauth:grant-type:token-exchange`; the subject token must be `at+jwt`. | `TID`backend/pkg/thunderidengine/providers/constants.go L147; `TID`backend/internal/oauth/oauth2/granthandlers/token_exchange.go L206: "Enforce RFC 9068 on the subject token: one declared as an access token must carry the at+jwt typ" |
| (c) Opaque | **No opaque or reference access tokens**; JWT only. | `TID`backend/internal/oauth/oauth2/revocation/service.go L34-L37: "Our tokens are self-contained JWTs revoked by jti into a single deny-list … retained … as a forward-fit for a future opaque/reference-token model." |
| (c) Introspection | `POST /oauth2/introspect` behind client authentication. The response includes `sub_type` and `act` (nested, copied whole, so `act.sub_valid_until` too), plus `idp`, `cnf`, `auth_time` and `authorization_details`. Still **no actor type**. | `TID`backend/internal/oauth/oauth2/introspect/init.go#L67-L70: `handler := clientAuthMiddleware(...)` … `"POST /oauth2/introspect"`. `TID`backend/internal/oauth/oauth2/introspect/model.go#L27,L34: `SubType string \`json:"sub_type,omitempty"\`` … "Act carries the token's RFC 8693 actor claim, including any nested delegation chain." Docs `TID`docs/content/guides/protocols/oauth-oidc/token-introspection.mdx: "Base access decisions on `sub` and the outermost `act` only. Nested actors are a history trail and are informational (RFC 8693 Section 4.1)." |
| (d) Lookup | `GET /agents/{id}` (also `/agents/{id}/roles`, `/agents/{id}/groups`). Needs permission `system:agent:view` (`system` root satisfies it). | `TID`backend/internal/agent/init.go L161: `"GET /agents/{id}"`. `TID`backend/internal/system/security/permissions.go L673: `{"GET /agents/**", p.AgentView}`. control_plane_permissions.go L57: `AgentView: buildPermission(handle, "system", "agent", "view")` (joined with `:`) |
| (e) CIBA | Yes. `POST /oauth2/bc-authorize`, poll `grant_type=urn:openid:params:grant-type:ciba`. The token carries `act` for an agent client. RFC 9396 `authorization_details` is also supported. | `TID`docs/content/guides/protocols/oauth-oidc/backchannel-authentication.mdx L49: "Backchannel authentication endpoint \| `POST /oauth2/bc-authorize`"; L64: "The access token carries an `act` claim naming the client when that client is an agent, or an application with `includeActClaim` enabled" |
| (f) `typ` | `at+jwt` (RFC 9068). Refresh tokens use `rt+jwt`. | `TID`backend/internal/system/jose/jwt/constants.go: `TokenTypeAccessToken = "at+jwt"` |
| (g) Version | main a3767f9 (2026-12-10). The lab ran 2.0.0-m2, which predates the PR #6734 merge. | `gh release list -R thunder-id/thunderid` |
| (h) Confidence | **High** (read from source). | — |

---

## 2. Auth0 (Auth0 for AI Agents)

| Q | Finding | Source |
|---|---|---|
| (a) Marker | `sub_profile` and `client_profile`, values `user`, `ai_agent`, `service`, `browser_app`, `native_app`. These are space-separated, e.g. `client_profile: "service ai_agent"`. | https://auth0.com/docs/ai-agents-mcp/agent-as-principal/agent-identity-in-tokens: "`sub_profile` \| Entity type of the subject. Values: `user`, `ai_agent`, `service`, `browser_app`, `native_app`." / "Multiple space-separated values permitted (for example, `service ai_agent`)." |
| (a) Status / opt-in | **Early Access**, plus a per-API opt-in. | Same page: "The Agent as Principal feature is in Early Access. To participate, contact Auth0 Support." / "set `agent_subject_claims: 'auth0-v1'` on the target resource server. This is opt-in per resource server." (`PATCH /api/v2/resource-servers/{id}`) |
| (a) Agent IDs | `agt_` + 22 base58 characters, **unless `external_agent_id` is set**, which then appears in `sub` / `act.sub`. | https://auth0.com/docs/ai-agents-mcp/agent-as-principal/register-an-agent: "Format: `agt_` + 22 base58 characters." / "When set, the `external_agent_id` replaces `agent_id` wherever the agent's identity appears in issued tokens (`sub`, `act.sub`)" |
| (a) Where the agent appears | client_credentials: the agent is `sub`. User login through the agent: single `act`. OBO exchange: nested `act`. | agent-identity-in-tokens: "Client credentials flow: the agent is the subject." / "Standard login flow: … single-level `act` claim." |
| (b) `act` | Nested. The docs table says it contains `sub`, `iss`, `sub_profile`, `client_id`, `client_profile`, optional `cnf`, nested `act`, but **examples show only `sub`, `sub_profile`, `client_id`**, so don't rely on `act.iss`. | agent-identity-in-tokens: "`act` … Contains `sub`, `iss`, `sub_profile`, `client_id`, `client_profile`, and optionally `cnf` … and a nested `act`". Example `"act":{"sub":"agt_1a2b3c","sub_profile":"ai_agent","client_id":"agent-client-id","act":{"sub":"spa-client-id","sub_profile":"browser_app",…}}` |
| (b) Depth | Pages disagree in wording; in practice the exchange fails if the incoming token already has 4 nested levels. | agent-identity-in-tokens: "The maximum delegation depth is 5 hops or 4 nested `act` levels." https://auth0.com/docs/secure/call-apis-on-users-behalf/on-behalf-of-token-exchange: "The delegation chain is limited to five nested levels" |
| (b) Exchange | OBO Token Exchange (RFC 8693) and Custom Token Exchange. **Limits:** OBO only when the subject is a user; no refresh tokens; no `jwt_bearer` for agent-linked clients. | OBO page: "The On-Behalf-Of (OBO) Token Exchange (RFC 8693) enables middle-tier services…". agent-identity-in-tokens: "Token exchange currently supports OBO only when the subject of the incoming token is a user." / "Auth0 does not support the `jwt_bearer` grant … for agent-linked clients." |
| (c) Introspection | Custom-API ATs are JWTs; opaque is for `/userinfo` only. **No RFC 7662 endpoint is documented** (an absence, not a statement). | https://auth0.com/docs/secure/tokens/access-tokens: "access tokens issued for any custom API … follow the JWT standard" / "opaque tokens can be used with the `/userinfo` endpoint" |
| (d) Lookup | `GET /api/v2/agents/{id}`, scope `read:agents`. | https://auth0.com/docs/api/management/v2/agents/get-agent: "Insufficient scope; expected any of: read:agents." |
| (e) CIBA / async | Auth0 for AI Agents is GA (2025-11-19): Token Vault, Asynchronous Authorization (CIBA, Guardian push by default), FGA. Cross App Access is EA. | https://auth0.com/blog/auth0-for-ai-agents-generally-available/: "comprises four features … User Authentication, Token Vault, Asynchronous Authorization, and FGA for RAG." CIBA docs: "By default, Auth0 uses and recommends Guardian push notifications for CIBA flows." https://auth0.com/docs/ai-agents-mcp/cross-app-access: "The Cross App Access (XAA) feature is in Early Access." |
| (f) `typ` | `JWT` (Auth0 profile) or `at+jwt` (RFC 9068 profile). Agent claims work with both. | https://auth0.com/docs/secure/tokens/access-tokens/access-token-profiles: "`type` \| `at+jwt` \| `JWT`" |
| (g) Date | The doc pages carry no date; GA blog 2025-11-19; fetched 2026-12-10. | — |
| (h) Confidence | High. Medium for `act.iss` / `act.client_profile`. | — |

---

## 3. WSO2 Identity Server 7.2+ / Asgardeo

| Q | Finding | Source |
|---|---|---|
| (a) Marker | `aut` on **every** JWT access token: `APPLICATION` / `APPLICATION_USER`, overridden to `AGENT` when the subject is in the AGENT user store. | `OAUTH`org.wso2.carbon.identity.oauth.common/src/main/java/org/wso2/carbon/identity/oauth/common/OAuthConstants.java#L250-L251: `AUTHORIZED_USER_TYPE = "aut"`. `OAUTH`org.wso2.carbon.identity.oauth/src/main/java/org/wso2/carbon/identity/oauth2/token/JWTTokenIssuer.java#L927-L928: `jwtClaimsSetBuilder.claim(OAuthConstants.AUTHORIZED_USER_TYPE, getAuthorizedUserType(...))`. `OAUTH`.../oauth2/token/handlers/claims/AgentAccessTokenClaimProvider.java#L43-L46: `…getUserStoreDomain())) { additionalClaims.put(AUT, AGENT);` |
| (a) Docs | `aut` is source-only; no doc page describes it. | — |
| (b) `act` | OBO: `requested_actor` on `/authorize`, `actor_token` on `/token`. `act` = `{sub}` only. | AgentAccessTokenClaimProvider.java#L47-L51: `additionalClaims.put(ACT, Collections.singletonMap(SUB, context.getRequestedActor()));`. `DOCS`agent-authentication.md#L169: "including the `requested_actor` parameter (which identifies the AI agent)" |
| (b) Nested | Token exchange with `actor_token` nests the chain and does not repeat the same actor. Gated at 7.2.0.44+ / 7.3.0.18+ (U2 only; not in 7.2.0 or 7.3.0 GA). | AgentAccessTokenClaimProvider.java#L80-L86: `actClaim.put(SUB, actorSubject.toString()); if (existingActClaim instanceof Map) { actClaim.put(ACT, existingActClaim);`. `TX`#L587-L591: "Only add a new delegation level when the actor differs from the current top of the chain." `DOCS`agent-authentication.md#L250-L258: "available from update level 7.3.0.18 onwards" / "update level 7.2.0.44 onwards" |
| (b) Only agents act | **Inference:** on the OBO path, IS writes `act` only from `requested_actor`. On the exchange path, the actor is whoever holds the actor_token (which must be a JWT). | `DOCS`token-exchange-for-agents.md#L54: "rejects opaque actor tokens" |
| (c) Introspection | `/oauth2/introspect`. **`aut` comes from the stored token type, so introspection never says `AGENT`. `act` is returned only for impersonation, as a flat string; the agent delegation `act` is not returned.** **CONTRADICTS PRIOR** (idps.yaml implied the JWT and introspection views are equivalent; opaque-token-auth for IS cannot see agents). | `OAUTH`org.wso2.carbon.identity.oauth/src/main/java/org/wso2/carbon/identity/oauth2/validators/TokenValidationHandler.java#L709-L711: `introResp.setAut(accessTokenDO.getTokenType());`. `OAUTH`org.wso2.carbon.identity.oauth.endpoint/.../introspection/OAuth2IntrospectionEndpoint.java#L151-L154: `getProperties().get(IMPERSONATING_ACTOR) … setAct(...toString())` |
| (d) Lookup | SCIM2 Agents: `GET https://{server}/t/{tenant}/scim2/Agents/{agentId}`, scope `internal_agent_mgt_view` (org variant: `internal_org_agent_mgt_view`). | https://github.com/wso2/docs-is/blob/master/en/identity-server/7.2.0/docs/apis/restapis/scim2-agents.yaml: "Scope(Permission) required: `internal_agent_mgt_view`" |
| (e) CIBA | CIBA OBO with `actor_token` is in 7.3.0 / next / Asgardeo only (not 7.2). The token carries `"act": {"sub": "<agent>"}`. | `DOCS`agent-authentication.md#L200-L212: "including its `actor_token` alongside standard CIBA parameters". `OAUTH`.../endpoint/ciba/OAuth2CibaEndpoint.java#L154-L158: "Validate actor_token and store actor subject for OBO delegation." |
| (f) `typ` | `at+jwt` | JWTTokenIssuer.java#L115: `DEFAULT_TYP_HEADER_VALUE = "at+jwt"` |
| (g) Version | IS 7.2.0 GA 2025-10-24; 7.3.0 GA 2026-05-13; oauth main 2026-12-08. | product-is releases |
| (h) Confidence | High for the token side; medium for introspection (read from source, not tested). | — |

---

## 4. Microsoft Entra Agent ID

**Note, 2026-12-12.** [Agent token claims](https://learn.microsoft.com/en-us/entra/agent-id/agent-token-claims) lists `11` in `xms_act_fct` for app-only (autonomous) tokens too, where `xms_sub_fct` also holds `11`; delegated tokens are told apart by `idtyp = user`, and an agent's user account by `13` in `xms_sub_fct`. Entra's optional-claims reference says `idtyp` is emitted only in app-only tokens unless the `idtyp` optional claim is added with `include_user_token`.

| Q | Finding | Source |
|---|---|---|
| (a) Marker | `xms_sub_fct` (subject) and `xms_act_fct` (actor) hold space-separated odd values in any order. **Only `11` (AgentIdentity) and `13` (AgentIDUser) are documented.** The sample's `3` and `9` are undefined. `xms_tnt_fct` describes the tenant. | https://learn.microsoft.com/en-us/entra/agent-id/agent-token-claims (updated 2026-12-08): "The valid values are always odd numbers starting from 1." / "`11` \| AgentIdentity" / "`13` \| AgentIDUser" / "Don't assume any order of the values in these claims." / "The `xms_sub_fct` and `xms_act_fct` claims are used to describe facts about the subject (`sub`) and the actor (`azp` or `appid`)" |
| (a) `idtyp`, blueprint | `idtyp` = `user` / `app`. `xms_par_app_azp` = the blueprint; don't authorize on it. `xms_idrel` (`7` = service principal) is also present. | Same page: "Values are `user`, `app`." / "It isn't recommended to use the parent application ID for authorization decisions" |
| (a) Optional claims | **The facet claims are optional claims.** They come by default for Graph; a custom API must add them under `optionalClaims.accessToken`. Issue #3882 is **CLOSED** (2026-07-17) as a docs problem. **CONTRADICTS PRIOR** (idps.yaml called it an open issue and a "may need turning on"). | https://github.com/AzureAD/microsoft-identity-web/issues/3882: "these are optional claims, and you'd set them on the RP / resource / web API. Graph has these configured" |
| (b) `act` | **None.** The actor is `azp` / `appid`; no chains. (Based on absence in the claims reference.) | https://learn.microsoft.com/en-us/entra/identity-platform/access-token-claims-reference (no `act`); agent-token-claims: "Authorized party / actor. The application ID of the agent identity." |
| (c) Introspection | No RFC 7662 endpoint: the discovery document has no `introspection_endpoint`. JWT validated locally. | access-token-claims-reference: "Access tokens are JSON web tokens (JWT)." |
| (d) Lookup | `GET https://graph.microsoft.com/v1.0/servicePrincipals/{id}/microsoft.graph.agentIdentity`. Least privilege: `AgentIdentity.Read.All`. Returns `agentIdentityBlueprintId`. **CONTRADICTS PRIOR** where it said beta / `/agentIdentities`. | https://learn.microsoft.com/en-us/graph/api/agentidentity-get: "GET /servicePrincipals/{id}/microsoft.graph.agentIdentity" |
| (e) CIBA | Not supported; no `backchannel_authentication_endpoint` in discovery. No agent-specific async approval found. | Unverified absence. |
| (f) `typ` | Always `JWT` | access-token-claims-reference: "`typ` \| String - always `JWT`" |
| (g) Status | The claims page has no Preview banner (updated 2026-12-08). 05-thunder said "Preview, 2026-11-19"; idps.yaml said GA. No explicit GA statement was found. | https://learn.microsoft.com/en-us/entra/agent-id/what-are-agent-identities: "Agent ID is available for all Microsoft Entra customers" |
| (h) Confidence | High for a/d/f; medium for b/c/e. | — |

---

## 5. Okta (Okta for AI Agents, Cross App Access, ID-JAG)

**Note, 2026-12-12.** `act.sub_profile` can hold several words: Okta's [Secure a Tines AI agent](https://developer.okta.com/docs/guides/ai-agent-secure-tines/main/) guide shows `"ai_agent web_app"`. Match `ai_agent` as a word, not as the whole value.

| Q | Finding | Source |
|---|---|---|
| (a) Marker | **`act.sub_profile: "ai_agent"`** on the access token, with top-level `sub_profile` (e.g. `service`). **CONTRADICTS PRIOR**: idps.yaml says "nothing says agent" and needs a custom `client_type` claim; 05-thunder says "unverified". | https://developer.okta.com/docs/guides/ai-agent-token-exchange/ (source: okta-developer-docs `…/authserver/exchange-idjag-for-token.md`, 2026-09-30): `"sub_profile": "service", "act": {"sub": "{aiAgentPrincipalId}", "sub_profile": "ai_agent"}`. https://developer.okta.com/docs/guides/xaa-validate-id-jag/: "the `act.sub_profile` claim describes the actor profile, for example `ai_agent`, `service`, or `web_app`." |
| (b) `act` / chains | **Nested per hop.** Each level has `sub` and `sub_profile` only (no `iss`, no `client_id`). The docs disagree whether `act.sub` is the agent principal ID or a client ID. **CONTRADICTS PRIOR** ("chains not documented"). | `…/agent-to-agent/exchange-idjag-for-token2.md`: `"act":{"sub":"{agent2ClientId}","sub_profile":"ai_agent","act":{"sub":"{agent1ClientId}","sub_profile":"ai_agent","act":{…"sub_profile":"service"}}}` / "an agent-to-agent flow nests an additional `act` claim for each agent in the delegation chain." |
| (b) Flow | Leg 1: org AS token exchange with `requested_token_type=urn:ietf:params:oauth:token-type:id-jag`. Leg 2: the ID-JAG goes to the custom AS with the `jwt-bearer` grant. ID-JAG header `typ: oauth-id-jag+jwt`, 5-minute lifetime. | xaa-validate-id-jag: "Verify that the type header claim contains `oauth-id-jag+jwt`." |
| (c) Introspection | `POST /oauth2/{authServerId}/v1/introspect`. Documented fields: active, aud, client_id, exp, iat, iss, jti, nbf, scope, sub, token_type, uid, username, cnf (additionalProperties allowed). Whether `act` / `sub_profile` come back: **unverified**. | https://developer.okta.com/docs/guides/validate-access-tokens/: "returns a simple JSON response with a Boolean `active` property." |
| (d) Lookup | `GET /workload-principals/api/v1/ai-agents/{agentId}` (IDs `wlp…`), scope `okta.aiAgents.readAdmin`, **Beta**. | https://developer.okta.com/docs/api/secures-ai/openapi/secures-ai-workload-principals/tags/agentregistration/other/getaiagent: "This API, which is available as a Beta release, is only available if you're subscribed to Okta for AI Agents." |
| (e) CIBA | Yes, poll mode, through an Okta **Custom Authenticator** (Devices SDK). Okta Verify is not mentioned. | https://developer.okta.com/docs/guides/configure-ciba/: "Supported value: `poll`." |
| (f) `typ` | Not documented; the sample header is `{alg, kid}` only. `application/okta-internal-at+jwt` is **unverified**. | https://developer.okta.com/docs/api/openapi/okta-oauth/guides/overview/ |
| (g) Status | GA 2026-04-30. | https://www.okta.com/blog/ai/okta-for-ai-agents-general-availability/: "Okta for AI Agents is now Generally Available" |
| (h) Confidence | High for a/b/d/e; medium for c/f. | — |

---

## 6. Keycloak

| Q | Finding | Source |
|---|---|---|
| (a) Marker | None. An agent is a client with a service-account user. | https://www.keycloak.org/docs/latest/server_admin/: "A client's service account is a user account with username service-account-CLIENT_ID" |
| (b) `act` | Delegation was experimental in 26.7 and is **preview in 26.8.0** (2026-10-01). Flags `token-exchange-delegation,parameterized-scopes`, FGAP v2. Consent scope `delegation:client:<id>` leads to `may_act`; the exchange then gives `act` = `{sub, client_id}`. No chains documented. | https://www.keycloak.org/securing-apps/token-exchange: "Keycloak implements delegation, through the `may_act` and `act` claims." / `--features=token-exchange-delegation,parameterized-scopes`. 26.8.0 notes: "Token exchange delegation support status is now preview." |
| (b) Caveat | **Impersonation tokens also carry `act` (always on) since 26.8.0**, so `act` does not mean agent. Issue #52691 (actor-validation bypass) is fixed in 26.8.0. | https://www.keycloak.org/2026/10/keycloak-2680-released: "tokens issued from impersonation sessions now include the `act` (actor) claim" … "The claim is always present and cannot be disabled." |
| (c) Introspection | `/realms/{r}/protocol/openid-connect/token/introspect`, confidential clients only. **Before 26.8.1, introspection left out `act` for delegated tokens** (#53029). Lightweight ATs are still signed JWTs. | 26.8.1 notes: "Token introspection omits act claim for token-exchange delegation tokens". 24.0 notes: "lightweight access token is still JWT signed by the realm key" |
| (d) Lookup | `GET /admin/realms/{r}/clients/{uuid}` or `?clientId=`; `realm-management` role `view-clients` / `query-clients`. | https://www.keycloak.org/docs-api/latest/rest-api/ |
| (e) CIBA | `/realms/{r}/protocol/openid-connect/ext/ciba/auth`. Poll mode only; needs an Authentication Channel Provider. | server_admin: "Keycloak only supports "poll"." |
| (f) `typ` | `JWT` by default; `at+jwt` with a per-client option since 26.2. **CONTRADICTS PRIOR** (idps.yaml hard-codes `JWT`). | 26.2.0 notes: "If enabled, access tokens will get header type `at+jwt` … Otherwise, the access token header type will be `JWT`." |
| (g) Version | 26.8.0 (2026-10-01), 26.8.1 (2026-10-13), 26.8.2 (2026-11-05). | keycloak.org release posts |
| (h) Confidence | High; medium for chains and payload `typ`. | — |

---

## 7. Standards status (Dec 2026)

| Item | Status | Quote / note |
|---|---|---|
| **RFC 8693 §4.1** | RFC, Jan 2020 | https://www.rfc-editor.org/rfc/rfc8693#section-4.1: "For the purpose of applying access control policy, the consumer of a token MUST only consider the token's top-level claims and the party identified as the current actor by the "act" claim. Prior actors identified by any nested "act" claims are informational only and are not to be considered in access control decisions." **Correction to the brief:** the MUST is phrased as "MUST only consider", not "MUST NOT be used". §4.1 also says: "non-identity claims (e.g., "exp", "nbf", and "aud") are not meaningful when used within an "act" claim". |
| RFC 8693 §4.4 `may_act` | — | "makes a statement that one party is authorized to become the actor and act on behalf of another party." |
| draft-oauth-ai-agents-on-behalf-of-user | -02, 2025-08-26, individual, **expired** | Authors are from **WSO2** (Senarath, Dissanayaka), not Microsoft. "introduces the requested_actor parameter … and the actor_token parameter". https://datatracker.ietf.org/doc/draft-oauth-ai-agents-on-behalf-of-user/ |
| draft-mcguinness-oauth-actor-profile | -02, 2026-11-26, individual | "profiles the act claim … requires issuer-scoped actor identifiers, and can carry the sub_profile claim". Auth0 cites -00. https://datatracker.ietf.org/doc/draft-mcguinness-oauth-actor-profile/ |
| draft-mora-oauth-entity-profiles | -02, 2026-10-16, individual | "sub_profile: Describes the entity represented by the subject (sub) Claim … (e.g., user, service, AI agent)"; value `ai_agent`. https://datatracker.ietf.org/doc/draft-mora-oauth-entity-profiles/ |
| draft-ietf-oauth-identity-assertion-authz-grant (ID-JAG) | -06, 2026-10-30/31, OAuth WG | "act: OPTIONAL - Actor claim as defined in Section 4.1 of [RFC8693]." https://datatracker.ietf.org/doc/draft-ietf-oauth-identity-assertion-authz-grant/ |
| draft-ietf-oauth-transaction-tokens | -11, 2026-07-30, OAuth WG, "WG Consensus: Waiting for Write-Up" (IESG milestone Dec 2026) | https://datatracker.ietf.org/doc/draft-ietf-oauth-transaction-tokens/ |
| draft-klrc-aiagent-auth | Replaced by **draft-ietf-wimse-aims** (-01, 2026-11-02, WIMSE WG) | https://datatracker.ietf.org/doc/draft-ietf-wimse-aims/ |
| Other agent OAuth drafts | All individual: araut-…-transaction-tokens-for-agents-03, mishra-oauth-agent-grants-02, niyikiza-…-attenuating-agent-tokens-02, chen-oauth-agent-revocation-01, song-…-collaborate-authz-02 | datatracker |
| RFC 9068 | Proposed Standard | The RS "MUST verify that the "typ" header value is "at+jwt" or "application/at+jwt" and reject tokens carrying any other value." (This is only reasonable for IdPs that use the profile; Entra and default Auth0 don't.) |
| RFC 9728 (PRM) | Proposed Standard, Apr 2025 | `WWW-Authenticate: Bearer resource_metadata="https://resource.example.com/.well-known/oauth-protected-resource"` |

**MCP authorization spec.** Sources:
- https://modelcontextprotocol.io/specification/2025-06-18/basic/authorization
- https://modelcontextprotocol.io/specification/2025-11-25/basic/authorization
- the newer **2026-07-28 (latest)** version

| Requirement on the MCP server (resource server) | 2025-06-18 | 2025-11-25 | 2026-07-28 |
|---|---|---|---|
| PRM | "MCP servers **MUST** implement the OAuth 2.0 Protected Resource Metadata (RFC9728)" | same | same |
| Discovery | "**MUST** use the HTTP header `WWW-Authenticate` when returning a 401" | relaxed: "**MUST** implement one of the following discovery mechanisms" (header `resource_metadata` **or** the well-known URI) | same as 11-25 |
| Audience | "**MUST** validate that access tokens were issued specifically for them as the intended audience, according to RFC 8707 Section 2" | same | same |
| Other tokens | "MCP servers **MUST NOT** accept or transit any other tokens." | same | same |
| No passthrough | "The MCP server **MUST NOT** pass through the token it received from the MCP client." | same | same (security-considerations) |
| Client registration | DCR SHOULD | CIMD: "**SHOULD** support OAuth Client ID Metadata Documents" | DCR deprecated in favour of CIMD; AS SHOULD return `iss` in the authz response |

Raw MCP source: https://github.com/modelcontextprotocol/modelcontextprotocol/tree/8ac6f19d8ba53dde4860021ab9e7f3e1187f120f/docs/specification

---

## 8. Contradictions with the prior notes (action list)

| # | Prior note | Verified now | Impact |
|---|---|---|---|
| 1 | Okta: "nothing says agent"; needs a custom `client_type` claim; chains not documented (idps.yaml). 05-thunder: Okta `act.sub_profile` "unverified". | Okta emits **`act.sub_profile: ai_agent`** and **nested `act` per hop** in XAA access tokens. | Rewrite the Okta entry: use an actor rule on `act.sub_profile`, same as Auth0. Drop the custom-claim requirement for delegated tokens. |
| 2 | ThunderID PR #6734 `act.sub_valid_until` "open, not merged" (05-thunder). | **Merged 2026-12-07** on main (not in 2.0.0-m2). | `act` now has a non-identity member; parsers must tolerate it. Issue #7258 (`act.sub_type`) is still open. |
| 3 | WSO2 IS: introspection is implicitly equivalent to the JWT; "opaque goes to opaque-token-auth". | Introspection `aut` comes from the token type (**never `AGENT`**). The agent `act` is **not returned**; only impersonation `act` comes back, as a string. | For IS opaque tokens the gateway **cannot** detect agents or delegation. Require JWT for agent apps. |
| 4 | Entra #3882 "open"; facets "may need turning on". | Closed; facets are **optional claims**, configured under the API's `optionalClaims.accessToken`. Only 11 and 13 are documented. | Make it a hard admin step. Ignore unknown facet values. |
| 5 | Entra lookup `/beta/…` or `/agentIdentities`. | v1.0 `GET /servicePrincipals/{id}/microsoft.graph.agentIdentity`, `AgentIdentity.Read.All`. | Reference only (column (d)). |
| 6 | Keycloak `typ` always `JWT`. | `at+jwt` is available per client since 26.2. Impersonation also emits `act`. Introspection lacked `act` before 26.8.1. | Minimum version 26.8.1. `act` does not mean agent in Keycloak. |
| 7 | Auth0 `act` contains `iss`. | Examples show only `sub`, `sub_profile`, `client_id`. `external_agent_id` can replace `agt_`. | Don't key on `act.iss` or the `agt_` prefix. |
| 8 | draft-oauth-ai-agents-on-behalf-of-user attributed to Microsoft (task brief). | Authored by WSO2; expired. | Citation fix. |
| 9 | RFC 8693 "nested actors MUST NOT be used for access control" (task brief). | Actual text: "MUST only consider … the current actor … Prior actors … informational only". | Quote it exactly in the spec. |
| 10 | MCP latest = 2025-11-25. | **2026-07-28** is the latest. | Cite 2026-07-28 as well. |

Confirmed unchanged: ThunderID `sub_type` (client_credentials only, removable), `act` without a type, `act` also for `includeActClaim` apps, `at+jwt`, `GET /agents/{id}`, CIBA; WSO2 IS `aut` values, version gates and `at+jwt`; Auth0 EA plus the `agent_subject_claims: auth0-v1` opt-in; Entra `typ: JWT` and no `act`.

---

**Correction, 2026-12-10 (verified on ThunderID 2.0.0-m2).** The agent-read permission named above as
`system:agent:view` is issued as `org:agent:view` on ThunderID's built-in System resource server,
and only when the token request names `resource=<issuer>/mcp`. It covers agents in the client's own
organization unit only: `GET /agents/{id}` for an agent in another OU answers 403, even from a
parent OU. The calling token must also carry the `ouId` claim.

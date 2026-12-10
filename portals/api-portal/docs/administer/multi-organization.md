# Multi-Organization Mode

By default an API Portal instance serves exactly one organization — the one named by
`organization.handle` (see [Manage the Organization](manage-organizations.md)).
**Multi-organization mode** lets one portal serve every organization under its
`organization.portal_id` instead: each user works in the organization their identity provider (IDP) says they
belong to, and, if you allow it, an organization the portal hasn't seen before is
created the first time one of its users signs in.

Use it when one IDP (for example WSO2 Identity Server or Asgardeo with B2B
sub-organizations, or Keycloak with Organizations) holds many organizations and
you want a single portal deployment for all of them.

> Multi-organization mode needs `auth.mode = "idp"`. Local auth (the Platform API
> login) has no per-user organization claim to route by, so it stays single-organization
> even with the setting on — the portal logs a warning at startup if you combine them.

## Quick start

```toml
[api_portal.multi_organization]
enabled = true

[api_portal.auth]
mode = "idp"

[api_portal.auth.claim_mappings]
organization = "org_id"       # claim carrying the organization's stable id
org_name     = "org_name"     # optional: names a provisioned organization
org_handle   = "org_handle"   # optional: its URL handle, taken as-is

[api_portal.auth.idp]
# Required in this mode: the audience bearer tokens must be issued for (usually the
# client id). Several may be given, comma-separated or as an array.
audience = "<client id>"
```

Everything else about IDP authentication is configured exactly as for a single
organization — see [Authentication](authentication.md).

## Deployment requirements

- **The deployment owns its `portal_id`.** Every row the portal stores is keyed by
  `organization.portal_id`, and in this mode any instance may serve — and deliver
  webhooks for — any organization under it. Several instances may share a `portal_id`
  only as replicas of the same deployment, with identical configuration. Don't run any
  other portal, single-organization or multi-organization, with the same `portal_id`.
- **Other portals may share the database under their own `portal_id`.** A
  single-organization portal, or a second multi-organization portal, sees none of this
  portal's organizations, sessions or events, and this portal sees none of theirs. An
  IDP organization that signs in to two multi-organization portals is provisioned
  separately in each.
- **Replicas share `security.encryption_key`.** Webhook subscriber secrets are
  encrypted with it, and any replica may be the one that signs a delivery or encrypts a
  generated API key for a subscriber.
- **Provisioning needs verified TLS to the IDP.** See [Provisioning](#provisioning).
- **`auth.idp.audience` is required.** The portal refuses to start without it in this
  mode: otherwise a token the IDP issued to any other application would be accepted for
  every organization. Browser logins are unaffected — their tokens come from the
  portal's own code exchange.

At startup the portal logs that it is running in multi-organization mode and lists the
organizations it found under its `portal_id`, so you can check it is pointed at the
database and `portal_id` you meant. It
also logs an error for organizations that share an `idp_ref_id`: sign-ins to them are
refused as ambiguous until one is changed.

## How organizations are resolved

| Where | Single-organization mode | Multi-organization mode |
|---|---|---|
| Page URL `/api-portal/<handle>/...` | only `organization.handle`; anything else `404` | any existing organization with exactly that handle; unknown handles `404`. A URL never creates an organization. |
| Org claim of a session or bearer token | must name `organization.handle`'s organization | matched against organizations' `idp_ref_id`, **exactly** — never a handle or display name |
| `GET`/`PUT /organizations/{orgId}` | only the configured organization | only the **caller's own** organization |
| Public theme assets and API icons | the configured organization's | the organization whose page is being rendered |
| Webhook delivery | the configured organization's events | every organization's events |

A user's session belongs to one organization for its whole lifetime. Signed-in pages
(applications, subscriptions, API keys, settings) of any other organization return
`403`, and Settings is not shown there even to an administrator; public pages of every existing organization are open to anyone.

An org claim that is a list or a map (Keycloak Organizations can send either) is
accepted when it names exactly one organization and refused (`403`) when it names
several. An `idp_ref_id` shared by more than one organization is refused as ambiguous.

## Organization claims

This behaviour is fixed; there is no setting for it.

| Claim in the token | Single-organization mode | Multi-organization mode |
|---|---|---|
| The configured organization | allowed | allowed |
| Another existing organization | `403` | allowed, as that organization |
| An organization that doesn't exist yet | `403` | **provisioned**, then allowed |
| No organization claim | allowed, as the configured organization | allowed, as the configured organization |

A login without an organization claim is recorded in the session as the configured
organization, so every later check treats it exactly like a login that asserted it; a
bearer token without one is handled the same way. Either keeps its own roles or scopes.
A claim that names an organization is never redirected to the configured one.

> **Make sure every user's tokens carry the organization claim.** A user whose token
> comes without it lands in the configured organization with the roles their token
> carries, so an administrator of their own organization becomes an administrator of
> the configured one. That happens, for example, with a Keycloak client that has no
> organization mapper, or an Auth0 user who signs in without choosing an organization.
> Check too that `claim_mappings.organization` names the claim your IDP actually sends:
> a wrong name makes every token claimless.

## Provisioning

With `multi_organization.enabled = true`, a verified token whose org claim names no
known organization creates it, with the same
defaults as the configured organization gets on first start: a `default` view and
label, and (with `organization.auto_create_subscription_plans`) the default
subscription plans.

- `idp_ref_id` is the org claim's value, verbatim.
- The URL handle is the `claim_mappings.org_handle` claim, lowercased, when
  the token carries it and it is a usable handle (only `a-z 0-9 . _ -`, starting with a
  letter or digit, at most 128 characters, not reserved). The IDP's handle is never
  rewritten to fit: an unusable one is logged and ignored.
- Otherwise the handle is derived from the `claim_mappings.org_name` claim,
  or failing that from the org claim: lowercased, accents removed, anything outside
  `a-z 0-9 . _ -` collapsed to `-`, at most 48 characters.
- The display name is the organization-name claim, else the handle claim, else the org
  claim.
- If another organization already has that handle or display name, a short suffix
  derived from the claim is added (`acme-3f2a1c`, `Acme (3f2a1c)`).
- The handle and display name are set once, at provisioning. Renaming the organization
  in the IDP later doesn't change them.
- Concurrent first logins for the same new organization create it exactly once.
- There is no limit on how many organizations can be provisioned.

Provisioning is refused — the login or request gets `403`, and the reason is logged —
unless the claim arrived over verified TLS:

- **Browser logins:** `auth.idp.token_url` must be `https` (plain `http` is allowed
  only to `localhost`/loopback). The ID token comes straight from the token endpoint
  over that connection; it is also verified against `auth.idp.jwks_url`, as every
  login is.
- **Bearer tokens:** a pinned `auth.idp.certificate`, or `auth.idp.jwks_url` over
  `https` — and, when set, `auth.idp.jwks_url_template` over `https`
  too.
- Either way, `NODE_TLS_REJECT_UNAUTHORIZED=0` disables provisioning. To trust a
  self-signed IDP certificate, add it with `NODE_EXTRA_CA_CERTS` instead.

Existing organizations keep working when provisioning is refused.

## Signing in

Every login returns through the single `auth.idp.callback_url`. In multi-organization
mode:

- **The configured organization's login page sends no organization hint** to the IDP,
  so the IDP runs its own login and organization selection. This is how a user whose
  organization the portal hasn't seen yet signs in (their organization's own pages don't
  exist yet).
- **Any other organization's login page** sends that organization's `idp_ref_id` as the
  `org` authorization parameter. Only an IDP that accepts `org=<that id>` scopes the
  login by it. WSO2 IS 7.x doesn't for the `org_id` UUIDs used here (it expects
  `orgId=<uuid>`, or `org=<handle>`), so its users choose their organization on the IS
  login page instead; the organization check after login is the same either way.
- **`?org=<id>` on a login URL** overrides the hint — useful as a direct sign-in link
  for one organization: `/api-portal/default/views/default/login?org=<orgId>`.
- After login the user lands in **their own organization**: back on the page they came
  from if it belongs to it, otherwise on its default view.
- **Silent SSO** (`auth.idp.silent_sso`, on by default) sends the same hint as a login
  from the page being browsed. With an IDP that honours it a visitor is only signed in
  silently on *their own* organization's pages; with one that ignores it (WSO2 IS with
  `org_id` UUIDs, Keycloak, Auth0) they are signed in to their own organization wherever
  they browse — their session still only reaches their own organization's signed-in pages
  and data. Either way a silent sign-in leaves the visitor on the page they were
  reading, and it can provision the visitor's organization exactly as an explicit login
  would.
- Roles and groups are read from the access token first, then the ID token; a user
  with no display name shows `preferred_username`, `username` or `sub`.

## Bearer tokens

Bearer tokens on the REST API are verified exactly as in single-organization mode:
signed by the keys at `auth.idp.jwks_url` (or the pinned `auth.idp.certificate`),
issued by `auth.idp.issuer`, for `auth.idp.audience`. The organization is then the
one the token's organization claim names.

A token issued under an organization's *own* issuer — for example one obtained directly
from a WSO2 IS or Asgardeo sub-organization's token endpoint (`.../o/<orgId>/oauth2/token`)
— is rejected unless you describe those issuers, as below. The Platform API doesn't accept
such tokens. Browser sign-ins to every organization are unaffected: they go through the
configured issuer.

### Per-organization issuers

Some IDPs sign each organization's tokens under that organization's own issuer and
keys — WSO2 IS and Asgardeo sub-organizations issue as `.../o/<orgId>/oauth2/token`.
To accept bearer tokens issued that way, describe the issuer and its key URL as templates:

```toml
[api_portal.auth.idp]
issuer_template    = "https://is.example.com/o/{org}/oauth2/token"
jwks_url_template  = "https://is.example.com/o/{org}/oauth2/jwks"   # empty: use jwks_url for every org
template_org_claim = "org_id"   # the claim that must equal {org}; empty: claim_mappings.organization
```

- A token whose `iss` is `auth.idp.issuer` is verified as before. One whose `iss` fits
  `issuer_template` is verified against that organization's keys and its exact issuer;
  any other issuer is rejected.
- The token is bound to the organization in its issuer: the claim named by
  `template_org_claim` must equal the `{org}` in the issuer, and the token must carry the
  organization claim too. Set `template_org_claim` when the issuer's `{org}` is a different
  identifier from the one you key organizations on — with WSO2 IS, `{org}` is the
  organization's `org_id`, so keying on `org_name` or `org_handle` needs
  `template_org_claim = "org_id"`.
- Only that one path segment is taken from the token. It must be a plain identifier
  (letters, digits, `-`, `_`), and the key URL is always built from configuration.
- `issuer_template` and `jwks_url_template` must each contain exactly one `{org}`; both
  empty (the default) means a single issuer. `jwks_url_template` must use `https`, like
  `auth.idp.jwks_url`.
- Per-organization issuers need JWKS. With `auth.idp.certificate` set, bearer tokens are
  verified against that certificate only, so a per-organization token is rejected.
- The token's audience is still checked against `auth.idp.audience`. A token issued to an
  organization's own copy of the application carries that copy's client ID, so list it
  there too.

## Webhooks

In multi-organization mode the webhook dispatcher and delivery worker handle every
organization's events. Each organization's subscribers receive only that organization's
events (subscribers are registered per organization, through the caller's own token).
Events of other portals in the same database, under a different `portal_id`, are left to
those portals. Nothing extra to configure — see [Webhook Integration](webhook-integration.md).

## IDP recipes

Check each value against your IDP — claim names and issuer formats vary by version and
configuration. Decode a real token (for example with `jq -R 'split(".")[1] | @base64d
| fromjson'`) to confirm `iss` and the organization claims before relying on them.

| IDP | `claim_mappings.organization` | `claim_mappings.org_name` | `claim_mappings.org_handle` | Notes |
|---|---|---|---|---|
| WSO2 IS 7.x | `org_id` | `org_name` | `org_handle` | Shared root app; each portal organization is an IS sub-organization. Set `auth.idp_org_id` to the root organization's `org_id` so root users map to the configured organization — see [WSO2 Identity Server Setup](wso2-is-setup.md#the-root-organization). |
| Asgardeo | `org_id` | `org_name` | check your tokens | Same model as WSO2 IS — see [Asgardeo Setup](asgardeo-setup.md). |
| Keycloak (Organizations) | `organization` | — | — | The claim is a list or map of organization aliases; one per user. The portal's `org` login hint is not a Keycloak parameter, so users pick their organization in Keycloak. |
| Auth0 (Organizations) | `org_id` | `org_name` | — | Auth0 prompts for the organization itself; the portal's `org` hint is not Auth0's `organization` parameter. |
| Okta | your custom org claim | — | — | Add the claim to your authorization server's access and ID tokens. |

Keycloak's realm-per-organization model (a different login endpoint and client per
organization) is not supported: the portal has one IDP login configuration.

## Onboarding an organization's catalog

A control plane (the Platform API, an AI Control Plane) publishes into the organization its key belongs
to. The instance key in `config.toml` belongs to the configured organization, `organization.handle`:
calls with it always land there, and one whose `organization` header names any other organization is
refused with `403`. To let a control plane publish into a provisioned organization, that
organization's admin creates a [Portal Access Key](control-plane-keys.md) for it on **Settings →
Portal Access Keys**; calls with that key land in that organization and nowhere else. A provisioned
organization can also get its catalog through the portal's REST API, with a token issued for it.

## Turning it off

With `multi_organization.enabled = false` the portal serves only `organization.handle`
again. Organizations created while it was on stay in the database but are no longer
reachable — their pages `404`, their users' tokens are refused, and their pending
webhook deliveries stay pending until the mode is turned back on.

## Troubleshooting

| Log line | Meaning |
|---|---|
| `Rejected org claim naming an unknown organization` | The claim matches no organization's `idp_ref_id` on a check that never provisions — a page's organization check, not a sign-in or a bearer token. |
| `Refused to provision an organization from an org claim: …` | Provisioning is on, but the IDP channel isn't verified TLS — the reason follows. |
| `Org claim matches more than one organization's idp_ref_id` | Two organizations share an `idp_ref_id`; fix the data. |
| `Multi-organization: organizations share an idp_ref_id …` (at startup) | The same, found before anyone signs in; it names the organizations. Common after pointing `auth.idp_org_id` at an id an already-provisioned organization holds — for WSO2 IS's root organization see [The root organization](wso2-is-setup.md#the-root-organization). |
| `Rejected org claim naming more than one organization` | A list/map org claim names several organizations. |

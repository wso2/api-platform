# Publishing Agents

The API Portal stores **agents** next to APIs and MCP servers. An agent is published as a `kind: Agent` document
(`apiVersion: api-portal.api-platform.wso2.com/v1alpha1`). "alpha" means the shape may still change.

An agent is a listing plus one or more ways to use it:

| Type (`spec.types`) | Means | Needs |
|---|---|---|
| `API` | Developers call it over the network | an A2A or REST interface |
| `EVENT` | It sends and receives events on a broker | an EVENT interface with an AsyncAPI document |
| `LOCAL` | Developers run it themselves | a Markdown file, uploaded as `localDefinition` |

An agent can have more than one type, for example a hosted endpoint **and** a Docker image (`types: [API, LOCAL]`).
Each type needs its part, and each part needs its type.

## Turning Agents Off

Agents are on by default. To turn them off, leave `agents` out of the artifact types in `config.toml`:

```toml
[api_portal.artifacts]
enabled_types = ["apis", "mcp-servers", "api-workflows"]
```

The Agents pages, Settings → Agents and the ARD manifest are then not served. While `agents` is not enabled, `/agents` operations answer `404`. A request that fails the usual checks first (no sign-in,
missing scope, malformed request) gets that error instead (`401`, `403` or `400`), as for any other operation.

Each definition file may be at most `[api_portal.uploads] max_agent_definition_bytes` (default 1 MiB). A larger one is
refused with `413`. An Agent Card, OpenAPI or AsyncAPI document may be nested at most 64 levels deep; a deeper one is
refused with `400`, naming the field. Each Markdown file (the landing page, a `.md` document or the run-it-yourself
instructions) may be at most `[api_portal.uploads] max_agent_markdown_bytes` (default 100 KiB); a larger one is refused
with `413`.

## The Agent Document

```yaml
apiVersion: api-portal.api-platform.wso2.com/v1alpha1
kind: Agent
metadata:
  name: invoice-triage-agent            # handle: unique, used in URLs
  annotations:                          # optional: any keys, text values only (quote numbers), stored and ignored
    acme.com/cost-centre: AP-114
spec:
  types: [API]
  displayName: Invoice Triage Agent     # name, version and description default from the Agent Card
  version: v1.2.0
  description: Reads supplier invoices and flags problems.
  provider: { organization: Acme Finance, url: https://acme-finance.com }
  referenceId: proxy-7f3a               # optional: the publishing system's own ID, as for APIs
  agentId: 2f9c4e1a-7b3d-4c8e-9a61-5d2b0e8f4c17   # optional: the agent's ID in its identity provider; stored and returned
  status: PUBLISHED                     # or DEPRECATED
  agentVisibility: VISIBLE              # or HIDDEN; stored and returned, as for APIs
  labels: [default]
  tags: [finance]
  businessInformation: { businessOwner: AP team, businessOwnerEmail: ap@acme-finance.com }
  models:                               # display only; each needs a provider or a name
    - { provider: Anthropic, name: claude-sonnet-4-5 }
  subscriptionPlans: [Bronze, Gold]     # only when types has API
  interfaces:                           # at most one per type: A2A, REST, EVENT
    - type: A2A                         # its Agent Card is uploaded as a2aDefinition
      cardUrl: https://gw.acme-finance.com/invoice-triage/.well-known/agent-card.json   # optional
      endpoints:
        productionUrl: https://gw.acme-finance.com/invoice-triage
        sandboxUrl: https://sandbox-gw.acme-finance.com/invoice-triage
```

Rules that apply everywhere:

- Unknown fields are rejected. Use `metadata.annotations` for anything extra.
- Problems in the document are reported together, in the `errors` list of the `400` response. A request that
  cannot be read as an agent (for example, unknown `agent` keys in the flat JSON form) is refused first, on its own.
- An empty list, an empty object or an empty string counts as absent, with these exceptions, as for APIs. An empty
  `labels` list means no labels, so the agent is in no view (leave `labels` out on create for the default view, and on
  an update to keep them). On an update an empty `subscriptionPlans` list removes them all and an empty `referenceId`
  clears it; leaving plans out keeps them only in flat JSON (see [Uploading](#uploading)).
- In flat JSON, each plan is a `{ "id": "Gold" }` object, as for APIs and MCP servers. In the document,
  `spec.subscriptionPlans` lists plan IDs.
- Errors name the field and say what to do, never the field's value.
- URLs are `http` or `https`, at most 255 characters, with no user name or password in them.
- Quote a version that looks like a number (`version: "1.0"`): YAML reads `1.0` as the number 1, as for APIs and MCP servers.

### Interfaces: how to call it

An agent has at most one interface of each type (`A2A`, `REST`, `EVENT`); the type names it. Definition files are
not named in the YAML: they are uploaded beside it, one field per kind (see [Uploading](#uploading)).

| Field | A2A | REST | EVENT |
|---|---|---|---|
| `endpoints.productionUrl` | required | required | — |
| Definition file | `a2aDefinition`, required: an Agent Card (JSON) | `restDefinition`, required: an OpenAPI document | `eventDefinition`, required: an AsyncAPI 2 or 3 document |
| `cardUrl` | optional: where A2A clients read the live card, e.g. at your gateway (stored and returned, never fetched). Without one, `<production URL>/.well-known/agent-card.json` is shown; it isn't stored, so it follows the production URL | — | — |
| `protocol` | — | optional label, any value | — |

Every interface needs its definition file, as every API needs its OpenAPI. The YAML gives an interface only its URLs:
transports, capabilities and auth come from the Agent Card, operations and auth from the OpenAPI, channels from the
AsyncAPI. Put the card's URLs at your gateway before uploading it; the portal stores them as they are and never rewrites them.

### Skills

```yaml
  skills:
    - id: draft-reply
      name: Draft a reply
      description: Writes a reply to the latest customer message.
      tags: [writing]
      examples: ["Draft a reply to ticket #4821."]
```

An agent with an A2A interface takes its skills from its Agent Card, so `spec.skills` is rejected beside it. The card
also supplies the listing defaults (name, version, description). Without A2A, `displayName` and `version` are required;
`description` is always optional. Agents without A2A (REST, events, run it yourself) may
list their skills in the YAML; they are optional. The portal gives each skill `id` a stable ID of its own, kept across
updates.

### Running it yourself

A `LOCAL` agent comes with a Markdown file that says how to run it, uploaded as `localDefinition` (`run-locally.md` in
a ZIP). The YAML has no block for it: `LOCAL` in `spec.types` is enough.

The portal stores the file as written and reads nothing out of it, so write it for people. These headings work well: Requirements, Install, Configure, Run, Environment variables. Mark
secret environment variables as secret and don't put real values in the file.

### Credentials

`subscriptionPlans` names the plans the agent is offered with, as for APIs and MCP servers. Plans are allowed only when
`spec.types` includes `API`. Without plans, say in the description or a document where credentials come from, if any
are needed.

### Icon

As for APIs and MCP servers, the icon (thumbnail) is set in Settings → Agents (Details → General), sent as a `thumbnail`
part (PNG or JPEG) with `POST /agents` or `PUT /agents/{agentId}` (`removeThumbnail=true` on `PUT` deletes it), or
uploaded with the
agent's content: an image named `api-icon` in the ZIP's `web/` folder, or the `/agents/{agentId}/assets` upload with
`imageMetadata` `{"api-icon": "<file name>"}`.

## Uploading

`POST /api-portal/api/v0.9/agents` (scope `dp:agent:create` or `dp:agent:manage`) accepts one of:

- a `metadata` field holding the flat JSON form `/mcp-servers` takes, with the agent
  fields (`types`, `interfaces`, `skills`, `models`, `provider`, `agentId`, `annotations`) under `agent`. As for MCP
  servers, `id` is optional on create (the handle is made from `name` and `version`), unknown top-level fields and
  read-only response fields are ignored, and `docsToRemove` and `removeThumbnail` may be sent in it. An unknown field
  under `agent` is rejected, and so is `kind`: send the document itself as a file or in a ZIP;
- a `metadata` file holding the document (`agent.yaml`, or `metadata.json` for JSON);
- an `artifact` ZIP with `agent.yaml` and the definition files at its root under fixed names, plus optional `docs/` and
  `web/` folders, as for APIs. Any other top-level file or folder is rejected. File names match in any case.

| Kind | Multipart field | Name in a ZIP | Needed |
|---|---|---|---|
| Agent Card | `a2aDefinition` | `agent-card.json` | required with an A2A interface |
| OpenAPI | `restDefinition` | `openapi.yaml`, `openapi.yml` or `openapi.json` | required with a REST interface |
| AsyncAPI | `eventDefinition` | `asyncapi.yaml`, `asyncapi.yml` or `asyncapi.json` | required with an EVENT interface |
| Run it yourself | `localDefinition` | `run-locally.md` | required when `spec.types` has `LOCAL` |

```bash
curl -X POST "https://portal.example.com/api-portal/api/v0.9/agents" \
  -H "Authorization: Bearer $TOKEN" \
  -F "metadata=@agent.yaml" \
  -F "a2aDefinition=@agent-card.json"
```

A file without its interface (or without `LOCAL`) is rejected.

`PUT /agents/{agentId}` takes the same formats and replaces the document; `metadata.name` (`id` in flat JSON, where
it may be left out) must be the agent's handle. A field that isn't sent keeps the stored file. Removing an interface
(or `LOCAL`) removes its file. Flat JSON without `subscriptionPlans` keeps the agent's plans, as for MCP servers; a
name, version, description or provider that the Agent Card filled and that is sent back unchanged stays filled from
the card. When the update also sends a new Agent Card, a name, version or description sent with it is kept; one left out
comes from the new card.

Other operations:

- `GET /agents`, with filters `type` (`API`, `EVENT`, `LOCAL`, `A2A`, `REST`), `protocol`, `query`, `tags`.
- `GET /agents/{agentId}`: the same shape as an MCP server (`id`, `name`, `version`, `refId`, `owners`,
  `subscriptionPlans`, ...) plus an `agent` object. The response can be sent back as the `metadata` JSON of a `PUT`;
  the `agent.yaml` document can also be sent again as it is.
- `GET /agents/{agentId}/assets?type=AGENT_CARD` (or `API_DEFINITION`, `AGENT_EVENT_DEFINITION`,
  `AGENT_LOCAL_DEFINITION`): the stored file, exactly as uploaded.
- `DELETE /agents/{agentId}` (refused while the agent has active subscriptions), and `/agents/{agentId}/assets`
  for documents and images. The landing page is `web/api-content.md`; a `web/api-content.hbs` is stored but not
  shown, as for MCP servers.

`spec.referenceId` is stored as the reference ID that subscription events carry (`api.ref_id`), as for APIs. An
agent added in the portal without one has none.

## What Developers See

Developers find agents on each view's **Agents** page and read how to use each one on its page. See
[Find and Use Agents](../discover-apis/find-agents.md) for what they see.

## Settings → Agents

Admins manage agents under **Settings → Agents** (shown when `agents` is enabled):

- **Add Agent** and **Edit** open the same four-step form:
  - **Interfaces:** A2A, REST, Events and Run it yourself, at most one of each, each with its URLs and its definition
    file. An Agent Card fills the name, version and description of a new agent in the next step (change them to use your
    own); once the agent is saved, a new card doesn't change them. The
    A2A **Card URL** is optional: left empty, the card is at `<production URL>/.well-known/agent-card.json`.
  - **Details:** General (thumbnail, name, version, description, handle, visibility; the handle is made from the name
    and version, as for APIs), then optional sections that start folded: Labels and tags, Ownership and Subscription
    plans (with A2A or REST).
  - **Skills and identity:** the skills (written here without A2A; read-only from the Agent Card with A2A), then the
    models and agent ID shown on the agent page.
  - **Assets:** documents, or a content ZIP instead (a `web/api-content.md` landing page, Markdown only, and `docs/`),
    uploaded when you save.

  Fields the form doesn't show, such as `provider` or annotations, are kept when you edit. To set them, use the REST
  API.
- Each row's menu has Edit, Publish or Deprecate, and Delete.

As for APIs and MCP servers, Settings has no import from file: send `agent.yaml` with its files, or one ZIP, to
`POST /agents` or `PUT /agents/{agentId}` (above).

Every problem the portal finds is listed in the form, naming the field.

## What AI Clients See

When the view's AI features are on, each published agent with `agentVisibility: VISIBLE` is also offered to AI
tools, as APIs and MCP servers are. `HIDDEN` agents appear on the portal's pages but in none of these:

- **Markdown views:** `/{org}/views/{view}/agent/{handle}.md` (one section per way of use, with example calls), and
  `/{org}/views/{view}/agents.md` (the list). The agent page's **Try with AI** button points an assistant at the
  agent's Markdown view.
- **`llms.txt`:** an Agents group linking each agent's Markdown view.
- **ARD manifest** ([Agentic Resource Discovery](https://agenticresourcediscovery.org/spec/)): each organization has
  one, at `/api-portal/{org}/.well-known/ard.json`, served as `application/ai-catalog+json`. It lists the
  organization's agents from every view whose AI features are on, each once:
  - an A2A agent's entry points at its Agent Card: the A2A card URL, or `<production URL>/.well-known/agent-card.json`
    when none is given;
  - any other agent's entry points at its Markdown view (`text/markdown`).

  Each entry's `identifier` is `urn:air:<host>:<org>/<agent name>:agent`, the same for every version of the agent;
  its `version` is the Agent Card's version for an A2A agent, else the agent's. The host is that of
  `[api_portal.server] base_url`: set it to the portal's public URL so identifiers don't change with the host a request
  uses. A skill's example prompts become the entry's `representativeQueries` when there are at least two.

  AI clients find the manifest from every page of the organization (a `Link: <...>; rel="ard"` header and a
  `<link rel="ard">` in the default layout), from `llms.txt`, and from an `Agentmap:` line in `robots.txt`. A portal
  serving one organization also answers at `/.well-known/ard.json`; with several organizations that path answers
  `404`, and each organization's manifest is found from its own pages.

## Samples

`samples/agents/` has one sample per shape, each in a folder named after the agent and its version:
`invoice-triage-agent-v1.2.0` (A2A with a card), `contract-clause-checker-v0.9.0` (hosted A2A and run-it-yourself),
`claims-intake-agent-v1.0.3` (REST with its OpenAPI, deprecated), `payment-fraud-watcher-v1.0.0` (AsyncAPI),
`accounts-payable-assistant-v2.0.0` (A2A, REST, EVENT and LOCAL together) and `repo-docs-writer-v2.3.0`
(run-it-yourself only). `scripts/seed-samples.sh` uploads them.

## Related

- [API Content and Docs](api-content-and-docs.md) — the content ZIP, landing page and documentation pages

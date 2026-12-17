# Find and Use Agents

Besides APIs and MCP servers, the API Portal lists **agents**: AI agents you can call over A2A or REST, reach over
events, or run yourself. Publishers add them as described in [Publishing Agents](../publish-apis/publishing-agents.md).

## Browse and Search Agents

1. Click **Agents** from the sidebar. It appears only when the portal has agents turned on.
2. The page lists the agents in the current view, newest first.

Use the search bar to find agents by name, description, tag, skill or protocol label. Filter by way of use (A2A, REST,
Events, Run it yourself); ticking several shows agents that offer any of them.

## An Agent's Page

An agent's page has one tab per way of use:

| Tab | Shows |
|---|---|
| **A2A** | Endpoints, transports and capabilities from the Agent Card, and an example request |
| **REST** | Endpoints, protocol and the operations of its OpenAPI document, and an example request |
| **Events** | The broker and the channels of its AsyncAPI document |
| **Run it yourself** | The publisher's instructions for running the agent |

The page also lists the agent's skills and its subscription plans, each with a **Subscribe** button.
**Authentication** shows only what the agent's own definitions declare. Once you subscribe, the page shows your
subscription token and the header to send it in, as for MCP servers.

As for MCP servers, API keys for an agent are managed through the REST API
(`/agents/{agentId}/api-keys`, see [Agent Keys](../../../../docs/rest-apis/api-portal/agent-keys.md)), not on the
agent page. Keys you create are listed under **Keys** → **API Keys**, where you can regenerate or revoke them.

A publisher can upload a landing page for the agent; it then replaces the How to use, Skills and Authentication
sections.

## Agent Documentation

Click **Documentation** to open the agent's definition files under **Specification**, each with a **Download** button,
followed by the agent's documents. As on an API's docs page, the Agent Card shows the agent's public address in its
interfaces, and the OpenAPI document shows it in its top-level `servers`; servers set on a path or an operation are
shown as written. An AsyncAPI document keeps its broker addresses.

## Related

- [Search APIs](search-apis.md)
- [Subscribe to an API](../consume-an-api/subscriptions.md)
- [Publishing Agents](../publish-apis/publishing-agents.md)

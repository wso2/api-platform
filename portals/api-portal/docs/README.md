# API Portal & MCP Hub Documentation

The API Portal is a self-hosted, multi-tenant web application where API publishers expose their APIs and developers discover, subscribe, and consume them.

## Sections

| Section | Audience | What you'll find |
|---|---|---|
| [Introduction](introduction/what-is-api-portal.md) | Everyone | Overview, quick start, and core concepts |
| [Administer](administer/manage-organizations.md) | Admins / Operators | The organization, views, subscription plans, gateway and key manager integration, theming, design mode, IDP authentication, access keys for control planes |
| [Publish APIs](publish-apis/publishing-apis.md) | API Publishers / Admins | Registering APIs and [agents](publish-apis/publishing-agents.md), uploading definitions and docs, managing API workflows |
| [Discover APIs](discover-apis/search-apis.md) | Developers | Searching the API catalog, [finding agents](discover-apis/find-agents.md), reading documentation, AI agent discovery |
| [Consume an API](consume-an-api/subscriptions.md) | Developers | Subscribing to APIs, generating API keys and OAuth2 credentials |
| [Manage Applications](manage-applications/create-an-application.md) | Developers | Creating and managing developer applications for OAuth2 credentials |

## Suggested reading paths

**Setting up the portal for the first time**
1. [Quick Start](introduction/quick-start.md)
2. [Manage the Organization](administer/manage-organizations.md)
3. [Manage Views](administer/manage-views.md)
4. [Subscription Plans](administer/subscription-plans.md)
5. [Webhook Integration](administer/webhook-integration.md)
6. [Key Manager Integration](administer/key-manager-integration.md)
7. [Publish APIs](publish-apis/publishing-apis.md)

**Configuring IDP authentication (Asgardeo)**
1. [Asgardeo Setup](administer/asgardeo-setup.md)
2. [Get a Bearer Token via curl](administer/api-token-curl.md)

**Serving many organizations from one portal**
1. [Multi-Organization Mode](administer/multi-organization.md)
2. [WSO2 Identity Server Setup](administer/wso2-is-setup.md)

**Letting a control plane publish into an organization**
1. [Access Keys](administer/access-keys.md)
2. [Webhook Integration](administer/webhook-integration.md)

**As a developer consuming APIs**
1. [What is the API Portal?](introduction/what-is-api-portal.md)
2. [Core Concepts](introduction/concepts.md)
3. [Search APIs](discover-apis/search-apis.md)
   and [Find and Use Agents](discover-apis/find-agents.md)
4. [Subscribe to an API](consume-an-api/subscriptions.md)
5. [Consume with API Key](consume-an-api/consume-with-api-key.md) or [Consume with OAuth2](consume-an-api/consume-with-oauth2.md)


<h1 id="wso2-api-portal-and-mcp-hub">WSO2 API Portal & MCP Hub v0.9.0</h1>

Fine-grained API Portal REST API for managing organizations,
API metadata and content, applications, subscriptions, application appKeyMappings, and API flows.

All resources are served under `/api-portal/api/v0.9` — the portal mounts its whole surface,
pages and REST API alike, beneath the `/api-portal` prefix.

Every operation other than the few marked public takes a Bearer JWT access token in the
`Authorization` header and declares the least-privilege `dp:*` scopes that authorize it.
Where that token comes from, and how a caller comes to hold those scopes, is described
under Authentication.

Base URLs:
* <a href="https://localhost:9543/api-portal/api/v0.9">https://localhost:9543/api-portal/api/v0.9</a>
* <a href="http://localhost:9543/api-portal/api/v0.9">http://localhost:9543/api-portal/api/v0.9</a>

## Table of Contents

### [Authentication](authentication.md)

- [OAuth2 (OAuth2Security)](authentication.md#oauth2-oauth2security)

### [Organizations](organizations.md)

- [Update an organization](organizations.md#update-an-organization)
- [Get an organization](organizations.md#get-an-organization)

### [Organization Content](organization-content.md)

- [Get a theme asset](organization-content.md#get-a-theme-asset)
- [Apply a theme](organization-content.md#apply-a-theme)
- [Reset theme to defaults](organization-content.md#reset-theme-to-defaults)
- [Download the current theme](organization-content.md#download-the-current-theme)

### [APIs](apis.md)

- [Create API metadata](apis.md#create-api-metadata)
- [List API metadata](apis.md#list-api-metadata)
- [Get API metadata](apis.md#get-api-metadata)
- [Update API metadata](apis.md#update-api-metadata)
- [Delete API metadata](apis.md#delete-api-metadata)

### [API Content](api-content.md)

- [Add API content](api-content.md#add-api-content)
- [Replace API content](api-content.md#replace-api-content)
- [Get an API content file](api-content.md#get-an-api-content-file)
- [Delete API content files](api-content.md#delete-api-content-files)

### [MCP Servers](mcp-servers.md)

- [Create MCP server metadata](mcp-servers.md#create-mcp-server-metadata)
- [List MCP server metadata](mcp-servers.md#list-mcp-server-metadata)
- [Get MCP server metadata](mcp-servers.md#get-mcp-server-metadata)
- [Update MCP server metadata](mcp-servers.md#update-mcp-server-metadata)
- [Delete MCP server metadata](mcp-servers.md#delete-mcp-server-metadata)

### [MCP Server Content](mcp-server-content.md)

- [Add MCP server content](mcp-server-content.md#add-mcp-server-content)
- [Replace MCP server content](mcp-server-content.md#replace-mcp-server-content)
- [Get an MCP server content file](mcp-server-content.md#get-an-mcp-server-content-file)
- [Delete MCP server content files](mcp-server-content.md#delete-mcp-server-content-files)

### [MCP Server Keys](mcp-server-keys.md)

- [Generate an MCP server API key](mcp-server-keys.md#generate-an-mcp-server-api-key)
- [List MCP server API keys](mcp-server-keys.md#list-mcp-server-api-keys)
- [Regenerate an MCP server API key](mcp-server-keys.md#regenerate-an-mcp-server-api-key)
- [Revoke an MCP server API key](mcp-server-keys.md#revoke-an-mcp-server-api-key)
- [Associate an MCP server API key with an application](mcp-server-keys.md#associate-an-mcp-server-api-key-with-an-application)
- [Remove an MCP server API key's application association](mcp-server-keys.md#remove-an-mcp-server-api-keys-application-association)

### [Agents](agents.md)

- [The flat JSON form](agents.md#the-flat-json-form)
- [Create an agent](agents.md#create-an-agent)
- [List agents](agents.md#list-agents)
- [Get an agent](agents.md#get-an-agent)
- [Update an agent](agents.md#update-an-agent)
- [Delete an agent](agents.md#delete-an-agent)

### [Agent Content](agent-content.md)

- [Add agent content](agent-content.md#add-agent-content)
- [Replace agent content](agent-content.md#replace-agent-content)
- [Get an agent content file](agent-content.md#get-an-agent-content-file)
- [Delete agent content files](agent-content.md#delete-agent-content-files)

### [Subscription Plans](subscription-plans.md)

- [List subscription plans](subscription-plans.md#list-subscription-plans)
- [Create subscription plans](subscription-plans.md#create-subscription-plans)
- [Upsert subscription plans](subscription-plans.md#upsert-subscription-plans)
- [Get a subscription plan](subscription-plans.md#get-a-subscription-plan)
- [Delete a subscription plan](subscription-plans.md#delete-a-subscription-plan)

### [Labels](labels.md)

- [Create a label](labels.md#create-a-label)
- [List labels](labels.md#list-labels)
- [Get a label](labels.md#get-a-label)
- [Update a label](labels.md#update-a-label)
- [Delete a label](labels.md#delete-a-label)

### [Applications](applications.md)

- [List applications for the authenticated user](applications.md#list-applications-for-the-authenticated-user)
- [Create an application](applications.md#create-an-application)
- [Get an application](applications.md#get-an-application)
- [Update an application](applications.md#update-an-application)
- [Delete an application](applications.md#delete-an-application)

### [Subscriptions](subscriptions.md)

- [Create a subscription](subscriptions.md#create-a-subscription)
- [List subscriptions](subscriptions.md#list-subscriptions)
- [Get a subscription](subscriptions.md#get-a-subscription)
- [Update a subscription](subscriptions.md#update-a-subscription)
- [Delete a subscription](subscriptions.md#delete-a-subscription)
- [Change subscription plan](subscriptions.md#change-subscription-plan)
- [Regenerate subscription token](subscriptions.md#regenerate-subscription-token)

### [API Keys](api-keys.md)

- [List all API keys for the current user](api-keys.md#list-all-api-keys-for-the-current-user)
- [Generate an API key](api-keys.md#generate-an-api-key)
- [List API keys](api-keys.md#list-api-keys)
- [Regenerate an API key](api-keys.md#regenerate-an-api-key)
- [Revoke an API key](api-keys.md#revoke-an-api-key)
- [Associate an API key with an application](api-keys.md#associate-an-api-key-with-an-application)
- [Remove an API key's application association](api-keys.md#remove-an-api-keys-application-association)
- [List API keys associated with an application](api-keys.md#list-api-keys-associated-with-an-application)

### [Views](views.md)

- [Create a view](views.md#create-a-view)
- [List views](views.md#list-views)
- [Update a view](views.md#update-a-view)
- [Get a view](views.md#get-a-view)
- [Delete a view](views.md#delete-a-view)

### [Application Keys](application-keys.md)

- [Map an OAuth client_id to an API Portal application](application-keys.md#map-an-oauth-clientid-to-an-api-portal-application)
- [Generate an OAuth access token](application-keys.md#generate-an-oauth-access-token)
- [Remove an OAuth client_id mapping](application-keys.md#remove-an-oauth-clientid-mapping)

### [API Workflows](api-workflows.md)

- [Create an API workflow](api-workflows.md#create-an-api-workflow)
- [List API workflows](api-workflows.md#list-api-workflows)
- [Get an API workflow](api-workflows.md#get-an-api-workflow)
- [Update an API workflow](api-workflows.md#update-an-api-workflow)
- [Delete an API workflow](api-workflows.md#delete-an-api-workflow)
- [Generate an API workflow agent prompt](api-workflows.md#generate-an-api-workflow-agent-prompt)

### [Key Managers](key-managers.md)

- [Create a key manager](key-managers.md#create-a-key-manager)
- [List key managers](key-managers.md#list-key-managers)
- [Get a key manager](key-managers.md#get-a-key-manager)
- [Update a key manager](key-managers.md#update-a-key-manager)
- [Delete a key manager](key-managers.md#delete-a-key-manager)

### [Webhook Events](webhook-events.md)

- [List webhook events](webhook-events.md#list-webhook-events)
- [Get a webhook event](webhook-events.md#get-a-webhook-event)

### [Webhook Subscribers](webhook-subscribers.md)

- [Create a webhook subscriber](webhook-subscribers.md#create-a-webhook-subscriber)
- [List webhook subscribers](webhook-subscribers.md#list-webhook-subscribers)
- [Get a webhook subscriber](webhook-subscribers.md#get-a-webhook-subscriber)
- [Update a webhook subscriber](webhook-subscribers.md#update-a-webhook-subscriber)
- [Delete a webhook subscriber](webhook-subscribers.md#delete-a-webhook-subscriber)
- [List recent deliveries for a webhook subscriber](webhook-subscribers.md#list-recent-deliveries-for-a-webhook-subscriber)

### [Access Keys](access-keys.md)

- [Create an Access Key](access-keys.md#create-an-access-key)
- [List Access Keys](access-keys.md#list-access-keys)
- [Get an Access Key](access-keys.md#get-an-access-key)
- [Delete an Access Key](access-keys.md#delete-an-access-key)
- [Rotate an Access Key](access-keys.md#rotate-an-access-key)
- [Remove a key from an Access Key](access-keys.md#remove-a-key-from-an-access-key)

### [Schemas](schemas.md)

- [Pagination](schemas.md#pagination)
- [MessageResponse](schemas.md#messageresponse)
- [GenericValue](schemas.md#genericvalue)
- [GenericObject](schemas.md#genericobject)
- [ErrorResponse](schemas.md#errorresponse)
- [OrganizationResponse](schemas.md#organizationresponse)
- [OrganizationContentUploadResponse](schemas.md#organizationcontentuploadresponse)
- [OrganizationContentListItemResponse](schemas.md#organizationcontentlistitemresponse)
- [ApiMetadataCreateResponse](schemas.md#apimetadatacreateresponse)
- [ApiMetadataResponse](schemas.md#apimetadataresponse)
- [ApiInfoResponse](schemas.md#apiinforesponse)
- [ApiOwnersResponse](schemas.md#apiownersresponse)
- [ApiEndpointsResponse](schemas.md#apiendpointsresponse)
- [ApiImageMetadataResponse](schemas.md#apiimagemetadataresponse)
- [AgentResponse](schemas.md#agentresponse)
- [AgentInfo](schemas.md#agentinfo)
- [SubscriptionPlanResponse](schemas.md#subscriptionplanresponse)
- [LabelResponse](schemas.md#labelresponse)
- [ApplicationResponse](schemas.md#applicationresponse)
- [ApplicationKeyMappingSummary](schemas.md#applicationkeymappingsummary)
- [ViewResponse](schemas.md#viewresponse)
- [OrganizationCreateRequest](schemas.md#organizationcreaterequest)
- [OrganizationUpdateRequest](schemas.md#organizationupdaterequest)
- [SubscriptionPlanRequest](schemas.md#subscriptionplanrequest)
- [LabelRequest](schemas.md#labelrequest)
- [ApplicationRequest](schemas.md#applicationrequest)
- [SubscriptionCreateRequest](schemas.md#subscriptioncreaterequest)
- [SubscriptionUpdateRequest](schemas.md#subscriptionupdaterequest)
- [SubscriptionChangePlanRequest](schemas.md#subscriptionchangeplanrequest)
- [SubscriptionResponse](schemas.md#subscriptionresponse)
- [ApiKeyRequest](schemas.md#apikeyrequest)
- [ApiKeyMetadataResponse](schemas.md#apikeymetadataresponse)
- [ApiKeyResponse](schemas.md#apikeyresponse)
- [ApiKeyApplicationResponse](schemas.md#apikeyapplicationresponse)
- [KeyManagerRequest](schemas.md#keymanagerrequest)
- [KeyManagerUpdateRequest](schemas.md#keymanagerupdaterequest)
- [KeyManagerResponseSchema](schemas.md#keymanagerresponseschema)
- [KeyManagerPublicResponseSchema](schemas.md#keymanagerpublicresponseschema)
- [WebhookSubscriberRequest](schemas.md#webhooksubscriberrequest)
- [AccessKeyRequest](schemas.md#accesskeyrequest)
- [AccessKeyKeyResponse](schemas.md#accesskeykeyresponse)
- [AccessKeyResponse](schemas.md#accesskeyresponse)
- [AccessKeyCreatedResponse](schemas.md#accesskeycreatedresponse)
- [WebhookSubscriberResponseSchema](schemas.md#webhooksubscriberresponseschema)
- [WebhookSubscriberDeliverySummary](schemas.md#webhooksubscriberdeliverysummary)
- [AppKeyMappingRequest](schemas.md#appkeymappingrequest)
- [ViewCreateRequest](schemas.md#viewcreaterequest)
- [ViewUpdateRequest](schemas.md#viewupdaterequest)
- [OAuthGenerateTokenRequest](schemas.md#oauthgeneratetokenrequest)
- [ApplicationOAuthKeyResponse](schemas.md#applicationoauthkeyresponse)
- [OAuthTokenResponse](schemas.md#oauthtokenresponse)
- [APIWorkflowCreateResponse](schemas.md#apiworkflowcreateresponse)
- [APIWorkflowResponse](schemas.md#apiworkflowresponse)
- [APIWorkflowPromptResponse](schemas.md#apiworkflowpromptresponse)
- [APIWorkflowCreateRequest](schemas.md#apiworkflowcreaterequest)
- [APIWorkflowUpdateRequest](schemas.md#apiworkflowupdaterequest)
- [APIWorkflowPromptRequest](schemas.md#apiworkflowpromptrequest)
- [WebhookEventDelivery](schemas.md#webhookeventdelivery)
- [WebhookEvent](schemas.md#webhookevent)


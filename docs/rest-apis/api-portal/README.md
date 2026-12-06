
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

- [Create an organization (not supported)](organizations.md#create-an-organization-not-supported)
- [List organizations (not supported)](organizations.md#list-organizations-not-supported)
- [Update an organization](organizations.md#update-an-organization)
- [Get an organization](organizations.md#get-an-organization)
- [Delete an organization (not supported)](organizations.md#delete-an-organization-not-supported)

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
- [List key managers and the properties each accepts](key-managers.md#list-key-managers-and-the-properties-each-accepts)
- [Read a key manager's endpoints from its discovery document](key-managers.md#read-a-key-managers-endpoints-from-its-discovery-document)
- [Get a key manager](key-managers.md#get-a-key-manager)
- [Update a key manager](key-managers.md#update-a-key-manager)
- [Delete a key manager](key-managers.md#delete-a-key-manager)

### [OAuth2 Keys](oauth2-keys.md)

- [Generate an OAuth2 key](oauth2-keys.md#generate-an-oauth2-key)
- [List the caller's OAuth2 keys](oauth2-keys.md#list-the-callers-oauth2-keys)
- [Get an OAuth2 key](oauth2-keys.md#get-an-oauth2-key)
- [Update an OAuth2 key](oauth2-keys.md#update-an-oauth2-key)
- [Delete an OAuth2 key](oauth2-keys.md#delete-an-oauth2-key)
- [Generate an access token for an OAuth2 key](oauth2-keys.md#generate-an-access-token-for-an-oauth2-key)
- [Associate an OAuth2 key with an application](oauth2-keys.md#associate-an-oauth2-key-with-an-application)
- [Remove an OAuth2 key's application association](oauth2-keys.md#remove-an-oauth2-keys-application-association)
- [List OAuth2 keys associated with an application](oauth2-keys.md#list-oauth2-keys-associated-with-an-application)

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

### [Billing](billing.md)

- [Get the pricing of a subscription plan](billing.md#get-the-pricing-of-a-subscription-plan)
- [Get the billing configuration](billing.md#get-the-billing-configuration)
- [Set up the billing configuration](billing.md#set-up-the-billing-configuration)
- [Remove the billing configuration](billing.md#remove-the-billing-configuration)
- [Change the webhook endpoint's address](billing.md#change-the-webhook-endpoints-address)
- [Start a checkout for a paid plan](billing.md#start-a-checkout-for-a-paid-plan)
- [Get a checkout](billing.md#get-a-checkout)
- [Get the usage of a paid subscription](billing.md#get-the-usage-of-a-paid-subscription)
- [List the caller's invoices](billing.md#list-the-callers-invoices)
- [Open the billing provider's billing page for the caller](billing.md#open-the-billing-providers-billing-page-for-the-caller)
- [Get the paid subscriptions and their payment state](billing.md#get-the-paid-subscriptions-and-their-payment-state)
- [List the portal's invoices for the usage and revenue report](billing.md#list-the-portals-invoices-for-the-usage-and-revenue-report)
- [List meters](billing.md#list-meters)
- [Create a meter](billing.md#create-a-meter)
- [Get a meter](billing.md#get-a-meter)
- [Update a meter](billing.md#update-a-meter)
- [Delete a meter](billing.md#delete-a-meter)
- [Get the billing of a paid subscription](billing.md#get-the-billing-of-a-paid-subscription)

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
- [KeyManagerDiscoveryRequest](schemas.md#keymanagerdiscoveryrequest)
- [KeyManagerDiscoveryResponse](schemas.md#keymanagerdiscoveryresponse)
- [KeyManagerRequest](schemas.md#keymanagerrequest)
- [KeyManagerUpdateRequest](schemas.md#keymanagerupdaterequest)
- [KeyManagerResponseSchema](schemas.md#keymanagerresponseschema)
- [KeyManagerPublicResponseSchema](schemas.md#keymanagerpublicresponseschema)
- [WebhookSubscriberRequest](schemas.md#webhooksubscriberrequest)
- [BillingConfigurationRequest](schemas.md#billingconfigurationrequest)
- [BillingWebhookEndpointRequest](schemas.md#billingwebhookendpointrequest)
- [BillingConfiguration](schemas.md#billingconfiguration)
- [CheckoutSession](schemas.md#checkoutsession)
- [BillingAmountLine](schemas.md#billingamountline)
- [BillingEstimate](schemas.md#billingestimate)
- [SubscriptionBilling](schemas.md#subscriptionbilling)
- [Usage](schemas.md#usage)
- [BillingInvoiceList](schemas.md#billinginvoicelist)
- [RevenueReport](schemas.md#revenuereport)
- [RevenueInvoiceList](schemas.md#revenueinvoicelist)
- [Meter](schemas.md#meter)
- [MeterFilterField](schemas.md#meterfilterfield)
- [PriceTier](schemas.md#pricetier)
- [PriceFilter](schemas.md#pricefilter)
- [PlanPrice](schemas.md#planprice)
- [PlanPricing](schemas.md#planpricing)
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
- [KeyManagerMetadataResponseSchema](schemas.md#keymanagermetadataresponseschema)
- [OAuth2KeyTokenRequest](schemas.md#oauth2keytokenrequest)
- [OAuth2KeyTokenResponse](schemas.md#oauth2keytokenresponse)
- [KeyManagerProvisioningRequest](schemas.md#keymanagerprovisioningrequest)
- [KeyManagerProvisioningAuth](schemas.md#keymanagerprovisioningauth)
- [KeyManagerProvisioningResponse](schemas.md#keymanagerprovisioningresponse)
- [KeyManagerPropertyDescriptor](schemas.md#keymanagerpropertydescriptor)
- [KeyManagerPropertyOption](schemas.md#keymanagerpropertyoption)
- [OAuth2KeyProperties](schemas.md#oauth2keyproperties)
- [OAuth2KeyRequest](schemas.md#oauth2keyrequest)
- [OAuth2KeyUpdateRequest](schemas.md#oauth2keyupdaterequest)
- [OAuth2KeyAssociateRequest](schemas.md#oauth2keyassociaterequest)
- [OAuth2KeyApplication](schemas.md#oauth2keyapplication)
- [OAuth2KeyApplicationResponseSchema](schemas.md#oauth2keyapplicationresponseschema)
- [OAuth2KeyResponseSchema](schemas.md#oauth2keyresponseschema)
- [OAuth2KeyListItemResponseSchema](schemas.md#oauth2keylistitemresponseschema)


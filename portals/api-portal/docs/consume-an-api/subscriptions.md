# Subscribe to an API

A subscription grants you access to a specific API under a chosen subscription plan, which determines your rate limits and quota. Subscriptions are made directly to an API — no application is required.

## Subscribe to an API

1. Sign in to the API Portal.
2. Click **APIs** from the sidebar.
3. Find the API you want to access and open it.
4. Click **Subscribe** in the API's banner (or scroll to the **Subscription plans** section).
5. Click **Subscribe** on the plan card you want (e.g. Bronze, Gold, Unlimited).
6. Optionally change the subscription's name, then click **Subscribe**.

The subscription is created as soon as you confirm, and its token is shown once. Once subscribed, you can invoke the API under the terms of the chosen plan. If the API uses API key authentication, you can now [generate an API key](consume-with-api-key.md) for it.

## Several Subscriptions to One API

You can hold more than one subscription to the same API, on the same plan or on different plans. Each subscription has its own token and its own quota, so you can, for example, give each of your applications or environments its own Gold subscription.

Clicking **Subscribe** on a plan always creates a new subscription, even if you already hold that plan. The plan card shows how many subscriptions you hold on it, and **Your subscriptions** at the bottom of the API's page lists each one with its plan, status and token.

Give each subscription a name to tell them apart (for example "Gold - mobile app"). The name is suggested from the plan ("Gold", then "Gold 2", and so on), doesn't have to be unique, and can be changed later: click **Manage**, then the pencil icon next to the name, edit it in place, and press Enter. Leave it empty to remove the name. A subscription without a name is shown with its plan's name.

A paid plan is bought through checkout, which doesn't ask for a name. Once the payment completes, you can name the new subscription from **Manage**. If an earlier payment for the API went through before the page showed it, subscribing tells you so and shows that subscription instead of opening a new payment; subscribe again to buy another.

> **Note:** Subscription names need the API Portal's updated database schema. Until your administrator applies it, subscriptions are created without names.

## Change a Subscription's Plan

1. Open the API and find the subscription under **Your subscriptions** at the bottom of the page.
2. Click **Manage**, then **Switch plan**.
3. Choose the new plan and click **Switch plan**.

The subscription keeps its token; only its plan changes. A subscription moves only between free plans: to change to or from a paid plan, subscribe to the new plan, then unsubscribe from the old one.

## Subscription Plans

Subscription plans control how much of the API you can consume:

| Plan | Typical limits |
|---|---|
| Bronze | Conservative rate limits — suitable for development and testing |
| Silver | Moderate limits — suitable for small production workloads |
| Gold | High capacity — suitable for production at scale |
| Unlimited | No rate limits |

Available plans are defined by the API publisher. Contact the API owner for details on what each plan includes.

## Subscriptionless APIs

Some APIs are configured to allow direct invocation without subscribing. For these APIs:

1. Navigate to the API in the catalog.
2. Click the **Try-Out** tab.
3. Invoke the API directly using your credentials.

> **Note:** Subscriptionless access is typically for testing and exploration. For production use, subscribing is recommended — it gives you quota management and key lifecycle control.

## View Your Subscriptions

Your active subscriptions are listed under **Subscriptions** in the API Portal sidebar. From there you can see which APIs you are subscribed to, the plan and name of each subscription, and manage or cancel subscriptions.

## Cancel a Subscription

To cancel a subscription:

1. Go to **Subscriptions** in the sidebar.
2. Find the API subscription you want to cancel.
3. Click **Unsubscribe**.

## Related

- [Consume with API Key](consume-with-api-key.md) — generate an API key for a subscribed API
- [Consume with OAuth2](consume-with-oauth2.md) — generate OAuth2 credentials via an application
- [Subscription Plans](../administer/subscription-plans.md) — admin guide for managing plans

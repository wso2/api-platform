/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on an
 * "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
 * KIND, either express or implied.  See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

package webhook

import (
	"context"
	"fmt"
	"strings"

	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/model"
)

// Subscription event types.
const (
	EventSubscriptionCreated          = "subscription.created"
	EventSubscriptionUpdated          = "subscription.updated"           // status change (ACTIVE ↔ INACTIVE)
	EventSubscriptionPlanChanged      = "subscription.plan_changed"      // plan switched; token unchanged
	EventSubscriptionTokenRegenerated = "subscription.token_regenerated" // token rotated (encrypted)
	EventSubscriptionDeleted          = "subscription.deleted"
	EventSubscriptionBillingUpdated   = "subscription.billing_updated"
)

// subscriptionPlanRef identifies a subscription plan. ref_id is the Platform API subscription plan
// handle (unique per organization), which the service layer resolves to the plan's UUID.
type subscriptionPlanRef struct {
	RefID    string `json:"ref_id"`
	PlanName string `json:"plan_name"`
	Status   string `json:"status"`
}

// subscriptionData is the data payload for subscription.* events.
//
// subscription_id is required: it is the API Portal's ID for the subscription, which a subscription
// the webhook creates takes as its own, so later events find it by that ID. A subscriber may hold
// several subscriptions to one API.
//
// subscriber_id is required: a Platform API subscription belongs to a subscriber (the subscriptions
// table enforces NOT NULL). application_id is optional.
//
// token carries the subscription token issued by the API Portal — the value shown to the user
// and presented to the gateway for validation. It arrives as an encrypted envelope (listed in the
// envelope's encrypted_fields as "token"); once decrypted it is persisted as-is so the same token
// validates end to end. When absent, the Platform API generates its own.
type subscriptionData struct {
	SubscriptionID   string                   `json:"subscription_id"`
	SubscriberID     string                   `json:"subscriber_id"`
	ApplicationID    string                   `json:"application_id"`
	Token            *EncryptedKey            `json:"token"`
	SubscriptionPlan subscriptionPlanRef      `json:"subscription_plan"`
	API              apiRef                   `json:"api"`
	Status           string                   `json:"status"`
	Billing          *subscriptionBillingData `json:"billing"`
}

// subscriptionBillingData is the billing state of a paid subscription.
type subscriptionBillingData struct {
	Status         string `json:"status"`
	CustomerID     string `json:"customer_id"`
	SubscriptionID string `json:"subscription_id"`
}

// toModel validates the billing state and returns it with the time the API Portal recorded it.
func (b *subscriptionBillingData) toModel(env *Envelope) (*model.SubscriptionBilling, error) {
	status := strings.ToUpper(strings.TrimSpace(b.Status))
	if !model.ValidBillingStatuses[status] {
		return nil, fmt.Errorf("%w: data.billing.status is not a billing status", ErrInvalidEnvelope)
	}
	customer, err := requireHandle("billing.customer_id", b.CustomerID, 255)
	if err != nil {
		return nil, err
	}
	subscription, err := requireHandle("billing.subscription_id", b.SubscriptionID, 255)
	if err != nil {
		return nil, err
	}
	return &model.SubscriptionBilling{Status: status, CustomerID: customer, SubscriptionID: subscription,
		UpdatedAt: occurredAt(env)}, nil
}

func (d *subscriptionData) validate() error {
	if err := d.API.validate(); err != nil {
		return err
	}
	if strings.TrimSpace(d.SubscriberID) == "" {
		return fmt.Errorf("%w: data.subscriber_id is required", ErrInvalidEnvelope)
	}
	id, err := requireHandle("subscription_id", d.SubscriptionID, maxSubscriptionIDLength)
	if err != nil {
		return err
	}
	d.SubscriptionID = id
	return nil
}

// maxSubscriptionIDLength is the width of subscriptions.uuid.
const maxSubscriptionIDLength = 40

func (d *subscriptionData) applicationIDPtr() *string {
	if strings.TrimSpace(d.ApplicationID) == "" {
		return nil
	}
	v := strings.TrimSpace(d.ApplicationID)
	return &v
}

// findSubscription locates the subscription an event is about, by the API Portal's subscription ID,
// within the event's API (handle + kind) and subscriber. Returns (nil, nil) when none matches.
func (r *Receiver) findSubscription(orgID string, d *subscriptionData) (*model.Subscription, error) {
	return r.subs.FindSyncedSubscription(orgID, d.SubscriptionID, d.API.RefID, d.API.kind(), d.SubscriberID, d.applicationIDPtr())
}

// handleSubscriptionCreated reconciles a subscription created in the API Portal. The subscription
// takes the portal's subscription ID; the service persists it and broadcasts to deployed gateways.
// A repeated delivery of the event changes nothing.
func (r *Receiver) handleSubscriptionCreated(ctx context.Context, env *Envelope) error {
	var d subscriptionData
	if err := env.decodeData(&d); err != nil {
		return err
	}
	if err := d.validate(); err != nil {
		return err
	}

	// Import the API Portal token (encrypted under data.token) so the value the user sees
	// validates at the gateway. When absent, the service generates its own.
	var token string
	if d.Token != nil {
		decrypted, err := r.decryptorFor(ctx).Decrypt(d.Token)
		if err != nil {
			return err
		}
		token = decrypted
	}

	// API Portal sync events have no interactive platform user; the service records
	// model.SubscriptionCreatedByAPIPortal as the creator.
	var billing *model.SubscriptionBilling
	if d.Billing != nil {
		var err error
		if billing, err = d.Billing.toModel(env); err != nil {
			return err
		}
	}
	_, err := r.subs.CreateSyncedSubscription(d.SubscriptionID, d.API.RefID, d.API.kind(), env.OrgID, d.SubscriberID, d.applicationIDPtr(), &d.SubscriptionPlan.RefID, token, d.Status, billing)
	return err
}

// handleSubscriptionUpdated applies a subscription status change (subscription.updated). The event
// carries the current status; the plan and token are unchanged, and no encrypted fields are present.
// An event whose status is the stored one (a rename in the API Portal) changes nothing.
func (r *Receiver) handleSubscriptionUpdated(ctx context.Context, env *Envelope) error {
	var d subscriptionData
	if err := env.decodeData(&d); err != nil {
		return err
	}
	if err := d.validate(); err != nil {
		return err
	}
	if strings.TrimSpace(d.Status) == "" {
		return fmt.Errorf("%w: data.status is required for %s", ErrInvalidEnvelope, env.EventType)
	}

	sub, err := r.findSubscription(env.OrgID, &d)
	if err != nil {
		return err
	}
	if sub == nil {
		return apperror.SubscriptionNotFound.New()
	}
	// The API Portal also sends this event when a subscription is renamed, with the status
	// unchanged. The name plays no part here, so such an event changes nothing and reaches no gateway.
	if strings.EqualFold(string(sub.Status), strings.TrimSpace(d.Status)) {
		return nil
	}

	_, err = r.subs.UpdateSubscription(sub.UUID, env.OrgID, d.SubscriberID, d.Status, "")
	return err
}

// handleSubscriptionPlanChanged switches the plan of an existing subscription (subscription.plan_changed).
// data.subscription_plan.ref_id is the new plan; data.previous_plan (if present) is informational and
// ignored. The subscription's token is not rotated by this event.
func (r *Receiver) handleSubscriptionPlanChanged(ctx context.Context, env *Envelope) error {
	var d subscriptionData
	if err := env.decodeData(&d); err != nil {
		return err
	}
	if err := d.validate(); err != nil {
		return err
	}

	sub, err := r.findSubscription(env.OrgID, &d)
	if err != nil {
		return err
	}
	if sub == nil {
		return apperror.SubscriptionNotFound.New()
	}

	_, err = r.subs.ChangePlan(sub.UUID, env.OrgID, d.SubscriberID, d.SubscriptionPlan.RefID)
	return err
}

// handleSubscriptionTokenRegenerated rotates an existing subscription's token
// (subscription.token_regenerated). The new token arrives encrypted under data.token (listed in
// encrypted_fields as "token"); we decrypt it and persist it, invalidating the old token.
func (r *Receiver) handleSubscriptionTokenRegenerated(ctx context.Context, env *Envelope) error {
	var d subscriptionData
	if err := env.decodeData(&d); err != nil {
		return err
	}
	if err := d.validate(); err != nil {
		return err
	}
	if d.Token == nil {
		return fmt.Errorf("%w: data.token (encrypted) is required for %s", ErrInvalidEnvelope, env.EventType)
	}

	token, err := r.decryptorFor(ctx).Decrypt(d.Token)
	if err != nil {
		return err
	}

	sub, err := r.findSubscription(env.OrgID, &d)
	if err != nil {
		return err
	}
	if sub == nil {
		return apperror.SubscriptionNotFound.New()
	}

	_, err = r.subs.RegenerateToken(sub.UUID, env.OrgID, d.SubscriberID, token)
	return err
}

// handleSubscriptionDeleted removes a subscription deleted in the API Portal.
func (r *Receiver) handleSubscriptionDeleted(ctx context.Context, env *Envelope) error {
	var d subscriptionData
	if err := env.decodeData(&d); err != nil {
		return err
	}
	if err := d.validate(); err != nil {
		return err
	}

	sub, err := r.findSubscription(env.OrgID, &d)
	if err != nil {
		return err
	}
	if sub == nil {
		// Domain-level idempotency: already gone is success.
		return nil
	}

	if err := r.subs.DeleteSubscription(sub.UUID, env.OrgID, d.SubscriberID, ""); err != nil {
		if apperror.SubscriptionNotFound.Is(err) {
			return nil
		}
		return err
	}
	return nil
}

// handleSubscriptionBillingUpdated applies a paid subscription's new billing state
// (subscription.billing_updated).
func (r *Receiver) handleSubscriptionBillingUpdated(ctx context.Context, env *Envelope) error {
	var d subscriptionData
	if err := env.decodeData(&d); err != nil {
		return err
	}
	if err := d.validate(); err != nil {
		return err
	}
	if d.Billing == nil {
		return fmt.Errorf("%w: data.billing is required for %s", ErrInvalidEnvelope, env.EventType)
	}
	billing, err := d.Billing.toModel(env)
	if err != nil {
		return err
	}
	return r.subs.ApplyBillingFromWebhook(env.OrgID, d.SubscriptionID, d.API.RefID, d.API.kind(), d.SubscriberID, d.applicationIDPtr(), billing)
}

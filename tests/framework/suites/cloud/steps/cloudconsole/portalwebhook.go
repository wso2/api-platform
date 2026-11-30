/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except in compliance
 * with the License. You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package cloudconsole

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/retry"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
)

const (
	// webhookReceiverEnv overrides the testbench webhook mock a portal's subscribers deliver to.
	webhookReceiverEnv     = "CLOUD_IT_WEBHOOK_URL"
	defaultWebhookReceiver = "https://development-wso2cloud.gateway.dev.cloud.wso2.com/apip-testbench-mocks/webhook"

	// keyWebhookPartition is the scenario's own partition of the webhook mock, and keyWebhookURL the
	// URL a subscriber delivers to it at.
	keyWebhookPartition = "cloudWebhookPartition"
	keyWebhookURL       = "cloudWebhookURL"

	// webhookSignatureHeader carries "t=<unix seconds>,v1=<hex HMAC-SHA256 of "<t>.<body>">".
	webhookSignatureHeader = "X-Api-Portal-Signature"
)

// webhookWaitTimeout bounds the wait for a delivery the portal sends asynchronously.
var webhookWaitTimeout = 2 * time.Minute

// webhookPollInterval is how often the mock or the portal is asked again while a step waits.
var webhookPollInterval = 2 * time.Second

// registerPortalWebhookSteps binds the steps that receive the portal's webhook deliveries.
func (s *Steps) registerPortalWebhookSteps(sc stepRegistrar) {
	sc.Step(`^I use a webhook receiver of the scenario's own$`, s.useWebhookReceiver)
	sc.Step(`^the webhook receiver should get an? "([^"]*)" event containing "([^"]*)"$`, s.awaitWebhookEvent)
	sc.Step(`^the webhook receiver should get no "([^"]*)" event containing "([^"]*)"$`, s.assertNoWebhookEvent)
	sc.Step(`^the webhook receiver's deliveries are cleared$`, s.clearWebhookReceiver)
	sc.Step(`^the webhook receiver's "([^"]*)" event containing "([^"]*)" should be signed with "([^"]*)"$`, s.assertWebhookSigned)
	sc.Step(`^the portal webhook subscriber "([^"]*)" should have a "([^"]*)" delivery that is "([^"]*)"$`, s.awaitPortalDelivery)
}

// webhookReceiver is the scenario's partition of the webhook mock.
func webhookReceiver(ctx context.Context) (base, partition string, err error) {
	if base, err = testbenchURL(webhookReceiverEnv, defaultWebhookReceiver); err != nil {
		return "", "", err
	}
	if partition, err = requiredValue(ctx, keyWebhookPartition); err != nil {
		return "", "", fmt.Errorf("the scenario has no webhook receiver of its own: %w", err)
	}
	return base, partition, nil
}

// useWebhookReceiver gives the scenario a partition of the webhook mock no other scenario
// delivers to, and keeps the URL a subscriber delivers to it at.
func (s *Steps) useWebhookReceiver(ctx context.Context) error {
	base, err := testbenchURL(webhookReceiverEnv, defaultWebhookReceiver)
	if err != nil {
		return err
	}
	if err := generateResourceAndStore(ctx, "syn-hook", keyWebhookPartition); err != nil {
		return err
	}
	partition, err := requiredValue(ctx, keyWebhookPartition)
	if err != nil {
		return err
	}
	return tcontext.Set(ctx, keyWebhookURL, base+"/"+url.PathEscape(partition)+"/webhook")
}

// webhookDelivery is one delivery the webhook mock received.
type webhookDelivery struct {
	Headers map[string][]string `json:"headers"`
	Body    json.RawMessage     `json:"body"`
}

// header returns the first value of a header of the delivery, matched without regard to case.
func (d webhookDelivery) header(name string) string {
	for key, values := range d.Headers {
		if strings.EqualFold(key, name) && len(values) > 0 {
			return values[0]
		}
	}
	return ""
}

// awaitDeliveries asks the scenario's partition of the mock for its deliveries of an event type
// until accept finds one, and returns that delivery.
func (s *Steps) awaitDeliveries(ctx context.Context, eventType string, accept func(webhookDelivery) bool) (webhookDelivery, error) {
	base, partition, err := webhookReceiver(ctx)
	if err != nil {
		return webhookDelivery{}, err
	}
	endpoint := base + "/" + url.PathEscape(partition) + "/test/deliveries?eventType=" + url.QueryEscape(eventType)
	type found struct {
		delivery webhookDelivery
		ok       bool
	}
	result, err := retry.Until(ctx, retry.Options{Timeout: webhookWaitTimeout, Interval: webhookPollInterval},
		func(ctx context.Context) (found, error) {
			resp, err := s.client.Do(ctx, httpx.Request{Method: http.MethodGet, URL: endpoint}, 0, 0)
			if err != nil {
				return found{}, retry.Transient(err)
			}
			if resp.StatusCode != http.StatusOK {
				return found{}, retry.Transient(fmt.Errorf("the webhook mock answered %d", resp.StatusCode))
			}
			var deliveries []webhookDelivery
			if err := json.Unmarshal(resp.Body, &deliveries); err != nil {
				return found{}, fmt.Errorf("decoding the webhook mock's deliveries: %w", err)
			}
			for i := len(deliveries) - 1; i >= 0; i-- {
				if accept(deliveries[i]) {
					return found{delivery: deliveries[i], ok: true}, nil
				}
			}
			return found{}, nil
		}, func(f found) bool { return f.ok })
	if err != nil {
		return webhookDelivery{}, err
	}
	if !result.ok {
		return webhookDelivery{}, fmt.Errorf("no %q delivery matched", eventType)
	}
	return result.delivery, nil
}

// awaitWebhookEvent waits for a delivery of the event type whose body holds the marker, and
// publishes its body for the assertions that follow.
func (s *Steps) awaitWebhookEvent(ctx context.Context, eventType, marker string) error {
	eventType, marker, err := expandPair(ctx, eventType, marker)
	if err != nil {
		return err
	}
	httpx.ClearPublished(ctx)
	delivery, err := s.awaitDeliveries(ctx, eventType, func(d webhookDelivery) bool {
		return bytes.Contains(d.Body, []byte(marker))
	})
	if err != nil {
		return fmt.Errorf("waiting for a %q event containing %q: %w", eventType, marker, err)
	}
	return s.publishPortalAnswer(ctx, &httpx.Response{StatusCode: http.StatusOK, Method: http.MethodPost,
		URL: "webhook receiver", Body: delivery.Body})
}

// assertNoWebhookEvent watches the scenario's partition for the whole wait and fails if a delivery
// of the event type whose body holds the marker arrives. It is the counterpart of an action that
// should report nothing, so it follows that action.
func (s *Steps) assertNoWebhookEvent(ctx context.Context, eventType, marker string) error {
	eventType, marker, err := expandPair(ctx, eventType, marker)
	if err != nil {
		return err
	}
	delivery, err := s.awaitDeliveries(ctx, eventType, func(d webhookDelivery) bool {
		return bytes.Contains(d.Body, []byte(marker))
	})
	if err == nil {
		return fmt.Errorf("a %q event containing %q was delivered: %s", eventType, marker, delivery.Body)
	}
	if strings.Contains(err.Error(), "delivery matched") {
		return nil
	}
	return err
}

// clearWebhookReceiver empties the scenario's partition of the webhook mock, so a later wait sees
// only what is delivered after it.
func (s *Steps) clearWebhookReceiver(ctx context.Context) error {
	base, partition, err := webhookReceiver(ctx)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(ctx, httpx.Request{Method: http.MethodPost, URL: base + "/" + url.PathEscape(partition) + "/test/reset"}, 0, 0)
	if err != nil {
		return err
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return fmt.Errorf("clearing the webhook receiver: the mock answered %d", resp.StatusCode)
	}
	return nil
}

// assertWebhookSigned waits for a delivery of the event type whose body holds the marker and is
// signed with the secret.
func (s *Steps) assertWebhookSigned(ctx context.Context, eventType, marker, secret string) error {
	eventType, marker, err := expandPair(ctx, eventType, marker)
	if err != nil {
		return err
	}
	if secret, err = expandCloudValue(ctx, secret); err != nil {
		return err
	}
	if secret == "" {
		return fmt.Errorf("a webhook signature is checked against a secret")
	}
	if _, err := s.awaitDeliveries(ctx, eventType, func(d webhookDelivery) bool {
		return bytes.Contains(d.Body, []byte(marker)) && validWebhookSignature(secret, d.Body, d.header(webhookSignatureHeader))
	}); err != nil {
		return fmt.Errorf("waiting for a %q event containing %q signed with the secret: %w", eventType, marker, err)
	}
	return nil
}

// validWebhookSignature checks a "t=<unix seconds>,v1=<hex>" signature: v1 is the HMAC-SHA256,
// keyed with the secret, of the timestamp, a dot and the body.
func validWebhookSignature(secret string, body []byte, header string) bool {
	parts := strings.Split(header, ",")
	if len(parts) != 2 {
		return false
	}
	values := make(map[string]string, 2)
	for _, part := range parts {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok || key == "" || value == "" {
			return false
		}
		values[key] = value
	}
	timestamp := values["t"]
	if _, err := strconv.ParseInt(timestamp, 10, 64); err != nil {
		return false
	}
	want := values["v1"]
	if len(want) != sha256.Size*2 {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(timestamp + "."))
	_, _ = mac.Write(body)
	return hmac.Equal([]byte(hex.EncodeToString(mac.Sum(nil))), []byte(want))
}

// awaitPortalDelivery asks the portal, as its administrator, for a subscriber's deliveries until
// one of the event type has the status, and publishes the list.
func (s *Steps) awaitPortalDelivery(ctx context.Context, subscriber, eventType, status string) error {
	subscriber, eventType, err := expandPair(ctx, subscriber, eventType)
	if err != nil {
		return err
	}
	browser, err := portalAdminBrowser(ctx)
	if err != nil {
		return err
	}
	path := "/webhook-subscribers/" + url.PathEscape(subscriber) + "/deliveries"
	httpx.ClearPublished(ctx)
	resp, err := retry.Until(ctx, retry.Options{Timeout: webhookWaitTimeout, Interval: webhookPollInterval},
		func(ctx context.Context) (*httpx.Response, error) {
			resp, err := browser.apiRequest(ctx, http.MethodGet, path, nil)
			if err != nil {
				return nil, retry.Transient(err)
			}
			return resp, nil
		}, func(resp *httpx.Response) bool { return resp != nil && hasDelivery(resp, eventType, status) })
	if err != nil {
		return fmt.Errorf("waiting for subscriber %q's %q delivery to be %s: %w", subscriber, eventType, status, err)
	}
	if !hasDelivery(resp, eventType, status) {
		return fmt.Errorf("subscriber %q has no %q delivery that is %s: %s", subscriber, eventType, status, resp.Describe())
	}
	return s.publishPortalAnswer(ctx, resp)
}

// hasDelivery reports whether a portal delivery list holds one of the event type with the status.
func hasDelivery(resp *httpx.Response, eventType, status string) bool {
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var page struct {
		List []struct {
			EventType string `json:"eventType"`
			Status    string `json:"status"`
		} `json:"list"`
	}
	if json.Unmarshal(resp.Body, &page) != nil {
		return false
	}
	for _, delivery := range page.List {
		if delivery.EventType == eventType && delivery.Status == status {
			return true
		}
	}
	return false
}

// expandPair expands two step values.
func expandPair(ctx context.Context, first, second string) (string, string, error) {
	a, err := expandCloudValue(ctx, first)
	if err != nil {
		return "", "", err
	}
	b, err := expandCloudValue(ctx, second)
	if err != nil {
		return "", "", err
	}
	return a, b, nil
}

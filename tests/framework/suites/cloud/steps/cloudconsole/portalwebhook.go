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

package cloudconsole

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha3"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wso2/api-platform/tests/framework/core/cleanup"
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

	// webhookSecretHashLabel prefixes a subscriber's secret before the SHA3-256 that makes an event's
	// secret_hash, and webhookFieldKeyInfo is the HKDF info that derives the key an encrypted field
	// is sealed with. Both are the API Portal's (envelopeCrypto.js), as the on-premises steps pin.
	webhookSecretHashLabel = "api-portal-webhook-secret-hash-v1:"
	webhookFieldKeyInfo    = "api-portal-webhook-field-encryption-v1"
)

// webhookWaitTimeout bounds the wait for a delivery the portal sends asynchronously.
var webhookWaitTimeout = 2 * time.Minute

// webhookQuietWindow is how long a step watches for a delivery that should not come. The portal
// polls for events every 2 seconds and sends each once, with a 10-second request timeout.
var webhookQuietWindow = 20 * time.Second

// webhookPollInterval is how often the mock or the portal is asked again while a step waits.
var webhookPollInterval = 2 * time.Second

// registerPortalWebhookSteps binds the steps that receive the portal's webhook deliveries.
func (s *Steps) registerPortalWebhookSteps(sc stepRegistrar) {
	sc.Step(`^I use a webhook receiver of the scenario's own$`, s.useWebhookReceiver)
	sc.Step(`^the webhook receiver should get an? "([^"]*)" event containing "([^"]*)"$`, s.awaitWebhookEvent)
	sc.Step(`^the webhook receiver should get no "([^"]*)" event containing "([^"]*)"$`, s.assertNoWebhookEvent)
	sc.Step(`^the webhook receiver's deliveries are cleared$`, s.clearWebhookReceiver)
	sc.Step(`^the webhook receiver's "([^"]*)" event containing "([^"]*)" should be signed with "([^"]*)"$`, s.assertWebhookSigned)
	sc.Step(`^the portal webhook subscriber "([^"]*)" should get no "([^"]*)" delivery within (\d+) seconds$`, s.assertNoPortalDelivery)
	sc.Step(`^the portal webhook subscriber "([^"]*)" should have a "([^"]*)" delivery for "([^"]*)" that is "([^"]*)"(?: with HTTP status (\d+))?$`,
		s.awaitPortalDelivery)
	sc.Step(`^I store the webhook secret hash of "([^"]*)" as "([^"]*)"$`, s.storeWebhookSecretHash)
	sc.Step(`^the webhook receiver's deliveries containing "([^"]*)" should be (\d+) of types "([^"]*)", each carrying its event headers and envelope$`,
		s.assertWebhookEnvelopes)
	sc.Step(`^the webhook receiver's event field "([^"]*)" should decrypt to "([^"]*)" with "([^"]*)"$`, s.assertWebhookFieldDecrypts)
	sc.Step(`^the portal webhook event "([^"]*)" should reach status "([^"]*)"$`, s.awaitPortalEventStatus)
	sc.Step(`^the cloud API response should hold a delivery to "([^"]*)" that is "([^"]*)"$`, s.assertEventDelivery)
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

// kindWebhookPartition resets a scenario's partition of the webhook mock, which otherwise keeps its
// deliveries for good. It goes after the subscribers (kindPortalAdminResource), so no delivery
// arrives once the partition is reset.
var kindWebhookPartition = cleanup.Kind{Name: "webhook-partition", Order: 32}

// useWebhookReceiver gives the scenario a partition of the webhook mock no other scenario
// delivers to, keeps the URL a subscriber delivers to it at, and registers the partition to be
// reset when the scenario ends.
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
	if err := cleanup.Register(ctx, cleanup.Resource{Kind: kindWebhookPartition, ID: partition, Actor: resourceActor,
		Description: "webhook mock partition " + partition}); err != nil {
		return fmt.Errorf("registering webhook mock partition %q for cleanup: %w", partition, err)
	}
	return tcontext.Set(ctx, keyWebhookURL, base+"/"+url.PathEscape(partition)+"/webhook")
}

// resetWebhookPartition empties a partition of the webhook mock.
func resetWebhookPartition(ctx context.Context, client *httpx.Client, base, partition string) error {
	resp, err := client.Do(ctx, httpx.Request{Method: http.MethodPost, URL: base + "/" + url.PathEscape(partition) + "/test/reset"}, 0, 0)
	if err != nil {
		return err
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return fmt.Errorf("resetting webhook mock partition %q: the mock answered %d", partition, resp.StatusCode)
	}
	return nil
}

// webhookPartitionDeleter resets a scenario's partition of the webhook mock.
func webhookPartitionDeleter(client *httpx.Client) cleanup.Deleter {
	return func(ctx context.Context, resource cleanup.Resource) error {
		base, err := testbenchURL(webhookReceiverEnv, defaultWebhookReceiver)
		if err != nil {
			return err
		}
		return resetWebhookPartition(ctx, client, base, resource.ID)
	}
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
// until accept finds one, and returns that delivery. A type ending in ".*", such as
// "subscription.*", matches every event type with that prefix.
func (s *Steps) awaitDeliveries(ctx context.Context, eventType string, accept func(webhookDelivery) bool) (webhookDelivery, error) {
	endpoint, accept, err := deliveriesQuery(ctx, eventType, accept)
	if err != nil {
		return webhookDelivery{}, err
	}
	type found struct {
		delivery webhookDelivery
		ok       bool
	}
	result, err := retry.Until(ctx, retry.Options{Timeout: webhookWaitTimeout, Interval: webhookPollInterval},
		func(ctx context.Context) (found, error) {
			deliveries, err := s.fetchDeliveries(ctx, endpoint)
			if err != nil {
				return found{}, err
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

// deliveriesQuery returns the scenario's endpoint for deliveries of an event type, and accept
// narrowed to that type when the type is a family such as "subscription.*".
func deliveriesQuery(ctx context.Context, eventType string, accept func(webhookDelivery) bool) (string, func(webhookDelivery) bool, error) {
	base, partition, err := webhookReceiver(ctx)
	if err != nil {
		return "", nil, err
	}
	endpoint := base + "/" + url.PathEscape(partition) + "/test/deliveries?eventType=" + url.QueryEscape(eventType)
	if prefix, family := strings.CutSuffix(eventType, "*"); family && strings.HasSuffix(prefix, ".") {
		endpoint = base + "/" + url.PathEscape(partition) + "/test/deliveries"
		matches := accept
		accept = func(d webhookDelivery) bool {
			var envelope struct {
				EventType string `json:"event_type"`
			}
			return json.Unmarshal(d.Body, &envelope) == nil && strings.HasPrefix(envelope.EventType, prefix) && matches(d)
		}
	}
	return endpoint, accept, nil
}

// fetchDeliveries reads a list of the webhook mock's deliveries. A failed or refused read is
// transient, so a wait asks again.
func (s *Steps) fetchDeliveries(ctx context.Context, endpoint string) ([]webhookDelivery, error) {
	resp, err := s.client.Do(ctx, httpx.Request{Method: http.MethodGet, URL: endpoint}, 0, 0)
	if err != nil {
		return nil, retry.Transient(err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, retry.Transient(fmt.Errorf("the webhook mock answered %d", resp.StatusCode))
	}
	var deliveries []webhookDelivery
	if err := json.Unmarshal(resp.Body, &deliveries); err != nil {
		return nil, fmt.Errorf("decoding the webhook mock's deliveries: %w", err)
	}
	return deliveries, nil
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

// assertNoWebhookEvent watches the scenario's partition for webhookQuietWindow and fails as soon as
// a delivery of the event type whose body holds the marker arrives. It is the counterpart of an
// action that should report nothing, so it follows that action. It also fails when the last read
// of the mock failed, since the window's end was then not observed.
func (s *Steps) assertNoWebhookEvent(ctx context.Context, eventType, marker string) error {
	eventType, marker, err := expandPair(ctx, eventType, marker)
	if err != nil {
		return err
	}
	endpoint, accept, err := deliveriesQuery(ctx, eventType, func(d webhookDelivery) bool {
		return bytes.Contains(d.Body, []byte(marker))
	})
	if err != nil {
		return err
	}
	var lastErr error
	delivered, err := retry.Never(ctx, retry.Options{Fast: true, Interval: webhookPollInterval}, webhookQuietWindow,
		func(ctx context.Context) (*webhookDelivery, error) {
			deliveries, err := s.fetchDeliveries(ctx, endpoint)
			lastErr = err
			if err != nil {
				return nil, err
			}
			for i := range deliveries {
				if accept(deliveries[i]) {
					return &deliveries[i], nil
				}
			}
			return nil, nil
		}, func(d *webhookDelivery) bool { return d != nil })
	if delivered != nil {
		return fmt.Errorf("a %q event containing %q was delivered: %s", eventType, marker, delivered.Body)
	}
	if err != nil {
		return fmt.Errorf("watching for a %q event containing %q: %w", eventType, marker, err)
	}
	if lastErr != nil {
		return fmt.Errorf("the webhook mock's last read failed, so the quiet window was not observed to its end: %w", lastErr)
	}
	return nil
}

// clearWebhookReceiver empties the scenario's partition of the webhook mock, so a later wait sees
// only what is delivered after it.
func (s *Steps) clearWebhookReceiver(ctx context.Context) error {
	base, partition, err := webhookReceiver(ctx)
	if err != nil {
		return err
	}
	return resetWebhookPartition(ctx, s.client, base, partition)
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
// one that the scenario's own receiver got for the marker, of the event type, has the status and,
// when httpStatus is given, last answered with that HTTP status. It publishes the list. The portal
// delivers every event of the shared portal to a matching subscriber, so only a delivery whose
// delivery id the receiver recorded with the marker in its body counts: another scenario's event
// of the same type cannot satisfy the wait.
func (s *Steps) awaitPortalDelivery(ctx context.Context, subscriber, eventType, marker, status, httpStatus string) error {
	subscriber, eventType, err := expandPair(ctx, subscriber, eventType)
	if err != nil {
		return err
	}
	if marker, err = expandCloudValue(ctx, marker); err != nil {
		return err
	}
	if marker == "" {
		return fmt.Errorf("a delivery is matched to the scenario's event by a marker")
	}
	browser, err := portalAdminBrowser(ctx)
	if err != nil {
		return err
	}
	base, partition, err := webhookReceiver(ctx)
	if err != nil {
		return err
	}
	received := base + "/" + url.PathEscape(partition) + "/test/deliveries?eventType=" + url.QueryEscape(eventType)
	path := "/webhook-subscribers/" + url.PathEscape(subscriber) + "/deliveries"
	httpx.ClearPublished(ctx)
	var ids map[string]bool
	resp, err := retry.Until(ctx, retry.Options{Timeout: webhookWaitTimeout, Interval: webhookPollInterval},
		func(ctx context.Context) (*httpx.Response, error) {
			deliveries, err := s.fetchDeliveries(ctx, received)
			if err != nil {
				return nil, err
			}
			ids = receivedDeliveryIDs(deliveries, marker)
			resp, err := browser.apiRequest(ctx, http.MethodGet, path, nil)
			if err != nil {
				return nil, retry.Transient(err)
			}
			return resp, nil
		}, func(resp *httpx.Response) bool {
			return resp != nil && hasDelivery(resp, ids, eventType, status, httpStatus)
		})
	if err != nil {
		return fmt.Errorf("waiting for subscriber %q's %q delivery for %q to be %s: %w", subscriber, eventType, marker, status, err)
	}
	if !hasDelivery(resp, ids, eventType, status, httpStatus) {
		return fmt.Errorf("subscriber %q has no %q delivery for %q that is %s%s (the receiver got %d for it): %s",
			subscriber, eventType, marker, status, withHTTPStatus(httpStatus), len(ids), resp.Describe())
	}
	return s.publishPortalAnswer(ctx, resp)
}

// receivedDeliveryIDs returns the delivery ids of the receiver's deliveries whose body holds the marker.
func receivedDeliveryIDs(deliveries []webhookDelivery, marker string) map[string]bool {
	ids := map[string]bool{}
	for _, delivery := range deliveries {
		if id := delivery.header("X-Api-Portal-Delivery-Id"); id != "" && bytes.Contains(delivery.Body, []byte(marker)) {
			ids[id] = true
		}
	}
	return ids
}

func withHTTPStatus(httpStatus string) string {
	if httpStatus == "" {
		return ""
	}
	return " with HTTP status " + httpStatus
}

// hasDelivery reports whether a portal delivery list holds a delivery whose id is one of ids, of the
// event type, with the status and, when httpStatus is given, whose last answer from its target was
// that status.
func hasDelivery(resp *httpx.Response, ids map[string]bool, eventType, status, httpStatus string) bool {
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var page struct {
		List []struct {
			DeliveryID     string      `json:"deliveryId"`
			EventType      string      `json:"eventType"`
			Status         string      `json:"status"`
			LastHTTPStatus json.Number `json:"lastHttpStatus"`
		} `json:"list"`
	}
	if json.Unmarshal(resp.Body, &page) != nil {
		return false
	}
	for _, delivery := range page.List {
		if ids[delivery.DeliveryID] && delivery.EventType == eventType && delivery.Status == status &&
			(httpStatus == "" || delivery.LastHTTPStatus.String() == httpStatus) {
			return true
		}
	}
	return false
}

// assertNoPortalDelivery watches a subscriber's deliveries, as the portal administrator, for the
// given seconds, and fails as soon as one of the event type appears. A type ending in ".*" matches
// every type with that prefix. A misrouted delivery can be recorded after a correctly routed one,
// so a single read straight after the positive control proves nothing.
func (s *Steps) assertNoPortalDelivery(ctx context.Context, subscriber, eventType string, seconds int) error {
	subscriber, eventType, err := expandPair(ctx, subscriber, eventType)
	if err != nil {
		return err
	}
	if seconds < 1 {
		return fmt.Errorf("a subscriber is watched for at least a second, got %d", seconds)
	}
	browser, err := portalAdminBrowser(ctx)
	if err != nil {
		return err
	}
	matches := func(got string) bool { return got == eventType }
	if prefix, family := strings.CutSuffix(eventType, "*"); family && strings.HasSuffix(prefix, ".") {
		matches = func(got string) bool { return strings.HasPrefix(got, prefix) }
	}
	path := "/webhook-subscribers/" + url.PathEscape(subscriber) + "/deliveries"
	deadline := time.Now().Add(time.Duration(seconds) * time.Second)
	for {
		resp, err := browser.apiRequest(ctx, http.MethodGet, path, nil)
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("reading subscriber %q's deliveries: %w", subscriber, answerError(resp))
		}
		var page struct {
			List []struct {
				DeliveryID string `json:"deliveryId"`
				EventType  string `json:"eventType"`
			} `json:"list"`
		}
		if err := json.Unmarshal(resp.Body, &page); err != nil {
			return fmt.Errorf("decoding subscriber %q's deliveries: %w", subscriber, err)
		}
		for _, delivery := range page.List {
			if matches(delivery.EventType) {
				return fmt.Errorf("subscriber %q was sent a %q delivery (%s), which it did not ask for", subscriber, delivery.EventType, delivery.DeliveryID)
			}
		}
		if time.Now().After(deadline) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(webhookPollInterval):
		}
	}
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

// storeWebhookSecretHash keeps the secret_hash an event sent to a subscriber with the secret
// carries: the hex SHA3-256 of the API Portal's label and the secret.
func (s *Steps) storeWebhookSecretHash(ctx context.Context, secret, key string) error {
	secret, err := expandCloudValue(ctx, secret)
	if err != nil {
		return err
	}
	if secret == "" {
		return fmt.Errorf("a secret hash is made from a secret")
	}
	return tcontext.Set(ctx, strings.TrimSpace(key), webhookSecretHash(secret))
}

func webhookSecretHash(secret string) string {
	sum := sha3.Sum256([]byte(webhookSecretHashLabel + secret))
	return hex.EncodeToString(sum[:])
}

// assertWebhookEnvelopes waits until the scenario's partition holds want deliveries whose body
// holds the marker, then checks that there are exactly that many and that each carries its event
// in its headers and the event envelope in its body.
func (s *Steps) assertWebhookEnvelopes(ctx context.Context, marker string, want int, types string) error {
	marker, err := expandCloudValue(ctx, marker)
	if err != nil {
		return err
	}
	if marker == "" || want <= 0 {
		return fmt.Errorf("an envelope check needs a marker and a positive count")
	}
	base, partition, err := webhookReceiver(ctx)
	if err != nil {
		return err
	}
	endpoint := base + "/" + url.PathEscape(partition) + "/test/deliveries"
	matched, err := retry.Until(ctx, retry.Options{Timeout: webhookWaitTimeout, Interval: webhookPollInterval},
		func(ctx context.Context) ([]webhookDelivery, error) {
			deliveries, err := s.fetchDeliveries(ctx, endpoint)
			if err != nil {
				return nil, err
			}
			var matched []webhookDelivery
			for _, delivery := range deliveries {
				if bytes.Contains(delivery.Body, []byte(marker)) {
					matched = append(matched, delivery)
				}
			}
			return matched, nil
		}, func(matched []webhookDelivery) bool { return len(matched) >= want })
	if err != nil {
		return fmt.Errorf("waiting for %d deliveries containing %q: %w", want, marker, err)
	}
	if len(matched) != want {
		return fmt.Errorf("%d deliveries contain %q, want %d", len(matched), marker, want)
	}
	if err := checkWebhookEnvelopes(matched); err != nil {
		return err
	}
	if types == "" {
		return nil
	}
	return checkWebhookEventTypes(matched, strings.Split(types, ","))
}

// checkWebhookEventTypes checks that the deliveries are exactly one of each event type, in any
// order, so two of one type cannot stand in for a missing one.
func checkWebhookEventTypes(deliveries []webhookDelivery, want []string) error {
	var got []string
	for _, delivery := range deliveries {
		var envelope struct {
			EventType string `json:"event_type"`
		}
		_ = json.Unmarshal(delivery.Body, &envelope)
		got = append(got, envelope.EventType)
	}
	expected := make([]string, 0, len(want))
	for _, eventType := range want {
		expected = append(expected, strings.TrimSpace(eventType))
	}
	slices.Sort(got)
	slices.Sort(expected)
	if !slices.Equal(got, expected) {
		return fmt.Errorf("the deliveries are of types %v, want %v", got, expected)
	}
	return nil
}

// checkWebhookEnvelopes checks that each delivery is a JSON event envelope (event_id, event_type,
// an RFC 3339 occurred_at, org.ref_id, an encrypted_fields list and a data object) whose event
// type and id its headers repeat, under a delivery id no other delivery has.
func checkWebhookEnvelopes(deliveries []webhookDelivery) error {
	seen := map[string]bool{}
	for i, delivery := range deliveries {
		var envelope struct {
			EventID    string `json:"event_id"`
			EventType  string `json:"event_type"`
			OccurredAt string `json:"occurred_at"`
			Org        struct {
				RefID string `json:"ref_id"`
			} `json:"org"`
			EncryptedFields json.RawMessage `json:"encrypted_fields"`
			Data            json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(delivery.Body, &envelope); err != nil {
			return fmt.Errorf("delivery %d is not an event envelope: %w", i+1, err)
		}
		if envelope.EventID == "" || envelope.EventType == "" {
			return fmt.Errorf("delivery %d has no event_id or event_type", i+1)
		}
		label := fmt.Sprintf("delivery %d (%s)", i+1, envelope.EventType)
		if got := delivery.header("Content-Type"); !strings.HasPrefix(got, "application/json") {
			return fmt.Errorf("%s: Content-Type is %q, want application/json", label, got)
		}
		if got := delivery.header("X-Api-Portal-Event"); got != envelope.EventType {
			return fmt.Errorf("%s: X-Api-Portal-Event is %q, want %q", label, got, envelope.EventType)
		}
		if got := delivery.header("X-Api-Portal-Event-Id"); got != envelope.EventID {
			return fmt.Errorf("%s: X-Api-Portal-Event-Id is %q, want %q", label, got, envelope.EventID)
		}
		id := delivery.header("X-Api-Portal-Delivery-Id")
		if id == "" {
			return fmt.Errorf("%s: X-Api-Portal-Delivery-Id is missing", label)
		}
		if seen[id] {
			return fmt.Errorf("%s: X-Api-Portal-Delivery-Id %q repeats another delivery's", label, id)
		}
		seen[id] = true
		if _, err := time.Parse(time.RFC3339, envelope.OccurredAt); err != nil {
			return fmt.Errorf("%s: occurred_at %q is not RFC 3339", label, envelope.OccurredAt)
		}
		if strings.TrimSpace(envelope.Org.RefID) == "" {
			return fmt.Errorf("%s: org.ref_id is missing", label)
		}
		var encrypted []string
		if err := json.Unmarshal(envelope.EncryptedFields, &encrypted); err != nil || encrypted == nil {
			return fmt.Errorf("%s: encrypted_fields is not a list", label)
		}
		var data map[string]any
		if err := json.Unmarshal(envelope.Data, &data); err != nil || data == nil {
			return fmt.Errorf("%s: data is not an object", label)
		}
	}
	return nil
}

// assertWebhookFieldDecrypts opens an encrypted field of the published event with the secret
// and compares it with the expected value, never reporting either.
func (s *Steps) assertWebhookFieldDecrypts(ctx context.Context, field, expected, secret string) error {
	expected, secret, err := expandPair(ctx, expected, secret)
	if err != nil {
		return err
	}
	if field == "" || secret == "" {
		return fmt.Errorf("an encrypted field is opened with a secret")
	}
	response, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	var document any
	if err := json.Unmarshal(response.Body, &document); err != nil {
		return fmt.Errorf("the published event is not JSON: %w", err)
	}
	value, present := documentPath(document, field)
	if !present {
		return fmt.Errorf("the event has no %q", field)
	}
	sealed, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("the event's %q is not an encrypted envelope", field)
	}
	plain, err := openWebhookField(secret, sealed)
	if err != nil {
		return fmt.Errorf("opening the event's %q: %w", field, err)
	}
	if subtle.ConstantTimeCompare([]byte(plain), []byte(expected)) != 1 {
		return fmt.Errorf("the event's %q does not open to the expected value", field)
	}
	return nil
}

// openWebhookField opens an AES-256-GCM envelope ({iv, tag, ciphertext}, base64) whose key is
// derived from the subscriber's secret with HKDF-SHA3-256.
func openWebhookField(secret string, sealed map[string]any) (string, error) {
	part := func(name string) ([]byte, error) {
		value, ok := sealed[name].(string)
		if !ok || value == "" {
			return nil, fmt.Errorf("the envelope has no %s", name)
		}
		decoded, err := base64.StdEncoding.DecodeString(value)
		if err != nil {
			return nil, fmt.Errorf("the envelope's %s is not base64", name)
		}
		return decoded, nil
	}
	iv, err := part("iv")
	if err != nil {
		return "", err
	}
	tag, err := part("tag")
	if err != nil {
		return "", err
	}
	ciphertext, err := part("ciphertext")
	if err != nil {
		return "", err
	}
	if len(iv) != 12 || len(tag) != 16 {
		return "", fmt.Errorf("the envelope's iv or tag has the wrong length")
	}
	key, err := hkdf.Key(sha3.New256, []byte(secret), nil, webhookFieldKeyInfo, 32)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	plain, err := gcm.Open(nil, iv, append(ciphertext, tag...), nil)
	if err != nil {
		return "", fmt.Errorf("the envelope does not open with the secret")
	}
	return string(plain), nil
}

// awaitPortalEventStatus asks the portal, as its administrator, for an event until it has the
// status, and publishes the event. An event that settles on another final status fails at once,
// since the portal never retries a delivery.
func (s *Steps) awaitPortalEventStatus(ctx context.Context, eventID, status string) error {
	eventID, status, err := expandPair(ctx, eventID, status)
	if err != nil {
		return err
	}
	if eventID == "" || status == "" {
		return fmt.Errorf("an event's status is awaited by its id")
	}
	browser, err := portalAdminBrowser(ctx)
	if err != nil {
		return err
	}
	httpx.ClearPublished(ctx)
	var observed string
	resp, err := retry.Until(ctx, retry.Options{Timeout: webhookWaitTimeout, Interval: webhookPollInterval},
		func(ctx context.Context) (*httpx.Response, error) {
			resp, err := browser.apiRequest(ctx, http.MethodGet, "/webhook-events/"+url.PathEscape(eventID), nil)
			if err != nil {
				return nil, retry.Transient(err)
			}
			if resp.StatusCode != http.StatusOK {
				return resp, nil
			}
			var event struct {
				Status string `json:"status"`
			}
			if err := json.Unmarshal(resp.Body, &event); err != nil {
				return nil, fmt.Errorf("decoding event %q: %w", eventID, err)
			}
			observed = event.Status
			if event.Status != status && (event.Status == "ALL_DELIVERED" || event.Status == "FAILED") {
				return nil, fmt.Errorf("event %q settled on %s, which %s can no longer follow", eventID, event.Status, status)
			}
			return resp, nil
		}, func(resp *httpx.Response) bool { return resp != nil && observed == status })
	if err != nil {
		return fmt.Errorf("waiting for event %q to be %s (last seen %q): %w", eventID, status, observed, err)
	}
	if observed != status {
		return fmt.Errorf("event %q is %q, want %s: %s", eventID, observed, status, resp.Describe())
	}
	return s.publishPortalAnswer(ctx, resp)
}

// assertEventDelivery checks that the published event lists a delivery to the target URL with
// the status. A delivery names its subscriber by an internal id, so the target identifies it.
func (s *Steps) assertEventDelivery(ctx context.Context, target, status string) error {
	target, status, err := expandPair(ctx, target, status)
	if err != nil {
		return err
	}
	response, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	var event struct {
		Deliveries []struct {
			TargetURL string `json:"targetUrl"`
			Status    string `json:"status"`
		} `json:"deliveries"`
	}
	if err := json.Unmarshal(response.Body, &event); err != nil {
		return fmt.Errorf("the response is not an event: %w (%s)", err, response.Describe())
	}
	for _, delivery := range event.Deliveries {
		if delivery.TargetURL == target && delivery.Status == status {
			return nil
		}
	}
	return fmt.Errorf("the event has no delivery to %q that is %s: %s", target, status, response.Describe())
}

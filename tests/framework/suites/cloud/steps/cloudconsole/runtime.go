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
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
)

// requestIDHeader is the header the gateway carries a request's correlation ID in.
const requestIDHeader = "X-Request-Id"

// generatedRequestID matches the UUID the gateway generates for a request that brings none.
var generatedRequestID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// registerRuntimeSteps binds the steps that send one data-plane request and check what the
// gateway answers: its headers, its body and what the echo backend received.
func (s *Steps) registerRuntimeSteps(sc stepRegistrar) {
	sc.Step(`^I send a "([^"]*)" request to "([^"]*)"$`, s.sendOnce)
	sc.Step(`^I send a "([^"]*)" request to "([^"]*)" with the header "([^"]*)" set to "([^"]*)"$`, s.sendOnceWithHeader)
	sc.Step(`^I send a "([^"]*)" request to "([^"]*)" with the headers:$`, s.sendOnceWithHeaders)
	sc.Step(`^I send a "([^"]*)" request to "([^"]*)" with a JSON body of (\d+) bytes$`, s.sendOnceWithJSONBody)
	sc.Step(`^I send a "([^"]*)" request to "([^"]*)" until it times out after (\d+) seconds with status (\d+)$`, s.sendUntilTimedOut)
	sc.Step(`^I send a "([^"]*)" request to "([^"]*)" until the response header "([^"]*)" is "([^"]*)"$`, s.sendUntilHeader)
	sc.Step(`^the response header "([^"]*)" should (be|not be|contain) "([^"]*)"$`, s.assertResponseHeader)
	sc.Step(`^I store the response (header|field) "([^"]*)" as "([^"]*)"$`, s.storeResponseValue)
	sc.Step(`^the response should carry a request ID the gateway generated$`, s.assertGeneratedRequestID)
	sc.Step(`^the response body should be empty$`, s.assertEmptyBody)
	sc.Step(`^the cloud API response should (report|not report) "([^"]*)"$`, s.assertResponseField)
	sc.Step(`^the echoed request header "([^"]*)" should be "([^"]*)"$`, s.assertEchoedHeader)
}

// sendOnce sends one data-plane request and publishes the answer, whatever its status.
func (s *Steps) sendOnce(ctx context.Context, method, target string) error {
	return s.sendDataPlaneOnce(ctx, httpx.Request{Method: method, URL: target})
}

func (s *Steps) sendOnceWithHeader(ctx context.Context, method, target, name, value string) error {
	// Cleared before the checks, so a step that sends nothing leaves no earlier answer to assert on.
	httpx.ClearPublished(ctx)
	resolved, err := expandCloudValue(ctx, value)
	if err != nil {
		return err
	}
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("sending %s request: a header name is required", method)
	}
	return s.sendDataPlaneOnce(ctx, httpx.Request{Method: method, URL: target, Headers: map[string]string{name: resolved}})
}

// sendOnceWithHeaders sends one data-plane request with the headers of a name and value table.
func (s *Steps) sendOnceWithHeaders(ctx context.Context, method, target string, table *godog.Table) error {
	httpx.ClearPublished(ctx)
	values, err := tableValues(table)
	if err != nil {
		return err
	}
	headers := make(map[string]string, len(values))
	seen := make(map[string]string, len(values))
	for name, value := range values {
		// Header names are case-insensitive, so two that differ only by case would leave the one
		// sent to map order.
		key := strings.ToLower(name)
		if previous, duplicate := seen[key]; duplicate {
			return fmt.Errorf("header %q duplicates %q: names differ only by case", name, previous)
		}
		seen[key] = name
		if headers[name], err = expandCloudValue(ctx, value); err != nil {
			return err
		}
	}
	return s.sendDataPlaneOnce(ctx, httpx.Request{Method: method, URL: target, Headers: headers})
}

// sendOnceWithJSONBody sends a JSON document of exactly size bytes: a string field padded to fill it.
func (s *Steps) sendOnceWithJSONBody(ctx context.Context, method, target string, size int) error {
	httpx.ClearPublished(ctx)
	body, err := jsonBodyOfSize(size)
	if err != nil {
		return err
	}
	return s.sendDataPlaneOnce(ctx, httpx.Request{Method: method, URL: target, Body: body, ContentType: "application/json"})
}

// sendUntilHeader sends a data-plane request until the answer carries a header with the value, so a
// scenario can wait for a route that only its own operation serves. An empty value waits for the
// header to be gone from a successful answer, not merely empty: a transient error answer carries no
// header either, so it does not end the wait.
func (s *Steps) sendUntilHeader(ctx context.Context, method, target, name, value string) error {
	want, err := expandCloudValue(ctx, value)
	if err != nil {
		return err
	}
	return s.sendRequestUntil(ctx, httpx.Request{Method: method, URL: target}, func(response *httpx.Response) bool {
		got, present := headerValue(response.Headers, name)
		if want == "" {
			return response.Succeeded() && !present
		}
		return present && got == want
	}, fmt.Sprintf("to answer with %s: %s", name, want))
}

// timeoutTolerance is how much sooner than the timeout an answer may arrive and still count as one.
const timeoutTolerance = 0.05

// timeoutOverhead is how much later than the timeout an answer may arrive: the client's round trip
// through the cloud edge to the gateway and back.
const timeoutOverhead = 3 * time.Second

// sendUntilTimedOut sends a data-plane request until the gateway answers with the status after at
// least the given number of seconds, less timeoutTolerance: a timeout the gateway waited out, not an
// immediate refusal.
func (s *Steps) sendUntilTimedOut(ctx context.Context, method, target string, seconds, want int) error {
	if seconds <= 0 {
		return fmt.Errorf("a timeout must be a positive number of seconds, got %d", seconds)
	}
	floor, ceiling := timeoutWindow(seconds)
	return s.sendRequestUntil(ctx, httpx.Request{Method: method, URL: target}, func(response *httpx.Response) bool {
		return response.StatusCode == want && response.Elapsed >= floor && response.Elapsed <= ceiling
	}, fmt.Sprintf("to time out after %ds with status %d", seconds, want))
}

// timeoutWindow is how long a timeout of the given seconds may take to be answered: no sooner than
// the timeout less timeoutTolerance, and no later than the timeout plus timeoutOverhead for the
// request's own round trip. The overhead is capped below the timeout itself, so a timeout that
// doubled never passes, however short.
func timeoutWindow(seconds int) (floor, ceiling time.Duration) {
	timeout := time.Duration(seconds) * time.Second
	return time.Duration(float64(timeout) * (1 - timeoutTolerance)), timeout + min(timeoutOverhead, timeout*9/10)
}

// jsonBodyOfSize returns a JSON object of exactly size bytes.
func jsonBodyOfSize(size int) ([]byte, error) {
	const frame = `{"padding":""}`
	if size < len(frame) {
		return nil, fmt.Errorf("a JSON body needs at least %d bytes, asked for %d", len(frame), size)
	}
	return []byte(`{"padding":"` + strings.Repeat("x", size-len(frame)) + `"}`), nil
}

func (s *Steps) sendDataPlaneOnce(ctx context.Context, request httpx.Request) error {
	httpx.ClearPublished(ctx)
	request, err := s.prepareDataPlaneRequest(ctx, request)
	if err != nil {
		return err
	}
	_, err = s.funnel.Send(ctx, request)
	return err
}

// publishedHeader returns the published response's header value and whether it was present.
func publishedHeader(ctx context.Context, name string) (string, bool, *httpx.Response, error) {
	response, err := httpx.Published(ctx)
	if err != nil {
		return "", false, nil, err
	}
	got, present := headerValue(response.Headers, name)
	return got, present, response, nil
}

// headerValue returns a header's values joined as one, as a header sent on one line would read, and
// whether it was present.
func headerValue(headers http.Header, name string) (string, bool) {
	values := headers.Values(name)
	return strings.Join(values, ", "), len(values) > 0
}

func (s *Steps) assertResponseHeader(ctx context.Context, name, relation, expected string) error {
	want, err := expandCloudValue(ctx, expected)
	if err != nil {
		return err
	}
	got, present, response, err := publishedHeader(ctx, name)
	if err != nil {
		return err
	}
	switch relation {
	case "be":
		if !present || got != want {
			return fmt.Errorf("header %q is %q, want %q (%s)", name, got, want, response.Describe())
		}
	case "not be":
		if present && got == want {
			return fmt.Errorf("header %q is %q, want anything else (%s)", name, got, response.Describe())
		}
	case "contain":
		if !present || !strings.Contains(got, want) {
			return fmt.Errorf("header %q is %q, want it to contain %q (%s)", name, got, want, response.Describe())
		}
	default:
		return fmt.Errorf("unsupported header relation %q", relation)
	}
	return nil
}

// storeResponseValue keeps a header of the published response, or a dotted field of its JSON body,
// under key.
func (s *Steps) storeResponseValue(ctx context.Context, kind, name, key string) error {
	if kind == "field" {
		return storeResponseField(ctx, name, key)
	}
	return s.storeResponseHeader(ctx, name, key)
}

// storeResponseField keeps a text or number field of the published JSON response under key.
func storeResponseField(ctx context.Context, path, key string) error {
	response, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	// Numbers stay as written: a float64 would round an id past 2^53.
	decoder := json.NewDecoder(bytes.NewReader(response.Body))
	decoder.UseNumber()
	var document any
	if err := decoder.Decode(&document); err != nil {
		return fmt.Errorf("the response is not JSON: %w (%s)", err, response.Describe())
	}
	if decoder.More() {
		return fmt.Errorf("the response is not one JSON value (%s)", response.Describe())
	}
	got, present := documentPath(document, path)
	switch value := got.(type) {
	case string:
		if present && value != "" {
			return tcontext.Set(ctx, key, value)
		}
	case json.Number:
		return tcontext.Set(ctx, key, value.String())
	}
	return fmt.Errorf("the response has no text or number %q to store (%s)", path, response.Describe())
}

func (s *Steps) storeResponseHeader(ctx context.Context, name, key string) error {
	got, present, response, err := publishedHeader(ctx, name)
	if err != nil {
		return err
	}
	if !present || got == "" {
		return fmt.Errorf("the response has no %q header to store (%s)", name, response.Describe())
	}
	return tcontext.Set(ctx, key, got)
}

func (s *Steps) assertGeneratedRequestID(ctx context.Context) error {
	got, _, response, err := publishedHeader(ctx, requestIDHeader)
	if err != nil {
		return err
	}
	if !generatedRequestID.MatchString(got) {
		return fmt.Errorf("the response's request ID %q is not one the gateway generated (%s)", got, response.Describe())
	}
	return nil
}

func (s *Steps) assertEmptyBody(ctx context.Context) error {
	response, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	if len(response.Body) != 0 {
		return fmt.Errorf("the response body has %d bytes, want none (%s)", len(response.Body), response.Describe())
	}
	return nil
}

// assertResponseField checks that a dotted path is present in, or absent from, the published JSON
// response. An absence is checked only in a JSON object: null, an array or a scalar holds no path,
// so it would pass any omission.
func (s *Steps) assertResponseField(ctx context.Context, relation, path string) error {
	response, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	var document any
	if err := json.Unmarshal(response.Body, &document); err != nil {
		return fmt.Errorf("the response is not JSON: %w (%s)", err, response.Describe())
	}
	if _, object := document.(map[string]any); relation == "not report" && !object {
		return fmt.Errorf("the response is not a JSON object (%s)", response.Describe())
	}
	_, present := documentPath(document, path)
	switch {
	case relation == "report" && !present:
		return fmt.Errorf("the response does not report %s (%s)", path, response.Describe())
	case relation == "not report" && present:
		// The value is what should not be there, such as a credential, so neither it nor the body is
		// repeated.
		return fmt.Errorf("the response (HTTP %d) reports %s, want it absent; its value and body are withheld",
			response.StatusCode, path)
	case relation != "report" && relation != "not report":
		return fmt.Errorf("unsupported field relation %q", relation)
	}
	return nil
}

func (s *Steps) assertEchoedHeader(ctx context.Context, name, expected string) error {
	want, err := expandCloudValue(ctx, expected)
	if err != nil {
		return err
	}
	response, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	got, present := echoedHeader(response.Body, name)
	if !present {
		return fmt.Errorf("the echoed request has no %q header: %s", name, response.Describe())
	}
	if got != want {
		return fmt.Errorf("the echoed request's %q header is %q, want %q", name, got, want)
	}
	return nil
}

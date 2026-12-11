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
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/cucumber/godog"

	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
)

// documentPath reads a dotted path of a decoded JSON document.
func documentPath(document any, path string) (any, bool) {
	current := document
	for _, part := range strings.Split(path, ".") {
		// A number names an element of an array: errors.0.message.
		if list, ok := current.([]any); ok {
			index, err := strconv.Atoi(part)
			if err != nil || index < 0 || index >= len(list) {
				return nil, false
			}
			current = list[index]
			continue
		}
		object, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		if current, ok = object[part]; !ok {
			return nil, false
		}
	}
	return current, true
}

// assertResponseReports checks fields of the published response against a table of dotted paths
// and expected values.
func (s *Steps) assertResponseReports(ctx context.Context, table *godog.Table) error {
	values, err := tableValues(table)
	if err != nil {
		return err
	}
	response, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	var document any
	if err := json.Unmarshal(response.Body, &document); err != nil {
		return fmt.Errorf("the response is not JSON: %w (%s)", err, response.Describe())
	}
	var differing []string
	for path, raw := range values {
		want, err := expandCloudValue(ctx, raw)
		if err != nil {
			return fmt.Errorf("expanding %q: %w", path, err)
		}
		got, present := documentPath(document, path)
		if !present || !sameValue(got, parseConfigCell(want)) {
			differing = append(differing, fmt.Sprintf("%s is %v, want %s", path, got, want))
		}
	}
	sort.Strings(differing)
	if len(differing) > 0 {
		return fmt.Errorf("the response does not report the expected fields: %s", strings.Join(differing, "; "))
	}
	return nil
}

// publishedDocument decodes the published response as JSON.
func publishedDocument(ctx context.Context) (any, *httpx.Response, error) {
	response, err := httpx.Published(ctx)
	if err != nil {
		return nil, nil, err
	}
	var document any
	if err := json.Unmarshal(response.Body, &document); err != nil {
		return nil, response, fmt.Errorf("the response is not JSON: %w (%s)", err, response.Describe())
	}
	return document, response, nil
}

// publishedListItem finds the item of a list in the published response whose field has the value,
// which the caller has expanded.
func publishedListItem(ctx context.Context, listPath, field, value string) (map[string]any, bool, *httpx.Response, error) {
	document, response, err := publishedDocument(ctx)
	if err != nil {
		return nil, false, response, err
	}
	list, present := documentPath(document, listPath)
	items, ok := list.([]any)
	if !present || !ok {
		return nil, false, response, fmt.Errorf("the response has no list %q (%s)", listPath, response.Describe())
	}
	for _, entry := range items {
		item, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if got, present := item[field]; present && fmt.Sprint(got) == value {
			return item, true, response, nil
		}
	}
	return nil, false, response, nil
}

// assertListHoldsItem checks whether a list in the published response holds an item whose field has
// the value.
func (s *Steps) assertListHoldsItem(ctx context.Context, listPath, should, field, value string) error {
	value, err := expandCloudValue(ctx, value)
	if err != nil {
		return err
	}
	_, found, response, err := publishedListItem(ctx, listPath, field, value)
	if err != nil {
		return err
	}
	switch {
	case should == "should" && !found:
		return fmt.Errorf("%s holds no item with %s %q (%s)", listPath, field, value, response.Describe())
	case should == "should not" && found:
		return fmt.Errorf("%s holds an item with %s %q (%s)", listPath, field, value, response.Describe())
	}
	return nil
}

// assertListItemReports checks fields of the item of a list in the published response whose field
// has the value, against a table of dotted paths and expected values.
func (s *Steps) assertListItemReports(ctx context.Context, listPath, field, value string, table *godog.Table) error {
	value, err := expandCloudValue(ctx, value)
	if err != nil {
		return err
	}
	item, found, response, err := publishedListItem(ctx, listPath, field, value)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("%s holds no item with %s %q (%s)", listPath, field, value, response.Describe())
	}
	differing, err := itemDifferences(ctx, item, table)
	if err != nil {
		return err
	}
	if len(differing) > 0 {
		return fmt.Errorf("the %s item with %s %q does not report the expected fields: %s", listPath, field, value,
			strings.Join(differing, "; "))
	}
	return nil
}

// itemDifferences compares an item's fields with a field-and-value table, and returns each field
// that differs, sorted. A cell is compared as the JSON value it spells, and a text field also as
// the cell's text.
func itemDifferences(ctx context.Context, item any, table *godog.Table) ([]string, error) {
	values, err := tableValues(table)
	if err != nil {
		return nil, err
	}
	var differing []string
	for path, raw := range values {
		want, err := expandCloudValue(ctx, raw)
		if err != nil {
			return nil, fmt.Errorf("expanding %q: %w", path, err)
		}
		got, present := documentPath(item, path)
		// A cell is compared as the text it spells, or as the JSON value it spells.
		if !present || !(reportsValue(got, want) || sameValue(got, parseConfigCell(want))) {
			differing = append(differing, fmt.Sprintf("%s is %v, want %s", path, got, want))
		}
	}
	sort.Strings(differing)
	return differing, nil
}

// reportsValue reports whether a field's value is the one a table spells; "null" spells a field
// that is present and null.
func reportsValue(got any, want string) bool {
	if got == nil {
		return want == "null"
	}
	return fmt.Sprint(got) == want
}

// assertListLength checks that a list of the published document holds exactly count items.
func (s *Steps) assertListLength(ctx context.Context, listPath string, count int) error {
	document, response, err := publishedDocument(ctx)
	if err != nil {
		return err
	}
	list, present := documentPath(document, listPath)
	items, ok := list.([]any)
	if !present || !ok {
		return fmt.Errorf("the response has no list %q (%s)", listPath, response.Describe())
	}
	if len(items) != count {
		return fmt.Errorf("%s holds %d items, want %d (%s)", listPath, len(items), count, response.Describe())
	}
	return nil
}

// assertListItemOmits checks that the item of a published list with the field's value does not
// report a field, such as a credential that must never be listed. The answer may carry that
// credential, so no failure quotes its body: each names the list, the item, the field and the status.
func (s *Steps) assertListItemOmits(ctx context.Context, listPath, field, value, omitted string) error {
	value, err := expandCloudValue(ctx, value)
	if err != nil {
		return err
	}
	response, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	var document any
	if err := json.Unmarshal(response.Body, &document); err != nil {
		return fmt.Errorf("the answer to the %s list is not JSON (HTTP %d)", listPath, response.StatusCode)
	}
	list, present := documentPath(document, listPath)
	items, ok := list.([]any)
	if !present || !ok {
		return fmt.Errorf("the answer has no list %q (HTTP %d)", listPath, response.StatusCode)
	}
	matched := false
	for _, entry := range items {
		item, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if got, present := item[field]; !present || fmt.Sprint(got) != value {
			continue
		}
		// Every row with the value is checked: a repeated row may be the one that carries it.
		matched = true
		if _, present := documentPath(item, omitted); present {
			return fmt.Errorf("the %s item with %s %q reports %s (HTTP %d)", listPath, field, value, omitted, response.StatusCode)
		}
	}
	if !matched {
		return fmt.Errorf("%s holds no item with %s %q (HTTP %d)", listPath, field, value, response.StatusCode)
	}
	return nil
}

// assertFieldMatches checks that a field of the published response matches a regular expression,
// anchored at both ends: a JSON string for "field", a JSON number, as it is written, for "number".
// A field of the other type fails, so a number that turned into text is caught.
func (s *Steps) assertFieldMatches(ctx context.Context, kind, path, pattern string) error {
	expression, err := regexp.Compile("^(?:" + pattern + ")$")
	if err != nil {
		return fmt.Errorf("invalid pattern %q: %w", pattern, err)
	}
	document, response, err := publishedDocument(ctx)
	if err != nil {
		return err
	}
	got, present := documentPath(document, path)
	var text string
	switch value := got.(type) {
	case string:
		text, present = value, present && kind == "field"
	case float64:
		// A JSON number is matched as it is written, without a fraction when it has none.
		text, present = strconv.FormatFloat(value, 'f', -1, 64), present && kind == "number"
	default:
		present = false
	}
	if !present {
		return fmt.Errorf("the response has no %s %s (%s)", map[string]string{"field": "text", "number": "number"}[kind], path, response.Describe())
	}
	if !expression.MatchString(text) {
		return fmt.Errorf("%s is %q, which does not match %s", path, text, pattern)
	}
	return nil
}

// noteListField adds the field of every item of a list in the published response to the values
// noted under key, so a scenario can check what several pages held together.
func (s *Steps) noteListField(ctx context.Context, field, listPath, key string) error {
	document, response, err := publishedDocument(ctx)
	if err != nil {
		return err
	}
	list, present := documentPath(document, listPath)
	items, ok := list.([]any)
	if !present || !ok {
		return fmt.Errorf("the answer has no list %q (HTTP %d)", listPath, response.StatusCode)
	}
	noted := strings.Fields(optionalValue(ctx, key))
	for _, entry := range items {
		item, _ := entry.(map[string]any)
		value, _ := item[field].(string)
		if value == "" {
			return fmt.Errorf("an item of %s has no text %q (HTTP %d)", listPath, field, response.StatusCode)
		}
		noted = append(noted, value)
	}
	return tcontext.Set(ctx, key, strings.Join(noted, " "))
}

// assertNotedValues checks the values noted under key are the comma-separated expected ones, each
// exactly once, in any order.
func (s *Steps) assertNotedValues(ctx context.Context, key, expected string) error {
	expected, err := expandCloudValue(ctx, expected)
	if err != nil {
		return err
	}
	want := strings.Split(expected, ",")
	got := strings.Fields(optionalValue(ctx, key))
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		return fmt.Errorf("the values noted under %q are %v, want %v, each once", key, got, want)
	}
	return nil
}

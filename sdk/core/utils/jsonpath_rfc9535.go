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

package utils

import (
	"fmt"
	"strings"

	"github.com/theory/jsonpath"
)

// ExtractValueFromJsonpathRFC9535 is ExtractValueFromJsonpath with RFC 9535
// JSONPath on top: wildcards in both forms ([*] and .*), filters such as
// $.messages[?@.role=='user'].content, slices, unions and descendants (..).
//
// For every path ExtractValueFromJsonpath can read, it returns exactly what
// ExtractValueFromJsonpath returns, errors included, so a policy can switch to
// it without changing its behaviour for any configuration that works today.
// Only a path ExtractValueFromJsonpath cannot read, and that is valid RFC 9535,
// is evaluated as RFC 9535: a singular query (names and indexes only) returns
// the value, or an error when nothing matches; any other query returns every
// match in document order as a flat []interface{}, empty when nothing matches.
func ExtractValueFromJsonpathRFC9535(data map[string]interface{}, path string) (interface{}, error) {
	value, legacyErr := ExtractValueFromJsonpath(data, path)
	if isLegacyPath(path) {
		return value, legacyErr
	}
	// Only a body with a key literally named like "messages[*]" gets here with
	// a result; keep returning what the hand-written parser found for it, even
	// an empty array. Only a legacy ".*" that matched nothing resolved no value.
	if legacyErr == nil {
		if list, isList := value.([]interface{}); !isList || len(list) > 0 || !hasLegacyWildcard(path) {
			return value, nil
		}
	}
	query, err := jsonpath.Parse(path)
	if err != nil {
		return value, legacyErr
	}
	nodes, err := selectRecovered(query, data)
	if err != nil {
		return nil, err
	}
	if query.Query().Singular() == nil {
		return nodes, nil
	}
	if len(nodes) == 0 {
		return nil, fmt.Errorf("no value at JSONPath %q", path)
	}
	return nodes[0], nil
}

// ValidateJSONPath checks a configured path once, before any request. multi
// reports whether the path can select more than one value, so a policy knows
// whether ExtractValueFromJsonpathRFC9535 returns a list of matches. A path
// ExtractValueFromJsonpath can read is never an error, because it reads any
// string as a key.
func ValidateJSONPath(path string) (multi bool, err error) {
	if isLegacyPath(path) {
		return hasLegacyWildcard(path), nil
	}
	query, err := jsonpath.Parse(path)
	if err != nil {
		return false, fmt.Errorf("invalid JSONPath %q: %w", path, err)
	}
	return query.Query().Singular() == nil, nil
}

// isLegacyPath reports whether ExtractValueFromJsonpath can read every segment
// of path. RFC 9535 syntax it cannot read always needs a bracket it does not
// know ([*], [?...], [1:3], ['name'], [0,1]) or an empty segment (the
// descendant "..").
func isLegacyPath(path string) bool {
	if path == "" {
		return true
	}
	segments := strings.Split(path, ".")
	if segments[0] == "$" {
		segments = segments[1:]
	}
	for _, segment := range segments {
		if segment == "" {
			return false
		}
		if strings.ContainsAny(segment, "[]") && !arrayIndexRegex.MatchString(segment) {
			return false
		}
	}
	return true
}

func hasLegacyWildcard(path string) bool {
	for _, segment := range strings.Split(path, ".") {
		if segment == "*" {
			return true
		}
	}
	return false
}

// selectRecovered turns a panic inside the JSONPath library into an error: the
// policy engine has no recover around policy execution, so a panic on a
// request body would stop it for every API.
func selectRecovered(query *jsonpath.Path, data map[string]interface{}) (nodes []interface{}, err error) {
	defer func() {
		if r := recover(); r != nil {
			nodes, err = nil, fmt.Errorf("evaluating JSONPath %q: %v", query.String(), r)
		}
	}()
	return []interface{}(query.Select(data)), nil
}

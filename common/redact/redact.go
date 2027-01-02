/*
 * Copyright (c) 2026-2027, Choreo Labs LLC. (https://choreolabs.com).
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

package redact

import (
	"encoding/json"
	"net/url"
	"strings"
)

const RedactedPlaceholder = "***REDACTED***"

// MaskedPlaceholder stands for a value that is hidden because of where it is, whether or not it is
// a known secret.
const MaskedPlaceholder = "***"

// Redact replaces every occurrence of each sensitive value in the serialized
// string with RedactedPlaceholder. This is value-based redaction: any substring
// matching a tracked secret is masked regardless of its position in the output.
func Redact(serialized string, sensitiveValues []string) string {
	for _, secret := range sensitiveValues {
		if secret == "" {
			continue
		}
		serialized = strings.ReplaceAll(serialized, secret, RedactedPlaceholder)
	}
	return serialized
}

// RedactJSON is Redact for output produced by encoding/json. json.Marshal
// escapes `"`, `\`, control characters and (HTML-escaping) `&`, `<`, `>`
// inside string literals, so a secret containing any of them never appears
// verbatim in the output and a raw match would miss it. For each secret this
// also masks the form json.Marshal emits inside a string literal, before the
// raw form.
func RedactJSON(serialized string, sensitiveValues []string) string {
	expanded := make([]string, 0, len(sensitiveValues)*2)
	for _, secret := range sensitiveValues {
		if secret == "" {
			continue
		}
		if escapedBytes, err := json.Marshal(secret); err == nil && len(escapedBytes) >= 2 {
			// escapedBytes is `"<content>"`; strip the surrounding quotes.
			if escaped := string(escapedBytes[1 : len(escapedBytes)-1]); escaped != secret {
				expanded = append(expanded, escaped)
			}
		}
		expanded = append(expanded, secret)
	}
	return Redact(serialized, expanded)
}

// URL returns raw without its user info, fragment and query values, the parts that can hold a
// credential. What is not a URL with a host is masked whole.
func URL(raw string) string {
	if raw == "" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return MaskedPlaceholder
	}
	u.User, u.Fragment, u.RawFragment = nil, "", ""
	if u.RawQuery != "" {
		u.RawQuery = MaskedPlaceholder
	}
	return u.String()
}

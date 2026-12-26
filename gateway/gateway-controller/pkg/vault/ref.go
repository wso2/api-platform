/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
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

package vault

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// ExternalRefPrefix identifies a reference to a configured vault resolver:
//
//	vault://<resolver>/<identifier>[?field=<field>&version=<version>]
const ExternalRefPrefix = "vault://"

const legacyKVRefPrefix = "kv://"

// resolverNamePattern restricts resolver names to lower-case DNS labels.
var resolverNamePattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

// Ref identifies one credential. Exactly one of Handle and Resolver is set.
type Ref struct {
	// Handle names a secret in the gateway's local encrypted store.
	Handle string

	// Resolver names an externally configured vault.
	Resolver string
	// Identifier is interpreted by the resolver, such as an OpenBao KV path.
	Identifier string
	// Field optionally selects a field from a structured value.
	Field string
	// Version optionally pins a version in the resolver's native format.
	Version string
}

// IsExternal reports whether r points at a configured external resolver.
func (r Ref) IsExternal() bool { return r.Resolver != "" }

// String returns the canonical provider-neutral reference without a secret value.
func (r Ref) String() string {
	if !r.IsExternal() {
		return r.Handle
	}
	segments := strings.Split(r.Identifier, "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}
	result := ExternalRefPrefix + r.Resolver + "/" + strings.Join(segments, "/")
	options := url.Values{}
	if r.Field != "" {
		options.Set("field", r.Field)
	}
	if r.Version != "" {
		options.Set("version", r.Version)
	}
	if len(options) > 0 {
		result += "?" + options.Encode()
	}
	return result
}

// IsExternalRef identifies external references so local secret sync leaves them
// to the vault, including references saved with the earlier KV syntax.
func IsExternalRef(s string) bool {
	return strings.HasPrefix(s, ExternalRefPrefix) || strings.HasPrefix(s, legacyKVRefPrefix)
}

// ParseRef parses the argument of a {{ secret "..." }} placeholder.
func ParseRef(s string) (Ref, error) {
	if rest, ok := strings.CutPrefix(s, ExternalRefPrefix); ok {
		return parseExternalRef(rest)
	}
	if rest, ok := strings.CutPrefix(s, legacyKVRefPrefix); ok {
		return parseLegacyKVRef(rest)
	}
	if strings.TrimSpace(s) == "" {
		return Ref{}, fmt.Errorf("secret reference is empty")
	}
	return Ref{Handle: s}, nil
}

func parseExternalRef(rest string) (Ref, error) {
	path, query, hasQuery := strings.Cut(rest, "?")
	resolver, identifier, ok := strings.Cut(path, "/")
	if !ok || !ValidResolverName(resolver) {
		return Ref{}, fmt.Errorf("external secret reference requires a valid resolver and identifier")
	}
	if strings.Contains(rest, "#") || hasControlChar(rest) {
		return Ref{}, fmt.Errorf("external secret reference contains a fragment or control character")
	}
	identifier, err := url.PathUnescape(identifier)
	if err != nil || strings.TrimSpace(identifier) == "" || hasControlChar(identifier) {
		return Ref{}, fmt.Errorf("external secret reference has an invalid identifier")
	}
	options, err := url.ParseQuery(query)
	if err != nil || (hasQuery && len(options) == 0) {
		return Ref{}, fmt.Errorf("external secret reference has invalid query parameters")
	}
	for key, values := range options {
		if (key != "field" && key != "version") || len(values) != 1 ||
			strings.TrimSpace(values[0]) == "" || hasControlChar(values[0]) {
			return Ref{}, fmt.Errorf("external secret reference accepts one non-empty field and version parameter each")
		}
	}
	return Ref{Resolver: resolver, Identifier: identifier, Field: options.Get("field"), Version: options.Get("version")}, nil
}

// parseLegacyKVRef accepts references stored by the original OpenBao draft.
func parseLegacyKVRef(rest string) (Ref, error) {
	base, field, hasField := strings.Cut(rest, "#")
	if hasField && (field == "" || strings.ContainsAny(field, "/?#") || hasControlChar(field)) {
		return Ref{}, fmt.Errorf("legacy KV secret reference has an invalid field")
	}
	path, query, hasVersion := strings.Cut(base, "?")
	resolver, identifier, ok := strings.Cut(path, "/")
	if !ok || !ValidResolverName(resolver) {
		return Ref{}, fmt.Errorf("legacy KV secret reference requires a valid resolver and path")
	}
	if err := ValidatePath(identifier); err != nil {
		return Ref{}, err
	}
	var version string
	if hasVersion {
		value, ok := strings.CutPrefix(query, "version=")
		n, err := strconv.Atoi(value)
		if !ok || err != nil || n <= 0 {
			return Ref{}, fmt.Errorf("legacy KV secret reference has an invalid version")
		}
		version = strconv.Itoa(n)
	}
	return Ref{Resolver: resolver, Identifier: identifier, Field: field, Version: version}, nil
}

// ValidResolverName reports whether name can be used as a resolver name.
func ValidResolverName(name string) bool {
	return resolverNamePattern.MatchString(name)
}

// ValidatePath rejects KV paths that could address another API path: empty,
// "." or ".." segments, and query, fragment, escape or control characters.
func ValidatePath(path string) error {
	for _, seg := range strings.Split(path, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, "?#%\\") || hasControlChar(seg) {
			return fmt.Errorf("path %q is not a valid KV path", path)
		}
	}
	return nil
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

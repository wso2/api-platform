/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.com) All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 *
 */

package state

import (
	"fmt"
	"unicode"
)

// MaxKeyBytes is the most bytes a relative key may hold, counted over all its parts.
// The store adds its own prefix, which doesn't count.
const MaxKeyBytes = 256

// Key is a relative key made of parts. Each part is encoded separately, so parts
// never run into each other and no part can address another state or key.
// Build one with NewKey; the zero value has no parts and is invalid.
//
// Include md.APIId, md.RouteName and an instance-specific part (for example a name
// built from the policy's parameters) whenever data must be kept apart per API, per
// route or per instance.
type Key struct {
	parts []string
}

// NewKey returns a key made of parts, in order. It copies parts, so changing the
// caller's slice afterwards doesn't change the key. The key is validated when it is
// used, not here.
func NewKey(parts ...string) Key {
	if len(parts) == 0 {
		return Key{}
	}
	return Key{parts: append([]string(nil), parts...)}
}

// Parts returns a copy of the key's parts.
func (k Key) Parts() []string {
	if len(k.parts) == 0 {
		return nil
	}
	return append([]string(nil), k.parts...)
}

// Validate returns an error matching ErrInvalidKey when the key has no parts, when
// its parts are all empty, when they hold more than MaxKeyBytes bytes in total, or
// when a part contains a control character (including newline and NUL). A part may
// contain any other character, including ':', '*' and '|'. The error never contains
// the key.
func (k Key) Validate() error {
	if len(k.parts) == 0 {
		return fmt.Errorf("%w: the key has no parts", ErrInvalidKey)
	}
	total := 0
	for i, p := range k.parts {
		total += len(p)
		if total > MaxKeyBytes {
			return fmt.Errorf("%w: the key is longer than %d bytes", ErrInvalidKey, MaxKeyBytes)
		}
		for _, r := range p {
			if unicode.IsControl(r) {
				return fmt.Errorf("%w: part %d contains a control character", ErrInvalidKey, i)
			}
		}
	}
	if total == 0 {
		return fmt.Errorf("%w: the key is empty", ErrInvalidKey)
	}
	return nil
}

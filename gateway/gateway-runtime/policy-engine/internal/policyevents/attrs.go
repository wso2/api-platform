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

package policyevents

import (
	"fmt"
	"log/slog"

	"go.opentelemetry.io/otel/attribute"
)

// toOTelAttributes maps slog attributes onto span attributes: strings, ints,
// floats, bools and []string directly, groups flattened into dotted keys, and
// anything else rendered as a string.
func toOTelAttributes(prefix string, in []slog.Attr) []attribute.KeyValue {
	out := make([]attribute.KeyValue, 0, len(in)+1)
	for _, a := range in {
		key := prefix + a.Key
		v := a.Value.Resolve()
		switch v.Kind() {
		case slog.KindString:
			out = append(out, attribute.String(key, v.String()))
		case slog.KindInt64:
			out = append(out, attribute.Int64(key, v.Int64()))
		case slog.KindUint64:
			out = append(out, attribute.Int64(key, int64(v.Uint64())))
		case slog.KindFloat64:
			out = append(out, attribute.Float64(key, v.Float64()))
		case slog.KindBool:
			out = append(out, attribute.Bool(key, v.Bool()))
		case slog.KindGroup:
			out = append(out, toOTelAttributes(key+".", v.Group())...)
		default:
			if ss, ok := v.Any().([]string); ok {
				out = append(out, attribute.StringSlice(key, ss))
				continue
			}
			out = append(out, attribute.String(key, fmt.Sprint(v.Any())))
		}
	}
	return out
}

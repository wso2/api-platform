/*
 *  Copyright (c) 2025, WSO2 LLC. (http://www.wso2.org) All Rights Reserved.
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

package publishers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"

	"github.com/google/uuid"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
)

// maskedHeaderValue is the placeholder written in place of a masked header value.
const maskedHeaderValue = "****"

// Log is an analytics publisher that writes each enriched analytics event as a
// single JSON line to one or more sinks. It is intended for log-scraping pipelines
// (Fluent Bit, Loki, ELK, etc.), for direct delivery to a log platform, and as a
// lightweight alternative to a SaaS analytics backend. The event already carries
// the rich metadata, headers and (when request_body/response_body are enabled)
// payloads attached by the analytics engine, so this publisher only serializes it
// and hands the bytes to each configured sink.
type Log struct {
	// maskedHeaders holds lower-cased header names whose values are redacted in
	// the requestHeaders/responseHeaders properties before logging.
	maskedHeaders map[string]bool
	// maxPayloadSize caps the number of request/response payload bytes written to
	// the log line (0 = no limit). Truncation is output-side only.
	maxPayloadSize int
	// globalDir is the directive built from [traffic_logging] config, used for
	// every request. Nil when traffic logging is disabled, in which case Publish
	// is a no-op. Its Properties field is always left nil: properties are
	// request-time values (see globalProperties) and are attached to a
	// per-request copy of this directive in resolveGlobalDirective, never
	// mutated in place here.
	globalDir *dto.TrafficLogDirective
	// globalProperties resolves traffic_logging.properties per request. Nil (via
	// a zero-value evaluator) is never stored; buildGlobalPropertyEvaluator
	// always returns a usable, possibly-empty evaluator whose resolve() returns
	// nil when nothing is configured.
	globalProperties *globalPropertyEvaluator
	// exclusions is traffic_logging.exclude_fields compiled for the struct-level
	// fast path (see fieldExclusions). Nil when nothing is excluded.
	exclusions *fieldExclusions
	// sinks are the destinations each serialized line is written to, built from
	// traffic_logging.outputs. Each sink owns its own synchronization, so no lock
	// is held here across the fan-out.
	sinks []Sink
	// gateway is the static gateway identity stamped on every line, built once from
	// traffic_logging.gateway_id/organization/environment. Nil when none is set, and
	// shared read-only across concurrent Publish calls.
	gateway *TrafficLogGateway
	// auditClaims is the set of custom auth claims emitted under auth.claims, from
	// traffic_logging.audit_claims. Empty means none. Read-only after NewLog.
	auditClaims map[string]bool
	// tokenFingerprintKey keys protectTokenID (traffic_logging.token_fingerprint_key).
	// Nil means credential fingerprints are omitted. Read-only after NewLog.
	tokenFingerprintKey []byte
	// seq numbers the lines this publisher emits, starting at 1. There is one Log per
	// policy-engine process, so it is a per-process (per-replica, per-restart) counter.
	seq atomic.Uint64
}

// NewLog creates a new traffic-logging publisher and its configured sinks.
//
// It returns an error when a sink cannot be built. The caller must treat that as
// fatal: continuing without the sink would leave traffic logging on stdout (or on
// nothing at all), and the stdout path writes request and response bodies into the
// container log, which is precisely what a file or http sink is configured to
// avoid. config.Validate has already proven every configured sink is constructible,
// so an error here means the environment changed during startup.
func NewLog(logCfg *config.TrafficLoggingConfig) (*Log, error) {
	if logCfg == nil {
		logCfg = &config.TrafficLoggingConfig{}
	}

	masked := make(map[string]bool, len(logCfg.MaskedHeaders))
	for _, h := range logCfg.MaskedHeaders {
		h = strings.ToLower(strings.TrimSpace(h))
		if h != "" {
			masked[h] = true
		}
	}

	l := &Log{
		maskedHeaders:    masked,
		maxPayloadSize:   logCfg.MaxPayloadSize,
		globalDir:        buildGlobalDirective(*logCfg),
		globalProperties: newGlobalPropertyEvaluator(logCfg.Properties, masked),
		gateway:          newTrafficLogGateway(logCfg.GatewayID, logCfg.Organization, logCfg.Environment),
		auditClaims:      make(map[string]bool, len(logCfg.AuditClaims)),
		exclusions:       compileFieldExclusions(logCfg.ExcludeFields),
	}
	if logCfg.TokenFingerprintKey != "" {
		l.tokenFingerprintKey = []byte(logCfg.TokenFingerprintKey)
	}
	l.globalProperties.tokenFingerprintKey = l.tokenFingerprintKey
	for _, c := range logCfg.AuditClaims {
		if c = strings.TrimSpace(c); c != "" {
			l.auditClaims[c] = true
		}
	}

	// exclude_fields may drop audit fields — honoured, not refused, since an operator may
	// have a reason (a downstream that already holds the identity, a privacy rule) — but
	// the audit trail is then degraded, which must not go unnoticed.
	if logCfg.Enabled {
		if dropped := excludedAuditFields(logCfg.ExcludeFields); len(dropped) > 0 {
			slog.Warn("traffic_logging.exclude_fields removes audit fields from every traffic-log line; the audit trail is degraded",
				"excluded", dropped)
		}
	}

	// Only build sinks when traffic logging is on: Publish is a no-op otherwise,
	// so opening a file or starting a sender goroutine would be pure waste — and
	// would create the log file on disk for a feature nobody enabled.
	if logCfg.Enabled {
		sinks, err := newSinks(logCfg)
		if err != nil {
			return nil, err
		}
		l.sinks = sinks
	}
	return l, nil
}

// buildGlobalDirective converts the traffic-logging config into a
// TrafficLogDirective used by every Publish call. Returns nil when traffic
// logging is disabled.
func buildGlobalDirective(cfg config.TrafficLoggingConfig) *dto.TrafficLogDirective {
	if !cfg.Enabled {
		return nil
	}

	dir := &dto.TrafficLogDirective{
		Request: &dto.TrafficLogFlow{
			Headers: cfg.RequestHeaders,
			Payload: cfg.RequestBody,
		},
		Response: &dto.TrafficLogFlow{
			Headers: cfg.ResponseHeaders,
			Payload: cfg.ResponseBody,
		},
	}

	return dir
}

// resolveGlobalDirective returns the directive to use for a request
// (l.globalDir is guaranteed non-nil by the caller). When global properties are
// configured, it returns a shallow copy of l.globalDir carrying this request's
// resolved Properties, so concurrent requests never race on a shared, mutated
// globalDir.Properties field. The Request/Response pointers are shared
// read-only state and safe to alias across the copy.
func (l *Log) resolveGlobalDirective(event *dto.Event) *dto.TrafficLogDirective {
	resolved := l.globalProperties.resolve(event)
	if len(resolved) == 0 {
		return l.globalDir
	}
	dirCopy := *l.globalDir
	dirCopy.Properties = resolved
	return &dirCopy
}

// Publish writes the event to stdout as JSON, using the directive built from
// [traffic_logging] config. If traffic logging is disabled, the event is skipped.
func (l *Log) Publish(event *dto.Event) {
	if event == nil || l.globalDir == nil {
		return
	}

	dir := l.resolveGlobalDirective(event)
	tl := l.toTrafficLogEvent(event, dir)
	l.stampLineIdentity(tl)
	// After the identity stamp, so exclude_fields can drop eventId/seq/gateway too.
	l.exclusions.applyToStruct(tl)

	data, err := json.Marshal(tl)
	if err != nil {
		slog.Error("Failed to marshal traffic-log event", "error", err)
		return
	}

	// Exclusions applied to the struct above never reach this point; only paths
	// that need the JSON projection (e.g. into a nested properties object) do.
	if fields := l.exclusions.residualFields(); fields != nil {
		// Shallow-decode only the top level; untouched fields stay as raw JSON
		// bytes and are never deep-decoded or re-encoded.
		var m map[string]json.RawMessage
		if err := json.Unmarshal(data, &m); err != nil {
			slog.Error("Failed to unmarshal for field projection; emitting as-is", "error", err)
		} else {
			applyFieldsProjection(m, fields)
			if projected, merr := json.Marshal(m); merr == nil {
				data = projected
			} else {
				slog.Error("Failed to remarshal after field projection; emitting as-is", "error", merr)
			}
		}
	}

	l.write(data)
}

// stampLineIdentity gives the line its own identity: a UUIDv7 event id (time-ordered,
// so ids sort by emission time), the next per-process sequence number, and the
// configured gateway identity. A failure to draw randomness for the id leaves eventId
// out rather than dropping the line.
func (l *Log) stampLineIdentity(tl *TrafficLogEvent) {
	if id, err := uuid.NewV7(); err == nil {
		tl.EventID = id.String()
	} else {
		slog.Warn("Failed to generate traffic-log event id", "error", err)
	}
	tl.Seq = l.seq.Add(1)
	tl.Gateway = l.gateway
}

// write fans the serialized line out to every configured sink. Each sink handles
// its own locking, buffering and failure accounting; a failure in one sink never
// prevents the others from receiving the line, and never propagates to the caller.
func (l *Log) write(data []byte) {
	for _, sink := range l.sinks {
		sink.Write(data)
	}
}

// Close shuts down every sink, flushing any that buffer. It satisfies Closer, so
// Analytics.Close reaches it during graceful shutdown. Errors from individual sinks
// are joined rather than short-circuited, so one stuck sink cannot prevent the
// others from closing.
func (l *Log) Close(ctx context.Context) error {
	var errs []error
	for _, sink := range l.sinks {
		if err := sink.Close(ctx); err != nil {
			errs = append(errs, fmt.Errorf("closing %s sink: %w", sink.Name(), err))
		}
	}
	return errors.Join(errs...)
}

// truncatePayload returns up to maxPayloadSize bytes of the payload (0 = no
// limit). Truncation is on a byte boundary, matching the previous capture-time
// behavior.
func (l *Log) truncatePayload(s string) string {
	if l.maxPayloadSize <= 0 || len(s) <= l.maxPayloadSize {
		return s
	}
	return s[:l.maxPayloadSize]
}

// applyFieldsProjection mutates m in place, dropping the configured fields and
// keeping everything else. Names are top-level keys (e.g. "latencies",
// "requestHeaders") or dotted paths of arbitrary depth into nested JSON objects
// (e.g. "requestHeaders.authorization", "properties.claims.internal_debug" —
// the latter reaching into a nested object produced by a traffic_logging.properties
// $ctx: expression that evaluates to a CEL map wholesale, e.g.
// `claims = "$ctx:auth.property"`, rather than one flattened property per claim).
// A path segment that doesn't correspond to a JSON object at that point (e.g. one
// dot too many into a string leaf like requestBody, or a header value, which is
// always a string) is a no-op for that entry rather than an error. Sub-keys
// immediately under requestHeaders/responseHeaders are matched case-insensitively
// (consistent with maskedHeaders and HTTP header-name semantics) since the
// upstream may return a header in any casing (e.g. "Set-Cookie"); every other
// path segment, at any depth, matches case-sensitively.
func applyFieldsProjection(m map[string]json.RawMessage, fields *dto.TrafficLogFields) {
	for _, name := range fields.Exclude {
		deleteNestedPath(m, strings.Split(name, "."))
	}
}

// deleteNestedPath removes the key at the dotted path parts from m, recursively
// decoding and re-encoding each intermediate level. A parent level is deleted
// entirely once its last child is removed, so an emptied nested object doesn't
// linger in the output as "{}".
func deleteNestedPath(m map[string]json.RawMessage, parts []string) {
	top := parts[0]
	if len(parts) == 1 {
		delete(m, top)
		return
	}

	// Case-insensitive header-name matching only applies one level below
	// requestHeaders/responseHeaders. A deeper path under a header (e.g.
	// "requestHeaders.foo.bar") falls through to the generic path below, where
	// the json.Unmarshal of a header's string value into an object fails and
	// the entry is silently a no-op — the same graceful behavior as any other
	// path that reaches into a non-object leaf.
	if len(parts) == 2 && isHeaderField(top) {
		filterNestedKeys(m, top, func(k string) bool { return !strings.EqualFold(k, parts[1]) })
		return
	}

	raw, ok := m[top]
	if !ok {
		return
	}
	var nested map[string]json.RawMessage
	if err := json.Unmarshal(raw, &nested); err != nil {
		return // not a JSON object at this level -- no-op, not an error
	}
	deleteNestedPath(nested, parts[1:])
	if len(nested) == 0 {
		delete(m, top)
		return
	}
	filtered, err := json.Marshal(nested)
	if err != nil {
		return
	}
	m[top] = filtered
}

// isHeaderField reports whether top is one of the header map fields, whose
// immediate sub-keys are matched case-insensitively.
func isHeaderField(top string) bool {
	return top == "requestHeaders" || top == "responseHeaders"
}

// filterNestedKeys decodes the JSON object stored at m[top], keeps only the
// sub-keys for which keep returns true, and re-encodes the result back into
// m[top]. Deletes m[top] entirely if no sub-keys survive, or if m[top] is
// absent or not a JSON object.
func filterNestedKeys(m map[string]json.RawMessage, top string, keep func(string) bool) {
	raw, ok := m[top]
	if !ok {
		return
	}
	var nested map[string]json.RawMessage
	if err := json.Unmarshal(raw, &nested); err != nil {
		return
	}
	for k := range nested {
		if !keep(k) {
			delete(nested, k)
		}
	}
	if len(nested) == 0 {
		delete(m, top)
		return
	}
	filtered, err := json.Marshal(nested)
	if err != nil {
		return
	}
	m[top] = filtered
}

// maskHeaders redacts header values whose names appear in mask (case-insensitive).
// Returns a new map; the input is not modified. A dotted fields.exclude path
// (e.g. "requestHeaders.Authorization") can drop a header entirely instead of
// redacting it; like mask, that comparison is also case-insensitive (see
// isHeaderField, used by deleteNestedPath), so any casing Envoy delivers matches.
func maskHeaders(headers map[string]string, mask map[string]bool) map[string]string {
	return filterAndMaskHeaders(headers, mask, nil)
}

// filterAndMaskHeaders is maskHeaders that also drops the headers named in exclude
// (lower-cased names, matched case-insensitively), so header-level exclude_fields
// entries cost nothing beyond the copy masking already makes. Returns nil when
// every header is excluded, so the field is omitted like the JSON projection does.
func filterAndMaskHeaders(headers map[string]string, mask, exclude map[string]bool) map[string]string {
	result := make(map[string]string, len(headers))
	for name, value := range headers {
		lower := strings.ToLower(name)
		if exclude[lower] {
			continue
		}
		if mask[lower] {
			result[name] = maskedHeaderValue
		} else {
			result[name] = value
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

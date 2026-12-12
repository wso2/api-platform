/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.org) All Rights Reserved.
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
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"strconv"
	"strings"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/ext"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
	hdrs "github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/headers"
)

// globalPropertyCtxPrefix marks a traffic_logging.properties value as a
// CEL expression to evaluate, rather than a literal string, mirroring the
// log-message policy's "$ctx:" convention.
const globalPropertyCtxPrefix = "$ctx:"

// globalPropertyEvaluator resolves traffic_logging.properties against a
// dto.Event, mirroring the log-message policy's `properties` CEL surface.
//
// The auth.* namespace here is backed by analytics metadata the collector system
// policy (gateway/system-policies/analytics) stamps generically — auth-type-agnostic,
// via SharedContext.AuthContext — for any authenticated request, regardless of which
// auth policy ran (jwt-auth, opaque-token-auth, api-key-auth, mcp-auth, etc.); no
// modification to any of those policies was needed. It is populated whenever an auth
// policy actually ran and succeeded; for an unauthenticated or denied request (no
// AuthContext, or authentication failed) every auth.* variable is bound to its zero
// value rather than left unbound, so referencing auth.* never errors — it just
// resolves to empty/false/zero, which callers can test for (e.g.
// `auth.subject != "" ? auth.subject : "anonymous"`).
//
// In exchange, global mode can see fields the per-API policy never can, because it
// resolves after the response completes rather than in OnRequestHeaders:
// response.status, response.header, and target.*.
type globalPropertyEvaluator struct {
	// literals are property values with no "$ctx:" prefix, emitted as-is.
	literals map[string]string
	// compiled are pre-compiled CEL programs for "$ctx:"-prefixed values,
	// keyed by property name. Compiled once at construction since the
	// expression set is fixed, static config — not per-request or per-API.
	compiled map[string]cel.Program
	// maskedHeaders holds lower-cased header names redacted in the request.header/
	// response.header CEL variables, mirroring traffic_logging.masked_headers so a
	// property expression cannot re-expose a header (e.g. authorization) that the
	// emitted requestHeaders/responseHeaders map already redacts.
	maskedHeaders map[string]bool
	// referencedVars is the union, across every compiled expression, of the declared
	// variable names (see globalPropertyVariables) actually referenced. Computed once at
	// construction (the expression set is static config) and consulted by
	// buildGlobalPropertyEvalCtx on every request so it only does the work needed to
	// populate the variables at least one expression can see — most importantly,
	// skipping the request.header/response.header parse+lowercase+mask entirely when no
	// expression references either. Never nil (see newGlobalPropertyEvaluator).
	referencedVars map[string]bool
}

// newGlobalPropertyEvaluator compiles every "$ctx:" expression once. A
// property whose expression fails to compile (including any reference to an
// undeclared variable such as auth.*) is dropped with a logged error rather
// than failing engine startup, consistent with the log-message policy's
// "unresolvable reference -> property omitted" behavior — except the failure
// here is permanent (logged once) since it can never succeed on a later
// request the way a per-request nil AuthContext might resolve differently
// request to request.
func newGlobalPropertyEvaluator(properties map[string]string, maskedHeaders map[string]bool) *globalPropertyEvaluator {
	e := &globalPropertyEvaluator{
		literals:       make(map[string]string),
		compiled:       make(map[string]cel.Program),
		maskedHeaders:  maskedHeaders,
		referencedVars: make(map[string]bool),
	}
	if len(properties) == 0 {
		return e
	}

	env, err := createGlobalPropertyEnv()
	if err != nil {
		slog.Error("traffic_logging.properties: failed to create CEL environment; all properties disabled", "error", err)
		return e
	}

	for name, expr := range properties {
		rest, isCtx := strings.CutPrefix(expr, globalPropertyCtxPrefix)
		if !isCtx {
			e.literals[name] = expr
			continue
		}
		ast, issues := env.Compile(rest)
		if issues != nil && issues.Err() != nil {
			slog.Error("traffic_logging.properties: failed to compile expression; property will be omitted from every line",
				"property", name, "expression", rest, "error", issues.Err())
			continue
		}
		program, err := env.Program(ast)
		if err != nil {
			slog.Error("traffic_logging.properties: failed to build CEL program; property will be omitted from every line",
				"property", name, "expression", rest, "error", err)
			continue
		}
		e.compiled[name] = program
		// Record which declared variables this expression actually touches, so
		// buildGlobalPropertyEvalCtx can skip populating (and, for headers, parsing)
		// everything else. Err on the side of over-binding: referencedGlobalPropertyVariables
		// reads cel-go's own checked reference map, so it can only under-report if cel-go's
		// checker itself failed to resolve a reference — and an unresolved reference means
		// Compile would already have failed above, so this expression wouldn't be here.
		for varName := range referencedGlobalPropertyVariables(ast) {
			e.referencedVars[varName] = true
		}
	}
	return e
}

// referencedGlobalPropertyVariables returns the set of declared variable names (see
// globalPropertyVariables) that a compiled expression's AST actually references, using
// cel-go's own checked reference map (populated by env.Compile, which parses AND
// type-checks — see cel.Ast.NativeRep().ReferenceMap()). Only identifier references carry
// a Name; a function-overload reference (e.g. the index/"in" operators CEL resolves for
// "request.header['x']" or "'x' in request.header") has an empty Name and is skipped, since
// it doesn't correspond to one of our declared variables.
func referencedGlobalPropertyVariables(compiledAst *cel.Ast) map[string]bool {
	refs := compiledAst.NativeRep().ReferenceMap()
	out := make(map[string]bool, len(refs))
	for _, r := range refs {
		if r.Name != "" {
			out[r.Name] = true
		}
	}
	return out
}

// globalPropertyVariable declares one "$ctx:" variable resolvable for global traffic-log
// properties: its CEL type (for env construction) and its Go zero value (for
// buildGlobalPropertyEvalCtx, when the corresponding event field is absent or the variable
// is otherwise unreferenced-but-needed). Declaring name/type/zero together in one slice —
// rather than inline cel.Variable(...) env options plus a separate map literal of zero
// values — is what lets referencedGlobalPropertyVariables and buildGlobalPropertyEvalCtx
// stay in lock-step with the declared variable set with no risk of the lists drifting apart.
type globalPropertyVariable struct {
	name string
	typ  *cel.Type
	zero interface{}
}

// globalPropertyVariables is every "$ctx:" variable resolvable for global traffic-log
// properties. auth.* names deliberately match the log-message policy's own $ctx:auth.*
// variable names (auth.credential_id, auth.token_id, auth.property, not camelCase) so an
// expression can move between per-API and global properties unchanged; application.* has no
// policy equivalent, so it instead matches the emitted TrafficLogApplication JSON field
// names (application.keyType).
//
// Zero values that are slices/maps (auth.audience, auth.property, metadata, the two header
// maps, ...) are never mutated in place anywhere in this file — every assignment in
// buildGlobalPropertyEvalCtx replaces the ctx entry wholesale rather than appending/writing
// into the existing value — so the same empty instance declared here is safely reused
// (read-only) across every request and goroutine instead of allocating a fresh empty
// collection per call.
var globalPropertyVariables = []globalPropertyVariable{
	{"request.path", cel.StringType, ""},
	{"request.pathTemplate", cel.StringType, ""},
	{"request.method", cel.StringType, ""},
	{"request.id", cel.StringType, ""},
	{"request.header", cel.MapType(cel.StringType, cel.StringType), map[string]string{}},

	{"response.status", cel.IntType, 0},
	{"response.header", cel.MapType(cel.StringType, cel.StringType), map[string]string{}},

	{"api.id", cel.StringType, ""},
	{"api.name", cel.StringType, ""},
	{"api.version", cel.StringType, ""},
	{"api.context", cel.StringType, ""},
	{"api.kind", cel.StringType, ""},

	{"project.id", cel.StringType, ""},

	{"target.statusCode", cel.IntType, 0},
	{"target.destination", cel.StringType, ""},

	{"application.id", cel.StringType, ""},
	{"application.name", cel.StringType, ""},
	{"application.owner", cel.StringType, ""},
	{"application.keyType", cel.StringType, ""},

	// Backed by analytics metadata the collector system policy stamps generically
	// for any authenticated request (see globalPropertyEvaluator doc comment).
	// Always bound (to a zero value when the request wasn't authenticated), so
	// referencing auth.* never errors.
	{"auth.subject", cel.StringType, ""},
	{"auth.type", cel.StringType, ""},
	{"auth.issuer", cel.StringType, ""},
	{"auth.credential_id", cel.StringType, ""},
	{"auth.token_id", cel.StringType, ""},
	{"auth.audience", cel.ListType(cel.StringType), []string{}},
	{"auth.scopes", cel.ListType(cel.StringType), []string{}},
	{"auth.property", cel.MapType(cel.StringType, cel.StringType), map[string]string{}},
	{"auth.authenticated", cel.BoolType, false},
	{"auth.authorized", cel.BoolType, false},

	// Caller context (agent identity), backed by the x-wso2-caller-* analytics keys. Zero
	// values when the request carried no caller. actor_chain is the JSON list of {sub, iss},
	// outermost actor first. None is in a default format.
	{"caller.subject_type", cel.StringType, ""},
	{"caller.subject_source", cel.StringType, ""},
	{"caller.actor_id", cel.StringType, ""},
	{"caller.actor_type", cel.StringType, ""},
	{"caller.actor_source", cel.StringType, ""},
	{"caller.external_in_chain", cel.BoolType, false},
	{"caller.delegation_depth", cel.IntType, 0},
	{"caller.trust_tier", cel.StringType, ""},
	{"caller.key_manager", cel.StringType, ""},
	{"caller.actor_chain", cel.StringType, ""},
	{"caller.delegation", cel.StringType, ""},

	// The request's W3C trace ids, to join a traffic-log line to its trace. Empty when
	// tracing is off.
	{"trace.id", cel.StringType, ""},
	{"trace.span_id", cel.StringType, ""},

	// The request's last authorization decision, backed by the x-wso2-authorization-* keys.
	// Empty when no policy decided on the request.
	{"authorization.decision", cel.StringType, ""},
	{"authorization.reason", cel.StringType, ""},
	{"authorization.policy", cel.StringType, ""},
	{"authorization.policy_version", cel.StringType, ""},
	// Every decision made on the request, oldest first: a list of maps with policy,
	// policy_version, decision, reason and details (a map). Empty when none was made.
	{"authorization.decisions", cel.ListType(cel.MapType(cel.StringType, cel.DynType)), []interface{}{}},
	// How many decisions authorization.decisions is missing because a limit was reached; 0 when
	// the list is complete.
	{"authorization.decisions_omitted", cel.IntType, int64(0)},

	// Backed by SharedContext.Metadata — a generic bag ANY policy (including
	// third-party/Python policies) can write to, unlike the strongly-typed auth.*
	// namespace above. There is no fixed schema, so values are cel.DynType rather
	// than StringType; a policy author writing to SharedContext.Metadata should
	// assume its value is visible here, since (unlike headers) there is no masking
	// config for this path. Always bound to an empty map when absent, so
	// referencing metadata never errors — same zero-value guarantee as auth.*.
	{"metadata", cel.MapType(cel.StringType, cel.DynType), map[string]interface{}{}},
}

// createGlobalPropertyEnv declares every variable in globalPropertyVariables in the CEL
// environment used to compile "$ctx:" expressions.
func createGlobalPropertyEnv() (*cel.Env, error) {
	opts := make([]cel.EnvOption, 0, len(globalPropertyVariables)+1)
	opts = append(opts, ext.Strings())
	for _, v := range globalPropertyVariables {
		opts = append(opts, cel.Variable(v.name, v.typ))
	}
	return cel.NewEnv(opts...)
}

// resolve evaluates every configured property against event, returning nil
// when no properties are configured (so the caller can tell "no properties"
// from "properties present but all empty" the same way the per-API directive
// does). Literal values pass through unchanged; "$ctx:" expressions are
// evaluated and converted to a plain Go value. An expression that fails to
// evaluate at runtime is skipped for that line only, logged at debug level —
// this should be rare, since every declared variable is always bound to a
// zero value rather than left unbound.
func (e *globalPropertyEvaluator) resolve(event *dto.Event) map[string]interface{} {
	if len(e.literals) == 0 && len(e.compiled) == 0 {
		return nil
	}

	result := make(map[string]interface{}, len(e.literals)+len(e.compiled))
	for name, value := range e.literals {
		result[name] = value
	}
	if len(e.compiled) == 0 {
		return result
	}

	evalCtx := buildGlobalPropertyEvalCtx(event, e.referencedVars, e.maskedHeaders)
	for name, program := range e.compiled {
		out, _, err := program.Eval(evalCtx)
		if err != nil {
			slog.Debug("traffic_logging.properties: expression evaluation failed; omitting property", "property", name, "error", err)
			continue
		}
		goVal, err := globalPropertyCELToGoValue(out)
		if err != nil {
			slog.Debug("traffic_logging.properties: failed to convert CEL result; omitting property", "property", name, "error", err)
			continue
		}
		result[name] = goVal
	}
	return result
}

// buildGlobalPropertyEvalCtx builds the CEL evaluation context from a dto.Event, populating
// only the variables in referenced — the union, across every compiled expression, of the
// variables actually used (see globalPropertyEvaluator.referencedVars) — rather than the
// full declared set. Every populated variable is always bound (to its zero value when the
// corresponding event field is absent) so evaluation never fails merely because a nested
// pointer was nil. request.header/response.header are masked with the same maskedHeaders
// config applied to the emitted requestHeaders/responseHeaders maps (see maskHeaders in
// log.go), so a property expression like "$ctx:request.header['authorization']" cannot
// bypass masking and leak a credential the operator explicitly asked to redact — that
// parse+lowercase+mask work (and the json.Unmarshal calls for auth.property/metadata) is
// itself skipped whenever the corresponding variable isn't referenced by any configured
// expression, which is the whole point of this function taking referenced at all.
func buildGlobalPropertyEvalCtx(event *dto.Event, referenced map[string]bool, maskedHeaders map[string]bool) map[string]interface{} {
	ctx := make(map[string]interface{}, len(referenced))
	for _, v := range globalPropertyVariables {
		if referenced[v.name] {
			ctx[v.name] = v.zero
		}
	}

	if event == nil {
		return ctx
	}

	if event.Operation != nil {
		if referenced["request.path"] {
			ctx["request.path"] = event.Operation.APIResourceTemplate
		}
		if referenced["request.method"] {
			ctx["request.method"] = event.Operation.APIMethod
		}
	}
	if referenced["request.pathTemplate"] {
		if tmpl, ok := event.Properties[dto.PropKeyOperationPath].(string); ok {
			ctx["request.pathTemplate"] = tmpl
		}
	}
	if referenced["request.id"] && event.MetaInfo != nil {
		ctx["request.id"] = event.MetaInfo.CorrelationID
	}
	if referenced["request.header"] {
		if headers := hdrs.Flatten(event.Properties[dto.PropKeyRequestHeaders]); headers != nil {
			ctx["request.header"] = maskHeaders(lowerCaseHeaderKeys(headers), maskedHeaders)
		}
	}

	if referenced["response.status"] {
		ctx["response.status"] = event.ProxyResponseCode
	}
	if referenced["response.header"] {
		if headers := hdrs.Flatten(event.Properties[dto.PropKeyResponseHeaders]); headers != nil {
			ctx["response.header"] = maskHeaders(lowerCaseHeaderKeys(headers), maskedHeaders)
		}
	}

	if event.API != nil {
		if referenced["api.id"] {
			ctx["api.id"] = event.API.APIID
		}
		if referenced["api.name"] {
			ctx["api.name"] = event.API.APIName
		}
		if referenced["api.version"] {
			ctx["api.version"] = event.API.APIVersion
		}
		if referenced["api.context"] {
			ctx["api.context"] = event.API.APIContext
		}
		if referenced["api.kind"] {
			ctx["api.kind"] = event.API.APIType
		}
		if referenced["project.id"] {
			ctx["project.id"] = event.API.ProjectID
		}
	}

	if event.Target != nil {
		if referenced["target.statusCode"] {
			ctx["target.statusCode"] = event.Target.TargetResponseCode
		}
		if referenced["target.destination"] {
			ctx["target.destination"] = event.Target.Destination
		}
	}

	if a := event.Application; a != nil {
		if referenced["application.id"] {
			ctx["application.id"] = a.ApplicationID
		}
		if referenced["application.name"] {
			ctx["application.name"] = a.ApplicationName
		}
		if referenced["application.owner"] {
			ctx["application.owner"] = a.ApplicationOwner
		}
		if referenced["application.keyType"] {
			ctx["application.keyType"] = a.KeyType
		}
	}

	// Auth-context, backed by analytics metadata the collector system policy stamps
	// generically for any authenticated request (see globalPropertyEvaluator doc
	// comment). auth.authenticated is derived rather than separately stamped: the collector
	// stamps these keys only for an authenticated layer (see populateAuthAnalyticsMetadata in
	// gateway/system-policies/analytics/analytics.go), with the subject or, for a layer that
	// classified the caller but has no subject, the auth type. Both are derived from the same
	// lookups, so they're guarded by either being referenced.
	if referenced["auth.subject"] || referenced["auth.authenticated"] {
		subject, _ := event.Properties[dto.PropKeyAuthUserID].(string)
		authType, _ := event.Properties[dto.PropKeyAuthType].(string)
		if referenced["auth.subject"] && subject != "" {
			ctx["auth.subject"] = subject
		}
		if referenced["auth.authenticated"] && (subject != "" || authType != "") {
			ctx["auth.authenticated"] = true
		}
	}
	if referenced["auth.type"] {
		if authType, ok := event.Properties[dto.PropKeyAuthType].(string); ok {
			ctx["auth.type"] = authType
		}
	}
	if referenced["auth.issuer"] {
		if issuer, ok := event.Properties[dto.PropKeyAuthIssuer].(string); ok {
			ctx["auth.issuer"] = issuer
		}
	}
	if referenced["auth.credential_id"] {
		if credentialID, ok := event.Properties[dto.PropKeyAuthCredentialID].(string); ok {
			ctx["auth.credential_id"] = credentialID
		}
	}
	if referenced["auth.token_id"] {
		if tokenID, ok := event.Properties[dto.PropKeyAuthTokenID].(string); ok {
			ctx["auth.token_id"] = tokenID
		}
	}
	if referenced["auth.audience"] {
		if audience, ok := event.Properties[dto.PropKeyAuthAudience].(string); ok && audience != "" {
			ctx["auth.audience"] = strings.Split(audience, ",")
		}
	}
	if referenced["auth.scopes"] {
		if scopes, ok := event.Properties[dto.PropKeyAuthScopes].(string); ok && scopes != "" {
			ctx["auth.scopes"] = strings.Split(scopes, " ")
		}
	}
	if referenced["auth.property"] {
		if raw, ok := event.Properties[dto.PropKeyAuthProperties].(string); ok && raw != "" {
			var props map[string]string
			if err := json.Unmarshal([]byte(raw), &props); err == nil {
				ctx["auth.property"] = props
			} else {
				slog.Debug("traffic_logging.properties: failed to parse auth properties metadata", "error", err)
			}
		}
	}
	if referenced["auth.authorized"] {
		if authorized, ok := event.Properties[dto.PropKeyAuthAuthorized].(string); ok {
			if parsed, err := strconv.ParseBool(authorized); err == nil {
				ctx["auth.authorized"] = parsed
			}
		}
	}

	bindCallerProperties(ctx, referenced, event.Properties)

	// SharedContext.Metadata, JSON-encoded by populateGenericMetadata in
	// gateway/system-policies/analytics/analytics.go. Raw and unfiltered: any policy
	// author writing to SharedContext.Metadata should assume its value reaches here.
	if referenced["metadata"] {
		if raw, ok := event.Properties[dto.PropKeyMetadata].(string); ok && raw != "" {
			var meta map[string]interface{}
			if err := json.Unmarshal([]byte(raw), &meta); err == nil {
				ctx["metadata"] = meta
			} else {
				slog.Debug("traffic_logging.properties: failed to parse generic metadata", "error", err)
			}
		}
	}

	return ctx
}

// lowerCaseHeaderKeys returns a copy of headers with all keys lower-cased.
// The collector's serializeHeaders already lower-cases captured header names,
// so this is defensive normalization — it keeps request.header['x']/
// response.header['x'] reliably lowercase-keyed even if a future capture path
// changes, matching the log-message policy's documented guarantee for its own
// request.header variable.
func lowerCaseHeaderKeys(headers map[string]string) map[string]string {
	out := make(map[string]string, len(headers))
	for k, v := range headers {
		out[strings.ToLower(k)] = v
	}
	return out
}

// globalPropertyCELToGoValue converts a CEL result to a plain Go value that
// encoding/json can marshal directly. Mirrors the log-message policy's
// identically-purposed helper (duplicated here rather than shared: the
// policy lives in dev-policies/log-message, a separate Go module wired in
// via build-manifest.yaml/build.yaml, not a dependency of the policy-engine
// binary).
func globalPropertyCELToGoValue(val ref.Val) (interface{}, error) {
	native, err := val.ConvertToNative(reflect.TypeOf(&structpb.Value{}))
	if err != nil {
		return nil, err
	}
	pbVal, ok := native.(*structpb.Value)
	if !ok {
		return nil, fmt.Errorf("unexpected CEL native conversion result type %T", native)
	}
	return pbVal.AsInterface(), nil
}

// callerStringProperties maps each string-valued caller.* and authorization.* variable to its
// analytics key.
var callerStringProperties = map[string]string{
	"caller.subject_type":   dto.PropKeyCallerSubjectType,
	"caller.subject_source": dto.PropKeyCallerSubjectSource,
	"caller.actor_id":       dto.PropKeyCallerActorID,
	"caller.actor_type":     dto.PropKeyCallerActorType,
	"caller.actor_source":   dto.PropKeyCallerActorSource,
	"caller.trust_tier":     dto.PropKeyCallerTrustTier,
	"caller.key_manager":    dto.PropKeyCallerKeyManager,
	"caller.actor_chain":    dto.PropKeyCallerActorChain,
	"caller.delegation":     dto.PropKeyCallerDelegation,
	"trace.id":              dto.PropKeyTraceID,
	"trace.span_id":         dto.PropKeySpanID,

	"authorization.decision":       dto.PropKeyAuthorizationDecision,
	"authorization.reason":         dto.PropKeyAuthorizationReason,
	"authorization.policy":         dto.PropKeyAuthorizationPolicy,
	"authorization.policy_version": dto.PropKeyAuthorizationPolicyVersion,
}

// bindCallerProperties binds the referenced caller.* variables from the analytics keys the
// collector stamped; unreferenced or absent ones keep their zero defaults.
func bindCallerProperties(ctx map[string]interface{}, referenced map[string]bool, props map[string]interface{}) {
	for name, key := range callerStringProperties {
		if !referenced[name] {
			continue
		}
		if v, ok := props[key].(string); ok {
			ctx[name] = v
		}
	}
	if referenced["caller.external_in_chain"] {
		if v, ok := props[dto.PropKeyCallerExternalInChain].(string); ok {
			if b, err := strconv.ParseBool(v); err == nil {
				ctx["caller.external_in_chain"] = b
			}
		}
	}
	if referenced["authorization.decisions"] {
		if v, ok := props[dto.PropKeyAuthorizationDecisions].(string); ok && v != "" {
			var list []interface{}
			if err := json.Unmarshal([]byte(v), &list); err == nil {
				ctx["authorization.decisions"] = list
			}
		}
	}
	if referenced["authorization.decisions_omitted"] {
		if v, ok := props[dto.PropKeyAuthorizationDecisionsOmitted].(string); ok {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				ctx["authorization.decisions_omitted"] = n
			}
		}
	}
	if referenced["caller.delegation_depth"] {
		if v, ok := props[dto.PropKeyCallerDelegationDepth].(string); ok {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				ctx["caller.delegation_depth"] = n
			}
		}
	}
}

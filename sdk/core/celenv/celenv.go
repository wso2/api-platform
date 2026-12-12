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

// Package celenv is the single list of the variables that executionCondition expressions may
// use. The policy engine declares and binds them per request; the gateway controller declares
// the same list to reject an expression that does not compile at deploy time (D20). It holds
// plain data so the SDK takes no CEL dependency.
package celenv

import policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"

// Kind is the CEL type of a variable.
type Kind int

// Variable kinds.
const (
	String Kind = iota
	Bool
	Int
	MapStringDyn        // map(string, dyn)
	MapStringListString // map(string, list(string))
	Object              // object type named by Var.Object
)

// Var is one declared variable.
type Var struct {
	Name   string // e.g. "caller.Agent"
	Kind   Kind
	Object string // type name, for Kind Object
}

// ContextVars lists the request, response and fault variables.
var ContextVars = []Var{
	{Name: "processing.phase", Kind: String},
	{Name: "request", Kind: Object, Object: "RequestContext"},
	{Name: "request.Headers", Kind: MapStringListString},
	{Name: "request.Body", Kind: MapStringDyn},
	{Name: "request.Path", Kind: String},
	{Name: "request.Method", Kind: String},
	{Name: "request.RequestID", Kind: String},
	{Name: "request.Metadata", Kind: MapStringDyn},
	{Name: "response", Kind: Object, Object: "ResponseContext"},
	{Name: "response.RequestHeaders", Kind: MapStringListString},
	{Name: "response.RequestBody", Kind: MapStringDyn},
	{Name: "response.RequestPath", Kind: String},
	{Name: "response.RequestMethod", Kind: String},
	{Name: "response.ResponseHeaders", Kind: MapStringListString},
	{Name: "response.ResponseBody", Kind: MapStringDyn},
	{Name: "response.ResponseStatus", Kind: Int},
	{Name: "response.RequestID", Kind: String},
	{Name: "response.Metadata", Kind: MapStringDyn},
	{Name: "fault", Kind: MapStringDyn},
	{Name: "fault.Source", Kind: String},
	{Name: "fault.Code", Kind: String},
	{Name: "fault.Type", Kind: String},
	{Name: "fault.Direction", Kind: String},
	{Name: "fault.Message", Kind: String},
	{Name: "fault.Policy", Kind: String},
	{Name: "fault.PolicyVersion", Kind: String},
	{Name: "fault.PolicyPhase", Kind: String},
	{Name: "fault.RouteKey", Kind: String},
	{Name: "fault.Status", Kind: Int},
	{Name: "fault.OriginalStatus", Kind: Int},
	{Name: "fault.ResponseCommitted", Kind: Bool},
}

// AllVars is every declared variable: ContextVars, then CallerVars. There is no caller root
// map, so a misspelt caller.* name is a compile error rather than a missing map key.
func AllVars() []Var {
	out := make([]Var, 0, len(ContextVars)+len(CallerVars))
	out = append(out, ContextVars...)
	return append(out, CallerVars...)
}

// CallerRoot is the name every caller.* variable starts with. An expression whose text does
// not contain it cannot reference one.
const CallerRoot = "caller"

const callerPrefix = CallerRoot + "."

// CallerVars lists the caller.* variables (spec §5.4).
var CallerVars = []Var{
	{Name: "caller.SubjectType", Kind: String},
	{Name: "caller.SubjectSource", Kind: String},
	{Name: "caller.ActorType", Kind: String},
	{Name: "caller.ActorSource", Kind: String},
	{Name: "caller.Agent", Kind: String},
	{Name: "caller.User", Kind: String},
	{Name: "caller.Delegated", Kind: Bool},
	{Name: "caller.Depth", Kind: Int},
	{Name: "caller.Truncated", Kind: Bool},
	{Name: "caller.ExternalActor", Kind: Bool},
	{Name: "caller.ExternalInChain", Kind: Bool},
	{Name: "caller.Tier", Kind: String},
	{Name: "caller.ActingType", Kind: String},
}

// CallerActivation returns the activation entries for the caller.* variables, read through
// ResolveCaller. Without an authenticated caller every value is the unknown/zero value.
func CallerActivation(ac *policy.AuthContext) map[string]interface{} {
	c, ok := policy.ResolveCaller(ac)
	subject := ""
	if ok {
		if n := policy.ResolveAuthNode(ac); n != nil {
			subject = n.Subject
		}
	}
	actorType, actorSource, external := "", "", false
	if c.Actor != nil {
		actorType, actorSource, external = c.Actor.Type, c.Actor.TypeSource, c.Actor.External
	}
	user := ""
	if c.SubjectType == policy.CallerTypeUser {
		user = subject
	}
	return map[string]interface{}{
		callerPrefix + "SubjectType":     c.SubjectType,
		callerPrefix + "SubjectSource":   c.SubjectTypeSource,
		callerPrefix + "ActorType":       actorType,
		callerPrefix + "ActorSource":     actorSource,
		callerPrefix + "Agent":           c.AgentID(subject),
		callerPrefix + "User":            user,
		callerPrefix + "Delegated":       c.Delegated,
		callerPrefix + "Depth":           int64(c.DelegationDepth),
		callerPrefix + "Truncated":       c.ChainTruncated,
		callerPrefix + "ExternalActor":   external,
		callerPrefix + "ExternalInChain": c.ExternalInChain,
		callerPrefix + "Tier":            c.TrustTier,
		callerPrefix + "ActingType":      c.ActingType(),
	}
}

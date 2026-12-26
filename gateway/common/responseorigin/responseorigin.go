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

// Package responseorigin names the dynamic metadata in which the policy engine tells the router's
// access log who decided a response.
//
// The engine writes it, and the gateway controller's default access-log format reads it by name. The
// names live here because a private copy on either side would drift, and the failure is silent: a
// field that nothing writes is only an empty column in the log.
//
// The metadata is a struct, held at MetadataKey in the namespace of the ext_proc filter. Deployments
// copy the default format into their own configuration, so a released name must not change.
package responseorigin

const (
	// MetadataKey holds the struct. The engine reserves it: one that a policy sets is dropped.
	MetadataKey = "response_origin"

	// FieldDetail is the label that says who decided the response, a string.
	FieldDetail = "detail"
	// FieldPolicy is the name of the policy that decided it, a string. Absent for the gateway's own
	// errors.
	FieldPolicy = "policy"
	// FieldPolicyPhase is the phase that policy ran in, a string. Absent when FieldPolicy is.
	FieldPolicyPhase = "policyPhase"
	// FieldOriginalStatus is the status the backend or the router had sent, a number. Absent when
	// neither had responded.
	FieldOriginalStatus = "originalStatus"
)

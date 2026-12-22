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

// Package state is the policy-facing contract of the state store that the Policy
// Engine owns and hands to every Go policy through PolicyMetadata.State.
//
// The package imports only the Go standard library and other sdk/core packages, so
// a policy can depend on it without pulling in the engine, Redis or any third-party
// module. A test checks this (imports_test.go).
//
// # States
//
// A state is the unit of quota and access. There are two kinds:
//
//   - The policy's private state: one area per policy name and major version,
//     shared by every API and route the policy is attached to. Store.Private
//     returns it. A policy keeps data apart per API, route or instance by adding
//     md.APIId, md.RouteName or an instance-specific part to its keys.
//   - Shared states: named areas that collaborating policies use together. A
//     shared state is owned by one policy, which declares it in an exported
//     GetStateDeclarations function, or defined by the operator in gateway
//     configuration. Store.Shared returns one only when the policy owns it or
//     lists it in its declarations, and only with the access resolved for it.
//
// # Kinds of data
//
// Every State offers four kinds of data:
//
//   - The object cache (State.Objects) holds live Go values in replica memory,
//     never serialized and never sent outside the replica. GetOrLoad runs one load
//     for all concurrent callers that miss the same key. Every caller gets the same
//     object, so stored objects are read-only: to change one, store a new object.
//   - The key-value store (State.KeyValue) holds byte values with a time-to-live, and
//     offers SetIfAbsent for exclusive leases. It keeps its own copy of every value
//     it stores and returns a copy on every read. In redis mode it is shared by
//     every replica of the gateway.
//   - Counters (State.Counters) count whole amounts within a window: a fixed
//     window aligned with time.Truncate (Window{Size: d}) or a calendar day, week,
//     month or year in UTC or an IANA time zone (Calendar). They count either
//     strictly (every increment applied at once) or batched (increments accumulated
//     locally and flushed at a fixed interval), and IncrByIfBelow adds only while
//     the total stays within a limit.
//   - Float counters (State.FloatCounters) do the same for fractional amounts,
//     such as an estimated spend, in floating point.
//
// Keys are made of parts (NewKey). Each part is encoded on its own, so parts never
// run into each other and no key can reach another state's data. Every error is,
// or wraps, one of the sentinels in errors.go, and no error message contains a key
// or a value.
package state

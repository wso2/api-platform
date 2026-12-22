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

// MaxNameLength is the longest a shared-state name may be.
const MaxNameLength = 64

// Access is a policy's access to a shared state.
type Access int

const (
	// AccessNone gives no access. As a Used.MinAccess it means "any access".
	AccessNone Access = iota
	// ReadOnly allows reads only: Get on the object cache, the key-value store and
	// counters. Every write, delete, set-if-absent and increment, and every object-cache
	// GetOrLoad, returns ErrPermission, whether or not the object is cached; the
	// loader never runs.
	ReadOnly
	// ReadWrite allows every operation: reads, writes, deletes, set-if-absent,
	// increments and object-cache GetOrLoad.
	ReadWrite
)

// String returns "none", "read-only" or "read-write", the words gateway
// configuration and logs use.
func (a Access) String() string {
	switch a {
	case AccessNone:
		return "none"
	case ReadOnly:
		return "read-only"
	case ReadWrite:
		return "read-write"
	default:
		return "unknown"
	}
}

// Declarations lists the shared states a policy owns and uses. A policy returns them
// from an optional exported package-level function:
//
//	func GetStateDeclarations() state.Declarations
//
// The gateway reads them at startup, before any API is deployed. A policy without the
// function declares nothing and can use only its private state.
type Declarations struct {
	// Owns lists the shared states this policy owns, each with the single access
	// level every other policy gets. The owner always has read-write.
	Owns []Owned
	// Uses lists shared states owned by another policy or defined by the operator.
	Uses []Used
}

// Owned declares a shared state the policy owns.
type Owned struct {
	// Name is 1 to 64 characters: lowercase letters, digits and hyphens.
	Name string
	// Others is the access every other policy that lists the shared state gets:
	// ReadOnly or ReadWrite.
	Others Access
}

// Used declares a shared state the policy uses but doesn't own.
type Used struct {
	Name string
	// MinAccess is the access the policy needs. If its effective access is lower,
	// the policy fails to load. AccessNone means "any access"; it never grants
	// access.
	MinAccess Access
}

// ValidName reports whether name is a valid shared-state name: 1 to MaxNameLength
// characters, each a lowercase ASCII letter, a digit or a hyphen.
func ValidName(name string) bool {
	if len(name) == 0 || len(name) > MaxNameLength {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

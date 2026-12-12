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

package policyv1alpha2

import "testing"

func TestCallerContextDelegation(t *testing.T) {
	for want, c := range map[string]*CallerContext{
		DelegationDirect:      {},
		DelegationDelegated:   {Delegated: true, Actor: &ActorInfo{Subject: "a"}},
		DelegationSynthesised: {Delegated: true, Actor: &ActorInfo{Subject: "a", Synthesised: true}},
		DelegationTruncated:   {Delegated: true, ChainTruncated: true, Actor: &ActorInfo{Subject: "a", Synthesised: true}},
		DelegationMalformed:   {Delegated: true, ChainTruncated: true, Actor: &ActorInfo{Malformed: true}},
	} {
		if got := c.Delegation(); got != want {
			t.Errorf("Delegation() = %q, want %q (%+v)", got, want, c)
		}
	}
	var none *CallerContext
	if got := none.Delegation(); got != DelegationDirect {
		t.Errorf("nil Delegation() = %q", got)
	}
}

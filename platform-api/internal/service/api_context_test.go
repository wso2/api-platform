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

package service

import (
	"strings"
	"testing"
)

// The gateway replaces `$version` in a context with the version the API is deployed at, so the
// Platform API has to accept a context that carries the placeholder, and still refuse anything
// that only looks like it.
func TestIsValidContextVersionPlaceholder(t *testing.T) {
	service := &APIService{}

	cases := []struct {
		context string
		want    bool
	}{
		{"/orders/$version", true},
		{"/$version", true},
		{"/orders/$version/items", true},
		{"/orders/1.0.0/$version", true},
		{"/orders/$version/", true},
		{"/orders/v1.2.3", true},
		{"/test", true},
		{"/", true},
		{"/orders/$versionx", false},
		{"/orders/$version-2", false},
		{"/orders/$", false},
		{"/orders/$Version", false},
		{"orders/$version", false},
		{"/" + strings.Repeat("a", 232), false},
	}

	for _, tc := range cases {
		if got := service.isValidContext(tc.context); got != tc.want {
			t.Errorf("isValidContext(%q) = %v, want %v", tc.context, got, tc.want)
		}
	}
}

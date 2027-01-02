/*
 * Copyright (c) 2027, Choreo Labs LLC. (https://choreolabs.com).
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

package main

import (
	"strings"
	"testing"
)

// The layout is Envoy's: one space a level, fields in the order Envoy prints them.
const configDump = `{
 "configs": [
  {
   "@type": "type.googleapis.com/envoy.admin.v3.RoutesConfigDump",
   "version_info": "12",
   "dynamic_route_configs": [
    {
     "name": "GET|/orders/{id}|*",
     "match": {
      "headers": [
       {
        "name": ":method",
        "string_match": {
         "exact": "GET"
        }
       },
       {
        "name": "x-tenant-key",
        "string_match": {
         "exact": "SECRET"
        },
        "invert_match": true
       },
       {
        "name": "x-other",
        "safe_regex_match": {
         "regex": "SECRET.*"
        }
       }
      ],
      "query_parameters": [
       {
        "name": "token",
        "string_match": {
         "prefix": "SECRET"
        }
       }
      ],
      "path": "/orders",
      "safe_regex": {
       "regex": "^/orders/[^/]+$"
      }
     },
     "route": {
      "cluster": "orders \u0026 \u003cmore\u003e",
      "timeout": "60s",
      "max_requests": 1024,
      "ratio": 0.25,
      "nothing": null,
      "empty": "",
      "none": [],
      "no_fields": {}
     },
     "request_headers_to_add": [
      {
       "header": {
        "key": "authorization",
        "value": "Bearer SECRET"
       }
      }
     ],
     "direct_response": {
      "body": {
       "inline_string": "SECRET"
      }
     }
    }
   ],
   "error_state": {
    "details": "header { value: \"SECRET\" }: Proto constraint validation failed",
    "last_update_attempt": "2027-01-02T08:10:54.793Z"
   }
  },
  {
   "inline_code": "-- SECRET",
   "a_field_of_a_later_release": [
    "SECRET",
    [
     "SECRET"
    ],
    {
     "name": "shown"
    }
   ]
  }
 ]
}
`

func TestConfigDump(t *testing.T) {
	e := startEnvoy(t, "info", "")
	e.pages["/config_dump"] = configDump

	code, stdout, stderr := e.run("config", "dump", "--show-values")
	if code != 0 || stdout != configDump {
		t.Errorf("--show-values: exit code %d, error %q, output %s", code, stderr, stdout)
	}

	// Only the values that hold a credential may differ.
	want := configDump
	for _, value := range []string{
		`"header { value: \"SECRET\" }: Proto constraint validation failed"`,
		`"Bearer SECRET"`, `"SECRET.*"`, `"-- SECRET"`, `"SECRET"`,
	} {
		want = strings.ReplaceAll(want, value, `"***"`)
	}
	if code, stdout, stderr = e.run("config", "dump"); code != 0 || stdout != want {
		t.Errorf("exit code %d, error %q, output %s\nwant %s", code, stderr, stdout, want)
	}
}

// Nothing may be printed of an answer that breaks off: it could pass for the whole configuration.
func TestConfigDumpIsIncomplete(t *testing.T) {
	e := startEnvoy(t, "info", "")
	for _, page := range []string{"", configDump[:len(configDump)/2], "{}{}", "not JSON"} {
		e.pages["/config_dump"] = page
		if code, stdout, stderr := e.run("config", "dump"); code != 1 || stdout != "" || !strings.Contains(stderr, "read Envoy's configuration") {
			t.Errorf("%.20q: exit code %d, output %q, error %q", page, code, stdout, stderr)
		}
	}
}

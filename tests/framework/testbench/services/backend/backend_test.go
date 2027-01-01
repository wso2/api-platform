/*
 * Copyright (c) 2026-2027, Choreo Labs LLC. (https://choreolabs.com).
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

package backend

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

// get sends a GET request for target to a new backend and returns the reply.
func get(target string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	New().Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, target, nil))
	return recorder
}

func TestAnalyticsResponseHeadersAreDeterministic(t *testing.T) {
	for _, path := range []string{"/analytics-headers", "/analytics-headers/no-policy"} {
		t.Run(path, func(t *testing.T) {
			recorder := get(path)

			require.Equal(t, http.StatusOK, recorder.Code)
			require.Equal(t, "allowed", recorder.Header().Get("X-Allowed-Response"))
			require.Equal(t, "denied", recorder.Header().Get("X-Denied-Response"))
			require.Equal(t, "removed", recorder.Header().Get("X-Removed-Response"))
			require.Equal(t, []string{"first", "second"}, recorder.Header().Values("X-Multi-Response"))
			require.Empty(t, recorder.Header().Values("X-Correlation-Response"))
		})
	}
}

func TestAnalyticsResponseReflectsCorrelationID(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/analytics-headers/concurrent", nil)
	req.Header.Set("X-Correlation-Id", "req-7")
	recorder := httptest.NewRecorder()

	New().Handler().ServeHTTP(recorder, req)

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, []string{"req-7"}, recorder.Header().Values("X-Correlation-Response"))
}

func TestAnalyticsResponseHeadersAreNotAddedToOtherPaths(t *testing.T) {
	recorder := get("/ordinary")

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Empty(t, recorder.Header().Get("X-Allowed-Response"))
	require.Empty(t, recorder.Header().Get("X-Denied-Response"))
	require.Empty(t, recorder.Header().Get("X-Removed-Response"))
	require.Empty(t, recorder.Header().Values("X-Multi-Response"))
}

func TestCorrelationIDIsNotReflectedOnOtherPaths(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/ordinary", nil)
	req.Header.Set("X-Correlation-Id", "req-7")
	recorder := httptest.NewRecorder()

	New().Handler().ServeHTTP(recorder, req)

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Empty(t, recorder.Header().Values("X-Correlation-Response"))
}

func TestRequestedResponseHeaderIsSent(t *testing.T) {
	recorder := get("/items?responseHeader=X-Backend-Marker:sent")

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, []string{"sent"}, recorder.Header().Values("X-Backend-Marker"))
}

func TestRequestedResponseHeaderWithoutColonIsRejected(t *testing.T) {
	recorder := get("/items?responseHeader=X-Backend-Marker")

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	require.Equal(t, "text/plain; charset=utf-8", recorder.Header().Get("Content-Type"))
	require.Equal(t, "responseHeader \"X-Backend-Marker\" must be Name:Value\n", recorder.Body.String())
	require.Empty(t, recorder.Header().Values("X-Backend-Marker"))
}

func TestRequestedResponseHeaderWithoutNameIsRejected(t *testing.T) {
	recorder := get("/items?responseHeader=:sent")

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	require.Equal(t, "responseHeader \":sent\" must be Name:Value\n", recorder.Body.String())
}

func TestSpacesAroundRequestedResponseHeaderAreTrimmed(t *testing.T) {
	recorder := get("/items?responseHeader=%20X-Backend-Marker%20:%20sent%20")

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, []string{"sent"}, recorder.Header().Values("X-Backend-Marker"))
}

func TestRequestedResponseHeaderWithBlankNameIsRejected(t *testing.T) {
	recorder := get("/items?responseHeader=%20:sent")

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	require.Equal(t, "responseHeader \" :sent\" must be Name:Value\n", recorder.Body.String())
}

func TestRequestedResponseHeaderWithInvalidNameIsRejected(t *testing.T) {
	for _, name := range []string{"Bad%20Name", "%0AX-A", "X(A)"} {
		t.Run(name, func(t *testing.T) {
			recorder := get("/items?responseHeader=" + name + ":sent")

			require.Equal(t, http.StatusBadRequest, recorder.Code)
			require.Contains(t, recorder.Body.String(), "has an invalid header name")
		})
	}
}

func TestRequestedResponseHeaderWithControlCharacterIsRejected(t *testing.T) {
	for _, value := range []string{"se%0Dnt", "sent%0D", "sent%0A", "%00sent", "sent%7F"} {
		t.Run(value, func(t *testing.T) {
			recorder := get("/items?responseHeader=X-Backend-Marker:" + value)

			require.Equal(t, http.StatusBadRequest, recorder.Code)
			require.Contains(t, recorder.Body.String(), "has a control character in its value")
			require.Empty(t, recorder.Header().Values("X-Backend-Marker"))
		})
	}
}

func TestRequestedResponseHeaderInUnreadableQueryIsRejected(t *testing.T) {
	for _, tc := range []struct {
		name  string
		query string
		want  string
	}{
		{"raw semicolon", "responseHeader=Set-Cookie:a=b;Path=/", "responseHeader: invalid semicolon separator in query\n"},
		{"broken percent code", "responseHeader=X-Backend-Marker:100%", "responseHeader: invalid URL escape \"%\"\n"},
		{"raw semicolon in another parameter", "responseHeader=X-Backend-Marker:sent&other=a;b", "responseHeader: invalid semicolon separator in query\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := get("/items?" + tc.query)

			require.Equal(t, http.StatusBadRequest, recorder.Code)
			require.Equal(t, tc.want, recorder.Body.String())
		})
	}
}

func TestOwnedResponseHeaderIsRejected(t *testing.T) {
	for _, name := range []string{
		"Content-Type", "Content-Length", "Content-Encoding", "Transfer-Encoding", "Connection",
		"Keep-Alive", "Proxy-Connection", "TE", "Trailer", "Upgrade", "X-Request-Id",
		"content-length",
	} {
		t.Run(name, func(t *testing.T) {
			recorder := get("/items?responseHeader=" + name + ":1")

			require.Equal(t, http.StatusBadRequest, recorder.Code)
			require.Contains(t, recorder.Body.String(), "responseHeader cannot set ")
		})
	}
}

func TestRequestedResponseHeaderValuesAreSentAsWritten(t *testing.T) {
	for _, tc := range []struct {
		name   string
		query  string
		header string
		want   []string
	}{
		{"repeated name keeps its order", "responseHeader=X-Multi:first&responseHeader=X-Multi:second", "X-Multi", []string{"first", "second"}},
		{"value containing a colon", "responseHeader=Access-Control-Allow-Origin:http://a.example.com", "Access-Control-Allow-Origin", []string{"http://a.example.com"}},
		{"empty value", "responseHeader=X-Empty:", "X-Empty", []string{""}},
		{"encoded space", "responseHeader=X-Encoded:a%20b", "X-Encoded", []string{"a b"}},
		{"encoded plus", "responseHeader=X-Encoded:a%2Bb", "X-Encoded", []string{"a+b"}},
		{"punctuation in a name", "responseHeader=X_A.b:sent", "X_A.b", []string{"sent"}},
		{"tab inside a value", "responseHeader=X-Encoded:a%09b", "X-Encoded", []string{"a\tb"}},
		{"literal plus is a space", "responseHeader=X-Encoded:a+b", "X-Encoded", []string{"a b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := get("/items?" + tc.query)

			require.Equal(t, http.StatusOK, recorder.Code)
			require.Equal(t, tc.want, recorder.Header().Values(tc.header))
		})
	}
}

func TestSeveralRequestedResponseHeadersAreSent(t *testing.T) {
	recorder := get("/items?responseHeader=X-One:1&responseHeader=X-Two:2")

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, []string{"1"}, recorder.Header().Values("X-One"))
	require.Equal(t, []string{"2"}, recorder.Header().Values("X-Two"))
}

func TestRequestedResponseHeaderKeepsTheReflection(t *testing.T) {
	recorder := get("/items?responseHeader=X-Backend-Marker:sent")

	require.Equal(t, "application/json", recorder.Header().Get("Content-Type"))
	require.JSONEq(t, `{
		"method": "GET",
		"path": "/items",
		"query": "responseHeader=X-Backend-Marker:sent",
		"headers": {"Host": ["example.com"]}
	}`, recorder.Body.String())
}

func TestRequestedResponseHeaderIsSentWithStatusCode(t *testing.T) {
	recorder := get("/items?statusCode=404&responseHeader=X-Backend-Marker:sent")

	// Result holds the headers as they were when the status was written.
	response := recorder.Result()
	require.Equal(t, http.StatusNotFound, response.StatusCode)
	require.Equal(t, []string{"sent"}, response.Header.Values("X-Backend-Marker"))
}

func TestRequestedResponseHeaderIsSentOnDelay(t *testing.T) {
	recorder := get("/delay/0?responseHeader=X-Backend-Marker:sent")

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, []string{"sent"}, recorder.Header().Values("X-Backend-Marker"))
}

func TestRequestedResponseHeaderIsAddedBesideAnalyticsHeaders(t *testing.T) {
	recorder := get("/analytics-headers?responseHeader=X-Backend-Marker:sent&responseHeader=X-Multi-Response:third")

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, []string{"sent"}, recorder.Header().Values("X-Backend-Marker"))
	require.Equal(t, "allowed", recorder.Header().Get("X-Allowed-Response"))
	require.Equal(t, []string{"first", "second", "third"}, recorder.Header().Values("X-Multi-Response"))
}

func TestNoCustomResponseHeadersAreAddedUnlessRequested(t *testing.T) {
	for _, target := range []string{
		"/items",
		"/items?responseHeaders=X-Backend-Marker:sent",
		"/items?other=a;b",
		"/items?other=100%",
	} {
		t.Run(target, func(t *testing.T) {
			recorder := get(target)

			require.Equal(t, http.StatusOK, recorder.Code)
			require.Equal(t, http.Header{"Content-Type": {"application/json"}}, recorder.Header())
		})
	}
}

func TestRequestedResponseHeaderIsIgnoredOnFixedReplies(t *testing.T) {
	for _, target := range []string{
		"/health?responseHeader=X-Backend-Marker:sent",
		"/sandbox/whoami?responseHeader=X-Backend-Marker:sent",
	} {
		t.Run(target, func(t *testing.T) {
			recorder := get(target)

			require.Equal(t, http.StatusOK, recorder.Code)
			require.Equal(t, http.Header{"Content-Type": {"application/json"}}, recorder.Header())
		})
	}
}

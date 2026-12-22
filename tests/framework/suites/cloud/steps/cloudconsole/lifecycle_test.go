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

package cloudconsole

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha3"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"log/slog"
	"maps"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/cucumber/godog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corecatalog "github.com/wso2/api-platform/tests/framework/core/catalog/cloudconsole"
	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/components"
	frameworkruntime "github.com/wso2/api-platform/tests/framework/core/runtime"
	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/retry"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
	"github.com/wso2/api-platform/tests/framework/core/util/unique"
	"github.com/wso2/api-platform/tests/framework/suites/cloud/setup/finalizer"
	"github.com/wso2/api-platform/tests/framework/testbench/services/specs"
	"gopkg.in/yaml.v3"
)

func TestBearerTokenReadsAndCachesEnvironmentToken(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "access-token")
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))

	token, err := bearerToken(ctx)
	require.NoError(t, err)
	require.Equal(t, "access-token", token)

	t.Setenv(cloudConsoleAccessTokenEnv, "a-different-token")
	token, err = bearerToken(ctx)
	require.NoError(t, err)
	require.Equal(t, "access-token", token)
}

func TestBearerTokenRequiresEnvironmentToken(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "")
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))

	_, err := bearerToken(ctx)
	require.ErrorContains(t, err, cloudConsoleAccessTokenEnv)
}

// writeTokenFile writes token to a file in a test directory and returns its path.
func writeTokenFile(t *testing.T, path, token string) string {
	t.Helper()
	if path == "" {
		path = filepath.Join(t.TempDir(), "token")
	}
	require.NoError(t, os.WriteFile(path, []byte(token+"\n"), 0o600))
	return path
}

func TestBearerTokenReadsTheTokenFileOnEveryCall(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "env-token")
	path := writeTokenFile(t, "", "first-token")
	t.Setenv(cloudConsoleAccessTokenFileEnv, path)
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	local, _ := tcontext.LocalOf(ctx)
	local.Set(keyToken, "token-kept-from-an-earlier-step")

	token, err := bearerToken(ctx)
	require.NoError(t, err)
	require.Equal(t, "first-token", token, "the file wins over the environment and the context")

	writeTokenFile(t, path, "second-token")
	token, err = bearerToken(ctx)
	require.NoError(t, err)
	require.Equal(t, "second-token", token, "a replaced file is read again")
}

func TestBearerTokenReportsAnUnreadableOrEmptyTokenFile(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "env-token")
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))

	t.Setenv(cloudConsoleAccessTokenFileEnv, filepath.Join(t.TempDir(), "missing"))
	_, err := bearerToken(ctx)
	require.ErrorContains(t, err, cloudConsoleAccessTokenFileEnv)

	t.Setenv(cloudConsoleAccessTokenFileEnv, writeTokenFile(t, "", "  "))
	_, err = bearerToken(ctx)
	require.ErrorContains(t, err, "is empty")
	require.NotContains(t, err.Error(), "env-token")
}

func TestIdentityPlatformReadsItsTokenFile(t *testing.T) {
	t.Setenv(cloudIAMAccessTokenEnv, "")
	t.Setenv(cloudIAMAPIURLEnv, "https://iam.example.com/iam/v1")
	t.Setenv(cloudIAMAccessTokenFileEnv, writeTokenFile(t, "", "iam-token"))

	identity, err := identityPlatformFromEnv(httpx.NewClient(httpx.Options{Timeout: time.Second}))
	require.NoError(t, err)
	require.Equal(t, "iam-token", identity.token)
}

// authorizationRecorder answers every request with an empty list and keeps the Authorization
// header of each.
type authorizationRecorder struct {
	mu   sync.Mutex
	sent []string
}

func (r *authorizationRecorder) handler(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.sent = append(r.sent, req.Header.Get("Authorization"))
	r.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{"list": []map[string]any{}})
}

func (r *authorizationRecorder) headers() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.sent)
}

func TestLiveTokenUsesTheFileOnlyWhenItCanBeRead(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenFileEnv, "")
	require.Equal(t, "held-token", liveConsoleToken("held-token"), "no file: the token given is sent")

	t.Setenv(cloudConsoleAccessTokenFileEnv, writeTokenFile(t, "", "file-token"))
	require.Equal(t, "file-token", liveConsoleToken("held-token"))

	t.Setenv(cloudConsoleAccessTokenFileEnv, filepath.Join(t.TempDir(), "missing"))
	require.Equal(t, "held-token", liveConsoleToken("held-token"), "an unreadable file keeps the token given")
}

// recordingServer starts a server that answers like authorizationRecorder and returns its URL.
func recordingServer(t *testing.T, recorder *authorizationRecorder) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(recorder.handler))
	t.Cleanup(server.Close)
	return server.URL
}

func TestIdentityPlatformSendsAReplacedTokenFileOnItsNextRequest(t *testing.T) {
	path := writeTokenFile(t, "", "first-token")
	t.Setenv(cloudIAMAccessTokenFileEnv, path)
	recorder := &authorizationRecorder{}
	identity := identityPlatform{client: httpx.NewClient(httpx.Options{Timeout: 5 * time.Second}),
		base: recordingServer(t, recorder), token: "token-at-start"}

	_, err := identity.do(context.Background(), http.MethodGet, "/organization-units", nil)
	require.NoError(t, err)
	writeTokenFile(t, path, "second-token")
	_, err = identity.do(context.Background(), http.MethodGet, "/organization-units", nil)
	require.NoError(t, err)

	require.Equal(t, []string{"Bearer first-token", "Bearer second-token"}, recorder.headers())
}

func TestStarterPollSendsAReplacedTokenFileOnItsNextRequest(t *testing.T) {
	path := writeTokenFile(t, "", "first-token")
	t.Setenv(cloudConsoleAccessTokenFileEnv, path)
	recorder := &authorizationRecorder{}
	platform := organisationAPI{client: httpx.NewClient(httpx.Options{Timeout: 5 * time.Second}),
		base: recordingServer(t, recorder), token: "token-at-start"}

	_, err := platform.get(context.Background(), "/managed-gateways/gw-1")
	require.NoError(t, err)
	writeTokenFile(t, path, "second-token")
	_, err = platform.get(context.Background(), "/managed-gateways/gw-1")
	require.NoError(t, err)

	require.Equal(t, []string{"Bearer first-token", "Bearer second-token"}, recorder.headers())
}

func TestCleanupSendsAReplacedTokenFileOnItsNextRequest(t *testing.T) {
	path := writeTokenFile(t, "", "first-token")
	t.Setenv(cloudConsoleAccessTokenFileEnv, path)
	recorder := &authorizationRecorder{}
	client := httpx.NewClient(httpx.Options{Timeout: 5 * time.Second})
	base := recordingServer(t, recorder)

	_, err := listCollection(context.Background(), client, base, "token-at-start", "/subscription-plans")
	require.NoError(t, err)
	writeTokenFile(t, path, "second-token")
	require.NoError(t, deleteLeftover(context.Background(), client, base, "token-at-start", "/subscription-plans", "syn-plan-1"))

	require.Equal(t, []string{"Bearer first-token", "Bearer second-token"}, recorder.headers())
}

func TestPortalDeleteRetrySendsAReplacedTokenFile(t *testing.T) {
	fastPortalPolls(t)
	path := writeTokenFile(t, "", "first-token")
	t.Setenv(cloudConsoleAccessTokenFileEnv, path)
	var mu sync.Mutex
	var sent []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, r.Header.Get("Authorization"))
		if len(sent) == 1 {
			// The portal is still being built; the token file is replaced before the retry.
			writeTokenFile(t, path, "second-token")
			w.WriteHeader(http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(server.Close)

	require.NoError(t, deletePortal(context.Background(), httpx.NewClient(httpx.Options{Timeout: 5 * time.Second}),
		server.URL, "token-at-start", "syn-portal-1", time.Minute))

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"Bearer first-token", "Bearer second-token"}, sent)
}

func TestRestoreDefaultSendsAReplacedTokenFileOnItsUpdate(t *testing.T) {
	path := writeTokenFile(t, "", "first-token")
	t.Setenv(cloudConsoleAccessTokenFileEnv, path)
	var mu sync.Mutex
	var sent []string
	topo := cloudAPIStub(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, r.Method+" "+r.Header.Get("Authorization"))
		if r.Method == http.MethodGet {
			writeTokenFile(t, path, "second-token")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "gw-1", "isDefault": false})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "gw-1", "isDefault": true})
	})
	deleter := restoreDefaultDeleter(topo, httpx.NewClient(httpx.Options{Timeout: 5 * time.Second}))

	require.NoError(t, deleter(context.Background(), cleanup.Resource{Kind: kindDefaultRestore, ID: "gw-1"}))

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"GET Bearer first-token", "PUT Bearer second-token"}, sent)
}

func TestStarterSendsTheTokenTheFileHoldsWhenAScenarioAsks(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "")
	t.Setenv(cloudGatewayPinEnv, "")
	path := writeTokenFile(t, "", "token-at-start")
	t.Setenv(cloudConsoleAccessTokenFileEnv, path)
	recorder := &authorizationRecorder{}
	server := httptest.NewServer(http.HandlerFunc(recorder.handler))
	t.Cleanup(server.Close)
	starter, err := NewStarter()
	require.NoError(t, err)
	starter.pollInterval = retry.BaseInterval
	require.NoError(t, starter.StartAt(context.Background(), server.URL))

	writeTokenFile(t, path, "token-later-in-the-run")
	// Whether the project is found does not matter here, only the token the starter sends.
	_ = starter.checkScenario(context.Background(), "a scenario that needs its project", []precondition{projectOneNeed})

	sent := recorder.headers()
	require.NotEmpty(t, sent)
	for _, header := range sent {
		require.Equal(t, "Bearer token-later-in-the-run", header)
	}
}

func TestFinalizerSendsTheTokenTheFileHoldsAtTheEnd(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "")
	path := writeTokenFile(t, "", "token-at-start")
	t.Setenv(cloudConsoleAccessTokenFileEnv, path)
	recorder := &authorizationRecorder{}
	topo := cloudAPIStub(t, recorder.handler)
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)
	finalizer := NewFinalizer()
	finalizer.Watch(base, "abcde234")

	writeTokenFile(t, path, "token-at-the-end")
	_, err = finalizer.Finalize(context.Background())
	require.NoError(t, err)

	sent := recorder.headers()
	require.NotEmpty(t, sent)
	for _, header := range sent {
		require.Equal(t, "Bearer token-at-the-end", header)
	}
}

func TestCloudAPIURLUsesResolvedEndpointAsBase(t *testing.T) {
	require.Equal(t,
		"https://cloud.example.com/apip-platform-api-apip-platform-api-endpoint/api/v0.9/projects",
		cloudAPIURL("https://cloud.example.com/apip-platform-api-apip-platform-api-endpoint/api/v0.9/", "/projects"))
}

func TestCloudResourceURLEscapesID(t *testing.T) {
	require.Equal(t,
		"https://cloud.example.com/apip-platform-api-apip-platform-api-endpoint/api/v0.9/projects/id%2Fwith%20separator",
		cloudResourceURL("https://cloud.example.com/apip-platform-api-apip-platform-api-endpoint/api/v0.9", "/projects", "id/with separator"))
}

func TestResolveCloudDataPlaneURLRequiresHTTPSAndApproval(t *testing.T) {
	t.Setenv(cloudDataPlaneDomainsEnv, "")
	for _, target := range []string{
		"", "relative/path", "http://gateway.example.com/api", "ftp://gateway.example.com/api",
		"//gateway.example.com/api", "https://127.0.0.1/api", "https://10.0.0.1/api",
		"https://example.com/api", "https://synthetic-wso2cloud.gateway.development.example:8443/api",
		"https://user:password@synthetic-wso2cloud.gateway.development.example/api",
	} {
		_, err := resolveCloudDataPlaneURL(context.Background(), target)
		require.Error(t, err, target)
	}
	_, err := resolveCloudDataPlaneURL(context.Background(), "https://synthetic-wso2cloud.gateway.wso2.com/api")
	require.NoError(t, err)
}

func TestResolveCloudDataPlaneURLApprovesConfiguredDomains(t *testing.T) {
	const wso2Gateway = "https://abc-gw-p1.gateway.dp.dev.cloud.wso2.com/api"
	const stageGateway = "https://abc-gw-p1.dp1.us.stage.example/api"
	t.Run("unset approves gateway hosts under wso2.com only", func(t *testing.T) {
		t.Setenv(cloudDataPlaneDomainsEnv, "")
		_, err := resolveCloudDataPlaneURL(context.Background(), wso2Gateway)
		require.NoError(t, err)
		_, err = resolveCloudDataPlaneURL(context.Background(), stageGateway)
		require.Error(t, err)
	})
	t.Run("blank keeps the default", func(t *testing.T) {
		t.Setenv(cloudDataPlaneDomainsEnv, "  ")
		_, err := resolveCloudDataPlaneURL(context.Background(), wso2Gateway)
		require.NoError(t, err)
		_, err = resolveCloudDataPlaneURL(context.Background(), stageGateway)
		require.Error(t, err)
	})
	t.Run("a configured domain approves one label in front of it", func(t *testing.T) {
		t.Setenv(cloudDataPlaneDomainsEnv, "dp1.us.stage.example")
		got, err := resolveCloudDataPlaneURL(context.Background(), stageGateway)
		require.NoError(t, err)
		require.Equal(t, stageGateway, got)
		_, err = resolveCloudDataPlaneURL(context.Background(), wso2Gateway)
		require.Error(t, err, "a configured domain replaces the default")
	})
	t.Run("a configured domain approves nothing else", func(t *testing.T) {
		t.Setenv(cloudDataPlaneDomainsEnv, "dp1.us.stage.example")
		for _, target := range []string{
			"https://dp1.us.stage.example/api",
			"https://a.abc-gw-p1.dp1.us.stage.example/api",
			"https://abc.notdp1.us.stage.example/api",
			"https://abc.dp1.us.stage.example.evil.test/api",
			"https://abc.dp1.us.stage.example:8443/api",
			"http://abc.dp1.us.stage.example/api",
		} {
			_, err := resolveCloudDataPlaneURL(context.Background(), target)
			require.Error(t, err, target)
		}
	})
	t.Run("several domains, case and spaces normalised", func(t *testing.T) {
		t.Setenv(cloudDataPlaneDomainsEnv, " Gateway.DP.dev.cloud.wso2.com , dp1.us.stage.example,")
		for _, target := range []string{wso2Gateway, stageGateway} {
			_, err := resolveCloudDataPlaneURL(context.Background(), target)
			require.NoError(t, err, target)
		}
	})
	t.Run("an invalid domain fails closed", func(t *testing.T) {
		for _, value := range []string{"example", "*.stage.example", ".stage.example", "stage..example", "stage example", "https://stage.example", ","} {
			t.Setenv(cloudDataPlaneDomainsEnv, value)
			_, err := resolveCloudDataPlaneURL(context.Background(), stageGateway)
			require.ErrorIs(t, err, errCloudDataPlaneDomains, value)
			require.Contains(t, err.Error(), cloudDataPlaneDomainsEnv, value)
		}
	})
}

func TestFirstApprovedDataPlaneEndpointSkipsInvalidCandidates(t *testing.T) {
	steps := &Steps{dataPlaneURLResolver: func(_ context.Context, target string) (string, error) {
		if target == "https://unapproved.example.com" {
			return "", errors.New("unapproved")
		}
		return target, nil
	}}

	endpoint, ok, err := firstApprovedDataPlaneEndpoint(context.Background(), steps, []any{
		"https://unapproved.example.com", " https://approved.example.com/// ", 42,
	})
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "https://approved.example.com", endpoint)
}

func TestFirstApprovedDataPlaneEndpointReturnsAnInvalidDomainsSetting(t *testing.T) {
	t.Setenv(cloudDataPlaneDomainsEnv, "*.stage.example")
	_, ok, err := firstApprovedDataPlaneEndpoint(context.Background(), &Steps{}, []any{
		"https://abc-gw-p1.dp1.us.stage.example",
	})
	require.False(t, ok)
	require.ErrorIs(t, err, errCloudDataPlaneDomains)
}

func TestExpandCloudValueResolvesContextValues(t *testing.T) {
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	local, ok := tcontext.LocalOf(ctx)
	require.True(t, ok)
	local.Set("gatewayEndpoint", "https://gateway.example.com")

	got, err := expandCloudValue(ctx, "${CTX:gatewayEndpoint}/api/v1/posts/1")
	require.NoError(t, err)
	require.Equal(t, "https://gateway.example.com/api/v1/posts/1", got)
}

func TestSendUntilStatusPollsUntilExpectedStatus(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	methods := make([]string, 0, 2)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		attempt := calls
		methods = append(methods, r.Method)
		mu.Unlock()
		if attempt == 1 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":1}`))
	}))
	defer server.Close()

	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	steps := &Steps{funnel: httpx.NewFunnel(httpx.NewClient(httpx.Options{
		Timeout:            5 * time.Second,
		InsecureSkipVerify: true,
	}), 0, 0), dataPlaneURLResolver: func(_ context.Context, target string) (string, error) {
		return target, nil
	}}

	require.NoError(t, steps.sendUntilStatus(ctx, http.MethodGet, server.URL, http.StatusOK))
	mu.Lock()
	gotCalls := calls
	gotMethods := append([]string(nil), methods...)
	mu.Unlock()
	require.Equal(t, 2, gotCalls)
	require.Equal(t, []string{http.MethodGet, http.MethodGet}, gotMethods)
	response, err := httpx.Published(ctx)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, response.StatusCode)
	require.Equal(t, `{"id":1}`, response.Text())
}

func TestCountedRequestIsNeverRepeatedAfterALostAnswer(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		switch calls.Add(1) {
		case 1:
			w.WriteHeader(http.StatusNotFound)
		case 2:
			// The gateway took the request, and its answer is lost on the way back.
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer server.Close()
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	steps := &Steps{funnel: httpx.NewFunnel(httpx.NewClient(httpx.Options{Timeout: 5 * time.Second, InsecureSkipVerify: true}), 0, 0),
		dataPlaneURLResolver: func(_ context.Context, target string) (string, error) { return target, nil }}

	err := steps.sendCountedRequestUntilStatus(ctx, httpx.Request{Method: http.MethodPost, URL: server.URL}, http.StatusOK)
	require.ErrorContains(t, err, "may have counted it")
	require.Equal(t, int32(2), calls.Load(), "the request whose answer was lost is not sent again")

	calls.Store(0)
	require.NoError(t, steps.sendCountedRequestUntilStatus(ctx, httpx.Request{Method: http.MethodPost, URL: server.URL + "/ok"}, http.StatusNotFound),
		"a status the request reaches is waited for as usual")
	require.ErrorContains(t, steps.sendCountedRequestUntilStatus(ctx, httpx.Request{Method: http.MethodPost, URL: server.URL}, 42), "invalid HTTP status")
}

func TestCountedWaitKeepsTheRequestsTheGatewayCounted(t *testing.T) {
	answers := []int{http.StatusNotFound, http.StatusNotFound, http.StatusServiceUnavailable, http.StatusOK}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(answers[calls.Add(1)-1])
	}))
	defer server.Close()
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	steps := &Steps{funnel: httpx.NewFunnel(httpx.NewClient(httpx.Options{Timeout: 5 * time.Second}), 0, 0),
		dataPlaneURLResolver: func(_ context.Context, target string) (string, error) { return target, nil }}

	require.NoError(t, steps.sendCountedRequestUntilStatus(ctx, httpx.Request{Method: http.MethodPost, URL: server.URL}, http.StatusOK))
	require.Equal(t, "2", optionalValue(ctx, keyCountedRequests), "the router's 404s were not counted; the 503 and the 200 were")

	// What is left of the limit is checked before a request is sent.
	local, ok := tcontext.LocalOf(ctx)
	require.True(t, ok)
	local.Set(keyCountedRequests, "4")
	require.ErrorContains(t, steps.useUpGraphQLRateLimit(ctx, "{ hello }", 3), "spent 4 requests, past the limit of 3")
	local.Set(keyCountedRequests, "3")
	require.NoError(t, steps.useUpGraphQLRateLimit(ctx, "{ hello }", 3), "a wait that used up the limit leaves nothing to send")
	require.Equal(t, int32(4), calls.Load())
}

func TestSendUntilStatusRejectsUnapprovedDestination(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		calls++
	}))
	defer server.Close()

	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	steps := &Steps{funnel: httpx.NewFunnel(httpx.NewClient(httpx.Options{}), 0, 0)}

	err := steps.sendUntilStatus(ctx, http.MethodGet, server.URL, http.StatusOK)
	require.ErrorContains(t, err, "approved HTTPS")
	require.Zero(t, calls)
}

func TestListItems(t *testing.T) {
	items, err := listItems(&httpx.Response{Body: []byte(`{"list":[{"id":"default"}]}`)})
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, "default", items[0]["id"])

	_, err = listItems(&httpx.Response{Body: []byte("invalid")})
	require.Error(t, err)
}

func TestStringField(t *testing.T) {
	resp := &httpx.Response{Body: []byte(`{"id":"resource"}`)}
	got, err := stringField(resp, "id")
	require.NoError(t, err)
	require.Equal(t, "resource", got)

	_, err = stringField(resp, "missing")
	require.ErrorContains(t, err, "missing or empty")
	_, err = stringField(&httpx.Response{Body: []byte("invalid")}, "id")
	require.Error(t, err)
}

func valuesTable(t *testing.T, rows ...[]string) *godog.Table {
	t.Helper()
	type cell struct {
		Value string `json:"value"`
	}
	type row struct {
		Cells []cell `json:"cells"`
	}
	payload := struct {
		Rows []row `json:"rows"`
	}{}
	for _, values := range rows {
		cells := make([]cell, len(values))
		for i, value := range values {
			cells[i] = cell{Value: value}
		}
		payload.Rows = append(payload.Rows, row{Cells: cells})
	}
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	var table godog.Table
	require.NoError(t, json.Unmarshal(raw, &table))
	return &table
}

func TestTableValuesReadsKeyValueRows(t *testing.T) {
	values, err := tableValues(valuesTable(t, []string{"version", "2.0.0"}, []string{" context ", "/x"}))
	require.NoError(t, err)
	require.Equal(t, map[string]string{"version": "2.0.0", "context": "/x"}, values)

	values, err = tableValues(nil)
	require.NoError(t, err)
	require.Empty(t, values)
}

func TestTableValuesRejectsMalformedTables(t *testing.T) {
	for name, table := range map[string]*godog.Table{
		"one cell":      valuesTable(t, []string{"version"}),
		"three cells":   valuesTable(t, []string{"a", "b", "c"}),
		"empty key":     valuesTable(t, []string{" ", "value"}),
		"duplicate key": valuesTable(t, []string{"version", "1"}, []string{"version", "2"}),
	} {
		_, err := tableValues(table)
		require.Error(t, err, name)
	}
}

func TestNewAPIDefinitionDefaults(t *testing.T) {
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))

	t.Setenv(backendEnv, "")
	definition, err := newAPIDefinition(ctx, "syn-api-1", "default", nil)
	require.NoError(t, err)
	require.Equal(t, map[string]any{"main": map[string]string{"url": defaultBackend}}, definition["upstream"])
	t.Setenv(backendEnv, "https://backend.example.com/mock/")
	overridden, err := newAPIDefinition(ctx, "syn-api-1", "default", nil)
	require.NoError(t, err)
	require.Equal(t, map[string]any{"main": map[string]string{"url": "https://backend.example.com/mock"}}, overridden["upstream"])
	t.Setenv(backendEnv, "http://backend.example.com")
	_, err = newAPIDefinition(ctx, "syn-api-1", "default", nil)
	require.ErrorContains(t, err, backendEnv)
	t.Setenv(backendEnv, "")
	require.Equal(t, "syn-api-1", definition["id"])
	require.Equal(t, "Synthetic syn-api-1", definition["displayName"])
	require.Equal(t, "/syn-api-1/v1", definition["context"])
	require.Equal(t, "1.0.0", definition["version"])
	require.Equal(t, "default", definition["projectId"])
	require.Equal(t, map[string]bool{"enabled": false}, definition["security"])
	operations, ok := definition["operations"].([]any)
	require.True(t, ok)
	require.Len(t, operations, 1)
}

func TestApplyAPIOverridesReplacesStringsAndJSON(t *testing.T) {
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	local, ok := tcontext.LocalOf(ctx)
	require.True(t, ok)
	local.Set("apiID", "syn-api-2")

	definition := map[string]any{"context": "/old", "version": "1.0.0"}
	err := applyAPIOverrides(ctx, definition, map[string]string{
		"context":  "/${CTX:apiID}/2.0.0",
		"version":  "2.0.0",
		"policies": `[{"name":"api-key-auth","version":"v1"}]`,
	})
	require.NoError(t, err)
	require.Equal(t, "/syn-api-2/2.0.0", definition["context"])
	require.Equal(t, "2.0.0", definition["version"])
	policies, ok := definition["policies"].([]any)
	require.True(t, ok)
	require.Len(t, policies, 1)
}

func TestApplyAPIOverridesRejectsUnsupportedAndMalformedValues(t *testing.T) {
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))

	err := applyAPIOverrides(ctx, map[string]any{}, map[string]string{"projectId": "other"})
	require.ErrorContains(t, err, `unsupported REST API value "projectId"`)

	err = applyAPIOverrides(ctx, map[string]any{}, map[string]string{"operations": "not json"})
	require.ErrorContains(t, err, "not valid JSON")

	err = applyAPIOverrides(ctx, map[string]any{}, map[string]string{"context": "${CTX:missing}"})
	require.Error(t, err)
}

func TestApplyAPIOverridesSetsAWholeUpstreamAndPadding(t *testing.T) {
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	local, ok := tcontext.LocalOf(ctx)
	require.True(t, ok)
	local.Set("ref", `{{ secret \"h\" }}`)

	definition := map[string]any{"upstream": map[string]any{"main": map[string]string{"url": "https://old.example.com"}}}
	require.NoError(t, applyAPIOverrides(ctx, definition, map[string]string{
		"upstream":     `{"main":{"url":"https://echo.example.com","auth":{"type":"api-key","header":"x-probe","value":"${CTX:ref}"}}}`,
		"paddingBytes": " 5 ",
	}))
	upstream, ok := definition["upstream"].(map[string]any)
	require.True(t, ok)
	main, ok := upstream["main"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "https://echo.example.com", main["url"])
	require.Equal(t, map[string]any{"type": "api-key", "header": "x-probe", "value": `{{ secret "h" }}`}, main["auth"])
	require.Equal(t, "xxxxx", definition["padding"])

	for _, invalid := range []string{"0", "-1", "many", ""} {
		err := applyAPIOverrides(ctx, map[string]any{}, map[string]string{"paddingBytes": invalid})
		require.ErrorContains(t, err, "positive byte count", invalid)
	}
	err := applyAPIOverrides(ctx, map[string]any{}, map[string]string{"upstream": "not json"})
	require.ErrorContains(t, err, "not valid JSON")
	err = applyAPIOverrides(ctx, map[string]any{}, map[string]string{
		"upstream": `{"main":{"url":"https://a.example.com"}}`, "upstreamUrl": "https://b.example.com",
	})
	require.ErrorContains(t, err, "not both")
}

func TestAPIRefForSelectsPrimaryOrNewVersion(t *testing.T) {
	require.Equal(t, primaryAPI, apiRefFor("synthetic REST API"))
	require.Equal(t, versionAPI, apiRefFor(newVersionAPILabel))
	require.NotEqual(t, primaryAPI.id, versionAPI.id)
	require.NotEqual(t, primaryAPI.deployment, versionAPI.deployment)
}

func TestSendUntilStatusWithSendsHeaders(t *testing.T) {
	var gotKey string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("X-API-Key")
		if gotKey == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	steps := &Steps{funnel: httpx.NewFunnel(httpx.NewClient(httpx.Options{
		Timeout:            5 * time.Second,
		InsecureSkipVerify: true,
	}), 0, 0), dataPlaneURLResolver: func(_ context.Context, target string) (string, error) {
		return target, nil
	}}

	require.NoError(t, steps.sendUntilStatusWith(ctx, http.MethodGet, server.URL, http.StatusOK,
		map[string]string{"X-API-Key": "secret"}))
	require.Equal(t, "secret", gotKey)
}

func TestSendWithCredentialRequiresAStoredCredentialAndAHeader(t *testing.T) {
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	steps := &Steps{}

	for credential, key := range credentialKeys {
		err := steps.sendWithCredentialUntilStatus(ctx, http.MethodGet, "https://x.gateway.wso2.com", "X-API-Key", credential, http.StatusOK)
		require.ErrorContains(t, err, key, credential)
	}
	err := steps.sendWithCredentialUntilStatus(ctx, http.MethodGet, "https://x.gateway.wso2.com", "X-API-Key", "password", http.StatusOK)
	require.ErrorContains(t, err, `unsupported credential "password"`)

	local, ok := tcontext.LocalOf(ctx)
	require.True(t, ok)
	local.Set(keyAPIKey, "secret")
	err = steps.sendWithCredentialUntilStatus(ctx, http.MethodGet, "https://x.gateway.wso2.com", " ", "API key", http.StatusOK)
	require.ErrorContains(t, err, "header name is required")
}

func TestAssertCloudResponseStatus(t *testing.T) {
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	funnel := httpx.NewFunnel(httpx.NewClient(httpx.Options{}), 0, 0)
	steps := &Steps{funnel: funnel}

	require.Error(t, steps.assertCloudResponseStatus(ctx, http.StatusConflict))

	require.NoError(t, funnel.Publish(ctx, &httpx.Response{StatusCode: http.StatusConflict}))
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusConflict))
	require.ErrorContains(t, steps.assertCloudResponseStatus(ctx, http.StatusBadRequest), "expected response status 400")
}

func TestAssertAPIResponseMatchesRequestedPost(t *testing.T) {
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	funnel := httpx.NewFunnel(httpx.NewClient(httpx.Options{}), 0, 0)
	steps := &Steps{funnel: funnel}

	require.NoError(t, funnel.Publish(ctx, &httpx.Response{StatusCode: http.StatusOK, Body: []byte(`{"method":"GET","path":"/posts/2"}`)}))
	require.NoError(t, steps.assertAPIResponse(ctx, 2))
	require.ErrorContains(t, steps.assertAPIResponse(ctx, 1), "contain post 1")
}

// cloudAPIStub serves handler as the organization's platform API endpoint.
func cloudAPIStub(t *testing.T, handler http.HandlerFunc) *frameworkruntime.Topology {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The cloud API's project route is served next to the platform API's; the handler sees
		// both as plain collection paths.
		r.URL.Path = strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, platformAPIRoute), coreAPIRoute)
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	inst, err := components.NewExternalInstance(corecatalog.CloudConsole(), 0, 1,
		map[string]string{
			corecatalog.EndpointAPIPPlatformAPI:     server.URL + platformAPIRoute,
			corecatalog.EndpointGatewayControlPlane: "https://cloud-console.example.test/api-management/connect",
		})
	require.NoError(t, err)
	set := components.NewSet()
	require.NoError(t, set.Add(inst))
	return &frameworkruntime.Topology{Instances: set}
}

func TestFindActiveGatewayRecordsItsEnvironment(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	topo := cloudAPIStub(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/managed-gateways", r.URL.Path)
		_ = json.NewEncoder(w).Encode(map[string]any{"list": []map[string]any{
			{"id": "inactive", "isActive": false},
			{"id": "gw-1", "isActive": true, "environment": " development ", "endpoints": []string{"https://gw.example.com/"}},
		}})
	})
	steps := &Steps{topo: topo, client: httpx.NewClient(httpx.Options{Timeout: 5 * time.Second}),
		dataPlaneURLResolver: func(_ context.Context, target string) (string, error) { return target, nil }}
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))

	require.NoError(t, steps.findActiveGateway(ctx))
	for key, want := range map[string]string{
		keyGatewayID: "gw-1", keyGatewayEnv: "development", keyGatewayEndpoint: "https://gw.example.com",
	} {
		got, err := requiredValue(ctx, key)
		require.NoError(t, err, key)
		require.Equal(t, want, got, key)
	}
}

func TestFindActiveGatewayRecordsItsPublicHostAndDropsAnEarlierOne(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	host := " gw.example.com "
	topo := cloudAPIStub(t, func(w http.ResponseWriter, _ *http.Request) {
		item := map[string]any{"id": "gw-1", "isActive": true, "endpoints": []string{"https://gw.example.com"}}
		if host != "" {
			item["host"] = host
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"list": []map[string]any{item}})
	})
	steps := &Steps{topo: topo, client: httpx.NewClient(httpx.Options{Timeout: 5 * time.Second}),
		dataPlaneURLResolver: func(_ context.Context, target string) (string, error) { return target, nil }}
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))

	require.NoError(t, steps.findActiveGateway(ctx))
	got, err := requiredValue(ctx, keyGatewayHost)
	require.NoError(t, err)
	require.Equal(t, "gw.example.com", got)

	host = ""
	require.NoError(t, steps.findActiveGateway(ctx))
	require.Empty(t, optionalValue(ctx, keyGatewayHost), "a gateway that lists no host must not inherit the previous gateway's")
}

func TestFindActiveGatewayDropsTheEnvironmentOfAnEarlierChoice(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	topo := cloudAPIStub(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"list": []map[string]any{
			{"id": "gw-2", "isActive": true, "endpoints": []string{"https://gw2.example.com"}},
		}})
	})
	steps := &Steps{topo: topo, client: httpx.NewClient(httpx.Options{Timeout: 5 * time.Second}),
		dataPlaneURLResolver: func(_ context.Context, target string) (string, error) { return target, nil }}
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	local, _ := tcontext.LocalOf(ctx)
	local.Set(keyGatewayID, "gw-1")
	local.Set(keyGatewayEnv, "development")

	require.NoError(t, steps.findActiveGateway(ctx))
	id, err := requiredValue(ctx, keyGatewayID)
	require.NoError(t, err)
	require.Equal(t, "gw-2", id)
	require.Empty(t, optionalValue(ctx, keyGatewayEnv), "the previous gateway's environment must not be paired with the new gateway")
}

func TestRefusedCreateIsAClientErrorOnly(t *testing.T) {
	for status, want := range map[int]bool{
		http.StatusBadRequest: true, http.StatusConflict: true, http.StatusUnprocessableEntity: true,
		http.StatusOK: false, http.StatusAccepted: false, http.StatusInternalServerError: false, http.StatusBadGateway: false,
	} {
		require.Equal(t, want, refusedCreate(&httpx.Response{StatusCode: status}), status)
	}
}

func TestUndeployAPIUsesTheProjectAndEnvironmentRoute(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var method, path, environment, gateway string
	status := http.StatusNoContent
	topo := cloudAPIStub(t, func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		environment, gateway = r.URL.Query().Get("environment"), r.URL.Query().Get("gatewayId")
		w.WriteHeader(status)
	})
	steps := &Steps{topo: topo, client: httpx.NewClient(httpx.Options{Timeout: 5 * time.Second})}
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	local, _ := tcontext.LocalOf(ctx)
	local.Set(keyAPIID, "syn-api-1")
	local.Set(keyDeploymentID, "dep 1")
	local.Set(keyGatewayID, "gw-1")
	local.Set(keyProjectID, "default")

	err := steps.undeployAPI(ctx, "synthetic REST API")
	require.ErrorContains(t, err, "environment", "the environment is required by the route")
	local.Set(keyGatewayEnv, "development")

	require.NoError(t, steps.undeployAPI(ctx, "synthetic REST API"))
	require.Equal(t, http.MethodPost, method)
	require.Equal(t, "/projects/default/apis/syn-api-1/deployments/dep 1/undeploy", path)
	require.Equal(t, "development", environment)
	require.Equal(t, "gw-1", gateway)

	for _, rejected := range []int{http.StatusOK, http.StatusNotFound} {
		status = rejected
		require.Error(t, steps.undeployAPI(ctx, "synthetic REST API"), "only 204 is the documented success")
	}
}

// jwtFor builds an unsigned compact JWT carrying the given header and claims.
func jwtFor(t *testing.T, header, claims map[string]any) string {
	t.Helper()
	encodedHeader, err := encodeJWTSegment(header)
	require.NoError(t, err)
	encodedClaims, err := encodeJWTSegment(claims)
	require.NoError(t, err)
	return encodedHeader + "." + encodedClaims + ".c2ln"
}

// cloudSteps returns steps wired to a stub cloud API, and a scenario context that holds a
// cleanup registry so created resources are recorded.
func cloudSteps(t *testing.T, handler http.HandlerFunc) (*Steps, context.Context, *tcontext.Local, *cleanup.Registry) {
	t.Helper()
	topo := cloudAPIStub(t, handler)
	funnel := httpx.NewFunnel(httpx.NewClient(httpx.Options{Timeout: 5 * time.Second}), 0, 0)
	steps := &Steps{topo: topo, funnel: funnel, client: funnel.Client()}
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	registry := cleanup.NewRegistry(slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, cleanup.Install(ctx, registry))
	local, ok := tcontext.LocalOf(ctx)
	require.True(t, ok)
	return steps, ctx, local, registry
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func TestDecodeJWT(t *testing.T) {
	token := jwtFor(t, map[string]any{"alg": "RS256", "kid": "k1"}, map[string]any{"ouId": "org-1", "exp": 4102444800})
	header, claims, err := decodeJWT(token)
	require.NoError(t, err)
	require.Equal(t, "k1", header["kid"])
	require.Equal(t, "org-1", claims["ouId"])

	for _, malformed := range []string{"", "a.b", "a.b.c.d", "!!!.e30.c2ln", "e30.bm90LWpzb24.c2ln"} {
		_, _, err := decodeJWT(malformed)
		require.Error(t, err, malformed)
		if malformed != "" {
			require.NotContains(t, err.Error(), malformed, "an error must not repeat the token")
		}
	}
}

func TestOrganisationClaimPrefersOuIDThenOrganization(t *testing.T) {
	name, value, ok := organisationClaim(map[string]any{"organization": "o", "ouId": "id"})
	require.True(t, ok)
	require.Equal(t, "ouId", name)
	require.Equal(t, "id", value)

	name, value, ok = organisationClaim(map[string]any{"organization": "o"})
	require.True(t, ok)
	require.Equal(t, "organization", name)
	require.Equal(t, "o", value)

	for _, claims := range []map[string]any{{}, {"ouId": ""}, {"ouId": 7}, {"organization": " "}} {
		_, _, ok = organisationClaim(claims)
		require.False(t, ok, "%v", claims)
	}
}

func TestTokenExpiry(t *testing.T) {
	expiry, ok := tokenExpiry(map[string]any{"exp": float64(4102444800)})
	require.True(t, ok)
	require.Equal(t, int64(4102444800), expiry.Unix())

	_, ok = tokenExpiry(map[string]any{"exp": "soon"})
	require.False(t, ok)
	_, ok = tokenExpiry(map[string]any{})
	require.False(t, ok)
}

func TestForgeTokenKinds(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	realHeader := map[string]any{"alg": "RS256", "kid": "real-key"}
	realClaims := map[string]any{"ouId": "real-org", "ouHandle": "real", "exp": float64(now.Add(time.Hour).Unix())}

	resigned, err := forgeToken(forgeBadSignature, realHeader, realClaims, now)
	require.NoError(t, err)
	header, claims, err := decodeJWT(resigned)
	require.NoError(t, err)
	require.Equal(t, "RS256", header["alg"])
	require.Equal(t, "real-key", header["kid"])
	require.Equal(t, "real-org", claims["ouId"])
	require.Equal(t, float64(now.Add(time.Hour).Unix()), claims["exp"], "the claims are the real ones, so only the signature is wrong")
	require.Equal(t, "real-org", realClaims["ouId"], "the real claims are copied, not modified")
	signed, err := base64.RawURLEncoding.DecodeString(strings.Split(resigned, ".")[2])
	require.NoError(t, err)
	require.Len(t, signed, 256)

	unsigned, err := forgeToken(forgeUnsigned, nil, nil, now)
	require.NoError(t, err)
	require.True(t, strings.HasSuffix(unsigned, "."), "an unsigned token has an empty signature")
	header, claims, err = decodeJWT(unsigned)
	require.NoError(t, err)
	require.Equal(t, "none", header["alg"])
	require.NotEqual(t, "real-org", claims["ouId"])
	require.Equal(t, "https://issuer.invalid", claims["iss"])

	rsaToken, err := forgeToken(forgeUnknownKey, nil, nil, now)
	require.NoError(t, err)
	header, _, err = decodeJWT(rsaToken)
	require.NoError(t, err)
	require.Equal(t, "RS256", header["alg"])
	require.True(t, strings.HasPrefix(header["kid"].(string), "unknown-"))
	signature, err := base64.RawURLEncoding.DecodeString(strings.Split(rsaToken, ".")[2])
	require.NoError(t, err)
	require.Len(t, signature, 256)

	hmacToken, err := forgeToken(forgeUnknownSecret, nil, nil, now)
	require.NoError(t, err)
	header, _, err = decodeJWT(hmacToken)
	require.NoError(t, err)
	require.Equal(t, "HS256", header["alg"])
	signature, err = base64.RawURLEncoding.DecodeString(strings.Split(hmacToken, ".")[2])
	require.NoError(t, err)
	require.Len(t, signature, sha256.Size)

	again, err := forgeToken(forgeUnsigned, nil, nil, now)
	require.NoError(t, err)
	require.NotEqual(t, unsigned, again, "each forgery names a fresh organisation")

	_, err = forgeToken("with a typo", nil, nil, now)
	require.ErrorContains(t, err, "unsupported token forgery")
}

func TestAssertTokenIsLiveJWT(t *testing.T) {
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	steps := &Steps{}
	live := jwtFor(t, map[string]any{"alg": "RS256"}, map[string]any{"exp": float64(time.Now().Add(time.Hour).Unix())})
	t.Setenv(cloudConsoleAccessTokenEnv, live)
	require.NoError(t, steps.assertTokenIsLiveJWT(ctx))

	for name, token := range map[string]string{
		"expired":     jwtFor(t, map[string]any{"alg": "RS256"}, map[string]any{"exp": float64(time.Now().Add(-time.Minute).Unix())}),
		"no expiry":   jwtFor(t, map[string]any{"alg": "RS256"}, map[string]any{"ouId": "o"}),
		"not a token": "opaque",
	} {
		ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
		t.Setenv(cloudConsoleAccessTokenEnv, token)
		err := steps.assertTokenIsLiveJWT(ctx)
		require.Error(t, err, name)
		require.NotContains(t, err.Error(), token)
	}
}

func TestAssertTokenCarriesOrganisation(t *testing.T) {
	steps := &Steps{}
	for name, tc := range map[string]struct {
		claims  map[string]any
		wantErr bool
	}{
		"ouId":         {claims: map[string]any{"ouId": "org-1", "ouHandle": "acme"}},
		"organization": {claims: map[string]any{"organization": "org-1"}},
		"none":         {claims: map[string]any{"sub": "user"}, wantErr: true},
	} {
		ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
		t.Setenv(cloudConsoleAccessTokenEnv, jwtFor(t, map[string]any{"alg": "RS256"}, tc.claims))
		err := steps.assertTokenCarriesOrganisation(ctx)
		if tc.wantErr {
			require.Error(t, err, name)
		} else {
			require.NoError(t, err, name)
		}
	}
}

func TestSendWithoutAuthorizationOmitsTheHeaderAndPublishesTheResponse(t *testing.T) {
	var authorization []string
	var method, path string
	steps, ctx, _, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		authorization, method, path = r.Header.Values("Authorization"), r.Method, r.URL.Path
		w.WriteHeader(http.StatusUnauthorized)
	})
	require.NoError(t, steps.sendWithoutAuthorization(ctx, "post", "/projects"))
	require.Empty(t, authorization)
	require.Equal(t, http.MethodPost, method)
	require.Equal(t, "/projects", path)
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusUnauthorized))
}

func TestSendCloudRequestRejectsUnsupportedInput(t *testing.T) {
	steps, ctx, _, _ := cloudSteps(t, func(http.ResponseWriter, *http.Request) {
		t.Error("no request should be sent")
	})
	require.ErrorContains(t, steps.sendWithoutAuthorization(ctx, "TRACE", "/projects"), "unsupported HTTP method")
	require.ErrorContains(t, steps.sendWithoutAuthorization(ctx, "GET", "projects"), "must start with /")
}

func TestSendWithAuthorizationHeaderSendsTheValueVerbatim(t *testing.T) {
	var got string
	steps, ctx, _, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusUnauthorized)
	})
	require.NoError(t, steps.sendWithAuthorizationHeader(ctx, "GET", "/projects", "Basic dXNlcjpwYXNz"))
	require.Equal(t, "Basic dXNlcjpwYXNz", got)
}

func TestSendWithForgedTokenSendsABearerThatIsNotTheConsoleToken(t *testing.T) {
	real := jwtFor(t, map[string]any{"alg": "RS256", "kid": "k"}, map[string]any{"ouId": "real-org", "exp": float64(time.Now().Add(time.Hour).Unix())})
	t.Setenv(cloudConsoleAccessTokenEnv, real)
	var sent string
	steps, ctx, _, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		sent = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusUnauthorized)
	})
	for _, kind := range []string{forgeBadSignature, forgeUnsigned, forgeUnknownKey, forgeUnknownSecret} {
		require.NoError(t, steps.sendWithForgedToken(ctx, "GET", "/projects", kind), kind)
		require.True(t, strings.HasPrefix(sent, "Bearer "), kind)
		require.NotEqual(t, "Bearer "+real, sent, kind)
		_, _, err := decodeJWT(strings.TrimPrefix(sent, "Bearer "))
		require.NoError(t, err, kind)
	}
}

func TestSendWithForgedTokenNeedsTheConsoleTokenOnlyForTheBadSignatureKind(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "")
	steps, ctx, _, _ := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	require.NoError(t, steps.sendWithForgedToken(ctx, "GET", "/projects", forgeUnknownKey))
	require.ErrorContains(t, steps.sendWithForgedToken(ctx, "GET", "/projects", forgeBadSignature), cloudConsoleAccessTokenEnv)
}

func TestSendWithExpiredTokenSkipsWithoutOne(t *testing.T) {
	t.Setenv(cloudConsoleExpiredTokenEnv, "")
	called := false
	steps, ctx, _, _ := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusUnauthorized)
	})
	require.ErrorIs(t, steps.sendWithExpiredToken(ctx, "GET", "/projects"), godog.ErrSkip)
	require.False(t, called, "no request is sent without an expired token")
}

func TestSendWithExpiredTokenSendsTheTokenOnlyWhenItHasExpired(t *testing.T) {
	var sent string
	steps, ctx, _, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		sent = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusUnauthorized)
	})
	header := map[string]any{"alg": "RS256", "kid": "k"}

	expired := jwtFor(t, header, map[string]any{"exp": float64(time.Now().Add(-time.Hour).Unix())})
	t.Setenv(cloudConsoleExpiredTokenEnv, expired)
	require.NoError(t, steps.sendWithExpiredToken(ctx, "GET", "/projects"))
	require.Equal(t, "Bearer "+expired, sent)

	sent = ""
	live := jwtFor(t, header, map[string]any{"exp": float64(time.Now().Add(time.Hour).Unix())})
	t.Setenv(cloudConsoleExpiredTokenEnv, live)
	err := steps.sendWithExpiredToken(ctx, "GET", "/projects")
	require.ErrorContains(t, err, "has not expired")
	require.NotContains(t, err.Error(), live)
	require.Empty(t, sent, "a token that is still valid is never sent")

	t.Setenv(cloudConsoleExpiredTokenEnv, jwtFor(t, header, map[string]any{"ouId": "org"}))
	require.ErrorContains(t, steps.sendWithExpiredToken(ctx, "GET", "/projects"), "no exp claim")

	t.Setenv(cloudConsoleExpiredTokenEnv, "not-a-jwt")
	err = steps.sendWithExpiredToken(ctx, "GET", "/projects")
	require.ErrorContains(t, err, "not a readable JWT")
	require.NotContains(t, err.Error(), "not-a-jwt,")
	require.Empty(t, sent)
}

func TestForeignOrganisationHeaderIsIgnoredOrReported(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	honoured := false
	var seen []string
	steps, ctx, _, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("X-Org-Id"))
		if honoured && r.Header.Get("X-Org-Id") != "" {
			writeJSON(w, http.StatusForbidden, map[string]string{"code": "forbidden"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"id": "default"})
	})
	require.NoError(t, steps.assertForeignOrganisationHeaderIgnored(ctx, "GET", "/projects/default", "X-Org-Id"))
	require.Len(t, seen, 2)
	require.Empty(t, seen[0])
	require.True(t, strings.HasPrefix(seen[1], "forged-"))
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusOK))

	honoured = true
	require.ErrorContains(t, steps.assertForeignOrganisationHeaderIgnored(ctx, "GET", "/projects/default", "X-Org-Id"), "changed the status")
}

func TestForeignOrganisationHeaderDetectsAChangedBody(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	steps, ctx, _, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		id := "default"
		if r.Header.Get("X-Org-Id") != "" {
			id = "someone-else"
		}
		writeJSON(w, http.StatusOK, map[string]string{"id": id})
	})
	require.ErrorContains(t, steps.assertForeignOrganisationHeaderIgnored(ctx, "GET", "/projects/default", "X-Org-Id"), "changed the response body")
}

func TestSameJSONIgnoresFormattingAndFallsBackToBytes(t *testing.T) {
	require.True(t, sameJSON([]byte(`{"a":1,"b":[1,2]}`), []byte("{ \"b\": [1, 2], \"a\": 1 }")))
	require.False(t, sameJSON([]byte(`{"a":1}`), []byte(`{"a":2}`)))
	require.True(t, sameJSON([]byte("plain"), []byte("plain")))
	require.False(t, sameJSON([]byte("plain"), []byte("other")))
}

func publishedResponse(t *testing.T, steps *Steps, ctx context.Context, status int, body string) {
	t.Helper()
	require.NoError(t, steps.funnel.Publish(ctx, &httpx.Response{StatusCode: status, Body: []byte(body), Method: "GET", URL: "https://cloud.example.com/x"}))
}

func TestAssertNoInternalDetail(t *testing.T) {
	steps, ctx, _, _ := cloudSteps(t, nil)
	publishedResponse(t, steps, ctx, 401, "Unauthorized")
	require.NoError(t, steps.assertNoInternalDetail(ctx))
	publishedResponse(t, steps, ctx, 401, `{"code":"unauthorized","message":"Invalid or expired credentials."}`)
	require.NoError(t, steps.assertNoInternalDetail(ctx))

	for _, leak := range []string{
		"panic: runtime error", "goroutine 17 [running]", "main.go:42", "upstream connect error", "Stack Trace follows",
	} {
		publishedResponse(t, steps, ctx, 401, leak)
		require.ErrorContains(t, steps.assertNoInternalDetail(ctx), "internal detail", leak)
	}
}

func TestResponseAssertions(t *testing.T) {
	steps, ctx, local, _ := cloudSteps(t, nil)
	_, err := httpx.Published(ctx)
	require.Error(t, err, "nothing has been published yet")
	require.Error(t, steps.assertCloudResponseClientError(ctx))

	publishedResponse(t, steps, ctx, 500, `{"code":"internal_error"}`)
	require.Error(t, steps.assertCloudResponseClientError(ctx))
	publishedResponse(t, steps, ctx, 404, `{"code":"not_found","message":"gone"}`)
	require.NoError(t, steps.assertCloudResponseClientError(ctx))

	require.NoError(t, steps.assertCloudResponseContains(ctx, "contain", "gone"))
	require.Error(t, steps.assertCloudResponseContains(ctx, "contain", "present"))
	local.Set("gateway", "gw-1")
	publishedResponse(t, steps, ctx, 400, `{"message":"Gateway \"gw-1\" is not in environment"}`)
	require.NoError(t, steps.assertCloudResponseContains(ctx, "contain", `${CTX:gateway}`))

	publishedResponse(t, steps, ctx, 409, `{"code":"gateway_set_incomplete","message":"m"}`)
	require.NoError(t, steps.assertCloudErrorCode(ctx, "gateway_set_incomplete"))
	require.Error(t, steps.assertCloudErrorCode(ctx, "build_limit_reached"))
	publishedResponse(t, steps, ctx, 500, "not json")
	require.Error(t, steps.assertCloudErrorCode(ctx, "internal_error"))
}

func TestBuildDeploymentRequest(t *testing.T) {
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	local, _ := tcontext.LocalOf(ctx)
	local.Set("env", "development")
	local.Set("gw", "dev-default")

	body, err := buildDeploymentRequest(ctx, map[string]string{
		"environment": "${CTX:env}", "gatewayId": "${CTX:gw}", "buildId": "2026-01-01-1",
		"parameters": `{"productionEndpoint":"https://echo.example.com"}`,
	})
	require.NoError(t, err)
	require.Equal(t, map[string]any{
		"environment": "development", "buildId": "2026-01-01-1",
		"gateways": []map[string]any{{"gatewayId": "dev-default", "parameters": map[string]string{"productionEndpoint": "https://echo.example.com"}}},
	}, body)

	body, err = buildDeploymentRequest(ctx, map[string]string{"environment": "e", "gatewayIds": " a, b ,,c"})
	require.NoError(t, err)
	require.Equal(t, []map[string]any{{"gatewayId": "a"}, {"gatewayId": "b"}, {"gatewayId": "c"}}, body["gateways"])

	body, err = buildDeploymentRequest(ctx, map[string]string{"environment": "e"})
	require.NoError(t, err)
	require.NotContains(t, body, "gateways", "an unnamed gateway set deploys to the environment default")
	require.NotContains(t, body, "buildId")

	for name, values := range map[string]map[string]string{
		"unknown key":        {"environment": "e", "gateway": "g"},
		"both gateway keys":  {"gatewayId": "a", "gatewayIds": "b,c"},
		"parameters for two": {"gatewayIds": "a,b", "parameters": `{"vhostMain":"x.example.com"}`},
		"parameters alone":   {"parameters": `{"vhostMain":"x.example.com"}`},
		"bad parameters":     {"gatewayId": "a", "parameters": `["x"]`},
	} {
		_, err := buildDeploymentRequest(ctx, values)
		require.Error(t, err, name)
	}
}

func TestPrepareBuildRecordsBuildsInOrderWithMetadata(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var bodies []string
	var paths []string
	next := 0
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies, paths = append(bodies, string(raw)), append(paths, r.URL.Path)
		next++
		writeJSON(w, http.StatusCreated, map[string]string{"buildId": "2026-01-31-" + string(rune('0'+next))})
	})
	local.Set(keyProjectID, "default")
	local.Set(keyAPIID, "syn-api-1")

	require.NoError(t, steps.prepareBuild(ctx, valuesTable(t, []string{"commit", "abc"})))
	require.NoError(t, steps.prepareBuild(ctx, nil))
	require.Equal(t, []string{"/projects/default/apis/syn-api-1/builds", "/projects/default/apis/syn-api-1/builds"}, paths)
	require.JSONEq(t, `{"metadata":{"commit":"abc"}}`, bodies[0])
	require.Empty(t, strings.TrimSpace(bodies[1]), "a build without metadata sends no body")

	ids, err := requiredValue(ctx, keyBuildIDs)
	require.NoError(t, err)
	require.Equal(t, "2026-01-31-1,2026-01-31-2", ids)
	latest, err := requiredValue(ctx, keyBuildID)
	require.NoError(t, err)
	require.Equal(t, "2026-01-31-2", latest)
	require.Empty(t, optionalValue(ctx, keyBuildMetadata), "metadata describes the latest build only")
	require.NoError(t, steps.assertBuildIDShape(ctx))
}

func TestPrepareBuildRejectsAnythingButCreated(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"code": "internal_error"})
	})
	local.Set(keyProjectID, "default")
	local.Set(keyAPIID, "syn-api-1")
	require.Error(t, steps.prepareBuild(ctx, nil))
	require.Empty(t, optionalValue(ctx, keyBuildIDs))
}

func TestAssertBuildIDShape(t *testing.T) {
	steps, ctx, local, _ := cloudSteps(t, nil)
	local.Set(keyAPIID, "syn-api-1")
	local.Set(keyBuildsOwner, "syn-api-1")
	require.Error(t, steps.assertBuildIDShape(ctx), "no build prepared")
	for id, ok := range map[string]bool{"2026-01-31-1": true, "2026-01-31-12": true, "2026-01-31-0": false, "build-1": false, "2026-1-31-1": false,
		"2026-99-99-1": false, "2026-02-30-1": false} {
		local.Set(keyBuildIDs, "2025-12-31-1,"+id)
		require.Equal(t, ok, steps.assertBuildIDShape(ctx) == nil, id)
	}
}

func TestBuildListingAssertions(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	listing := `{"list":[{"buildId":"2026-01-31-2"},{"buildId":"2026-01-31-1","metadata":{"commit":"abc"}}]}`
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(listing))
	})
	local.Set(keyProjectID, "default")
	local.Set(keyAPIID, "syn-api-1")
	local.Set(keyBuildsOwner, "syn-api-1")

	local.Set(keyBuildIDs, "2026-01-31-1,2026-01-31-2")
	require.NoError(t, steps.assertBuildsNewestFirst(ctx))
	local.Set(keyBuildIDs, "2026-01-31-2,2026-01-31-1")
	require.ErrorContains(t, steps.assertBuildsNewestFirst(ctx), "not listed before")
	local.Set(keyBuildIDs, "2026-01-31-1")
	require.ErrorContains(t, steps.assertBuildsNewestFirst(ctx), "at least two")

	local.Set(keyBuildIDs, "2026-01-31-1")
	local.Set(keyBuildMetadata, `{"commit":"abc"}`)
	local.Set(keyBuildMetadataOf, "2026-01-31-1")
	require.NoError(t, steps.assertBuildListed(ctx))
	local.Set(keyBuildMetadata, `{"commit":"def"}`)
	require.ErrorContains(t, steps.assertBuildListed(ctx), "metadata")
	local.Set(keyBuildMetadata, "")
	require.NoError(t, steps.assertBuildListed(ctx))

}

func deploymentCreated() map[string]any {
	return map[string]any{"list": []map[string]any{
		{"gatewayId": "dev-default", "deploymentId": "dep-1", "buildId": "2026-01-31-1", "status": "DEPLOYING", "endpointUrl": "https://echo.example.com/anything"},
		{"gatewayId": "dev-extra", "deploymentId": "dep-2", "buildId": "2026-01-31-1", "status": "DEPLOYING"},
	}}
}

func TestRequestDeploymentRecordsWhatWasDeployed(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var path, body string
	status := http.StatusCreated
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		path, body = r.URL.Path, string(raw)
		if status != http.StatusCreated {
			writeJSON(w, status, map[string]string{"code": "invalid_request"})
			return
		}
		writeJSON(w, status, deploymentCreated())
	})
	local.Set(keyProjectID, "default")
	local.Set(keyAPIID, "syn-api-1")
	local.Set(keyGatewayID, "dev-default")
	local.Set(keyBuildsOwner, "syn-api-1")
	local.Set(keyBuildIDs, "2026-01-31-1")

	table := valuesTable(t, []string{"environment", "development"}, []string{"gatewayIds", "dev-default,dev-extra"})
	require.NoError(t, steps.requestDeployment(ctx, table))
	require.Equal(t, "/projects/default/apis/syn-api-1/deployments", path)
	require.JSONEq(t, `{"environment":"development","gateways":[{"gatewayId":"dev-default"},{"gatewayId":"dev-extra"}]}`, body)
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusCreated))
	require.NoError(t, steps.assertDeploymentListsActiveGateway(ctx))
	require.NoError(t, steps.assertDeployedBuildIsPrepared(ctx))

	deployment, err := requiredValue(ctx, keyDeploymentID)
	require.NoError(t, err)
	require.Equal(t, "dep-1", deployment)

	local.Set(keyBuildIDs, "2026-01-31-9")
	require.ErrorContains(t, steps.assertDeployedBuildIsPrepared(ctx), "prepared build")

	status = http.StatusBadRequest
	local.Set(keyDeploymentID, "unchanged")
	require.NoError(t, steps.requestDeployment(ctx, table), "a refusal is for the scenario to assert on")
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusBadRequest))
	kept, _ := requiredValue(ctx, keyDeploymentID)
	require.Equal(t, "unchanged", kept, "a refused request records nothing")
	_, err = recordedTargets(ctx)
	require.ErrorContains(t, err, "no deployment has been requested", "the targets of an earlier request do not answer for a refused one")
}

func TestDeploymentAssertionsRequireTheActiveGateway(t *testing.T) {
	steps, ctx, local, _ := cloudSteps(t, nil)
	local.Set(keyGatewayID, "dev-default")
	publishedResponse(t, steps, ctx, 201, `{"list":[{"gatewayId":"other","deploymentId":"d"}]}`)
	require.ErrorContains(t, steps.assertDeploymentListsActiveGateway(ctx), "does not list gateway")
	publishedResponse(t, steps, ctx, 201, `{"list":[{"gatewayId":"dev-default"}]}`)
	require.ErrorContains(t, steps.assertDeploymentListsActiveGateway(ctx), "no deployment id")
	require.Error(t, steps.assertDeployedBuildIsPrepared(ctx))
}

func TestDeploymentHostAssertions(t *testing.T) {
	steps, ctx, local, _ := cloudSteps(t, nil)
	local.Set(keyGatewayID, "dev-default")
	local.Set(keyAPIID, "syn-api-1")

	publishedResponse(t, steps, ctx, 201, `{"list":[{"gatewayId":"dev-default","deploymentId":"d","vhostMain":"gw.example.com"}]}`)
	require.ErrorContains(t, steps.assertDeploymentOnGatewayHost(ctx), "lists no public host")
	local.Set(keyGatewayHost, "gw.example.com")
	require.NoError(t, steps.assertDeploymentOnGatewayHost(ctx))
	local.Set(keyGatewayHost, "other.example.com")
	require.ErrorContains(t, steps.assertDeploymentOnGatewayHost(ctx), `main host "gw.example.com", want "other.example.com"`)

	local.Set(keyGatewayHost, "gw.example.com")
	publishedResponse(t, steps, ctx, 201, `{"list":[{"gatewayId":"dev-default","deploymentId":"d","vhostMain":"gw.example.com","vhostSandbox":"sb.example.com"}]}`)
	require.ErrorContains(t, steps.assertDeploymentOnGatewayHost(ctx), "want none")

	publishedResponse(t, steps, ctx, 201, `{"list":[{"gatewayId":"dev-default","deploymentId":"d","vhostMain":"syn-api-1.example.com","vhostSandbox":"syn-api-1-sandbox.example.com"}]}`)
	require.NoError(t, steps.assertDeploymentHosts(ctx, "${CTX:cloudAPIID}.example.com", "${CTX:cloudAPIID}-sandbox.example.com"))
	require.ErrorContains(t, steps.assertDeploymentHosts(ctx, "${CTX:cloudAPIID}.example.com", "other-sandbox.example.com"), "sandbox host")
	publishedResponse(t, steps, ctx, 201, `{"list":[{"gatewayId":"dev-default","deploymentId":"d","vhostMain":"syn-api-1.example.com"}]}`)
	require.ErrorContains(t, steps.assertDeploymentHosts(ctx, "${CTX:cloudAPIID}.example.com", "syn-api-1-sandbox.example.com"), "sandbox host")
	publishedResponse(t, steps, ctx, 201, `{"list":[{"gatewayId":"other","deploymentId":"d","vhostMain":"gw.example.com"}]}`)
	require.ErrorContains(t, steps.assertDeploymentHosts(ctx, "gw.example.com", ""), "does not list gateway")
}

func TestEchoBackendSteps(t *testing.T) {
	steps, ctx, local, _ := cloudSteps(t, nil)
	t.Setenv(echoBackendEnv, "")
	require.NoError(t, steps.useEchoBackend(ctx))
	backend, _ := requiredValue(ctx, keyEchoBackendURL)
	require.Equal(t, defaultEchoBackend, backend)

	t.Setenv(echoBackendEnv, "https://echo.example.com/base/")
	require.NoError(t, steps.useEchoBackend(ctx))
	backend, _ = requiredValue(ctx, keyEchoBackendURL)
	require.Equal(t, "https://echo.example.com/base", backend)

	for _, invalid := range []string{"http://echo.example.com", "echo.example.com", "https://"} {
		t.Setenv(echoBackendEnv, invalid)
		require.Error(t, steps.useEchoBackend(ctx), invalid)
	}

	publishedResponse(t, steps, ctx, 200, `{"method":"GET","path":"/base/posts/1"}`)
	require.NoError(t, steps.assertEchoBackendReceived(ctx, "/posts/1"))
	publishedResponse(t, steps, ctx, 200, `{"method":"GET","path":"/posts/1"}`)
	require.NoError(t, steps.assertEchoBackendReceived(ctx, "/posts/1"), "the backend's base path may be stripped before it receives the request")
	require.ErrorContains(t, steps.assertEchoBackendReceived(ctx, "/posts/2"), "received path")
	publishedResponse(t, steps, ctx, 200, `{"userId":1,"id":1}`)
	require.ErrorContains(t, steps.assertEchoBackendReceived(ctx, "/posts/1"), "not an echo")

	local.Set(keyGatewayID, "dev-default")
	publishedResponse(t, steps, ctx, 201, `{"list":[{"gatewayId":"dev-default","deploymentId":"d","endpointUrl":"https://echo.example.com/base"}]}`)
	require.NoError(t, steps.assertDeploymentReportsEchoEndpoint(ctx))
	publishedResponse(t, steps, ctx, 201, `{"list":[{"gatewayId":"dev-default","deploymentId":"d","endpointUrl":"https://jsonplaceholder.example.com"}]}`)
	require.ErrorContains(t, steps.assertDeploymentReportsEchoEndpoint(ctx), "production endpoint")
}

func TestStageAssertions(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	stages := `{"list":[{"environment":"development","gateways":[{"gatewayId":"dev-default","status":"NOT_DEPLOYED"}]},{"environment":"production","gateways":[]}]}`
	paths := `[{"sourceEnvironment":"development","targetEnvironments":["production"]}]`
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/projects/default/apis/syn-api-1/deployments":
			_, _ = w.Write([]byte(stages))
		case "/projects/default/deployment-pipeline":
			_, _ = w.Write([]byte(`{"pipeline":"default"}`))
		case "/pipelines":
			_, _ = w.Write([]byte(`{"list":[{"name":"other","promotionPaths":[]},{"name":"default","promotionPaths":` + paths + `}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	local.Set(keyProjectID, "default")
	local.Set(keyAPIID, "syn-api-1")
	local.Set(keyGatewayID, "dev-default")
	local.Set(keyGatewayEnv, "development")

	require.NoError(t, steps.assertStagesMatchPipeline(ctx))
	require.NoError(t, steps.assertActiveGatewayStageStatus(ctx, "NOT_DEPLOYED"))
	require.ErrorContains(t, steps.assertActiveGatewayStageStatus(ctx, "DEPLOYED"), "want")

	local.Set(keyGatewayEnv, "staging")
	require.ErrorContains(t, steps.assertActiveGatewayStageStatus(ctx, "NOT_DEPLOYED"), "no deployment stage")
	local.Set(keyGatewayEnv, "production")
	require.ErrorContains(t, steps.assertActiveGatewayStageStatus(ctx, "NOT_DEPLOYED"), "does not list gateway")

	stages = `{"list":[{"environment":"development","gateways":[]}]}`
	require.ErrorContains(t, steps.assertStagesMatchPipeline(ctx), "pipeline has")
	stages = `{"list":[{"environment":"development","gateways":[]},{"environment":"development","gateways":[]}]}`
	require.ErrorContains(t, steps.assertStagesMatchPipeline(ctx), "more than one")
	stages = `{"list":[{"environment":"development"},{"environment":"production","gateways":[]}]}`
	require.ErrorContains(t, steps.assertStagesMatchPipeline(ctx), "does not list its gateways")
}

// projectDeployStub answers a project-scoped deployment request the way the platform does: one
// deployment per gateway the body names, listed in a "list" envelope.
func projectDeployStub(t *testing.T, path string, requests *[]map[string]any, status *int) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, path, r.URL.Path)
		var request map[string]any
		_ = json.NewDecoder(r.Body).Decode(&request)
		*requests = append(*requests, request)
		var list []map[string]string
		for _, gateway := range request["gateways"].([]any) {
			list = append(list, map[string]string{"gatewayId": gateway.(map[string]any)["gatewayId"].(string), "deploymentId": "d"})
		}
		writeJSON(w, *status, map[string]any{"list": list})
	}
}

func TestDeployAPIDeploysThroughTheProjectAndKeepsTheDeploymentID(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var requests []map[string]any
	status := http.StatusCreated
	steps, ctx, local, _ := cloudSteps(t, projectDeployStub(t, "/projects/default/apis/syn-api-1/deployments", &requests, &status))
	local.Set(keyAPIID, "syn-api-1")
	local.Set(keyGatewayID, "dev-default")

	require.ErrorContains(t, steps.deployAPI(ctx, "synthetic REST API"), "does not report its environment")
	local.Set(keyGatewayEnv, "development")
	require.Error(t, steps.deployAPI(ctx, "synthetic REST API"), "the project is needed to deploy")
	local.Set(keyProjectID, "default")

	require.NoError(t, steps.deployAPI(ctx, "synthetic REST API"))
	require.Equal(t, "d", optionalValue(ctx, keyDeploymentID))
	require.Len(t, requests, 1)
	require.Equal(t, "development", requests[0]["environment"])
	require.Equal(t, []any{map[string]any{"gatewayId": "dev-default"}}, requests[0]["gateways"])

	require.NoError(t, steps.redeployAPI(ctx), "a redeployment is another deployment of the current definition")
	require.Len(t, requests, 2)

	status = http.StatusNotFound
	require.ErrorContains(t, steps.redeployAPI(ctx), "deploying APIP API syn-api-1")
}

func TestDeployToGatewayRejectsAResponseThatListsNoDeploymentOnTheGateway(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	body := `{"list":[{"gatewayId":"other","deploymentId":"d"},{"gatewayId":"gw","deploymentId":""}]}`
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(body))
	})
	local.Set(keyProjectID, "default")

	_, err := steps.deployToGateway(ctx, "api", "development", "gw")
	require.ErrorContains(t, err, `no deployment on gateway "gw"`)

	body = `not json`
	_, err = steps.deployToGateway(ctx, "api", "development", "gw")
	require.ErrorContains(t, err, "decoding the deployment response")
}

func TestAssertDeploymentStatusReason(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	reason := "GATEWAY_PROCESSING_ERROR"
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"list": []map[string]string{
			{"deploymentId": "dep-1", "status": "FAILED", "statusReason": reason},
		}})
	})
	local.Set(keyAPIID, "syn-api-1")
	local.Set(keyGatewayID, "dev-default")
	require.Error(t, steps.assertDeploymentStatusReason(ctx), "no deployment recorded")
	local.Set(keyDeploymentID, "dep-1")
	require.NoError(t, steps.assertDeploymentStatusReason(ctx))
	reason = "failed to parse: line 3"
	require.ErrorContains(t, steps.assertDeploymentStatusReason(ctx), "error code")
	local.Set(keyDeploymentID, "unknown")
	require.ErrorContains(t, steps.assertDeploymentStatusReason(ctx), "not listed")
}

func TestRecordRenderedBuild(t *testing.T) {
	steps, ctx, local, _ := cloudSteps(t, nil)
	require.Error(t, steps.recordRenderedBuild(ctx), "no API to record builds for")
	local.Set(keyAPIID, "syn-api-1")
	require.ErrorContains(t, steps.recordRenderedBuild(ctx), "did not report a build")

	local.Set(keyDeployedBuildID, "2026-01-31-1")
	require.NoError(t, steps.recordRenderedBuild(ctx))
	local.Set(keyDeployedBuildID, "2026-01-31-2")
	require.NoError(t, steps.recordRenderedBuild(ctx))

	ids, err := requiredValue(ctx, keyBuildIDs)
	require.NoError(t, err)
	require.Equal(t, "2026-01-31-1,2026-01-31-2", ids)
	latest, err := requiredValue(ctx, keyBuildID)
	require.NoError(t, err)
	require.Equal(t, "2026-01-31-2", latest)

	require.ErrorContains(t, steps.recordRenderedBuild(ctx), "reused build", "a second deployment must render a new build")

	local.Set(keyDeployedBuildID, "not-a-build")
	require.ErrorContains(t, steps.recordRenderedBuild(ctx), "not a day and index")
	after, _ := requiredValue(ctx, keyBuildIDs)
	require.Equal(t, ids, after, "a refused build is not recorded")
}

func TestBuildStateBelongsToOneAPI(t *testing.T) {
	steps, ctx, local, _ := cloudSteps(t, nil)
	local.Set(keyAPIID, "syn-api-1")
	local.Set(keyDeployedBuildID, "2026-01-31-1")
	require.NoError(t, steps.recordRenderedBuild(ctx))
	local.Set(keyDeployedBuildID, "2026-01-31-2")
	require.NoError(t, steps.recordRenderedBuild(ctx))

	// The next scenario creates another API, whose first build has the same id.
	local.Set(keyAPIID, "syn-api-2")
	local.Set(keyDeployedBuildID, "2026-01-31-1")
	require.NoError(t, steps.recordRenderedBuild(ctx), "build ids are only unique within one API")
	ids, err := requiredValue(ctx, keyBuildIDs)
	require.NoError(t, err)
	require.Equal(t, "2026-01-31-1", ids)
	latest, _ := requiredValue(ctx, keyBuildID)
	require.Equal(t, "2026-01-31-1", latest)
	require.Empty(t, optionalValue(ctx, keyBuildMetadata))
}

func TestParseConfigCellReadsJSONLiteralsAndOtherwiseText(t *testing.T) {
	require.Equal(t, float64(5000), parseConfigCell("5000"))
	require.Equal(t, true, parseConfigCell(" true "))
	require.Equal(t, nil, parseConfigCell("null"))
	require.Equal(t, "5", parseConfigCell(`"5"`), "a quoted value is text")
	require.Equal(t, "a\u2028b", parseConfigCell(`"a\u2028b"`))
	require.Equal(t, map[string]any{"a": float64(1)}, parseConfigCell(`{"a": 1}`))
	require.Equal(t, "debug", parseConfigCell("debug"))
	require.Equal(t, "1 minute", parseConfigCell("1 minute"))
	require.Equal(t, "[x]\nlevel = 1", parseConfigCell("[x]\nlevel = 1"))
}

func TestHandleDefectsBreakOneRuleEach(t *testing.T) {
	const valid = "syn-project-abcde-3"
	require.Equal(t, "SYN-PROJECT-ABCDE-3", handleDefects["uppercase"](valid))
	require.Equal(t, "syn_project_abcde_3", handleDefects["containing an underscore"](valid))
	require.Equal(t, "-"+valid, handleDefects["starting with a hyphen"](valid))
	require.Equal(t, valid+"-", handleDefects["ending with a hyphen"](valid))
	require.Equal(t, "syn--project-abcde-3", handleDefects["containing consecutive hyphens"](valid))
	long := handleDefects["longer than 40 characters"](valid)
	require.Equal(t, handleLengthBeyondStorage, len(long))
	require.True(t, strings.HasPrefix(long, valid))
	require.Equal(t, long, handleDefects["longer than 40 characters"](long), "a handle that is long enough is left alone")
}

func TestReadDefaultAndAbsentProjects(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var seen []string
	steps, ctx, local, registry := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		writeJSON(w, http.StatusNotFound, map[string]string{"code": "PROJECT_NOT_FOUND"})
	})
	require.ErrorContains(t, steps.readDefaultProject(ctx), "project is not known")
	local.Set(keyScenarioProject, projectOne)
	require.NoError(t, steps.readDefaultProject(ctx))
	require.NoError(t, steps.readAbsentProject(ctx))
	absent, err := requiredValue(ctx, keyAbsentProjectID)
	require.NoError(t, err)
	require.Equal(t, []string{"GET /projects/" + projectOne, "GET /projects/" + absent}, seen)
	require.Empty(t, registry.Pending(), "a project that is never created is never registered")
	published, err := httpx.Published(ctx)
	require.NoError(t, err)
	require.Equal(t, http.StatusNotFound, published.StatusCode)
}

func TestCreateDuplicateProjectRepeatsTheHandleWithAnotherDisplayName(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var body map[string]string
	steps, ctx, local, registry := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/projects", r.URL.Path)
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		writeJSON(w, http.StatusConflict, map[string]string{"code": "PROJECT_EXISTS"})
	})
	require.ErrorContains(t, steps.createDuplicateProject(ctx), "no synthetic project")
	local.Set(keyProjectID, "syn-project-1")
	require.NoError(t, steps.createDuplicateProject(ctx))
	require.Equal(t, "syn-project-1", body["id"])
	require.NotEqual(t, "Synthetic syn-project-1", body["displayName"])
	require.Empty(t, registry.Pending(), "the handle is already registered by the create that came first")
}

func TestRequestProjectWithDefectiveHandleRegistersTheHandleBeforeTheRequest(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var registeredAtRequest []cleanup.Resource
	var sent map[string]string
	var steps *Steps
	var ctx context.Context
	var registry *cleanup.Registry
	respond := func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			require.NoError(t, json.NewDecoder(r.Body).Decode(&sent))
			registeredAtRequest = registry.Pending()
			writeJSON(w, http.StatusBadRequest, map[string]string{"code": "invalid_request"})
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"code": "PROJECT_NOT_FOUND"})
	}
	steps, ctx, _, registry = cloudSteps(t, respond)

	require.ErrorContains(t, steps.requestProjectWithDefectiveHandle(ctx, "with a typo"), "unknown handle defect")
	require.NoError(t, steps.requestProjectWithDefectiveHandle(ctx, "uppercase"))
	require.Equal(t, strings.ToUpper(sent["id"]), sent["id"])
	require.Equal(t, []cleanup.Resource{{Kind: cleanup.KindProject, ID: sent["id"], Actor: resourceActor, Description: "project " + sent["id"]}},
		registeredAtRequest, "the handle is registered before the request that may create it")
	published, err := httpx.Published(ctx)
	require.NoError(t, err)
	require.Equal(t, http.StatusBadRequest, published.StatusCode)

	require.NoError(t, steps.assertRejectedProjectAbsent(ctx))
}

func TestRequestProjectWithDefectiveHandleRegistersTheIDAnAcceptedProjectGot(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	steps, ctx, _, registry := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusCreated, map[string]any{"id": "renamed-by-the-platform"})
	})
	require.NoError(t, steps.requestProjectWithDefectiveHandle(ctx, "ending with a hyphen"))
	ids := []string{}
	for _, resource := range registry.Pending() {
		ids = append(ids, resource.ID)
	}
	require.Contains(t, ids, "renamed-by-the-platform")
	require.Len(t, ids, 2)
}

func TestAssertRejectedProjectAbsent(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	status := http.StatusNotFound
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, status, map[string]string{"code": "x"})
	})
	require.ErrorContains(t, steps.assertRejectedProjectAbsent(ctx), "requested no project")
	local.Set(keyRejectedProjectID, "Bad-Handle")
	require.NoError(t, steps.assertRejectedProjectAbsent(ctx))
	status = http.StatusOK
	require.ErrorContains(t, steps.assertRejectedProjectAbsent(ctx), "should not exist")
}

func TestAwaitProjectActive(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	status := "active"
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"id": "syn-project-1", "status": status})
	})
	require.Error(t, steps.awaitProjectActive(ctx))
	local.Set(keyProjectID, "syn-project-1")
	require.NoError(t, steps.awaitProjectActive(ctx))
	status = "failed"
	started := time.Now()
	require.ErrorContains(t, steps.awaitProjectActive(ctx), "failed")
	require.Less(t, time.Since(started), 10*time.Second, "a failed project is not waited for")
}

func TestProjectPipelineReadSteps(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	bound := "release"
	pipelines := `{"list":[{"id":"default","name":"default"},{"id":"release","name":"Release","promotionPaths":[]}]}`
	var seen []string
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/projects/payments/deployment-pipeline":
			writeJSON(w, http.StatusOK, map[string]any{"pipeline": bound})
		case "/pipelines":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(pipelines))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	})
	require.ErrorContains(t, steps.readProjectPipeline(ctx), "no project")
	local.Set(keyProjectID, "payments")

	require.NoError(t, steps.readProjectPipeline(ctx))
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusOK))
	require.NoError(t, steps.assertBoundPipelineListed(ctx), "a pipeline is matched by its id")
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusOK), "the listing read does not replace the binding")

	bound = "Release"
	require.NoError(t, steps.readProjectPipeline(ctx))
	require.NoError(t, steps.assertBoundPipelineListed(ctx), "a pipeline is matched by its name")

	bound = "retired"
	require.NoError(t, steps.readProjectPipeline(ctx))
	require.ErrorContains(t, steps.assertBoundPipelineListed(ctx), `"retired" is not listed`)
	for _, request := range seen {
		require.True(t, strings.HasPrefix(request, "GET "), "the steps only read: %s", request)
	}
}

func TestCreateProjectsUntilRefusedStopsAtTheFirstRefusal(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	created := 0
	steps, ctx, _, registry := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		if created == 3 {
			writeJSON(w, http.StatusPaymentRequired, map[string]string{"code": "quota_exceeded"})
			return
		}
		created++
		writeJSON(w, http.StatusCreated, map[string]any{"id": body["id"]})
	})
	require.NoError(t, steps.createProjectsUntilRefused(ctx))
	require.Len(t, registry.Pending(), 4, "every project asked for is registered, the refused one included")
	published, err := httpx.Published(ctx)
	require.NoError(t, err)
	require.Equal(t, http.StatusPaymentRequired, published.StatusCode)
	require.NotEmpty(t, optionalValue(ctx, keyRejectedProjectID))
}

func TestCreateProjectsUntilRefusedGivesUpWhereThereIsNoQuota(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	steps, ctx, _, registry := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		writeJSON(w, http.StatusCreated, map[string]any{"id": body["id"]})
	})
	require.ErrorContains(t, steps.createProjectsUntilRefused(ctx), "refused none")
	require.Len(t, registry.Pending(), maxQuotaProbeProjects)
}

// leftoverStub serves per-collection lists and records the deletions it was asked for.
type leftoverStub struct {
	mu      sync.Mutex
	lists   map[string][]map[string]any
	failing map[string]int
	deleted []string
	// listedProjects records, per collection, the project of each per-project listing.
	listedProjects map[string][]string
	// published holds the publication routes that answer 200; every other one answers 404.
	published map[string]bool
}

func (s *leftoverStub) handler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer console-token" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/publication") {
		if s.published[r.URL.Path] {
			writeJSON(w, http.StatusOK, map[string]any{"status": "PUBLISHED"})
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"code": "PUBLICATION_NOT_FOUND"})
		return
	}
	if r.Method == http.MethodGet {
		key := r.URL.Path
		if slices.Contains(projectScopedCollections, r.URL.Path) {
			project := r.URL.Query().Get("projectId")
			if project == "" {
				writeJSON(w, http.StatusBadRequest, map[string]any{"code": "VALIDATION_FAILED", "message": "projectId query parameter is required"})
				return
			}
			s.listedProjects[r.URL.Path] = append(s.listedProjects[r.URL.Path], project)
			key += "?projectId=" + project
		}
		if status, bad := s.failing[key]; bad {
			w.WriteHeader(status)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"list": s.lists[key]})
		return
	}
	if status, bad := s.failing[r.URL.Path]; bad {
		w.WriteHeader(status)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/")
	if slices.Contains(s.deleted, id) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	s.deleted = append(s.deleted, id)
	w.WriteHeader(http.StatusNoContent)
}

func newLeftoverStub() *leftoverStub {
	return &leftoverStub{failing: map[string]int{}, listedProjects: map[string][]string{}, published: map[string]bool{
		"/api-portals/dap-abcde234/apis/rest-api/syn-api-abcde234-1/publication": true,
		"/api-portals/ops-portal/apis/rest-api/syn-api-abcde234-2/publication":   true,
		"/api-portals/ops-portal/apis/rest-api/ops-api/publication":              true,
	}, lists: map[string][]map[string]any{
		"/secrets":          {{"id": "syn-secret-abcde234-1"}, {"id": "ops-secret"}},
		"/service-accounts": {{"id": "syn-sa-abcde234-1"}, {"id": "ops-deployer"}},
		"/managed-api-portals": {
			{"id": "dap-abcde234", "name": "dap-abcde234", "status": "active"},
			{"id": "syn-portal-abcde234-3", "name": "Synthetic syn-portal-abcde234-3", "status": "pending"},
			{"id": "ops-portal", "name": "Operations portal", "status": "active"},
		},
		"/self-hosted-gateways": {
			{"id": "development-syn-shgw-abcde234-1", "displayName": "syn-shgw-abcde234-1", "environment": "development"},
			{"id": "development-ops-shgw", "displayName": "ops-shgw", "environment": "development"},
		},
		"/managed-gateways": {
			{"id": "development-syn-gw-abcde234-1", "environment": "development"},
			{"id": "development-default", "environment": "development"},
			{"id": "development-syn-gw-zzzzz222-1", "environment": "development"},
			{"id": "development-syn-gw-ab", "displayName": "syn-gw-abcde234-12", "environment": "development"},
		},
		"/projects":                                   {{"id": projectOne}, {"id": "syn-project-abcde234-2"}, {"id": projectTwo}},
		"/rest-apis?projectId=" + projectOne:          {{"id": "syn-api-abcde234-1"}, {"id": "ops-api"}},
		"/rest-apis?projectId=syn-project-abcde234-2": {{"id": "syn-api-abcde234-2"}},
		"/rest-apis?projectId=" + projectTwo:          {{"id": "syn-api-abcde234-9"}, {"id": "ops-project-api"}},
		"/graphql-apis?projectId=" + projectOne:       {{"id": "syn-gql-abcde234-1"}, {"id": "ops-gql"}},
		"/graphql-apis?projectId=" + projectTwo:       {{"id": "syn-gql-zzzzz222-1"}},
		"/subscription-plans":                         {{"id": "syn-plan-abcde234-1"}, {"id": "syn-plan-zzzzz222-1"}, {"id": "ops-plan"}},
	}}
}

// sweepLeftovers runs the cloud sweeps for the suffix the stub's leftovers carry.
func sweepLeftovers(ctx context.Context, base string, timeout time.Duration) ([]string, error) {
	finals := finalizer.NewTracker(slog.Default())
	finals.Track("abcde234")
	client := httpx.NewClient(httpx.Options{Timeout: timeout})
	return finals.Sweep(ctx, cloudSweeps(client, base, "console-token", finals.Owns))
}

func TestCloudSweepsDeleteOnlyTheRunsLeftoversInDependencyOrder(t *testing.T) {
	stub := newLeftoverStub()
	topo := cloudAPIStub(t, stub.handler)
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)

	removed, err := sweepLeftovers(context.Background(), base, 5*time.Second)
	require.NoError(t, err)
	require.Equal(t, []string{
		"api-portals/dap-abcde234/apis/rest-api/syn-api-abcde234-1/unpublish",
		"api-portals/ops-portal/apis/rest-api/syn-api-abcde234-2/unpublish",
		"managed-api-portals/syn-portal-abcde234-3",
		"rest-apis/syn-api-abcde234-1",
		"rest-apis/syn-api-abcde234-9",
		"rest-apis/syn-api-abcde234-2",
		"graphql-apis/syn-gql-abcde234-1",
		"subscription-plans/syn-plan-abcde234-1",
		"secrets/syn-secret-abcde234-1",
		"service-accounts/syn-sa-abcde234-1",
		"self-hosted-gateways/development-syn-shgw-abcde234-1",
		"managed-gateways/development-syn-gw-abcde234-1",
		"managed-gateways/development-syn-gw-ab",
		"projects/syn-project-abcde234-2",
	}, stub.deleted[:14])
	require.Len(t, removed, 14)
	for _, collection := range projectScopedCollections {
		listed := slices.Clone(stub.listedProjects[collection])
		slices.Sort(listed)
		require.Equal(t, []string{projectOne, projectTwo, "syn-project-abcde234-2"}, slices.Compact(listed),
			collection+" is listed for the suite's projects and the run's projects only")
	}
	for _, id := range stub.deleted {
		require.NotEqual(t, "managed-gateways/development-default", id, "the default gateway is never deleted")
		require.NotEqual(t, "managed-gateways/development-syn-gw-zzzzz222-1", id, "another run's gateway stays")
		require.NotEqual(t, "self-hosted-gateways/development-ops-shgw", id)
		require.NotEqual(t, "secrets/ops-secret", id)
		require.NotEqual(t, "service-accounts/ops-deployer", id, "an account the organisation owns stays")
		require.NotContains(t, id, "ops-api", "an API the organisation owns stays")
		require.NotContains(t, id, "ops-project-api")
		require.NotContains(t, id, "ops-gql")
		require.NotContains(t, id, "zzzzz222", "another run's APIs and plans stay")
		require.NotEqual(t, "subscription-plans/ops-plan", id, "a plan the organisation owns stays")
		require.NotContains(t, id, "managed-api-portals/ops-portal")
		require.NotContains(t, id, "managed-api-portals/dap-")
		require.False(t, strings.HasPrefix(id, "projects/apip-test-"), "the suite's projects are never deleted: "+id)
	}
}

func TestCloudSweepsStillSweepTheSuiteProjectsWhenTheProjectsCannotBeListed(t *testing.T) {
	stub := newLeftoverStub()
	stub.failing["/projects"] = http.StatusForbidden
	topo := cloudAPIStub(t, stub.handler)
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)

	removed, err := sweepLeftovers(context.Background(), base, 5*time.Second)
	require.ErrorContains(t, err, "listing the projects that hold /rest-apis")
	require.Contains(t, removed, "/rest-apis/syn-api-abcde234-1", "the suite's projects are still swept")
	require.NotContains(t, removed, "/rest-apis/syn-api-abcde234-2")
}

func TestCloudSweepsKeepSweepingTheOtherProjectsWhenOneProjectCannotBeListed(t *testing.T) {
	stub := newLeftoverStub()
	stub.failing["/rest-apis?projectId="+projectOne] = http.StatusForbidden
	topo := cloudAPIStub(t, stub.handler)
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)

	removed, err := sweepLeftovers(context.Background(), base, 5*time.Second)
	require.ErrorContains(t, err, "project "+projectOne)
	require.Contains(t, removed, "/rest-apis/syn-api-abcde234-2")
	require.NotContains(t, removed, "/rest-apis/syn-api-abcde234-1")
}

func TestListCollectionKeepsThePagesItReadWhenALaterPageFails(t *testing.T) {
	topo := cloudAPIStub(t, func(w http.ResponseWriter, r *http.Request) {
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		if offset >= 2 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"list": []map[string]any{{"id": "a"}, {"id": "b"}},
			"pagination": map[string]any{"total": 6, "offset": offset, "limit": 2}})
	})
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)

	items, err := listCollection(context.Background(), httpx.NewClient(httpx.Options{Timeout: 5 * time.Second}), base, "console-token", "/projects")
	require.Error(t, err)
	require.Len(t, items, 2, "the items of the pages already read are returned with the error")
}

func TestListCollectionKeepsTheItemsWhenThePageCapIsReached(t *testing.T) {
	topo := cloudAPIStub(t, func(w http.ResponseWriter, r *http.Request) {
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		writeJSON(w, http.StatusOK, map[string]any{"list": []map[string]any{{"id": "item-" + strconv.Itoa(offset)}},
			"pagination": map[string]any{"total": 100000, "offset": offset, "limit": 1}})
	})
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)

	items, err := listCollection(context.Background(), httpx.NewClient(httpx.Options{Timeout: 5 * time.Second}), base, "console-token", "/projects")
	require.ErrorContains(t, err, "the rest were not read")
	require.Len(t, items, maxListPages)
}

func TestListCollectionReadsEveryAdvertisedPage(t *testing.T) {
	ids := []string{"p1", "p2", "p3", "p4", "p5"}
	var queries []string
	topo := cloudAPIStub(t, func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		end := min(offset+2, len(ids))
		list := make([]map[string]any, 0, 2)
		for _, id := range ids[offset:end] {
			list = append(list, map[string]any{"id": id})
		}
		writeJSON(w, http.StatusOK, map[string]any{"count": len(list), "list": list,
			"pagination": map[string]any{"total": len(ids), "offset": offset, "limit": 2}})
	})
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)

	items, err := listCollection(context.Background(), httpx.NewClient(httpx.Options{Timeout: 5 * time.Second}), base, "console-token", "/projects")
	require.NoError(t, err)
	require.Len(t, items, 5)
	require.Equal(t, "p5", items[4]["id"])
	require.Equal(t, []string{"", "limit=2&offset=2", "limit=2&offset=4"}, queries, "paging parameters are sent only once the platform advertises more pages")
}

func TestListCollectionReadsOnePageWhenThePlatformDoesNotPage(t *testing.T) {
	requests := 0
	topo := cloudAPIStub(t, func(w http.ResponseWriter, _ *http.Request) {
		requests++
		writeJSON(w, http.StatusOK, map[string]any{"list": []map[string]any{{"id": "a"}, {"id": "b"}}})
	})
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)

	items, err := listCollection(context.Background(), httpx.NewClient(httpx.Options{Timeout: 5 * time.Second}), base, "console-token", "/pipelines")
	require.NoError(t, err)
	require.Len(t, items, 2)
	require.Equal(t, 1, requests)
}

func TestListCollectionRefusesAPlatformThatIgnoresTheOffset(t *testing.T) {
	topo := cloudAPIStub(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"list": []map[string]any{{"id": "a"}, {"id": "b"}},
			"pagination": map[string]any{"total": 10, "offset": 0, "limit": 2}})
	})
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)

	items, err := listCollection(context.Background(), httpx.NewClient(httpx.Options{Timeout: 5 * time.Second}), base, "console-token", "/projects")
	require.ErrorContains(t, err, "did not honour offset")
	require.Len(t, items, 2, "the page from the wrong offset is dropped, so nothing is listed twice")
}

func TestListCollectionRetriesATransientFailure(t *testing.T) {
	for name, fail := range map[string]func(w http.ResponseWriter){
		"a 5xx answer": func(w http.ResponseWriter) { w.WriteHeader(http.StatusServiceUnavailable) },
		"a 429 answer": func(w http.ResponseWriter) { w.WriteHeader(http.StatusTooManyRequests) },
		"a dropped connection": func(w http.ResponseWriter) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			requests := 0
			topo := cloudAPIStub(t, func(w http.ResponseWriter, _ *http.Request) {
				requests++
				if requests == 1 {
					fail(w)
					return
				}
				writeJSON(w, http.StatusOK, map[string]any{"list": []map[string]any{{"id": "a"}}})
			})
			base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
			require.NoError(t, err)

			items, err := listCollection(context.Background(), httpx.NewClient(httpx.Options{Timeout: 5 * time.Second}), base, "console-token", "/pipelines")
			require.NoError(t, err)
			require.Len(t, items, 1)
			require.Equal(t, 2, requests)
		})
	}
}

func TestListCollectionDoesNotRetryAClientError(t *testing.T) {
	requests := 0
	topo := cloudAPIStub(t, func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.WriteHeader(http.StatusForbidden)
	})
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)

	_, err = listCollection(context.Background(), httpx.NewClient(httpx.Options{Timeout: 5 * time.Second}), base, "console-token", "/pipelines")
	require.Error(t, err)
	require.Equal(t, 1, requests)
}

func TestCloudSweepsCarryOnPastAListingThatFails(t *testing.T) {
	stub := newLeftoverStub()
	stub.failing["/secrets"] = http.StatusForbidden
	topo := cloudAPIStub(t, stub.handler)
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)

	removed, err := sweepLeftovers(context.Background(), base, 5*time.Second)
	require.ErrorContains(t, err, "listing /secrets")
	require.Contains(t, removed, "/managed-gateways/development-syn-gw-abcde234-1")
	require.Contains(t, removed, "/projects/syn-project-abcde234-2")
}

func TestCloudSweepsSkipACollectionThePlatformDoesNotServe(t *testing.T) {
	stub := newLeftoverStub()
	stub.failing["/self-hosted-gateways"] = http.StatusNotFound
	topo := cloudAPIStub(t, stub.handler)
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)

	removed, err := sweepLeftovers(context.Background(), base, 5*time.Second)
	require.NoError(t, err, "a route the platform does not serve holds no leftovers")
	require.Contains(t, removed, "/projects/syn-project-abcde234-2")
	require.NotContains(t, removed, "/self-hosted-gateways/development-syn-shgw-abcde234-1")
}

func TestCloudSweepsReportALeftoverThatCannotBeDeleted(t *testing.T) {
	stub := newLeftoverStub()
	stub.failing["/managed-gateways/development-syn-gw-abcde234-1"] = http.StatusConflict
	topo := cloudAPIStub(t, stub.handler)
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	removed, err := sweepLeftovers(ctx, base, 2*time.Second)
	require.ErrorContains(t, err, "/managed-gateways/development-syn-gw-abcde234-1")
	require.Contains(t, removed, "/secrets/syn-secret-abcde234-1")
	require.NotContains(t, removed, "/managed-gateways/development-syn-gw-abcde234-1")
}

func TestFinalizerSweepsTheRunnersItObserved(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	stub := newLeftoverStub()
	topo := cloudAPIStub(t, stub.handler)
	finalizer := NewFinalizer()

	removed, err := finalizer.Finalize(context.Background())
	require.NoError(t, err)
	require.Empty(t, removed, "a run that observed no runner has nothing to look for")

	generator, err := unique.NewGenerator()
	require.NoError(t, err)
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	require.NoError(t, unique.Install(ctx, generator))
	require.NoError(t, finalizer.observe(ctx, topo))
	stub.lists["/managed-gateways"] = []map[string]any{
		{"id": "development-syn-gw-" + generator.Suffix() + "-1"}, {"id": "development-syn-gw-zzzzz222-1"},
	}

	removed, err = finalizer.Finalize(context.Background())
	require.NoError(t, err)
	require.Contains(t, removed, "/managed-gateways/development-syn-gw-"+generator.Suffix()+"-1")
	require.NotContains(t, removed, "/managed-gateways/development-syn-gw-zzzzz222-1", "another run's gateway stays")
}

func TestFinalizerNeedsTheConsoleTokenToLookForLeftovers(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "")
	topo := cloudAPIStub(t, newLeftoverStub().handler)
	generator, err := unique.NewGenerator()
	require.NoError(t, err)
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	require.NoError(t, unique.Install(ctx, generator))
	finalizer := NewFinalizer()
	require.NoError(t, finalizer.observe(ctx, topo))

	_, err = finalizer.Finalize(context.Background())
	require.ErrorContains(t, err, cloudConsoleAccessTokenEnv)
}

func redeploymentStub(t *testing.T, probe func(call int) (answer bool, status int), deployedAfter int) (*Steps, context.Context, string) {
	t.Helper()
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var mu sync.Mutex
	calls := 0
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Connection", "close")
		if strings.Contains(r.URL.Path, "/data/probe") {
			mu.Lock()
			calls++
			call := calls
			mu.Unlock()
			answer, status := probe(call)
			if !answer {
				conn, _, err := w.(http.Hijacker).Hijack()
				require.NoError(t, err)
				require.NoError(t, conn.Close())
				return
			}
			w.WriteHeader(status)
			return
		}
		mu.Lock()
		state := "DEPLOYING"
		if calls >= deployedAfter {
			state = "DEPLOYED"
		}
		mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"list": []map[string]string{{"deploymentId": "dep-1", "status": state}}})
	})
	steps.dataPlaneURLResolver = func(_ context.Context, target string) (string, error) { return target, nil }
	local.Set(keyAPIID, "syn-api-1")
	local.Set(keyDeploymentID, "dep-1")
	local.Set(keyGatewayID, "gw-1")
	target, err := steps.apiURL("/data/probe")
	require.NoError(t, err)
	return steps, ctx, target
}

func TestKeepServingUntilDeployedToleratesOneDroppedConnection(t *testing.T) {
	steps, ctx, target := redeploymentStub(t, func(call int) (bool, int) { return call != 1, http.StatusOK }, 1)
	require.NoError(t, steps.keepServingUntilDeployed(ctx, "GET", target, http.StatusOK))
}

func TestKeepServingUntilDeployedFailsOnTwoDroppedConnectionsInARow(t *testing.T) {
	steps, ctx, target := redeploymentStub(t, func(int) (bool, int) { return false, 0 }, 1<<30)
	err := steps.keepServingUntilDeployed(ctx, "GET", target, http.StatusOK)
	require.ErrorContains(t, err, "traffic was interrupted")
	require.ErrorContains(t, err, "2 requests in a row got no answer")
}

func TestKeepServingUntilDeployedCountsOnlyConsecutiveDrops(t *testing.T) {
	steps, ctx, target := redeploymentStub(t, func(call int) (bool, int) { return call%2 == 0, http.StatusOK }, 4)
	require.NoError(t, steps.keepServingUntilDeployed(ctx, "GET", target, http.StatusOK))
}

func TestKeepServingUntilDeployedFailsOnAnotherStatus(t *testing.T) {
	steps, ctx, target := redeploymentStub(t, func(int) (bool, int) { return true, http.StatusServiceUnavailable }, 1)
	err := steps.keepServingUntilDeployed(ctx, "GET", target, http.StatusOK)
	require.ErrorContains(t, err, "expected 200")
	require.ErrorContains(t, err, "503")
}

// gatewayChoiceStub serves the managed-gateway list, a project bound to the "default" pipeline
// and that pipeline, whose only promotion path runs from development to staging.
func gatewayChoiceStub(t *testing.T, gateways []map[string]any, queries *[]string) (*Steps, context.Context) {
	t.Helper()
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	t.Setenv(cloudGatewayPinEnv, "")
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/managed-gateways":
			if queries != nil {
				*queries = append(*queries, r.URL.RawQuery)
			}
			writeJSON(w, http.StatusOK, map[string]any{"list": gateways})
		case strings.HasSuffix(r.URL.Path, "/deployment-pipeline"):
			writeJSON(w, http.StatusOK, map[string]string{"pipeline": "default"})
		case r.URL.Path == "/pipelines":
			writeJSON(w, http.StatusOK, map[string]any{"list": []map[string]any{{
				"name":           "default",
				"promotionPaths": []map[string]any{{"sourceEnvironment": "development", "targetEnvironments": []string{"staging"}}},
			}}})
		default:
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	steps.dataPlaneURLResolver = func(_ context.Context, target string) (string, error) { return target, nil }
	local.Set(keyProjectID, "default")
	return steps, ctx
}

func listedGateway(id, environment string, extra map[string]any) map[string]any {
	gateway := map[string]any{
		"id": id, "isActive": true, "environment": environment,
		"endpoints": []any{"https://" + id + ".example.com/"},
	}
	for key, value := range extra {
		gateway[key] = value
	}
	return gateway
}

func TestFindActiveGatewayChoosesARegularGatewayOfThePipelineThatNoRunCreated(t *testing.T) {
	var queries []string
	steps, ctx := gatewayChoiceStub(t, []map[string]any{
		listedGateway("prod-default", "production", nil),
		listedGateway("dev-ai", "development", map[string]any{"functionalityType": "ai"}),
		listedGateway("dev-sgw-other", "development", map[string]any{"displayName": "sgw-abcdefg2-3"}),
		listedGateway("dev-sgw-upper", "development", map[string]any{"name": "SGW-ABCDEFG2-4"}),
		listedGateway("dev-default", "development", map[string]any{"functionalityType": "regular", "displayName": "default"}),
		listedGateway("stage-default", "staging", nil),
	}, &queries)

	require.NoError(t, steps.findActiveGateway(ctx))
	id, err := tcontext.ResolveString(ctx, keyGatewayID)
	require.NoError(t, err)
	require.Equal(t, "dev-default", id)
	env, err := tcontext.ResolveString(ctx, keyGatewayEnv)
	require.NoError(t, err)
	require.Equal(t, "development", env)
	require.Equal(t, []string{"functionalityType=regular"}, queries, "the platform is asked for regular gateways only")
}

func TestFindActiveGatewayWithHostPassesOverAGatewayThatListsNone(t *testing.T) {
	steps, ctx := gatewayChoiceStub(t, []map[string]any{
		listedGateway("dev-hostless", "development", map[string]any{"host": " "}),
		listedGateway("dev-hosted", "development", map[string]any{"host": "dev.example.com"}),
	}, nil)

	require.NoError(t, steps.findActiveGateway(ctx))
	id, err := tcontext.ResolveString(ctx, keyGatewayID)
	require.NoError(t, err)
	require.Equal(t, "dev-hostless", id, "a scenario that checks no host takes the first gateway")

	require.NoError(t, steps.findActiveGatewayWithHost(ctx))
	id, err = tcontext.ResolveString(ctx, keyGatewayID)
	require.NoError(t, err)
	require.Equal(t, "dev-hosted", id)
	host, err := tcontext.ResolveString(ctx, keyGatewayHost)
	require.NoError(t, err)
	require.Equal(t, "dev.example.com", host)
}

func TestFindActiveGatewayPassesOverAGatewayOfAPromotionTarget(t *testing.T) {
	steps, ctx := gatewayChoiceStub(t, []map[string]any{
		listedGateway("stage-default", "staging", nil),
		listedGateway("dev-default", "development", nil),
	}, nil)

	require.NoError(t, steps.findActiveGateway(ctx))
	id, err := tcontext.ResolveString(ctx, keyGatewayID)
	require.NoError(t, err)
	require.Equal(t, "dev-default", id, "the platform accepts a deployment to the entry environment only")
	env, err := tcontext.ResolveString(ctx, keyGatewayEnv)
	require.NoError(t, err)
	require.Equal(t, "development", env)
}

func TestFindActiveGatewayNamesWhyEveryGatewayWasRejected(t *testing.T) {
	steps, ctx := gatewayChoiceStub(t, []map[string]any{
		listedGateway("prod-default", "production", nil),
		listedGateway("stage-default", "staging", nil),
		listedGateway("dev-ai", "development", map[string]any{"functionalityType": "ai"}),
		listedGateway("dev-sgw", "development", map[string]any{"displayName": "sgw-abcdefg2-1"}),
		listedGateway("", "development", nil),
	}, nil)

	err := steps.findActiveGateway(ctx)
	require.ErrorContains(t, err, "no usable APIP gateway among 5 listed")
	require.ErrorContains(t, err, `prod-default: environment "production" is not in the project's deployment pipeline`)
	require.ErrorContains(t, err, `stage-default: environment "staging" is a promotion target of the project's deployment pipeline`)
	require.ErrorContains(t, err, `dev-ai: functionality type "ai"`)
	require.ErrorContains(t, err, "dev-sgw: a synthetic gateway of a suite run")
}

func TestFindActiveGatewayWithoutAProjectDoesNotFilterByPipeline(t *testing.T) {
	steps, ctx := gatewayChoiceStub(t, []map[string]any{listedGateway("prod-default", "production", nil)}, nil)
	local, ok := tcontext.LocalOf(ctx)
	require.True(t, ok)
	local.Set(keyProjectID, "")
	require.NoError(t, steps.findActiveGateway(ctx), "no project, so no pipeline to read")
	id, err := tcontext.ResolveString(ctx, keyGatewayID)
	require.NoError(t, err)
	require.Equal(t, "prod-default", id)
}

func TestFindActiveGatewayKeepsToTheScenarioProjectsPipelineWhenNoProjectWasLookedUp(t *testing.T) {
	steps, ctx := gatewayChoiceStub(t, []map[string]any{
		listedGateway("other-team-default", "other-team", map[string]any{"isDefault": true}),
		listedGateway("dev-gw", "development", nil),
	}, nil)
	local, ok := tcontext.LocalOf(ctx)
	require.True(t, ok)
	local.Set(keyProjectID, "")
	local.Set(keyScenarioProject, "default")
	require.NoError(t, steps.findActiveGateway(ctx))
	id, err := tcontext.ResolveString(ctx, keyGatewayID)
	require.NoError(t, err)
	require.Equal(t, "dev-gw", id, "another environment's default gateway is not the scenario's to use")
	require.Empty(t, optionalValue(ctx, keyProjectID), "the project is read, not recorded as looked up")
}

func TestFindActiveGatewayHonoursAPinnedGateway(t *testing.T) {
	steps, ctx := gatewayChoiceStub(t, []map[string]any{
		listedGateway("dev-first", "development", nil),
		listedGateway("dev-pinned", "development", nil),
		listedGateway("dev-operator", "development", map[string]any{"displayName": "frontend-1"}),
	}, nil)

	t.Setenv(cloudGatewayPinEnv, " dev-pinned ")
	require.NoError(t, steps.findActiveGateway(ctx))
	id, err := tcontext.ResolveString(ctx, keyGatewayID)
	require.NoError(t, err)
	require.Equal(t, "dev-pinned", id)

	t.Setenv(cloudGatewayPinEnv, "dev-operator")
	require.NoError(t, steps.findActiveGateway(ctx), "a gateway the operator names is taken even if its name looks like a suite run's")
	id, err = tcontext.ResolveString(ctx, keyGatewayID)
	require.NoError(t, err)
	require.Equal(t, "dev-operator", id)

	t.Setenv(cloudGatewayPinEnv, "dev-missing")
	err = steps.findActiveGateway(ctx)
	require.ErrorContains(t, err, "not the gateway named by "+cloudGatewayPinEnv)
}

func TestFindActiveGatewayRefusesAPinnedGatewayOfASuiteRun(t *testing.T) {
	steps, ctx := gatewayChoiceStub(t, []map[string]any{
		listedGateway("dev-scenario", "development", map[string]any{"displayName": "frontend-1", "description": scenarioGatewayDescription}),
		listedGateway("dev-operator", "development", map[string]any{"displayName": "frontend-2", "description": "the operator's"}),
	}, nil)

	t.Setenv(cloudGatewayPinEnv, "dev-scenario")
	require.ErrorContains(t, steps.findActiveGateway(ctx), "dev-scenario: a scenario gateway of a suite run")

	t.Setenv(cloudGatewayPinEnv, "dev-operator")
	require.NoError(t, steps.findActiveGateway(ctx), "an operator's gateway that looks like a suite run's is still taken")
}

func TestFindActiveGatewayFailsWhenThePipelineCannotBeRead(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	t.Setenv(cloudGatewayPinEnv, "")
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/managed-gateways" {
			writeJSON(w, http.StatusOK, map[string]any{"list": []map[string]any{listedGateway("dev-default", "development", nil)}})
			return
		}
		w.WriteHeader(http.StatusForbidden)
	})
	steps.dataPlaneURLResolver = func(_ context.Context, target string) (string, error) { return target, nil }
	local.Set(keyProjectID, "default")
	require.ErrorContains(t, steps.findActiveGateway(ctx), "deployment pipeline")
}

func TestChooseActiveGatewayAppliesNoFilterToAnAIGateway(t *testing.T) {
	steps := &Steps{dataPlaneURLResolver: func(_ context.Context, target string) (string, error) { return target, nil }}
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	choice, err := steps.chooseActiveGateway(ctx, []map[string]any{
		listedGateway("sgw-like", "development", map[string]any{"displayName": "sgw-abcdefg2-1", "functionalityType": "ai"}),
	}, "APIP AI gateway")
	require.NoError(t, err)
	require.Equal(t, "sgw-like", choice.id)
}

func listedManagedGateway(id, environment, status string, active bool) map[string]any {
	return map[string]any{
		"id": id, "environment": environment, "status": status, "isActive": active,
		"isCritical": false, "isDefault": false,
	}
}

func TestBuildManagedGatewayRequest(t *testing.T) {
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	local, _ := tcontext.LocalOf(ctx)

	_, err := buildManagedGatewayRequest(ctx, map[string]string{"environment": "dev"})
	require.ErrorContains(t, err, "no gateway name chosen")
	local.Set(keyManagedGatewayName, "syn-gw-1")
	local.Set("cloudGatewayEnvironment", "dev")

	body, err := buildManagedGatewayRequest(ctx, map[string]string{
		"environment": "${CTX:cloudGatewayEnvironment}", "isCritical": "true", "properties": `{"owner":"it"}`,
		"version": "1.0",
	})
	require.NoError(t, err)
	require.Equal(t, map[string]any{
		"displayName": "syn-gw-1", "environment": "dev", "isCritical": true,
		"properties": map[string]any{"owner": "it"}, "version": "1.0", "description": scenarioGatewayDescription,
	}, body, "a gateway a scenario creates is marked as the suite's own")
	named, err := buildManagedGatewayRequest(ctx, map[string]string{"environment": "dev", "description": "mine"})
	require.NoError(t, err)
	require.Equal(t, "mine", named["description"], "a description the scenario names is kept")

	for name, values := range map[string]map[string]string{
		"no environment":     {"displayName": "x"},
		"unknown key":        {"environment": "dev", "host": "x"},
		"bad bool":           {"environment": "dev", "isDefault": "maybe"},
		"bad properties":     {"environment": "dev", "properties": "[1]"},
		"unresolved context": {"environment": "${CTX:nothing}"},
	} {
		_, err := buildManagedGatewayRequest(ctx, values)
		require.Error(t, err, name)
	}
}

func TestExpectedGatewayID(t *testing.T) {
	require.Equal(t, "dev-my-gateway", expectedGatewayID("dev", " My Gateway ", ""))
	require.Equal(t, "dev-explicit", expectedGatewayID("dev", "My Gateway", " explicit "))
}

func TestGatewayListingSteps(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"list": []map[string]any{
			listedManagedGateway("dev-gw", "dev", "ACTIVE", true),
			listedManagedGateway("dev-other", "dev", "DISCONNECTED", false),
		}})
	})
	local.Set(keyGatewayID, "dev-gw")

	require.NoError(t, steps.listManagedGateways(ctx))
	require.NoError(t, steps.assertListingIsValid(ctx))
	require.NoError(t, steps.assertListingIncludesActiveGateway(ctx))

	local.Set(keyGatewayID, "dev-missing")
	require.Error(t, steps.assertListingIncludesActiveGateway(ctx))
}

func TestValidateGatewayListing(t *testing.T) {
	good := []map[string]any{
		listedManagedGateway("dev-default", "dev", "ACTIVE", true),
		listedManagedGateway("dev-new", "dev", "PROVISIONING", false),
		listedManagedGateway("dev-built", "dev", "DISCONNECTED", false),
	}
	good[1]["endpoints"] = []any{"https://gw.example.com"}
	good[1]["functionalityType"] = "ai"
	require.NoError(t, validateGatewayListing(good))

	failed := listedManagedGateway("dev-failed", "dev", "FAILED", false)
	require.ErrorContains(t, validateGatewayListing([]map[string]any{failed}), "without a status reason")
	failed["statusReason"] = "The gateway could not be provisioned."
	require.NoError(t, validateGatewayListing([]map[string]any{failed}))

	require.ErrorContains(t, validateGatewayListing(nil), "lists no managed gateway")
	for name, mutate := range map[string]func(map[string]any){
		"no id":              func(g map[string]any) { delete(g, "id") },
		"no environment":     func(g map[string]any) { g["environment"] = " " },
		"unknown status":     func(g map[string]any) { g["status"] = "" },
		"missing flag":       func(g map[string]any) { delete(g, "isDefault") },
		"reason while built": func(g map[string]any) { g["statusReason"] = "boom" },
		"connected but idle": func(g map[string]any) { g["isActive"] = true; g["status"] = "DISCONNECTED" },
		"active but idle":    func(g map[string]any) { g["status"] = "ACTIVE" },
		"unknown kind":       func(g map[string]any) { g["functionalityType"] = "mcp" },
		"endpoints not list": func(g map[string]any) { g["endpoints"] = "https://gw.example.com" },
		"blank endpoint":     func(g map[string]any) { g["endpoints"] = []any{" "} },
	} {
		gateway := listedManagedGateway("dev-x", "dev", "DISCONNECTED", false)
		mutate(gateway)
		require.Error(t, validateGatewayListing([]map[string]any{gateway}), name)
	}
}

func TestValidateGatewayListingShowsTheItemWithoutAStatus(t *testing.T) {
	err := validateGatewayListing([]map[string]any{{
		"id": "dev-orphan", "environment": "dev", "isActive": false, "isCritical": false, "isDefault": false, "status": "",
	}})
	require.ErrorContains(t, err, "the listing gives it as")
	require.ErrorContains(t, err, "dev-orphan")
}

func TestAssertSelectedEnvironmentListed(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	environments := []map[string]any{{"id": "dev", "name": "dev", "isProduction": false}}
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"list": environments})
	})
	require.Error(t, steps.assertSelectedEnvironmentListed(ctx), "nothing was selected")
	local.Set(keyEnvironmentName, "dev")
	require.NoError(t, steps.assertSelectedEnvironmentListed(ctx))
	environments[0]["id"] = "other"
	require.ErrorContains(t, steps.assertSelectedEnvironmentListed(ctx), "own name")
	environments[0]["id"] = "dev"
	delete(environments[0], "isProduction")
	require.ErrorContains(t, steps.assertSelectedEnvironmentListed(ctx), "isProduction")
	local.Set(keyEnvironmentName, "absent")
	require.ErrorContains(t, steps.assertSelectedEnvironmentListed(ctx), "not in the platform's list")
}

func TestRequestManagedGatewayReconcilesTheRegisteredID(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	steps, ctx, local, registry := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusCreated, map[string]string{"id": "assigned-by-core"})
	})
	local.Set(keyManagedGatewayName, "syn-gw-1")
	require.NoError(t, steps.requestManagedGatewayWith(ctx, map[string]string{"environment": "dev"}))
	pending := registry.Pending()
	require.Len(t, pending, 1)
	require.Equal(t, "assigned-by-core", pending[0].ID)
}

func TestRequestManagedGatewayRegistersASuffixedIDTheRepeatWasAnsweredWith(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var answers []string
	steps, ctx, local, registry := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusCreated, map[string]string{"id": answers[0]})
		answers = answers[1:]
	})
	local.Set(keyManagedGatewayName, "syn-gw-1")
	values := map[string]string{"environment": "dev"}
	answers = []string{"dev-syn-gw-1", "dev-syn-gw-1-ow9j"}
	require.NoError(t, steps.requestManagedGatewayWith(ctx, values))
	require.NoError(t, steps.requestManagedGatewayWith(ctx, values))

	var pending []string
	for _, resource := range registry.Pending() {
		pending = append(pending, resource.ID)
	}
	require.ElementsMatch(t, []string{"dev-syn-gw-1", "dev-syn-gw-1-ow9j"}, pending, "the second gateway must not be left behind")
}

func TestRequestManagedGatewayOnceItsNameIsFreeDeletesTheSuffixedGatewayAndTriesAgain(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	gatewayNameReleaseInterval = time.Millisecond
	defer func() { gatewayNameReleaseInterval = 30 * time.Second }()
	answers := []string{"dev-syn-gw-1-ow9j", "dev-syn-gw-1"}
	var deleted []string
	steps, ctx, local, registry := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deleted = append(deleted, r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:])
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]string{"id": answers[0]})
		answers = answers[1:]
	})
	local.Set(keyManagedGatewayName, "syn-gw-1")

	require.NoError(t, steps.requestManagedGatewayOnceItsNameIsFreeWith(ctx, map[string]string{"environment": "dev"}))

	require.Equal(t, []string{"dev-syn-gw-1-ow9j"}, deleted, "only the gateway under the suffixed id is deleted")
	var pending []string
	for _, resource := range registry.Pending() {
		pending = append(pending, resource.ID)
	}
	require.Equal(t, []string{"dev-syn-gw-1"}, pending)
}

func TestRequestManagedGatewayOnceItsNameIsFreeWaitsOutAConflict(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	gatewayNameReleaseInterval = time.Millisecond
	defer func() { gatewayNameReleaseInterval = 30 * time.Second }()
	statuses := []int{http.StatusConflict, http.StatusConflict, http.StatusCreated}
	requests := 0
	steps, ctx, local, registry := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method, "a refused name leaves nothing to delete")
		status := statuses[requests]
		requests++
		if status == http.StatusConflict {
			writeJSON(w, status, map[string]string{"code": "conflict"})
			return
		}
		writeJSON(w, status, map[string]string{"id": "dev-syn-gw-1"})
	})
	local.Set(keyManagedGatewayName, "syn-gw-1")

	require.NoError(t, steps.requestManagedGatewayOnceItsNameIsFreeWith(ctx, map[string]string{"environment": "dev"}))
	require.Equal(t, 3, requests, "each 409 is waited out and the request made again")
	require.Equal(t, []string{"dev-syn-gw-1"}, pendingOf(registry, cleanup.KindGateway), "only the gateway created is cleaned up")
}

func TestRequestManagedGatewayOnceItsNameIsFreeStopsOnAnotherRefusal(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	gatewayNameReleaseInterval = time.Millisecond
	defer func() { gatewayNameReleaseInterval = 30 * time.Second }()
	requests := 0
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		requests++
		writeJSON(w, http.StatusBadRequest, map[string]string{"code": "invalid_request"})
	})
	local.Set(keyManagedGatewayName, "syn-gw-1")

	require.ErrorContains(t, steps.requestManagedGatewayOnceItsNameIsFreeWith(ctx, map[string]string{"environment": "dev"}),
		"was not accepted")
	require.Equal(t, 1, requests, "only a held name is waited out")
}

func TestRequestManagedGatewayRegistersForCleanupAndKeepsOnlyWhatWasCreated(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	status := http.StatusCreated
	var bodies []map[string]any
	steps, ctx, local, registry := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		if status != http.StatusCreated {
			writeJSON(w, status, map[string]string{"code": "conflict", "message": "no"})
			return
		}
		writeJSON(w, status, map[string]string{"id": body["environment"].(string) + "-" + body["displayName"].(string)})
	})
	local.Set(keyManagedGatewayName, "syn-gw-1")
	values := map[string]string{"environment": "dev"}

	require.NoError(t, steps.requestManagedGatewayWith(ctx, values))
	require.Len(t, registry.Pending(), 1)

	// A repeat that is refused must not drop the registration the first request made.
	status = http.StatusConflict
	require.NoError(t, steps.requestManagedGatewayWith(ctx, values))
	require.Len(t, registry.Pending(), 1, "the first gateway stays registered")

	// A refused request for a different gateway leaves nothing registered.
	local.Set(keyManagedGatewayName, "syn-gw-2")
	require.NoError(t, steps.requestManagedGatewayWith(ctx, values))
	require.Len(t, registry.Pending(), 1)
	require.Len(t, bodies, 3)

	// A repeat that succeeds again is one gateway, registered once.
	status = http.StatusCreated
	local.Set(keyManagedGatewayName, "syn-gw-1")
	require.NoError(t, steps.requestManagedGatewayWith(ctx, values))
	require.Len(t, registry.Pending(), 1)

	// Once the gateway was deleted and deregistered, creating the name again registers it again.
	registry.Deregister(cleanup.KindGateway, "dev-syn-gw-1")
	require.NoError(t, steps.requestManagedGatewayWith(ctx, values))
	require.Len(t, registry.Pending(), 1)
}

func TestAttemptSpecs(t *testing.T) {
	specs, values, err := attemptSpecs(valuesTable(t,
		[]string{"path", "value", "message"},
		[]string{"a.b", "5", " must be low "},
		[]string{"a.b", `"5"`, ""}))
	require.NoError(t, err)
	require.Equal(t, []configAttempt{{Path: "a.b", Want: "must be low"}, {Path: "a.b"}}, specs)
	require.Equal(t, []any{float64(5), "5"}, values)

	specs, _, err = attemptSpecs(valuesTable(t, []string{"path", "value"}, []string{"a", "1"}))
	require.NoError(t, err)
	require.Equal(t, []configAttempt{{Path: "a"}}, specs)

	for name, table := range map[string]*godog.Table{
		"no table":     nil,
		"header only":  valuesTable(t, []string{"path", "value"}),
		"wrong header": valuesTable(t, []string{"key", "value"}, []string{"a", "1"}),
		"third header": valuesTable(t, []string{"path", "value", "why"}, []string{"a", "1", "x"}),
		"short row":    valuesTable(t, []string{"path", "value", "message"}, []string{"a", "1"}),
		"no path":      valuesTable(t, []string{"path", "value"}, []string{" ", "1"}),
	} {
		_, _, err := attemptSpecs(table)
		require.Error(t, err, name)
	}
}

func TestJudgeRejection(t *testing.T) {
	good := configAttempt{Path: "a.b", Status: 400, Code: "invalid_request", Message: "a.b must be low", Want: "must be low"}
	require.Empty(t, judgeRejection(good))
	for name, mutate := range map[string]func(*configAttempt){
		"accepted":       func(a *configAttempt) { a.Status = 200 },
		"server fault":   func(a *configAttempt) { a.Status = 500 },
		"wrong code":     func(a *configAttempt) { a.Code = "conflict" },
		"unnamed":        func(a *configAttempt) { a.Message = "must be low" },
		"other message":  func(a *configAttempt) { a.Message = "a.b must be high" },
		"empty response": func(a *configAttempt) { *a = configAttempt{Path: "a.b", Status: 400} },
	} {
		attempt := good
		mutate(&attempt)
		require.NotEmpty(t, judgeRejection(attempt), name)
	}
	good.Want = ""
	good.Message = "a.b is wrong"
	require.Empty(t, judgeRejection(good), "no expected fragment means any message that names the setting")
}

func TestValidateConfigurationDocument(t *testing.T) {
	encode := func(document map[string]any) []byte {
		raw, err := json.Marshal(document)
		require.NoError(t, err)
		return raw
	}
	require.NoError(t, validateConfigurationDocument(encode(configurationBody()), "dev-gw"))
	require.ErrorContains(t, validateConfigurationDocument(encode(configurationBody()), "other"), "want \"other\"")
	require.Error(t, validateConfigurationDocument([]byte("nope"), "dev-gw"))

	for name, mutate := range map[string]func(map[string]any){
		"no environment": func(d map[string]any) { d["environment"] = "" },
		"no values":      func(d map[string]any) { delete(d, "values") },
		"unknown phase":  func(d map[string]any) { d["status"] = map[string]any{"phase": "ready"} },
		"bad timestamp": func(d map[string]any) {
			d["status"] = map[string]any{"phase": "healthy", "lastTransitionTime": "yesterday"}
		},
		"no editable":        func(d map[string]any) { d["editable"] = []any{} },
		"value not editable": func(d map[string]any) { d["values"] = map[string]any{"gateway.hidden": 1} },
		"null value":         func(d map[string]any) { d["values"] = map[string]any{"gateway.config.router.access_logs.enabled": nil} },
		"duplicate path":     func(d map[string]any) { d["editable"] = append(d["editable"].([]any), d["editable"].([]any)[0]) },
		"unknown constraint": func(d map[string]any) { d["constraints"] = []any{map[string]any{"type": "equal"}} },
		"constraint off list": func(d map[string]any) {
			d["constraints"] = []any{map[string]any{"type": "notGreaterThan", "path": "x", "than": "y"}}
		},
		"unknown setting type": func(d map[string]any) { d["editable"] = []any{map[string]any{"path": "p", "type": "float"}} },
		"enum without values":  func(d map[string]any) { d["editable"] = []any{map[string]any{"path": "p", "type": "enum"}} },
		"integer without max": func(d map[string]any) {
			d["editable"] = []any{map[string]any{"path": "p", "type": "integer", "min": "1"}}
		},
		"string without max":    func(d map[string]any) { d["editable"] = []any{map[string]any{"path": "p", "type": "string"}} },
		"editable without path": func(d map[string]any) { d["editable"] = []any{map[string]any{"type": "boolean"}} },
	} {
		document := configurationBody()
		mutate(document)
		require.Error(t, validateConfigurationDocument(encode(document), "dev-gw"), name)
	}
}

func TestReadAndValidateGatewayConfiguration(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	status := http.StatusOK
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/managed-gateways/dev-gw/configuration", r.URL.Path)
		writeJSON(w, status, configurationBody())
	})
	require.Error(t, steps.readGatewayConfiguration(ctx), "no active gateway was found")
	local.Set(keyGatewayID, "dev-gw")
	require.NoError(t, steps.readGatewayConfiguration(ctx))
	require.NoError(t, steps.assertConfigurationDocument(ctx))

	local.Set(keyConfigGatewayID, "another")
	require.ErrorContains(t, steps.assertConfigurationDocument(ctx), "another")

	status = http.StatusNotFound
	require.NoError(t, steps.readGatewayConfiguration(ctx))
	require.Error(t, steps.assertConfigurationDocument(ctx))
}

func TestAwaitConfigurationReadable(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var reads int
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		reads++
		if reads < 2 {
			writeJSON(w, http.StatusNotFound, map[string]string{"code": "not_found"})
			return
		}
		writeJSON(w, http.StatusOK, configurationBody())
	})
	require.Error(t, steps.awaitConfigurationReadable(ctx), "no active gateway was found")
	local.Set(keyGatewayID, "dev-gw")
	require.NoError(t, steps.awaitConfigurationReadable(ctx))
	require.Equal(t, 2, reads, "a gateway whose release does not exist yet is waited for")
}

func TestWriteLongString(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var bodies []map[string]map[string]any
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		writeJSON(w, http.StatusBadRequest, map[string]string{"code": "invalid_request", "message": "no"})
	})
	require.Error(t, steps.writeLongString(ctx, "gateway.config_toml", 8193), "no active gateway was found")
	local.Set(keyGatewayID, "dev-gw")
	require.NoError(t, steps.writeLongString(ctx, "gateway.config_toml", 8193))
	require.Len(t, bodies[0]["values"]["gateway.config_toml"], 8193)
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusBadRequest))
	require.Error(t, steps.writeLongString(ctx, "gateway.config_toml", 0))
}

func TestWriteEachValueRecordsEveryAnswer(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var sent []map[string]any
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPut, r.Method)
		require.Equal(t, "/managed-gateways/dev-gw/configuration", r.URL.Path)
		var body map[string]map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		sent = append(sent, body["values"])
		if _, accepted := body["values"]["gateway.ok"]; accepted {
			writeJSON(w, http.StatusOK, configurationBody())
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"code": "invalid_request", "message": "gateway.bad must be low"})
	})
	local.Set(keyGatewayID, "dev-gw")
	table := valuesTable(t, []string{"path", "value", "message"}, []string{"gateway.bad", "5", "must be low"}, []string{"gateway.bad", `"5"`, ""})
	require.NoError(t, steps.writeEachValue(ctx, table))
	require.Equal(t, []map[string]any{{"gateway.bad": float64(5)}, {"gateway.bad": "5"}}, sent, "each value is a write of its own")
	require.NoError(t, steps.assertEveryWriteRejected(ctx))

	table = valuesTable(t, []string{"path", "value"}, []string{"gateway.bad", "1"}, []string{"gateway.ok", "1"})
	require.NoError(t, steps.writeEachValue(ctx, table))
	err := steps.assertEveryWriteRejected(ctx)
	require.ErrorContains(t, err, "1 of 2 writes")
	require.ErrorContains(t, err, "gateway.ok: answered 200")

	local.Set(keyConfigAttempts, "")
	require.ErrorContains(t, steps.assertEveryWriteRejected(ctx), "no gateway configuration writes")
	require.Error(t, steps.writeEachValue(ctx, valuesTable(t, []string{"path"})))
}

func TestSecretReferenceEscapesTheQuotesForJSON(t *testing.T) {
	reference := secretReference("syn-sec-1")
	require.Equal(t, `{{ secret \"syn-sec-1\" }}`, reference)
	var decoded string
	require.NoError(t, json.Unmarshal([]byte(`"`+reference+`"`), &decoded))
	require.Equal(t, `{{ secret "syn-sec-1" }}`, decoded)
}

func TestSecretFormIsMultipart(t *testing.T) {
	body, contentType, err := secretForm([][2]string{{"id", "syn-sec-1"}, {"value", "sample"}})
	require.NoError(t, err)
	_, params, err := mime.ParseMediaType(contentType)
	require.NoError(t, err)
	reader := multipart.NewReader(strings.NewReader(string(body)), params["boundary"])
	var names []string
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		names = append(names, part.FormName())
	}
	require.Equal(t, []string{"id", "value"}, names)
}

func TestCreateSecretDeregistersARefusedSecret(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	steps, ctx, _, registry := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "SERVICE_UNAVAILABLE"})
	})
	require.ErrorContains(t, steps.createSecret(ctx), "503")
	require.Empty(t, registry.Pending())
	require.Empty(t, optionalValue(ctx, keySecretValue))
}

func TestCreateSecretFollowsAnIDThePlatformChanged(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	steps, ctx, _, registry := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusCreated, map[string]any{"id": "platform-chosen"})
	})
	require.NoError(t, steps.createSecret(ctx))
	require.Equal(t, "platform-chosen", optionalValue(ctx, keySecretID))
	require.Equal(t, secretReference("platform-chosen"), optionalValue(ctx, keySecretReference))
	pending := registry.Pending()
	require.Len(t, pending, 1)
	require.Equal(t, "platform-chosen", pending[0].ID)
}

func TestCreateSecretKeepsTheValueInScenarioStateAndRegistersCleanup(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	stub := &secretStub{}
	steps, ctx, _, registry := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		stub.record(t, r)
		writeJSON(w, http.StatusCreated, map[string]any{"id": stub.fields["id"], "displayName": stub.fields["displayName"]})
	})

	require.NoError(t, steps.createSecret(ctx))
	require.Equal(t, http.MethodPost, stub.method)
	require.Equal(t, "/secrets", stub.path)
	handle, err := requiredValue(ctx, keySecretID)
	require.NoError(t, err)
	require.Equal(t, handle, stub.fields["id"])
	require.LessOrEqual(t, len(handle), 40, "a secret handle is at most 40 characters")
	value, err := requiredValue(ctx, keySecretValue)
	require.NoError(t, err)
	require.Equal(t, value, stub.fields["value"])
	require.Equal(t, secretReference(handle), optionalValue(ctx, keySecretReference))
	require.Equal(t, "GENERIC", stub.fields["type"])
	require.Equal(t, []cleanup.Resource{{Kind: kindSecret, ID: handle, Actor: resourceActor, Description: "secret " + handle}},
		registry.Pending())
}

func TestRotateSecretKeepsThePreviousValue(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	stub := &secretStub{}
	status := http.StatusOK
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		stub.record(t, r)
		writeJSON(w, status, map[string]any{"id": "syn-sec-1"})
	})
	require.ErrorContains(t, steps.rotateSecret(ctx), keySecretID)
	local.Set(keySecretID, "syn-sec-1")
	local.Set(keySecretValue, "sample-original")

	require.NoError(t, steps.rotateSecret(ctx))
	require.Equal(t, http.MethodPut, stub.method)
	require.Equal(t, "/secrets/syn-sec-1", stub.path)
	require.Equal(t, "sample-original", optionalValue(ctx, keySecretPreviousValue))
	rotated := optionalValue(ctx, keySecretValue)
	require.NotEqual(t, "sample-original", rotated)
	require.Equal(t, rotated, stub.fields["value"])

	status = http.StatusNotFound
	require.Error(t, steps.rotateSecret(ctx))
	require.Equal(t, rotated, optionalValue(ctx, keySecretValue), "a refused rotation keeps the value")
}

func TestReadAndListSecretsRequireSuccess(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var paths []string
	status := http.StatusOK
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		writeJSON(w, status, map[string]any{"id": "syn-sec-1"})
	})
	require.Error(t, steps.readSecret(ctx), "no secret has been chosen")
	local.Set(keySecretID, "syn-sec-1")
	require.NoError(t, steps.readSecret(ctx))
	require.NoError(t, steps.listSecrets(ctx))
	require.Equal(t, []string{"/secrets/syn-sec-1", "/secrets"}, paths)
	status = http.StatusNotFound
	require.Error(t, steps.readSecret(ctx))
	require.Error(t, steps.listSecrets(ctx))
}

func TestDeleteSecretDeregistersOnlyADeletedSecret(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	status := http.StatusConflict
	steps, ctx, local, registry := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodDelete, r.Method)
		require.Equal(t, "/secrets/syn-sec-1", r.URL.Path)
		if status == http.StatusNoContent {
			w.WriteHeader(status)
			return
		}
		writeJSON(w, status, map[string]string{"code": "SECRET_IN_USE"})
	})
	local.Set(keySecretID, "syn-sec-1")
	require.NoError(t, cleanup.Register(ctx, cleanup.Resource{Kind: kindSecret, ID: "syn-sec-1", Actor: resourceActor}))

	require.NoError(t, steps.deleteSecret(ctx), "a refusal is for the scenario to assert on")
	require.Len(t, registry.Pending(), 1, "a refused delete leaves the cleanup in place")
	response, err := httpx.Published(ctx)
	require.NoError(t, err)
	require.Equal(t, http.StatusConflict, response.StatusCode)

	status = http.StatusNoContent
	require.NoError(t, steps.deleteSecret(ctx))
	require.Empty(t, registry.Pending())
}

func TestAssertSecretHash(t *testing.T) {
	steps, ctx, local, _ := cloudSteps(t, nil)
	local.Set(keySecretValue, "sample-secret-1")

	publishedResponse(t, steps, ctx, 200, `{"id":"s","hash":"hmac-sha256:0123"}`)
	require.NoError(t, steps.assertSecretHash(ctx))
	publishedResponse(t, steps, ctx, 200, `{"id":"s"}`)
	require.ErrorContains(t, steps.assertSecretHash(ctx), "no hash")
	publishedResponse(t, steps, ctx, 200, `{"id":"s","hash":"sample-secret-1"}`)
	require.ErrorContains(t, steps.assertSecretHash(ctx), "reveals its value")
}

func TestAssertSecretValueHidden(t *testing.T) {
	steps, ctx, local, _ := cloudSteps(t, nil)
	local.Set(keySecretValue, "sample-secret-1")

	publishedResponse(t, steps, ctx, 200, `{"id":"syn-sec-1","hash":"hmac-sha256:abc"}`)
	require.NoError(t, steps.assertSecretValueHidden(ctx))
	publishedResponse(t, steps, ctx, 200, `{"list":[{"id":"a"},{"id":"b"}]}`)
	require.NoError(t, steps.assertSecretValueHidden(ctx))

	publishedResponse(t, steps, ctx, 200, `{"id":"syn-sec-1","note":"sample-secret-1"}`)
	err := steps.assertSecretValueHidden(ctx)
	require.ErrorContains(t, err, "contains the secret's value")
	require.NotContains(t, err.Error(), "sample-secret-1", "a leak is not repeated into the report")

	publishedResponse(t, steps, ctx, 200, `{"list":[{"id":"a","value":"x"}]}`)
	require.ErrorContains(t, steps.assertSecretValueHidden(ctx), `"value" field`)
}

func TestEchoedHeaderIgnoresCaseAndJoinsRepeats(t *testing.T) {
	value, ok := echoedHeader([]byte(`{"headers":{"X-Apip-Secret-Probe":"v1","Host":"h"}}`), "x-apip-secret-probe")
	require.True(t, ok)
	require.Equal(t, "v1", value)
	value, ok = echoedHeader([]byte(`{"headers":{"X-A":["a","b"]}}`), "x-a")
	require.True(t, ok)
	require.Equal(t, "a,b", value)
	for _, body := range []string{`{"headers":{}}`, `not json`, `{"headers":{"X-A":1}}`} {
		_, ok = echoedHeader([]byte(body), "x-a")
		require.False(t, ok, body)
	}
}

func TestClassifyEcho(t *testing.T) {
	echo := func(status int, value string) *httpx.Response {
		return &httpx.Response{StatusCode: status, Body: []byte(`{"headers":{"X-Probe":"` + value + `"}}`)}
	}
	require.Equal(t, echoCurrent, classifyEcho(echo(200, "new"), "x-probe", "new", "old"))
	require.Equal(t, echoPrevious, classifyEcho(echo(200, "old"), "x-probe", "new", "old"))
	require.Equal(t, echoOther, classifyEcho(echo(200, "else"), "x-probe", "new", "old"))
	require.Equal(t, echoOther, classifyEcho(echo(503, "new"), "x-probe", "new", "old"))
	require.Equal(t, echoOther, classifyEcho(nil, "x-probe", "new", "old"))
	require.Equal(t, echoAbsent, classifyEcho(&httpx.Response{StatusCode: 200, Body: []byte(`{"headers":{}}`)}, "x-probe", "new", "old"))
	require.Equal(t, echoOther, classifyEcho(echo(200, ""), "x-probe", "new", ""), "an empty previous value matches nothing")
}

func TestAssertEchoedSecret(t *testing.T) {
	steps, ctx, local, _ := cloudSteps(t, nil)
	local.Set(keySecretValue, "sample-secret-1")
	publishedResponse(t, steps, ctx, 200, `{"headers":{"X-Probe":"sample-secret-1"}}`)
	require.NoError(t, steps.assertEchoedSecret(ctx, "x-probe"))
	publishedResponse(t, steps, ctx, 200, `{"headers":{}}`)
	require.ErrorContains(t, steps.assertEchoedSecret(ctx, "x-probe"), "no \"x-probe\" header")
	publishedResponse(t, steps, ctx, 200, `{"headers":{"X-Probe":"another"}}`)
	err := steps.assertEchoedSecret(ctx, "x-probe")
	require.ErrorContains(t, err, "not the secret's value")
	require.NotContains(t, err.Error(), "another")
}

func TestSendUntilEchoesRotatedWaitsForTheNewValue(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		calls++
		attempt := calls
		mu.Unlock()
		value := "old"
		if attempt > 1 {
			value = "new"
		}
		writeJSON(w, http.StatusOK, map[string]any{"headers": map[string]string{"X-Probe": value}})
	}))
	defer server.Close()
	steps, ctx, local := dataPlaneSteps(t, func(http.ResponseWriter, *http.Request) {})
	steps.funnel = httpx.NewFunnel(httpx.NewClient(httpx.Options{Timeout: 5 * time.Second, InsecureSkipVerify: true}), 0, 0)
	steps.client = steps.funnel.Client()
	local.Set(keySecretValue, "new")

	require.ErrorContains(t, steps.sendUntilEchoesRotated(ctx, "GET", server.URL+"/echo", "x-probe"), "not been rotated")
	local.Set(keySecretPreviousValue, "old")
	require.NoError(t, steps.sendUntilEchoesRotated(ctx, "get", server.URL+"/echo", "x-probe"))
	mu.Lock()
	defer mu.Unlock()
	require.GreaterOrEqual(t, calls, 2, "the first answer still carried the old value")
}

func TestRequestFromPortalWithMethodSendsTheNamedMethodAndDefaultsToGET(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.Path)
		mu.Unlock()
		if r.Method == http.MethodPost {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	}))
	defer server.Close()
	steps, ctx, local, _ := cloudSteps(t, nil)
	steps.funnel = httpx.NewFunnel(httpx.NewClient(httpx.Options{Timeout: 5 * time.Second, InsecureSkipVerify: true}), 0, 0)
	steps.client = steps.funnel.Client()
	local.Set(keyAPIPortalURL, server.URL)

	require.NoError(t, steps.requestFromPortalWithMethod(ctx, "", "/ready"))
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusOK))
	require.NoError(t, steps.requestFromPortalWithMethod(ctx, http.MethodHead, "/api-portal/ready"))
	require.NoError(t, steps.assertEmptyBody(ctx))
	require.NoError(t, steps.requestFromPortalWithMethod(ctx, http.MethodPost, "/ready"))
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusMethodNotAllowed))
	require.NoError(t, steps.assertResponseHeader(ctx, "Allow", "be", "GET, HEAD"))
	require.ErrorContains(t, steps.requestFromPortalWithMethod(ctx, http.MethodGet, "https://elsewhere.example.test/ready"), "would leave the portal")
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"GET /ready", "HEAD /api-portal/ready", "POST /ready"}, seen)
}

func TestConsumerRequestsFromPortalSendsTheSessionAndStaysOnThePortal(t *testing.T) {
	var cookie string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie = r.Header.Get("Cookie")
		if r.URL.Path == "/api-portal/org/views/no-such-view/apis" {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("Page not found"))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	steps, ctx, local, _ := cloudSteps(t, nil)
	steps.funnel = httpx.NewFunnel(httpx.NewClient(httpx.Options{Timeout: 5 * time.Second, InsecureSkipVerify: true}), 0, 0)
	steps.client = steps.funnel.Client()
	require.ErrorContains(t, steps.consumerRequestsFromPortal(ctx, "/api-portal"), "opened no managed API Portal")

	portal, err := url.Parse(server.URL)
	require.NoError(t, err)
	browser, err := newPortalBrowser(steps.client, portal)
	require.NoError(t, err)
	browser.jar.SetCookies(portal, []*http.Cookie{{Name: "session", Value: "consumer"}})
	local.Set(keyPortalBrowser, browser)
	local.Set("org", "org")

	require.NoError(t, steps.consumerRequestsFromPortal(ctx, "/api-portal/${CTX:org}/views/no-such-view/apis"))
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusNotFound))
	require.NoError(t, steps.assertPortalAnswerText(ctx, "contain", "Page not found"))
	require.Equal(t, "session=consumer", cookie, "the consumer's session goes with the request")
	require.ErrorContains(t, steps.consumerRequestsFromPortal(ctx, "https://elsewhere.example.test/x"), "would leave the portal")
}

func TestCreateAPIInPipelineProjectRefusesAnyOtherProject(t *testing.T) {
	steps, ctx, local, _ := cloudSteps(t, func(http.ResponseWriter, *http.Request) {
		t.Error("no request may be sent")
	})
	local.Set(keyProjectID, "default")
	require.ErrorContains(t, steps.createAPIInPipelineProject(ctx), "has not found its project", "the scenario's project is not known")
	local.Set(keyScenarioProject, projectTwo)
	require.ErrorContains(t, steps.createAPIInPipelineProject(ctx), `"default"`, "the scenario has not found its project")
}

func TestAssertStageHoldsNothing(t *testing.T) {
	steps, ctx, _ := stagesStub(t, promotionStages)
	require.NoError(t, steps.assertStageHoldsNothing(ctx, 2), "a stage whose gateways are all untouched")
	require.NoError(t, steps.assertStageHoldsNothing(ctx, 3), "a stage with no gateway")
	require.ErrorContains(t, steps.assertStageHoldsNothing(ctx, 1), "want it untouched")

	steps, ctx, _ = stagesStub(t, `{"list":[{"environment":"other","gateways":[]}]}`)
	require.ErrorContains(t, steps.assertStageHoldsNothing(ctx, 2), `no stage for environment "env-1"`,
		"an environment missing from the pipeline cannot pass")
}

func TestStageLookups(t *testing.T) {
	var document struct {
		List []map[string]any `json:"list"`
	}
	require.NoError(t, json.Unmarshal([]byte(promotionStages), &document))

	gateways, err := stageOf(document.List, "dev")
	require.NoError(t, err)
	require.Len(t, gateways, 1)
	require.Equal(t, "DEPLOYED", gateways[0]["status"])
	gateways, err = stageOf(document.List, "env-2")
	require.NoError(t, err)
	require.Empty(t, gateways)
	_, err = stageOf(document.List, "missing")
	require.Error(t, err)

	for name, stage := range map[string]map[string]any{
		"no gateways key":     {"environment": "dev"},
		"gateways not a list": {"environment": "dev", "gateways": "none"},
		"gateway not object":  {"environment": "dev", "gateways": []any{"gw-1"}},
	} {
		_, err = stageOf([]map[string]any{stage}, "dev")
		require.Error(t, err, name)
	}
}

func TestPromotionChainFollowsThePipelineFromAnEntryEnvironment(t *testing.T) {
	all := func(string) bool { return true }
	linear := []promotionPath{
		{SourceEnvironment: "dev", TargetEnvironments: []string{"staging"}},
		{SourceEnvironment: "staging", TargetEnvironments: []string{"prod"}},
	}
	require.Equal(t, []string{"dev", "staging"}, promotionChain(linear, 2, all))
	require.Equal(t, []string{"dev", "staging", "prod"}, promotionChain(linear, 3, all))
	require.Nil(t, promotionChain(linear, 4, all), "the pipeline is shorter than the chain")
	require.Nil(t, promotionChain(nil, 2, all))
	require.Equal(t, []string{"dev", "staging", "prod"}, promotionChain([]promotionPath{linear[1], linear[0]}, 3, all),
		"the chain starts where no path leads, whatever order the paths are listed in")
	require.Nil(t, promotionChain(linear, 2, func(environment string) bool { return environment != "staging" }),
		"an environment that cannot be used breaks the chain")

	branching := []promotionPath{
		{SourceEnvironment: "dev", TargetEnvironments: []string{"qa", "staging"}},
		{SourceEnvironment: "staging", TargetEnvironments: []string{"prod"}},
	}
	require.Equal(t, []string{"dev", "qa"}, promotionChain(branching, 2, all))
	require.Equal(t, []string{"dev", "staging"}, promotionChain(branching, 2, func(environment string) bool { return environment != "qa" }))
	require.Equal(t, []string{"dev", "staging", "prod"}, promotionChain(branching, 3, all), "a branch that ends early is passed over")

	shortcut := []promotionPath{
		{SourceEnvironment: "dev", TargetEnvironments: []string{"staging", "prod"}},
		{SourceEnvironment: "staging", TargetEnvironments: []string{"prod"}},
	}
	require.Equal(t, []string{"dev", "staging"}, promotionChain(shortcut, 2, all))
	require.Nil(t, promotionChain(shortcut, 3, all), "the first environment reaches the third directly, so no promotion skips one")

	cyclic := []promotionPath{
		{SourceEnvironment: "a", TargetEnvironments: []string{"b"}},
		{SourceEnvironment: "b", TargetEnvironments: []string{"a"}},
	}
	require.Nil(t, promotionChain(cyclic, 2, all), "a pipeline that every environment is promoted into has no entry environment")

	blank := []promotionPath{
		{SourceEnvironment: " ", TargetEnvironments: []string{"x"}},
		{SourceEnvironment: "dev", TargetEnvironments: []string{" ", "qa"}},
	}
	require.Equal(t, []string{"dev", "qa"}, promotionChain(blank, 2, all))
}

func TestFindPipelineProject(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	status := http.StatusOK
	var seen []string
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		writeJSON(w, status, map[string]any{"id": projectTwo})
	})
	require.ErrorContains(t, steps.findPipelineProject(ctx), "project is not known")
	require.Empty(t, seen)

	local.Set(keyScenarioProject, projectTwo)
	require.NoError(t, steps.findPipelineProject(ctx))
	require.Equal(t, projectTwo, optionalValue(ctx, keyProjectID))
	require.Equal(t, []string{"GET /projects/" + projectTwo}, seen)

	status = http.StatusNotFound
	require.ErrorContains(t, steps.findPipelineProject(ctx), "has no")
	status = http.StatusForbidden
	require.ErrorContains(t, steps.findPipelineProject(ctx), "unexpected response")
}

func TestFindTestProjectFindsTheProjectOfTheScenariosFeature(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var seen []string
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		writeJSON(w, http.StatusOK, map[string]any{"id": "x"})
	})
	require.ErrorContains(t, steps.findTestProject(ctx), "project is not known")

	for feature, want := range map[string]string{
		"features/apip_basic.feature":                     projectOne,
		"/repo/suites/cloud/features/apip_deploy.feature": projectOne,
		"apip_gateway.feature":                            projectOne,
		"apip_gateway_config.feature":                     projectOne,
		"apip_secrets.feature":                            projectOne,
		"features/apip_auth.feature":                      projectTwo,
		"features/apip_self_hosted_gateway.feature":       projectTwo,
		"features/apip_promotion.feature":                 projectTwo,
		"features/apip_portal.feature":                    projectTwo,
		"features/apip_project.feature":                   projectTwo,
	} {
		require.Equal(t, want, projectOfFeature(feature), feature)
	}

	local.Set(keyScenarioProject, projectOne)
	require.NoError(t, steps.findTestProject(ctx))
	require.Equal(t, projectOne, optionalValue(ctx, keyProjectID))
	require.Equal(t, []string{"GET /projects/" + projectOne}, seen)
}

// promotionChainStub serves the project "payments", bound to a pipeline with the given promotion
// paths, and the given managed gateways. It records every request it receives.
func promotionChainStub(t *testing.T, paths string, gateways []map[string]any) (*Steps, context.Context, *tcontext.Local, *[]string) {
	return promotionChainStubOf(t, "apip-test-release", paths, gateways)
}

// promotionChainStubOf is promotionChainStub with the pipeline listed under the given name.
func promotionChainStubOf(t *testing.T, pipelineName, paths string, gateways []map[string]any) (*Steps, context.Context, *tcontext.Local, *[]string) {
	t.Helper()
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var seen []string
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		switch r.URL.Path {
		case "/projects/apip-test-payments/deployment-pipeline":
			writeJSON(w, http.StatusOK, map[string]any{"pipeline": "release"})
		case "/pipelines":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"list":[{"id":"release","name":"` + pipelineName + `","promotionPaths":` + paths + `}]}`))
		case "/managed-gateways":
			writeJSON(w, http.StatusOK, map[string]any{"list": gateways})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	})
	steps.dataPlaneURLResolver = func(_ context.Context, target string) (string, error) { return target, nil }
	local.Set(keyProjectID, "apip-test-payments")
	return steps, ctx, local, &seen
}

func TestFindPromotionChainRecordsTheChainAndItsGateways(t *testing.T) {
	steps, ctx, local, seen := promotionChainStub(t,
		`[{"sourceEnvironment":"development","targetEnvironments":["apip-test-staging"]},{"sourceEnvironment":"apip-test-staging","targetEnvironments":["apip-test-prod"]}]`,
		[]map[string]any{
			listedGateway("dev-sgw", "development", map[string]any{"displayName": "sgw-abcdefg2-3"}),
			listedGateway("dev-default", "development", nil),
			listedGateway("staging-default", "apip-test-staging", nil),
			listedGateway("prod-idle", "apip-test-prod", map[string]any{"isActive": false}),
		})

	require.NoError(t, steps.findPromotionChain(ctx, 2))
	for key, want := range map[string]string{
		keyPipelineEnvironments:                      "development,apip-test-staging",
		numberedKey(keyPipelineEnvironmentPrefix, 1): "development",
		numberedKey(keyPipelineGatewayPrefix, 1):     "dev-default",
		numberedKey(keyPipelineEndpointPrefix, 1):    "https://dev-default.example.com",
		numberedKey(keyPipelineEnvironmentPrefix, 2): "apip-test-staging",
		numberedKey(keyPipelineGatewayPrefix, 2):     "staging-default",
		numberedKey(keyPipelineEndpointPrefix, 2):    "https://staging-default.example.com",
		keyGatewayID:       "dev-default",
		keyGatewayEnv:      "development",
		keyGatewayEndpoint: "https://dev-default.example.com",
	} {
		require.Equal(t, want, optionalValue(ctx, key), key)
	}
	require.Contains(t, *seen, "GET /managed-gateways?functionalityType=regular")
	for _, request := range *seen {
		require.True(t, strings.HasPrefix(request, "GET "), "the chain is read, never written: %s", request)
	}

	require.ErrorIs(t, steps.findPromotionChain(ctx, 3), godog.ErrSkip, "the third environment has no active gateway")
	require.Empty(t, optionalValue(ctx, numberedKey(keyPipelineEnvironmentPrefix, 1)), "a skipped choice keeps nothing of an earlier one")
	require.ErrorContains(t, steps.findPromotionChain(ctx, 1), "between 2 and")
	require.ErrorContains(t, steps.findPromotionChain(ctx, maxPromotionEnvironments+1), "between 2 and")
	local.Set(keyProjectID, "")
	require.ErrorContains(t, steps.findPromotionChain(ctx, 2), "found no project")
}

func TestFindPromotionChainPassesOverEnvironmentsAndPipelinesTheSuiteDoesNotOwn(t *testing.T) {
	paths := `[{"sourceEnvironment":"development","targetEnvironments":["qa"]},{"sourceEnvironment":"qa","targetEnvironments":["apip-test-staging"]}]`
	gateways := []map[string]any{
		listedGateway("dev-default", "development", nil),
		listedGateway("qa-default", "qa", nil),
		listedGateway("staging-default", "apip-test-staging", nil),
	}

	steps, ctx, _, _ := promotionChainStub(t, paths, gateways)
	require.ErrorIs(t, steps.findPromotionChain(ctx, 2), godog.ErrSkip, "qa is another console's environment, so development has no owned next stage")
	require.ErrorIs(t, steps.findPromotionChain(ctx, 3), godog.ErrSkip)

	steps, ctx, _, _ = promotionChainStubOf(t, "release", paths, gateways)
	require.ErrorIs(t, steps.findPromotionChain(ctx, 2), godog.ErrSkip, "a pipeline other consoles share is not the suite's to use")
}

func TestSelectOtherGatewayEnvironmentPassesOverTheActiveProductionAndSyntheticOnes(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	environments := []map[string]any{
		{"name": "development"},
		{"name": "production", "isProduction": true},
		{"name": "e-abcdefg2-1"},
		{"name": "qa"},
		{"name": "apip-test-environment"},
		{"name": "apip-test-s1"},
	}
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /environments":
			writeJSON(w, http.StatusOK, map[string]any{"list": environments})
		case "POST /managed-gateways":
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(handleRefusal(body["environment"].(string))))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	})
	require.ErrorContains(t, steps.selectOtherGatewayEnvironment(ctx), "does not report its environment")
	local.Set(keyGatewayEnv, "development")
	require.NoError(t, steps.selectOtherGatewayEnvironment(ctx))
	require.Equal(t, "apip-test-s1", optionalValue(ctx, keyEnvironmentName),
		"qa belongs to other consoles and apip-test-environment leaves no room for a gateway name")

	environments = environments[:4]
	require.ErrorContains(t, steps.selectOtherGatewayEnvironment(ctx), `besides "development"`)
}

func configurationBody() map[string]any {
	return map[string]any{
		"id": "dev-gw", "name": "gw", "environment": "dev",
		"values": map[string]any{"gateway.config.controller.logging.level": "debug"},
		"editable": []any{
			map[string]any{"path": "gateway.config.controller.logging.level", "type": "enum", "values": []any{"debug", "info"}},
			map[string]any{"path": "gateway.controller.deployment.replicaCount", "type": "integer", "min": "1", "max": "5"},
			map[string]any{"path": "gateway.controller.deployment.resources.requests.cpu", "type": "quantity", "min": "50m", "max": "4"},
			map[string]any{"path": "gateway.controller.deployment.resources.limits.cpu", "type": "quantity", "min": "50m", "max": "4"},
			map[string]any{"path": "gateway.config.router.access_logs.enabled", "type": "boolean"},
			map[string]any{"path": "gateway.config.policy_configurations.ratelimit_v1.memory.cleanup_interval", "type": "duration", "min": "30s", "max": "1h"},
			map[string]any{"path": "gateway.config_toml", "type": "string", "max": "8192"},
		},
		"constraints": []any{map[string]any{
			"type": "notGreaterThan", "path": "gateway.controller.deployment.resources.requests.cpu",
			"than": "gateway.controller.deployment.resources.limits.cpu",
		}},
		"status": map[string]any{"phase": "healthy", "lastTransitionTime": "2026-09-03T08:12:34Z"},
	}
}

// dataPlaneSteps returns steps whose data-plane requests may go to the given local server.
func dataPlaneSteps(t *testing.T, controlPlane http.HandlerFunc) (*Steps, context.Context, *tcontext.Local) {
	t.Helper()
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	steps, ctx, local, _ := cloudSteps(t, controlPlane)
	steps.dataPlaneURLResolver = func(_ context.Context, target string) (string, error) { return target, nil }
	return steps, ctx, local
}

// secretStub records the multipart secrets requests it receives and answers like the platform.
type secretStub struct {
	mu     sync.Mutex
	method string
	path   string
	fields map[string]string
}

func (c *secretStub) record(t *testing.T, r *http.Request) {
	t.Helper()
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	require.NoError(t, err)
	require.Equal(t, "multipart/form-data", mediaType)
	reader := multipart.NewReader(r.Body, params["boundary"])
	fields := map[string]string{}
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		raw, err := io.ReadAll(part)
		require.NoError(t, err)
		fields[part.FormName()] = string(raw)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.method, c.path, c.fields = r.Method, r.URL.Path, fields
}

func stagesStub(t *testing.T, stages string) (*Steps, context.Context, *tcontext.Local) {
	t.Helper()
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/projects/syn-project-1/apis/syn-api-1/deployments", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(stages))
	})
	local.Set(keyProjectID, "syn-project-1")
	local.Set(keyAPIID, "syn-api-1")
	local.Set(keyPipelineEnvironments, "dev,env-1,env-2")
	local.Set(numberedKey(keyPipelineGatewayPrefix, 1), "gw-dev")
	local.Set(numberedKey(keyPipelineGatewayPrefix, 2), "gw-1")
	return steps, ctx, local
}

const promotionStages = `{"list":[
	{"environment":"dev","gateways":[{"gatewayId":"gw-dev","status":"DEPLOYED","buildId":"2026-01-31-1"}]},
	{"environment":"env-1","gateways":[{"gatewayId":"gw-1","status":"NOT_DEPLOYED"}]},
	{"environment":"env-2","gateways":[]}]}`

func TestTestbenchURLAcceptsALocalTestbenchOnlyWhenTheLocalDataPlaneIsOn(t *testing.T) {
	const env = "CLOUD_IT_TEST_TESTBENCH_URL"
	local := "http://development-wso2cloud.openchoreoapis.localhost:19080/apip-testbench-mocks/backend/"
	// The caller's shell may have the local data plane on; the refusals below need it off.
	t.Setenv(cloudLocalDataPlaneEnv, "false")
	t.Setenv(env, "")

	got, err := testbenchURL(env, "https://testbench.example.com/mocks/backend/")
	require.NoError(t, err)
	require.Equal(t, "https://testbench.example.com/mocks/backend", got, "the default, without a trailing slash")

	for _, value := range []string{local, "http://testbench.example.com/backend", "ftp://x.localhost/b", "https://", " ",
		"https://testbench.example.com/backend?x=1", "https://testbench.example.com/backend#top", "https://testbench.example.com/backend?"} {
		t.Setenv(env, value)
		if strings.TrimSpace(value) == "" {
			got, err := testbenchURL(env, "https://testbench.example.com/backend")
			require.NoError(t, err, "a blank value falls back to the default")
			require.Equal(t, "https://testbench.example.com/backend", got)
			continue
		}
		_, err := testbenchURL(env, "https://testbench.example.com/backend")
		require.ErrorContains(t, err, env, value)
	}

	t.Setenv(cloudLocalDataPlaneEnv, "true")
	t.Setenv(env, local)
	got, err = testbenchURL(env, "")
	require.NoError(t, err)
	require.Equal(t, strings.TrimSuffix(local, "/"), got)
	for _, value := range []string{"http://testbench.example.com/backend", "http://127.0.0.1:19080/backend",
		"http://user:pass@x.localhost/backend", "ftp://x.localhost/backend"} {
		t.Setenv(env, value)
		_, err := testbenchURL(env, "")
		require.Error(t, err, "only a named .localhost host over http(s) is widened: %s", value)
	}
	t.Setenv(env, "https://testbench.example.com/backend")
	_, err = testbenchURL(env, "")
	require.NoError(t, err, "https stays accepted")
}

func TestResolveCloudDataPlaneURLApprovesLocalhostOnlyWhenEnabled(t *testing.T) {
	local := []string{
		"http://gw-development.openchoreoapis.localhost:19080/api",
		"https://gw-development.openchoreoapis.localhost:19443/api",
		"http://gw.localhost/api",
	}
	t.Run("off by default", func(t *testing.T) {
		for _, target := range local {
			_, err := resolveCloudDataPlaneURL(context.Background(), target)
			require.Error(t, err, target)
		}
	})
	t.Run("a false value leaves it off", func(t *testing.T) {
		t.Setenv(cloudLocalDataPlaneEnv, "false")
		_, err := resolveCloudDataPlaneURL(context.Background(), local[0])
		require.Error(t, err)
	})
	t.Run("on approves named localhost hosts", func(t *testing.T) {
		t.Setenv(cloudLocalDataPlaneEnv, "true")
		for _, target := range local {
			got, err := resolveCloudDataPlaneURL(context.Background(), target)
			require.NoError(t, err, target)
			require.Equal(t, target, got)
		}
	})
	t.Run("a local URL without a port goes to the configured data-plane port", func(t *testing.T) {
		t.Setenv(cloudLocalDataPlaneEnv, "true")
		t.Setenv(cloudLocalDataPlanePortEnv, "19080")
		got, err := resolveCloudDataPlaneURL(context.Background(), "https://abc-gw-p1.gateway.openchoreoapis.localhost/api")
		require.NoError(t, err)
		require.Equal(t, "http://abc-gw-p1.gateway.openchoreoapis.localhost:19080/api", got)
		got, err = resolveCloudDataPlaneURL(context.Background(), local[1])
		require.NoError(t, err)
		require.Equal(t, local[1], got, "a URL that names its port is left alone")
		t.Setenv(cloudLocalDataPlanePortEnv, "not-a-port")
		got, err = resolveCloudDataPlaneURL(context.Background(), local[2])
		require.NoError(t, err)
		require.Equal(t, local[2], got, "an invalid port is ignored")
	})
	t.Run("on widens nothing else", func(t *testing.T) {
		t.Setenv(cloudDataPlaneDomainsEnv, "")
		t.Setenv(cloudLocalDataPlaneEnv, "true")
		for _, target := range []string{
			"http://127.0.0.1:19080/api", "http://[::1]:19080/api", "http://localhost:19080/api",
			"http://gateway.example.com/api", "http://gw.localhost.evil.example/api",
			"http://user:password@gw.localhost/api", "ftp://gw.localhost/api", "gw.localhost/api",
			"http://synthetic-wso2cloud.gateway.development.example/api",
		} {
			_, err := resolveCloudDataPlaneURL(context.Background(), target)
			require.Error(t, err, target)
		}
		_, err := resolveCloudDataPlaneURL(context.Background(), "https://synthetic-wso2cloud.gateway.wso2.com/api")
		require.NoError(t, err, "the cloud hosts stay approved")
	})
}

// starterPlatform is a fake organisation for the starter: a default project bound to a pipeline,
// a list of managed gateways, and a record of the gateways it was asked to create.
type starterPlatform struct {
	mu        sync.Mutex
	paths     []promotionPath
	gateways  []map[string]any
	created   []map[string]any
	createAs  int
	polls     int
	activeAt  int
	failsWith string
	// absent makes a gateway lookup answer 404, as when a refused create left nothing behind.
	absent bool

	// portals are the managed API Portals the organisation holds; the zero value is an
	// organisation with one active portal, so tests of the gateway need not mention portals.
	portals        []map[string]any
	noPortals      bool
	createdPortals []map[string]any
	portalCreateAs int
	portalPolls    int
	portalActiveAt int
	portalFails    bool
	// portalAbsent makes a portal lookup answer 404, as when a refused create left nothing behind.
	portalAbsent bool

	// noProjectOne and noProjectTwo make that project of the suite answer 404; noPipelineBinding
	// makes project one's deployment pipeline answer 404.
	noProjectOne      bool
	noProjectTwo      bool
	noPipelineBinding bool
	// projectCreate is the status a request to create a project is answered with; zero creates it.
	// createdProjects are the handles of the projects the starter created.
	projectCreate   int
	createdProjects []string
	// environments are what GET /environments lists.
	environments []map[string]any
	// paths are the promotion paths of project one's pipeline, and pipelinePaths those of project
	// two's.
	pipelinePaths []promotionPath
	// gatewayPipelineName and pipelineName are the names of those pipelines; empty means
	// "apip-test-pipeline-1" and "apip-test-pipeline-2".
	gatewayPipelineName string
	pipelineName        string
	// pipelinesAnswer, when set, is the status the pipeline list answers with instead of the list.
	pipelinesAnswer int
	// deleted records the gateways and portals the starter was asked to remove.
	deleted []string
	// requests counts every request the organisation answered; gatewayLists those that listed the
	// managed gateways.
	requests     int
	gatewayLists int
}

// handleRefusal is the platform's refusal of a handle that is too long for an environment: the
// limit is 37 minus twice the environment name's length, and at least 1.
func handleRefusal(environment string) string {
	budget := max(37-2*len(environment), 1)
	return fmt.Sprintf(`{"code":"invalid_request","message":"The gateway name is too long for the %q environment: its handle %q must be %d characters or fewer."}`,
		environment, strings.Repeat("a", handleProbeLength), budget)
}

// boundPipelineName is the name the fake lists project two's pipeline under.
func (p *starterPlatform) boundPipelineName() string {
	if p.pipelineName != "" {
		return p.pipelineName
	}
	return "apip-test-pipeline-2"
}

// gatewayPipeline is the name the fake lists project one's pipeline under.
func (p *starterPlatform) gatewayPipeline() string {
	if p.gatewayPipelineName != "" {
		return p.gatewayPipelineName
	}
	return "apip-test-pipeline-1"
}

func (p *starterPlatform) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		require.Equal(t, "Bearer console-token", r.Header.Get("Authorization"))
		p.requests++
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/projects":
			var request map[string]string
			require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
			if p.projectCreate != 0 {
				w.WriteHeader(p.projectCreate)
				_, _ = w.Write([]byte(`{"code":"refused","message":"the project was not created"}`))
				return
			}
			p.createdProjects = append(p.createdProjects, request["id"])
			p.noProjectOne = p.noProjectOne && request["id"] != projectOne
			p.noProjectTwo = p.noProjectTwo && request["id"] != projectTwo
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": request["id"]})
		case r.Method == http.MethodGet && r.URL.Path == "/projects/"+projectOne && p.noProjectOne:
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodGet && r.URL.Path == "/projects/"+projectOne:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": projectOne})
		case r.Method == http.MethodGet && r.URL.Path == "/projects/"+projectTwo && p.noProjectTwo:
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodGet && r.URL.Path == "/projects/"+projectTwo:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": projectTwo})
		case r.Method == http.MethodGet && r.URL.Path == "/projects/"+projectTwo+"/deployment-pipeline":
			_ = json.NewEncoder(w).Encode(map[string]any{"pipeline": p.boundPipelineName()})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/projects/") && strings.Count(r.URL.Path, "/") == 2:
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodGet && r.URL.Path == "/environments":
			environments := p.environments
			if environments == nil {
				environments = []map[string]any{}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"list": environments})
		case r.Method == http.MethodDelete:
			p.deleted = append(p.deleted, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/projects/"+projectOne+"/deployment-pipeline" && p.noPipelineBinding:
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodGet && r.URL.Path == "/projects/"+projectOne+"/deployment-pipeline":
			_ = json.NewEncoder(w).Encode(map[string]any{"pipeline": p.gatewayPipeline()})
		case r.Method == http.MethodGet && r.URL.Path == "/pipelines" && p.pipelinesAnswer != 0:
			w.WriteHeader(p.pipelinesAnswer)
		case r.Method == http.MethodGet && r.URL.Path == "/pipelines":
			_ = json.NewEncoder(w).Encode(map[string]any{"list": []map[string]any{
				{"name": "other", "promotionPaths": []promotionPath{{SourceEnvironment: "elsewhere"}}},
				{"name": p.gatewayPipeline(), "promotionPaths": p.paths},
				{"name": p.boundPipelineName(), "promotionPaths": p.pipelinePaths},
			}})
		case r.Method == http.MethodGet && r.URL.Path == "/managed-gateways":
			p.gatewayLists++
			if kind := r.URL.Query().Get("functionalityType"); kind != "" {
				require.Equal(t, regularGatewayKind, kind)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"list": p.gateways})
		case r.Method == http.MethodPost && r.URL.Path == "/managed-gateways":
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			if handle, _ := body["handle"].(string); len(handle) == handleProbeLength {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(handleRefusal(body["environment"].(string))))
				return
			}
			p.created = append(p.created, body)
			if p.createAs != 0 {
				w.WriteHeader(p.createAs)
				_, _ = w.Write([]byte(`{"error":"conflict"}`))
				return
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": expectedGatewayID(body["environment"].(string), body["displayName"].(string), ""), "status": "PROVISIONING"})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/managed-gateways/") && p.absent:
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/managed-gateways/"):
			p.polls++
			status := "PROVISIONING"
			if p.polls >= p.activeAt {
				status = "ACTIVE"
			}
			answer := map[string]any{"id": strings.TrimPrefix(r.URL.Path, "/managed-gateways/"), "status": status}
			if p.failsWith != "" {
				answer["status"], answer["statusReason"] = "FAILED", p.failsWith
			}
			_ = json.NewEncoder(w).Encode(answer)
		case r.Method == http.MethodGet && r.URL.Path == "/managed-api-portals":
			portals := p.portals
			if portals == nil && !p.noPortals {
				portals = []map[string]any{{"id": "existing-portal", "status": "active"}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"list": portals})
		case r.Method == http.MethodPost && r.URL.Path == "/managed-api-portals":
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			p.createdPortals = append(p.createdPortals, body)
			if p.portalCreateAs != 0 {
				w.WriteHeader(p.portalCreateAs)
				_, _ = w.Write([]byte(`{"error":"conflict"}`))
				return
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": body["handle"], "status": "pending"})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/managed-api-portals/") && p.portalAbsent:
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/managed-api-portals/"):
			p.portalPolls++
			status := "pending"
			if p.portalPolls >= p.portalActiveAt {
				status = "active"
			}
			if p.portalFails {
				status = "failed"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": strings.TrimPrefix(r.URL.Path, "/managed-api-portals/"), "status": status})
		case r.Method == http.MethodGet && slices.Contains([]string{"/projects", "/environments", "/secrets", "/service-accounts", "/rest-apis", "/graphql-apis", "/subscription-plans", "/self-hosted-gateways", "/gateway-custom-policies"}, r.URL.Path):
			// What the finalizer reads: this organisation holds none of it.
			_ = json.NewEncoder(w).Encode(map[string]any{"list": []map[string]any{}})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotImplemented)
		}
	}
}

func (p *starterPlatform) api(t *testing.T) organisationAPI {
	server := httptest.NewServer(p.handler(t))
	t.Cleanup(server.Close)
	return organisationAPI{client: httpx.NewClient(httpx.Options{Timeout: 5 * time.Second}), base: server.URL, token: "console-token", pollInterval: retry.BaseInterval}
}

// testDefaultGateway is the display name a starter with the suffix "abcde234" gives its gateway.
const testDefaultGateway = defaultGatewayDisplayName + "-abcde234"

func ensureForTest(t *testing.T, platform *starterPlatform) (gatewayOutcome, error) {
	return ensureDefaultGateway(context.Background(), platform.api(t), testDefaultGateway, projectOne, slog.Default())
}

func developmentPipeline() []promotionPath {
	return []promotionPath{{SourceEnvironment: "development", TargetEnvironments: []string{"production"}}}
}

func TestEnsureDefaultGatewayLeavesAnActiveGatewayAlone(t *testing.T) {
	t.Setenv(cloudGatewayPinEnv, "")
	platform := &starterPlatform{paths: developmentPipeline(), gateways: []map[string]any{
		{"id": "ai-gw", "functionalityType": "ai", "environment": "development", "status": "ACTIVE", "isActive": true},
		{"id": "sgw", "displayName": "sgw-abcde234-1", "environment": "development", "status": "ACTIVE", "isActive": true},
		{"id": "elsewhere-gw", "environment": "elsewhere", "status": "ACTIVE", "isActive": true},
		{"id": "development-default", "environment": "development", "status": "ACTIVE", "isActive": true},
	}}
	outcome, err := ensureForTest(t, platform)
	require.NoError(t, err)
	require.Equal(t, gatewayOutcome{ID: "development-default", Environment: "development"}, outcome, "an existing gateway is used, not created")
	require.Empty(t, platform.created)
}

func TestEnsureDefaultGatewayCreatesOneWhenNoneIsUsable(t *testing.T) {
	t.Setenv(cloudGatewayPinEnv, "")
	platform := &starterPlatform{paths: developmentPipeline(), activeAt: 2, gateways: []map[string]any{
		{"id": "sgw", "displayName": "sgw-abcde234-1", "environment": "development", "status": "ACTIVE", "isActive": true},
		{"id": "stopped", "environment": "development", "status": "DISCONNECTED", "isActive": false},
	}}
	outcome, err := ensureForTest(t, platform)
	require.NoError(t, err)
	require.Equal(t, gatewayOutcome{ID: "development-" + testDefaultGateway, Environment: "development", Created: true}, outcome)
	require.Len(t, platform.created, 1)
	require.Equal(t, map[string]any{
		"displayName": testDefaultGateway, "environment": "development", "functionalityType": regularGatewayKind,
		"description": platform.created[0]["description"],
	}, platform.created[0])
	require.False(t, notSyntheticGatewayRejects(testDefaultGateway), "the scenarios must be able to choose the default gateway")
	require.GreaterOrEqual(t, platform.polls, 2, "it waits for the gateway to become active")
}

func notSyntheticGatewayRejects(displayName string) bool {
	return notSyntheticGateway(map[string]any{"displayName": displayName}) != ""
}

func TestEnsureDefaultGatewayWaitsForAGatewayThatIsBeingBuilt(t *testing.T) {
	t.Setenv(cloudGatewayPinEnv, "")
	platform := &starterPlatform{paths: developmentPipeline(), activeAt: 2, gateways: []map[string]any{
		{"id": "development-" + testDefaultGateway, "environment": "development", "status": "PROVISIONING"},
	}}
	_, err := ensureForTest(t, platform)
	require.NoError(t, err)
	require.Empty(t, platform.created, "a gateway that is being built is not asked for again")
}

func TestEnsureDefaultGatewayReportsAFailedGateway(t *testing.T) {
	t.Setenv(cloudGatewayPinEnv, "")
	platform := &starterPlatform{paths: developmentPipeline(), failsWith: "no capacity"}
	_, err := ensureForTest(t, platform)
	require.ErrorContains(t, err, "no capacity")
	require.ErrorContains(t, err, "development-"+testDefaultGateway)
}

func TestEnsureDefaultGatewayWaitsForTheGatewayAConflictNames(t *testing.T) {
	t.Setenv(cloudGatewayPinEnv, "")
	platform := &starterPlatform{paths: developmentPipeline(), createAs: http.StatusConflict}
	_, err := ensureForTest(t, platform)
	require.NoError(t, err)
	require.Len(t, platform.created, 1)
}

func TestEnsureDefaultGatewayRefusesOtherAnswers(t *testing.T) {
	t.Setenv(cloudGatewayPinEnv, "")
	platform := &starterPlatform{paths: developmentPipeline(), createAs: http.StatusForbidden}
	_, err := ensureForTest(t, platform)
	require.ErrorContains(t, err, "creating the default gateway")
	require.ErrorIs(t, err, errUnavailable, "a platform that refuses the token cannot be asked to build a gateway")

	platform = &starterPlatform{paths: developmentPipeline(), createAs: http.StatusInternalServerError}
	_, err = ensureForTest(t, platform)
	require.ErrorContains(t, err, "creating the default gateway")
	require.NotErrorIs(t, err, errUnavailable, "a gateway the platform failed to create is a failure")
}

func TestEnsureDefaultGatewayNeverCreatesTheGatewayAPinNames(t *testing.T) {
	t.Setenv(cloudGatewayPinEnv, "wanted")
	platform := &starterPlatform{paths: developmentPipeline(), gateways: []map[string]any{
		{"id": "other", "environment": "development", "status": "ACTIVE", "isActive": true},
	}}
	_, err := ensureForTest(t, platform)
	require.ErrorContains(t, err, cloudGatewayPinEnv)
	require.NotErrorIs(t, err, errUnavailable, "a pinned gateway the organisation lacks fails the run")
	require.Empty(t, platform.created)

	platform.gateways = append(platform.gateways, map[string]any{"id": "wanted", "environment": "development", "status": "ACTIVE", "isActive": true})
	outcome, err := ensureForTest(t, platform)
	require.NoError(t, err)
	require.Equal(t, gatewayOutcome{ID: "wanted", Environment: "development"}, outcome)
}

func TestEnsureDefaultGatewayUsesOnlyAGatewayOfAnEntryEnvironment(t *testing.T) {
	t.Setenv(cloudGatewayPinEnv, "")
	paths := []promotionPath{{SourceEnvironment: "development", TargetEnvironments: []string{"apip-test-e1"}}}
	targetGateway := map[string]any{"id": "apip-test-e1-default", "environment": "apip-test-e1", "status": "ACTIVE", "isActive": true}

	platform := &starterPlatform{paths: paths, gateways: []map[string]any{
		targetGateway,
		{"id": "development-default", "environment": "development", "status": "ACTIVE", "isActive": true},
	}}
	outcome, err := ensureForTest(t, platform)
	require.NoError(t, err)
	require.Equal(t, gatewayOutcome{ID: "development-default", Environment: "development"}, outcome,
		"a gateway of a promotion target is passed over even when it is listed first")
	require.Empty(t, platform.created)

	platform = &starterPlatform{paths: paths, activeAt: 2, gateways: []map[string]any{targetGateway}}
	outcome, err = ensureForTest(t, platform)
	require.NoError(t, err)
	require.Equal(t, gatewayOutcome{ID: "development-" + testDefaultGateway, Environment: "development", Created: true}, outcome,
		"with no gateway in the entry environment, one is created there")
}

func TestEnsureDefaultGatewayRefusesAPinnedGatewayOfAPromotionTarget(t *testing.T) {
	t.Setenv(cloudGatewayPinEnv, "apip-test-e1-default")
	platform := &starterPlatform{
		paths: []promotionPath{{SourceEnvironment: "development", TargetEnvironments: []string{"apip-test-e1"}}},
		gateways: []map[string]any{
			{"id": "apip-test-e1-default", "environment": "apip-test-e1", "status": "ACTIVE", "isActive": true},
		},
	}
	_, err := ensureForTest(t, platform)
	require.ErrorContains(t, err, "not an active regular gateway in an entry environment")
	require.NotErrorIs(t, err, errUnavailable, "a pinned gateway the platform cannot deploy to fails the run")
	require.Empty(t, platform.created)
}

func TestEnsureDefaultGatewayNeedsAPipeline(t *testing.T) {
	t.Setenv(cloudGatewayPinEnv, "")
	platform := &starterPlatform{}
	_, err := ensureForTest(t, platform)
	require.ErrorContains(t, err, "no environment")
	require.NotErrorIs(t, err, errUnavailable, "a pipeline with no stage to build in fails the run: the starter cannot fix it")
}

func TestDefaultGatewayEnvironmentPrefersDevelopmentThenTheFirstStage(t *testing.T) {
	for name, tc := range map[string]struct {
		paths []promotionPath
		want  string
		fails bool
	}{
		"development is reached": {developmentPipeline(), "development", false},
		"development is a target": {[]promotionPath{{SourceEnvironment: "dev-a", TargetEnvironments: []string{"development"}}},
			"dev-a", false},
		"development is between two stages": {[]promotionPath{
			{SourceEnvironment: "build", TargetEnvironments: []string{"development"}},
			{SourceEnvironment: "development", TargetEnvironments: []string{"prod"}},
		}, "build", false},
		"development is one of several entries": {[]promotionPath{
			{SourceEnvironment: "alpha", TargetEnvironments: []string{"prod"}},
			{SourceEnvironment: "development", TargetEnvironments: []string{"prod"}},
		}, "development", false},
		"the first stage in name order": {[]promotionPath{
			{SourceEnvironment: "zeta", TargetEnvironments: []string{"prod"}},
			{SourceEnvironment: "alpha", TargetEnvironments: []string{"prod"}},
		}, "alpha", false},
		"a stage that is a target of another is not first": {[]promotionPath{
			{SourceEnvironment: "qa", TargetEnvironments: []string{"prod"}},
			{SourceEnvironment: "build", TargetEnvironments: []string{"qa"}},
		}, "build", false},
		"no paths":       {nil, "", true},
		"a blank source": {[]promotionPath{{TargetEnvironments: []string{"prod"}}}, "", true},
		"a cycle":        {[]promotionPath{{SourceEnvironment: "a", TargetEnvironments: []string{"b"}}, {SourceEnvironment: "b", TargetEnvironments: []string{"a"}}}, "", true},
	} {
		got, err := defaultGatewayEnvironment(tc.paths)
		if tc.fails {
			require.Error(t, err, name)
			continue
		}
		require.NoError(t, err, name)
		require.Equal(t, tc.want, got, name)
	}
}

func TestStarterStartNeedsTheConsoleToken(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "")
	topo := cloudAPIStub(t, func(http.ResponseWriter, *http.Request) {})
	starter, err := NewStarter()
	require.NoError(t, err)
	require.ErrorContains(t, starter.Start(context.Background(), topo), cloudConsoleAccessTokenEnv)
}

func TestStarterSharesAPreconditionAcrossScenarios(t *testing.T) {
	platform := &starterPlatform{paths: developmentPipeline(), gateways: activeGatewayList()}
	starter := starterAgainst(t, platform)

	require.NoError(t, starter.checkScenario(context.Background(), "first", []precondition{gatewayOne}))
	require.NoError(t, starter.checkScenario(context.Background(), "second", []precondition{gatewayOne}))

	require.Equal(t, 1, platform.gatewayLists, "the second scenario shares the first one's check")
}

func TestFinalizerRemovesTheStartersGatewayAfterTheRunnersGateways(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	stub := newLeftoverStub()
	stub.lists["/managed-gateways"] = []map[string]any{
		{"id": "development-" + testDefaultGateway, "displayName": testDefaultGateway, "environment": "development"},
		{"id": "development-syn-gw-abcde234-1", "environment": "development"},
		{"id": "development-" + defaultGatewayDisplayName + "-zzzzz222", "displayName": defaultGatewayDisplayName + "-zzzzz222"},
		{"id": "development-default", "environment": "development"},
	}
	topo := cloudAPIStub(t, stub.handler)
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)

	finalizer := NewFinalizer()
	finalizer.Watch(base, "abcde234")

	removed, err := finalizer.Finalize(context.Background())
	require.NoError(t, err)
	var gateways []string
	for _, resource := range removed {
		if strings.HasPrefix(resource, "/managed-gateways/") {
			gateways = append(gateways, resource)
		}
	}
	require.Equal(t, []string{
		"/managed-gateways/development-syn-gw-abcde234-1",
		"/managed-gateways/development-" + testDefaultGateway,
	}, gateways, "the starter's gateway goes last, and another run's default gateway stays")
}

func TestStaleSuiteGatewayIsOnlyAnOldGatewayAScenarioRequested(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	old := now.Add(-3 * time.Hour).Format(time.RFC3339Nano)
	gateway := func(extra map[string]any) map[string]any {
		item := map[string]any{"id": "development-sg-abcde234-2", "displayName": "sg-abcde234-2",
			"description": scenarioGatewayDescription, "createdAt": old, "status": "ACTIVE"}
		for key, value := range extra {
			item[key] = value
		}
		return item
	}
	require.True(t, staleSuiteGateway(gateway(nil), now))
	require.True(t, staleSuiteGateway(gateway(map[string]any{"id": "development-sg-abcde2", "displayName": "sg-abcde234-12"}), now),
		"a handle cut to its limit is matched by the display name it was cut from")
	for name, extra := range map[string]map[string]any{
		"another description":      {"description": "Production edge gateway"},
		"no description":           {"description": nil},
		"younger than the limit":   {"createdAt": now.Add(-30 * time.Minute).Format(time.RFC3339Nano)},
		"no creation time":         {"createdAt": nil},
		"being deleted":            {"status": "DELETING"},
		"an environment's default": {"isDefault": true},
		"a monitor's gateway":      {"id": "development-syn-gw-ogq5fh", "displayName": "syn-gw-ogq5fh"},
		"the starter's gateway":    {"id": "development-" + defaultGatewayDisplayName + "-abcde234", "displayName": defaultGatewayDisplayName + "-abcde234"},
		"a name that only ends sg": {"id": "development-edge-sg", "displayName": "edge-sg"},
	} {
		require.False(t, staleSuiteGateway(gateway(extra), now), name)
	}
}

func TestStaleSuiteAPIIsOnlyAnOldAPIAScenarioCreated(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	old := now.Add(-3 * time.Hour).Format(time.RFC3339Nano)
	api := func(extra map[string]any) map[string]any {
		item := map[string]any{"id": "syn-api-abcde234-4", "createdAt": old}
		for key, value := range extra {
			item[key] = value
		}
		return item
	}
	require.True(t, staleSuiteAPI(api(nil), now))
	require.True(t, staleSuiteAPI(api(map[string]any{"id": "syn-graphql-abcde234-102"}), now))
	at := func(age time.Duration) map[string]any {
		return api(map[string]any{"createdAt": now.Add(-age).Format(time.RFC3339Nano)})
	}
	require.False(t, staleSuiteAPI(at(staleAPIAge-time.Nanosecond), now), "just younger than the limit stays")
	require.True(t, staleSuiteAPI(at(staleAPIAge), now), "exactly at the limit goes")
	require.True(t, staleSuiteAPI(at(staleAPIAge+time.Nanosecond), now), "just older than the limit goes")
	for name, extra := range map[string]map[string]any{
		"an API the organisation owns": {"id": "ops-api"},
		"a name with no counter":       {"id": "syn-api-abcde234"},
		"a suffix of another shape":    {"id": "syn-api-abcde-4"},
		"another resource's base":      {"id": "syn-portal-abcde234-4"},
		"younger than the limit":       {"createdAt": now.Add(-30 * time.Minute).Format(time.RFC3339Nano)},
		"no creation time":             {"createdAt": nil},
		"an unreadable creation time":  {"createdAt": "yesterday"},
	} {
		require.False(t, staleSuiteAPI(api(extra), now), name)
	}
}

func TestSweepStaleAPIsRemovesWhatEarlierRunsLeftInTheSuiteProjects(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	now := time.Now()
	old, recent := now.Add(-3*time.Hour).Format(time.RFC3339Nano), now.Add(-10*time.Minute).Format(time.RFC3339Nano)
	stub := newLeftoverStub()
	stub.lists["/projects"] = []map[string]any{{"id": projectOne}, {"id": "syn-project-zzzzz222-2"}, {"id": projectTwo}}
	stub.lists["/rest-apis?projectId="+projectOne] = []map[string]any{
		{"id": "syn-api-zzzzz222-1", "createdAt": old},
		{"id": "syn-api-yyyyy333-4", "createdAt": recent},
		{"id": "ops-api", "createdAt": old},
	}
	stub.lists["/rest-apis?projectId=syn-project-zzzzz222-2"] = []map[string]any{{"id": "syn-api-zzzzz222-7", "createdAt": old}}
	stub.lists["/rest-apis?projectId="+projectTwo] = []map[string]any{{"id": "syn-api-xxxxx444-9", "createdAt": old}}
	stub.lists["/graphql-apis?projectId="+projectOne] = []map[string]any{{"id": "syn-graphql-zzzzz222-3", "createdAt": old}}
	stub.lists["/graphql-apis?projectId="+projectTwo] = nil
	topo := cloudAPIStub(t, stub.handler)
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)

	finalizer := NewFinalizer()
	removed, err := finalizer.SweepStaleAPIs(context.Background(), now)
	require.NoError(t, err)
	require.Empty(t, removed, "a finalizer that saw no runner talks to no platform")

	finalizer.Watch(base, "abcde234")
	removed, err = finalizer.SweepStaleAPIs(context.Background(), now)
	require.NoError(t, err)
	require.Equal(t, []string{
		"/rest-apis/syn-api-zzzzz222-1",
		"/rest-apis/syn-api-xxxxx444-9",
		"/graphql-apis/syn-graphql-zzzzz222-3",
	}, removed, "only old APIs a scenario created in the suite's projects go; a running run's, the organisation's and those in a run's own project stay")
}

// staleAPIStub serves two old scenario APIs in the first suite project, the first of them listed
// in the active ops portal, and one inactive portal.
func staleAPIStub(t *testing.T) (*leftoverStub, string, time.Time) {
	t.Helper()
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	previous := staleAPIDeleteTimeout
	staleAPIDeleteTimeout = 200 * time.Millisecond
	t.Cleanup(func() { staleAPIDeleteTimeout = previous })
	now := time.Now()
	old := now.Add(-3 * time.Hour).Format(time.RFC3339Nano)
	stub := newLeftoverStub()
	stub.lists["/projects"] = []map[string]any{{"id": projectOne}, {"id": projectTwo}}
	stub.lists["/managed-api-portals"] = []map[string]any{
		{"id": "ops-portal", "status": "active"},
		{"id": "syn-portal-zzzzz222-1", "status": "pending"},
	}
	stub.lists["/rest-apis?projectId="+projectOne] = []map[string]any{
		{"id": "syn-api-zzzzz222-1", "createdAt": old},
		{"id": "syn-api-zzzzz222-2", "createdAt": old},
	}
	stub.lists["/rest-apis?projectId="+projectTwo] = nil
	stub.lists["/graphql-apis?projectId="+projectOne] = nil
	stub.lists["/graphql-apis?projectId="+projectTwo] = nil
	stub.published = map[string]bool{"/api-portals/ops-portal/apis/rest-api/syn-api-zzzzz222-1/publication": true}
	topo := cloudAPIStub(t, stub.handler)
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)
	return stub, base, now
}

func TestSweepStaleAPIsUnpublishesAnAPIBeforeDeletingIt(t *testing.T) {
	stub, base, now := staleAPIStub(t)
	finalizer := NewFinalizer()
	finalizer.Watch(base, "abcde234")
	removed, err := finalizer.SweepStaleAPIs(context.Background(), now)
	require.NoError(t, err)
	require.Equal(t, []string{"/rest-apis/syn-api-zzzzz222-1", "/rest-apis/syn-api-zzzzz222-2"}, removed)
	require.Equal(t, []string{
		"api-portals/ops-portal/apis/rest-api/syn-api-zzzzz222-1/unpublish",
		"rest-apis/syn-api-zzzzz222-1",
		"rest-apis/syn-api-zzzzz222-2",
	}, stub.deleted, "a listing goes before its API, so no listing is left without one")
}

func TestSweepStaleAPIsGoesOnPastAFailedDelete(t *testing.T) {
	stub, base, now := staleAPIStub(t)
	stub.published = map[string]bool{}
	stub.failing["/rest-apis/syn-api-zzzzz222-1"] = http.StatusInternalServerError
	finalizer := NewFinalizer()
	finalizer.Watch(base, "abcde234")
	removed, err := finalizer.SweepStaleAPIs(context.Background(), now)
	require.ErrorContains(t, err, "syn-api-zzzzz222-1")
	require.Equal(t, []string{"/rest-apis/syn-api-zzzzz222-2"}, removed, "the API after the refused one still goes")
	require.Equal(t, []string{"rest-apis/syn-api-zzzzz222-2"}, stub.deleted)
}

func TestSweepStaleAPIsKeepsAnAPIItCouldNotUnpublish(t *testing.T) {
	stub, base, now := staleAPIStub(t)
	stub.failing["/api-portals/ops-portal/apis/rest-api/syn-api-zzzzz222-1/unpublish"] = http.StatusBadGateway
	finalizer := NewFinalizer()
	finalizer.Watch(base, "abcde234")
	removed, err := finalizer.SweepStaleAPIs(context.Background(), now)
	require.ErrorContains(t, err, "keeping /rest-apis/syn-api-zzzzz222-1")
	require.Equal(t, []string{"/rest-apis/syn-api-zzzzz222-2"}, removed)
	require.NotContains(t, stub.deleted, "rest-apis/syn-api-zzzzz222-1", "an API still listed is not deleted")
}

func TestSweepStaleGatewaysRemovesWhatEarlierRunsLeft(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	now := time.Now()
	old, recent := now.Add(-3*time.Hour).Format(time.RFC3339Nano), now.Add(-10*time.Minute).Format(time.RFC3339Nano)
	stub := newLeftoverStub()
	stub.lists["/managed-gateways"] = []map[string]any{
		{"id": "development-sg-zzzzz222-1", "description": scenarioGatewayDescription, "createdAt": old, "status": "ACTIVE"},
		{"id": "development-sg-yyyyy333-4", "description": scenarioGatewayDescription, "createdAt": recent, "status": "ACTIVE"},
		{"id": "development-default", "description": "default", "createdAt": old, "isDefault": true},
	}
	topo := cloudAPIStub(t, stub.handler)
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)

	finalizer := NewFinalizer()
	removed, err := finalizer.SweepStaleGateways(context.Background(), now)
	require.NoError(t, err)
	require.Empty(t, removed, "a finalizer that saw no runner talks to no platform")

	finalizer.Watch(base, "abcde234")
	removed, err = finalizer.SweepStaleGateways(context.Background(), now)
	require.NoError(t, err)
	require.Equal(t, []string{"/managed-gateways/development-sg-zzzzz222-1"}, removed,
		"only the old gateway a scenario requested goes; a running run's and the default stay")
}

func TestManagedGatewayCleanupWaitsOutAConflict(t *testing.T) {
	gatewayDeleteWait, gatewayDeleteInterval = 2*time.Second, time.Millisecond
	t.Cleanup(func() { gatewayDeleteWait, gatewayDeleteInterval = 3*time.Minute, 10*time.Second })
	answers := []error{&statusError{status: http.StatusConflict}, &statusError{status: http.StatusConflict}, nil}
	calls := 0
	deleter := waitOutConflicts(func(context.Context, cleanup.Resource) error {
		err := answers[calls]
		calls++
		return err
	})
	require.NoError(t, deleter(context.Background(), cleanup.Resource{ID: "development-sg-abcde234-2"}))
	require.Equal(t, 3, calls, "a gateway still being built is deleted once it can be")

	calls = 0
	answers = []error{&statusError{status: http.StatusForbidden, message: "refused"}}
	require.ErrorContains(t, deleter(context.Background(), cleanup.Resource{ID: "x"}), "refused")
	require.Equal(t, 1, calls, "any other refusal fails at once")

	conflicts := 0
	stuck := waitOutConflicts(func(context.Context, cleanup.Resource) error {
		conflicts++
		return &statusError{status: http.StatusConflict}
	})
	gatewayDeleteWait = 50 * time.Millisecond
	require.ErrorContains(t, stuck(context.Background(), cleanup.Resource{ID: "stuck"}), "still refused its delete", "the wait is bounded")
	require.Greater(t, conflicts, 1)
}

func TestStarterChecksNothingUntilAScenarioNeedsIt(t *testing.T) {
	platform := &starterPlatform{paths: developmentPipeline(), gateways: activeGatewayList(), noPortals: true}
	starter := starterAgainst(t, platform)
	require.Zero(t, platform.requests, "starting the run asks the organisation nothing")

	require.NoError(t, starter.checkScenario(context.Background(), "a scenario that needs nothing", nil))
	require.Zero(t, platform.requests)

	require.NoError(t, starter.checkScenario(context.Background(), "a scenario that needs its project", []precondition{projectOneNeed}))
	require.Positive(t, platform.requests)
	require.Zero(t, platform.gatewayLists, "no scenario needed a gateway")
	require.Empty(t, platform.created)
	require.Empty(t, platform.createdPortals, "no scenario needed a portal")
	require.Empty(t, starter.Report())
}

func TestStarterGatewayNameFitsTheHandleLimitOfTheDevelopmentEnvironment(t *testing.T) {
	starter, err := NewStarter()
	require.NoError(t, err)
	const developmentHandleLimit = 15 // the platform allows 37 minus twice the environment name's length
	require.LessOrEqual(t, len(starter.gatewayDisplayName()), developmentHandleLimit)
	require.True(t, isStarterGateway([]string{"development-" + starter.gatewayDisplayName(), starter.gatewayDisplayName()}))
	require.False(t, isStarterGateway([]string{"development-default", "development-syn-gw-abcde234-1", "mydgw-abcde234"}))
}

func TestAGatewayTheOrganisationAlreadyHadIsUsedAndSurvivesTheFinalizer(t *testing.T) {
	platform := &starterPlatform{paths: developmentPipeline(), gateways: []map[string]any{
		{"id": "development-default", "displayName": "default", "environment": "development", "status": "ACTIVE", "isActive": true},
	}}
	starter := starterAgainst(t, platform)
	require.NoError(t, starter.checkScenario(context.Background(), "a scenario", []precondition{gatewayOne}))
	id, created := starter.Gateway()
	require.Equal(t, "development-default", id)
	require.False(t, created)
	require.Empty(t, platform.created)

	var mu sync.Mutex
	var deletes []string
	handler := platform.handler(t)
	topo := cloudAPIStub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			mu.Lock()
			deletes = append(deletes, r.URL.Path)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		handler(w, r)
	})
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)
	finalizer := NewFinalizer()
	finalizer.Watch(base, "abcde234")

	removed, err := finalizer.Finalize(context.Background())
	require.NoError(t, err)
	require.Empty(t, removed)
	require.Empty(t, deletes, "nothing the run did not create is deleted")
}

func TestWhatTheStarterBuiltSurvivesTheFinalizerOfARun(t *testing.T) {
	skipWhilePortalCreationIsOff(t)
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	platform := &starterPlatform{paths: developmentPipeline(), activeAt: 1, noPortals: true, portalActiveAt: 1}
	starter := starterAgainst(t, platform)
	require.NoError(t, starter.checkScenario(context.Background(), "a scenario", []precondition{gatewayOne, preAPIPortal}))
	gateway, gatewayCreated := starter.Gateway()
	require.True(t, gatewayCreated)
	_, portalCreated := starter.Portal()
	require.True(t, portalCreated)

	stub := newLeftoverStub()
	stub.lists["/managed-gateways"] = []map[string]any{
		{"id": gateway, "displayName": starter.gatewayDisplayName(), "environment": "development"},
		{"id": "development-syn-gw-abcde234-1", "environment": "development"},
	}
	stub.lists["/managed-api-portals"] = []map[string]any{
		{"id": starter.portalName(), "name": starter.portalName(), "status": "active"},
	}
	topo := cloudAPIStub(t, stub.handler)
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)
	finalizer := NewFinalizer()
	finalizer.Watch(base, "abcde234")

	removed, err := finalizer.Finalize(context.Background())
	require.NoError(t, err)
	require.Contains(t, removed, "/managed-gateways/development-syn-gw-abcde234-1", "the run's own gateway goes")
	require.NotContains(t, removed, "/managed-gateways/"+gateway, "the starter's gateway stays for the next run")
	for _, id := range stub.deleted {
		require.NotContains(t, id, starter.portalName())
		require.NotContains(t, id, starter.gatewayDisplayName())
	}
}

func TestAGatewayTheStarterCreatesGetsAtLeastFiveMinutesToBecomeActive(t *testing.T) {
	require.GreaterOrEqual(t, gatewayReadyTimeout, 5*time.Minute)
	require.Less(t, gatewayPollInterval, gatewayReadyTimeout)
}

func TestEnsureDefaultGatewayDoesNotWaitForAGatewayAConflictLeftNowhere(t *testing.T) {
	t.Setenv(cloudGatewayPinEnv, "")
	platform := &starterPlatform{paths: developmentPipeline(), createAs: http.StatusConflict, absent: true}
	_, err := ensureForTest(t, platform)
	require.ErrorContains(t, err, "creating the default gateway")
	require.ErrorContains(t, err, "409")
}

func TestFeatureStepsAreAllDefined(t *testing.T) {
	var out bytes.Buffer
	suite := godog.TestSuite{
		ScenarioInitializer: func(sc *godog.ScenarioContext) { Register(sc, nil, &httpx.Funnel{}) },
		Options:             &godog.Options{Format: "progress", Paths: []string{"../../features"}, NoColors: true, Output: &out},
	}
	suite.Run()
	text := out.String()
	require.NotContains(t, text, "undefined", "a step line of a feature file has no definition:\n"+text)
	require.NotContains(t, text, "ambiguous", "a step line of a feature file matches two definitions:\n"+text)
}

func TestHandleBudgetOfReadsThePlatformsRefusal(t *testing.T) {
	budget, err := handleBudgetOf([]byte(`{"message":"The gateway name is too long for the \"e-abcdefgh-1\" environment: its handle \"aaaa\" must be 13 characters or fewer."}`))
	require.NoError(t, err)
	require.Equal(t, 13, budget)
	for _, body := range []string{"", "no limit here", "must be 0 characters or fewer"} {
		_, err := handleBudgetOf([]byte(body))
		require.Error(t, err, body)
	}
}

func TestHandleOfLengthKeepsTheTailAndPadsShortNames(t *testing.T) {
	require.Equal(t, "sg-abcde234-1xx", handleOfLength("sg-abcde234-1", 15), "a short name is padded with a letter")
	require.Equal(t, "abcde234-12", handleOfLength("sg-abcde234-12", 11), "a long name keeps its tail, which is what makes it unique")
	require.Equal(t, "axxxxxxx-12", handleOfLength("-xxxxxxx-12", 11), "a handle never starts with a dash")
	require.Empty(t, handleOfLength("name", 0))
}

func TestSyntheticNamesAreRecognised(t *testing.T) {
	for _, name := range []string{"sgw-abcde234-1", "sg-abcde234-12", "sg-abcde234-1xx", "abcde234-12", "gw-abcde234-1"} {
		require.NotEmpty(t, notSyntheticGateway(map[string]any{"displayName": name}), name)
	}
	for _, name := range []string{"Default", "dgw-abcde234", "production-gateway", "sg-abc-1"} {
		require.Empty(t, notSyntheticGateway(map[string]any{"displayName": name}), name)
	}
	for _, environment := range []string{"e-abcde234-1", "syn-env-abcde234-12"} {
		require.NotEmpty(t, notInSyntheticEnvironment(map[string]any{"environment": environment}), environment)
	}
	for _, environment := range []string{"development", "production", "e-short-1"} {
		require.Empty(t, notInSyntheticEnvironment(map[string]any{"environment": environment}), environment)
	}
}

func TestGatewayRequestAcceptedTakesCreatedAndAccepted(t *testing.T) {
	require.True(t, gatewayRequestAccepted(http.StatusCreated))
	require.True(t, gatewayRequestAccepted(http.StatusAccepted))
	for _, status := range []int{http.StatusOK, http.StatusBadRequest, http.StatusConflict, http.StatusInternalServerError} {
		require.False(t, gatewayRequestAccepted(status), status)
	}
}

func TestRunnerGatewayIsRegisteredBeforeTheRequestAndNumbered(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var pending func() []cleanup.Resource
	registeredBefore := false
	var sent map[string]any
	steps, ctx, local, registry := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/managed-gateways", r.URL.Path)
		registeredBefore = len(pending()) == 1
		require.NoError(t, json.NewDecoder(r.Body).Decode(&sent))
		writeJSON(w, http.StatusAccepted, map[string]any{"id": "development-" + sent["handle"].(string), "status": "PROVISIONING"})
	})
	pending = registry.Pending

	require.NoError(t, steps.requestRunnerManagedGateway(ctx, valuesTable(t,
		[]string{"environment", "development"}, []string{"displayName", "sg-abcde234-1"}, []string{"handle", "sg-abcde234-1"})))
	require.True(t, registeredBefore, "the gateway must be registered for cleanup before it is requested")
	require.NoError(t, steps.assertGatewayRequestAccepted(ctx))

	id, err := requiredValue(ctx, "cloudSyntheticManagedGateway1")
	require.NoError(t, err)
	require.Equal(t, "development-sg-abcde234-1", id)
	require.Equal(t, "development", optionalValue(ctx, "cloudSyntheticManagedGatewayEnvironment1"))

	local.Set(keyManagedGatewayID, "")
	require.NoError(t, steps.selectSyntheticGateway(ctx, 1))
	current, environment, err := currentGateway(ctx)
	require.NoError(t, err)
	require.Equal(t, id, current)
	require.Equal(t, "development", environment)
	require.Equal(t, scenarioGatewayDescription, optionalValue(ctx, keyScenarioGatewayMark))
	require.ErrorContains(t, steps.selectSyntheticGateway(ctx, 2), "does not exist")

	// A runner-owned gateway is swept with the runner, not with the scenario.
	require.NoError(t, cleanup.Sweep(ctx))
	require.Len(t, registry.Pending(), 1)
}

func TestScenarioGatewayRequestAnsweredWithAnErrorIsNoLongerRegistered(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	steps, ctx, _, registry := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusConflict, map[string]string{"code": "conflict"})
	})
	require.NoError(t, steps.requestManagedGatewayWith(ctx, map[string]string{
		"environment": "development", "displayName": "sg-abcde234-1", "handle": "sg-abcde234-1"}))
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusConflict))
	require.Empty(t, registry.Pending(), "a refused request created nothing to clean up")
	require.Empty(t, syntheticGatewayIDs(ctx))
}

func TestScenarioGatewayTheCloudAcceptedIsNotNumberedForLaterScenarios(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	steps, ctx, _, registry := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusAccepted, map[string]any{"id": "development-sg-abcde234-1", "status": "PROVISIONING"})
	})
	require.NoError(t, steps.requestManagedGatewayWith(ctx, map[string]string{
		"environment": "development", "displayName": "sg-abcde234-1", "handle": "sg-abcde234-1", "version": "latest"}))
	require.Equal(t, []string{"development-sg-abcde234-1"}, pendingOf(registry, cleanup.KindGateway), "it is still cleaned up")
	require.Empty(t, syntheticGatewayIDs(ctx), "a scenario's own gateway is not synthetic gateway 1")
	require.Equal(t, "development-sg-abcde234-1", optionalValue(ctx, keyManagedGatewayID), "the scenario itself works with it")
}

func TestProbeHandleBudgetReadsTheLimitAndCreatesNothing(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var handles []string
	status := http.StatusBadRequest
	steps, ctx, _, registry := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		var sent map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&sent))
		handles = append(handles, sent["handle"].(string))
		if status == http.StatusBadRequest {
			writeJSON(w, status, map[string]string{"code": "invalid_request", "message": "its handle must be 15 characters or fewer."})
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"id": "development-" + sent["handle"].(string)})
	})
	budget, err := steps.probeHandleBudget(ctx, "development")
	require.NoError(t, err)
	require.Equal(t, 15, budget)
	require.Len(t, handles[0], handleProbeLength)
	require.Empty(t, registry.Pending(), "a refused probe leaves nothing registered")

	status = http.StatusAccepted
	_, err = steps.probeHandleBudget(ctx, "development")
	require.ErrorContains(t, err, "was not refused")
	require.NotEmpty(t, registry.Pending(), "a probe that was accepted created a gateway, which is cleaned up")
}

func TestChooseGatewayNameAtLimitUsesTheTighterEnvironment(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		var sent map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&sent))
		limit := map[string]int{"development": 15, "e-abcde234-1": 13}[sent["environment"].(string)]
		writeJSON(w, http.StatusBadRequest, map[string]string{"message": "must be " + strconv.Itoa(limit) + " characters or fewer."})
	})
	local.Set(keyGatewayEnv, "development")
	local.Set(keyEnvironmentName, "e-abcde234-1")
	require.NoError(t, steps.chooseGatewayNameAtLimit(ctx))
	name, err := requiredValue(ctx, keyManagedGatewayName)
	require.NoError(t, err)
	require.Len(t, name, 13, "the one name has to fit the tighter environment")
	require.Regexp(t, `^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`, name)
	require.NotEmpty(t, notSyntheticGateway(map[string]any{"displayName": name}), "the finalizer and the gateway choice must still recognise it")
}

func TestGatewayEntryFallsBackToTheListingWhileTheGatewayIsUnbound(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	bound := false
	steps, ctx, _, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/managed-gateways/gw-1":
			if bound {
				writeJSON(w, http.StatusOK, map[string]any{"id": "gw-1", "status": "DISCONNECTED"})
				return
			}
			writeJSON(w, http.StatusNotFound, map[string]string{"code": "not_found"})
		case "/managed-gateways":
			writeJSON(w, http.StatusOK, map[string]any{"list": []map[string]any{{"id": "gw-1", "status": "PROVISIONING"}}})
		}
	})
	entry, err := steps.gatewayEntry(ctx, "gw-1")
	require.NoError(t, err)
	require.Equal(t, "PROVISIONING", entry["status"])
	bound = true
	entry, err = steps.gatewayEntry(ctx, "gw-1")
	require.NoError(t, err)
	require.Equal(t, "DISCONNECTED", entry["status"])
	_, err = steps.fetchManagedGateway(ctx, "gw-2")
	require.Error(t, err)
}

func TestStatusProgression(t *testing.T) {
	var seen statusProgression
	for _, status := range []string{"PROVISIONING", "PROVISIONING", "DISCONNECTED", "ACTIVE"} {
		seen.add(status)
	}
	require.Equal(t, statusProgression{"PROVISIONING", "DISCONNECTED", "ACTIVE"}, seen)
	require.NoError(t, seen.check())
	require.ErrorContains(t, statusProgression{"PROVISIONING", "FAILED"}.check(), "FAILED")
	require.ErrorContains(t, statusProgression{"DISCONNECTED", "PROVISIONING"}.check(), "went back")
}

func TestFirstReadStatus(t *testing.T) {
	require.NoError(t, firstReadStatus(map[string]any{"id": "gw", "status": "PROVISIONING"}))
	require.ErrorContains(t, firstReadStatus(map[string]any{"id": "gw", "status": ""}), "recorded provisioning state")
	require.ErrorContains(t, firstReadStatus(map[string]any{"id": "gw", "status": "FAILED", "statusReason": "boom"}), "boom")
}

func TestGatewayDocumentProblem(t *testing.T) {
	document := map[string]any{"id": "gw", "environment": "development", "status": "ACTIVE"}
	require.Empty(t, gatewayDocumentProblem(document, "gw", "development"))
	require.Contains(t, gatewayDocumentProblem(document, "other", "development"), "id")
	require.Contains(t, gatewayDocumentProblem(document, "gw", "elsewhere"), "environment")
	require.Contains(t, gatewayDocumentProblem(map[string]any{"id": "gw", "environment": "development", "status": "?"}, "gw", "development"), "status")
	require.Contains(t, gatewayDocumentProblem(map[string]any{"id": "gw", "environment": "development", "status": "ACTIVE", "functionalityType": "ai"},
		"gw", "development"), "functionality type")
}

func TestDefaultGatewayOfAndUpdateBody(t *testing.T) {
	items := []map[string]any{
		{"id": "a", "environment": "development", "isDefault": true},
		{"id": "b", "environment": "development", "isDefault": false},
		{"id": "c", "environment": "development", "isDefault": true, "functionalityType": "ai"},
		{"id": "d", "environment": "other", "isDefault": true},
	}
	id, err := defaultGatewayOf(items, "development", regularGatewayKind)
	require.NoError(t, err)
	require.Equal(t, "a", id)
	_, err = defaultGatewayOf(items, "empty", regularGatewayKind)
	require.ErrorContains(t, err, "no default")
	items[1]["isDefault"] = true
	_, err = defaultGatewayOf(items, "development", regularGatewayKind)
	require.ErrorContains(t, err, "want one")

	body := updateBodyOf(map[string]any{"displayName": "Name", "description": "d", "isCritical": true, "properties": map[string]any{"k": "v"}})
	require.Equal(t, map[string]any{"isDefault": true, "displayName": "Name", "description": "d", "isCritical": true,
		"properties": map[string]any{"k": "v"}}, body)
	require.Equal(t, map[string]any{"isDefault": true}, updateBodyOf(map[string]any{"isCritical": false}))
}

func TestMakeGatewayDefaultRegistersTheReturnBeforeTheChange(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var pending func() []cleanup.Resource
	registeredBefore := false
	var put map[string]any
	steps, ctx, local, registry := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/managed-gateways":
			writeJSON(w, http.StatusOK, map[string]any{"list": []map[string]any{
				{"id": "development-held", "environment": "development", "isDefault": true},
				{"id": "development-mine", "environment": "development", "isDefault": false}}})
		case r.Method == http.MethodGet:
			writeJSON(w, http.StatusOK, map[string]any{"id": "development-mine", "displayName": "Mine", "isDefault": false})
		case r.Method == http.MethodPut:
			registeredBefore = len(pending()) == 1
			require.NoError(t, json.NewDecoder(r.Body).Decode(&put))
			writeJSON(w, http.StatusOK, map[string]any{"id": "development-mine", "isDefault": true})
		}
	})
	pending = registry.Pending
	local.Set(keyManagedGatewayID, "development-mine")
	local.Set(keyManagedGatewayEnv, "development")

	require.NoError(t, steps.makeGatewayDefault(ctx))
	require.True(t, registeredBefore, "the return of the default must be registered before it moves")
	require.Equal(t, map[string]any{"isDefault": true, "displayName": "Mine"}, put)
	held, _ := requiredValue(ctx, keyDefaultGatewayID)
	require.Equal(t, "development-held", held)
	require.Equal(t, kindDefaultRestore.Name, registry.Pending()[0].Kind.Name)
	require.Less(t, kindDefaultRestore.Order, cleanup.KindGateway.Order, "the default goes back before any gateway is deleted")
	handedBack := 0
	require.NoError(t, registry.RegisterDeleter(kindDefaultRestore, func(context.Context, cleanup.Resource) error {
		handedBack++
		return nil
	}))
	require.NoError(t, registry.SweepRunner(ctx))
	require.Zero(t, handedBack, "the default is not left to the end of the runner")
	require.NoError(t, registry.Sweep(ctx))
	require.Equal(t, 1, handedBack, "the default goes back when the scenario ends, however it ends")

	local.Set(keyManagedGatewayID, "development-held")
	require.ErrorContains(t, steps.makeGatewayDefault(ctx), "already the default")
}

func TestRestoreDefaultKeepsFieldsAndSkipsAGatewayThatIsGoneOrAlreadyDefault(t *testing.T) {
	var calls []string
	answer := func(status int, body string) func(context.Context, string, string, any) (*httpx.Response, error) {
		return func(_ context.Context, method, path string, sent any) (*httpx.Response, error) {
			calls = append(calls, method+" "+path)
			if method == http.MethodPut {
				require.Equal(t, map[string]any{"isDefault": true, "displayName": "Held", "isCritical": true}, sent)
				return &httpx.Response{StatusCode: http.StatusOK}, nil
			}
			return &httpx.Response{StatusCode: status, Body: []byte(body)}, nil
		}
	}
	require.NoError(t, restoreDefault(context.Background(), answer(http.StatusOK, `{"displayName":"Held","isCritical":true,"isDefault":false}`), "gw"))
	require.Equal(t, []string{"GET /managed-gateways/gw", "PUT /managed-gateways/gw"}, calls)
	calls = nil
	require.NoError(t, restoreDefault(context.Background(), answer(http.StatusNotFound, ""), "gw"))
	require.NoError(t, restoreDefault(context.Background(), answer(http.StatusOK, `{"isDefault":true}`), "gw"))
	require.Equal(t, []string{"GET /managed-gateways/gw", "GET /managed-gateways/gw"}, calls)
	require.Error(t, restoreDefault(context.Background(), answer(http.StatusInternalServerError, ""), "gw"))
}

func TestVerifyManagedGatewayDeletedWaitsForTheRecordToGo(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	steps, ctx, local, registry := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/managed-gateways" {
			writeJSON(w, http.StatusOK, map[string]any{"list": []map[string]any{}})
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"code": "not_found"})
	})
	require.NoError(t, registerGateway(ctx, cleanup.RunnerScope, "development-gone"))
	local.Set(keyManagedGatewayID, "development-gone")
	require.NoError(t, steps.verifyManagedGatewayDeleted(ctx))
	require.Empty(t, registry.Pending(), "a deleted gateway is no longer waiting to be cleaned up")
}

func TestDeleteManagedGatewayAcceptsOnlyAcceptedAndNoContent(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	status := http.StatusAccepted
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodDelete, r.Method)
		w.WriteHeader(status)
	})
	local.Set(keyManagedGatewayID, "development-gw")
	for _, accepted := range []int{http.StatusAccepted, http.StatusNoContent} {
		status = accepted
		require.NoError(t, steps.deleteManagedGateway(ctx))
	}
	status = http.StatusConflict
	require.ErrorContains(t, steps.deleteManagedGateway(ctx), "409")
	require.NoError(t, steps.requestGatewayDeletion(ctx), "a refusal is for the scenario to assert on")
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusConflict))
}

func TestRecordDeploymentsKeepsEachGatewaysDeployment(t *testing.T) {
	steps, ctx, local, _ := cloudSteps(t, func(http.ResponseWriter, *http.Request) {})
	_ = steps
	local.Set(keyGatewayID, "gw-1")
	response := &httpx.Response{StatusCode: http.StatusCreated, Body: []byte(`{"list":[` +
		`{"gatewayId":"gw-1","deploymentId":"dep-1","buildId":"2026-01-31-1"},{"gatewayId":"gw-2","deploymentId":"dep-2","buildId":"2026-01-31-1"}]}`)}
	require.NoError(t, recordDeployments(ctx, response))
	targets, err := recordedTargets(ctx)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"gw-1": "dep-1", "gw-2": "dep-2"}, targets)
	local.Set(keyDeployedTargets, "{}")
	_, err = recordedTargets(ctx)
	require.ErrorContains(t, err, "no deployment")
}

func TestUndeployFromSyntheticGatewayUndeploysOnlyWhatIsHeld(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var undeployed []string
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"list": []map[string]any{
				{"deploymentId": "held", "status": "DEPLOYED"}, {"deploymentId": "gone", "status": "UNDEPLOYED"}}})
			return
		}
		undeployed = append(undeployed, r.URL.Path+"?"+r.URL.RawQuery)
		w.WriteHeader(http.StatusNoContent)
	})
	local.Set(keyAPIID, "api-1")
	local.Set(keyProjectID, "default")
	require.NoError(t, recordSyntheticGateway(ctx, "development-gw", "development"))
	require.NoError(t, steps.undeployFromSyntheticGateway(ctx, 1))
	require.Equal(t, []string{"/projects/default/apis/api-1/deployments/held/undeploy?environment=development&gatewayId=development-gw"}, undeployed)
}

func TestWaitDeployedOnTargetsWaitsForEveryDeployment(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	polls := 0
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		polls++
		second := "DEPLOYING"
		if polls > 1 {
			second = "DEPLOYED"
		}
		writeJSON(w, http.StatusOK, map[string]any{"list": []map[string]any{
			{"deploymentId": "dep-1", "status": "DEPLOYED"}, {"deploymentId": "dep-2", "status": second}}})
	})
	local.Set(keyAPIID, "api-1")
	local.Set(keyDeployedTargets, `{"gw-1":"dep-1","gw-2":"dep-2"}`)
	require.NoError(t, steps.waitDeployedOnTargets(ctx))
	require.Greater(t, polls, 1)
}

func TestConfigurationStepsTargetTheSelectedGatewayAndNotTheSharedOne(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var paths []string
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		writeJSON(w, http.StatusOK, map[string]any{"values": map[string]any{"a.b": "debug"}, "status": map[string]any{"phase": "applying"}})
	})
	local.Set(keyGatewayID, "development-shared")
	require.NoError(t, recordSyntheticGateway(ctx, "e-1-throwaway", "e-1"))

	require.NoError(t, steps.saveGatewayConfiguration(ctx, valuesTable(t, []string{"a.b", "debug"})))
	require.Equal(t, []string{"PUT /managed-gateways/development-shared/configuration"}, paths, "without a selection the shared gateway is the target")

	paths = nil
	require.NoError(t, steps.selectConfigurationGateway(ctx, 1))
	require.NoError(t, steps.saveGatewayConfiguration(ctx, valuesTable(t, []string{"a.b", "debug"})))
	require.NoError(t, steps.assertConfigurationPhase(ctx, "applying"))
	require.ErrorContains(t, steps.assertConfigurationPhase(ctx, "healthy"), "want \"healthy\"")
	require.NoError(t, steps.assertConfigurationReports(ctx, valuesTable(t, []string{"a.b", "debug"})))
	require.Equal(t, "PUT /managed-gateways/e-1-throwaway/configuration", paths[0])
	for _, path := range paths {
		require.Contains(t, path, "e-1-throwaway")
	}
	require.ErrorContains(t, steps.selectConfigurationGateway(ctx, 2), "does not exist")
}

func TestAssertConfigurationOmitsWaitsForTheSettingToGo(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	reads := 0
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		reads++
		values := map[string]any{"other": 1}
		if reads == 1 {
			values["gone.soon"] = "x"
		}
		writeJSON(w, http.StatusOK, map[string]any{"values": values})
	})
	local.Set(keyGatewayID, "development-shared")
	require.NoError(t, steps.assertConfigurationOmits(ctx, "gone.soon"))
	require.Greater(t, reads, 1)
}

func TestJudgeRoundAcceptsWritesAndConflictsAndFlagsEverythingElse(t *testing.T) {
	ok := &httpx.Response{StatusCode: http.StatusOK}
	conflict := &httpx.Response{StatusCode: http.StatusConflict, Body: []byte(`{"code":"conflict"}`)}
	round := judgeRound([]*httpx.Response{ok, conflict, ok})
	require.Equal(t, []int{200, 409, 200}, round.statuses)
	require.Equal(t, conflict, round.conflict)
	require.Empty(t, round.unwanted)

	round = judgeRound([]*httpx.Response{ok, {StatusCode: http.StatusInternalServerError, Body: []byte("boom")},
		{StatusCode: http.StatusConflict, Body: []byte(`{"code":"other"}`)}})
	require.Len(t, round.unwanted, 2)
}

func TestADeploymentGetsAtLeastTenMinutesToBecomeDeployed(t *testing.T) {
	require.GreaterOrEqual(t, deployedTimeout, 10*time.Minute)
}

func TestCoreProjectsBaseReplacesThePlatformAPIRoute(t *testing.T) {
	base, err := coreProjectsBase("http://dev.localhost:19080" + platformAPIRoute + "/")
	require.NoError(t, err)
	require.Equal(t, "http://dev.localhost:19080"+coreAPIRoute, base)

	_, err = coreProjectsBase("http://dev.localhost:19080/some/other/route")
	require.Error(t, err)
}

func TestDeleteProjectThroughCloudAPIRetriesATransientAnswer(t *testing.T) {
	previous := projectDeleteInterval
	projectDeleteInterval = 10 * time.Millisecond
	t.Cleanup(func() { projectDeleteInterval = previous })

	for _, transient := range []int{http.StatusServiceUnavailable, http.StatusRequestTimeout, http.StatusTooManyRequests} {
		requests := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests++
			if requests == 1 {
				w.WriteHeader(transient)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}))

		client := httpx.NewClient(httpx.Options{Timeout: 5 * time.Second, MaxRetries: -1})
		err := deleteProjectThroughCloudAPI(context.Background(), client, server.URL+platformAPIRoute, "console-token", "syn-project-1", projectDeleteTimeout)
		server.Close()

		require.NoError(t, err, "status %d is retried until the delete is accepted", transient)
		require.Equal(t, 2, requests, "status %d sends a second DELETE", transient)
	}
}

func TestDeleteProjectThroughCloudAPIReturnsAnUnderivableRoute(t *testing.T) {
	client := httpx.NewClient(httpx.Options{Timeout: 5 * time.Second})
	err := deleteProjectThroughCloudAPI(context.Background(), client, "http://dev.localhost:19080/some/other/route", "console-token", "syn-project-1", projectDeleteTimeout)
	require.ErrorContains(t, err, "syn-project-1")
}

func TestDeleteProjectThroughCloudAPISendsOneRequestAndReportsARefusal(t *testing.T) {
	for _, status := range []int{http.StatusNoContent, http.StatusNotFound, http.StatusForbidden} {
		var requests []string
		var authorization string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.Method+" "+r.URL.Path)
			authorization = r.Header.Get("Authorization")
			w.WriteHeader(status)
		}))

		client := httpx.NewClient(httpx.Options{Timeout: 5 * time.Second})
		err := deleteProjectThroughCloudAPI(context.Background(), client, server.URL+platformAPIRoute, "console-token", "syn-project-1", projectDeleteTimeout)
		server.Close()

		if status == http.StatusForbidden {
			require.ErrorContains(t, err, "syn-project-1", "a refusal is returned so cleanup reports the leak")
		} else {
			require.NoError(t, err, "status %d", status)
		}
		require.Equal(t, []string{"DELETE " + coreAPIRoute + "/projects/syn-project-1"}, requests, "status %d", status)
		require.Equal(t, "Bearer console-token", authorization)
	}
}

// fastPortalPolls lowers the portal poll interval to the retry floor for one test.
func fastPortalPolls(t *testing.T) {
	t.Helper()
	previous := portalPollInterval
	portalPollInterval = retry.BaseInterval
	t.Cleanup(func() { portalPollInterval = previous })
}

func registeredPortals(registry *cleanup.Registry) []string {
	var ids []string
	for _, resource := range registry.Pending() {
		if resource.Kind == kindAPIPortal {
			ids = append(ids, resource.ID)
		}
	}
	return ids
}

func TestRequestRunnerPortalRegistersThePortalBeforeTheRequest(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var sent map[string]any
	var registeredAtRequest []string
	var registry *cleanup.Registry
	answer := http.StatusAccepted
	steps, ctx, _, reg := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, managedPortalsCollection, r.URL.Path)
		require.NoError(t, json.NewDecoder(r.Body).Decode(&sent))
		registeredAtRequest = registeredPortals(registry)
		writeJSON(w, answer, map[string]any{"id": sent["handle"], "name": sent["name"], "status": portalStatusPending})
	})
	registry = reg

	require.ErrorContains(t, steps.assertPortalAccepted(ctx), "requested no managed API Portal")
	require.NoError(t, steps.requestRunnerPortal(ctx))
	handle, err := runnerPortal(ctx)
	require.NoError(t, err)
	require.Equal(t, handle, sent["handle"])
	require.Equal(t, "Synthetic "+handle, sent["name"])
	require.Equal(t, "development", sent["loginEnvironment"], "consumers sign in on the development environment")
	require.LessOrEqual(t, len(handle), portalHandleMaxLength)
	require.Equal(t, []string{handle}, registeredAtRequest, "the portal is registered before the request that creates it")
	require.NoError(t, steps.assertPortalAccepted(ctx))

	answer = http.StatusCreated
	require.NoError(t, steps.requestRunnerPortal(ctx))
	require.NoError(t, steps.assertPortalAccepted(ctx), "a portal the platform built before answering is accepted too")
}

func TestRequestRunnerPortalDropsTheRegistrationOfARefusedPortal(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	steps, ctx, _, registry := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusPaymentRequired, map[string]string{"code": "payment_required"})
	})
	require.NoError(t, steps.requestRunnerPortal(ctx))
	require.Empty(t, registeredPortals(registry))
	require.ErrorContains(t, steps.assertPortalAccepted(ctx), "not accepted")
}

func TestAssertPortalAcceptedChecksTheHandleAndThePendingStatus(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	body := map[string]any{}
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusAccepted, body)
	})
	local.Set(keyAPIPortalID, "syn-portal-1")
	for _, tc := range []struct {
		body map[string]any
		want string
	}{
		{map[string]any{"status": portalStatusPending}, "reading the id"},
		{map[string]any{"id": "another-portal", "status": portalStatusPending}, "want the requested handle"},
		{map[string]any{"id": "syn-portal-1", "status": portalStatusActive}, "should read as pending"},
		{map[string]any{"id": "syn-portal-1"}, "should read as pending"},
	} {
		body = tc.body
		_, err := steps.doAuthenticated(ctx, http.MethodGet, "/answer", nil)
		require.NoError(t, err)
		require.ErrorContains(t, steps.assertPortalAccepted(ctx), tc.want)
	}
}

func TestAwaitPortalActiveWaitsForTheBuildAndRecordsTheURL(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	fastPortalPolls(t)
	reads := 0
	activeAt := 3
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, portalPath("syn-portal-1"), r.URL.Path)
		reads++
		if reads == 1 {
			writeJSON(w, http.StatusNotFound, map[string]string{"code": "not_found"})
			return
		}
		if reads < activeAt {
			writeJSON(w, http.StatusOK, map[string]any{"id": "syn-portal-1", "status": portalStatusPending})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": "syn-portal-1", "status": portalStatusActive,
			"url": "https://abc123-portal-p01.example.test", "loginEnvironment": "development", "selfSignup": true})
	})
	require.ErrorContains(t, steps.awaitPortalActive(ctx), "requested no managed API Portal")

	local.Set(keyAPIPortalID, "syn-portal-1")
	require.NoError(t, steps.awaitPortalActive(ctx))
	require.Equal(t, activeAt, reads, "a portal that briefly reads as not found while it is built is read again")
	portalURL, err := requiredValue(ctx, keyAPIPortalURL)
	require.NoError(t, err)
	require.Equal(t, "https://abc123-portal-p01.example.test", portalURL)
	published, err := httpx.Published(ctx)
	require.NoError(t, err)
	status, err := stringField(published, "status")
	require.NoError(t, err)
	require.Equal(t, portalStatusActive, status, "the active read is published for the assertions that follow")
	require.NoError(t, steps.assertPortalURL(ctx))

	reads = activeAt
	require.NoError(t, steps.awaitPortalActive(ctx), "an active portal passes on the first read")
	require.Equal(t, activeAt+1, reads)
}

func TestAwaitPortalActiveStopsAtAFailedPortalOrARefusedRead(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	fastPortalPolls(t)
	status, code := portalStatusFailed, http.StatusOK
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, code, map[string]any{"id": "syn-portal-1", "status": status})
	})
	local.Set(keyAPIPortalID, "syn-portal-1")
	started := time.Now()
	require.ErrorIs(t, steps.awaitPortalActive(ctx), errPortalFailed)
	code = http.StatusForbidden
	require.ErrorContains(t, steps.awaitPortalActive(ctx), "403")
	require.Less(t, time.Since(started), 10*time.Second, "neither a failed portal nor a refused read is waited for")
}

func TestRequireSecureURL(t *testing.T) {
	t.Setenv(cloudLocalDataPlaneEnv, "")
	require.Error(t, requireSecureURL(nil))
	for _, accepted := range []string{"https://abc-portal-p01.example.test", "https://127.0.0.1:8443/api-portal"} {
		parsed, err := url.Parse(accepted)
		require.NoError(t, err)
		require.NoError(t, requireSecureURL(parsed), accepted)
	}
	for _, refused := range []string{"http://abc-portal-p01.example.test", "https://user:pass@example.test", "/api-portal/login", "http://portal.localhost"} {
		parsed, err := url.Parse(refused)
		require.NoError(t, err)
		err = requireSecureURL(parsed)
		require.Error(t, err, refused)
		require.NotContains(t, err.Error(), "pass@", "an error never repeats a credential")
	}
	t.Setenv(cloudLocalDataPlaneEnv, "true")
	parsed, err := url.Parse("http://portal.localhost:8080")
	require.NoError(t, err)
	require.NoError(t, requireSecureURL(parsed), "a cloud on the developer's machine serves plain http on .localhost")
}

func TestAssertPortalURLRequiresAnHTTPSURL(t *testing.T) {
	t.Setenv(cloudLocalDataPlaneEnv, "")
	_, ctx, local, _ := cloudSteps(t, func(http.ResponseWriter, *http.Request) {})
	steps := &Steps{}
	require.ErrorContains(t, steps.assertPortalURL(ctx), "reported no URL")
	local.Set(keyAPIPortalURL, "http://abc-portal-p01.example.test")
	require.ErrorContains(t, steps.assertPortalURL(ctx), "https")
	local.Set(keyAPIPortalURL, "https://abc-portal-p01.example.test")
	require.NoError(t, steps.assertPortalURL(ctx))
}

func TestAssertPortalListedRequiresTheActivePortal(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	listed := []map[string]any{{"id": "ops-portal", "status": portalStatusActive}}
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, managedPortalsCollection, r.URL.Path)
		writeJSON(w, http.StatusOK, map[string]any{"count": len(listed), "list": listed})
	})
	local.Set(keyAPIPortalID, "syn-portal-1")
	require.ErrorContains(t, steps.assertPortalListed(ctx), "does not include")
	listed = append(listed, map[string]any{"id": "syn-portal-1", "status": portalStatusPending})
	require.ErrorContains(t, steps.assertPortalListed(ctx), "status pending")
	listed[1]["status"] = portalStatusActive
	require.NoError(t, steps.assertPortalListed(ctx))
}

func TestRequestDuplicatePortalRepeatsTheHandleWithAnotherName(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var sent map[string]any
	steps, ctx, local, registry := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, json.NewDecoder(r.Body).Decode(&sent))
		writeJSON(w, http.StatusConflict, map[string]string{"code": "conflict"})
	})
	require.ErrorContains(t, steps.requestDuplicatePortal(ctx), "requested no managed API Portal")
	local.Set(keyAPIPortalID, "syn-portal-1")
	require.NoError(t, steps.requestDuplicatePortal(ctx))
	require.Equal(t, "syn-portal-1", sent["handle"])
	require.NotEqual(t, "Synthetic syn-portal-1", sent["name"])
	require.Empty(t, registeredPortals(registry), "the handle is the runner's and already registered")
}

func TestRequestDuplicatePortalLeavesAnyAnswerToTheStatusAssertion(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	code, body := http.StatusPaymentRequired, map[string]string{"code": "quota_exceeded", "message": "Hard limit reached: 1 of 1 used"}
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, code, body)
	})
	local.Set(keyAPIPortalID, "syn-portal-1")
	require.NoError(t, steps.requestDuplicatePortal(ctx), "a 402 is not skipped; the status assertion fails it")
	published, err := httpx.Published(ctx)
	require.NoError(t, err)
	require.Equal(t, http.StatusPaymentRequired, published.StatusCode)

	code, body = http.StatusConflict, map[string]string{"code": "conflict"}
	require.NoError(t, steps.requestDuplicatePortal(ctx))
	published, err = httpx.Published(ctx)
	require.NoError(t, err)
	require.Equal(t, http.StatusConflict, published.StatusCode)
}

func TestAssertPortalStillActive(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	status, code := portalStatusActive, http.StatusOK
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, code, map[string]any{"id": "syn-portal-1", "status": status})
	})
	local.Set(keyAPIPortalID, "syn-portal-1")
	require.NoError(t, steps.assertPortalStillActive(ctx))
	status = portalStatusPending
	require.ErrorContains(t, steps.assertPortalStillActive(ctx), "want active")
	code = http.StatusNotFound
	require.Error(t, steps.assertPortalStillActive(ctx))
}

func TestRequestDefectivePortalBreaksOneRuleAndRegistersTheHandleFirst(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var sent map[string]any
	var registeredAtRequest []string
	var registry *cleanup.Registry
	steps, ctx, _, reg := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.NoError(t, json.NewDecoder(r.Body).Decode(&sent))
		registeredAtRequest = registeredPortals(registry)
		writeJSON(w, http.StatusBadRequest, map[string]string{"code": "bad_request"})
	})
	registry = reg
	require.ErrorContains(t, steps.requestDefectivePortal(ctx, "with a typo"), "unknown managed API Portal request defect")

	checks := map[string]func(handle, name string){
		"an uppercase handle": func(handle, _ string) {
			require.Equal(t, strings.ToUpper(handle), handle)
			require.NotEqual(t, strings.ToLower(handle), handle)
		},
		"a handle with an underscore":        func(handle, _ string) { require.Contains(t, handle, "_") },
		"a handle shorter than 3 characters": func(handle, _ string) { require.Len(t, handle, 2) },
		"a handle longer than 40 characters": func(handle, _ string) { require.Greater(t, len(handle), portalHandleMaxLength) },
		"no name": func(handle, name string) {
			require.Empty(t, name)
			require.Regexp(t, `^[a-z0-9-]{3,40}$`, handle, "only the name is wrong")
		},
		"a name longer than 255 characters": func(handle, name string) {
			require.Len(t, name, portalNameMaxLength+1)
			require.Regexp(t, `^[a-z0-9-]{3,40}$`, handle, "only the name is wrong")
		},
		"a description longer than 1023 characters": func(handle, _ string) {
			require.Regexp(t, `^[a-z0-9-]{3,40}$`, handle, "only the description is wrong")
			require.Len(t, sent["description"], portalDescriptionMaxLength+1)
		},
	}
	require.Len(t, checks, len(portalRequestDefects), "every defect is checked")
	for defect, check := range checks {
		sent, registeredAtRequest = nil, nil
		require.NoError(t, steps.requestDefectivePortal(ctx, defect), defect)
		handle, _ := sent["handle"].(string)
		name, _ := sent["name"].(string)
		check(handle, name)
		refused, err := requiredValue(ctx, keyRefusedAPIPortalID)
		require.NoError(t, err)
		require.Equal(t, refused, handle, defect)
		require.Equal(t, []string{handle}, registeredAtRequest, defect+": registered before the request")
		require.Empty(t, registeredPortals(registry), defect+": a refused portal is no longer registered")
	}
}

func TestRequestDefectivePortalKeepsTheRegistrationOfAnAcceptedPortal(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	steps, ctx, _, registry := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusAccepted, map[string]any{"status": portalStatusPending})
	})
	require.NoError(t, steps.requestDefectivePortal(ctx, "no name"))
	refused, err := requiredValue(ctx, keyRefusedAPIPortalID)
	require.NoError(t, err)
	require.Equal(t, []string{refused}, registeredPortals(registry), "a portal accepted against expectation is removed by cleanup")
}

func TestRequestPortalInAbsentEnvironmentNamesAnEnvironmentNobodyCreated(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var sent map[string]any
	steps, ctx, _, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, json.NewDecoder(r.Body).Decode(&sent))
		writeJSON(w, http.StatusBadRequest, map[string]string{"code": "bad_request"})
	})
	require.NoError(t, steps.requestPortalInAbsentEnvironment(ctx))
	environment, _ := sent["loginEnvironment"].(string)
	require.True(t, strings.HasPrefix(environment, "syn-no-env-"), environment)
	require.Regexp(t, `^[a-z0-9-]{3,40}$`, sent["handle"])
	require.NotEmpty(t, sent["name"])
	_, overwritten := tcontext.Get(ctx, keyEnvironmentName)
	require.False(t, overwritten, "the environment the other steps name is left alone")
}

func TestAssertRefusedPortalNotListed(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	listed := []map[string]any{{"id": "ops-portal"}}
	code := http.StatusOK
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, code, map[string]any{"list": listed})
	})
	require.ErrorContains(t, steps.assertRefusedPortalNotListed(ctx), "requested no managed API Portal")
	local.Set(keyRefusedAPIPortalID, "SYN-PORTAL-1")
	require.NoError(t, steps.assertRefusedPortalNotListed(ctx))
	listed = append(listed, map[string]any{"id": "syn-portal-1"})
	require.ErrorContains(t, steps.assertRefusedPortalNotListed(ctx), "is listed", "a handle is compared without regard to case")
	listed = listed[:1]
	code = http.StatusInternalServerError
	require.Error(t, steps.assertRefusedPortalNotListed(ctx), "a list that does not answer proves nothing")
}

func TestReadRunnerAndAbsentPortals(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var seen []string
	steps, ctx, local, registry := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		writeJSON(w, http.StatusNotFound, map[string]string{"code": "not_found"})
	})
	require.ErrorContains(t, steps.readRunnerPortal(ctx), "requested no managed API Portal")
	local.Set(keyAPIPortalID, "syn-portal-1")
	require.NoError(t, steps.readRunnerPortal(ctx))
	require.NoError(t, steps.readAbsentPortal(ctx))
	absent, err := requiredValue(ctx, keyAbsentAPIPortalID)
	require.NoError(t, err)
	require.NotEqual(t, "syn-portal-1", absent)
	require.Equal(t, []string{"GET " + portalPath("syn-portal-1"), "GET " + portalPath(absent)}, seen)
	require.Empty(t, registry.Pending(), "a portal that is never created is never registered")
}

func TestAssertPortalDeletionAccepted(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	code := http.StatusAccepted
	body := map[string]any{"id": "syn-portal-1", "status": portalStatusDeleting}
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodDelete, r.Method)
		if code == http.StatusNoContent {
			w.WriteHeader(code)
			return
		}
		writeJSON(w, code, body)
	})
	local.Set(keyAPIPortalID, "syn-portal-1")
	require.NoError(t, steps.deleteRunnerPortal(ctx))
	require.NoError(t, steps.assertPortalDeletionAccepted(ctx))
	body["status"] = portalStatusActive
	require.NoError(t, steps.deleteRunnerPortal(ctx))
	require.ErrorContains(t, steps.assertPortalDeletionAccepted(ctx), "should read as deleting")
	code = http.StatusNoContent
	require.NoError(t, steps.deleteRunnerPortal(ctx))
	require.NoError(t, steps.assertPortalDeletionAccepted(ctx))
	code = http.StatusConflict
	require.NoError(t, steps.deleteRunnerPortal(ctx))
	require.ErrorContains(t, steps.assertPortalDeletionAccepted(ctx), "not accepted")
}

func TestAwaitPortalGoneWaitsForTheTeardownAndDropsTheRegistration(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	fastPortalPolls(t)
	reads := 0
	listed := []map[string]any{}
	steps, ctx, local, registry := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == managedPortalsCollection {
			writeJSON(w, http.StatusOK, map[string]any{"list": listed})
			return
		}
		reads++
		if reads < 3 {
			writeJSON(w, http.StatusOK, map[string]any{"id": "syn-portal-1", "status": portalStatusDeleting})
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"code": "not_found"})
	})
	local.Set(keyAPIPortalID, "syn-portal-1")
	require.NoError(t, cleanup.RegisterRunner(ctx, portalResource("syn-portal-1")))
	require.NoError(t, steps.awaitPortalGone(ctx))
	require.Equal(t, 3, reads)
	require.Empty(t, registeredPortals(registry), "a deleted portal is not deleted again by cleanup")

	listed = []map[string]any{{"id": "syn-portal-1", "status": portalStatusDeleting}}
	require.ErrorContains(t, steps.awaitPortalGone(ctx), "still listed")
}

func TestDeletePortalRepeatsARefusalUntilTheBuildEnds(t *testing.T) {
	fastPortalPolls(t)
	var answers []int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodDelete, r.Method)
		require.Equal(t, "Bearer console-token", r.Header.Get("Authorization"))
		require.Equal(t, portalPath("syn-portal-1"), r.URL.Path)
		code := answers[0]
		if len(answers) > 1 {
			answers = answers[1:]
		}
		w.WriteHeader(code)
	}))
	t.Cleanup(server.Close)
	client := httpx.NewClient(httpx.Options{Timeout: 5 * time.Second})

	answers = []int{http.StatusConflict, http.StatusConflict, http.StatusAccepted}
	require.NoError(t, deletePortal(context.Background(), client, server.URL, "console-token", "syn-portal-1", time.Minute))
	require.Equal(t, []int{http.StatusAccepted}, answers, "the delete is repeated while the portal is still being built")

	answers = []int{http.StatusNotFound}
	require.NoError(t, deletePortal(context.Background(), client, server.URL, "console-token", "syn-portal-1", time.Minute),
		"an absent portal counts as deleted")

	answers = []int{http.StatusForbidden}
	started := time.Now()
	err := deletePortal(context.Background(), client, server.URL, "console-token", "syn-portal-1", time.Minute)
	require.ErrorContains(t, err, "403")
	require.Less(t, time.Since(started), 10*time.Second, "a refusal that will not change is not repeated")
}

func TestRegisterDeletersDeletesARegisteredPortal(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	fastPortalPolls(t)
	var seen []string
	reads := 0
	topo := cloudAPIStub(t, func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		if r.Method == http.MethodDelete {
			writeJSON(w, http.StatusAccepted, map[string]any{"status": portalStatusDeleting})
			return
		}
		reads++
		if reads == 1 {
			writeJSON(w, http.StatusOK, map[string]any{"id": "syn-portal-1", "status": portalStatusDeleting})
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"code": "not_found"})
	})
	registry := cleanup.NewRegistry(slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, RegisterDeleters(registry, topo))
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	require.NoError(t, cleanup.Install(ctx, registry))
	require.NoError(t, cleanup.RegisterRunner(ctx, portalResource("syn-portal-1")))
	require.NoError(t, registry.SweepRunner(ctx))
	require.Equal(t, []string{"DELETE " + portalPath("syn-portal-1"), "GET " + portalPath("syn-portal-1"), "GET " + portalPath("syn-portal-1")}, seen,
		"cleanup waits until the portal is gone, which frees the quota and leaves the finalizer nothing to find")
	require.Empty(t, registry.Pending())
}

// fakePortalSite is a managed API Portal and its identity provider, each on a TLS server of its
// own, that behave as the sign-in steps expect the real ones to. The identity provider serves
// under a path prefix, as one behind a shared gateway does.
type fakePortalSite struct {
	t      *testing.T
	portal *httptest.Server
	idp    *httptest.Server

	mu       sync.Mutex
	users    map[string]string
	sessions map[string]bool
	// signIns counts the sessions the callback started, so a session is never named twice.
	signIns int
	flows   []map[string]any
	// wrongPasswordStatus is how the identity provider answers a wrong password: 200 with an
	// ERROR flow status, or a client error.
	wrongPasswordStatus int
	// accountCreatedActions, when not nil, makes the registration answer with a prompt that
	// confirms the new account and offers these actions, instead of signing the consumer in.
	accountCreatedActions []string
	// clientID and callbackHost let a test break the authorization request the portal sends.
	clientID     string
	callbackHost string
	// consumer is the portal's REST API for the signed-in consumer.
	consumer fakeConsumerAPI
	// landingStatus, when set, is how the page the sign-in lands on answers.
	landingStatus int
}

const fakeIdentityPrefix = "/t/acme"

func newFakePortalSite(t *testing.T) *fakePortalSite {
	t.Helper()
	site := &fakePortalSite{t: t, users: map[string]string{}, sessions: map[string]bool{}, clientID: "portal-client",
		wrongPasswordStatus: http.StatusOK}
	site.portal = httptest.NewTLSServer(http.HandlerFunc(site.servePortal))
	site.idp = httptest.NewTLSServer(http.HandlerFunc(site.serveIdentity))
	t.Cleanup(site.portal.Close)
	t.Cleanup(site.idp.Close)
	site.callbackHost = site.portal.URL
	return site
}

// client trusts the fake servers' certificate, which the two servers share.
func (f *fakePortalSite) client() *httpx.Client {
	pool := x509.NewCertPool()
	pool.AddCert(f.portal.Certificate())
	return httpx.NewClient(httpx.Options{Timeout: 5 * time.Second, TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}})
}

func (f *fakePortalSite) sessionOf(r *http.Request) string {
	if cookie, err := r.Cookie("portal.sid"); err == nil {
		return cookie.Value
	}
	return ""
}

func (f *fakePortalSite) servePortal(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	const view = "/api-portal/acme/views/default"
	switch r.URL.Path {
	case "/api-portal/login":
		http.Redirect(w, r, view+"/login", http.StatusFound)
	case view + "/login":
		http.SetCookie(w, &http.Cookie{Name: "portal.sid", Value: "anonymous", Path: "/api-portal"})
		query := url.Values{"response_type": {"code"}, "client_id": {f.clientID}, "state": {"st"},
			"redirect_uri": {f.callbackHost + "/api-portal/acme/callback"}}
		http.Redirect(w, r, f.idp.URL+fakeIdentityPrefix+"/oauth2/authorize?"+query.Encode(), http.StatusFound)
	case "/api-portal/acme/callback":
		if f.sessionOf(r) != "anonymous" || r.URL.Query().Get("code") != "the-code" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		session := "signed-in-" + strconv.Itoa(f.signIns)
		f.signIns++
		f.sessions[session] = true
		// Like the portal, the callback sets the replaced session's CSRF cookie; the landing page sets the new one.
		http.SetCookie(w, &http.Cookie{Name: "portal.sid", Value: session, Path: "/api-portal"})
		http.SetCookie(w, &http.Cookie{Name: portalCSRFCookie, Value: "csrf-anonymous", Path: "/api-portal"})
		http.Redirect(w, r, view, http.StatusFound)
	case view:
		if f.landingStatus != 0 {
			w.WriteHeader(f.landingStatus)
			return
		}
		if session := f.sessionOf(r); f.sessions[session] {
			http.SetCookie(w, &http.Cookie{Name: portalCSRFCookie, Value: "csrf-" + session, Path: "/api-portal"})
		}
		_, _ = w.Write([]byte("<html>home</html>"))
	case view + "/applications":
		if !f.sessions[f.sessionOf(r)] {
			http.Redirect(w, r, view+"/login", http.StatusSeeOther)
			return
		}
		_, _ = w.Write([]byte("<html>applications</html>"))
	case view + "/logout":
		delete(f.sessions, f.sessionOf(r))
		http.Redirect(w, r, f.idp.URL+fakeIdentityPrefix+"/oauth2/logout", http.StatusFound)
	default:
		if strings.HasPrefix(r.URL.Path, portalAPIBasePath+"/") {
			f.serveConsumerAPI(w, r)
			return
		}
		f.t.Errorf("unexpected portal request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakePortalSite) serveIdentity(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case fakeIdentityPrefix + "/oauth2/authorize":
		// A cookie of the portal session's name, which the portal session checks must never read.
		http.SetCookie(w, &http.Cookie{Name: "portal.sid", Value: "identity-provider", Path: "/"})
		http.Redirect(w, r, f.idp.URL+"/gate/signin?executionId=exec-1&authId=auth-1", http.StatusFound)
	case fakeIdentityPrefix + "/flow/execute":
		var body map[string]any
		require.NoError(f.t, json.NewDecoder(r.Body).Decode(&body))
		f.flows = append(f.flows, body)
		require.Equal(f.t, "exec-1", body["executionId"])
		inputs, _ := body["inputs"].(map[string]any)
		switch {
		case body["action"] == nil:
			writeJSON(w, http.StatusOK, map[string]any{"executionId": "exec-1", "flowStatus": "INCOMPLETE", "challengeToken": "ch-1"})
		case body["action"] == flowActionSignUp:
			require.Equal(f.t, "ch-1", body["challengeToken"])
			writeJSON(w, http.StatusOK, map[string]any{"executionId": "exec-1", "flowStatus": "INCOMPLETE", "challengeToken": "ch-2"})
		case body["action"] == flowActionSubmit && inputs["email"] != nil:
			require.Equal(f.t, "ch-2", body["challengeToken"])
			f.users[inputs["username"].(string)] = inputs["password"].(string)
			if f.accountCreatedActions != nil {
				actions := make([]map[string]string, 0, len(f.accountCreatedActions))
				for _, ref := range f.accountCreatedActions {
					actions = append(actions, map[string]string{"ref": ref, "nextNode": "authorization"})
				}
				writeJSON(w, http.StatusOK, map[string]any{"executionId": "exec-1", "flowStatus": "INCOMPLETE", "type": "VIEW",
					"challengeToken": "ch-3", "data": map[string]any{"actions": actions}})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"executionId": "exec-1", "flowStatus": flowStatusComplete, "assertion": "the-assertion"})
		case body["action"] == flowActionContinue:
			require.Equal(f.t, "ch-3", body["challengeToken"])
			require.Contains(f.t, f.accountCreatedActions, flowActionContinue, "continue is taken only when the prompt offers it")
			writeJSON(w, http.StatusOK, map[string]any{"executionId": "exec-1", "flowStatus": flowStatusComplete, "assertion": "the-assertion"})
		case body["action"] == flowActionSubmit:
			require.Equal(f.t, "ch-1", body["challengeToken"])
			if password, known := f.users[inputs["username"].(string)]; known && password == inputs["password"] {
				writeJSON(w, http.StatusOK, map[string]any{"executionId": "exec-1", "flowStatus": flowStatusComplete, "assertion": "the-assertion"})
				return
			}
			if f.wrongPasswordStatus != http.StatusOK {
				writeJSON(w, f.wrongPasswordStatus, map[string]any{"code": "FES-1001", "message": "Invalid credentials"})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"executionId": "exec-1", "flowStatus": flowStatusError, "failureReason": "Invalid credentials"})
		default:
			f.t.Errorf("unexpected flow action %v", body["action"])
			w.WriteHeader(http.StatusBadRequest)
		}
	case fakeIdentityPrefix + "/oauth2/auth/callback":
		var body map[string]any
		require.NoError(f.t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(f.t, "auth-1", body["authId"])
		require.Equal(f.t, "the-assertion", body["assertion"])
		require.Equal(f.t, []any{}, body["sessionData"], "the callback carries a list even when the flow reported no session")
		writeJSON(w, http.StatusOK, map[string]any{"redirect_uri": f.portal.URL + "/api-portal/acme/callback?code=the-code&state=st"})
	default:
		f.t.Errorf("unexpected identity provider request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

// signInSteps returns steps whose client trusts the fake site, in a runner whose portal is the
// fake portal.
func signInSteps(t *testing.T, site *fakePortalSite) (*Steps, context.Context) {
	t.Helper()
	client := site.client()
	steps := &Steps{funnel: httpx.NewFunnel(client, 0, 0), client: client}
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	require.NoError(t, tcontext.Set(ctx, keyAPIPortalURL, site.portal.URL))
	registry := cleanup.NewRegistry(slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, registerConsumerDeleters(registry, (&Steps{client: client}).signInConsumer))
	require.NoError(t, cleanup.Install(ctx, registry))
	return steps, ctx
}

func TestViewSignInPage(t *testing.T) {
	org, view, ok := viewSignInPage("/api-portal/acme/views/default/login")
	require.True(t, ok)
	require.Equal(t, "acme", org)
	require.Equal(t, "default", view)
	for _, other := range []string{"/api-portal/login", "/api-portal/acme/views/default", "/portal/acme/views/default/login",
		"/api-portal//views/default/login", "/api-portal/acme/pages/default/login", "/api-portal/acme/views/default/login/extra"} {
		_, _, ok := viewSignInPage(other)
		require.False(t, ok, other)
	}
}

func TestIdentityBaseKeepsThePrefixAndDropsTheQuery(t *testing.T) {
	authorize, err := url.Parse("https://idp.example.test/t/acme/oauth2/authorize?client_id=c#x")
	require.NoError(t, err)
	base := identityBase(authorize)
	require.Equal(t, "https://idp.example.test/t/acme", base.String())
	require.Equal(t, "https://idp.example.test/t/acme/flow/execute", joinURLPath(base, identityFlowPath))
	require.Equal(t, "https://idp.example.test/t/acme/oauth2/authorize?client_id=c#x", authorize.String(), "the authorization URL is left as it was")
}

func TestOpenSignInFollowsThePortalToItsIdentityProvider(t *testing.T) {
	site := newFakePortalSite(t)
	steps, ctx := signInSteps(t, site)
	require.ErrorContains(t, steps.assertSentToIdentityProvider(ctx), "opened no managed API Portal")

	require.NoError(t, steps.openSignInAsVisitor(ctx))
	require.NoError(t, steps.assertSentToIdentityProvider(ctx))
	browser, err := scenarioBrowser(ctx)
	require.NoError(t, err)
	require.Equal(t, "acme", browser.org)
	require.Equal(t, "default", browser.view)
	published, err := httpx.Published(ctx)
	require.NoError(t, err)
	require.Equal(t, http.StatusFound, published.StatusCode, "the answer that sent the visitor away is published")

	site.clientID = ""
	require.NoError(t, steps.openSignInAsVisitor(ctx))
	require.ErrorContains(t, steps.assertSentToIdentityProvider(ctx), "names no client")
	site.clientID, site.callbackHost = "portal-client", site.idp.URL
	require.NoError(t, steps.openSignInAsVisitor(ctx))
	require.ErrorContains(t, steps.assertSentToIdentityProvider(ctx), "not to the portal")
}

func TestOpenSignInRefusesAPortalWithoutAnHTTPSURL(t *testing.T) {
	t.Setenv(cloudLocalDataPlaneEnv, "")
	site := newFakePortalSite(t)
	steps, ctx := signInSteps(t, site)
	require.NoError(t, tcontext.Set(ctx, keyAPIPortalURL, strings.Replace(site.portal.URL, "https://", "http://", 1)))
	require.ErrorContains(t, steps.openSignInAsVisitor(ctx), "https")
}

func TestRunnerConsumerSignInSignsAConsumerUpOnlyWhenTheRunnerHasNone(t *testing.T) {
	site := newFakePortalSite(t)
	steps, ctx := signInSteps(t, site)
	require.NoError(t, steps.signInRunnerConsumer(ctx), "a scenario selected alone gets the runner's consumer")
	username, _, err := consumerCredentials(ctx)
	require.NoError(t, err)
	require.Contains(t, site.users, username)
	registry, err := cleanup.Of(ctx)
	require.NoError(t, err)
	require.Contains(t, pendingOf(registry, kindConsumerLeftovers), username, "the consumer's portal items are the runner's to clean up")
	users := len(site.users)
	require.NoError(t, steps.signInRunnerConsumer(ctx))
	again, _, err := consumerCredentials(ctx)
	require.NoError(t, err)
	require.Equal(t, username, again, "a later scenario signs the same consumer in")
	require.Len(t, site.users, users, "and signs no one else up")
}

func TestRunnerConsumerSignInRecoversFromASignUpThatDidNotFinish(t *testing.T) {
	// The account was created, but the flow did not finish: its credentials work.
	site := newFakePortalSite(t)
	site.accountCreatedActions = []string{}
	steps, ctx := signInSteps(t, site)
	require.Error(t, steps.signUpConsumer(ctx))
	username, _, err := consumerCredentials(ctx)
	require.NoError(t, err)
	site.accountCreatedActions = nil
	users := len(site.users)
	require.NoError(t, steps.signInRunnerConsumer(ctx), "the account the unfinished sign-up created is signed in")
	again, _, err := consumerCredentials(ctx)
	require.NoError(t, err)
	require.Equal(t, username, again)
	require.Len(t, site.users, users, "no second consumer is signed up")
	registry, err := cleanup.Of(ctx)
	require.NoError(t, err)
	require.Contains(t, pendingOf(registry, kindConsumerLeftovers), username, "its portal items are swept with the runner")

	// The identity provider refused the sign-up, so no account holds its credentials.
	site = newFakePortalSite(t)
	site.accountCreatedActions = []string{}
	steps, ctx = signInSteps(t, site)
	require.Error(t, steps.signUpConsumer(ctx))
	refused, _, err := consumerCredentials(ctx)
	require.NoError(t, err)
	delete(site.users, refused)
	site.accountCreatedActions = nil
	require.NoError(t, steps.signInRunnerConsumer(ctx), "a refused sign-in signs a new consumer up")
	fresh, _, err := consumerCredentials(ctx)
	require.NoError(t, err)
	require.NotEqual(t, refused, fresh)
	require.Contains(t, site.users, fresh)
	require.NoError(t, steps.signInRunnerConsumer(ctx))
	require.Len(t, site.users, 1, "once confirmed, the consumer is only signed in")
}

func TestSignUpThenSignInKeepsTheConsumersSession(t *testing.T) {
	site := newFakePortalSite(t)
	steps, ctx := signInSteps(t, site)
	require.ErrorContains(t, steps.signInConsumer(ctx), "signed up no consumer")

	require.NoError(t, steps.signUpConsumer(ctx))
	username, password, err := consumerCredentials(ctx)
	require.NoError(t, err)
	require.Equal(t, password, site.users[username])
	require.Equal(t, []any{nil, flowActionSignUp, flowActionSubmit}, flowActions(site.flows))
	require.Equal(t, username+"@example.com", site.flows[2]["inputs"].(map[string]any)["email"])
	require.NoError(t, steps.assertConsumerSignedIn(ctx))
	require.NoError(t, steps.assertVisitorWithoutSessionSentToSignIn(ctx))
	require.ErrorContains(t, steps.assertConsumerNotSignedIn(ctx), "was not refused")

	site.flows = nil
	require.NoError(t, steps.signInConsumer(ctx))
	require.Equal(t, []any{nil, flowActionSubmit}, flowActions(site.flows))
	require.NoError(t, steps.assertConsumerSignedIn(ctx))
	require.ErrorContains(t, steps.assertSignInRefused(ctx), "accepted the sign-in")
	browser, err := scenarioBrowser(ctx)
	require.NoError(t, err)
	require.Len(t, browser.setCookies["portal.sid"], 2, "the portal's sign-in and callback each record its cookie")
	for _, line := range browser.setCookies["portal.sid"] {
		require.NotContains(t, line.raw, "identity-provider", "only the portal's own cookies are recorded")
		require.True(t, strings.HasPrefix(line.path, "/api-portal"), line.path)
	}
}

func TestSignUpContinuesPastThePromptThatConfirmsTheAccount(t *testing.T) {
	site := newFakePortalSite(t)
	site.accountCreatedActions = []string{flowActionContinue}
	steps, ctx := signInSteps(t, site)

	require.NoError(t, steps.signUpConsumer(ctx))
	require.Equal(t, []any{nil, flowActionSignUp, flowActionSubmit, flowActionContinue}, flowActions(site.flows))
	require.Nil(t, site.flows[3]["inputs"], "continue submits no inputs")
	require.NoError(t, steps.assertConsumerSignedIn(ctx))

	site.flows = nil
	require.NoError(t, steps.signInConsumer(ctx), "the consumer the flow created signs in again")
	require.Equal(t, []any{nil, flowActionSubmit}, flowActions(site.flows))
}

func TestSignUpFailsWhenThePromptThatConfirmsTheAccountOffersNoWayOn(t *testing.T) {
	site := newFakePortalSite(t)
	site.accountCreatedActions = []string{}
	steps, ctx := signInSteps(t, site)

	err := steps.signUpConsumer(ctx)
	require.ErrorContains(t, err, "refused the consumer's sign-in: the flow ended as INCOMPLETE")
	require.Equal(t, []any{nil, flowActionSignUp, flowActionSubmit}, flowActions(site.flows), "an action the prompt does not offer is not sent")
}

func TestOnlyOptionalActionsFollow(t *testing.T) {
	require.True(t, onlyOptional(nil), "no action follows")
	require.True(t, onlyOptional([]flowAction{{action: flowActionContinue, optional: true}}))
	require.False(t, onlyOptional([]flowAction{{action: flowActionContinue, optional: true}, {action: flowActionSubmit}}))
}

func TestFlowStepOffersOnlyTheActionsItsPromptLists(t *testing.T) {
	var step identityFlowStep
	require.NoError(t, json.Unmarshal([]byte(`{"flowStatus":"INCOMPLETE","data":{"actions":[{"ref":"action_001","nextNode":"credentials_auth"}]}}`), &step))
	require.True(t, step.offers(flowActionSubmit))
	require.False(t, step.offers(flowActionContinue))
	require.False(t, identityFlowStep{}.offers(flowActionSubmit), "a step without a prompt offers nothing")
}

func flowActions(flows []map[string]any) []any {
	actions := make([]any, 0, len(flows))
	for _, flow := range flows {
		actions = append(actions, flow["action"])
	}
	return actions
}

func TestAWrongPasswordIsRefusedAndLeavesNoSession(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusBadRequest, http.StatusUnauthorized} {
		site := newFakePortalSite(t)
		site.wrongPasswordStatus = status
		steps, ctx := signInSteps(t, site)
		require.NoError(t, steps.signUpConsumer(ctx))
		_, password, err := consumerCredentials(ctx)
		require.NoError(t, err)

		require.NoError(t, steps.trySignInWithWrongPassword(ctx), "a refusal is the identity provider's answer, not a step failure")
		require.NoError(t, steps.assertSignInRefused(ctx))
		require.NoError(t, steps.assertConsumerNotSignedIn(ctx))
		err = steps.signInConsumer(ctx)
		require.NoError(t, err, "the right password still signs the consumer in")

		require.NoError(t, steps.trySignInWithWrongPassword(ctx))
		err = requireSignInAccepted(ctx)
		require.ErrorContains(t, err, "refused the consumer's sign-in")
		require.NotContains(t, err.Error(), password, "an error never repeats the consumer's password")
	}
}

func TestSignOutEndsTheConsumersSession(t *testing.T) {
	site := newFakePortalSite(t)
	steps, ctx := signInSteps(t, site)
	require.ErrorContains(t, steps.signOutConsumer(ctx), "opened no managed API Portal")
	require.NoError(t, steps.signUpConsumer(ctx))
	require.NoError(t, steps.assertConsumerSignedIn(ctx))
	require.NoError(t, steps.signOutConsumer(ctx))
	require.NoError(t, steps.assertConsumerNotSignedIn(ctx))
	require.ErrorContains(t, steps.assertConsumerSignedIn(ctx), "could not open")
}

var stepKeyword = regexp.MustCompile(`^(Given|When|Then|And|But|\*) (.+)$`)

// featureSteps returns the text of every step a feature file runs, with each Scenario Outline
// expanded once per Examples row.
func featureSteps(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var steps, block []string
	var examples [][]string
	inExamples := false
	flush := func() {
		if len(examples) == 0 {
			steps = append(steps, block...)
		}
		for _, row := range examples[min(1, len(examples)):] {
			for _, step := range block {
				for i, name := range examples[0] {
					step = strings.ReplaceAll(step, "<"+name+">", row[i])
				}
				steps = append(steps, step)
			}
		}
		block, examples, inExamples = nil, nil, false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "Background:"), strings.HasPrefix(line, "Scenario:"),
			strings.HasPrefix(line, "Scenario Outline:"):
			flush()
		case strings.HasPrefix(line, "Examples:"):
			inExamples = true
		case strings.HasPrefix(line, "|") && inExamples:
			cells := strings.Split(strings.Trim(line, "|"), "|")
			for i := range cells {
				cells[i] = strings.TrimSpace(cells[i])
			}
			examples = append(examples, cells)
		default:
			if match := stepKeyword.FindStringSubmatch(line); match != nil {
				block = append(block, match[2])
			}
		}
	}
	flush()
	return steps
}

// stepsWithoutFeature are defined and unit tested but no feature runs them yet.
var stepsWithoutFeature = map[string]bool{
	`^I rotate the synthetic secret$`:                               true,
	`^I read the synthetic secret$`:                                 true,
	`^I list the secrets$`:                                          true,
	`^the response should not reveal the synthetic secret's value$`: true,
	`^the synthetic secret should be described by a hash$`:          true,
	`^a "([^"]*)" request to "([^"]*)" should echo the header "([^"]*)" with the rotated secret value$`: true,
	`^I create synthetic APIP projects until the organisation refuses one$`:                             true,
}

func TestEveryFeatureStepMatchesExactlyOneDefinition(t *testing.T) {
	definitions := (&Steps{}).stepDefinitions()
	patterns := make([]*regexp.Regexp, len(definitions))
	seen := map[string]bool{}
	for i, definition := range definitions {
		require.False(t, seen[definition.pattern], "duplicate step pattern %s", definition.pattern)
		seen[definition.pattern] = true
		patterns[i] = regexp.MustCompile(definition.pattern)
	}
	features, err := filepath.Glob(filepath.Join("..", "..", "features", "*.feature"))
	require.NoError(t, err)
	require.NotEmpty(t, features)
	used := make([]bool, len(patterns))
	for _, feature := range features {
		for _, step := range featureSteps(t, feature) {
			matches := 0
			for i, pattern := range patterns {
				if pattern.MatchString(step) {
					matches++
					used[i] = true
				}
			}
			require.Equal(t, 1, matches, "%s: step %q matches %d definitions", filepath.Base(feature), step, matches)
		}
	}
	for i, definition := range definitions {
		require.True(t, used[i] || stepsWithoutFeature[definition.pattern], "step %s is used by no feature", definition.pattern)
	}
}

func TestFeatureStepsExpandsOutlines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "outline.feature")
	require.NoError(t, os.WriteFile(path, []byte(`Feature: f
  Background:
    Given a start
  Scenario Outline: o
    When I <action> it
      | key | value |
    Then it is <status>

    Examples:
      | action | status |
      | open   | 200    |
      | close  | 409    |
  Scenario: s
    * a last step
`), 0o600))
	require.Equal(t, []string{
		"a start", "I open it", "it is 200", "I close it", "it is 409", "a last step",
	}, featureSteps(t, path))
}

func TestTableValues(t *testing.T) {
	values, err := tableValues(nil)
	require.NoError(t, err)
	require.Empty(t, values)

	values, err = tableValues(valuesTable(t, []string{" displayName ", "Edited"}, []string{"docIds", "[]"}))
	require.NoError(t, err)
	require.Equal(t, map[string]string{"displayName": "Edited", "docIds": "[]"}, values)

	for name, table := range map[string]*godog.Table{
		"three cells": valuesTable(t, []string{"a", "b", "c"}),
		"empty key":   valuesTable(t, []string{" ", "b"}),
		"duplicate":   valuesTable(t, []string{"a", "b"}, []string{"a", "c"}),
	} {
		_, err := tableValues(table)
		require.Error(t, err, name)
	}
}

func TestRefusedCreate(t *testing.T) {
	for status, want := range map[int]bool{
		http.StatusCreated: false, http.StatusBadRequest: true, http.StatusConflict: true,
		http.StatusInternalServerError: false, http.StatusBadGateway: false,
	} {
		require.Equal(t, want, refusedCreate(&httpx.Response{StatusCode: status}), status)
	}
}

func TestPlanBody(t *testing.T) {
	body := planBody("plan-1", "INACTIVE")
	require.Equal(t, "plan-1", body["id"])
	require.Equal(t, "Synthetic plan-1", body["displayName"])
	require.Equal(t, "INACTIVE", body["status"])
	require.Len(t, body["limits"], 1)
}

func TestDraftBody(t *testing.T) {
	body, err := draftBody("api-1", "plan-1", nil)
	require.NoError(t, err)
	require.Equal(t, map[string]any{
		"displayName": "Synthetic api-1", "version": "1.0.0", "subscriptionPlanIds": []string{"plan-1"},
	}, body)

	body, err = draftBody("api-1", "plan-1", map[string]string{
		"displayName": "Edited", "description": "d", "subscriptionPlanIds": `["a", "b"]`, "docIds": "[]",
	})
	require.NoError(t, err)
	require.Equal(t, "Edited", body["displayName"])
	require.Equal(t, "d", body["description"])
	require.Equal(t, []string{"a", "b"}, body["subscriptionPlanIds"])
	require.Equal(t, []string{}, body["docIds"])

	_, err = draftBody("api-1", "plan-1", map[string]string{"docIds": "doc-1"})
	require.ErrorContains(t, err, "JSON array")
	_, err = draftBody("api-1", "plan-1", map[string]string{"docIds": `[1]`})
	require.ErrorContains(t, err, "JSON array")
	_, err = draftBody("api-1", "plan-1", map[string]string{"visibleRoles": "[]"})
	require.ErrorContains(t, err, "unsupported draft field")
	labelled, err := draftBody("api-1", "plan-1", map[string]string{"labels": `["partner"]`})
	require.NoError(t, err)
	require.Equal(t, []string{"partner"}, labelled["labels"], "a publication carries the portal labels it is listed under")
}

func TestActiveAPIPortalID(t *testing.T) {
	id, err := activeAPIPortalID([]map[string]any{
		{"id": "", "status": "active"},
		{"id": "syn-portal-abc-1", "status": "active"},
		{"id": "going", "status": portalStatusDeleting},
		{"id": "live-portal", "status": "active"},
	}, "")
	require.NoError(t, err)
	require.Equal(t, "live-portal", id, "a portal a scenario created, or one being deleted, is never the one to publish to")

	_, err = activeAPIPortalID(nil, "")
	require.ErrorContains(t, err, "no managed API Portal")
	_, err = activeAPIPortalID([]map[string]any{{"id": "syn-portal-abc-1", "status": "active"}}, "")
	require.ErrorContains(t, err, "no managed API Portal that a scenario did not create")
	_, err = activeAPIPortalID([]map[string]any{{"id": "failed-portal", "status": "failed"}}, "")
	require.ErrorContains(t, err, `"failed-portal" is failed`)

	// The suite's portal failed while another team's stays active: no portal is used, with or
	// without the pin, so a scenario can never reach the other team's portal.
	twoPortals := []map[string]any{
		{"id": "apip-test-portal", "status": "failed"},
		{"id": "apip-monitors-portal", "status": "active"},
	}
	_, err = activeAPIPortalID(twoPortals, "")
	require.ErrorContains(t, err, "has 2 managed API Portals")
	require.ErrorContains(t, err, cloudAPIPortalPinEnv)
	_, err = activeAPIPortalID(twoPortals, "apip-test-portal")
	require.ErrorContains(t, err, `"apip-test-portal" is failed`)
	_, err = activeAPIPortalID(twoPortals, "no-such-portal")
	require.ErrorContains(t, err, `"no-such-portal", which the organisation does not have`)
	_, err = activeAPIPortalID([]map[string]any{{"id": "apip-test-portal", "status": portalStatusDeleting}}, "apip-test-portal")
	require.ErrorContains(t, err, `"apip-test-portal", which is being deleted`, "a pin on a deleting portal says why it is not used")
	_, err = activeAPIPortalID([]map[string]any{{"id": "syn-portal-abc-1", "status": "active"}}, "syn-portal-abc-1")
	require.ErrorContains(t, err, `"syn-portal-abc-1", which a scenario created`)
	twoPortals[0]["status"] = "active"
	id, err = activeAPIPortalID(twoPortals, "apip-test-portal")
	require.NoError(t, err)
	require.Equal(t, "apip-test-portal", id, "the pin picks the suite's portal among several")
}

func TestPublicationTargetPathAndID(t *testing.T) {
	target := publicationTarget{portal: "portal 1", apiType: "rest-api", api: "api/1"}
	require.Equal(t, "/api-portals/portal%201/apis/rest-api/api%2F1/publish", target.path("/publish"))

	target = publicationTarget{portal: "portal-1", apiType: "graphql-api", api: "api-1"}
	parts, err := splitPublicationID(target.id())
	require.NoError(t, err)
	require.Equal(t, []string{"portal-1", "graphql-api", "api-1"}, parts)

	for _, id := range []string{"", "a/b", "a/b/c/d", "a//c", "/b/c"} {
		_, err := splitPublicationID(id)
		require.Error(t, err, id)
	}
}

func TestTargetOf(t *testing.T) {
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	_, err := targetOf(ctx, "synthetic REST API")
	require.Error(t, err)

	local, ok := tcontext.LocalOf(ctx)
	require.True(t, ok)
	local.Set(keyAPIPortalID, "portal-1")
	local.Set(keyAPIID, "rest-1")
	local.Set(keyGraphQLAPIID, "graphql-1")

	target, err := targetOf(ctx, "synthetic REST API")
	require.NoError(t, err)
	require.Equal(t, publicationTarget{portal: "portal-1", apiType: "rest-api", api: "rest-1"}, target)
	target, err = targetOf(ctx, "synthetic GraphQL API")
	require.NoError(t, err)
	require.Equal(t, publicationTarget{portal: "portal-1", apiType: "graphql-api", api: "graphql-1"}, target)
	_, err = targetOf(ctx, "synthetic MCP server")
	require.ErrorContains(t, err, "unsupported publication subject")
}

func TestUnpublishSettled(t *testing.T) {
	for name, tc := range map[string]struct {
		resp *httpx.Response
		want bool
	}{
		"unpublished":       {&httpx.Response{StatusCode: http.StatusNoContent}, true},
		"no API":            {&httpx.Response{StatusCode: http.StatusNotFound, Body: []byte(`{"code":"API_NOT_FOUND"}`)}, false},
		"no portal":         {&httpx.Response{StatusCode: http.StatusNotFound, Body: []byte(`{"code":"API_PORTAL_NOT_FOUND"}`)}, true},
		"unreadable 404":    {&httpx.Response{StatusCode: http.StatusNotFound, Body: []byte(`not json`)}, true},
		"nothing published": {&httpx.Response{StatusCode: http.StatusConflict, Body: []byte(`{"code":"PUBLICATION_STATE_CONFLICT"}`)}, true},
		"portal conflict":   {&httpx.Response{StatusCode: http.StatusConflict, Body: []byte(`{"code":"PUBLICATION_PORTAL_CONFLICT"}`)}, false},
		"unreadable":        {&httpx.Response{StatusCode: http.StatusConflict, Body: []byte(`not json`)}, false},
		"server error":      {&httpx.Response{StatusCode: http.StatusServiceUnavailable}, false},
	} {
		require.Equal(t, tc.want, unpublishSettled(tc.resp), name)
	}
}

func TestCleanupRequests(t *testing.T) {
	method, path, settled, err := unpublishRequest("portal-1/rest-api/api-1")
	require.NoError(t, err)
	require.Equal(t, http.MethodPost, method)
	require.Equal(t, "/api-portals/portal-1/apis/rest-api/api-1/unpublish", path)
	require.True(t, settled(&httpx.Response{StatusCode: http.StatusNoContent}))

	method, path, settled, err = deleteDocumentRequest("rest-api/api-1/doc-1")
	require.NoError(t, err)
	require.Equal(t, http.MethodDelete, method)
	require.Equal(t, "/apis/rest-api/api-1/docs/doc-1", path)
	require.True(t, settled(&httpx.Response{StatusCode: http.StatusNotFound}))
	require.False(t, settled(&httpx.Response{StatusCode: http.StatusConflict}))

	_, _, _, err = unpublishRequest("malformed")
	require.Error(t, err)
	_, _, _, err = deleteDocumentRequest("malformed")
	require.Error(t, err)
}

func TestSummaryStatusIs(t *testing.T) {
	items := []map[string]any{
		{"apiPortalId": "other", "status": "NOT_PUBLISHED"},
		{"apiPortalId": "portal-1", "status": "PUBLISHED"},
	}
	require.NoError(t, summaryStatusIs(items, "portal-1", "PUBLISHED"))
	require.ErrorContains(t, summaryStatusIs(items, "portal-1", "DEPRECATED"), "want DEPRECATED")
	require.ErrorContains(t, summaryStatusIs(items, "missing", "PUBLISHED"), "do not list")
	require.Error(t, summaryStatusIs(nil, "portal-1", "PUBLISHED"))
}

func TestSelectionIDs(t *testing.T) {
	publication := map[string]any{"subscriptionPlans": []any{
		map[string]any{"id": "plan-1"}, map[string]any{"displayName": "no id"}, "not a selection",
		map[string]any{"id": "plan-2"},
	}}
	require.Equal(t, []string{"plan-1", "plan-2"}, selectionIDs(publication, "subscriptionPlans"))
	require.Empty(t, selectionIDs(publication, "documents"))
	require.Empty(t, selectionIDs(map[string]any{"documents": "wrong"}, "documents"))
}

func TestDefinitionFor(t *testing.T) {
	body, contentType, err := definitionFor("valid", "graphql-api", "api-1")
	require.NoError(t, err)
	require.Equal(t, "application/graphql", contentType)
	require.Equal(t, graphQLSchema, string(body))

	for _, tc := range []struct{ kind, apiType string }{{"valid", "rest-api"}, {"OpenAPI", "graphql-api"}} {
		body, contentType, err = definitionFor(tc.kind, tc.apiType, "api-1")
		require.NoError(t, err)
		require.Equal(t, "application/json", contentType)
		var document map[string]any
		require.NoError(t, json.Unmarshal(body, &document))
		require.Equal(t, "3.0.3", document["openapi"])
		require.Equal(t, "api-1", document["info"].(map[string]any)["title"])
	}

	body, _, err = definitionFor("invalid", "rest-api", "api-1")
	require.NoError(t, err)
	require.NotContains(t, string(body), "openapi")
	_, _, err = definitionFor("missing", "rest-api", "api-1")
	require.ErrorContains(t, err, "unsupported definition")
}

func TestForgedTokenIsAnUnsignedJWT(t *testing.T) {
	parts := strings.Split(forgedToken(), ".")
	require.Len(t, parts, 3)
	header, err := base64.RawURLEncoding.DecodeString(parts[0])
	require.NoError(t, err)
	require.JSONEq(t, `{"alg":"RS256","typ":"JWT"}`, string(header))
	claims, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(claims, &decoded))
	require.Greater(t, decoded["exp"], float64(time.Now().Unix()))
	require.NotEmpty(t, parts[2])
}

func TestThumbnailFormHoldsAPNG(t *testing.T) {
	body, contentType, err := thumbnailForm()
	require.NoError(t, err)
	_, params, err := mime.ParseMediaType(contentType)
	require.NoError(t, err)
	part, err := multipart.NewReader(bytes.NewReader(body), params["boundary"]).NextPart()
	require.NoError(t, err)
	require.Equal(t, "file", part.FormName())
	require.Equal(t, "image/png", part.Header.Get("Content-Type"))
	_, err = png.Decode(part)
	require.NoError(t, err)
}

func TestMultipartFields(t *testing.T) {
	body, contentType, err := multipartFields([][2]string{{"metadata", `{"id":"api-1"}`}})
	require.NoError(t, err)
	_, params, err := mime.ParseMediaType(contentType)
	require.NoError(t, err)
	form, err := multipart.NewReader(bytes.NewReader(body), params["boundary"]).ReadForm(1 << 20)
	require.NoError(t, err)
	require.Equal(t, []string{`{"id":"api-1"}`}, form.Value["metadata"])
}

func TestLandingPageCarriesRawHTML(t *testing.T) {
	require.Contains(t, landingPage, "<script>")
	require.Contains(t, landingPage, landingPageText)
}

func TestAssertCloudResponseStatusAndErrorCode(t *testing.T) {
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	steps := &Steps{}
	require.Error(t, steps.assertCloudResponseStatus(ctx, http.StatusOK))

	funnel := httpx.NewFunnel(httpx.NewClient(httpx.Options{}), 0, 0)
	require.NoError(t, funnel.Publish(ctx, &httpx.Response{
		StatusCode: http.StatusConflict, Body: []byte(`{"code":"PUBLICATION_STATE_CONFLICT"}`),
	}))
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusConflict))
	require.ErrorContains(t, steps.assertCloudResponseStatus(ctx, http.StatusOK), "expected response status 200")
	require.NoError(t, steps.assertCloudErrorCode(ctx, "PUBLICATION_STATE_CONFLICT"))
	require.ErrorContains(t, steps.assertCloudErrorCode(ctx, "DRAFT_NOT_FOUND"), "expected error code")

	require.NoError(t, funnel.Publish(ctx, &httpx.Response{StatusCode: http.StatusUnauthorized, Body: []byte(`{}`)}))
	require.ErrorContains(t, steps.assertCloudErrorCode(ctx, "UNAUTHORIZED"), "reading the error code")
}

// skipWhilePortalCreationIsOff skips a test that builds a portal while starterCreatesPortal is false.
func skipWhilePortalCreationIsOff(t *testing.T) {
	t.Helper()
	if !starterCreatesPortal {
		t.Skip("the starter does not create a portal while starterCreatesPortal is false")
	}
}

func TestStarterSkipsThePortalScenariosAndFailsTheRunInsteadOfCreatingAPortalWhileCreationIsOff(t *testing.T) {
	if starterCreatesPortal {
		t.Skip("the starter creates a portal")
	}
	platform := &starterPlatform{noPortals: true, portalActiveAt: 1}
	starter := starterAgainst(t, platform)

	require.ErrorIs(t, starter.checkScenario(context.Background(), "a portal scenario", []precondition{preAPIPortal}), godog.ErrSkip)

	require.Empty(t, platform.createdPortals, "no portal is created")
	require.ErrorContains(t, starter.Failures(), "the starter does not create one", "a portal that is not found fails the run")
	require.Contains(t, strings.Join(starter.Report(), "\n"), "api-portal could not be prepared, 1 scenario(s) skipped")

	existing := &starterPlatform{portals: []map[string]any{{"id": "acme-portal", "status": "active"}}}
	require.NoError(t, starterAgainst(t, existing).checkScenario(context.Background(), "a portal scenario", []precondition{preAPIPortal}),
		"an active portal the organisation has is still used")
}

func ensurePortalForTest(t *testing.T, platform *starterPlatform) (portalOutcome, error) {
	return ensurePinnedPortalForTest(t, platform, "")
}

func ensurePinnedPortalForTest(t *testing.T, platform *starterPlatform, pin string) (portalOutcome, error) {
	return ensureDefaultPortal(context.Background(), platform.api(t), defaultPortalName+"-abcde234", pin, slog.Default())
}

func TestEnsureDefaultPortalLeavesAnActivePortalAlone(t *testing.T) {
	platform := &starterPlatform{portals: []map[string]any{{"id": "acme-portal", "status": "active"}}}
	got, err := ensurePortalForTest(t, platform)
	require.NoError(t, err)
	require.Equal(t, portalOutcome{ID: "acme-portal"}, got)
	require.Empty(t, platform.createdPortals, "an organisation with a portal gets no second one")
}

func TestEnsureDefaultPortalNeverPassesOverTheSuitesPortalForAnother(t *testing.T) {
	portals := []map[string]any{
		{"id": "broken", "status": "failed"},
		{"id": "monitors-portal", "status": "active"},
	}
	_, err := ensurePortalForTest(t, &starterPlatform{portals: portals})
	require.ErrorContains(t, err, "has 2 managed API Portals", "two portals and no pin: the suite cannot tell its own")
	require.ErrorContains(t, err, cloudAPIPortalPinEnv)

	_, err = ensurePinnedPortalForTest(t, &starterPlatform{portals: portals}, "broken")
	require.ErrorContains(t, err, `"broken" is failed`, "the pinned portal is failed, and no other is used")

	got, err := ensurePinnedPortalForTest(t, &starterPlatform{portals: portals}, "monitors-portal")
	require.NoError(t, err)
	require.Equal(t, portalOutcome{ID: "monitors-portal"}, got, "the pin is taken as named")
}

func TestEnsureDefaultPortalWaitsForAPortalThatIsBeingBuilt(t *testing.T) {
	platform := &starterPlatform{noPortals: true, portalActiveAt: 3, portals: []map[string]any{
		{"id": "building", "status": "pending"},
	}}
	got, err := ensurePortalForTest(t, platform)
	require.NoError(t, err)
	require.Equal(t, portalOutcome{ID: "building"}, got, "a portal that is being built is waited for, not created again")
	require.Empty(t, platform.createdPortals)
	require.GreaterOrEqual(t, platform.portalPolls, 3)
}

func TestEnsureDefaultPortalCreatesOneWhenTheOrganisationHasNone(t *testing.T) {
	skipWhilePortalCreationIsOff(t)
	platform := &starterPlatform{noPortals: true, portalActiveAt: 2}
	got, err := ensurePortalForTest(t, platform)
	require.NoError(t, err)
	require.Equal(t, portalOutcome{ID: "dap-abcde234", Created: true}, got)
	require.Len(t, platform.createdPortals, 1)
	require.Equal(t, "dap-abcde234", platform.createdPortals[0]["name"])
	require.Equal(t, "dap-abcde234", platform.createdPortals[0]["handle"])
	require.GreaterOrEqual(t, platform.portalPolls, 2, "the portal is waited for until it is active")
}

func TestEnsureDefaultPortalFailsOnABrokenPortalInsteadOfReplacingIt(t *testing.T) {
	platform := &starterPlatform{noPortals: true, portalActiveAt: 1, portals: []map[string]any{
		{"id": "broken", "status": "failed"},
		{"id": "going", "status": "deleting"},
	}}
	_, err := ensurePortalForTest(t, platform)
	require.ErrorContains(t, err, `"broken" is failed`, "a portal being deleted does not count, a failed one does")
	require.Empty(t, platform.createdPortals, "a broken portal is reported, never bypassed with a new one")
}

func TestEnsureDefaultPortalStopsAtOnceWhenThePortalFails(t *testing.T) {
	skipWhilePortalCreationIsOff(t)
	platform := &starterPlatform{noPortals: true, portalFails: true}
	_, err := ensurePortalForTest(t, platform)
	require.ErrorContains(t, err, "failed to provision")
}

func TestEnsureDefaultPortalDoesNotWaitForAPortalAConflictLeftNowhere(t *testing.T) {
	skipWhilePortalCreationIsOff(t)
	platform := &starterPlatform{noPortals: true, portalCreateAs: http.StatusConflict, portalAbsent: true}
	_, err := ensurePortalForTest(t, platform)
	require.ErrorContains(t, err, "creating the managed API Portal")
	require.ErrorContains(t, err, "409")
}

func TestEnsureDefaultPortalWaitsForThePortalAConflictPointsAt(t *testing.T) {
	skipWhilePortalCreationIsOff(t)
	platform := &starterPlatform{noPortals: true, portalCreateAs: http.StatusConflict, portalActiveAt: 1}
	got, err := ensurePortalForTest(t, platform)
	require.NoError(t, err)
	require.Equal(t, "dap-abcde234", got.ID)
}

func TestStarterUsesThePortalTheOrganisationAlreadyHas(t *testing.T) {
	platform := &starterPlatform{paths: developmentPipeline(), activeAt: 1,
		portals: []map[string]any{{"id": "acme-portal", "status": "active"}}}
	starter := starterAgainst(t, platform)

	require.NoError(t, starter.checkScenario(context.Background(), "a portal scenario", []precondition{preAPIPortal}))

	require.Empty(t, platform.createdPortals)
	id, created := starter.Portal()
	require.Equal(t, "acme-portal", id)
	require.False(t, created)
}

func TestStarterPortalHandleIsValid(t *testing.T) {
	starter, err := NewStarter()
	require.NoError(t, err)
	handle := starter.portalName()
	require.GreaterOrEqual(t, len(handle), 3)
	require.LessOrEqual(t, len(handle), 40)
	require.Regexp(t, `^[a-z0-9-]+$`, handle)
}

func TestFinalizerEmptiesThePortalsAndNeverDeletesThePortalTheStarterBuilt(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	stub := newLeftoverStub()
	stub.lists["/managed-api-portals"] = []map[string]any{
		{"id": "dap-abcde234", "name": "dap-abcde234", "handle": "dap-abcde234", "status": "active"},
		{"id": "acme-portal", "name": "Acme portal", "handle": "acme-portal", "status": "active"},
	}
	stub.published = map[string]bool{
		"/api-portals/dap-abcde234/apis/rest-api/syn-api-abcde234-1/publication": true,
		"/api-portals/acme-portal/apis/rest-api/syn-api-abcde234-1/publication":  true,
		"/api-portals/acme-portal/apis/rest-api/ops-api/publication":             true,
	}
	topo := cloudAPIStub(t, stub.handler)
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)
	finalizer := NewFinalizer()
	finalizer.Watch(base, "abcde234")

	removed, err := finalizer.Finalize(context.Background())
	require.NoError(t, err)
	require.Contains(t, removed, "portal-publications/dap-abcde234/rest-api/syn-api-abcde234-1")
	require.Contains(t, removed, "portal-publications/acme-portal/rest-api/syn-api-abcde234-1", "the run's listing leaves a portal it did not build")
	for _, id := range removed {
		require.NotContains(t, id, "ops-api", "a listing the run did not create stays")
		require.NotEqual(t, "managed-api-portals/dap-abcde234", id, "the starter's portal is emptied, never deleted")
		require.NotEqual(t, "managed-api-portals/acme-portal", id)
	}
	for _, id := range stub.deleted {
		require.False(t, strings.HasPrefix(id, "managed-api-portals/dap-") || id == "managed-api-portals/acme-portal", id)
	}
}

func TestSendDefectiveCreateBodyRegistersThePortalAndDropsItWhenRefused(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	for _, tc := range []struct {
		defect string
		check  func(t *testing.T, raw []byte)
	}{
		{"an unknown field", func(t *testing.T, raw []byte) {
			var body map[string]any
			require.NoError(t, json.Unmarshal(raw, &body))
			require.Equal(t, true, body["unexpected"])
		}},
		{"an organization field", func(t *testing.T, raw []byte) {
			var body map[string]any
			require.NoError(t, json.Unmarshal(raw, &body))
			require.Contains(t, body, "organization")
		}},
		{"a name that is not text", func(t *testing.T, raw []byte) {
			var body map[string]any
			require.NoError(t, json.Unmarshal(raw, &body))
			require.EqualValues(t, 42, body["name"])
		}},
		{"malformed JSON", func(t *testing.T, raw []byte) {
			require.False(t, json.Valid(raw))
		}},
	} {
		t.Run(tc.defect, func(t *testing.T) {
			var registeredAtRequest []string
			var registry *cleanup.Registry
			status := http.StatusBadRequest
			steps, ctx, _, reg := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				tc.check(t, raw)
				registeredAtRequest = registeredPortals(registry)
				writeJSON(w, status, map[string]string{"code": "invalid_request"})
			})
			registry = reg
			require.NoError(t, steps.sendDefectiveCreateBody(ctx, tc.defect))
			require.Len(t, registeredAtRequest, 1, "the portal is registered before the request")
			require.Empty(t, registeredPortals(registry), "a refused portal is dropped from cleanup")

			status = http.StatusAccepted
			require.NoError(t, steps.sendDefectiveCreateBody(ctx, tc.defect))
			require.Len(t, registeredPortals(registry), 1, "a portal the platform took against expectation stays registered")
		})
	}
	steps, ctx, _, _ := cloudSteps(t, func(http.ResponseWriter, *http.Request) {})
	require.ErrorContains(t, steps.sendDefectiveCreateBody(ctx, "no such defect"), "the defects are")
}

func TestPortalUpdateBodyTypesTheFields(t *testing.T) {
	body, err := portalUpdateBody(map[string]string{"name": "New", "description": "", "selfSignup": "false", "loginEnvironment": "dev"})
	require.NoError(t, err)
	require.Equal(t, map[string]any{"name": "New", "description": "", "selfSignup": false, "loginEnvironment": "dev"}, body)

	_, err = portalUpdateBody(map[string]string{"selfSignup": "maybe"})
	require.ErrorContains(t, err, "true or false")
	_, err = portalUpdateBody(map[string]string{"handle": "x"})
	require.ErrorContains(t, err, "unsupported managed API Portal update field")
}

func TestUpdateRunnerPortalPutsTheTableToThePortalAfterRecordingItsSettings(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var puts []map[string]any
	steps, ctx, _, registry := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, managedPortalsCollection+"/portal-1", r.URL.Path)
		if r.Method == http.MethodGet {
			require.Empty(t, puts, "the settings are read before the first change")
			writeJSON(w, http.StatusOK, map[string]any{"id": "portal-1", "name": "Shared", "selfSignup": true, "loginEnvironment": "development", "status": portalStatusActive})
			return
		}
		require.Equal(t, http.MethodPut, r.Method)
		var sent map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&sent))
		puts = append(puts, sent)
		writeJSON(w, http.StatusAccepted, map[string]any{"status": portalStatusPending})
	})
	local, ok := tcontext.LocalOf(ctx)
	require.True(t, ok)
	local.Set(keyAPIPortalID, "portal-1")
	require.NoError(t, steps.updateRunnerPortal(ctx, valuesTable(t, []string{"selfSignup", "false"})))
	require.NoError(t, steps.updateRunnerPortal(ctx, valuesTable(t, []string{"selfSignup", "true"})))
	require.Equal(t, []map[string]any{{"selfSignup": false}, {"selfSignup": true}}, puts)

	var restores []cleanup.Resource
	for _, resource := range registry.Pending() {
		if resource.Kind == kindPortalRestore {
			restores = append(restores, resource)
		}
	}
	require.Len(t, restores, 1, "one record per scenario and portal, however many updates")
	var record portalRestore
	require.NoError(t, json.Unmarshal([]byte(restores[0].ID), &record))
	require.Equal(t, portalRestore{Handle: "portal-1", Fields: map[string]any{"name": "Shared", "selfSignup": true, "loginEnvironment": "development"}}, record)
}

func TestRequireLastChangeSucceededNamesTheChangeThePlatformCouldNotFinish(t *testing.T) {
	require.NoError(t, requireLastChangeSucceeded([]byte(`{"id":"portal-1","lastOperation":{"type":"update","action":"selfSignup","state":"succeeded","at":"2026-12-10T10:00:00Z"}}`)))

	err := requireLastChangeSucceeded([]byte(`{"id":"portal-1","lastOperation":{"type":"update","action":"selfSignup","state":"failed","reason":"Sign-up could not be turned off. The portal keeps its setting."}}`))
	require.ErrorContains(t, err, "selfSignup")
	require.ErrorContains(t, err, "keeps its setting")

	require.ErrorContains(t, requireLastChangeSucceeded([]byte(`{"id":"portal-1","lastOperation":{"type":"update","action":"selfSignup","state":"inProgress"}}`)), "inProgress")
	require.ErrorContains(t, requireLastChangeSucceeded([]byte(`{"id":"portal-1","lastOperation":{"type":"create","state":"succeeded"}}`)), "not a change")
	require.ErrorContains(t, requireLastChangeSucceeded([]byte(`{"id":"portal-1","status":"active"}`)), "no last operation")
	require.ErrorContains(t, requireLastChangeSucceeded([]byte(`{"id":"portal-1","lastOperation":null}`)), "no last operation")
	require.Error(t, requireLastChangeSucceeded([]byte(`not json`)))
	require.Error(t, requireLastChangeSucceeded([]byte(`[]`)))
}

func TestPortalChangesNamesOnlyTheSettingsThatDiffer(t *testing.T) {
	want := portalRestore{Handle: "portal-1", Fields: map[string]any{"name": "Shared", "selfSignup": true}}
	require.Empty(t, portalChanges(map[string]any{"name": "Shared", "selfSignup": true, "status": "active"}, want))
	require.Equal(t, map[string]any{"selfSignup": true},
		portalChanges(map[string]any{"name": "Shared", "selfSignup": false}, want))
	require.Equal(t, map[string]any{"name": "Shared", "selfSignup": true}, portalChanges(map[string]any{}, want))
}

func TestRestorePortalPutsBackWhatChangedAndWaitsUntilActive(t *testing.T) {
	var mu sync.Mutex
	portal := map[string]any{"id": "portal-1", "name": "Renamed", "selfSignup": false, "status": portalStatusActive}
	var puts []map[string]any
	rebuilds := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			if portal["status"] == portalStatusPending {
				if rebuilds++; rebuilds > 1 {
					portal["status"] = portalStatusActive
				}
			}
			writeJSON(w, http.StatusOK, portal)
		case http.MethodPut:
			var sent map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&sent))
			if len(puts) == 0 {
				puts = append(puts, nil)
				writeJSON(w, http.StatusConflict, map[string]any{"code": "conflict"})
				return
			}
			puts = append(puts, sent)
			for field, value := range sent {
				portal[field] = value
			}
			portal["status"] = portalStatusPending
			writeJSON(w, http.StatusAccepted, portal)
		}
	}))
	t.Cleanup(server.Close)
	platform := organisationAPI{client: httpx.NewClient(httpx.Options{Timeout: 5 * time.Second}), base: server.URL, token: "console-token", pollInterval: retry.BaseInterval}

	record := portalRestore{Handle: "portal-1", Fields: map[string]any{"name": "Shared", "selfSignup": false}}
	require.NoError(t, restorePortal(context.Background(), platform, record))
	require.Equal(t, []map[string]any{nil, {"name": "Shared"}}, puts, "a change refused while the portal rebuilds is repeated, and only the changed setting is sent")
	require.Equal(t, portalStatusActive, portal["status"], "the restore waits until the portal is active again")

	puts = nil
	require.NoError(t, restorePortal(context.Background(), platform, record))
	require.Empty(t, puts, "a portal that already has its settings is left alone")
}

func TestDeletingAPortalRefusesThePortalThatWasNotBuiltByTheScenario(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("no request may be sent: %s %s", r.Method, r.URL.Path)
	})
	local.Set(keyAPIPortalID, "dap-abcde234")
	err := steps.deleteRunnerPortal(ctx)
	require.ErrorContains(t, err, "never the shared portal")
}

func TestPortalUpdateDefectsBreakARule(t *testing.T) {
	require.Len(t, portalUpdateDefects["a name longer than 255 characters"]["name"], portalNameMaxLength+1)
	require.Len(t, portalUpdateDefects["a description longer than 1023 characters"]["description"], portalDescriptionMaxLength+1)
	require.Empty(t, portalUpdateDefects["an empty name"]["name"])
	require.Contains(t, portalUpdateDefects["a handle"], "handle")

	_, body := portalRequestDefects["a name longer than 255 characters"]("syn-portal-1")
	require.Len(t, body["name"], portalNameMaxLength+1)
	_, body = portalRequestDefects["a description longer than 1023 characters"]("syn-portal-1")
	require.Len(t, body["description"], portalDescriptionMaxLength+1)
}

func TestRequirePortalDetailsNamesWhatIsMissing(t *testing.T) {
	complete := map[string]any{}
	for _, field := range portalDetailFields {
		complete[field] = "value"
	}
	require.NoError(t, requirePortalDetails(complete))

	delete(complete, "url")
	complete["status"] = " "
	err := requirePortalDetails(complete)
	require.ErrorContains(t, err, "url")
	require.ErrorContains(t, err, "status")
}

func TestRequireNoSecretChecksFieldNamesAndNamesTheMarkerNotTheBody(t *testing.T) {
	for _, body := range []string{
		`{"id":"syn-portal-1","name":"Synthetic","status":"active"}`,
		`{"name":"Secrets documentation","description":"The password policy and the shared key rules."}`,
		`{"list":[{"id":"a","description":"client_secret is rotated yearly"}]}`,
	} {
		require.NoError(t, requireNoSecret([]byte(body)), body)
	}
	for _, body := range []string{
		`{"sharedKey":"x"}`, `{"shared_key":"x"}`, `{"clientSecret":"x"}`, `{"dbPassword":"x"}`,
		`{"list":[{"id":"a","sharedKey":"x"}]}`, `{"nested":{"deeper":{"client_secret":"x"}}}`,
	} {
		err := requireNoSecret([]byte(body))
		require.Error(t, err, body)
		require.NotContains(t, err.Error(), `"x"`, "the error never repeats the body")
	}
	require.ErrorContains(t, requireNoSecret([]byte("not json")), "not JSON")
}

func TestAssertPortalLocationNamesTheRunnerPortal(t *testing.T) {
	steps, ctx, _, _ := cloudSteps(t, func(http.ResponseWriter, *http.Request) {})
	local, ok := tcontext.LocalOf(ctx)
	require.True(t, ok)
	local.Set(keyAPIPortalID, "syn-portal-1")
	for location, wantErr := range map[string]bool{
		"/api/v0.9/managed-api-portals/syn-portal-1": false,
		"/api/v0.9/managed-api-portals/other":        true,
		"":                                           true,
	} {
		header := http.Header{}
		if location != "" {
			header.Set("Location", location)
		}
		require.NoError(t, steps.funnel.Publish(ctx, &httpx.Response{StatusCode: http.StatusAccepted, Headers: header}))
		err := steps.assertPortalLocation(ctx)
		if wantErr {
			require.ErrorContains(t, err, "Location header", location)
		} else {
			require.NoError(t, err, location)
		}
	}
}

func TestPortalViewPathReadsTheOrganisationAndView(t *testing.T) {
	for path, want := range map[string][2]string{
		"/api-portal/acme/views/default":       {"acme", "default"},
		"/api-portal/acme/views/default/":      {"acme", "default"},
		"/api-portal/acme/views/default/login": {"acme", "default"},
	} {
		org, view, ok := portalViewPath(path)
		require.True(t, ok, path)
		require.Equal(t, want, [2]string{org, view}, path)
	}
	for _, path := range []string{"/api-portal/", "/api-portal/acme", "/api-portal/acme/views", "/other/acme/views/default", "/api-portal//views/default"} {
		_, _, ok := portalViewPath(path)
		require.False(t, ok, path)
	}
}

func TestDraftBodyTakesObjectsAndVisibility(t *testing.T) {
	body, err := draftBody("api-1", "plan-1", map[string]string{
		"agentVisibility": "HIDDEN",
		"endpoints":       `{"productionUrl":"https://prod.example.com"}`,
		"owners":          `{"businessOwner":"Pat"}`,
	})
	require.NoError(t, err)
	require.Equal(t, "HIDDEN", body["agentVisibility"])
	require.Equal(t, map[string]any{"productionUrl": "https://prod.example.com"}, body["endpoints"])
	require.Equal(t, map[string]any{"businessOwner": "Pat"}, body["owners"])

	_, err = draftBody("api-1", "plan-1", map[string]string{"owners": "not json"})
	require.ErrorContains(t, err, "must be a JSON object")
}

func TestThumbnailDefectsAreRefusableContent(t *testing.T) {
	require.NotEqual(t, pngSignature, thumbnailDefects["text declared as PNG"]()[:1])
	large := thumbnailDefects["larger than 2 MiB"]()
	require.Greater(t, len(large), thumbnailMaxBytes)
	require.Equal(t, pngSignature, large[:len(pngSignature)])
	_, err := png.Decode(bytes.NewReader(large))
	require.NoError(t, err, "the oversized thumbnail is a real image, so only its size can refuse it")

	valid, err := thumbnailPNG()
	require.NoError(t, err)
	require.Equal(t, pngSignature, valid[:len(pngSignature)])
	require.Less(t, len(valid), thumbnailMaxBytes)
}

func TestTrySaveDraftWithLengthSendsTheFieldAtThatLength(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var sent map[string]any
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPut, r.Method)
		require.NoError(t, json.NewDecoder(r.Body).Decode(&sent))
		writeJSON(w, http.StatusBadRequest, map[string]string{"code": "PUBLICATION_VALIDATION_FAILED"})
	})
	local.Set(keyAPIPortalID, "portal-1")
	local.Set(keyAPIID, "api-1")
	local.Set(keyPlanID, "plan-1")
	for field, length := range map[string]int{"displayName": 256, "version": 31, "description": 0} {
		require.NoError(t, steps.trySaveDraftWithLength(ctx, field, length))
		require.Len(t, sent[field], length, field)
	}
	require.ErrorContains(t, steps.trySaveDraftWithLength(ctx, "tags", 1), "must be a JSON array")
}

func TestSaveDefectiveThumbnailRejectsAnUnknownDefect(t *testing.T) {
	steps, ctx, _, _ := cloudSteps(t, func(http.ResponseWriter, *http.Request) {})
	require.ErrorContains(t, steps.saveDefectiveThumbnail(ctx, "no such defect"), "unknown thumbnail defect")
}

func TestAssertSilentSignInRedirectChecksTheAuthorizationRequest(t *testing.T) {
	steps, ctx, local, _ := cloudSteps(t, func(http.ResponseWriter, *http.Request) {})
	local.Set(keyAPIPortalURL, "https://abc-portal.example.com")
	for location, want := range map[string]string{
		"https://idp.example.com/oauth2/authorize?prompt=none&response_type=code&client_id=c": "",
		"https://idp.example.com/oauth2/authorize?response_type=code&client_id=c":             "silent sign-in",
		"https://idp.example.com/login?prompt=none&response_type=code":                        "not an authorization endpoint",
		"https://abc-portal.example.com/api-portal/org/views/default/login":                   "kept the visitor on the portal",
		"": "did not redirect",
	} {
		header := http.Header{}
		if location != "" {
			header.Set("Location", location)
		}
		status := http.StatusFound
		if location == "" {
			status = http.StatusOK
		}
		require.NoError(t, steps.funnel.Publish(ctx, &httpx.Response{StatusCode: status, Headers: header, URL: "https://abc-portal.example.com/api-portal/org/views/default"}))
		err := steps.assertSilentSignInRedirect(ctx)
		if want == "" {
			require.NoError(t, err, location)
		} else {
			require.ErrorContains(t, err, want, location)
		}
	}
}

func TestRequestPortalUnderDeletedHandleRepeatsARefusalThatMayClear(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	fastPortalPolls(t)
	for _, tc := range []struct {
		name     string
		answers  []int
		attempts int
		kept     bool
	}{
		{"a conflict and a server error clear", []int{http.StatusConflict, http.StatusInternalServerError, http.StatusAccepted}, 3, true},
		{"a client error is final", []int{http.StatusBadRequest}, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attempts := 0
			steps, ctx, local, registry := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
				answer := tc.answers[min(attempts, len(tc.answers)-1)]
				attempts++
				writeJSON(w, answer, map[string]string{"id": "syn-portal-1", "status": portalStatusPending})
			})
			local.Set(keyAPIPortalID, "syn-portal-1")
			require.NoError(t, steps.requestPortalUnderDeletedHandle(ctx))
			require.Equal(t, tc.attempts, attempts)
			require.Equal(t, tc.kept, len(registeredPortals(registry)) == 1)
		})
	}
}

func activeGatewayList() []map[string]any {
	return []map[string]any{{"id": "development-default", "environment": "development", "status": "ACTIVE", "isActive": true}}
}

// starterAgainst returns a starter that has been started against the fake organisation.
func starterAgainst(t *testing.T, platform *starterPlatform) *Starter {
	t.Helper()
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	t.Setenv(cloudGatewayPinEnv, "")
	t.Setenv(cloudAPIPortalPinEnv, "")
	starter, err := NewStarter()
	require.NoError(t, err)
	starter.pollInterval = retry.BaseInterval
	require.NoError(t, starter.StartAt(context.Background(), platform.api(t).base))
	return starter
}

// The preconditions a scenario of project one's runners, or of project two's, asks of its project.
var (
	projectOneNeed = scoped(preProject, projectOne)
	projectTwoNeed = scoped(preProject, projectTwo)
	gatewayOne     = scoped(preDefaultGateway, projectOne)
	pipelineTwo    = scoped(prePipelineProj, projectTwo)
	chainOfTwo     = scoped(prePipelineChain2, projectTwo)
	chainOfThree   = scoped(prePipelineChain3, projectTwo)
)

// chainGateways lists an active regular gateway with an endpoint in each environment.
func chainGateways(environments ...string) []map[string]any {
	gateways := make([]map[string]any, 0, len(environments))
	for _, environment := range environments {
		gateways = append(gateways, map[string]any{
			"id": environment + "-gateway", "environment": environment, "status": "ACTIVE", "isActive": true,
			"endpoints": []any{"https://" + environment + ".gateway.example"},
		})
	}
	return gateways
}

// promotionChainPaths is a pipeline that leads from the first environment through each next one.
func promotionChainPaths(environments ...string) []promotionPath {
	var paths []promotionPath
	for i := 0; i+1 < len(environments); i++ {
		paths = append(paths, promotionPath{SourceEnvironment: environments[i], TargetEnvironments: []string{environments[i+1]}})
	}
	return paths
}

func TestNeedsOfStepsNamesWhatEachStepAsksOfTheOrganisation(t *testing.T) {
	chainOf2 := "I find a promotion chain of 2 environments with an active gateway each in the project's deployment pipeline"
	chainOf3 := "I find a promotion chain of 3 environments with an active gateway each in the project's deployment pipeline"
	pipelineOne := scoped(prePipelineProj, projectOne)
	for name, tc := range map[string]struct {
		steps   []string
		project string
		want    []precondition
	}{
		"nothing, as in a sign-in scenario": {[]string{"I obtain an APIP cloud console token", `I send a "GET" request to "x" until status 200`}, projectOne,
			[]precondition(nil)},
		"reading the test project": {[]string{"I read the APIP test project"}, projectTwo, []precondition{projectTwoNeed}},
		"creating an API in the test project": {[]string{"I create a synthetic REST API in the APIP test project with:"}, projectOne,
			[]precondition{projectOneNeed}},
		"project and gateway": {[]string{"I find the APIP test project", "I find an active APIP gateway"}, projectOne,
			[]precondition{projectOneNeed, gatewayOne}},
		"project and a gateway with a public host": {[]string{"I find the APIP test project", "I find an active APIP gateway that lists a public host"}, projectOne,
			[]precondition{projectOneNeed, gatewayOne}},
		"portal": {[]string{"I find an active managed API Portal"}, projectTwo,
			[]precondition{preAPIPortal}},
		"the portal administrator": {[]string{"I sign in to the managed API Portal as the portal administrator"}, projectOne,
			[]precondition{preAPIPortal, prePortalAdmin}},
		"environment to host a managed gateway": {[]string{"I select an existing APIP environment for a managed gateway"}, projectOne,
			[]precondition{preEnvironment}},
		"environment to register a self-hosted gateway": {[]string{"I select an existing APIP environment for a self-hosted gateway"}, projectTwo,
			[]precondition{preEnvironment}},
		"a second environment": {[]string{"I select an existing APIP environment other than the active gateway's for a managed gateway"}, projectOne,
			[]precondition{gatewayOne, preSecondEnv}},
		"the gateway the scenario before built there": {[]string{"I work with synthetic managed APIP gateway 2"}, projectOne,
			[]precondition{gatewayOne, preSecondEnv}},
		"the first gateway the scenario before built": {[]string{"I work with synthetic managed APIP gateway 1"}, projectOne,
			[]precondition{gatewayOne, preSecondEnv}},
		"the configuration of the gateway the setup scenario built": {[]string{"I work with the configuration of synthetic managed APIP gateway 1"}, projectOne,
			[]precondition{gatewayOne}},
		"the pipeline project of project one": {[]string{"I find the pipeline-bound APIP project"}, projectOne,
			[]precondition{pipelineOne}},
		"the pipeline project of project two": {[]string{"I find the pipeline-bound APIP project"}, projectTwo,
			[]precondition{pipelineTwo}},
		"a chain of 2": {[]string{chainOf2}, projectTwo, []precondition{pipelineTwo, chainOfTwo}},
		"a chain of 3": {[]string{chainOf3}, projectTwo, []precondition{pipelineTwo, chainOfThree}},
		"report order, each once": {[]string{"I find an active managed API Portal", "I find an active APIP gateway", "I find an active APIP gateway", "I find the APIP test project"}, projectOne,
			[]precondition{projectOneNeed, gatewayOne, preAPIPortal}},
	} {
		require.Equal(t, tc.want, needsOfSteps(tc.steps, tc.project), name)
	}
}

func TestEveryPreconditionIsAskedForByAScenarioOfTheFeatureFiles(t *testing.T) {
	var mu sync.Mutex
	needs := map[string][]precondition{}
	var out bytes.Buffer
	godog.TestSuite{
		ScenarioInitializer: func(sc *godog.ScenarioContext) {
			sc.Before(func(ctx context.Context, scenario *godog.Scenario) (context.Context, error) {
				mu.Lock()
				defer mu.Unlock()
				needs[scenario.Name] = needsOfScenario(scenario)
				return ctx, godog.ErrSkip
			})
		},
		Options: &godog.Options{Format: "progress", Paths: []string{"../../features"}, NoColors: true, Output: &out},
	}.Run()

	asked := map[precondition]bool{}
	var needingNothing int
	for _, scenarioNeeds := range needs {
		for _, need := range scenarioNeeds {
			asked[need] = true
		}
		if len(scenarioNeeds) == 0 {
			needingNothing++
		}
	}
	for _, need := range allPreconditions {
		if need == scoped(prePipelineChain3, projectOne) {
			continue // the only scenario of project one that promotes needs a chain of 2
		}
		require.True(t, asked[need], "no scenario asks for %s: its step text may have changed", need)
	}
	require.Positive(t, needingNothing, "a scenario that uses no project, such as a sign-in one, asks for nothing")
	for name, scenarioNeeds := range needs {
		if slices.Contains(scenarioNeeds, projectOneNeed) {
			require.Equal(t, projectOneNeed, scenarioNeeds[0], "the project is asked for first: "+name)
		}
		if slices.Contains(scenarioNeeds, projectTwoNeed) {
			require.Equal(t, projectTwoNeed, scenarioNeeds[0], "the project is asked for first: "+name)
		}
	}
	require.Equal(t, []precondition{pipelineTwo, chainOfThree},
		needs["Promotion follows the environment chain of the pipeline in order"])
	require.Equal(t, []precondition{projectOneNeed, gatewayOne},
		needs["A REST API can be deployed and invoked through the gateway"])
	require.Equal(t, []precondition{projectOneNeed, gatewayOne, preSecondEnv},
		needs["A gateway requested with only a name and an environment is built, connects and reports its version, and the name can be used in another environment"])
}

func TestPreconditionsNamedFindsEveryPrecondition(t *testing.T) {
	for _, need := range allPreconditions {
		got, err := preconditionsNamed(string(need))
		require.NoError(t, err)
		require.Equal(t, []precondition{need}, got)
	}
	require.Equal(t, []string{"project", "default-gateway", "environment", "second-environment",
		"pipeline-project", "pipeline-chain-2", "pipeline-chain-3", "api-portal", "portal-admin"}, Preconditions())
	got, err := preconditionsNamed("pipeline-chain-2")
	require.NoError(t, err)
	require.Equal(t, []precondition{scoped(prePipelineChain2, projectOne), chainOfTwo}, got, "a project-scoped name stands for every project")
	_, err = preconditionsNamed("a gateway")
	require.ErrorContains(t, err, "unknown precondition")
}

func TestErrorStatusReadsTheStatusOfAnUnexpectedAnswer(t *testing.T) {
	answer := responseError(&httpx.Response{StatusCode: http.StatusNotFound, Body: []byte(`{}`)})
	require.Equal(t, http.StatusNotFound, errorStatus(answer))
	require.Equal(t, http.StatusNotFound, errorStatus(fmt.Errorf("reading the project: %w", answer)))
	require.Contains(t, answer.Error(), "unexpected response")
	require.Zero(t, errorStatus(errors.New("no answer")))
	require.Zero(t, errorStatus(nil))
}

func TestStarterBuildsAGatewayAndAPortalWhenAScenarioNeedsThem(t *testing.T) {
	skipWhilePortalCreationIsOff(t)
	platform := &starterPlatform{paths: developmentPipeline(), activeAt: 1, noPortals: true, portalActiveAt: 1}
	starter := starterAgainst(t, platform)

	require.NoError(t, starter.checkScenario(context.Background(), "a scenario", []precondition{gatewayOne, preAPIPortal}))

	require.Len(t, platform.created, 1)
	require.Equal(t, starter.gatewayDisplayName(), platform.created[0]["displayName"])
	require.Len(t, platform.createdPortals, 1)
	require.Equal(t, starter.portalName(), platform.createdPortals[0]["handle"])
	gateway, created := starter.Gateway()
	require.Equal(t, "development-"+starter.gatewayDisplayName(), gateway)
	require.True(t, created)
	portal, created := starter.Portal()
	require.Equal(t, starter.portalName(), portal)
	require.True(t, created)
	require.NoError(t, starter.Failures())
	require.Empty(t, starter.Report())
	require.Empty(t, platform.deleted, "what the starter built and made ready stays")
}

func TestStarterCreatesAProjectTheOrganisationLacks(t *testing.T) {
	platform := &starterPlatform{noProjectOne: true}
	starter := starterAgainst(t, platform)

	require.NoError(t, starter.checkScenario(context.Background(), "a scenario", []precondition{projectOneNeed}))
	require.NoError(t, starter.checkScenario(context.Background(), "another", []precondition{projectOneNeed}))
	require.NoError(t, starter.checkScenario(context.Background(), "a runner of project two", []precondition{projectTwoNeed}))

	require.Equal(t, []string{projectOne}, platform.createdProjects, "only the missing project is created, once")
	require.NoError(t, starter.Failures())
	require.Empty(t, starter.Report())
}

func TestStarterFailsTheRunAndSkipsTheRunnersOfAProjectItCannotCreate(t *testing.T) {
	for name, status := range map[string]int{
		"the platform fails":                        http.StatusInternalServerError,
		"the project is not there after a conflict": http.StatusConflict,
	} {
		platform := &starterPlatform{noProjectOne: true, projectCreate: status}
		starter := starterAgainst(t, platform)

		require.ErrorIs(t, starter.checkScenario(context.Background(), "a scenario", []precondition{projectOneNeed}), godog.ErrSkip, name)
		require.ErrorIs(t, starter.checkScenario(context.Background(), "another", []precondition{projectOneNeed}), godog.ErrSkip, name)
		require.NoError(t, starter.checkScenario(context.Background(), "a runner of project two", []precondition{projectTwoNeed}),
			"%s: the runners of the other project are not skipped", name)

		require.ErrorContains(t, starter.Failures(), `creating project "apip-test-project-1"`, name)
		require.Contains(t, strings.Join(starter.Report(), "\n"), "project@apip-test-project-1 could not be prepared, 2 scenario(s) skipped", name)
	}
}

func TestStarterSkipsWithoutFailingWhenTheTokenMayNotCreateAProject(t *testing.T) {
	platform := &starterPlatform{noProjectOne: true, projectCreate: http.StatusForbidden}
	starter := starterAgainst(t, platform)

	require.ErrorIs(t, starter.checkScenario(context.Background(), "a scenario", []precondition{projectOneNeed}), godog.ErrSkip)

	require.NoError(t, starter.Failures(), "a platform that refuses the token the request leaves the project unavailable")
	require.Contains(t, strings.Join(starter.Report(), "\n"), "project@apip-test-project-1 is not met, 1 scenario(s) skipped")
}

func TestStarterChecksAndCreatesTheProjectsFirstAndOnlyThem(t *testing.T) {
	platform := &starterPlatform{noProjectTwo: true}
	starter := starterAgainst(t, platform)

	starter.CheckProjects(context.Background())

	require.Equal(t, []string{projectTwo}, platform.createdProjects)
	require.Empty(t, starter.Report())
	require.NoError(t, starter.Failures())
	require.Equal(t, 3, platform.requests, "two reads and the creation of the missing project: nothing else is looked at")

	starter.CheckProjects(context.Background())
	require.Equal(t, 3, platform.requests, "each project is checked once")
}

func TestARunnerOfAMissingProjectIsSkippedBeforeAnythingElseIsLookedAt(t *testing.T) {
	platform := &starterPlatform{noProjectOne: true, projectCreate: http.StatusForbidden, paths: developmentPipeline(), gateways: activeGatewayList()}
	starter := starterAgainst(t, platform)

	err := starter.checkScenario(context.Background(), "a gateway scenario", []precondition{projectOneNeed, gatewayOne})

	require.ErrorIs(t, err, godog.ErrSkip)
	require.Zero(t, platform.gatewayLists, "the gateways are not looked at while the project is missing")
	require.Equal(t, 2, platform.requests, "the project is read and its creation refused: nothing else is looked at")
}

func TestEachProjectGetsItsOwnDefaultGateway(t *testing.T) {
	gatewayTwo := scoped(preDefaultGateway, projectTwo)
	platform := &starterPlatform{noProjectOne: true, projectCreate: http.StatusForbidden,
		pipelinePaths: developmentPipeline(), gateways: activeGatewayList()}
	starter := starterAgainst(t, platform)

	require.ErrorIs(t, starter.checkScenario(context.Background(), "a scenario of project one", []precondition{gatewayOne}), godog.ErrSkip,
		"project one is missing")
	require.NoError(t, starter.checkScenario(context.Background(), "a scenario of project two", []precondition{gatewayTwo}),
		"project two is usable, so its scenarios are not skipped for project one")
	require.Empty(t, platform.created, "the organisation's gateway is used")
	id, created := starter.Gateway()
	require.Equal(t, "development-default", id)
	require.False(t, created)

	noPipeline := &starterPlatform{gateways: activeGatewayList()}
	other := starterAgainst(t, noPipeline)
	require.ErrorIs(t, other.checkScenario(context.Background(), "a scenario of project two", []precondition{gatewayTwo}), godog.ErrSkip,
		"project two's pipeline has no stage to look for a gateway in")
	require.ErrorContains(t, other.Failures(), projectTwo)
}

func TestTheGatewayNeedsProjectOneItsPipelineToo(t *testing.T) {
	platform := &starterPlatform{noProjectOne: true, projectCreate: http.StatusForbidden, paths: developmentPipeline(), gateways: activeGatewayList()}
	starter := starterAgainst(t, platform)

	require.ErrorIs(t, starter.checkScenario(context.Background(), "a gateway scenario", []precondition{gatewayOne}), godog.ErrSkip)
	require.NoError(t, starter.Failures())
	require.Contains(t, strings.Join(starter.Report(), "\n"), "project \"apip-test-project-1\" is not available")

	other := starterAgainst(t, &starterPlatform{paths: developmentPipeline(), gateways: activeGatewayList(), gatewayPipelineName: "default"})
	require.ErrorIs(t, other.checkScenario(context.Background(), "a gateway scenario", []precondition{gatewayOne}), godog.ErrSkip,
		"the default pipeline is not used")
	require.Contains(t, strings.Join(other.Report(), "\n"), `bound to deployment pipeline "default"`)
}

func TestStarterSkipsScenariosAndFailsTheRunWhenTheGatewaysPipelineCannotBeRead(t *testing.T) {
	platform := &starterPlatform{noPipelineBinding: true}
	starter := starterAgainst(t, platform)

	require.ErrorIs(t, starter.checkScenario(context.Background(), "a scenario", []precondition{gatewayOne}), godog.ErrSkip)

	require.Error(t, starter.Failures())
	require.Empty(t, platform.created)
	require.Contains(t, strings.Join(starter.Report(), "\n"), "default-gateway@apip-test-project-1 could not be prepared")
}

func TestStarterSkipsWithoutFailingWhenTheTokenMayNotBuildAGateway(t *testing.T) {
	platform := &starterPlatform{paths: developmentPipeline(), createAs: http.StatusForbidden}
	starter := starterAgainst(t, platform)

	require.ErrorIs(t, starter.checkScenario(context.Background(), "gateway scenario", []precondition{gatewayOne}), godog.ErrSkip)

	require.NoError(t, starter.Failures(), "a token that may not build the resource is the organisation's limit, not a failure")
	require.Len(t, starter.Report(), 1)
	require.Empty(t, platform.deleted, "nothing was built, so nothing is removed")
}

func TestStarterFailsAndRemovesAGatewayItCouldNotMakeActive(t *testing.T) {
	platform := &starterPlatform{paths: developmentPipeline(), failsWith: "no capacity"}
	starter := starterAgainst(t, platform)

	require.ErrorIs(t, starter.checkScenario(context.Background(), "a scenario", []precondition{gatewayOne}), godog.ErrSkip)

	err := starter.Failures()
	require.ErrorContains(t, err, "default-gateway")
	require.ErrorContains(t, err, "no capacity")
	require.ErrorContains(t, err, "was removed")
	require.Equal(t, []string{"/managed-gateways/development-" + starter.gatewayDisplayName()}, platform.deleted)
	_, created := starter.Gateway()
	require.False(t, created, "a gateway that did not become active is not the one the scenarios use")
}

func TestStarterFailsAndRemovesAPortalItCouldNotMakeActive(t *testing.T) {
	skipWhilePortalCreationIsOff(t)
	platform := &starterPlatform{noPortals: true, portalFails: true}
	starter := starterAgainst(t, platform)

	require.ErrorIs(t, starter.checkScenario(context.Background(), "a portal scenario", []precondition{preAPIPortal}), godog.ErrSkip)

	err := starter.Failures()
	require.ErrorContains(t, err, "api-portal")
	require.ErrorContains(t, err, "failed to provision")
	require.Equal(t, []string{"/managed-api-portals/" + starter.portalName()}, platform.deleted)
}

func TestStarterDoesNotRemoveAGatewayItDidNotBuild(t *testing.T) {
	platform := &starterPlatform{paths: developmentPipeline(), failsWith: "no capacity", gateways: []map[string]any{
		{"id": "development-building", "environment": "development", "status": "PROVISIONING"},
	}}
	starter := starterAgainst(t, platform)

	require.ErrorIs(t, starter.checkScenario(context.Background(), "a scenario", []precondition{gatewayOne}), godog.ErrSkip)

	require.Error(t, starter.Failures())
	require.Empty(t, platform.deleted, "a gateway the organisation already had is never removed")
}

func TestAFailedPreconditionSkipsOnlyTheScenariosThatNeedIt(t *testing.T) {
	platform := &starterPlatform{paths: developmentPipeline(), failsWith: "no capacity", gateways: nil}
	starter := starterAgainst(t, platform)

	require.ErrorIs(t, starter.checkScenario(context.Background(), "needs a gateway", []precondition{projectOneNeed, gatewayOne}), godog.ErrSkip)
	require.NoError(t, starter.checkScenario(context.Background(), "needs a portal", []precondition{preAPIPortal}),
		"the organisation's portal is untouched by the gateway's failure")
	require.NoError(t, starter.checkScenario(context.Background(), "needs the project", []precondition{projectOneNeed}))
}

func TestStarterChecksTheEnvironments(t *testing.T) {
	t.Run("an organisation that lists none skips and fails the run", func(t *testing.T) {
		starter := starterAgainst(t, &starterPlatform{})
		require.ErrorIs(t, starter.checkScenario(context.Background(), "a scenario", []precondition{preEnvironment}), godog.ErrSkip)
		require.Error(t, starter.Failures(), "an environment the organisation lacks fails the run")
		require.Contains(t, strings.Join(starter.Report(), "\n"), "environment could not be prepared")
	})
	t.Run("the default environment passes", func(t *testing.T) {
		starter := starterAgainst(t, &starterPlatform{environments: []map[string]any{{"name": "development"}}})
		require.NoError(t, starter.checkScenario(context.Background(), "a scenario", []precondition{preEnvironment}))
	})
	t.Run("an environment named with the suite's prefix passes", func(t *testing.T) {
		starter := starterAgainst(t, &starterPlatform{environments: []map[string]any{{"name": "qa"}, {"name": "apip-test-e1"}}})
		require.NoError(t, starter.checkScenario(context.Background(), "a scenario", []precondition{preEnvironment}))
	})
	t.Run("an environment whose name leaves no room for the suite's gateway names does not count", func(t *testing.T) {
		starter := starterAgainst(t, &starterPlatform{environments: []map[string]any{{"name": "apip-test-environment"}}})
		require.ErrorIs(t, starter.checkScenario(context.Background(), "a scenario", []precondition{preEnvironment}), godog.ErrSkip)
		require.Error(t, starter.Failures())
		require.Contains(t, strings.Join(starter.Report(), "\n"), "allows a gateway handle of 13 characters")
	})
	t.Run("environments other consoles own are not selected", func(t *testing.T) {
		starter := starterAgainst(t, &starterPlatform{environments: []map[string]any{{"name": "qa"}, {"name": "staging"}}})
		require.ErrorIs(t, starter.checkScenario(context.Background(), "a scenario", []precondition{preEnvironment}), godog.ErrSkip)
		require.Error(t, starter.Failures())
	})
}

func TestStarterChecksForASecondEnvironment(t *testing.T) {
	gateways := chainGateways("development")
	for name, tc := range map[string]struct {
		environments []map[string]any
		met          bool
	}{
		"development only": {[]map[string]any{{"name": "development"}}, false},
		"a production environment does not count": {[]map[string]any{
			{"name": "development"}, {"name": "production", "isProduction": true}}, false},
		"an environment an earlier run created does not count": {[]map[string]any{
			{"name": "development"}, {"name": "syn-env-abcde234-1"}}, false},
		"an environment other consoles own does not count": {[]map[string]any{
			{"name": "development"}, {"name": "qa", "isProduction": false}}, false},
		"an environment with a name too long for gateway names does not count": {[]map[string]any{
			{"name": "development"}, {"name": "apip-test-environment", "isProduction": false}}, false},
		"a second non-production environment named with the prefix": {[]map[string]any{
			{"name": "development"}, {"name": "apip-test-e1", "isProduction": false}}, true},
	} {
		starter := starterAgainst(t, &starterPlatform{paths: developmentPipeline(), gateways: gateways, environments: tc.environments})
		err := starter.checkScenario(context.Background(), "a scenario", []precondition{preSecondEnv})
		if tc.met {
			require.NoError(t, err, name)
			continue
		}
		require.ErrorIs(t, err, godog.ErrSkip, name)
		require.Error(t, starter.Failures(), name)
	}
}

func TestASecondEnvironmentNeedsTheDefaultGateway(t *testing.T) {
	platform := &starterPlatform{noProjectOne: true, projectCreate: http.StatusForbidden, noPipelineBinding: true, environments: []map[string]any{{"name": "development"}, {"name": "apip-test-e1"}}}
	starter := starterAgainst(t, platform)

	require.ErrorIs(t, starter.checkScenario(context.Background(), "a scenario", []precondition{preSecondEnv}), godog.ErrSkip)
	require.NoError(t, starter.Failures())
}

func TestStarterChecksThePipelineProject(t *testing.T) {
	chain := promotionChainPaths("development", "apip-test-e1")
	for name, tc := range map[string]struct {
		platform *starterPlatform
		met      bool
		report   string
	}{
		"the project is absent": {&starterPlatform{noProjectTwo: true, projectCreate: http.StatusForbidden}, false, `creating project "apip-test-project-2"`},
		"its pipeline is another console's": {&starterPlatform{pipelinePaths: chain, pipelineName: "release"}, false,
			`bound to deployment pipeline "release"`},
		"the default pipeline is not used": {&starterPlatform{pipelinePaths: chain, pipelineName: "default"}, false,
			`bound to deployment pipeline "default"`},
		"its pipeline has no path":     {&starterPlatform{}, false, "has no promotion path"},
		"its pipeline has paths":       {&starterPlatform{pipelinePaths: chain}, true, ""},
		"its pipeline is named a test": {&starterPlatform{pipelinePaths: chain, pipelineName: "apip-test-pipeline-9"}, true, ""},
	} {
		starter := starterAgainst(t, tc.platform)
		err := starter.checkScenario(context.Background(), "a scenario", []precondition{pipelineTwo})
		if tc.met {
			require.NoError(t, err, name)
			require.Empty(t, starter.Report(), name)
			continue
		}
		require.ErrorIs(t, err, godog.ErrSkip, name)
		if name == "the project is absent" {
			require.NoError(t, starter.Failures(), "%s: a token that may not create the project is not a failure", name)
		} else {
			require.Error(t, starter.Failures(), name)
		}
		require.Contains(t, strings.Join(starter.Report(), "\n"), tc.report, name)
	}
}

func TestTheSuiteSelectsOnlyPrefixedResourcesAndTheDefaultEnvironment(t *testing.T) {
	for name, tc := range map[string]struct {
		check func(string) bool
		given string
		want  bool
	}{
		"the default environment":              {ownedEnvironment, "development", true},
		"an environment with the prefix":       {ownedEnvironment, "apip-test-environment", true},
		"the prefix in another case":           {ownedEnvironment, "APIP-TEST-Environment", true},
		"another console's environment":        {ownedEnvironment, "qa", false},
		"the prefix without a name":            {ownedEnvironment, "apip-test-", false},
		"an environment named like a pipeline": {ownedEnvironment, "default", false},
		"the default pipeline is not used":     {ownedPipeline, "default", false},
		"a pipeline with the prefix":           {ownedPipeline, "apip-test-pipeline-2", true},
		"another console's pipeline":           {ownedPipeline, "release", false},
		"a blank name":                         {ownedPipeline, "  ", false},
	} {
		require.Equal(t, tc.want, tc.check(tc.given), name)
	}
}

func TestAPipelineListThatCannotBeReadIsAFailureNotAMissingPipeline(t *testing.T) {
	chain := promotionChainPaths("development", "apip-test-e1")
	for name, tc := range map[string]struct {
		platform *starterPlatform
		failed   bool
	}{
		"the list answers 404": {&starterPlatform{pipelinePaths: chain, pipelinesAnswer: http.StatusNotFound}, true},
		"the list answers 500": {&starterPlatform{pipelinePaths: chain, pipelinesAnswer: http.StatusInternalServerError}, true},
	} {
		starter := starterAgainst(t, tc.platform)
		err := starter.checkScenario(context.Background(), "a scenario", []precondition{pipelineTwo})
		require.ErrorIs(t, err, godog.ErrSkip, name)
		if tc.failed {
			require.Error(t, starter.Failures(), name)
		} else {
			require.NoError(t, starter.Failures(), name)
		}
	}
}

func TestAProjectWithoutAPipelineBindingIsMissingNotFailed(t *testing.T) {
	require.True(t, pipelineMissing(&pipelineBindingMissingError{cause: errors.New("binding is absent")}))
	require.True(t, pipelineMissing(&pipelineNotListedError{pipeline: "p"}))
	require.False(t, pipelineMissing(&statusError{status: http.StatusNotFound}), "a 404 that is not the binding route's says nothing about the binding")
}

func TestAPromotionChainNeedsEveryGatewayItCountsToHaveAnID(t *testing.T) {
	gateways := chainGateways("development", "apip-test-e1")
	gateways[1]["id"] = " "
	platform := &starterPlatform{pipelinePaths: promotionChainPaths("development", "apip-test-e1"), gateways: gateways}
	starter := starterAgainst(t, platform)

	require.ErrorIs(t, starter.checkScenario(context.Background(), "a promotion", []precondition{chainOfTwo}), godog.ErrSkip)
}

func TestPrepareNeedsStartBeforeItChecksAnything(t *testing.T) {
	starter, err := NewStarter()
	require.NoError(t, err)

	require.ErrorContains(t, starter.Prepare(context.Background(), []string{"project"}), "Start must be called")
	require.ErrorContains(t, starter.Prepare(context.Background(), nil), "Start must be called")
}

func TestListEnvironmentsReadsEveryPage(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	steps, ctx, _, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/environments", r.URL.Path)
		offset := r.URL.Query().Get("offset")
		page := []map[string]any{{"name": "development"}, {"name": "production", "isProduction": true}}
		if offset == "2" {
			page = []map[string]any{{"name": "apip-test-e1"}}
		}
		off := 0
		if offset == "2" {
			off = 2
		}
		writeJSON(w, http.StatusOK, map[string]any{"list": page,
			"pagination": map[string]any{"total": 3, "offset": off, "limit": 2}})
	})

	items, err := steps.listEnvironments(ctx)

	require.NoError(t, err)
	require.Len(t, items, 3, "an environment on the second page is listed too")
	require.Equal(t, "apip-test-e1", items[2]["name"])
}

func TestStarterChecksThePromotionChains(t *testing.T) {
	platform := &starterPlatform{
		pipelinePaths: promotionChainPaths("development", "apip-test-qa", "apip-test-production"),
		gateways:      chainGateways("development", "apip-test-qa"),
	}
	starter := starterAgainst(t, platform)

	require.NoError(t, starter.checkScenario(context.Background(), "a promotion of 2", []precondition{pipelineTwo, chainOfTwo}))
	require.ErrorIs(t, starter.checkScenario(context.Background(), "a promotion of 3", []precondition{pipelineTwo, chainOfThree}), godog.ErrSkip,
		"production holds no active gateway")
	require.Error(t, starter.Failures(), "a chain the organisation lacks fails the run")
	require.Contains(t, strings.Join(starter.Report(), "\n"), "no promotion chain of 3 environments")

	platform.gateways = append(platform.gateways, chainGateways("apip-test-production")...)
	again := starterAgainst(t, platform)
	require.NoError(t, again.checkScenario(context.Background(), "a promotion of 3", []precondition{pipelineTwo, chainOfThree}))
}

func TestAPromotionChainNeedsAnActiveGatewayInEveryEnvironment(t *testing.T) {
	gateways := chainGateways("development", "apip-test-qa")
	gateways[1]["isActive"] = false
	platform := &starterPlatform{pipelinePaths: promotionChainPaths("development", "apip-test-qa"), gateways: gateways}
	starter := starterAgainst(t, platform)

	require.ErrorIs(t, starter.checkScenario(context.Background(), "a promotion", []precondition{chainOfTwo}), godog.ErrSkip)
}

func TestAPromotionChainNeedsEnvironmentsTheSuiteMayUse(t *testing.T) {
	platform := &starterPlatform{
		pipelinePaths: promotionChainPaths("development", "qa"),
		gateways:      chainGateways("development", "qa"),
	}
	starter := starterAgainst(t, platform)

	require.ErrorIs(t, starter.checkScenario(context.Background(), "a promotion", []precondition{chainOfTwo}), godog.ErrSkip,
		"qa has an active gateway but belongs to other consoles")
	require.Error(t, starter.Failures())
}

func TestPrepareChecksTheNamedPreconditionsAndReportsFailures(t *testing.T) {
	platform := &starterPlatform{paths: developmentPipeline(), gateways: activeGatewayList(), noProjectTwo: true, projectCreate: http.StatusForbidden}
	starter := starterAgainst(t, platform)

	require.NoError(t, starter.Prepare(context.Background(), []string{"default-gateway@apip-test-project-1"}))
	id, created := starter.Gateway()
	require.Equal(t, "development-default", id)
	require.False(t, created)
	require.Empty(t, starter.Report(), "only the named precondition was checked")

	require.NoError(t, starter.Prepare(context.Background(), []string{"project"}), "an unavailable precondition is reported, not an error")
	require.Len(t, starter.Report(), 1, "project two is missing; project one is there")

	require.ErrorContains(t, starter.Prepare(context.Background(), []string{"a gateway"}), "unknown precondition")
}

func TestPrepareReturnsWhatTheStarterFailedToPrepare(t *testing.T) {
	platform := &starterPlatform{paths: developmentPipeline(), failsWith: "no capacity"}
	starter := starterAgainst(t, platform)

	err := starter.Prepare(context.Background(), []string{"default-gateway@apip-test-project-1"})

	require.ErrorContains(t, err, "no capacity")
}

func TestStartedStarterNeedsStartBeforeAPreconditionIsChecked(t *testing.T) {
	starter, err := NewStarter()
	require.NoError(t, err)
	require.ErrorContains(t, starter.require(context.Background(), projectOneNeed), "Start must be called")
}

func TestCloudSweepsLeaveAProjectOfTheSuiteTheOrganisationDoesNotListAlone(t *testing.T) {
	stub := newLeftoverStub()
	stub.lists["/projects"] = []map[string]any{{"id": projectOne}, {"id": "syn-project-abcde234-2"}}
	topo := cloudAPIStub(t, stub.handler)
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)

	_, err = sweepLeftovers(context.Background(), base, 5*time.Second)

	require.NoError(t, err, "a project the runners skipped for is not a leftover the finalizer must fail on")
	require.NotContains(t, stub.listedProjects["/rest-apis"], projectTwo)
	require.Contains(t, stub.listedProjects["/rest-apis"], projectOne)
}

func TestCloudSweepsReadTheAPIsOfTheSuiteProjects(t *testing.T) {
	stub := newLeftoverStub()
	topo := cloudAPIStub(t, stub.handler)
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)

	removed, err := sweepLeftovers(context.Background(), base, 5*time.Second)

	require.NoError(t, err)
	require.Contains(t, stub.listedProjects["/rest-apis"], projectTwo, "the project the scenarios deploy through is read for leftovers")
	require.Contains(t, removed, "/rest-apis/syn-api-abcde234-9", "the run's API in that project is removed")
	require.NotContains(t, removed, "/rest-apis/ops-api", "an API the organisation owns stays")
	require.NotContains(t, removed, "/rest-apis/ops-project-api", "an API the organisation owns in the second project stays too")
}

func TestCloudSweepsListAProjectOnceWhenTwoRulesSelectIt(t *testing.T) {
	stub := newLeftoverStub()
	stub.lists["/projects"] = []map[string]any{
		{"id": projectOne, "name": "syn-project-abcde234-8"}, {"id": "syn-project-abcde234-2"}, {"id": projectTwo},
	}
	topo := cloudAPIStub(t, stub.handler)
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)

	_, err = sweepLeftovers(context.Background(), base, 5*time.Second)

	require.NoError(t, err)
	listings := func(id string) int {
		count := 0
		for _, project := range stub.listedProjects["/rest-apis"] {
			if project == id {
				count++
			}
		}
		return count
	}
	require.Positive(t, listings(projectOne))
	require.Equal(t, listings(projectTwo), listings(projectOne),
		"a project that two rules select is listed as often as one that a single rule selects")
}

func TestSaveDefinitionAcceptsOnlyAnswersAContentRefusalCanGive(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var status int
	var code string
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		if status == http.StatusNoContent {
			w.WriteHeader(status)
			return
		}
		writeJSON(w, status, map[string]string{"code": code})
	})
	local.Set(keyAPIPortalID, "portal-1")
	local.Set(keyAPIID, "api-1")
	for name, tc := range map[string]struct {
		kind    string
		status  int
		code    string
		wantErr bool
	}{
		"stored":                          {"invalid", http.StatusNoContent, "", false},
		"refused for its content":         {"invalid", http.StatusBadRequest, publicationValidationFailed, false},
		"OpenAPI refused for its content": {"OpenAPI", http.StatusBadRequest, publicationValidationFailed, false},
		"bad request for another reason":  {"invalid", http.StatusBadRequest, "API_NOT_FOUND", true},
		"no token":                        {"invalid", http.StatusUnauthorized, "unauthorized", true},
		"server error":                    {"OpenAPI", http.StatusInternalServerError, "internal_error", true},
		"a valid definition is stored":    {"valid", http.StatusNoContent, "", false},
		"a valid definition is refused":   {"valid", http.StatusBadRequest, publicationValidationFailed, true},
	} {
		status, code = tc.status, tc.code
		err := steps.saveDefinition(ctx, tc.kind, "synthetic REST API")
		if tc.wantErr {
			require.Error(t, err, name)
		} else {
			require.NoError(t, err, name)
		}
	}
}

func TestFindOtherEnvironmentRecordsAnEnvironmentThePortalDoesNotUse(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	loginEnvironment := "development"
	environments := []map[string]any{{"name": "development", "id": "development"}}
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case managedPortalsCollection + "/portal-1":
			writeJSON(w, http.StatusOK, map[string]any{"id": "portal-1", "loginEnvironment": loginEnvironment})
		case "/environments":
			writeJSON(w, http.StatusOK, map[string]any{"list": environments})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	})
	local.Set(keyAPIPortalID, "portal-1")
	require.ErrorIs(t, steps.findOtherEnvironment(ctx), godog.ErrSkip, "a single environment cannot test a change of environment")

	environments = append(environments, map[string]any{"name": "staging", "id": "staging"})
	require.NoError(t, steps.findOtherEnvironment(ctx))
	got, err := requiredValue(ctx, keyOtherEnvironment)
	require.NoError(t, err)
	require.Equal(t, "staging", got)

	loginEnvironment = "staging"
	require.NoError(t, steps.findOtherEnvironment(ctx), "the other environment is relative to the portal's own login environment")
	got, err = requiredValue(ctx, keyOtherEnvironment)
	require.NoError(t, err)
	require.Equal(t, "development", got)
}

func TestDroppingThePublicationCleanupIsAnExplicitStep(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	steps, ctx, local, registry := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodDelete, r.Method)
		w.WriteHeader(http.StatusNoContent)
	})
	local.Set(keyAPIPortalID, "portal-1")
	local.Set(keyAPIID, "api-1")
	require.NoError(t, registry.Register(cleanup.Resource{Kind: cloudPublicationKind, ID: "portal-1/rest-api/api-1", Actor: resourceActor}))
	require.NoError(t, registry.Register(cleanup.Resource{Kind: cloudPublicationKind, ID: "portal-1/rest-api/another-api", Actor: resourceActor}))

	require.NoError(t, steps.deleteAPI(ctx))
	require.Len(t, registry.Pending(), 2, "deleting the API alone keeps the publication cleanup registered")

	require.NoError(t, steps.dropPublicationCleanup(ctx))
	pending := registry.Pending()
	require.Len(t, pending, 1, "only the deleted API's publication is dropped")
	require.Equal(t, "portal-1/rest-api/another-api", pending[0].ID)
}

func TestCheckAwaitingConnection(t *testing.T) {
	valid := func() map[string]any {
		return map[string]any{
			"id": "development-shgw-1", "environment": "development",
			"isActive": false, "endpoints": []any{pendingEndpoint},
		}
	}
	require.NoError(t, checkAwaitingConnection(valid(), "development-shgw-1", "development"))

	for name, mutate := range map[string]func(map[string]any){
		"wrong id":           func(d map[string]any) { d["id"] = "other" },
		"wrong environment":  func(d map[string]any) { d["environment"] = "production" },
		"active":             func(d map[string]any) { d["isActive"] = true },
		"isActive missing":   func(d map[string]any) { delete(d, "isActive") },
		"real endpoint":      func(d map[string]any) { d["endpoints"] = []any{"https://gw.example.com"} },
		"extra endpoint":     func(d map[string]any) { d["endpoints"] = []any{pendingEndpoint, "https://gw.example.com"} },
		"endpoints missing":  func(d map[string]any) { delete(d, "endpoints") },
		"isActive as string": func(d map[string]any) { d["isActive"] = "false" },
	} {
		document := valid()
		mutate(document)
		require.Error(t, checkAwaitingConnection(document, "development-shgw-1", "development"), name)
	}
}

func TestMintedTokenIDNeverQuotesTheBody(t *testing.T) {
	id, err := mintedTokenID([]byte(`{"id":"tok-1","token":"plain-text-secret"}`))
	require.NoError(t, err)
	require.Equal(t, "tok-1", id)

	for _, body := range []string{
		`{"token":"plain-text-secret"}`,
		`{"id":"tok-1","token":""}`,
		`plain-text-secret`,
	} {
		_, err := mintedTokenID([]byte(body))
		require.Error(t, err, body)
		require.NotContains(t, err.Error(), "plain-text-secret")
	}
}

func TestActiveTokenIDsFollowsTheConsoleRule(t *testing.T) {
	require.Equal(t, []string{"active-1", "no-status"}, activeTokenIDs([]map[string]any{
		{"id": "active-1", "status": "active"},
		{"id": "no-status"},
		{"id": "revoked-1", "status": "revoked"},
		{"id": "", "status": "active"},
		{"status": "active"},
	}))
	require.Empty(t, activeTokenIDs(nil))
}

func TestStillActive(t *testing.T) {
	require.Equal(t, []string{"old-2"}, stillActive([]string{"old-1", "old-2"}, []string{"new-1", "old-2"}))
	require.Empty(t, stillActive([]string{"old-1"}, []string{"new-1"}))
}

// selfHostedPlatform answers the /self-hosted-gateways routes for one environment, keeping the
// gateways it registered and each gateway's tokens with their status.
type selfHostedPlatform struct {
	created   map[string]any
	gateways  map[string]map[string]any
	tokens    map[string][]map[string]any
	minted    int
	revokes   []string
	createdBy string
	// pageSize, when set, makes the list answer in pages of that many gateways, sorted by id.
	pageSize int
}

func (p *selfHostedPlatform) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		const prefix = "/self-hosted-gateways/"
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/self-hosted-gateways":
			p.created = map[string]any{}
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&p.created))
			env, _ := p.created["environment"].(string)
			name, _ := p.created["displayName"].(string)
			properties, _ := p.created["properties"].(map[string]any)
			stored := map[string]any{"environment": env}
			for k, v := range properties {
				stored[k] = v
			}
			id := env + "-" + name
			p.gateways[id] = map[string]any{
				"id": id, "environment": env, "isActive": false, "functionalityType": p.created["functionalityType"],
				"endpoints": p.created["endpoints"], "properties": stored, "createdBy": p.createdBy,
			}
			writeJSON(w, http.StatusCreated, p.gateways[id])
		case r.Method == http.MethodGet && r.URL.Path == "/self-hosted-gateways":
			ids := slices.Sorted(maps.Keys(p.gateways))
			list := []any{}
			for _, id := range ids {
				list = append(list, p.gateways[id])
			}
			if p.pageSize == 0 {
				writeJSON(w, http.StatusOK, map[string]any{"list": list})
				return
			}
			offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
			end := min(offset+p.pageSize, len(list))
			writeJSON(w, http.StatusOK, map[string]any{"list": list[min(offset, end):end],
				"pagination": map[string]any{"total": len(list), "offset": offset, "limit": p.pageSize}})
		case strings.HasSuffix(r.URL.Path, "/tokens") && r.Method == http.MethodPost:
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, prefix), "/tokens")
			p.minted++
			tokenID := fmt.Sprintf("tok-%d", p.minted)
			p.tokens[id] = append(p.tokens[id], map[string]any{"id": tokenID, "status": "active"})
			writeJSON(w, http.StatusCreated, map[string]any{"id": tokenID, "token": "secret-" + tokenID})
		case strings.HasSuffix(r.URL.Path, "/tokens") && r.Method == http.MethodGet:
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, prefix), "/tokens")
			active := []any{}
			for _, token := range p.tokens[id] {
				if token["status"] == "active" {
					active = append(active, token)
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"list": active})
		case strings.Contains(r.URL.Path, "/tokens/") && r.Method == http.MethodDelete:
			id, tokenID, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, prefix), "/tokens/")
			p.revokes = append(p.revokes, tokenID)
			for _, token := range p.tokens[id] {
				if token["id"] == tokenID {
					token["status"] = "revoked"
				}
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, prefix):
			gateway, ok := p.gateways[strings.TrimPrefix(r.URL.Path, prefix)]
			if !ok {
				writeJSON(w, http.StatusNotFound, map[string]string{"code": "NOT_FOUND"})
				return
			}
			writeJSON(w, http.StatusOK, gateway)
		default:
			writeJSON(w, http.StatusNotFound, map[string]string{"code": "NOT_FOUND"})
		}
	}
}

func selfHostedSteps(t *testing.T, claims map[string]any) (*Steps, context.Context, *cleanup.Registry, *selfHostedPlatform) {
	t.Helper()
	t.Setenv(cloudConsoleAccessTokenEnv, jwtFor(t, map[string]any{"alg": "RS256"}, claims))
	platform := &selfHostedPlatform{gateways: map[string]map[string]any{}, tokens: map[string][]map[string]any{}, createdBy: "Randil"}
	steps, ctx, local, registry := cloudSteps(t, platform.handler(t))
	local.Set(keyEnvironmentName, "development")
	return steps, ctx, registry, platform
}

func TestCreateSelfHostedGatewayWithKeepsTheEndpointsAndProperties(t *testing.T) {
	steps, ctx, registry, platform := selfHostedSteps(t, map[string]any{"name": "Randil"})
	require.NoError(t, steps.createSelfHostedGatewayWith(ctx, valuesTable(t,
		[]string{"endpoints", `["http://a.example.com", "http://b.example.com"]`},
		[]string{"properties", `{"region": "eu", "tier": "gold"}`})))
	require.Equal(t, []any{"http://a.example.com", "http://b.example.com"}, platform.created["endpoints"])
	require.Equal(t, map[string]any{"region": "eu", "tier": "gold"}, platform.created["properties"])
	id := optionalValue(ctx, keySelfHostedGatewayID)
	require.True(t, strings.HasPrefix(id, "development-"))
	require.Contains(t, pendingOf(registry, kindSelfHostedGateway), id)

	require.NoError(t, steps.assertSelfHostedGatewayKeepsItsValues(ctx))
	require.NoError(t, steps.assertSelfHostedGatewayCreator(ctx))
	require.NoError(t, steps.assertSelfHostedGatewayListed(ctx))

	gateway := platform.gateways[id]
	for name, change := range map[string]func(){
		"another endpoint order": func() { gateway["endpoints"] = []any{"http://b.example.com", "http://a.example.com"} },
		"a missing endpoint":     func() { gateway["endpoints"] = []any{"http://a.example.com"} },
		"another property value": func() {
			gateway["properties"] = map[string]any{"region": "us", "tier": "gold", "environment": "development"}
		},
		"no environment property": func() { gateway["properties"] = map[string]any{"region": "eu", "tier": "gold"} },
		"active":                  func() { gateway["isActive"] = true },
		"another environment":     func() { gateway["environment"] = "production" },
		"another kind":            func() { gateway["functionalityType"] = "ai" },
	} {
		saved := map[string]any{}
		for k, v := range gateway {
			saved[k] = v
		}
		change()
		require.Error(t, steps.assertSelfHostedGatewayKeepsItsValues(ctx), name)
		for k, v := range saved {
			gateway[k] = v
		}
	}

	gateway["createdBy"] = "user-1"
	require.Error(t, steps.assertSelfHostedGatewayCreator(ctx), "the creator must be the console user's name")
	delete(platform.gateways, id)
	require.Error(t, steps.assertSelfHostedGatewayListed(ctx))
}

func TestSelfHostedGatewayListedReadsEveryPage(t *testing.T) {
	steps, ctx, _, platform := selfHostedSteps(t, map[string]any{"name": "Randil"})
	require.NoError(t, steps.createSelfHostedGatewayWith(ctx, valuesTable(t, []string{"endpoints", `["http://a.example.com"]`})))
	id := optionalValue(ctx, keySelfHostedGatewayID)
	for i := range 3 {
		other := fmt.Sprintf("a-other-%d", i)
		platform.gateways[other] = map[string]any{"id": other}
	}
	platform.pageSize = 2
	require.NoError(t, steps.assertSelfHostedGatewayListed(ctx), "the scenario's gateway is on the second page")
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusOK), "the list is read through the funnel, which publishes it")
	delete(platform.gateways, id)
	require.ErrorContains(t, steps.assertSelfHostedGatewayListed(ctx), "is not among the 3 listed")

	for _, rows := range [][][]string{
		{{"endpoints", `[]`}},
		{{"endpoints", `"http://a.example.com"`}},
		{{"endpoints", `["http://a.example.com"]`}, {"properties", `["x"]`}},
		{{"endpoints", `["http://a.example.com"]`}, {"labels", `{}`}},
	} {
		require.Error(t, steps.createSelfHostedGatewayWith(ctx, valuesTable(t, rows...)), rows)
	}
}

func TestRegistrationTokensAreRevokedOneAtATime(t *testing.T) {
	steps, ctx, _, platform := selfHostedSteps(t, map[string]any{"name": "Randil"})
	local, ok := tcontext.LocalOf(ctx)
	require.True(t, ok)
	local.Set(keyIssuedTokenIDs, "tok-of-an-earlier-gateway")
	local.Set(keyRevokedTokenIDs, "tok-of-an-earlier-gateway")
	require.NoError(t, steps.createSelfHostedGateway(ctx))
	require.Equal(t, []any{pendingEndpoint}, platform.created["endpoints"], "the console's create is unchanged")
	_, hasProperties := platform.created["properties"]
	require.False(t, hasProperties)
	require.JSONEq(t, `["`+pendingEndpoint+`"]`, optionalValue(ctx, keySelfHostedGatewayEndpoints), "every create path records what it sends")
	require.JSONEq(t, `{}`, optionalValue(ctx, keySelfHostedGatewayProperties))
	require.Error(t, steps.revokeFirstRegistrationToken(ctx), "nothing was issued yet")

	require.NoError(t, steps.generateRegistrationToken(ctx))
	require.NoError(t, steps.generateRegistrationToken(ctx))
	require.Equal(t, "tok-1,tok-2", optionalValue(ctx, keyIssuedTokenIDs), "ids, never values, are kept")
	require.NoError(t, steps.assertActiveRegistrationTokens(ctx, 2))

	require.NoError(t, steps.revokeFirstRegistrationToken(ctx))
	require.NoError(t, steps.revokeFirstRegistrationToken(ctx))
	require.Equal(t, []string{"tok-1", "tok-1"}, platform.revokes)
	require.NoError(t, steps.assertActiveRegistrationTokens(ctx, 1))
	require.NoError(t, steps.assertRevokedTokensInactive(ctx))
	require.NoError(t, steps.assertLastTokenActive(ctx))

	id := optionalValue(ctx, keySelfHostedGatewayID)
	platform.tokens[id][1]["status"] = "revoked"
	require.Error(t, steps.assertLastTokenActive(ctx))
}

func TestSelfHostedGatewayPathsEscapeID(t *testing.T) {
	require.Equal(t, "/self-hosted-gateways/id%2Fwith%20separator", selfHostedGatewayPath("id/with separator"))
	require.Equal(t, "/self-hosted-gateways/gw-1/tokens", selfHostedGatewayTokensPath("gw-1"))
}

func TestRemoveUnregisteredSelfHostedGatewayDeletesItAndReportsWhenItMayRemain(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	for _, tc := range []struct {
		status  int
		wantErr bool
	}{
		{status: http.StatusNoContent},
		{status: http.StatusNotFound},
		{status: http.StatusInternalServerError, wantErr: true},
	} {
		var deleted []string
		topo := cloudAPIStub(t, func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, http.MethodDelete, r.Method)
			deleted = append(deleted, r.URL.Path)
			w.WriteHeader(tc.status)
		})
		steps := &Steps{topo: topo, client: httpx.NewClient(httpx.Options{Timeout: 5 * time.Second})}
		ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))

		err := steps.removeUnregisteredSelfHostedGateway(ctx, "development-shgw-1")
		require.Equal(t, []string{"/self-hosted-gateways/development-shgw-1"}, deleted, "status %d", tc.status)
		if tc.wantErr {
			require.ErrorContains(t, err, `"development-shgw-1"`)
		} else {
			require.NoError(t, err, "status %d", tc.status)
		}
	}
}

// fakeConsumerAPI is the consumer's part of a portal's REST API; it checks the session and CSRF token.
type fakeConsumerAPI struct {
	// resources holds what the portal administrator created in the generic collections (views,
	// labels), keyed "<collection>/<id>". resourceRead, when set, runs after each read of one,
	// under the site's lock.
	resources    map[string]map[string]any
	resourceRead func(key string)
	// deliveries lists each webhook subscriber's deliveries. deliveriesRead, when set, runs after
	// each read of a subscriber's deliveries, under the site's lock.
	deliveries     map[string][]any
	deliveriesRead func(subscriber string)
	// events holds each webhook event the portal administrator can read, by its id; reads count
	// how often each one was asked for.
	events     map[string]map[string]any
	eventReads map[string]int

	// offered names the plans each API offers, and planNames each plan's display name.
	offered   map[string][]string
	planNames map[string]string

	// refuseCreate, when set, is how the portal answers an application create.
	refuseCreate int
	// secretStatus, when set, is the status of every answer that carries a credential.
	secretStatus int
	// failPageFrom, when set, fails every list page from that offset with 502.
	failPageFrom int
	// failOnce answers each listed call ("METHOD /path") once with its status. With status 0 it
	// drops the connection before the call takes effect, and with commitThenDrop after it.
	failOnce map[string]int
	// failEvery answers each listed call with its status every time.
	failEvery map[string]int
	// keyManagers, when set, replaces the portal's key managers.
	keyManagers []any
	// request is the call being answered, for the page it asks for.
	request *http.Request

	apps   map[string]map[string]any
	subs   map[string]map[string]any
	keys   map[string]map[string]any
	oauth2 map[string]map[string]any
	seq    int
	calls  []string

	// portalAPIs holds the metadata of each API the portal administrator created, by its id, and
	// definitionSizes the size of the definition each create sent.
	portalAPIs      map[string]map[string]any
	definitionSizes []int
	// artifactTypes is the Content-Type of each artifact upload.
	artifactTypes []string
	// onPortalAPICreate, when set, runs as an API create arrives, before it is answered.
	onPortalAPICreate func()
}

// servePortalAPICreate answers an API create as the portal does: a multipart metadata field and
// definition file, refused with 413 past the 10 MiB limit, without naming the limit.
func (a *fakeConsumerAPI) servePortalAPICreate(t *testing.T, w http.ResponseWriter, r *http.Request) {
	if a.onPortalAPICreate != nil {
		a.onPortalAPICreate()
	}
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		t.Errorf("the API create is not multipart: %v", err)
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": "Bad Request"})
		return
	}
	if artifact, _, err := r.FormFile("artifact"); err == nil {
		defer artifact.Close()
		a.artifactTypes = append(a.artifactTypes, r.Header.Get("Content-Type"))
		content, _ := io.ReadAll(artifact)
		reader, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"code": 400, "message": "Invalid artifact"})
			return
		}
		for _, entry := range reader.File {
			if entry.Name != "api.yaml" {
				continue
			}
			opened, _ := entry.Open()
			metadata, _ := io.ReadAll(opened)
			name := strings.TrimSpace(strings.TrimPrefix(strings.SplitN(string(metadata), "\n", 3)[1], "  name:"))
			if a.portalAPIs == nil {
				a.portalAPIs = map[string]map[string]any{}
			}
			a.portalAPIs[name] = map[string]any{"id": name}
			writeJSON(w, http.StatusCreated, map[string]any{"id": name})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": 400, "message": "Invalid artifact"})
		return
	}
	var metadata map[string]any
	assert.NoError(t, json.Unmarshal([]byte(r.FormValue("metadata")), &metadata))
	file, header, err := r.FormFile("definition")
	if !assert.NoError(t, err) {
		return
	}
	defer file.Close()
	definition, err := io.ReadAll(file)
	assert.NoError(t, err)
	assert.Contains(t, []string{"application/json", "application/yaml"}, header.Header.Get("Content-Type"))
	a.definitionSizes = append(a.definitionSizes, len(definition))
	if len(definition) > 10<<20 {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"code": 413, "message": "Request entity too large"})
		return
	}
	if a.portalAPIs == nil {
		a.portalAPIs = map[string]map[string]any{}
	}
	id, _ := metadata["id"].(string)
	if _, exists := a.portalAPIs[id]; exists {
		writeJSON(w, http.StatusConflict, map[string]any{"code": 409, "message": "API already exists"})
		return
	}
	a.portalAPIs[id] = metadata
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

// commitThenDrop is a failOnce status that applies the call and then drops the connection, so
// the caller never sees the answer to a call that took effect.
const commitThenDrop = -1

// fakePage pages items as the portal does: limit (default 20, at most 100) items from offset.
func fakePage(r *http.Request, items []any) map[string]any {
	limit, offset := 20, 0
	if value, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil {
		limit = min(max(value, 0), 100)
	}
	if value, err := strconv.Atoi(r.URL.Query().Get("offset")); err == nil {
		offset = max(value, 0)
	}
	slices.SortFunc(items, func(a, b any) int {
		return strings.Compare(fmt.Sprint(a), fmt.Sprint(b))
	})
	page := []any{}
	if offset < len(items) {
		page = items[offset:min(offset+limit, len(items))]
	}
	return map[string]any{"count": len(page), "list": page, "pagination": map[string]any{"limit": limit, "offset": offset, "total": len(items)}}
}

func (f *fakePortalSite) serveConsumerAPI(w http.ResponseWriter, r *http.Request) {
	api := &f.consumer
	api.request = r
	if api.apps == nil {
		api.apps, api.subs, api.keys = map[string]map[string]any{}, map[string]map[string]any{}, map[string]map[string]any{}
	}
	session := f.sessionOf(r)
	if !f.sessions[session] {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"message": "Unauthorized"})
		return
	}
	if r.Method != http.MethodGet && r.Header.Get(portalCSRFHeader) != "csrf-"+session {
		writeJSON(w, http.StatusForbidden, map[string]any{"message": "CSRF token missing or invalid"})
		return
	}
	path := strings.TrimPrefix(r.URL.Path, portalAPIBasePath)
	call := r.Method + " " + path
	api.calls = append(api.calls, call)
	if status, fail := api.failEvery[call]; fail {
		writeJSON(w, status, map[string]any{"message": http.StatusText(status)})
		return
	}
	if status, fail := api.failOnce[call]; fail && status == commitThenDrop {
		delete(api.failOnce, call)
		connection := w
		w = httptest.NewRecorder()
		defer func() {
			if conn, _, err := connection.(http.Hijacker).Hijack(); err == nil {
				_ = conn.Close()
			}
		}()
	} else if fail {
		delete(api.failOnce, call)
		if status == 0 {
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				_ = conn.Close()
			}
			return
		}
		writeJSON(w, status, map[string]any{"message": http.StatusText(status)})
		return
	}
	if offset, err := strconv.Atoi(r.URL.Query().Get("offset")); err == nil && api.failPageFrom > 0 && offset >= api.failPageFrom {
		writeJSON(w, http.StatusBadGateway, map[string]any{"message": "Bad Gateway"})
		return
	}
	if call == "POST /apis" || call == "POST /mcp-servers" {
		api.servePortalAPICreate(f.t, w, r)
		return
	}
	var body map[string]any
	if r.Body != nil && r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			f.t.Errorf("the portal API request %s does not decode: %v", call, err)
			writeJSON(w, http.StatusBadRequest, map[string]any{"message": "Bad Request"})
			return
		}
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case parts[0] == "applications" && len(parts) == 3 && parts[2] == "oauth2-keys" && r.Method == http.MethodGet:
		list := []any{}
		for _, key := range api.oauth2 {
			if key["applicationId"] == parts[1] {
				list = append(list, map[string]any{"keyId": key["keyId"], "name": key["name"]})
			}
		}
		writeJSON(w, http.StatusOK, fakePage(r, list))
	case parts[0] == "applications":
		api.serveApplications(w, r.Method, parts[1:], body)
	case parts[0] == "subscriptions":
		api.serveSubscriptions(w, r.Method, parts[1:], body)
	case parts[0] == "api-keys" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, api.keyList(func(map[string]any) bool { return true }))
	case parts[0] == "key-managers" && len(parts) == 2 && parts[1] == "metadata":
		managers := api.keyManagers
		if managers == nil {
			managers = []any{map[string]any{"id": "imported", "keyCreation": "import"}, map[string]any{"id": "thunder", "keyCreation": "register"}}
		}
		writeJSON(w, http.StatusOK, fakePage(r, managers))
	case parts[0] == "oauth2-keys":
		api.serveOAuth2Keys(w, r.Method, parts[1:], body)
	case parts[0] == "apis" && len(parts) == 1 && r.Method == http.MethodGet:
		ids := slices.Sorted(maps.Keys(api.portalAPIs))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		list := []map[string]any{}
		for i := offset; i < len(ids) && len(list) < limit; i++ {
			list = append(list, map[string]any{"id": ids[i]})
		}
		writeJSON(w, http.StatusOK, map[string]any{"list": list})
	case parts[0] == "apis" && len(parts) >= 3 && parts[2] == "api-keys" && api.offered[parts[1]] == nil:
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "API not found"})
	case parts[0] == "apis" && len(parts) >= 3 && parts[2] == "api-keys":
		api.serveAPIKeys(w, r.Method, parts[1], parts[3:], body)
	case parts[0] == "webhook-subscribers" && len(parts) == 3 && parts[2] == "deliveries" && r.Method == http.MethodGet:
		list := api.deliveries[parts[1]]
		if list == nil {
			list = []any{}
		}
		writeJSON(w, http.StatusOK, fakePage(r, list))
		if api.deliveriesRead != nil {
			api.deliveriesRead(parts[1])
		}
	case parts[0] == "webhook-events" && len(parts) == 2 && r.Method == http.MethodGet:
		if api.eventReads == nil {
			api.eventReads = map[string]int{}
		}
		api.eventReads[parts[1]]++
		event, ok := api.events[parts[1]]
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "event not found"})
			return
		}
		writeJSON(w, http.StatusOK, event)
	case parts[0] == "views" || parts[0] == "labels":
		api.serveResources(w, r.Method, parts, body, r.URL.Query())
	default:
		f.t.Errorf("unexpected portal API request %s %s", r.Method, path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (a *fakeConsumerAPI) serveApplications(w http.ResponseWriter, method string, rest []string, body map[string]any) {
	switch {
	case len(rest) == 0 && method == http.MethodPost && a.refuseCreate != 0:
		writeJSON(w, a.refuseCreate, map[string]any{"message": "refused"})
	case len(rest) == 0 && method == http.MethodPost:
		id, _ := body["id"].(string)
		if name, _ := body["displayName"].(string); id == "" && name != "" {
			// The portal derives a handle from the name when the create names none.
			id = strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(name), "-"), "-")
		}
		if _, taken := a.apps[id]; taken || id == "" {
			writeJSON(w, http.StatusConflict, map[string]any{"message": "Application already exists"})
			return
		}
		a.apps[id] = map[string]any{"id": id, "displayName": body["displayName"], "description": body["description"]}
		writeJSON(w, http.StatusCreated, a.apps[id])
	case len(rest) == 0 && method == http.MethodGet:
		list := make([]any, 0, len(a.apps))
		for _, app := range a.apps {
			list = append(list, app)
		}
		writeJSON(w, http.StatusOK, fakePage(a.request, list))
	case len(rest) == 2 && rest[1] == "api-keys" && method == http.MethodGet:
		writeJSON(w, http.StatusOK, a.keyList(func(key map[string]any) bool { return key["appId"] == rest[0] }))
	case len(rest) == 1:
		app, known := a.apps[rest[0]]
		if !known {
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "Application not found"})
			return
		}
		switch method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, app)
		case http.MethodPut:
			if _, renamed := body["id"]; renamed {
				writeJSON(w, http.StatusBadRequest, map[string]any{"message": "an update keeps the handle"})
				return
			}
			app["displayName"], app["description"] = body["displayName"], body["description"]
			writeJSON(w, http.StatusOK, app)
		case http.MethodDelete:
			delete(a.apps, rest[0])
			w.WriteHeader(http.StatusOK)
		default:
			writeMethodNotAllowed(w)
		}
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "Not Found"})
	}
}

// serveResources is a generic collection: a create keeps the body under its id, a list or a read
// returns it and a delete removes it. A body with "refuse" set is refused.
func (a *fakeConsumerAPI) serveResources(w http.ResponseWriter, method string, parts []string, body map[string]any, query url.Values) {
	if a.resources == nil {
		a.resources = map[string]map[string]any{}
	}
	switch {
	case len(parts) == 1 && method == http.MethodPost:
		if body["refuse"] == true {
			writeJSON(w, http.StatusBadRequest, map[string]any{"message": "refused"})
			return
		}
		id, _ := body["id"].(string)
		a.resources[parts[0]+"/"+id] = body
		writeJSON(w, http.StatusCreated, body)
	case len(parts) == 1 && method == http.MethodGet:
		var keys []string
		for key := range a.resources {
			if strings.HasPrefix(key, parts[0]+"/") {
				keys = append(keys, key)
			}
		}
		slices.Sort(keys)
		offset, _ := strconv.Atoi(query.Get("offset"))
		limit, err := strconv.Atoi(query.Get("limit"))
		if err != nil || limit <= 0 {
			limit = 20
		}
		list := []map[string]any{}
		for _, key := range keys[min(offset, len(keys)):min(offset+limit, len(keys))] {
			list = append(list, a.resources[key])
		}
		writeJSON(w, http.StatusOK, map[string]any{"list": list})
	case len(parts) == 2 && method == http.MethodGet:
		if stored, ok := a.resources[parts[0]+"/"+parts[1]]; ok {
			writeJSON(w, http.StatusOK, stored)
			if a.resourceRead != nil {
				a.resourceRead(parts[0] + "/" + parts[1])
			}
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "Not found"})
	case len(parts) == 2 && method == http.MethodDelete:
		if _, ok := a.resources[parts[0]+"/"+parts[1]]; !ok {
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "Not found"})
			return
		}
		delete(a.resources, parts[0]+"/"+parts[1])
		w.WriteHeader(http.StatusNoContent)
	default:
		writeMethodNotAllowed(w)
	}
}

func (a *fakeConsumerAPI) statusOr(status int) int {
	if a.secretStatus != 0 {
		return a.secretStatus
	}
	return status
}

func (a *fakeConsumerAPI) offers(api, plan string) bool {
	return slices.Contains(a.offered[api], plan)
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"message": "Method Not Allowed"})
}

func (a *fakeConsumerAPI) serveSubscriptions(w http.ResponseWriter, method string, rest []string, body map[string]any) {
	if len(rest) == 0 && method == http.MethodPost {
		artifact, _ := body["artifactId"].(string)
		plan, _ := body["subscriptionPlanId"].(string)
		if !a.offers(artifact, plan) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"message": "Subscription plan not found for this API"})
			return
		}
		for _, sub := range a.subs {
			if sub["artifactId"] == artifact {
				writeJSON(w, http.StatusConflict, map[string]any{"message": "A subscription for this API already exists"})
				return
			}
		}
		a.seq++
		id := "sub-" + strconv.Itoa(a.seq)
		a.subs[id] = map[string]any{"subscriptionId": id, "subscriptionToken": "token-" + strconv.Itoa(a.seq), "status": "ACTIVE",
			"artifactId": artifact, "subscriptionPlanName": a.planNames[plan]}
		writeJSON(w, http.StatusCreated, a.subs[id])
		return
	}
	if len(rest) == 0 && method == http.MethodGet {
		artifact := a.request.URL.Query().Get("artifactId")
		if artifact != "" && a.offered[artifact] == nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "API not found"})
			return
		}
		list := make([]any, 0, len(a.subs))
		for _, sub := range a.subs {
			if artifact == "" || sub["artifactId"] == artifact {
				list = append(list, sub)
			}
		}
		writeJSON(w, http.StatusOK, fakePage(a.request, list))
		return
	}
	if len(rest) == 0 {
		writeMethodNotAllowed(w)
		return
	}
	sub, known := a.subs[rest[0]]
	if !known {
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "Subscription not found"})
		return
	}
	switch {
	case len(rest) == 1 && method == http.MethodGet:
		writeJSON(w, http.StatusOK, sub)
	case len(rest) == 1 && method == http.MethodPut:
		if status := body["status"]; status != "ACTIVE" && status != "INACTIVE" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"message": "Invalid subscription status"})
			return
		}
		sub["status"] = body["status"]
		writeJSON(w, http.StatusOK, sub)
	case len(rest) == 1 && method == http.MethodDelete:
		delete(a.subs, rest[0])
		writeJSON(w, http.StatusOK, map[string]any{"message": "Subscription deleted successfully"})
	case len(rest) == 2 && method != http.MethodPost:
		writeMethodNotAllowed(w)
	case len(rest) == 2 && rest[1] == "change-plan":
		plan, _ := body["planId"].(string)
		if !a.offers(sub["artifactId"].(string), plan) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"message": "Subscription plan not found for this API"})
			return
		}
		sub["subscriptionPlanName"] = a.planNames[plan]
		writeJSON(w, http.StatusOK, sub)
	case len(rest) == 2 && rest[1] == "regenerate-token":
		a.seq++
		sub["subscriptionToken"] = "token-" + strconv.Itoa(a.seq)
		writeJSON(w, http.StatusOK, sub)
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "Not Found"})
	}
}

func (a *fakeConsumerAPI) keyList(keep func(map[string]any) bool) map[string]any {
	list := []any{}
	for _, key := range a.keys {
		if keep(key) {
			list = append(list, map[string]any{"id": key["id"], "apiId": key["apiId"], "appId": key["appId"], "status": key["status"]})
		}
	}
	return fakePage(a.request, list)
}

func (a *fakeConsumerAPI) serveAPIKeys(w http.ResponseWriter, method, apiID string, rest []string, body map[string]any) {
	if len(rest) == 0 && method == http.MethodGet {
		writeJSON(w, http.StatusOK, a.keyList(func(key map[string]any) bool { return key["apiId"] == apiID }))
		return
	}
	if len(rest) != 1 || method != http.MethodPost {
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "Not Found"})
		return
	}
	if rest[0] == "generate" {
		a.seq++
		id := "key-" + strconv.Itoa(a.seq)
		a.keys[id] = map[string]any{"id": id, "apiId": apiID, "status": "ACTIVE", "value": "value-" + strconv.Itoa(a.seq)}
		writeJSON(w, a.statusOr(http.StatusCreated), map[string]any{"id": id, "displayName": body["displayName"], "key": a.keys[id]["value"], "status": "ACTIVE"})
		return
	}
	id, _ := body["keyId"].(string)
	key, known := a.keys[id]
	if !known || key["apiId"] != apiID {
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "API key not found"})
		return
	}
	switch rest[0] {
	case "regenerate":
		a.seq++
		key["value"] = "value-" + strconv.Itoa(a.seq)
		writeJSON(w, a.statusOr(http.StatusOK), map[string]any{"id": id, "key": key["value"], "status": key["status"]})
	case "revoke":
		if key["status"] == "REVOKED" {
			writeJSON(w, http.StatusConflict, map[string]any{"message": "API key is already revoked"})
			return
		}
		key["status"] = "REVOKED"
		w.WriteHeader(http.StatusNoContent)
	case "associate":
		key["appId"] = body["appId"]
		writeJSON(w, http.StatusOK, map[string]any{"message": "API key associated"})
	case "dissociate":
		delete(key, "appId")
		w.WriteHeader(http.StatusNoContent)
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "Not Found"})
	}
}

// consumerSteps signs a consumer up on a fake portal whose api-1 offers plan-1 and, as the other
// plan, plan-2.
func consumerSteps(t *testing.T) (*fakePortalSite, *Steps, context.Context, *cleanup.Registry) {
	t.Helper()
	site := newFakePortalSite(t)
	site.consumer.offered = map[string][]string{"api-1": {"plan-1", "plan-2"}}
	site.consumer.planNames = map[string]string{"plan-1": "Synthetic plan-1", "plan-2": "Synthetic plan-2"}
	steps, ctx := signInSteps(t, site)
	registry, err := cleanup.Of(ctx)
	require.NoError(t, err)
	for key, value := range map[string]string{keyAPIID: "api-1", keyPlanID: "plan-1", keySecondPlanID: "plan-2"} {
		require.NoError(t, tcontext.Set(ctx, key, value))
	}
	require.NoError(t, steps.signUpConsumer(ctx))
	return site, steps, ctx, registry
}

func publishedStatusOf(t *testing.T, ctx context.Context) int {
	t.Helper()
	resp, err := httpx.Published(ctx)
	require.NoError(t, err)
	return resp.StatusCode
}

// scenarioPending names the pending cleanup registrations other than the runner's sweep.
func scenarioPending(registry *cleanup.Registry) []string {
	ids := []string{}
	for _, resource := range registry.Pending() {
		if resource.Kind.Name != kindConsumerLeftovers.Name {
			ids = append(ids, resource.Kind.Name+":"+resource.ID)
		}
	}
	return ids
}

// calledCollections names the method and first path segment of each call the fake answered.
func calledCollections(calls []string) []string {
	collections := []string{}
	for _, call := range calls {
		method, path, _ := strings.Cut(call, " ")
		collection, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
		collections = append(collections, method+" "+collection)
	}
	return collections
}

func TestConsumerCallsNeedASignedInSessionAndRepeatItsCSRFToken(t *testing.T) {
	site := newFakePortalSite(t)
	visitorSteps, visitorCtx := signInSteps(t, site)
	require.ErrorContains(t, visitorSteps.createConsumerApplication(visitorCtx), "opened no managed API Portal",
		"a consumer call needs the scenario's browser")
	_, _, err := visitorSteps.openSignIn(visitorCtx)
	require.NoError(t, err)
	visitor, err := scenarioBrowser(visitorCtx)
	require.NoError(t, err)
	_, err = visitor.apiRequest(visitorCtx, http.MethodPost, "/applications", map[string]any{})
	require.ErrorIs(t, err, errNoConsumerSession, "a visitor who never signed in has no token to repeat")

	_, _, ctx, _ := consumerSteps(t)
	browser, err := scenarioBrowser(ctx)
	require.NoError(t, err)
	resp, err := browser.apiRequest(ctx, http.MethodGet, "/applications", nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, "a read sends no token")
	browser.jar.SetCookies(browser.portal, []*http.Cookie{{Name: portalCSRFCookie, Value: "forged", Path: "/api-portal"}})
	resp, err = browser.apiRequest(ctx, http.MethodPost, "/applications", map[string]any{"id": "x"})
	require.NoError(t, err)
	require.Equal(t, http.StatusForbidden, resp.StatusCode, "the call repeats the token the browser holds")
}

func TestSignUpRegistersTheRunnersSweepOfTheConsumersPortal(t *testing.T) {
	_, _, ctx, registry := consumerSteps(t)
	username, _, err := consumerCredentials(ctx)
	require.NoError(t, err)
	var sweeps []cleanup.Resource
	for _, resource := range registry.Pending() {
		if resource.Kind.Name == kindConsumerLeftovers.Name {
			sweeps = append(sweeps, resource)
		}
	}
	require.Len(t, sweeps, 1)
	require.Equal(t, username, sweeps[0].ID)
	require.NoError(t, registry.Sweep(ctx))
	require.Len(t, registry.Pending(), 1, "the sweep is the runner's, so a scenario's cleanup leaves it")
}

func TestConsumerApplicationLifecycle(t *testing.T) {
	_, steps, ctx, registry := consumerSteps(t)

	require.NoError(t, steps.createConsumerApplication(ctx))
	id, err := requiredValue(ctx, keyConsumerApplicationID)
	require.NoError(t, err)
	require.Equal(t, []string{"portal-application:" + id}, scenarioPending(registry))
	require.Equal(t, http.StatusCreated, publishedStatusOf(t, ctx))
	require.NoError(t, steps.assertConsumerListing(ctx, "applications", "include", "synthetic application", ""))
	require.ErrorContains(t, steps.assertConsumerListing(ctx, "applications", "not include", "synthetic application", ""), "still include")

	table := valuesTable(t, []string{"displayName", "Renamed " + id}, []string{"description", "Renamed."})
	require.NoError(t, steps.updateConsumerApplication(ctx, table))
	require.Equal(t, http.StatusOK, publishedStatusOf(t, ctx), "an update keeps the handle the application was created with")
	require.NoError(t, steps.readConsumerApplication(ctx))
	read, err := httpx.Published(ctx)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, read.StatusCode)
	var answer map[string]any
	require.NoError(t, json.Unmarshal(read.Body, &answer))
	require.Equal(t, id, answer["id"])
	require.Equal(t, "Renamed "+id, answer["displayName"], "the read returns the renamed application")
	require.ErrorContains(t, steps.updateConsumerApplication(ctx, valuesTable(t, []string{"id", "other"})), `unsupported application field "id"`)

	require.NoError(t, steps.deleteConsumerApplication(ctx))
	require.Equal(t, http.StatusOK, publishedStatusOf(t, ctx))
	require.Empty(t, scenarioPending(registry), "an application the scenario deleted is no longer cleanup's")
	require.NoError(t, steps.readConsumerApplication(ctx))
	require.Equal(t, http.StatusNotFound, publishedStatusOf(t, ctx))
	require.NoError(t, steps.assertConsumerListing(ctx, "applications", "not include", "synthetic application", ""))
}

func TestCreateConsumerApplicationKeepsTheRegistrationOnlyOfWhatThePortalMayHaveStored(t *testing.T) {
	site, steps, ctx, registry := consumerSteps(t)
	site.consumer.refuseCreate = http.StatusConflict
	require.ErrorContains(t, steps.createConsumerApplication(ctx), "409")
	require.Empty(t, scenarioPending(registry), "a refused create stored nothing")

	site.consumer.refuseCreate = http.StatusBadGateway
	require.ErrorContains(t, steps.createConsumerApplication(ctx), "502")
	require.Len(t, scenarioPending(registry), 1, "a server error can follow a stored application, so it stays registered")
	require.NoError(t, registry.Sweep(ctx), "an application the portal never stored is already gone")
}

func TestSubscribeConsumerRegistersTheAPIsSubscriptionsBeforeTheCall(t *testing.T) {
	site, steps, ctx, registry := consumerSteps(t)
	site.consumer.offered["api-1"] = []string{"plan-1"}

	require.NoError(t, steps.subscribeConsumer(ctx, "the other"), "a refusal is left to the status assertion")
	require.Equal(t, http.StatusBadRequest, publishedStatusOf(t, ctx))
	require.Equal(t, []string{"portal-subscriptions:api-1"}, scenarioPending(registry),
		"the API's subscriptions are registered before the call, so one whose answer is lost is still removed")
	_, err := requiredValue(ctx, keyConsumerSubscriptionID)
	require.Error(t, err)

	require.NoError(t, steps.subscribeConsumer(ctx, "the"))
	require.Equal(t, http.StatusCreated, publishedStatusOf(t, ctx))
	id, err := requiredValue(ctx, keyConsumerSubscriptionID)
	require.NoError(t, err)
	require.NoError(t, steps.assertConsumerListing(ctx, "subscriptions", "include", "synthetic subscription", ""))

	require.NoError(t, steps.subscribeConsumer(ctx, "the"))
	require.Equal(t, http.StatusConflict, publishedStatusOf(t, ctx))
	again, err := requiredValue(ctx, keyConsumerSubscriptionID)
	require.NoError(t, err)
	require.Equal(t, id, again, "a refused second subscription leaves the first one the scenario's")
	require.Equal(t, []string{"portal-subscriptions:api-1"}, scenarioPending(registry), "one registration per API")

	require.NoError(t, registry.Sweep(ctx))
	require.Empty(t, site.consumer.subs)
}

func TestConsumerSubscriptionChangesPlanStatusAndToken(t *testing.T) {
	site, steps, ctx, registry := consumerSteps(t)
	require.NoError(t, steps.subscribeConsumer(ctx, "the"))
	id, err := requiredValue(ctx, keyConsumerSubscriptionID)
	require.NoError(t, err)

	require.NoError(t, steps.changeConsumerPlan(ctx, "the other"))
	require.Equal(t, http.StatusOK, publishedStatusOf(t, ctx))
	require.Equal(t, "Synthetic plan-2", site.consumer.subs[id]["subscriptionPlanName"])

	require.NoError(t, steps.setConsumerSubscriptionStatus(ctx, "INACTIVE"))
	require.Equal(t, "INACTIVE", site.consumer.subs[id]["status"])
	require.NoError(t, steps.setConsumerSubscriptionStatus(ctx, "ACTIVE"))
	require.Equal(t, "ACTIVE", site.consumer.subs[id]["status"])

	require.NoError(t, steps.changeConsumerPlan(ctx, "a missing"))
	require.Equal(t, http.StatusBadRequest, publishedStatusOf(t, ctx))
	require.Equal(t, "Synthetic plan-2", site.consumer.subs[id]["subscriptionPlanName"], "a refused move leaves the plan")
	for _, status := range []string{"PAUSED", "EXPIRED"} {
		require.NoError(t, steps.setConsumerSubscriptionStatus(ctx, status))
		require.Equal(t, http.StatusBadRequest, publishedStatusOf(t, ctx), status)
		require.Equal(t, "ACTIVE", site.consumer.subs[id]["status"], status)
	}
	require.NoError(t, steps.readConsumerSubscription(ctx, "a missing"))
	require.Equal(t, http.StatusNotFound, publishedStatusOf(t, ctx), "a subscription no one holds is not found")
	missing, err := consumerSubscriptionOr(ctx, "a missing")
	require.NoError(t, err)
	require.NotEqual(t, id, missing)

	require.NoError(t, steps.readConsumerSubscription(ctx, "the synthetic"))
	require.NoError(t, steps.assertConsumerSubscriptionToken(ctx, "unchanged"))
	require.ErrorContains(t, steps.assertConsumerSubscriptionToken(ctx, "replaced"), "kept its token")
	require.NoError(t, steps.regenerateConsumerSubscriptionToken(ctx))
	err = steps.assertConsumerSubscriptionToken(ctx, "unchanged")
	require.ErrorContains(t, err, "token changed")
	require.NotContains(t, err.Error(), "token-", "an error never repeats a token")
	require.NoError(t, steps.assertConsumerSubscriptionToken(ctx, "replaced"))
	require.NoError(t, steps.readConsumerSubscription(ctx, "the synthetic"))
	require.NoError(t, steps.assertConsumerSubscriptionToken(ctx, "unchanged"), "the replaced token is the one the subscription keeps")

	require.NoError(t, steps.unsubscribeConsumer(ctx))
	require.Equal(t, http.StatusOK, publishedStatusOf(t, ctx))
	require.Equal(t, []string{"portal-subscriptions:api-1"}, scenarioPending(registry),
		"the scenario may subscribe again, so the API's subscriptions stay registered")
	require.NoError(t, steps.readConsumerSubscription(ctx, "the synthetic"))
	require.Equal(t, http.StatusNotFound, publishedStatusOf(t, ctx))
	require.NoError(t, steps.assertConsumerListing(ctx, "subscriptions", "not include", "synthetic subscription", ""))
	require.NoError(t, registry.Sweep(ctx), "an API with no subscription left is already clean")
}

func TestConsumerAPIKeyLifecycle(t *testing.T) {
	site, steps, ctx, registry := consumerSteps(t)
	require.NoError(t, steps.createConsumerApplication(ctx))
	app, err := requiredValue(ctx, keyConsumerApplicationID)
	require.NoError(t, err)

	require.NoError(t, steps.generateConsumerAPIKey(ctx))
	_, err = httpx.Published(ctx)
	require.Error(t, err, "the answer that carries the key is never published")
	id, err := requiredValue(ctx, keyConsumerAPIKeyID)
	require.NoError(t, err)
	first, err := requiredValue(ctx, keyAPIKey)
	require.NoError(t, err)
	require.Equal(t, site.consumer.keys[id]["value"], first)
	require.Contains(t, scenarioPending(registry), "portal-api-keys:api-1")

	require.NoError(t, steps.assertConsumerListing(ctx, "API keys for the synthetic REST API", "include", "API key", "ACTIVE"))
	require.NoError(t, steps.assertConsumerListing(ctx, "API keys", "include", "API key", "ACTIVE"))
	require.ErrorContains(t, steps.assertConsumerListing(ctx, "API keys", "include", "API key", "REVOKED"), `listed as "ACTIVE"`)
	require.NoError(t, steps.assertConsumerListing(ctx, "API keys of the synthetic application", "not include", "API key", ""))

	require.NoError(t, steps.changeConsumerAPIKeyApplication(ctx, "associates the API key with"))
	require.Equal(t, http.StatusOK, publishedStatusOf(t, ctx))
	require.Equal(t, app, site.consumer.keys[id]["appId"])
	require.NoError(t, steps.assertConsumerListing(ctx, "API keys of the synthetic application", "include", "API key", "ACTIVE"))
	require.NoError(t, steps.changeConsumerAPIKeyApplication(ctx, "dissociates the API key from"))
	require.Equal(t, http.StatusNoContent, publishedStatusOf(t, ctx))
	require.NoError(t, steps.assertConsumerListing(ctx, "API keys of the synthetic application", "not include", "API key", ""))

	require.NoError(t, steps.regenerateConsumerAPIKey(ctx))
	previous, err := requiredValue(ctx, keyPreviousAPIKey)
	require.NoError(t, err)
	current, err := requiredValue(ctx, keyAPIKey)
	require.NoError(t, err)
	require.Equal(t, first, previous)
	require.Equal(t, site.consumer.keys[id]["value"], current)
	require.NotEqual(t, previous, current)

	require.NoError(t, steps.revokeConsumerAPIKey(ctx))
	require.Equal(t, http.StatusNoContent, publishedStatusOf(t, ctx))
	require.NoError(t, steps.assertConsumerListing(ctx, "API keys for the synthetic REST API", "include", "API key", "REVOKED"))
	require.NoError(t, registry.Sweep(ctx), "a key the scenario revoked needs nothing more")
}

func TestConsumerCleanupRemovesWhatTheConsumerCreatedInOrder(t *testing.T) {
	site, steps, ctx, registry := consumerSteps(t)
	require.NoError(t, steps.createConsumerApplication(ctx))
	require.NoError(t, steps.subscribeConsumer(ctx, "the"))
	require.NoError(t, steps.generateConsumerAPIKey(ctx))
	require.NoError(t, steps.changeConsumerAPIKeyApplication(ctx, "associates the API key with"))
	// A subscription and a key the portal stored although their answers never arrived.
	site.consumer.subs["sub-lost"] = map[string]any{"subscriptionId": "sub-lost", "artifactId": "api-1", "status": "ACTIVE"}
	site.consumer.keys["key-lost"] = map[string]any{"id": "key-lost", "apiId": "api-1", "status": "ACTIVE"}
	site.consumer.calls = nil

	require.NoError(t, registry.Sweep(ctx))
	require.Empty(t, scenarioPending(registry))
	require.Empty(t, site.consumer.subs)
	require.Empty(t, site.consumer.apps)
	for _, key := range site.consumer.keys {
		require.Equal(t, "REVOKED", key["status"])
	}
	require.Equal(t, []string{"GET subscriptions", "DELETE subscriptions", "DELETE subscriptions",
		"GET apis", "POST apis", "POST apis", "DELETE applications"}, calledCollections(site.consumer.calls),
		"subscriptions and keys go before the application a key can name, and the lost ones go too")
}

func TestConsumerCleanupSignsTheConsumerInAgainWhenTheSessionEnded(t *testing.T) {
	site, steps, ctx, registry := consumerSteps(t)
	require.NoError(t, steps.createConsumerApplication(ctx))
	require.NoError(t, steps.subscribeConsumer(ctx, "the"))
	require.NoError(t, steps.generateConsumerAPIKey(ctx))
	for session := range site.sessions {
		delete(site.sessions, session)
	}

	require.NoError(t, registry.Sweep(ctx), "an ended session is replaced, not a cleanup failure")
	require.Empty(t, site.consumer.subs)
	require.Empty(t, site.consumer.apps)
	for _, key := range site.consumer.keys {
		require.Equal(t, "REVOKED", key["status"])
	}
}

func TestConsumerCleanupFailsWhenTheConsumerCannotSignIn(t *testing.T) {
	site := newFakePortalSite(t)
	_, ctx := signInSteps(t, site)
	registry, err := cleanup.Of(ctx)
	require.NoError(t, err)
	require.NoError(t, cleanup.Register(ctx, cleanup.Resource{Kind: kindConsumerApplication, ID: "syn-app-1", Actor: consumerActor}))
	err = registry.Sweep(ctx)
	require.ErrorContains(t, err, "signing the consumer in to clean up")
	require.ErrorContains(t, err, "signed up no consumer")
}

func TestTheRunnersSweepEmptiesTheConsumersPortal(t *testing.T) {
	site, steps, ctx, registry := consumerSteps(t)
	require.NoError(t, steps.createConsumerApplication(ctx))
	require.NoError(t, steps.subscribeConsumer(ctx, "the"))
	require.NoError(t, steps.generateConsumerAPIKey(ctx))
	for i := range 150 {
		id := "syn-app-extra-" + strconv.Itoa(i)
		site.consumer.apps[id] = map[string]any{"id": id}
	}
	// The scenario's cleanup failed, and the runner's last scenario left a visitor's browser.
	for _, resource := range registry.Pending() {
		if resource.Kind.Name != kindConsumerLeftovers.Name {
			registry.Deregister(resource.Kind, resource.ID)
		}
	}
	_, _, err := steps.openSignIn(ctx)
	require.NoError(t, err)

	require.NoError(t, registry.SweepRunner(ctx))
	require.Empty(t, registry.Pending())
	require.Empty(t, site.consumer.subs)
	require.Empty(t, site.consumer.apps, "every page of the consumer's applications is removed")
	for _, key := range site.consumer.keys {
		require.Equal(t, "REVOKED", key["status"])
	}
}

func TestListingForMatchesTheItemToItsList(t *testing.T) {
	for list, item := range map[string]string{
		"applications": "synthetic application", "subscriptions": "synthetic subscription", "API keys": "API key",
		"API keys for the synthetic REST API": "API key", "API keys of the synthetic application": "API key",
	} {
		_, err := listingFor(list, item, "")
		require.NoError(t, err, list)
	}
	_, err := listingFor("applications", "API key", "")
	require.ErrorContains(t, err, "hold no API key")
	_, err = listingFor("subscriptions", "synthetic subscription", "ACTIVE")
	require.ErrorContains(t, err, "only an API key is listed with a status")
	_, err = listingFor("webhooks", "API key", "")
	require.ErrorContains(t, err, "unsupported consumer list")
	_, steps, ctx, _ := consumerSteps(t)
	require.ErrorContains(t, steps.assertConsumerListing(ctx, "API keys", "not include", "API key", "REVOKED"), "only for an item the list should include")
}

func TestApplicationBody(t *testing.T) {
	created, err := applicationBody("syn-app-1", true, nil)
	require.NoError(t, err)
	require.Equal(t, map[string]any{"id": "syn-app-1", "displayName": "Synthetic syn-app-1", "description": consumerResourceDescription}, created)
	updated, err := applicationBody("syn-app-1", false, map[string]string{"displayName": "Renamed"})
	require.NoError(t, err)
	require.Equal(t, map[string]any{"displayName": "Renamed", "description": consumerResourceDescription}, updated)
	_, err = applicationBody("syn-app-1", false, map[string]string{"owner": "x"})
	require.ErrorContains(t, err, `unsupported application field "owner"`)
}

func TestSendWithCredentialSendsEachStoredCredentialAsItShould(t *testing.T) {
	var got [][2]string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, [2]string{r.Header.Get("Authorization"), r.Header.Get("Subscription-Key")})
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	steps := &Steps{funnel: httpx.NewFunnel(httpx.NewClient(httpx.Options{Timeout: 5 * time.Second, InsecureSkipVerify: true}), 0, 0),
		dataPlaneURLResolver: func(_ context.Context, target string) (string, error) { return target, nil }}
	for key, value := range map[string]string{
		keyConsumerSubscriptionToken: "token-2", keyPreviousSubscriptionToken: "token-1", keyAccessToken: "aGVhZA.Ym9keQ.c2ln",
	} {
		require.NoError(t, tcontext.Set(ctx, key, value))
	}

	for _, send := range []struct{ header, credential string }{
		{"Subscription-Key", "subscription token"}, {"Subscription-Key", "previous subscription token"},
		{"Authorization", "access token"}, {"Authorization", "access token with a forged signature"},
	} {
		require.NoError(t, steps.sendWithCredentialUntilStatus(ctx, http.MethodGet, server.URL, send.header, send.credential, http.StatusOK))
	}
	require.Equal(t, [][2]string{
		{"", "token-2"}, {"", "token-1"}, {"Bearer aGVhZA.Ym9keQ.c2ln", ""}, {"Bearer aGVhZA.Ym9keQ.A2ln", ""},
	}, got, "a subscription token is sent as it is in its own header, an access token as a bearer token, and a forged one with another signature")
}

func TestForgeSignatureChangesOnlyTheSignature(t *testing.T) {
	for token, want := range map[string]string{"h.b.sig": "h.b.Aig", "h.b.Asig": "h.b.Bsig"} {
		forged, err := forgeSignature(token)
		require.NoError(t, err)
		require.Equal(t, want, forged)
	}
	for _, token := range []string{"", "opaque", "h.b.", "h.b"} {
		_, err := forgeSignature(token)
		require.ErrorContains(t, err, "not a signed JWT", token)
	}
}

func TestRegeneratingASubscriptionTokenKeepsThePreviousOne(t *testing.T) {
	_, steps, ctx, _ := consumerSteps(t)
	require.NoError(t, steps.subscribeConsumer(ctx, "the"))
	first, err := requiredValue(ctx, keyConsumerSubscriptionToken)
	require.NoError(t, err)
	require.NoError(t, steps.regenerateConsumerSubscriptionToken(ctx))
	require.NoError(t, steps.assertConsumerSubscriptionToken(ctx, "replaced"))
	previous, err := requiredValue(ctx, keyPreviousSubscriptionToken)
	require.NoError(t, err)
	current, err := requiredValue(ctx, keyConsumerSubscriptionToken)
	require.NoError(t, err)
	require.Equal(t, first, previous)
	require.NotEqual(t, first, current)
}

func TestRegisteringKeyManagerPicksOneThatRegistersClients(t *testing.T) {
	id, err := registeringKeyManager([]map[string]any{
		{"id": "imported", "keyCreation": "import"}, {"id": "thunder", "keyCreation": "register"},
	})
	require.NoError(t, err)
	require.Equal(t, "thunder", id)
	_, err = registeringKeyManager([]map[string]any{{"id": "imported", "keyCreation": "import"}})
	require.ErrorContains(t, err, "none of the portal's 1 key managers registers clients")
}

// serveOAuth2Keys serves the fake portal's OAuth2 keys, registered with its one key manager.
func (a *fakeConsumerAPI) serveOAuth2Keys(w http.ResponseWriter, method string, rest []string, body map[string]any) {
	if a.oauth2 == nil {
		a.oauth2 = map[string]map[string]any{}
	}
	switch {
	case len(rest) == 0 && method == http.MethodPost:
		properties, _ := body["properties"].(map[string]any)
		if body["keyManagerId"] != "thunder" || properties["client_name"] == nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"message": "keyManagerId and client_name are required"})
			return
		}
		a.seq++
		id := "oauth-" + strconv.Itoa(a.seq)
		a.oauth2[id] = map[string]any{"keyId": id, "name": properties["client_name"], "secret": "secret-" + strconv.Itoa(a.seq)}
		writeJSON(w, a.statusOr(http.StatusCreated), map[string]any{"keyId": id, "name": properties["client_name"],
			"consumerKey": "client-" + strconv.Itoa(a.seq), "consumerSecret": a.oauth2[id]["secret"]})
	case len(rest) == 0 && method == http.MethodGet:
		list := []any{}
		for _, key := range a.oauth2 {
			list = append(list, map[string]any{"keyId": key["keyId"], "name": key["name"], "consumerSecret": ""})
		}
		writeJSON(w, http.StatusOK, fakePage(a.request, list))
	case len(rest) == 0:
		writeMethodNotAllowed(w)
	default:
		key, known := a.oauth2[rest[0]]
		if !known {
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "OAuth2 key not found"})
			return
		}
		switch {
		case len(rest) == 1 && method == http.MethodDelete:
			delete(a.oauth2, rest[0])
			w.WriteHeader(http.StatusNoContent)
		case len(rest) == 2 && method != http.MethodPost:
			writeMethodNotAllowed(w)
		case len(rest) == 2 && rest[1] == "associate":
			key["applicationId"] = body["applicationId"]
			writeJSON(w, http.StatusOK, map[string]any{"application": map[string]any{"id": body["applicationId"]}})
		case len(rest) == 2 && rest[1] == "dissociate":
			delete(key, "applicationId")
			w.WriteHeader(http.StatusNoContent)
		case len(rest) == 2 && rest[1] == "generate-token":
			if body["consumerSecret"] != key["secret"] {
				writeJSON(w, http.StatusBadRequest, map[string]any{"message": "The key manager refused these credentials."})
				return
			}
			writeJSON(w, a.statusOr(http.StatusOK), map[string]any{"accessToken": "aGVhZA.Ym9keQ." + rest[0], "tokenType": "Bearer"})
		default:
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "Not Found"})
		}
	}
}

func TestConsumerOAuth2KeysIssueATokenAndFollowTheirApplication(t *testing.T) {
	site, steps, ctx, registry := consumerSteps(t)
	require.NoError(t, steps.createConsumerApplication(ctx))

	require.NoError(t, steps.createConsumerOAuth2Keys(ctx))
	_, err := httpx.Published(ctx)
	require.Error(t, err, "the answer that carries the client secret is never published")
	name, err := requiredValue(ctx, keyConsumerOAuth2ClientName)
	require.NoError(t, err)
	require.Contains(t, scenarioPending(registry), "portal-oauth2-keys:"+name, "the client is registered for cleanup by its name")
	id, err := requiredValue(ctx, keyConsumerOAuth2KeyID)
	require.NoError(t, err)
	require.NoError(t, steps.assertConsumerListing(ctx, "OAuth2 keys", "include", "OAuth2 keys", ""))
	require.NoError(t, steps.assertConsumerListing(ctx, "OAuth2 keys of the synthetic application", "not include", "OAuth2 keys", ""))

	require.NoError(t, steps.changeConsumerOAuth2KeysApplication(ctx, "associates the OAuth2 keys with"))
	require.Equal(t, http.StatusOK, publishedStatusOf(t, ctx))
	require.NoError(t, steps.assertConsumerListing(ctx, "OAuth2 keys of the synthetic application", "include", "OAuth2 keys", ""))

	require.NoError(t, steps.generateConsumerAccessToken(ctx))
	token, err := requiredValue(ctx, keyAccessToken)
	require.NoError(t, err)
	require.Equal(t, "aGVhZA.Ym9keQ."+id, token)

	require.NoError(t, steps.changeConsumerOAuth2KeysApplication(ctx, "dissociates the OAuth2 keys from"))
	require.Equal(t, http.StatusNoContent, publishedStatusOf(t, ctx))
	require.NoError(t, steps.assertConsumerListing(ctx, "OAuth2 keys of the synthetic application", "not include", "OAuth2 keys", ""))

	// A client the portal registered although its answer never arrived, under another name.
	site.consumer.oauth2["oauth-lost"] = map[string]any{"keyId": "oauth-lost", "name": name}
	site.consumer.oauth2["oauth-other"] = map[string]any{"keyId": "oauth-other", "name": "someone-else"}
	require.NoError(t, registry.Sweep(ctx))
	require.Equal(t, []string{"oauth-other"}, slices.Collect(maps.Keys(site.consumer.oauth2)),
		"cleanup deletes the scenario's clients, the lost one too, and no other")
}

func TestTheRunnersSweepDeletesTheConsumersOAuth2Keys(t *testing.T) {
	site, steps, ctx, registry := consumerSteps(t)
	require.NoError(t, steps.createConsumerOAuth2Keys(ctx))
	for _, resource := range registry.Pending() {
		if resource.Kind.Name != kindConsumerLeftovers.Name {
			registry.Deregister(resource.Kind, resource.ID)
		}
	}
	require.NoError(t, registry.SweepRunner(ctx))
	require.Empty(t, site.consumer.oauth2)
}

func TestCredentialAnswersWithAnUnexpectedStatusAreReportedWithoutTheirBody(t *testing.T) {
	site, steps, ctx, _ := consumerSteps(t)
	require.NoError(t, steps.generateConsumerAPIKey(ctx))
	require.NoError(t, steps.createConsumerOAuth2Keys(ctx))
	site.consumer.secretStatus = http.StatusAccepted

	for name, step := range map[string]func(context.Context) error{
		"generate an API key":      steps.generateConsumerAPIKey,
		"regenerate the API key":   steps.regenerateConsumerAPIKey,
		"create OAuth2 keys":       steps.createConsumerOAuth2Keys,
		"generate an access token": steps.generateConsumerAccessToken,
	} {
		err := step(ctx)
		require.ErrorContains(t, err, "-> 202", name)
		for _, secret := range []string{"value-", "secret-", "aGVhZA"} {
			require.NotContains(t, err.Error(), secret, "%s: an error never repeats a credential", name)
		}
	}
}

func TestPublishedSubscriptionAnswersCarryNoToken(t *testing.T) {
	site, steps, ctx, _ := consumerSteps(t)
	require.NoError(t, steps.subscribeConsumer(ctx, "the"))
	id, err := requiredValue(ctx, keyConsumerSubscriptionID)
	require.NoError(t, err)
	token := site.consumer.subs[id][subscriptionTokenField].(string)

	published, err := httpx.Published(ctx)
	require.NoError(t, err)
	require.NotContains(t, string(published.Body), token)
	require.Contains(t, string(published.Body), redactedValue)
	err = steps.assertCloudResponseStatus(ctx, http.StatusOK)
	require.Error(t, err)
	require.NotContains(t, err.Error(), token, "a failed status assertion never repeats the token")

	require.NoError(t, steps.assertConsumerListing(ctx, "subscriptions", "include", "synthetic subscription", ""))
	published, err = httpx.Published(ctx)
	require.NoError(t, err)
	require.NotContains(t, string(published.Body), token, "a list's tokens are redacted too")
	require.NoError(t, steps.readConsumerSubscription(ctx, "the synthetic"))
	require.NoError(t, steps.assertConsumerSubscriptionToken(ctx, "unchanged"), "the token assertion still sees the token")
}

func TestRedactSubscriptionTokensLeavesOtherAnswersAlone(t *testing.T) {
	for _, body := range []string{`not json`, `{"id":"syn-app-1"}`, `[1,2]`} {
		resp := &httpx.Response{StatusCode: http.StatusOK, Body: []byte(body)}
		redacted, token := redactSubscriptionTokens(resp)
		require.Empty(t, token, body)
		if json.Valid([]byte(body)) {
			require.JSONEq(t, body, string(redacted.Body))
		} else {
			require.Equal(t, body, string(redacted.Body), "an answer that is not JSON is passed through")
		}
	}
}

// fillApplicationsBefore adds n applications that the portal lists before the scenario's, which
// match it in every field the listing sorts on ahead of the id, and returns the scenario's
// application.
func fillApplicationsBefore(t *testing.T, site *fakePortalSite, ctx context.Context, n int) string {
	t.Helper()
	id, err := requiredValue(ctx, keyConsumerApplicationID)
	require.NoError(t, err)
	target := site.consumer.apps[id]
	for i := range n {
		filler := "aaa-app-" + strconv.Itoa(1000+i)
		site.consumer.apps[filler] = map[string]any{"id": filler, "displayName": target["displayName"], "description": target["description"]}
	}
	return id
}

func TestConsumerListingReadsEveryPage(t *testing.T) {
	site, steps, ctx, _ := consumerSteps(t)
	require.NoError(t, steps.createConsumerApplication(ctx))
	id := fillApplicationsBefore(t, site, ctx, 150)
	all := make([]any, 0, len(site.consumer.apps))
	for _, app := range site.consumer.apps {
		all = append(all, app)
	}
	first := fakePage(httptest.NewRequest(http.MethodGet, "/applications?limit=100", nil), all)["list"].([]any)
	require.NotContains(t, first, site.consumer.apps[id], "the application is past the first page")
	require.NoError(t, steps.assertConsumerListing(ctx, "applications", "include", "synthetic application", ""),
		"the application is found on a later page")
	require.ErrorContains(t, steps.assertConsumerListing(ctx, "applications", "not include", "synthetic application", ""), "still include")
	require.NoError(t, steps.deleteConsumerApplication(ctx))
	require.NoError(t, steps.assertConsumerListing(ctx, "applications", "not include", "synthetic application", ""))
}

func TestSignInFailsWhenThePageItLandsOnFails(t *testing.T) {
	site := newFakePortalSite(t)
	steps, ctx := signInSteps(t, site)
	require.NoError(t, steps.signUpConsumer(ctx))
	site.landingStatus = http.StatusBadGateway
	require.ErrorContains(t, steps.signInConsumer(ctx), "lands on answered 502")
}

func TestTheRunnersSweepRefusesAConsumerItCannotSignInAs(t *testing.T) {
	_, _, ctx, registry := consumerSteps(t)
	require.NoError(t, cleanup.RegisterRunner(ctx, cleanup.Resource{Kind: kindConsumerLeftovers, ID: "syn-consumer-earlier", Actor: consumerActor}))
	err := registry.SweepRunner(ctx)
	require.ErrorContains(t, err, `consumer "syn-consumer-earlier" were not swept`)
}

func TestConsumerCleanupSignsInAgainOnAStaleCSRFToken(t *testing.T) {
	site, steps, ctx, registry := consumerSteps(t)
	require.NoError(t, steps.createConsumerApplication(ctx))
	browser, err := scenarioBrowser(ctx)
	require.NoError(t, err)
	browser.jar.SetCookies(browser.portal, []*http.Cookie{{Name: portalCSRFCookie, Value: "stale", Path: "/api-portal"}})
	require.NoError(t, registry.Sweep(ctx))
	require.Empty(t, site.consumer.apps)
}

func TestASubscriptionOfAnotherAPIIsNotTheScenarios(t *testing.T) {
	_, steps, ctx, _ := consumerSteps(t)
	require.NoError(t, steps.subscribeConsumer(ctx, "the"))
	require.NoError(t, steps.readConsumerSubscription(ctx, "the synthetic"))

	require.NoError(t, tcontext.Set(ctx, keyAPIID, "api-2"))
	require.ErrorContains(t, steps.readConsumerSubscription(ctx, "the synthetic"), "no subscription to the synthetic REST API api-2")
	require.NoError(t, steps.subscribeConsumer(ctx, "the"), "a refusal is left to the status assertion")
	_, err := requiredValue(ctx, keyConsumerSubscriptionToken)
	require.Error(t, err, "a refused subscribe drops the token of another API's subscription")
}

func TestConsumerCleanupRemovesWhatItListedBeforeAPageFailed(t *testing.T) {
	site, steps, ctx, registry := consumerSteps(t)
	require.NoError(t, steps.createConsumerApplication(ctx))
	fillApplicationsBefore(t, site, ctx, 150)
	site.consumer.failPageFrom = listPageSize
	require.NoError(t, registry.Sweep(ctx), "the scenario's application is deleted by its handle")
	err := consumerSession{signIn: steps.signInConsumer}.removeApplications(ctx)
	require.ErrorContains(t, err, "-> 502")
	require.Len(t, site.consumer.apps, 50, "the first page is removed although the second failed")
}

func TestConsumerCleanupRepeatsARemovalThatGotNoAnswer(t *testing.T) {
	for name, status := range map[string]int{
		"a 502 answer":         http.StatusBadGateway,
		"a 429 answer":         http.StatusTooManyRequests,
		"a dropped connection": 0,
		"a connection dropped after the deletion took effect": commitThenDrop,
	} {
		t.Run(name, func(t *testing.T) {
			site, steps, ctx, registry := consumerSteps(t)
			require.NoError(t, steps.createConsumerApplication(ctx))
			require.Len(t, site.consumer.apps, 1)
			for id := range site.consumer.apps {
				site.consumer.failOnce = map[string]int{http.MethodDelete + " " + applicationPath(id): status}
			}
			site.consumer.calls = nil

			require.NoError(t, registry.Sweep(ctx))
			require.Empty(t, site.consumer.apps)
			require.Equal(t, []string{"DELETE applications", "DELETE applications"}, calledCollections(site.consumer.calls))
		})
	}
}

func TestConsumerCleanupReportsARefusedRemovalWithoutRepeatingIt(t *testing.T) {
	site, steps, ctx, registry := consumerSteps(t)
	require.NoError(t, steps.createConsumerApplication(ctx))
	require.Len(t, site.consumer.apps, 1)
	var id string
	for id = range site.consumer.apps {
		site.consumer.failOnce = map[string]int{http.MethodDelete + " " + applicationPath(id): http.StatusConflict}
	}
	site.consumer.calls = nil

	require.ErrorContains(t, registry.Sweep(ctx), "-> 409")
	require.Contains(t, site.consumer.apps, id)
	require.Equal(t, []string{"DELETE applications"}, calledCollections(site.consumer.calls))
}

func TestFailedInTransitTellsADroppedRequestFromOneThatCannotBeBuilt(t *testing.T) {
	_, parseErr := url.Parse("http://[::1")
	require.Error(t, parseErr)
	sent := &url.Error{Op: "Delete", URL: "https://portal.example/applications/a", Err: io.ErrUnexpectedEOF}

	require.True(t, failedInTransit(sent))
	require.True(t, failedInTransit(fmt.Errorf("httpx: DELETE https://portal.example/applications/a: %w", sent)))
	require.False(t, failedInTransit(parseErr))
	require.False(t, failedInTransit(errors.New("signed up no consumer")))
	require.False(t, failedInTransit(nil))
}

func TestOAuth2KeysAreDeletedByIDWhenTheirClientHasNoName(t *testing.T) {
	site, steps, ctx, registry := consumerSteps(t)
	require.NoError(t, steps.createConsumerOAuth2Keys(ctx))
	id, err := requiredValue(ctx, keyConsumerOAuth2KeyID)
	require.NoError(t, err)
	require.Contains(t, scenarioPending(registry), "portal-oauth2-key:"+id)
	site.consumer.oauth2[id]["name"] = ""
	require.NoError(t, registry.Sweep(ctx))
	require.Empty(t, site.consumer.oauth2)
}

func TestCreateConsumerOAuth2KeysReadsEveryPageOfKeyManagers(t *testing.T) {
	site, steps, ctx, _ := consumerSteps(t)
	for i := range listPageSize {
		site.consumer.keyManagers = append(site.consumer.keyManagers, map[string]any{"id": "aaa-" + strconv.Itoa(100+i), "keyCreation": "import"})
	}
	site.consumer.keyManagers = append(site.consumer.keyManagers, map[string]any{"id": "thunder", "keyCreation": "register"})
	require.NoError(t, steps.createConsumerOAuth2Keys(ctx), "the key manager that registers clients is past the first page")
}

func TestTheSubscriptionTokenAssertionReadsOnlyTheLastAnswer(t *testing.T) {
	_, steps, ctx, _ := consumerSteps(t)
	require.NoError(t, steps.subscribeConsumer(ctx, "the"))
	require.NoError(t, steps.readConsumerSubscription(ctx, "the synthetic"))
	require.NoError(t, steps.assertConsumerSubscriptionToken(ctx, "unchanged"))

	require.NoError(t, steps.publishPortalAnswer(ctx, &httpx.Response{StatusCode: http.StatusOK, Body: []byte(`{"status":"UP"}`)}))
	require.ErrorContains(t, steps.assertConsumerSubscriptionToken(ctx, "unchanged"), "not a subscription answer",
		"an answer published after the subscription read is not compared with its token")
	require.NoError(t, steps.createConsumerApplication(ctx))
	require.ErrorContains(t, steps.assertConsumerSubscriptionToken(ctx, "unchanged"), "not a subscription answer",
		"a consumer answer without a token does not carry the earlier one")
}

func TestControlPlaneHostIsTheConnectEndpointWithoutItsScheme(t *testing.T) {
	host, err := controlPlaneHost("https://cloud-console-development.gateway.dev.example.test/api-management/connect/")
	require.NoError(t, err)
	require.Equal(t, "cloud-console-development.gateway.dev.example.test/api-management/connect", host)
	for _, endpoint := range []string{
		"http://cloud-console.example.test/api-management/connect",
		"https://user:pass@cloud-console.example.test/api-management/connect",
		"https://cloud-console.example.test/api-management/connect?x=1",
		"/api-management/connect",
		"",
	} {
		_, err := controlPlaneHost(endpoint)
		require.Error(t, err, endpoint)
	}
}

func TestLocalGatewayEnvVerifiesTheControlPlaneCertificate(t *testing.T) {
	require.Equal(t, map[string]string{
		"APIP_GW_CONTROLLER_CONTROLPLANE_HOST":                 "console.example.test/api-management/connect",
		"APIP_GW_CONTROLLER_CONTROLPLANE_TOKEN":                "registration-token",
		"APIP_GW_CONTROLLER_CONTROLPLANE_INSECURE_SKIP_VERIFY": "false",
	}, localGatewayEnv("console.example.test/api-management/connect", "registration-token"))
}

func TestParseMintedTokenReturnsTheValueWithoutQuotingTheBody(t *testing.T) {
	id, token, err := parseMintedToken([]byte(`{"id":"tok-1","token":" secret-value "}`))
	require.NoError(t, err)
	require.Equal(t, "tok-1", id)
	require.Equal(t, "secret-value", token)
	_, _, err = parseMintedToken([]byte(`{"token":"secret-value"}`))
	require.ErrorContains(t, err, "no token id")
	require.NotContains(t, err.Error(), "secret-value")
}

// fakeStack is a local gateway stack whose stop fails with err.
type fakeStack struct {
	stops int
	err   error
}

func (f *fakeStack) Stop(context.Context) error {
	f.stops++
	return f.err
}

// runnerWithLocalGateway returns a runner context holding a running local gateway on origin.
func runnerWithLocalGateway(t *testing.T, runner, suffix, origin string, stack stopper) context.Context {
	t.Helper()
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal(runner))
	registry, err := localGatewaysOf(ctx, true)
	require.NoError(t, err)
	registry.add(suffix, stack)
	registry.approve(suffix, origin)
	return ctx
}

func TestOnlyTheOriginOfAStartedLocalGatewayIsAnApprovedDataPlaneTarget(t *testing.T) {
	stack := &fakeStack{}
	ctx := runnerWithLocalGateway(t, "runner-a", "-shgw-1", "http://localhost:49153", stack)

	target, err := resolveCloudDataPlaneURL(ctx, "http://localhost:49153/api-1/v1/posts/1")
	require.NoError(t, err)
	require.Equal(t, "http://localhost:49153/api-1/v1/posts/1", target)
	for _, refused := range []string{
		"http://localhost:49154/api-1/v1/posts/1",
		"https://localhost:49153/api-1/v1/posts/1",
		"http://user@localhost:49153/api-1/v1/posts/1",
		"http://127.0.0.1:49153/api-1/v1/posts/1",
	} {
		_, err := resolveCloudDataPlaneURL(ctx, refused)
		require.Error(t, err, refused)
	}

	other := tcontext.WithLocal(context.Background(), tcontext.NewLocal("runner-b"))
	_, err = resolveCloudDataPlaneURL(other, "http://localhost:49153/api-1/v1/posts/1")
	require.Error(t, err, "another runner's gateway is not approved")

	require.NoError(t, stopLocalGateway(ctx, "-shgw-1"))
	require.Equal(t, 1, stack.stops)
	_, err = resolveCloudDataPlaneURL(ctx, "http://localhost:49153/api-1/v1/posts/1")
	require.Error(t, err, "a stopped gateway's origin is no longer approved")
}

func TestALocalGatewayThatFailsToStopStaysApproved(t *testing.T) {
	stack := &fakeStack{err: errors.New("compose down failed")}
	ctx := runnerWithLocalGateway(t, "runner-a", "-shgw-1", "http://localhost:49153", stack)

	require.ErrorContains(t, stopLocalGateway(ctx, "-shgw-1"), "compose down failed")
	_, err := resolveCloudDataPlaneURL(ctx, "http://localhost:49153/api-1/v1/posts/1")
	require.NoError(t, err, "it may still be serving")

	stack.err = nil
	require.NoError(t, localGatewayDeleter(ctx, cleanup.Resource{Kind: kindLocalGateway, ID: "-shgw-1"}))
	require.Equal(t, 2, stack.stops, "cleanup stops it again")
}

func TestSelfHostedGatewayStepsUseTheLocalGatewayAsTheActiveGateway(t *testing.T) {
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	steps := &Steps{}
	require.ErrorContains(t, steps.selectActiveGatewayEnvironment(ctx), "find an active APIP gateway first")

	local, _ := tcontext.LocalOf(ctx)
	local.Set(keyGatewayID, "managed-gw")
	local.Set(keyGatewayEnv, "development")
	local.Set(keyGatewayEndpoint, "https://managed.example.test")
	require.NoError(t, steps.selectActiveGatewayEnvironment(ctx))
	environment, err := requiredValue(ctx, keyEnvironmentName)
	require.NoError(t, err)
	require.Equal(t, "development", environment)

	local.Set(keySelfHostedGatewayID, "development-syn-shgw-1")
	require.ErrorContains(t, steps.useLocalGatewayAsActive(ctx), "start a local APIP gateway first")
	local.Set(keyLocalGatewayEndpoint, "http://localhost:49153")
	require.NoError(t, steps.useLocalGatewayAsActive(ctx))
	for key, want := range map[string]string{
		keyGatewayID: "development-syn-shgw-1", keyGatewayEnv: "development", keyGatewayEndpoint: "http://localhost:49153",
	} {
		got, err := requiredValue(ctx, key)
		require.NoError(t, err, key)
		require.Equal(t, want, got, key)
	}
}

func TestAwaitSelfHostedGatewayStateWaitsForTheReportedState(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	reads := 0
	topo := cloudAPIStub(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/self-hosted-gateways/development-syn-shgw-1", r.URL.Path)
		reads++
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "development-syn-shgw-1", "isActive": reads > 1})
	})
	steps := &Steps{topo: topo, client: httpx.NewClient(httpx.Options{Timeout: 5 * time.Second})}
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	local, _ := tcontext.LocalOf(ctx)
	local.Set(keySelfHostedGatewayID, "development-syn-shgw-1")

	require.NoError(t, steps.awaitSelfHostedGatewayState(ctx, "active"))
	require.Equal(t, 2, reads, "the first, inactive answer is not accepted")

	_, err := selfHostedGatewayActive([]byte(`{"id":"development-syn-shgw-1"}`))
	require.ErrorContains(t, err, "no boolean isActive")
}

func TestStoppingALocalGatewayThatIsNotRunningSucceeds(t *testing.T) {
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	require.NoError(t, stopLocalGateway(ctx, "-shgw-unknown"))
	require.NoError(t, localGatewayDeleter(ctx, cleanup.Resource{Kind: kindLocalGateway, ID: "-shgw-unknown"}))
	require.Less(t, kindLocalGateway.Order, kindSelfHostedGateway.Order, "the local gateway stops before its registration is deleted")
	require.Greater(t, kindLocalGateway.Order, cleanup.KindAPI.Order, "the APIs deployed to it are deleted while it still runs")
}

// pendingOf lists the ids of the resources of a kind that cleanup still holds.
func pendingOf(registry *cleanup.Registry, kind cleanup.Kind) []string {
	var ids []string
	for _, resource := range registry.Pending() {
		if resource.Kind == kind {
			ids = append(ids, resource.ID)
		}
	}
	return ids
}

// formOf reads a multipart request into its text fields and its uploaded files.
func formOf(r *http.Request) (map[string]string, map[string][]byte, error) {
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return nil, nil, err
	}
	reader := multipart.NewReader(r.Body, params["boundary"])
	fields, files := map[string]string{}, map[string][]byte{}
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			return fields, files, nil
		}
		if err != nil {
			return nil, nil, err
		}
		content, err := io.ReadAll(part)
		if err != nil {
			return nil, nil, err
		}
		if part.FileName() != "" {
			files[part.FormName()] = content
			continue
		}
		fields[part.FormName()] = string(content)
	}
}

// handlerForm reads a stub handler's multipart request. A request it cannot read is reported
// without stopping the test from the handler's goroutine, and answered with 400; ok is false then.
func handlerForm(t *testing.T, w http.ResponseWriter, r *http.Request) (map[string]string, map[string][]byte, bool) {
	fields, files, err := formOf(r)
	if err != nil {
		t.Errorf("reading the multipart request: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		return nil, nil, false
	}
	return fields, files, true
}

func TestWithKindAddsTheKindOnlyForAnotherKind(t *testing.T) {
	require.Equal(t, "/p", withKind("/p", ""))
	require.Equal(t, "/p?kind=GraphQLApi", withKind("/p", kindGraphQLAPI))
	require.Equal(t, "/p?a=1&kind=GraphQLApi", withKind("/p?a=1", kindGraphQLAPI))
}

func TestAPIRefForSelectsTheGraphQLAPI(t *testing.T) {
	require.Equal(t, graphQLAPI, apiRefFor(graphQLAPILabel))
	require.Equal(t, kindGraphQLAPI, graphQLAPI.kind)
	require.Equal(t, graphQLAPIsCollection, graphQLAPI.collection)
	require.Empty(t, primaryAPI.kind, "a REST API names no kind")
	require.Empty(t, versionAPI.builds, "the builds of a new version are not followed")
	require.NotEqual(t, primaryAPI.builds, graphQLAPI.builds)
}

func TestSeenBuildsBelongToOneAPIAndAreCountedFromOne(t *testing.T) {
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	local, _ := tcontext.LocalOf(ctx)
	local.Set(keyAPIID, "api-1")
	require.NoError(t, appendBuild(ctx, primaryAPI, "2026-11-18-1"))
	require.NoError(t, appendBuild(ctx, primaryAPI, "2026-11-18-2"))

	first, err := seenBuild(ctx, primaryAPI, 1)
	require.NoError(t, err)
	require.Equal(t, "2026-11-18-1", first)
	second, err := seenBuild(ctx, primaryAPI, 2)
	require.NoError(t, err)
	require.Equal(t, "2026-11-18-2", second)
	for _, n := range []int{0, 3} {
		_, err := seenBuild(ctx, primaryAPI, n)
		require.ErrorContains(t, err, "was not seen")
	}

	local.Set(keyBuildID, "2026-11-18-2")
	local.Set(keyAPIID, "api-2")
	builds, err := seenBuilds(ctx, primaryAPI)
	require.NoError(t, err)
	require.Empty(t, builds, "another API's builds are not this API's")
	require.Empty(t, optionalValue(ctx, keyBuildID), "the related build keys are dropped with them")

	local.Set(keyGraphQLAPIID, "gql-1")
	require.NoError(t, appendBuild(ctx, graphQLAPI, "2026-11-18-1"))
	builds, err = seenBuilds(ctx, primaryAPI)
	require.NoError(t, err)
	require.Empty(t, builds, "a GraphQL API's builds are kept apart")
	builds, err = seenBuilds(ctx, graphQLAPI)
	require.NoError(t, err)
	require.Equal(t, []string{"2026-11-18-1"}, builds)
}

func TestPrepareBuildsPreparesTheNumberAsked(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	prepared := 0
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/projects/default/apis/api-1/builds", r.URL.Path)
		prepared++
		writeJSON(w, http.StatusCreated, map[string]string{"buildId": "2026-11-18-" + strconv.Itoa(prepared)})
	})
	local.Set(keyProjectID, "default")
	local.Set(keyAPIID, "api-1")

	require.NoError(t, steps.prepareBuilds(ctx, "a"))
	require.Equal(t, 1, prepared)
	require.NoError(t, steps.prepareBuilds(ctx, "3"))
	require.Equal(t, 4, prepared)
	builds, err := seenBuilds(ctx, primaryAPI)
	require.NoError(t, err)
	require.Equal(t, []string{"2026-11-18-1", "2026-11-18-2", "2026-11-18-3", "2026-11-18-4"}, builds)

	for _, count := range []string{"0", "-1", "x"} {
		require.Error(t, steps.prepareBuilds(ctx, count), count)
	}
	require.Equal(t, 4, prepared, "a bad count prepares nothing")
}

// deploymentAnswerStub answers every deployment request with one deployment on gateway gw that
// runs the build *answered names, and records each request's path, query and body.
func deploymentAnswerStub(t *testing.T, answered *string, paths, queries *[]string, bodies *[]map[string]any) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		*paths = append(*paths, r.URL.Path)
		*queries = append(*queries, r.URL.RawQuery)
		var body map[string]any
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&body)) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		*bodies = append(*bodies, body)
		writeJSON(w, http.StatusCreated, map[string]any{"list": []map[string]string{
			{"gatewayId": "gw", "deploymentId": "dep-" + strconv.Itoa(len(*paths)), "buildId": *answered},
		}})
	}
}

func TestDeployAPIFollowsTheBuildItRendered(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var paths, queries []string
	var bodies []map[string]any
	answered := "2026-11-18-1"
	steps, ctx, local, _ := cloudSteps(t, deploymentAnswerStub(t, &answered, &paths, &queries, &bodies))
	local.Set(keyProjectID, "default")
	local.Set(keyGatewayID, "gw")
	local.Set(keyGatewayEnv, "development")
	local.Set(keyAPIID, "api-1")
	local.Set(keyVersionAPIID, "api-2")

	require.NoError(t, steps.deployAPI(ctx, "synthetic REST API"))
	answered = "2026-11-18-2"
	require.NoError(t, steps.redeployAPI(ctx))
	builds, err := seenBuilds(ctx, primaryAPI)
	require.NoError(t, err)
	require.Equal(t, []string{"2026-11-18-1", "2026-11-18-2"}, builds)
	require.Equal(t, "dep-2", optionalValue(ctx, keyDeploymentID))
	require.NotContains(t, bodies[0], "buildId", "a deployment of the current definition names no build")
	require.Equal(t, []string{"", ""}, queries, "a REST API is deployed without a kind")

	require.NoError(t, steps.deployAPI(ctx, newVersionAPILabel))
	require.Equal(t, "/projects/default/apis/api-2/deployments", paths[2])
	builds, err = seenBuilds(ctx, primaryAPI)
	require.NoError(t, err)
	require.Len(t, builds, 2, "the new version's build is not taken for the first API's")
}

func TestDeployBuildNamesTheBuildAndTheKind(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var paths, queries []string
	var bodies []map[string]any
	answered := "2026-11-18-1"
	steps, ctx, local, _ := cloudSteps(t, deploymentAnswerStub(t, &answered, &paths, &queries, &bodies))
	local.Set(keyProjectID, "default")
	local.Set(keyGatewayID, "gw")
	local.Set(keyGatewayEnv, "development")
	local.Set(keyGraphQLAPIID, "gql-1")
	require.NoError(t, appendBuild(ctx, graphQLAPI, "2026-11-18-1"))

	require.NoError(t, steps.deployBuild(ctx, 1, graphQLAPILabel))
	require.Equal(t, "/projects/default/apis/gql-1/deployments", paths[0])
	require.Equal(t, "kind=GraphQLApi", queries[0])
	require.Equal(t, "2026-11-18-1", bodies[0]["buildId"])
	require.Equal(t, "dep-1", optionalValue(ctx, keyGraphQLDeploymentID))
	builds, err := seenBuilds(ctx, graphQLAPI)
	require.NoError(t, err)
	require.Len(t, builds, 1, "deploying a build the scenario saw adds no build")

	answered = "2026-11-18-9"
	require.ErrorContains(t, steps.deployBuild(ctx, 1, graphQLAPILabel), "runs build")
	require.ErrorContains(t, steps.deployBuild(ctx, 2, graphQLAPILabel), "was not seen")
}

func TestUndeployAndTryUndeployAddressTheDeploymentOfTheAPI(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var path string
	var query url.Values
	status := http.StatusNoContent
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		path, query = r.URL.Path, r.URL.Query()
		w.WriteHeader(status)
	})
	local.Set(keyProjectID, "default")
	local.Set(keyGatewayID, "gw")
	local.Set(keyGatewayEnv, "development")
	local.Set(keyAPIID, "api-1")
	local.Set(keyDeploymentID, "dep-a")
	local.Set(keyGraphQLAPIID, "gql-1")
	local.Set(keyGraphQLDeploymentID, "dep-g")
	local.Set("otherEnvironment", "missing")

	require.NoError(t, steps.undeployAPI(ctx, graphQLAPILabel))
	require.Equal(t, "/projects/default/apis/gql-1/deployments/dep-g/undeploy", path)
	require.Equal(t, url.Values{"environment": {"development"}, "gatewayId": {"gw"}, "kind": {kindGraphQLAPI}}, query)

	status = http.StatusBadRequest
	require.NoError(t, steps.tryUndeployAPI(ctx, "${CTX:otherEnvironment}"), "a refusal is left for the scenario")
	require.Equal(t, "/projects/default/apis/api-1/deployments/dep-a/undeploy", path)
	require.Equal(t, url.Values{"environment": {"missing"}, "gatewayId": {"gw"}}, query)
	published, err := httpx.Published(ctx)
	require.NoError(t, err)
	require.Equal(t, http.StatusBadRequest, published.StatusCode)

	status = http.StatusConflict
	require.NoError(t, steps.tryUndeployAPI(ctx, ""))
	require.Equal(t, "development", query.Get("environment"), "the active gateway's environment by default")
	require.Error(t, steps.undeployAPI(ctx, "synthetic REST API"), "only 204 is a completed undeploy")
}

func TestDeleteBuildAddressesTheBuildThroughTheWayNamed(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var requests []string
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		writeJSON(w, http.StatusNotFound, map[string]string{"code": "BUILD_NOT_FOUND"})
	})
	local.Set(keyProjectID, "default")
	local.Set(keyAPIID, "api-1")
	local.Set(keyVersionAPIID, "api-2")
	require.NoError(t, appendBuild(ctx, primaryAPI, "2026-11-18-1"))

	require.NoError(t, steps.deleteBuild(ctx, 1, ""))
	require.NoError(t, steps.deleteBuild(ctx, 1, throughNewVersion))
	require.NoError(t, steps.deleteBuild(ctx, 1, asGraphQLAPI))
	require.Equal(t, []string{
		"DELETE /projects/default/apis/api-1/builds/2026-11-18-1?",
		"DELETE /projects/default/apis/api-2/builds/2026-11-18-1?",
		"DELETE /projects/default/apis/api-1/builds/2026-11-18-1?kind=GraphQLApi",
	}, requests)
	published, err := httpx.Published(ctx)
	require.NoError(t, err)
	require.Equal(t, http.StatusNotFound, published.StatusCode, "the answer is left for the scenario")

	require.ErrorContains(t, steps.deleteBuild(ctx, 1, "sideways"), "unsupported way")
	require.ErrorContains(t, steps.deleteBuild(ctx, 2, ""), "was not seen")
	require.Len(t, requests, 3)
}

func TestBuildPresenceOrderAndIdentifierAssertions(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	listed := []string{"2026-11-18-6", "2026-11-18-5", "2026-11-18-4", "2026-11-18-3", "2026-11-18-1"}
	var served atomic.Int32
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/projects/default/apis/api-1/builds", r.URL.Path)
		served.Add(1)
		items := make([]map[string]string, 0, len(listed))
		for _, id := range listed {
			items = append(items, map[string]string{"buildId": id})
		}
		writeJSON(w, http.StatusOK, map[string]any{"list": items})
	})
	local.Set(keyProjectID, "default")
	local.Set(keyAPIID, "api-1")
	for i := 1; i <= 6; i++ {
		require.NoError(t, appendBuild(ctx, primaryAPI, "2026-11-18-"+strconv.Itoa(i)))
	}

	require.NoError(t, steps.assertBuildPresence(ctx, "include", 1))
	require.NoError(t, steps.assertBuildPresence(ctx, "not include", 2))
	require.NoError(t, steps.assertBuildsExactly(ctx, "6, 5, 4, 3 and 1"))
	// Each negative check gets a context of its own and must have read a listing to fail.
	for name, check := range map[string]func(context.Context) error{
		"a build that was pruned":      func(ctx context.Context) error { return steps.assertBuildPresence(ctx, "include", 2) },
		"a build that is still listed": func(ctx context.Context) error { return steps.assertBuildPresence(ctx, "not include", 1) },
		"another order":                func(ctx context.Context) error { return steps.assertBuildsExactly(ctx, "5, 6, 4, 3 and 1") },
		"a missing build":              func(ctx context.Context) error { return steps.assertBuildsExactly(ctx, "6, 5, 3 and 1") },
		"a build too many":             func(ctx context.Context) error { return steps.assertBuildsExactly(ctx, "6, 5, 4, 3, 2 and 1") },
	} {
		before := served.Load()
		short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		require.Error(t, check(short), name)
		cancel()
		require.Greater(t, served.Load(), before, "%s: the check read a listing", name)
	}
	require.ErrorContains(t, steps.assertBuildsExactly(ctx, "6, five and 1"), "not a list of build numbers")
	require.ErrorContains(t, steps.assertBuildsExactly(ctx, "6, 5 and 9"), "was not seen")
	require.NoError(t, steps.assertBuildsDistinct(ctx))

	require.NoError(t, appendBuild(ctx, primaryAPI, "2026-11-18-1"))
	require.ErrorContains(t, steps.assertBuildsDistinct(ctx), "builds 1 and 7 share the identifier")

	local.Set(keyAPIID, "api-2")
	require.NoError(t, appendBuild(ctx, primaryAPI, "2026-11-18-1"))
	require.ErrorContains(t, steps.assertBuildsDistinct(ctx), "at least two builds")
}

func TestSendMalformedRequestSendsABodyThatIsNotJSON(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var path, contentType string
	var body []byte
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		path, contentType = r.URL.Path, r.Header.Get("Content-Type")
		body, _ = io.ReadAll(r.Body)
		writeJSON(w, http.StatusBadRequest, map[string]string{"code": "invalid_request"})
	})
	local.Set(keyProjectID, "default")
	local.Set(keyAPIID, "api-1")

	require.NoError(t, steps.sendMalformedRequest(ctx, "build"))
	require.Equal(t, "/projects/default/apis/api-1/builds", path)
	require.Equal(t, "application/json", contentType)
	require.False(t, json.Valid(body), "the body must not be JSON")
	require.NoError(t, steps.sendMalformedRequest(ctx, "deployment"))
	require.Equal(t, "/projects/default/apis/api-1/deployments", path)
	published, err := httpx.Published(ctx)
	require.NoError(t, err)
	require.Equal(t, http.StatusBadRequest, published.StatusCode)
}

func TestDocumentFormUploadsFixturesAndGeneratedDocuments(t *testing.T) {
	body, contentType, err := documentForm([][2]string{
		{"id", "api-1"}, {"file", specFieldPrefix + "petstore-v1.yaml"}, {"large", generatedSpecFieldPrefix + "2048"},
	})
	require.NoError(t, err)
	request := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	request.Header.Set("Content-Type", contentType)
	fields, files, err := formOf(request)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"id": "api-1"}, fields)
	fixture, err := specs.Fixture("petstore-v1.yaml")
	require.NoError(t, err)
	require.Equal(t, fixture, files["file"])
	require.Len(t, files["large"], 2048)

	for _, value := range []string{generatedSpecFieldPrefix + "0", generatedSpecFieldPrefix + "x", specFieldPrefix + "missing.yaml"} {
		_, _, err := documentForm([][2]string{{"file", value}})
		require.Error(t, err, value)
	}
}

// importAnswerStub answers an import with the API the form describes, with server fields added,
// under answeredID when it is set. It records the form and what cleanup held when it was asked.
type importAnswerStub struct {
	t          *testing.T
	registry   *cleanup.Registry
	status     int
	answeredID string
	fields     map[string]string
	files      map[string][]byte
	registered []string
}

func (s *importAnswerStub) handler(w http.ResponseWriter, r *http.Request) {
	assert.Equal(s.t, http.MethodPost, r.Method)
	assert.Equal(s.t, importOpenAPIPath, r.URL.Path)
	s.registered = pendingOf(s.registry, cleanup.KindAPI)
	fields, files, ok := handlerForm(s.t, w, r)
	if !ok {
		return
	}
	s.fields, s.files = fields, files
	id := s.fields["id"]
	if s.answeredID != "" {
		id = s.answeredID
	}
	var upstream any
	_ = json.Unmarshal([]byte(s.fields["upstream"]), &upstream)
	writeJSON(w, s.status, map[string]any{
		"id": id, "displayName": s.fields["displayName"], "context": s.fields["context"],
		"version": s.fields["version"], "projectId": s.fields["projectId"], "upstream": upstream,
		"operations":      []map[string]any{{"name": "listPets", "request": map[string]string{"method": "GET", "path": "/pets"}}},
		"lifeCycleStatus": "CREATED", "createdAt": "2026-11-18T00:00:00Z",
	})
}

func importSteps(t *testing.T) (*Steps, context.Context, *tcontext.Local, *importAnswerStub) {
	t.Helper()
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	t.Setenv(backendEnv, "")
	stub := &importAnswerStub{t: t, status: http.StatusCreated}
	steps, ctx, local, registry := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) { stub.handler(w, r) })
	stub.registry = registry
	local.Set(keyProjectID, "default")
	return steps, ctx, local, stub
}

func TestImportAPIRegistersBeforeTheRequestAndKeepsTheDefinition(t *testing.T) {
	steps, ctx, _, stub := importSteps(t)

	require.NoError(t, steps.importAPI(ctx, "petstore-v1.yaml"))
	id := optionalValue(ctx, keyAPIID)
	require.Equal(t, []string{id}, stub.registered, "the API is registered before the import is sent")
	require.Equal(t, []string{id}, pendingOf(stub.registry, cleanup.KindAPI))
	fixture, err := specs.Fixture("petstore-v1.yaml")
	require.NoError(t, err)
	require.Equal(t, fixture, stub.files["file"])
	require.Equal(t, "/"+id+"/v1", stub.fields["context"])
	require.Equal(t, "default", stub.fields["projectId"])
	require.JSONEq(t, `{"main":{"url":"`+defaultBackend+`"}}`, stub.fields["upstream"])

	definition, err := steps.storedDefinition(ctx, primaryAPI)
	require.NoError(t, err)
	require.Equal(t, id, definition["id"])
	require.Contains(t, definition, "operations")
	require.NotContains(t, definition, "lifeCycleStatus", "server fields are not part of the definition")
	require.NotContains(t, definition, "createdAt")
}

func TestImportAPIKeepsOnlyWhatThePlatformCreated(t *testing.T) {
	steps, ctx, _, stub := importSteps(t)

	stub.status = http.StatusBadRequest
	require.Error(t, steps.importAPI(ctx, "petstore-v1.yaml"))
	refused := optionalValue(ctx, keyAPIID)
	require.Equal(t, []string{refused}, pendingOf(stub.registry, cleanup.KindAPI),
		"a refused import stays registered, since a refusal can follow a stored API")

	stub.status = http.StatusInternalServerError
	require.Error(t, steps.importAPI(ctx, "petstore-v1.yaml"))
	require.Len(t, pendingOf(stub.registry, cleanup.KindAPI), 2)

	stub.status, stub.answeredID = http.StatusCreated, "api-renamed"
	require.NoError(t, steps.importAPI(ctx, "petstore-v1.yaml"))
	require.Equal(t, "api-renamed", optionalValue(ctx, keyAPIID))
	require.Contains(t, pendingOf(stub.registry, cleanup.KindAPI), "api-renamed")
	require.Len(t, pendingOf(stub.registry, cleanup.KindAPI), 3, "the id the request named is dropped")

	require.Error(t, steps.importAPI(ctx, "missing.yaml"))
}

func TestImportNewVersionAndReimportReuseTheFirstAPI(t *testing.T) {
	steps, ctx, local, stub := importSteps(t)
	require.NoError(t, steps.importAPI(ctx, "petstore-v1.yaml"))
	first := optionalValue(ctx, keyAPIID)
	name := stub.fields["displayName"]

	require.NoError(t, steps.importNewAPIVersion(ctx, "2.0.0", "inventory.yaml"))
	version := optionalValue(ctx, keyVersionAPIID)
	require.NotEqual(t, first, version)
	require.Equal(t, name, stub.fields["displayName"], "a new version keeps the display name")
	require.Equal(t, "2.0.0", stub.fields["version"])
	require.Equal(t, "/"+version+"/2.0.0", stub.fields["context"])

	require.NoError(t, steps.reimportAPI(ctx, "inventory.yaml"))
	require.Equal(t, first, stub.fields["id"])
	require.Equal(t, "/"+first+"/v1", stub.fields["context"])
	inventory, err := specs.Fixture("inventory.yaml")
	require.NoError(t, err)
	require.Equal(t, inventory, stub.files["file"])

	local.Set(keyAPIDefinition, `{"id":"api-1"}`)
	require.ErrorContains(t, steps.reimportAPI(ctx, "inventory.yaml"), "to import again")
}

func TestSubmitAPIImportLeavesTheAnswerAndKeepsOnlyWhatWasCreated(t *testing.T) {
	steps, ctx, local, stub := importSteps(t)
	local.Set("specURL", "https://specs.example.test/petstore.yaml")

	require.ErrorContains(t, steps.submitAPIImport(ctx, valuesTable(t, []string{"operations", "[]"})), "unsupported import value")
	require.Nil(t, stub.fields, "an unsupported value sends nothing")

	stub.status = http.StatusBadRequest
	require.NoError(t, steps.submitAPIImport(ctx, valuesTable(t,
		[]string{"file", specFieldPrefix + "petstore-v1.yaml"}, []string{"url", "${CTX:specURL}"})))
	require.Equal(t, "https://specs.example.test/petstore.yaml", stub.fields["url"])
	require.Contains(t, stub.files, "file")
	refused := optionalValue(ctx, keyRejectedAPIID)
	require.Equal(t, []string{refused}, stub.registered, "registered before the request")
	require.Equal(t, []string{refused}, pendingOf(stub.registry, cleanup.KindAPI), "a refusal can follow a stored API")
	published, err := httpx.Published(ctx)
	require.NoError(t, err)
	require.Equal(t, http.StatusBadRequest, published.StatusCode)

	stub.status = http.StatusCreated
	require.NoError(t, steps.submitAPIImport(ctx, valuesTable(t, []string{"description", "Neither a file nor a URL"})))
	require.NotContains(t, stub.fields, "url")
	require.Empty(t, stub.files)
	require.ElementsMatch(t, []string{refused, optionalValue(ctx, keyRejectedAPIID)}, pendingOf(stub.registry, cleanup.KindAPI))

	stub.answeredID = "api-renamed"
	require.NoError(t, steps.submitAPIImport(ctx, valuesTable(t, []string{"file", specFieldPrefix + "petstore-v1.yaml"})))
	require.Equal(t, "api-renamed", optionalValue(ctx, keyRejectedAPIID), "the API is followed under the id it was created with")
	require.Contains(t, pendingOf(stub.registry, cleanup.KindAPI), "api-renamed")
	require.NotContains(t, pendingOf(stub.registry, cleanup.KindAPI), stub.fields["id"])
	published, err = httpx.Published(ctx)
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, published.StatusCode, "the import's answer stays published")
}

func TestValidateSpecFixtureAndItsAssertions(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	invalid, err := specs.Fixture("invalid.yaml")
	require.NoError(t, err)
	var uploaded []byte
	steps, ctx, _, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, validateOpenAPIPath, r.URL.Path)
		_, files, ok := handlerForm(t, w, r)
		if !ok {
			return
		}
		uploaded = files["file"]
		writeJSON(w, http.StatusOK, map[string]any{"isValid": false, "errors": []map[string]string{{"message": "m"}}, "content": string(invalid)})
	})

	require.NoError(t, steps.validateSpecFixture(ctx, "invalid.yaml"))
	require.Equal(t, invalid, uploaded)
	require.NoError(t, steps.assertValidation(ctx, "list the errors and return the definition"))
	require.Error(t, steps.assertValidation(ctx, "find no errors"))

	for name, body := range map[string]string{
		"other content": `{"isValid":false,"errors":[{"message":"m"}],"content":"other"}`,
		"no content":    `{"isValid":false,"errors":[{"message":"m"}]}`,
		"no errors":     `{"isValid":false,"errors":[],"content":` + strconv.Quote(string(invalid)) + `}`,
		"empty message": `{"isValid":false,"errors":[{"message":" "}],"content":` + strconv.Quote(string(invalid)) + `}`,
		"valid":         `{"isValid":true,"errors":[]}`,
		"not a result":  `{"errors":[]}`,
		"not JSON":      `nope`,
	} {
		publishedResponse(t, steps, ctx, http.StatusOK, body)
		require.Error(t, steps.assertValidation(ctx, "list the errors and return the definition"), name)
	}
	publishedResponse(t, steps, ctx, http.StatusOK, `{"isValid":true,"errors":[]}`)
	require.NoError(t, steps.assertValidation(ctx, "find no errors"))
	publishedResponse(t, steps, ctx, http.StatusOK, `{"isValid":true,"errors":[{"message":"m"}]}`)
	require.Error(t, steps.assertValidation(ctx, "find no errors"))
	publishedResponse(t, steps, ctx, http.StatusBadRequest, `{"isValid":true,"errors":[]}`)
	require.Error(t, steps.assertValidation(ctx, "find no errors"), "only a 200 is a validation result")
}

func TestValidateBackendURLSendsTheURLAndExpectsNoContent(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	t.Setenv(backendEnv, "https://testbench.example.com/mocks/backend/")
	var sentURL string
	steps, ctx, _, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, validateOpenAPIPath, r.URL.Path)
		fields, files, ok := handlerForm(t, w, r)
		if !ok {
			return
		}
		assert.Empty(t, files, "a URL is sent, not a file")
		sentURL = fields["url"]
		writeJSON(w, http.StatusOK, map[string]any{"isValid": false, "errors": []map[string]string{{"message": "not an OpenAPI definition"}}})
	})

	require.NoError(t, steps.validateBackendURL(ctx))
	require.Equal(t, "https://testbench.example.com/mocks/backend/", sentURL)
	require.NoError(t, steps.assertValidation(ctx, "list the errors and return no content"))
	require.Error(t, steps.assertValidation(ctx, "list the errors and return the definition"), "a URL has no fixture to compare")

	for name, body := range map[string]string{
		"content":       `{"isValid":false,"errors":[{"message":"m"}],"content":"{}"}`,
		"no errors":     `{"isValid":false,"errors":[]}`,
		"valid":         `{"isValid":true,"errors":[]}`,
		"empty message": `{"isValid":false,"errors":[{"message":""}]}`,
	} {
		publishedResponse(t, steps, ctx, http.StatusOK, body)
		require.Error(t, steps.assertValidation(ctx, "list the errors and return no content"), name)
	}
	publishedResponse(t, steps, ctx, http.StatusBadRequest, `{"code":"DESTINATION_NOT_ALLOWED"}`)
	require.Error(t, steps.assertValidation(ctx, "list the errors and return no content"), "a refused fetch is not a result")

	t.Setenv(backendEnv, "http://testbench.example.com/backend")
	require.Error(t, steps.validateBackendURL(ctx), "the backend URL is checked before anything is sent")
	_, err := httpx.Published(ctx)
	require.Error(t, err, "nothing stale is left published")
}

// restAPIStub serves one REST API's definition routes from a definition it keeps.
type restAPIStub struct {
	t          *testing.T
	api        map[string]any
	stored     []byte
	putStatus  int
	putBody    map[string]any
	uploaded   []byte
	operations []any
}

func (s *restAPIStub) handler(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/rest-apis/api-1":
		writeJSON(w, http.StatusOK, s.api)
	case r.Method == http.MethodPut && r.URL.Path == "/rest-apis/api-1":
		s.putBody = map[string]any{}
		if !assert.NoError(s.t, json.NewDecoder(r.Body).Decode(&s.putBody)) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		writeJSON(w, s.putStatus, s.putBody)
	case r.Method == http.MethodPut && r.URL.Path == "/rest-apis/api-1/openapi":
		_, files, ok := handlerForm(s.t, w, r)
		if !ok {
			return
		}
		s.uploaded = files["file"]
		s.api["operations"] = s.operations
		writeJSON(w, s.putStatus, map[string]string{"content": string(s.uploaded)})
	case r.Method == http.MethodGet && r.URL.Path == "/rest-apis/api-1/openapi":
		if s.stored == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"code": "NOT_FOUND"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"content": string(s.stored)})
	case r.Method == http.MethodGet && r.URL.Path == "/rest-apis/rejected":
		writeJSON(w, http.StatusNotFound, map[string]string{"code": "NOT_FOUND"})
	default:
		w.WriteHeader(http.StatusTeapot)
	}
}

func operationsOf(entries ...[3]any) []any {
	operations := make([]any, 0, len(entries))
	for _, entry := range entries {
		request := map[string]any{"method": entry[1], "path": entry[2]}
		operations = append(operations, map[string]any{"name": entry[0], "request": request})
	}
	return operations
}

func restAPISteps(t *testing.T) (*Steps, context.Context, *tcontext.Local, *restAPIStub) {
	t.Helper()
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	stub := &restAPIStub{t: t, putStatus: http.StatusOK, api: map[string]any{
		"id": "api-1", "context": "/api-1/v1", "version": "1.0.0", "createdAt": "x",
		"operations": operationsOf([3]any{"listPets", "GET", "/pets"}, [3]any{"createPet", "POST", "/pets"}),
	}}
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) { stub.handler(w, r) })
	local.Set(keyAPIID, "api-1")
	return steps, ctx, local, stub
}

func TestReplaceDefinitionUploadsTheFixtureAndKeepsTheNewDefinition(t *testing.T) {
	steps, ctx, _, stub := restAPISteps(t)
	stub.operations = operationsOf([3]any{"listAnimals", "GET", "/animals"})

	require.NoError(t, steps.replaceDefinition(ctx, "petstore-renamed.yaml"))
	renamed, err := specs.Fixture("petstore-renamed.yaml")
	require.NoError(t, err)
	require.Equal(t, renamed, stub.uploaded)
	definition, err := steps.storedDefinition(ctx, primaryAPI)
	require.NoError(t, err)
	require.Equal(t, stub.operations, definition["operations"], "the definition is read back after the upload")
	require.NotContains(t, definition, "createdAt")

	stub.putStatus = http.StatusBadRequest
	require.Error(t, steps.replaceDefinition(ctx, "petstore-v2.yaml"))
}

func TestAddOperationPolicyGivesOnlyTheNamedOperationTheHeaderPolicy(t *testing.T) {
	steps, ctx, _, stub := restAPISteps(t)
	require.NoError(t, steps.refreshDefinition(ctx, primaryAPI))

	require.NoError(t, steps.addOperationPolicy(ctx, "listPets"))
	operations := stub.putBody["operations"].([]any)
	listPets := operations[0].(map[string]any)["request"].(map[string]any)
	require.Len(t, listPets["policies"], 1)
	policy := listPets["policies"].([]any)[0].(map[string]any)
	require.Equal(t, headerPolicyName, policy["name"])
	require.Contains(t, mustJSON(t, policy), operationProbeHeader)
	require.NotContains(t, operations[1].(map[string]any)["request"], "policies")
	definition, err := steps.storedDefinition(ctx, primaryAPI)
	require.NoError(t, err)
	require.Contains(t, mustJSON(t, definition), operationProbeHeader, "the stored definition carries the policy")

	require.ErrorContains(t, steps.addOperationPolicy(ctx, "deletePet"), "no operation named")
	stub.putStatus = http.StatusBadRequest
	require.Error(t, steps.addOperationPolicy(ctx, "createPet"))
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	require.NoError(t, err)
	return string(encoded)
}

func TestFixtureOperationsListEveryOperationByNameMethodAndPath(t *testing.T) {
	operations, err := fixtureOperations("petstore-v1.yaml")
	require.NoError(t, err)
	require.Equal(t, []string{
		"createPet POST /pets", "getInventory GET /store/inventory", "getPet GET /pets/{petId}", "listPets GET /pets",
	}, operations)
	_, err = fixtureOperations("missing.yaml")
	require.Error(t, err)
	operations, err = fixtureOperations("empty-paths.yaml")
	require.NoError(t, err)
	require.Empty(t, operations, "a document with no paths defines no operations")
	_, err = fixtureOperations("not-a-spec.txt")
	require.Error(t, err, "a document that is not YAML defines nothing")
}

func TestAssertOperationsOfFixtureNeedsExactlyTheFixturesOperations(t *testing.T) {
	steps, ctx, _, stub := restAPISteps(t)
	stub.api["operations"] = operationsOf(
		[3]any{"listPets", "get", "/pets"}, [3]any{"createPet", "POST", "/pets"},
		[3]any{"getPet", "GET", "/pets/{petId}"}, [3]any{"getInventory", "GET", "/store/inventory"},
	)
	require.NoError(t, steps.assertOperationsOfFixture(ctx, "synthetic REST API", "petstore-v1.yaml"))
	require.Error(t, steps.assertOperationsOfFixture(ctx, "synthetic REST API", "petstore-v2.yaml"))

	stub.api["operations"] = operationsOf([3]any{"listPets", "GET", "/pets"})
	require.ErrorContains(t, steps.assertOperationsOfFixture(ctx, "synthetic REST API", "petstore-v1.yaml"), "defines")
}

func TestAssertOperationPolicyReadsTheNamedOperation(t *testing.T) {
	steps, ctx, _, stub := restAPISteps(t)
	stub.api["operations"] = []any{
		map[string]any{"name": "listPets", "request": map[string]any{"method": "GET", "path": "/pets", "policies": []any{headerPolicy()}}},
		map[string]any{"name": "listAnimals", "request": map[string]any{"method": "GET", "path": "/animals"}},
	}
	require.NoError(t, steps.assertOperationPolicy(ctx, "listPets", "keep"))
	require.Error(t, steps.assertOperationPolicy(ctx, "listPets", "not have"))
	require.NoError(t, steps.assertOperationPolicy(ctx, "listAnimals", "not have"))
	require.Error(t, steps.assertOperationPolicy(ctx, "listAnimals", "keep"))
	require.ErrorContains(t, steps.assertOperationPolicy(ctx, "getPet", "keep"), "no operation named")
}

func TestStoredDefinitionAndAbsenceAssertions(t *testing.T) {
	steps, ctx, local, stub := restAPISteps(t)
	fixture, err := specs.Fixture("petstore-v1.yaml")
	require.NoError(t, err)

	require.NoError(t, steps.assertNoStoredDefinition(ctx))
	require.Error(t, steps.assertStoredDefinition(ctx, "synthetic REST API", "petstore-v1.yaml"))
	stub.stored = fixture
	require.NoError(t, steps.assertStoredDefinition(ctx, "synthetic REST API", "petstore-v1.yaml"))
	require.ErrorContains(t, steps.assertStoredDefinition(ctx, "synthetic REST API", "petstore-v2.yaml"), "differs")
	require.Error(t, steps.assertNoStoredDefinition(ctx))

	local.Set(keyRejectedAPIID, "rejected")
	require.NoError(t, steps.assertSubmittedAPI(ctx, "not exist"))
	require.Error(t, steps.assertSubmittedAPI(ctx, "exist"))
	local.Set(keyRejectedAPIID, "api-1")
	require.Error(t, steps.assertSubmittedAPI(ctx, "not exist"), "an API that exists is not absent")
	require.NoError(t, steps.assertSubmittedAPI(ctx, "exist"))
}

func TestProbeHeaderAssertionsReadTheEcho(t *testing.T) {
	steps, ctx, _, _ := restAPISteps(t)
	publishedResponse(t, steps, ctx, http.StatusOK, `{"path":"/pets","headers":{"X-Apip-Operation-Probe":["kept"]}}`)
	require.NoError(t, steps.assertProbeHeaderEchoed(ctx))
	require.Error(t, steps.assertProbeHeaderAbsent(ctx))

	publishedResponse(t, steps, ctx, http.StatusOK, `{"path":"/pets","headers":{"X-Apip-Operation-Probe":["other"]}}`)
	require.Error(t, steps.assertProbeHeaderEchoed(ctx))

	publishedResponse(t, steps, ctx, http.StatusOK, `{"path":"/animals","headers":{"Accept":["*/*"]}}`)
	require.NoError(t, steps.assertProbeHeaderAbsent(ctx))
	require.Error(t, steps.assertProbeHeaderEchoed(ctx))

	publishedResponse(t, steps, ctx, http.StatusOK, `{"id":1}`)
	require.ErrorContains(t, steps.assertProbeHeaderAbsent(ctx), "not an echo", "an answer that is not an echo proves nothing")
}

func TestReadAPIPublishesTheAPI(t *testing.T) {
	steps, ctx, local, _ := restAPISteps(t)
	require.NoError(t, steps.readAPI(ctx))
	published, err := httpx.Published(ctx)
	require.NoError(t, err)
	require.Contains(t, published.Text(), `"context":"/api-1/v1"`)
	local.Set(keyAPIID, "api-missing")
	require.Error(t, steps.readAPI(ctx))
}

func TestResponseBodyAssertionChecksAbsenceToo(t *testing.T) {
	steps, ctx, _, _ := restAPISteps(t)
	publishedResponse(t, steps, ctx, http.StatusBadRequest, `{"code":"DESTINATION_NOT_ALLOWED"}`)
	require.NoError(t, steps.assertCloudResponseContains(ctx, "not contain", "169.254"))
	require.Error(t, steps.assertCloudResponseContains(ctx, "not contain", "DESTINATION"))
}

func TestNewGraphQLDefinitionUsesTheGraphQLBackend(t *testing.T) {
	t.Setenv(graphQLBackendEnv, "")
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	local, _ := tcontext.LocalOf(ctx)
	_, err := newGraphQLDefinition(ctx, "gql-1")
	require.Error(t, err, "the project is needed")
	local.Set(keyProjectID, "default")

	definition, err := newGraphQLDefinition(ctx, "gql-1")
	require.NoError(t, err)
	require.Equal(t, map[string]any{"main": map[string]string{"url": defaultGraphQLBackend}}, definition["upstream"])
	require.Equal(t, "/gql-1/v1", definition["context"])
	require.Equal(t, "inline", definition["schemaSource"])
	require.Equal(t, graphQLSchema, definition["sdl"])

	t.Setenv(graphQLBackendEnv, "https://graphql.example.test/graphql/")
	definition, err = newGraphQLDefinition(ctx, "gql-1")
	require.NoError(t, err)
	require.Equal(t, map[string]any{"main": map[string]string{"url": "https://graphql.example.test/graphql"}}, definition["upstream"])
	t.Setenv(graphQLBackendEnv, "http://graphql.example.test")
	_, err = newGraphQLDefinition(ctx, "gql-1")
	require.Error(t, err, "the backend must be https")
}

func TestApplyGraphQLOverridesAcceptsOnlyTheAllowedFields(t *testing.T) {
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	local, _ := tcontext.LocalOf(ctx)
	local.Set("echo", "https://echo.example.test")
	definition := map[string]any{"sdl": graphQLSchema}

	require.NoError(t, applyGraphQLOverrides(ctx, definition, map[string]string{
		"policies": `[{"name":"api-key-auth"}]`, "upstream": "${CTX:echo}", "sdl": "type Query { ping: String }",
	}, map[string]bool{"policies": true, "upstream": true, "sdl": true}))
	require.Equal(t, []any{map[string]any{"name": "api-key-auth"}}, definition["policies"])
	require.Equal(t, map[string]any{"main": map[string]string{"url": "https://echo.example.test"}}, definition["upstream"])
	require.Equal(t, "type Query { ping: String }", definition["sdl"])

	definition = map[string]any{"schemaSource": "inline", "sdl": graphQLSchema}
	require.NoError(t, applyGraphQLOverrides(ctx, definition, map[string]string{"schemaSource": "url", "sdlUrl": "${CTX:echo}"}, graphQLSubmitKeys))
	require.NotContains(t, definition, "sdl", "the default inline schema goes with the inline source")
	definition = map[string]any{"schemaSource": "inline", "sdl": graphQLSchema}
	require.NoError(t, applyGraphQLOverrides(ctx, definition, map[string]string{"schemaSource": "url", "sdl": "type Query { a: String }"}, graphQLSubmitKeys))
	require.Equal(t, "type Query { a: String }", definition["sdl"], "a schema the table gives is kept")

	require.ErrorContains(t, applyGraphQLOverrides(ctx, definition, map[string]string{"policies": "[]"}, graphQLUpdateKeys),
		"unsupported GraphQL API value")
	require.ErrorContains(t, applyGraphQLOverrides(ctx, definition, map[string]string{"policies": "{"}, graphQLCreateKeys),
		"not valid JSON")
}

// graphQLStub serves the GraphQL API routes the steps call and records what they sent.
type graphQLStub struct {
	t            *testing.T
	registry     *cleanup.Registry
	createStatus int
	updateStatus int
	created      map[string]any
	updated      map[string]any
	registered   []string
	sdl          map[string]string
	validated    map[string]any
	validation   string
	keyStatus    int
	keyRequests  []string
	apis         map[string]bool
	// keyAnswer, when set, replaces the answer to a key creation.
	keyAnswer map[string]string
	// keyNames are the display names of the keys created, in order.
	keyNames []string
}

// metadata reads the metadata part of a GraphQL API form; ok is false once a request it cannot
// read has been answered.
func (s *graphQLStub) metadata(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	fields, _, ok := handlerForm(s.t, w, r)
	if !ok {
		return nil, false
	}
	var metadata map[string]any
	if !assert.NoError(s.t, json.Unmarshal([]byte(fields["metadata"]), &metadata)) {
		w.WriteHeader(http.StatusBadRequest)
		return nil, false
	}
	return metadata, true
}

func (s *graphQLStub) handler(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/graphql-apis":
		s.registered = pendingOf(s.registry, cleanup.KindGraphQLAPI)
		created, ok := s.metadata(w, r)
		if !ok {
			return
		}
		s.created = created
		writeJSON(w, s.createStatus, s.created)
	case r.Method == http.MethodPut && r.URL.Path == "/graphql-apis/gql-1":
		updated, ok := s.metadata(w, r)
		if !ok {
			return
		}
		s.updated = updated
		writeJSON(w, s.updateStatus, s.updated)
	case r.Method == http.MethodPost && r.URL.Path == "/graphql-apis/validate-schema":
		validated, ok := s.metadata(w, r)
		if !ok {
			return
		}
		s.validated = validated
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(s.validation))
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/sdl"):
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/graphql-apis/"), "/sdl")
		if sdl, ok := s.sdl[id]; ok {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(sdl))
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"code": "NOT_FOUND"})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/graphql-apis/"):
		if id := strings.TrimPrefix(r.URL.Path, "/graphql-apis/"); s.apis[id] {
			writeJSON(w, http.StatusOK, map[string]string{"id": id})
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"code": "NOT_FOUND"})
	case strings.HasPrefix(r.URL.Path, "/graphql-apis/gql-1/api-keys"):
		s.keyRequests = append(s.keyRequests, r.Method+" "+r.URL.Path)
		if r.Method == http.MethodPost {
			var body map[string]string
			if !assert.NoError(s.t, json.NewDecoder(r.Body).Decode(&body)) {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			s.keyNames = append(s.keyNames, body["displayName"])
			answer := map[string]string{"status": "success", "apiKey": "key-value", "keyId": "key-1"}
			if s.keyAnswer != nil {
				answer = s.keyAnswer
			}
			writeJSON(w, s.keyStatus, answer)
			return
		}
		w.WriteHeader(s.keyStatus)
	default:
		w.WriteHeader(http.StatusTeapot)
	}
}

func graphQLSteps(t *testing.T) (*Steps, context.Context, *tcontext.Local, *graphQLStub) {
	t.Helper()
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	stub := &graphQLStub{t: t, createStatus: http.StatusCreated, updateStatus: http.StatusOK, keyStatus: http.StatusCreated, sdl: map[string]string{}, apis: map[string]bool{}}
	steps, ctx, local, registry := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) { stub.handler(w, r) })
	stub.registry = registry
	local.Set(keyProjectID, "default")
	return steps, ctx, local, stub
}

func TestCreateGraphQLAPIRegistersBeforeTheRequestAndKeepsTheMetadata(t *testing.T) {
	steps, ctx, _, stub := graphQLSteps(t)

	require.NoError(t, steps.createGraphQLAPIWithValues(ctx, valuesTable(t, []string{"policies", `[{"name":"api-key-auth"}]`})))
	id := optionalValue(ctx, keyGraphQLAPIID)
	require.Equal(t, []string{id}, stub.registered)
	require.Equal(t, []any{map[string]any{"name": "api-key-auth"}}, stub.created["policies"])
	definition, err := steps.storedDefinition(ctx, graphQLAPI)
	require.NoError(t, err)
	require.Equal(t, stub.created, definition)

	stub.createStatus = http.StatusBadRequest
	require.Error(t, steps.createGraphQLAPI(ctx))
	require.Len(t, pendingOf(stub.registry, cleanup.KindGraphQLAPI), 2, "a refusal can follow a stored API")
	stub.createStatus = http.StatusInternalServerError
	require.Error(t, steps.createGraphQLAPI(ctx))
	require.Len(t, pendingOf(stub.registry, cleanup.KindGraphQLAPI), 3)
	require.Error(t, steps.createGraphQLAPIWithValues(ctx, valuesTable(t, []string{"upstream", "https://x.example.test"})))
}

func TestSubmitGraphQLAPILeavesTheAnswer(t *testing.T) {
	steps, ctx, local, stub := graphQLSteps(t)
	local.Set("echo", "https://echo.example.test")

	stub.createStatus = http.StatusBadRequest
	require.NoError(t, steps.submitGraphQLAPI(ctx, valuesTable(t, []string{"schemaSource", "inline"}, []string{"sdlUrl", "${CTX:echo}"})))
	require.Equal(t, "https://echo.example.test", stub.created["sdlUrl"])
	require.Equal(t, graphQLSchema, stub.created["sdl"], "the default inline schema stays, so the fields disagree")
	refused := optionalValue(ctx, keySubmittedGraphQLID)
	require.Equal(t, []string{refused}, pendingOf(stub.registry, cleanup.KindGraphQLAPI), "a refusal can follow a stored API")
	published, err := httpx.Published(ctx)
	require.NoError(t, err)
	require.Equal(t, http.StatusBadRequest, published.StatusCode)

	stub.createStatus = http.StatusCreated
	require.NoError(t, steps.submitGraphQLAPI(ctx, valuesTable(t, []string{"sdl", "type Query {"})))
	require.ElementsMatch(t, []string{refused, optionalValue(ctx, keySubmittedGraphQLID)}, pendingOf(stub.registry, cleanup.KindGraphQLAPI))
	require.Error(t, steps.submitGraphQLAPI(ctx, valuesTable(t, []string{"policies", "[]"})))
}

func TestUpdateGraphQLAPISendsTheStoredMetadataWithTheChanges(t *testing.T) {
	steps, ctx, local, stub := graphQLSteps(t)
	local.Set(keyGraphQLAPIID, "gql-1")
	local.Set(keyGraphQLDefinition, `{"id":"gql-1","context":"/gql-1/v1","sdl":"type Query { hello: String }","schemaSource":"inline"}`)

	require.NoError(t, steps.updateGraphQLAPI(ctx, valuesTable(t, []string{"upstream", "https://echo.example.test"})))
	require.Equal(t, "/gql-1/v1", stub.updated["context"])
	require.Equal(t, map[string]any{"main": map[string]any{"url": "https://echo.example.test"}}, stub.updated["upstream"])
	definition, err := steps.storedDefinition(ctx, graphQLAPI)
	require.NoError(t, err)
	require.Equal(t, "https://echo.example.test", definition["upstream"].(map[string]any)["main"].(map[string]any)["url"])

	require.Error(t, steps.updateGraphQLAPI(ctx, valuesTable(t, []string{"policies", "[]"})))
	stub.updateStatus = http.StatusBadRequest
	require.Error(t, steps.updateGraphQLAPI(ctx, valuesTable(t, []string{"sdl", "type Query { ping: String }"})))
}

func TestGraphQLAnswerSource(t *testing.T) {
	require.Equal(t, "GraphQL backend", graphQLAnswerSource([]byte(`{"query":"{ hello }"}`), "{ hello }"))
	require.Equal(t, "GraphQL backend", graphQLAnswerSource([]byte(`{"query":""}`), ""), "an empty query echoed as sent")
	require.Equal(t, "", graphQLAnswerSource([]byte(`{}`), ""), "an answer without a query is not an echo of one")
	require.Equal(t, "", graphQLAnswerSource([]byte(`{"method":"POST","path":"/echo","json":{}}`), ""))
	require.Equal(t, "", graphQLAnswerSource([]byte(`{"query":"{ other }"}`), "{ hello }"))
	require.Equal(t, "echo backend", graphQLAnswerSource([]byte(`{"method":"POST","path":"/echo","json":{"query":"{ hello }"}}`), "{ hello }"))
	require.Equal(t, "", graphQLAnswerSource([]byte(`{"method":"POST","path":"/echo","json":{"query":"{ other }"}}`), "{ hello }"),
		"an echo of another request is not the answer to this one")
	require.Equal(t, "", graphQLAnswerSource([]byte(`{"method":"POST","path":"/echo"}`), "{ hello }"))
	require.Equal(t, "", graphQLAnswerSource([]byte(`{"method":"GET","path":"/echo"}`), "{ hello }"))
	require.Equal(t, "", graphQLAnswerSource([]byte(`not json`), "{ hello }"))
}

// graphQLDataPlane serves the synthetic GraphQL API's context, answering with what answer returns
// for each call, and records the requests.
func graphQLDataPlane(t *testing.T, steps *Steps, local *tcontext.Local, answer func(call int, body []byte) (int, string)) *[]*http.Request {
	t.Helper()
	var mu sync.Mutex
	var seen []*http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, r.Clone(context.Background()))
		call := len(seen)
		mu.Unlock()
		status, text := answer(call, body)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(text))
	}))
	t.Cleanup(server.Close)
	steps.dataPlaneURLResolver = func(_ context.Context, target string) (string, error) { return target, nil }
	local.Set(keyGatewayEndpoint, server.URL+"/")
	local.Set(keyGraphQLDefinition, `{"id":"gql-1","context":"/gql-1/v1"}`)
	return &seen
}

func TestSendGraphQLRequestPostsTheQueryToTheAPIContext(t *testing.T) {
	steps, ctx, local, _ := graphQLSteps(t)
	var bodies []string
	seen := graphQLDataPlane(t, steps, local, func(_ int, body []byte) (int, string) {
		bodies = append(bodies, string(body))
		return http.StatusOK, string(body)
	})

	require.NoError(t, steps.sendGraphQLRequest(ctx, "{ hello }", http.StatusOK))
	require.Equal(t, "/gql-1/v1", (*seen)[0].URL.Path)
	require.Equal(t, http.MethodPost, (*seen)[0].Method)
	require.Equal(t, "application/json", (*seen)[0].Header.Get("Content-Type"))
	require.JSONEq(t, `{"query":"{ hello }"}`, bodies[0])
	require.NoError(t, steps.assertGraphQLResponseSource(ctx, "GraphQL backend"))
	require.Error(t, steps.assertGraphQLResponseSource(ctx, "echo backend"))

	require.ErrorContains(t, steps.sendGraphQLRequestWithAPIKey(ctx, "{ hello }", "X-API-Key", "API key", http.StatusOK), keyAPIKey)
	local.Set(keyAPIKey, "key-value")
	local.Set(keyOtherAPIKey, "other-value")
	require.Error(t, steps.sendGraphQLRequestWithAPIKey(ctx, "{ hello }", " ", "API key", http.StatusOK))
	require.NoError(t, steps.sendGraphQLRequestWithAPIKey(ctx, "{ hello }", "X-API-Key", "API key", http.StatusOK))
	require.Equal(t, "key-value", (*seen)[1].Header.Get("X-API-Key"))
	require.NoError(t, steps.sendGraphQLRequestWithAPIKey(ctx, "{ hello }", "X-API-Key", "other API key", http.StatusOK))
	require.Equal(t, "other-value", (*seen)[2].Header.Get("X-API-Key"))

	local.Set(keyGraphQLDefinition, `{"id":"gql-1"}`)
	require.ErrorContains(t, steps.sendGraphQLRequest(ctx, "{ hello }", http.StatusOK), "no context")
}

func TestSendGraphQLUntilAnsweredByWaitsForTheNamedBackend(t *testing.T) {
	steps, ctx, local, _ := graphQLSteps(t)
	seen := graphQLDataPlane(t, steps, local, func(call int, body []byte) (int, string) {
		if call <= 2 {
			return http.StatusOK, string(body)
		}
		return http.StatusOK, `{"method":"POST","path":"/echo","json":{"query":"{ hello }"}}`
	})

	require.NoError(t, steps.sendGraphQLUntilAnsweredBy(ctx, "{ hello }", "echo backend"))
	require.Len(t, *seen, 3, "the answers of the GraphQL backend are not taken for the echo backend's")
	require.NoError(t, steps.assertGraphQLResponseSource(ctx, "echo backend"))

	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	require.Error(t, steps.sendGraphQLUntilAnsweredBy(short, "{ hello }", "GraphQL backend"))
}

func TestGraphQLSchemaAssertions(t *testing.T) {
	steps, ctx, local, stub := graphQLSteps(t)
	local.Set(keyGraphQLAPIID, "gql-1")
	local.Set(keySubmittedGraphQLID, "gql-2")
	stub.sdl["gql-1"] = `{"sdl":"type Query {\n  hello: String\n}"}`
	stub.sdl["gql-2"] = `{"sdl":""}`

	require.NoError(t, steps.assertGraphQLSchema(ctx, "synthetic", "type Query { hello: String }"))
	require.Error(t, steps.assertGraphQLSchema(ctx, "synthetic", "type Query { ping: String }"))
	require.Error(t, steps.assertEmptyGraphQLSchema(ctx, "synthetic"))
	require.NoError(t, steps.assertEmptyGraphQLSchema(ctx, "submitted"))
	require.Error(t, steps.assertGraphQLSchema(ctx, "submitted", graphQLSchema))

	stub.sdl["gql-2"] = `{}`
	require.ErrorContains(t, steps.assertEmptyGraphQLSchema(ctx, "submitted"), "no schema field")
	delete(stub.sdl, "gql-2")
	require.Error(t, steps.assertEmptyGraphQLSchema(ctx, "submitted"), "an API that does not exist has no schema to read")
	require.NoError(t, steps.assertSubmittedGraphQL(ctx, "not exist"))
	require.Error(t, steps.assertSubmittedGraphQL(ctx, "exist"))
	stub.apis["gql-2"] = true
	require.NoError(t, steps.assertSubmittedGraphQL(ctx, "exist"))
	require.Error(t, steps.assertSubmittedGraphQL(ctx, "not exist"))
	local.Set(keySubmittedGraphQLID, "")
	require.Error(t, steps.assertSubmittedGraphQL(ctx, "exist"))
}

func TestSameSchemaComparesTokens(t *testing.T) {
	require.True(t, sameSchema("type Query { hello: String }", "type Query {\n  hello: String\n}\n"))
	require.True(t, sameSchema("type Query { hello: String }", "type Query{hello:String}"))
	require.True(t, sameSchema("type Query { a: String, b: Int }", "type Query {\n  a: String # first\n  b: Int\n}"),
		"commas and comments are not tokens")
	require.False(t, sameSchema("type Query { hello: String }", "type Query { hello: Int }"))
	require.False(t, sameSchema(`"a  b" type Query { a: String }`, `"a b" type Query { a: String }`),
		"a string keeps its spacing")
	require.False(t, sameSchema(`"""a  b""" type Query { a: String }`, `"""a b""" type Query { a: String }`))
	require.False(t, sameSchema("type Query { a: [Int!]! }", "type Query { a: [Int]! }"))
}

func TestGraphQLTokensSplitsSDLIntoTokens(t *testing.T) {
	require.Equal(t, []string{"type", "Query", "{", "a", "(", "n", ":", "Int", "=", "-1.5e+3", ")", ":", "[", "Int", "!", "]", "@", "x", "}"},
		graphQLTokens("type Query{a(n:Int=-1.5e+3):[Int!] @x}"))
	require.Equal(t, []string{"fragment", "F", "on", "Q", "{", "...", "G", "}"}, graphQLTokens("fragment F on Q { ...G }"))
	require.Equal(t, []string{"[", "1", "-2", "]"}, graphQLTokens("[1-2]"), "adjacent signed numbers stay apart")
	require.True(t, sameSchema("directive @d(a: [Int] = [1,-2]) on FIELD", "directive @d(a: [Int] = [1 -2]) on FIELD"))
	require.Equal(t, []string{`"""a \""" b"""`, "type"}, graphQLTokens(`"""a \""" b""" type`), "an escaped triple quote does not end a block string")
	require.Equal(t, []string{`"a \" b"`, "x"}, graphQLTokens(`"a \" b" x`))
	require.Equal(t, []string{`"open`}, graphQLTokens(`"open`), "an unterminated string ends with the text")
	require.Empty(t, graphQLTokens(" ,\n# only a comment\n"))
}

func TestValidateGraphQLSchemaAndItsAssertions(t *testing.T) {
	steps, ctx, _, stub := graphQLSteps(t)
	stub.validation = `{"resolved":true,"sdl":"type Query {\n  hello: String\n}"}`

	require.NoError(t, steps.validateGraphQLSchema(ctx, graphQLSchema))
	require.Equal(t, map[string]any{"schemaSource": "inline", "sdl": graphQLSchema}, stub.validated)
	require.NoError(t, steps.assertGraphQLValidation(ctx, "resolved"))
	require.Error(t, steps.assertGraphQLValidation(ctx, "not resolved"))

	stub.validation = `{"resolved":false,"sdl":"","sdlErrors":[{"message":"Syntax Error"}]}`
	require.NoError(t, steps.validateGraphQLSchema(ctx, "type Query {"))
	require.NoError(t, steps.assertGraphQLValidation(ctx, "not resolved"))
	require.Error(t, steps.assertGraphQLValidation(ctx, "resolved"))

	for name, body := range map[string]string{
		"no errors":              `{"resolved":false,"sdl":""}`,
		"a null error":           `{"resolved":false,"sdl":"","sdlErrors":[null]}`,
		"no message":             `{"resolved":false,"sdl":"","sdlErrors":[{"message":" "}]}`,
		"a schema":               `{"resolved":false,"sdl":"type Query { a: String }","sdlErrors":[{}]}`,
		"not a result":           `{"sdl":""}`,
		"a blank message":        `{"resolved":false,"sdl":"","message":"  "}`,
		"a message and a schema": `{"resolved":false,"sdl":"type Query { a: String }","message":"no"}`,
	} {
		publishedResponse(t, steps, ctx, http.StatusOK, body)
		require.Error(t, steps.assertGraphQLValidation(ctx, "not resolved"), name)
	}
	// An endpoint that could not be introspected is diagnosed in the answer's message instead.
	publishedResponse(t, steps, ctx, http.StatusOK,
		`{"resolved":false,"sdl":"","message":"The provided endpoint could not be used to derive a GraphQL schema."}`)
	require.NoError(t, steps.assertGraphQLValidation(ctx, "not resolved"))
	require.Error(t, steps.assertGraphQLValidation(ctx, "not resolved with SDL errors"), "a message alone does not prove a fetch")
	publishedResponse(t, steps, ctx, http.StatusOK, `{"resolved":false,"sdl":"","message":"no","sdlErrors":[{"message":"Syntax Error"}]}`)
	require.NoError(t, steps.assertGraphQLValidation(ctx, "not resolved with SDL errors"))
	publishedResponse(t, steps, ctx, http.StatusOK, `{"resolved":true,"sdl":"type Query { other: String }"}`)
	require.Error(t, steps.assertGraphQLValidation(ctx, "resolved"), "a schema other than the one given")
}

func TestGraphQLAPIKeyIsKeptOutOfTheAnswerSlotAndRevokedByItsID(t *testing.T) {
	steps, ctx, local, stub := graphQLSteps(t)
	local.Set(keyGraphQLAPIID, "gql-1")

	require.NoError(t, steps.createGraphQLAPIKey(ctx, "an"))
	require.Equal(t, "key-value", optionalValue(ctx, keyAPIKey))
	require.Equal(t, "key-1", optionalValue(ctx, keyGraphQLKeyID))
	_, err := httpx.Published(ctx)
	require.Error(t, err, "the answer that carries the key is never published")

	stub.keyStatus = http.StatusNoContent
	require.NoError(t, steps.revokeGraphQLAPIKey(ctx))
	require.Equal(t, []string{"POST /graphql-apis/gql-1/api-keys", "DELETE /graphql-apis/gql-1/api-keys/key-1"}, stub.keyRequests)

	stub.keyStatus = http.StatusNotFound
	require.Error(t, steps.revokeGraphQLAPIKey(ctx))
	err = steps.createGraphQLAPIKey(ctx, "an")
	require.ErrorContains(t, err, "unexpected status 404")
	require.NotContains(t, err.Error(), "key-value", "a refused key request is reported without its body")
}

func TestKeepReturningForHoldsForTheWholeWindow(t *testing.T) {
	var mu sync.Mutex
	calls, changeAt := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		calls++
		changed := changeAt > 0 && calls >= changeAt
		mu.Unlock()
		if changed {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	steps := &Steps{funnel: httpx.NewFunnel(httpx.NewClient(httpx.Options{Timeout: 5 * time.Second}), 0, 0),
		dataPlaneURLResolver: func(_ context.Context, target string) (string, error) { return target, nil }}

	require.NoError(t, steps.keepReturningFor(ctx, http.MethodGet, server.URL+"/posts/2", http.StatusNotFound, 1))
	mu.Lock()
	require.Positive(t, calls, "the window is observed, not assumed")
	calls, changeAt = 0, 2
	mu.Unlock()
	require.ErrorContains(t, steps.keepReturningFor(ctx, http.MethodGet, server.URL+"/posts/2", http.StatusNotFound, 30),
		"did not keep returning 404")
	require.ErrorContains(t, steps.keepReturningFor(ctx, http.MethodGet, server.URL, http.StatusNotFound, 0), "too short")
}

func TestNewVersionAndOperationAssertionsReadThePlatform(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	apis := map[string]map[string]any{
		"api-1": {"id": "api-1", "displayName": "Pets", "version": "1.0.0", "operations": operationsOf([3]any{"getPostTwo", "GET", "/posts/2"})},
		"api-2": {"id": "api-2", "displayName": "Pets", "version": "2.0.0"},
	}
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		if api, ok := apis[strings.TrimPrefix(r.URL.Path, "/rest-apis/")]; ok {
			writeJSON(w, http.StatusOK, api)
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"code": "NOT_FOUND"})
	})
	local.Set(keyAPIID, "api-1")
	local.Set(keyVersionAPIID, "api-2")
	local.Set(keyAPIDefinition, `{"id":"api-1","version":"1.0.0"}`)

	require.NoError(t, steps.assertNewVersionOfTheAPI(ctx, "2.0.0"))
	for name, version := range map[string]any{"a missing version": nil, "another version": "1.5.0"} {
		apis["api-1"]["version"] = version
		require.ErrorContains(t, steps.assertNewVersionOfTheAPI(ctx, "2.0.0"), "it was imported with", name)
	}
	apis["api-1"]["version"] = "1.0.0"
	require.ErrorContains(t, steps.assertNewVersionOfTheAPI(ctx, "3.0.0"), "has the version")
	apis["api-2"]["displayName"] = "Other"
	require.ErrorContains(t, steps.assertNewVersionOfTheAPI(ctx, "2.0.0"), "is named")
	apis["api-2"]["displayName"], apis["api-2"]["version"] = "Pets", "1.0.0"
	require.ErrorContains(t, steps.assertNewVersionOfTheAPI(ctx, "1.0.0"), "it was imported with",
		"a new version under the first API's version is not a new version")

	require.NoError(t, steps.assertOperationNamed(ctx, "getPostTwo"))
	require.ErrorContains(t, steps.assertOperationNamed(ctx, "getPostThree"), "no operation named")
	local.Set(keyAPIID, "api-missing")
	require.Error(t, steps.assertOperationNamed(ctx, "getPostTwo"))
}

func TestReimportStartsAFreshBuildHistory(t *testing.T) {
	steps, ctx, _, _ := importSteps(t)
	require.NoError(t, steps.importAPI(ctx, "petstore-v1.yaml"))
	require.NoError(t, appendBuild(ctx, primaryAPI, "2026-11-18-1"))

	require.NoError(t, steps.reimportAPI(ctx, "inventory.yaml"))
	builds, err := seenBuilds(ctx, primaryAPI)
	require.NoError(t, err)
	require.Empty(t, builds, "the deleted API's builds are not the new API's under the same id")
}

func TestAssertBuildListedChecksTheBuildTheMetadataWasPreparedWith(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			writeJSON(w, http.StatusCreated, map[string]string{"buildId": "2026-11-18-1"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"list": []map[string]any{
			{"buildId": "2026-11-18-2"},
			{"buildId": "2026-11-18-1", "metadata": map[string]any{"commit": "0a1b2c3"}},
		}})
	})
	local.Set(keyProjectID, "default")
	local.Set(keyAPIID, "api-1")

	require.NoError(t, steps.prepareBuild(ctx, valuesTable(t, []string{"commit", "0a1b2c3"})))
	require.NoError(t, appendBuild(ctx, primaryAPI, "2026-11-18-2"), "a deployment renders a later build")
	require.NoError(t, steps.assertBuildListed(ctx), "the metadata is checked on the build it was prepared with")

	local.Set(keyBuildMetadataOf, "2026-11-18-2")
	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	require.Error(t, steps.assertBuildListed(short), "another build does not carry the metadata")
}

func TestGraphQLAPIKeyIsRegisteredForCleanupUntilItIsRevoked(t *testing.T) {
	steps, ctx, local, stub := graphQLSteps(t)
	local.Set(keyGraphQLAPIID, "gql-1")

	require.NoError(t, steps.createGraphQLAPIKey(ctx, "an"))
	require.Equal(t, []string{"gql-1/key-1"}, pendingOf(stub.registry, kindGraphQLAPIKey))
	stub.keyStatus = http.StatusNoContent
	require.NoError(t, steps.revokeGraphQLAPIKey(ctx))
	require.Empty(t, pendingOf(stub.registry, kindGraphQLAPIKey), "a revoked key is no longer cleanup's to revoke")

	method, path, settled, err := revokeGraphQLKeyRequest("gql-1/key-1")
	require.NoError(t, err)
	require.Equal(t, http.MethodDelete, method)
	require.Equal(t, "/graphql-apis/gql-1/api-keys/key-1", path)
	require.True(t, settled(&httpx.Response{StatusCode: http.StatusNoContent}))
	require.True(t, settled(&httpx.Response{StatusCode: http.StatusNotFound}), "a key the platform no longer has is revoked")
	require.False(t, settled(&httpx.Response{StatusCode: http.StatusInternalServerError}))
	for _, id := range []string{"gql-1", "/key-1", "gql-1/", ""} {
		_, _, _, err := revokeGraphQLKeyRequest(id)
		require.Error(t, err, id)
	}
	require.Less(t, kindGraphQLAPIKey.Order, cleanup.KindGraphQLAPI.Order, "a key is revoked before its API is deleted")
}

func TestProbeHeaderAbsenceCountsAHeaderWithoutAValue(t *testing.T) {
	steps, ctx, _, _ := restAPISteps(t)
	publishedResponse(t, steps, ctx, http.StatusOK, `{"path":"/animals","headers":{"X-Apip-Operation-Probe":null}}`)
	require.ErrorContains(t, steps.assertProbeHeaderAbsent(ctx), "want none")
}

func TestAddOperationPolicyKeepsTheOperationsOtherPolicies(t *testing.T) {
	steps, ctx, _, stub := restAPISteps(t)
	other := map[string]any{"name": "rate-limit", "version": "v1"}
	stub.api["operations"] = []any{
		map[string]any{"name": "listPets", "request": map[string]any{"method": "GET", "path": "/pets", "policies": []any{other}}},
	}
	require.NoError(t, steps.refreshDefinition(ctx, primaryAPI))

	require.NoError(t, steps.addOperationPolicy(ctx, "listPets"))
	policies := stub.putBody["operations"].([]any)[0].(map[string]any)["request"].(map[string]any)["policies"].([]any)
	require.Len(t, policies, 2, "the probe is added beside the policy the operation had")
	require.Equal(t, other, policies[0])
	require.Equal(t, headerPolicyName, policies[1].(map[string]any)["name"])

	stub.api["operations"] = stub.putBody["operations"]
	require.NoError(t, steps.refreshDefinition(ctx, primaryAPI))
	require.NoError(t, steps.addOperationPolicy(ctx, "listPets"))
	require.Len(t, stub.putBody["operations"].([]any)[0].(map[string]any)["request"].(map[string]any)["policies"], 2,
		"an operation that already has the probe keeps one")
}

func TestBuildStateAfterAReimportIsTheNewAPIs(t *testing.T) {
	steps, ctx, local, _ := importSteps(t)
	require.NoError(t, steps.importAPI(ctx, "petstore-v1.yaml"))
	require.NoError(t, appendBuild(ctx, primaryAPI, "2026-11-18-1"))
	local.Set(keyBuildMetadata, `{"commit":"abc"}`)
	local.Set(keyBuildMetadataOf, "2026-11-18-1")

	require.NoError(t, steps.reimportAPI(ctx, "inventory.yaml"))
	for _, key := range []string{keyBuildIDs, keyBuildID, keyBuildMetadata, keyBuildMetadataOf} {
		require.Empty(t, optionalValue(ctx, key), "%s is dropped at the reimport", key)
	}
	_, err := latestPreparedBuild(ctx)
	require.ErrorContains(t, err, "no build has been prepared")
}

func TestAssertBuildListedChecksThePreparedBuildWithoutMetadata(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	listed := []string{"2026-11-18-2", "2026-11-18-1"}
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			writeJSON(w, http.StatusCreated, map[string]string{"buildId": "2026-11-18-1"})
			return
		}
		items := []map[string]any{}
		for _, id := range listed {
			items = append(items, map[string]any{"buildId": id})
		}
		writeJSON(w, http.StatusOK, map[string]any{"list": items})
	})
	local.Set(keyProjectID, "default")
	local.Set(keyAPIID, "api-1")

	require.NoError(t, steps.prepareBuilds(ctx, "a"))
	require.NoError(t, appendBuild(ctx, primaryAPI, "2026-11-18-2"), "a deployment renders a later build")
	require.NoError(t, steps.assertBuildListed(ctx))
	listed = []string{"2026-11-18-2"}
	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	require.Error(t, steps.assertBuildListed(short), "the prepared build is the one checked, not the latest")
}

func TestKeepReturningForFailsWhenTheGatewayStopsAnswering(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
			_ = conn.Close()
		}
	}))
	t.Cleanup(server.Close)
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	steps := &Steps{funnel: httpx.NewFunnel(httpx.NewClient(httpx.Options{Timeout: 5 * time.Second}), 0, 0),
		dataPlaneURLResolver: func(_ context.Context, target string) (string, error) { return target, nil }}

	require.ErrorContains(t, steps.keepReturningFor(ctx, http.MethodGet, server.URL, http.StatusNotFound, 30), "did not keep returning 404",
		"a probe that gets no answer fails the window")
}

func TestCloudSweepsJudgeAProjectScopedItemByItsIDAlone(t *testing.T) {
	stub := newLeftoverStub()
	stub.lists["/graphql-apis?projectId="+projectOne] = []map[string]any{
		{"id": "syn-graphql-abcde234-1"}, {"id": "ops-graphql", "displayName": "Synthetic syn-graphql-abcde234-9"},
	}
	stub.lists["/rest-apis?projectId="+projectOne] = append(stub.lists["/rest-apis?projectId="+projectOne],
		map[string]any{"id": "ops-named-api", "displayName": "Synthetic syn-api-abcde234-7"})
	topo := cloudAPIStub(t, stub.handler)
	base, err := topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)

	_, err = sweepLeftovers(context.Background(), base, 5*time.Second)
	require.NoError(t, err)
	require.Contains(t, stub.deleted, "graphql-apis/syn-graphql-abcde234-1")
	require.NotContains(t, stub.deleted, "graphql-apis/ops-graphql", "a display name with a run's suffix does not make the run its owner")
	require.NotContains(t, stub.deleted, "rest-apis/ops-named-api")
}

func TestGraphQLAPIKeyIsRegisteredBeforeItsValueIsRead(t *testing.T) {
	steps, ctx, local, stub := graphQLSteps(t)
	local.Set(keyGraphQLAPIID, "gql-1")
	stub.keyAnswer = map[string]string{"status": "success", "keyId": "key-1"}

	require.ErrorContains(t, steps.createGraphQLAPIKey(ctx, "an"), "apiKey")
	require.Equal(t, []string{"gql-1/key-1"}, pendingOf(stub.registry, kindGraphQLAPIKey), "the key is cleaned up though its value never came")

	stub.keyAnswer = map[string]string{"status": "success", "apiKey": "second-value", "keyId": "key-2"}
	require.NoError(t, steps.createGraphQLAPIKey(ctx, "another"))
	require.Equal(t, "second-value", optionalValue(ctx, keyOtherAPIKey))
	require.Equal(t, "key-2", optionalValue(ctx, keyOtherGraphQLKeyID))
	require.Empty(t, optionalValue(ctx, keyAPIKey), "the other key does not take the first key's place")
	require.Len(t, stub.keyNames, 2)
	require.NotEqual(t, stub.keyNames[0], stub.keyNames[1], "each key of an API has a display name of its own")

	for status, ok := range map[int]bool{http.StatusNoContent: true, http.StatusNotFound: true, http.StatusServiceUnavailable: false} {
		stub.keyStatus = status
		err := steps.revokeGraphQLKey(ctx, "gql-1", "key-9")
		if ok {
			require.NoError(t, err, status)
			continue
		}
		require.ErrorContains(t, err, "unexpected status 503")
		require.ErrorContains(t, err, "key-9")
	}
}

func TestFailedInTransitRetriesOnlyWhatAnotherAttemptCanFix(t *testing.T) {
	dropped := &url.Error{Op: http.MethodDelete, URL: "https://portal.example/applications/a", Err: io.EOF}
	require.True(t, failedInTransit(dropped))
	require.True(t, failedInTransit(fmt.Errorf("httpx: reading the body of DELETE https://portal.example/applications/a: %w", io.ErrUnexpectedEOF)),
		"an answer whose body was cut off")
	require.True(t, failedInTransit(fmt.Errorf("read: %w", syscall.ECONNRESET)))
	for name, cause := range map[string]error{
		"an unknown authority":       x509.UnknownAuthorityError{},
		"an invalid certificate":     x509.CertificateInvalidError{Reason: x509.Expired},
		"another host's certificate": x509.HostnameError{Host: "portal.example"},
		"a failed verification":      &tls.CertificateVerificationError{Err: errors.New("bad chain")},
	} {
		refused := &url.Error{Op: http.MethodDelete, URL: "https://portal.example/applications/a", Err: cause}
		require.False(t, failedInTransit(refused), name)
		require.False(t, failedInTransit(fmt.Errorf("httpx: DELETE: %w", refused)), name)
	}
	require.False(t, failedInTransit(errors.New("httpx: response body of DELETE https://portal.example/applications/a exceeds the 1048576-byte limit")),
		"an answer over the size limit is the same the next time")
}

func TestConsumerCleanupStopsRepeatingARemovalAtItsDeadline(t *testing.T) {
	site, steps, ctx, _ := consumerSteps(t)
	require.NoError(t, steps.createConsumerApplication(ctx))
	id, err := requiredValue(ctx, keyConsumerApplicationID)
	require.NoError(t, err)
	site.consumer.failEvery = map[string]int{http.MethodDelete + " " + applicationPath(id): http.StatusBadGateway}

	short, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	err = consumerSession{signIn: steps.signInConsumer}.deleteApplication(short, id)
	require.ErrorContains(t, err, "last attempt")
	require.ErrorContains(t, err, "-> 502", "the failure names what the last attempt got")
}

func TestTheRunnersSweepRunsAgainAfterAFailedSweep(t *testing.T) {
	site, steps, ctx, registry := consumerSteps(t)
	require.NoError(t, steps.createConsumerApplication(ctx))
	site.consumer.failOnce = map[string]int{http.MethodGet + " /applications": http.StatusBadGateway}
	site.consumer.calls = nil

	require.NoError(t, registry.SweepRunner(ctx), "the second sweep lists and removes what the first could not")
	require.Empty(t, site.consumer.apps)
}

func TestTheRunnersSweepReportsWhatStaysAfterItsLastAttempt(t *testing.T) {
	site, steps, ctx, registry := consumerSteps(t)
	require.NoError(t, steps.createConsumerApplication(ctx))
	site.consumer.failEvery = map[string]int{http.MethodGet + " /applications": http.StatusBadGateway}
	site.consumer.calls = nil

	err := registry.SweepRunner(ctx)
	require.ErrorContains(t, err, "after 3 sweeps")
	listings := 0
	for _, call := range site.consumer.calls {
		if call == http.MethodGet+" /applications" {
			listings++
		}
	}
	require.Equal(t, leftoverSweepAttempts, listings, "each sweep lists the applications once")
	require.Len(t, site.consumer.apps, 1)
}

// fakeIdentityPlatform is one organisation's Identity Platform API. Its control plane holds the
// portal users and the administrator role's assignments; its Data Plane holds what was deployed.
// A deploy behaves as the Identity Platform's does: it refuses a change that is not pending, and a
// user's removal while the Data Plane's role still names the user unless the role goes along; it
// adds users before it removes them, so a second user with the same username fails; and it answers
// 200 even when an item fails.
type fakeIdentityPlatform struct {
	t      *testing.T
	server *httptest.Server

	mu         sync.Mutex
	next       int
	cpUsers    map[string]string
	dpUsers    map[string]string
	cpAssigned map[string]bool
	dpAssigned map[string]bool
	dpHasRole  bool
	applies    [][]string
	// busy is how many deploys are refused as held up by another before one is taken.
	busy int
	// failItem makes the next deploy report one failed item.
	failItem bool
}

const (
	fakeAdminRoleID   = "role-dp-admin"
	fakeUsersOU       = "ou-default"
	fakeLoginEnv      = "development"
	fakeIdentityToken = "iam-token"
)

func newFakeIdentityPlatform(t *testing.T) *fakeIdentityPlatform {
	t.Helper()
	f := &fakeIdentityPlatform{t: t, cpUsers: map[string]string{}, dpUsers: map[string]string{},
		cpAssigned: map[string]bool{}, dpAssigned: map[string]bool{}, dpHasRole: true}
	f.server = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeIdentityPlatform) platform() identityPlatform {
	pool := x509.NewCertPool()
	pool.AddCert(f.server.Certificate())
	client := httpx.NewClient(httpx.Options{Timeout: 5 * time.Second, TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}})
	return identityPlatform{client: client, base: f.server.URL, token: fakeIdentityToken, pollInterval: retry.BaseInterval}
}

// holdAdmin makes the control plane, and when deployed the Data Plane, hold an administrator.
func (f *fakeIdentityPlatform) holdAdmin(id string, deployed bool) {
	f.cpUsers[id], f.cpAssigned[id] = portalAdminUsername, true
	if deployed {
		f.dpUsers[id], f.dpAssigned[id] = portalAdminUsername, true
	}
}

func (f *fakeIdentityPlatform) diff() []configChange {
	var changes []configChange
	for id, name := range f.cpUsers {
		change := "added"
		if _, ok := f.dpUsers[id]; ok {
			change = "unchanged"
		}
		changes = append(changes, configChange{Change: change, Key: "user/" + id, Name: name})
	}
	for id, name := range f.dpUsers {
		if _, ok := f.cpUsers[id]; !ok {
			changes = append(changes, configChange{Change: "deleted", Key: "user/" + id, Name: name})
		}
	}
	role := "unchanged"
	switch {
	case !f.dpHasRole:
		role = "added"
	case !maps.Equal(f.cpAssigned, f.dpAssigned):
		role = "updated"
	}
	return append(changes, configChange{Change: role, Key: "role/" + fakeAdminRoleID, Name: portalAdminRole})
}

func (f *fakeIdentityPlatform) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Equal(f.t, "Bearer "+fakeIdentityToken, r.Header.Get("Authorization"))
	var body map[string]any
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/organization-units/tree/default":
		writeJSON(w, http.StatusOK, map[string]any{"id": fakeUsersOU, "handle": "default"})
	case r.Method == http.MethodGet && r.URL.Path == "/organization-units/tree/default/roles":
		writeJSON(w, http.StatusOK, map[string]any{"roles": []map[string]any{
			{"id": "role-dp-subscriber", "name": "dp_subscriber"}, {"id": fakeAdminRoleID, "name": portalAdminRole}}})
	case r.Method == http.MethodGet && r.URL.Path == "/users":
		var users []map[string]any
		for id, name := range f.cpUsers {
			if r.URL.Query().Get("filter") == fmt.Sprintf("username eq %q", name) {
				users = append(users, map[string]any{"id": id})
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"users": users, "totalResults": len(users)})
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/users/"):
		id := strings.TrimPrefix(r.URL.Path, "/users/")
		delete(f.cpUsers, id)
		delete(f.cpAssigned, id)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPost && r.URL.Path == "/users":
		attributes, _ := body["attributes"].(map[string]any)
		require.Equal(f.t, fakeUsersOU, body["ouId"])
		require.Equal(f.t, portalUserType, body["type"])
		require.NotEmpty(f.t, attributes["password"])
		require.NotEmpty(f.t, attributes["email"])
		f.next++
		id := fmt.Sprintf("user-%d", f.next)
		f.cpUsers[id] = attributes["username"].(string)
		writeJSON(w, http.StatusCreated, map[string]any{"id": id})
	case r.Method == http.MethodPost && r.URL.Path == "/roles/"+fakeAdminRoleID+"/assignments/add":
		assignments, _ := body["assignments"].([]any)
		require.Len(f.t, assignments, 1)
		assignment := assignments[0].(map[string]any)
		require.Equal(f.t, "user", assignment["type"])
		f.cpAssigned[assignment["id"].(string)] = true
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPost && r.URL.Path == "/configuration-versions":
		writeJSON(w, http.StatusCreated, map[string]any{"version": "v1"})
	case r.Method == http.MethodGet && r.URL.Path == "/environments/"+fakeLoginEnv+"/diff":
		writeJSON(w, http.StatusOK, map[string]any{"changes": f.diff(), "summary": map[string]any{}, "toVersion": "v1"})
	case r.Method == http.MethodPost && r.URL.Path == "/environments/"+fakeLoginEnv+"/apply":
		f.apply(w, body)
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
		w.WriteHeader(http.StatusNotImplemented)
	}
}

func (f *fakeIdentityPlatform) apply(w http.ResponseWriter, body map[string]any) {
	if f.busy > 0 {
		f.busy--
		writeJSON(w, http.StatusConflict, map[string]any{"code": gatewayApplyInProgress})
		return
	}
	pending := map[string]string{}
	for _, change := range f.diff() {
		if change.pending() {
			pending[change.Key] = change.Change
		}
	}
	var selection []string
	for _, key := range body["selection"].([]any) {
		selection = append(selection, key.(string))
		if pending[key.(string)] == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"code": "GTW-1025", "message": key.(string) + " holds no change"})
			return
		}
	}
	roleKey := "role/" + fakeAdminRoleID
	for _, key := range selection {
		id := strings.TrimPrefix(key, "user/")
		if pending[key] == "deleted" && f.dpAssigned[id] && !slices.Contains(selection, roleKey) {
			writeJSON(w, http.StatusConflict, map[string]any{"code": "GTW-1033", "message": key + " is needed by " + roleKey})
			return
		}
	}
	f.applies = append(f.applies, selection)
	var results []map[string]any
	failed := 0
	fail := func(kind, id, operation, code string) {
		failed++
		results = append(results, map[string]any{"resourceType": kind, "resourceId": id, "operation": operation, "status": "failed", "code": code})
	}
	for _, key := range selection {
		if id, ok := strings.CutPrefix(key, "user/"); ok && pending[key] == "added" {
			if slices.Contains(slices.Collect(maps.Values(f.dpUsers)), f.cpUsers[id]) {
				fail("user", id, "create", "USR-1014")
				continue
			}
			f.dpUsers[id] = f.cpUsers[id]
		}
	}
	if slices.Contains(selection, roleKey) {
		f.dpHasRole = true
		f.dpAssigned = map[string]bool{}
		for id := range f.cpAssigned {
			if _, ok := f.dpUsers[id]; ok {
				f.dpAssigned[id] = true
			} else if !slices.Contains(selection, "user/"+id) || pending["user/"+id] != "deleted" {
				fail("role", fakeAdminRoleID, "update", "ROL-1007")
			}
		}
	}
	for _, key := range selection {
		if pending[key] == "deleted" {
			delete(f.dpUsers, strings.TrimPrefix(key, "user/"))
		}
	}
	if f.failItem {
		f.failItem = false
		fail("user", "x", "update", "USR-1999")
	}
	writeJSON(w, http.StatusOK, map[string]any{"recorded": true,
		"import": map[string]any{"summary": map[string]any{"failed": failed}, "results": results}})
}

func TestEnsurePortalAdminFirstRunCreatesAndDeploysTheAdministrator(t *testing.T) {
	fake := newFakeIdentityPlatform(t)
	fake.dpHasRole = false

	admin, err := ensurePortalAdmin(context.Background(), fake.platform(), fakeLoginEnv, slog.Default())
	require.NoError(t, err)

	require.Equal(t, portalAdminUsername, admin.username)
	require.NotEmpty(t, admin.password)
	require.Equal(t, [][]string{{"user/user-1", "role/" + fakeAdminRoleID}}, fake.applies, "one deploy of the user and the role")
	require.Equal(t, map[string]string{"user-1": portalAdminUsername}, fake.dpUsers)
	require.Equal(t, map[string]bool{"user-1": true}, fake.dpAssigned, "the Data Plane gives the administrator the role")
}

func TestEnsurePortalAdminRemovesThePreviousAdministratorBeforeDeployingTheNewOne(t *testing.T) {
	fake := newFakeIdentityPlatform(t)
	fake.holdAdmin("user-old", true)
	fake.dpUsers["user-other"] = "someone-else"

	first, err := ensurePortalAdmin(context.Background(), fake.platform(), fakeLoginEnv, slog.Default())
	require.NoError(t, err)
	require.Equal(t, [][]string{
		{"user/user-old", "role/" + fakeAdminRoleID},
		{"user/user-1", "role/" + fakeAdminRoleID},
	}, fake.applies, "the removal goes with the role, before the new administrator")
	require.Equal(t, map[string]bool{"user-1": true}, fake.dpAssigned)
	require.Equal(t, map[string]string{"user-1": portalAdminUsername, "user-other": "someone-else"}, fake.dpUsers,
		"only the administrator is replaced")

	second, err := ensurePortalAdmin(context.Background(), fake.platform(), fakeLoginEnv, slog.Default())
	require.NoError(t, err)
	require.NotEqual(t, first.password, second.password, "every run makes a new password")
	require.Equal(t, map[string]string{"user-2": portalAdminUsername, "user-other": "someone-else"}, fake.dpUsers)
	require.Equal(t, map[string]bool{"user-2": true}, fake.dpAssigned)
}

func TestEnsurePortalAdminDeploysNoRemovalOfAnAdministratorThatNeverReachedTheDataPlane(t *testing.T) {
	fake := newFakeIdentityPlatform(t)
	fake.holdAdmin("user-old", false)

	_, err := ensurePortalAdmin(context.Background(), fake.platform(), fakeLoginEnv, slog.Default())
	require.NoError(t, err)
	require.Equal(t, [][]string{{"user/user-1", "role/" + fakeAdminRoleID}}, fake.applies)
	require.NotContains(t, fake.cpUsers, "user-old")
}

func TestEnsurePortalAdminRemovesAnAdministratorAnEarlierRunLeftOnTheDataPlane(t *testing.T) {
	fake := newFakeIdentityPlatform(t)
	fake.holdAdmin("user-old", true)
	delete(fake.cpUsers, "user-old")
	delete(fake.cpAssigned, "user-old")

	_, err := ensurePortalAdmin(context.Background(), fake.platform(), fakeLoginEnv, slog.Default())
	require.NoError(t, err)
	require.Equal(t, [][]string{
		{"user/user-old", "role/" + fakeAdminRoleID},
		{"user/user-1", "role/" + fakeAdminRoleID},
	}, fake.applies, "the leftover's removal goes first, or the new username would be refused")
	require.Equal(t, map[string]string{"user-1": portalAdminUsername}, fake.dpUsers)
}

func TestEnsurePortalAdminWaitsForADeployInProgress(t *testing.T) {
	fake := newFakeIdentityPlatform(t)
	fake.busy = 2

	_, err := ensurePortalAdmin(context.Background(), fake.platform(), fakeLoginEnv, slog.Default())
	require.NoError(t, err)
	require.Len(t, fake.applies, 1)
	require.Contains(t, fake.dpUsers, "user-1")
}

func TestEnsurePortalAdminFailsWhenTheDeployReportsAFailedItem(t *testing.T) {
	fake := newFakeIdentityPlatform(t)
	fake.failItem = true

	_, err := ensurePortalAdmin(context.Background(), fake.platform(), fakeLoginEnv, slog.Default())
	require.ErrorContains(t, err, "1 item(s) failed")
	require.ErrorContains(t, err, "USR-1999")
}

func TestEnsurePortalAdminNeedsTheEnvironmentPortalUsersSignInOn(t *testing.T) {
	fake := newFakeIdentityPlatform(t)
	_, err := ensurePortalAdmin(context.Background(), fake.platform(), " ", slog.Default())
	require.ErrorContains(t, err, "names no environment")
	require.Empty(t, fake.applies)
}

func TestIdentityPlatformFromEnvNeedsTheTokenAndAnHTTPSURL(t *testing.T) {
	t.Setenv(cloudLocalDataPlaneEnv, "")
	client := httpx.NewClient(httpx.Options{})

	t.Setenv(cloudIAMAccessTokenEnv, "")
	t.Setenv(cloudIAMAPIURLEnv, "https://api.example/iam/v1")
	_, err := identityPlatformFromEnv(client)
	require.ErrorContains(t, err, cloudIAMAccessTokenEnv)

	t.Setenv(cloudIAMAccessTokenEnv, "token")
	t.Setenv(cloudIAMAPIURLEnv, "")
	_, err = identityPlatformFromEnv(client)
	require.ErrorContains(t, err, cloudIAMAPIURLEnv)

	t.Setenv(cloudIAMAPIURLEnv, "http://api.example/iam/v1")
	_, err = identityPlatformFromEnv(client)
	require.ErrorContains(t, err, "does not use https")

	t.Setenv(cloudIAMAPIURLEnv, " https://api.example/iam/v1/ ")
	platform, err := identityPlatformFromEnv(client)
	require.NoError(t, err)
	require.Equal(t, "https://api.example/iam/v1", platform.base)
}

// fakePortalAdminAPI is a portal's REST API as its administrator sees it: plans and API listings,
// deleted only with the session's CSRF token. A plan or listing in use is refused.
type fakePortalAdminAPI struct {
	t      *testing.T
	server *httptest.Server

	mu          sync.Mutex
	plans       []string
	listings    []string
	subscribers []string
	// names are the display names of subscribers, by id.
	names map[string]string
	inUse map[string]bool
	// created is when a plan was made; a plan not named here is two hours old.
	created map[string]time.Time
	// sessionEnded makes every request answer as a portal that no longer takes the session, and
	// endSessionAfter ends it after that many removals.
	sessionEnded    bool
	endSessionAfter int
	lists           int
}

func newFakePortalAdminAPI(t *testing.T, plans, listings []string) *fakePortalAdminAPI {
	t.Helper()
	f := &fakePortalAdminAPI{t: t, plans: plans, listings: listings, inUse: map[string]bool{}, created: map[string]time.Time{}, names: map[string]string{}}
	f.server = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakePortalAdminAPI) browser(t *testing.T) *portalBrowser {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(f.server.Certificate())
	client := httpx.NewClient(httpx.Options{Timeout: 5 * time.Second, TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}})
	portal, err := url.Parse(f.server.URL)
	require.NoError(t, err)
	browser, err := newPortalBrowser(client, portal)
	require.NoError(t, err)
	browser.jar.SetCookies(portal, []*http.Cookie{{Name: portalCSRFCookie, Value: "csrf-1", Path: "/"}})
	return browser
}

func (f *fakePortalAdminAPI) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sessionEnded {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	collection := map[string]*[]string{portalAPIBasePath + "/subscription-plans": &f.plans, portalAPIBasePath + "/apis": &f.listings,
		portalAPIBasePath + "/webhook-subscribers": &f.subscribers}
	switch {
	case r.Method == http.MethodGet && collection[r.URL.Path] != nil:
		f.lists++
		items := *collection[r.URL.Path]
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		require.LessOrEqual(f.t, limit, 50)
		end := min(offset+limit, len(items))
		var page []map[string]any
		for _, id := range items[min(offset, end):end] {
			created, ok := f.created[id]
			if !ok {
				created = time.Now().Add(-2 * time.Hour)
			}
			page = append(page, map[string]any{"id": id, "displayName": f.names[id], "createdAt": created.UTC().Format(time.RFC3339Nano)})
		}
		writeJSON(w, http.StatusOK, map[string]any{"list": page, "count": len(page),
			"pagination": map[string]any{"total": len(items), "limit": limit, "offset": offset}})
	case r.Method == http.MethodDelete:
		if r.Header.Get(portalCSRFHeader) != "csrf-1" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		dir, id := r.URL.Path[:strings.LastIndex(r.URL.Path, "/")], r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		items := collection[dir]
		switch {
		case items == nil:
			f.t.Errorf("unexpected delete %s", r.URL.Path)
			w.WriteHeader(http.StatusNotImplemented)
		case f.inUse[id]:
			w.WriteHeader(http.StatusConflict)
		case !slices.Contains(*items, id):
			w.WriteHeader(http.StatusNotFound)
		default:
			*items = slices.DeleteFunc(*items, func(item string) bool { return item == id })
			w.WriteHeader(http.StatusNoContent)
			if f.endSessionAfter > 0 {
				f.endSessionAfter--
				f.sessionEnded = f.endSessionAfter == 0
			}
		}
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotImplemented)
	}
}

func TestSweepPortalRemovesTheLeftoversOfEveryRunAndNothingElse(t *testing.T) {
	plans := []string{"AsyncUnlimited", "Bronze", "Gold"}
	for run, suffix := range []string{"abcde234", "zzzzz222"} {
		for n := range 30 + run {
			plans = append(plans, fmt.Sprintf("syn-plan-%s-%d", suffix, n))
		}
	}
	plans = append(plans, "syn-plan-qqqqq333-0", "syn-plan-ownrun12-0")
	listings := []string{"weather-api", "syn-api-abcde234-1", "syn-api-zzzzz222-2", "syn-graphql-zzzzz222-3"}
	fake := newFakePortalAdminAPI(t, plans, listings)
	fake.subscribers = []string{"partner-hook", "syn-webhook-subscribers-abcde234-1", "a1b2-uuid", "c3d4-uuid", "syn-webhook-subscribers-qqqqq333-2",
		"syn-webhook-subscribers-partner", "syn-webhook-subscribers-abcde234-1-copy", "syn-webhook-subscribers-ABCDE234-1"}
	fake.names["a1b2-uuid"] = "syn-handle-abcde234-3"
	fake.names["c3d4-uuid"] = "Partner hook"
	fake.created["syn-webhook-subscribers-qqqqq333-2"] = time.Now().Add(-5 * time.Minute)
	fake.inUse["syn-plan-zzzzz222-7"] = true
	fake.created["syn-plan-qqqqq333-0"] = time.Now().Add(-5 * time.Minute)
	fake.created["syn-plan-ownrun12-0"] = time.Now().Add(-time.Minute)
	held := func(_ context.Context, id string) (bool, error) {
		return id == "syn-api-abcde234-1", nil
	}
	scope := sweepScope{ownedByRun: func(id string) bool { return strings.Contains(id, "ownrun12") }, now: time.Now()}

	sweep, err := sweepPortal(context.Background(), fake.browser(t), held, scope)
	require.NoError(t, err)

	require.Equal(t, []string{"AsyncUnlimited", "Bronze", "Gold", "syn-plan-zzzzz222-7", "syn-plan-qqqqq333-0"}, fake.plans,
		"every run's old synthetic plans and this run's go, across pages; the portal's own plans, one in use and another run's recent one stay")
	require.Equal(t, []string{"weather-api", "syn-api-abcde234-1"}, fake.listings,
		"only synthetic listings the platform no longer holds go")
	require.Equal(t, []string{"partner-hook", "a1b2-uuid", "c3d4-uuid", "syn-webhook-subscribers-qqqqq333-2",
		"syn-webhook-subscribers-partner", "syn-webhook-subscribers-abcde234-1-copy", "syn-webhook-subscribers-ABCDE234-1"}, fake.subscribers,
		"old subscribers the suite created go, by the whole id it generated; one that only has a synthetic-looking name or an id that only starts like one, the portal's own and another run's recent one stay")
	require.Len(t, sweep.removed, 60+1+2+1)
	require.Contains(t, sweep.removed, "api/syn-graphql-zzzzz222-3")
	require.Contains(t, sweep.removed, "subscription-plan/syn-plan-ownrun12-0", "this run's plan goes however recent")
	require.Equal(t, []string{"subscription-plan/syn-plan-zzzzz222-7"}, sweep.inUse)
	require.Equal(t, []string{"subscription-plan/syn-plan-qqqqq333-0", "webhook-subscriber/syn-webhook-subscribers-qqqqq333-2"}, sweep.recent,
		"another run may still use them")
	require.Empty(t, sweep.failed)
	require.Equal(t, "removed 64, kept 1 in use and 2 recent, 0 failed", sweep.String())
}

func TestSweepPortalRecordsWhatThePlatformCannotTellAndCarriesOn(t *testing.T) {
	fake := newFakePortalAdminAPI(t, []string{"syn-plan-abcde234-1"}, []string{"syn-api-abcde234-1"})
	held := func(context.Context, string) (bool, error) { return false, errors.New("platform unreachable") }

	sweep, err := sweepPortal(context.Background(), fake.browser(t), held, sweepScope{now: time.Now()})
	require.NoError(t, err)
	require.Equal(t, []string{"api/syn-api-abcde234-1: platform unreachable"}, sweep.failed)
	require.Equal(t, []string{"syn-api-abcde234-1"}, fake.listings, "a listing whose API cannot be checked stays")
	require.Equal(t, []string{"subscription-plan/syn-plan-abcde234-1"}, sweep.removed)
}

func TestSweepPortalStopsWhenThePortalNoLongerTakesTheSession(t *testing.T) {
	fake := newFakePortalAdminAPI(t, []string{"syn-plan-abcde234-1"}, nil)
	fake.sessionEnded = true

	_, err := sweepPortal(context.Background(), fake.browser(t), func(context.Context, string) (bool, error) { return false, nil }, sweepScope{now: time.Now()})
	require.ErrorIs(t, err, errPortalSessionEnded)
}

func TestSweepPortalKeepsWhatItRemovedWhenTheSessionEndsAndTheAdministratorCannotSignInAgain(t *testing.T) {
	fake := newFakePortalAdminAPI(t, []string{"syn-plan-abcde234-1", "syn-plan-abcde234-2"}, nil)
	fake.endSessionAfter = 1
	browser := fake.browser(t)
	starter, err := NewStarter()
	require.NoError(t, err)
	starter.admin = portalAdminState{browser: browser, portal: browser.portal,
		admin: portalAdmin{username: portalAdminUsername, password: "Pw9!"}}

	removed, err := starter.SweepPortal(context.Background(), nil)
	require.ErrorContains(t, err, "signing the portal administrator in again")
	require.Equal(t, []string{"subscription-plan/syn-plan-abcde234-1"}, removed, "what the first attempt removed is reported")
	require.Len(t, starter.admin.sweeps, 1)
	require.Equal(t, removed, starter.admin.sweeps[0].removed)
}

func TestPortalSweepMergeAddsAnotherAttemptsFindings(t *testing.T) {
	first := portalSweep{removed: []string{"a"}, inUse: []string{"b"}}
	merged := first.merge(portalSweep{removed: []string{"c"}, recent: []string{"d"}, failed: []string{"e"}})
	require.Equal(t, portalSweep{removed: []string{"a", "c"}, inUse: []string{"b"}, recent: []string{"d"}, failed: []string{"e"}}, merged)
}

func TestSignInAsSignsAPortalUserInAndReportsARefusal(t *testing.T) {
	site := newFakePortalSite(t)
	site.users[portalAdminUsername] = "Right-Pw9!"
	portal, err := url.Parse(site.portal.URL)
	require.NoError(t, err)

	browser, err := signInAs(context.Background(), site.client(), portal, portalAdminUsername, "Right-Pw9!")
	require.NoError(t, err)
	api, err := portal.Parse(portalAPIBasePath)
	require.NoError(t, err)
	token := browser.cookie(api, portalCSRFCookie)
	require.NotEmpty(t, token)
	require.NotEqual(t, "csrf-anonymous", token, "the browser holds the signed-in session's CSRF token")

	_, err = signInAs(context.Background(), site.client(), portal, portalAdminUsername, "Wrong-Pw9!")
	require.ErrorContains(t, err, "refused the sign-in of "+portalAdminUsername)
}

func TestCheckPortalAdminSkipsWithoutATokenAndFailsWithOne(t *testing.T) {
	starter, err := NewStarter()
	require.NoError(t, err)
	require.ErrorContains(t, starter.checkPortalAdmin(), "was not prepared")

	t.Setenv(cloudIAMAccessTokenEnv, "")
	t.Setenv(cloudIAMAccessTokenFileEnv, "")
	starter.admin.unavailable = errors.New("environment variable CLOUD_IAM_ACCESS_TOKEN is required")
	require.ErrorIs(t, starter.checkPortalAdmin(), errUnavailable, "without a token the scenarios are skipped")

	t.Setenv(cloudIAMAccessTokenFileEnv, "/tmp/iam-token")
	err = starter.checkPortalAdmin()
	require.ErrorContains(t, err, "making the portal administrator")
	require.NotErrorIs(t, err, errUnavailable, "with a token, a failure fails the run")

	starter.admin = portalAdminState{browser: &portalBrowser{}, admin: portalAdmin{username: portalAdminUsername, password: "Pw9!"}}
	require.NoError(t, starter.checkPortalAdmin())
}

func TestScenariosStayOnThePortalTheStarterPrepared(t *testing.T) {
	starter, err := NewStarter()
	require.NoError(t, err)
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	require.ErrorContains(t, starter.handPreparedPortal(ctx), "no portal was kept")
	starter.portal = portalOutcome{ID: "suite"}
	require.NoError(t, starter.handPreparedPortal(ctx))
	require.Equal(t, "suite", optionalValue(ctx, keyPreparedPortalID))

	t.Setenv(cloudAPIPortalPinEnv, "")
	portals := []map[string]any{
		{"id": "suite", "status": portalStatusDeleting, "url": "https://suite.example.test"},
		{"id": "other", "status": "active", "url": "https://other.example.test"},
	}
	steps, stepsCtx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"list": portals})
	})
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	local.Set(keyPreparedPortalID, "suite")
	require.ErrorContains(t, steps.findActiveAPIPortal(stepsCtx), `"suite", which is being deleted`,
		"the prepared portal left the active state, so the step fails rather than choose the other one")
	require.Empty(t, optionalValue(stepsCtx, keyAPIPortalID))
	portals[0]["status"] = "active"
	require.NoError(t, steps.findActiveAPIPortal(stepsCtx))
	require.Equal(t, "suite", optionalValue(stepsCtx, keyAPIPortalID))
	require.Equal(t, "https://suite.example.test", optionalValue(stepsCtx, keyAPIPortalURL))
}

func TestHandPortalAdminGivesTheScenarioTheAdministrator(t *testing.T) {
	starter, err := NewStarter()
	require.NoError(t, err)
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	require.ErrorContains(t, starter.handPortalAdmin(ctx), "no administrator was kept")
	starter.admin.admin = portalAdmin{username: portalAdminUsername, password: "Pw9!"}
	require.NoError(t, starter.handPortalAdmin(ctx))
	username, password, err := portalAdminCredentials(ctx)
	require.NoError(t, err)
	require.Equal(t, portalAdminUsername, username)
	require.Equal(t, "Pw9!", password)
}

func TestPortalAdminSignsInSendsAndCreatesWhatCleanupRemoves(t *testing.T) {
	site := newFakePortalSite(t)
	site.users[portalAdminUsername] = "Right-Pw9!"
	steps, ctx := signInSteps(t, site)
	registry, err := cleanup.Of(ctx)
	require.NoError(t, err)
	require.NoError(t, registry.RegisterDeleter(kindPortalAdminResource, portalAdminResourceDeleter(steps.portalAdminSignIn)))

	require.ErrorContains(t, steps.signInPortalAdmin(ctx), "no portal administrator")
	require.ErrorContains(t, steps.portalActorSends(ctx, "portal administrator", http.MethodGet, "/views/x"), "has not signed in")
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminUsername, portalAdminUsername))
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminPassword, "Right-Pw9!"))
	require.NoError(t, steps.signInPortalAdmin(ctx))

	require.NoError(t, steps.portalActorSends(ctx, "portal administrator", http.MethodGet, "/views/missing"))
	require.Equal(t, http.StatusNotFound, publishedStatusOf(t, ctx), "any answer is published")

	require.NoError(t, steps.portalAdminCreates(ctx, "/views", "viewId", valuesTable(t,
		[]string{"displayName", "View ${CTX:viewId}"}, []string{"labels", `["a"]`})))
	id := optionalValue(ctx, "viewId")
	require.True(t, strings.HasPrefix(id, "syn-views"), id)
	require.Equal(t, map[string]any{"id": id, "displayName": "View " + id, "labels": []any{"a"}}, site.consumer.resources["views/"+id])
	require.NoError(t, steps.portalActorSends(ctx, "portal administrator", http.MethodGet, "/views/${CTX:viewId}"))
	require.Equal(t, http.StatusOK, publishedStatusOf(t, ctx))
	site.consumer.resources["views/deleted-here"] = map[string]any{"id": "deleted-here"}
	require.NoError(t, steps.registerPortalResource(ctx, "/views/deleted-here"))
	require.NoError(t, steps.portalActorSends(ctx, "portal administrator", http.MethodDelete, "/views/missing"))
	require.Contains(t, pendingOf(registry, kindPortalAdminResource), "/views/deleted-here", "a failed delete leaves the rest registered")
	require.NoError(t, steps.portalActorSends(ctx, "portal administrator", http.MethodDelete, "/views/deleted-here"))
	require.NotContains(t, pendingOf(registry, kindPortalAdminResource), "/views/deleted-here", "what the scenario deleted is not deleted again")

	require.ErrorContains(t, steps.portalAdminCreates(ctx, "/labels", "labelId", valuesTable(t, []string{"refuse", "true"})), "refused")
	require.ErrorContains(t, steps.portalAdminCreates(ctx, "/labels", "labelId", valuesTable(t, []string{"id", "explicit-id"})),
		"gets the generated id", "a table cannot name another id than the one registered for cleanup")
	refused := optionalValue(ctx, "labelId")
	pending := pendingOf(registry, kindPortalAdminResource)
	require.Equal(t, []string{"/views/" + id}, pending, "a refused create leaves nothing registered")
	require.NotContains(t, pending, "/labels/"+refused)
	for _, bad := range []string{"", "/", "/views/x"} {
		require.ErrorContains(t, steps.portalAdminCreates(ctx, bad, "k", valuesTable(t, []string{"a", "b"})), "a resource is created in a collection", bad)
	}

	require.NoError(t, steps.generatePortalHandle(ctx, "renamed"))
	renamed := optionalValue(ctx, "renamed")
	require.True(t, strings.HasPrefix(renamed, "syn-handle"), renamed)
	site.consumer.resources["views/"+renamed] = map[string]any{"id": renamed}
	require.NoError(t, steps.registerPortalResource(ctx, "/views/${CTX:renamed}"))
	require.NoError(t, steps.registerPortalResource(ctx, "/views/${CTX:renamed}"), "registering twice is harmless")
	for _, bad := range []string{"/views", "views/", "/views/a/b"} {
		require.ErrorContains(t, steps.registerPortalResource(ctx, bad), "is named", bad)
	}
	require.ErrorContains(t, steps.portalActorSends(ctx, "consumer", http.MethodGet, "/views"), "opened no managed API Portal")
	require.NoError(t, steps.signUpConsumer(ctx))
	require.NoError(t, steps.portalActorSendsWith(ctx, "consumer", http.MethodPost, "/views", valuesTable(t, []string{"id", "by-consumer"})))
	require.Equal(t, http.StatusCreated, publishedStatusOf(t, ctx), "the consumer sends with its own session")
	delete(site.consumer.resources, "views/by-consumer")
	require.NoError(t, registry.Sweep(ctx))
	require.Empty(t, site.consumer.resources, "cleanup deletes what the administrator created")
	require.NoError(t, registry.Register(cleanup.Resource{Kind: kindPortalAdminResource, ID: "/views/gone", Actor: portalAdminActor}))
	require.NoError(t, registry.Sweep(ctx), "a resource already gone is deleted")
}

func TestPortalAdminCleanupSignsTheAdministratorInAgainWhenTheSessionEnded(t *testing.T) {
	site := newFakePortalSite(t)
	site.users[portalAdminUsername] = "Right-Pw9!"
	steps, ctx := signInSteps(t, site)
	registry, err := cleanup.Of(ctx)
	require.NoError(t, err)
	require.NoError(t, registry.RegisterDeleter(kindPortalAdminResource, portalAdminResourceDeleter(steps.portalAdminSignIn)))
	require.NoError(t, registry.RegisterDeleter(kindPortalAdminNamed, portalAdminNamedDeleter(steps.portalAdminSignIn)))
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminUsername, portalAdminUsername))
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminPassword, "Right-Pw9!"))
	require.NoError(t, steps.signInPortalAdmin(ctx))
	require.NoError(t, steps.portalAdminCreates(ctx, "/views", "viewId", valuesTable(t, []string{"displayName", "By id"})))
	site.consumer.resources["labels/named-1"] = map[string]any{"id": "named-1", "displayName": "Named label"}
	require.NoError(t, steps.registerNamedPortalResources(ctx, "/labels", "Named label"))
	for session := range site.sessions {
		delete(site.sessions, session)
	}

	require.NoError(t, registry.Sweep(ctx), "an ended session is replaced, not a cleanup failure")
	require.Empty(t, site.consumer.resources, "both the resource by id and the one by name are deleted")
}

func TestPortalAdminCleanupSignsTheAdministratorInAgainAfterASignOut(t *testing.T) {
	site := newFakePortalSite(t)
	site.users[portalAdminUsername] = "Right-Pw9!"
	steps, ctx := signInSteps(t, site)
	registry, err := cleanup.Of(ctx)
	require.NoError(t, err)
	require.NoError(t, registry.RegisterDeleter(kindPortalAdminResource, portalAdminResourceDeleter(steps.portalAdminSignIn)))
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminUsername, portalAdminUsername))
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminPassword, "Right-Pw9!"))
	require.NoError(t, steps.signInPortalAdmin(ctx))
	require.NoError(t, steps.portalAdminCreates(ctx, "/views", "viewId", valuesTable(t, []string{"displayName", "By id"})))
	browser, err := portalAdminBrowser(ctx)
	require.NoError(t, err)
	browser.jar, err = cookiejar.New(nil)
	require.NoError(t, err)
	_, err = browser.apiRequest(ctx, http.MethodDelete, "/views/x", nil)
	require.ErrorIs(t, err, errNoConsumerSession, "a browser without a CSRF token refuses to send a write")

	require.NoError(t, registry.Sweep(ctx), "a signed-out browser is replaced, not a cleanup failure")
	require.Empty(t, site.consumer.resources)
}

func TestPortalIdentityProviderURLIsTheOneTheAdministratorSignedInThrough(t *testing.T) {
	site := newFakePortalSite(t)
	site.users[portalAdminUsername] = "Right-Pw9!"
	steps, ctx := signInSteps(t, site)
	require.ErrorContains(t, steps.keepPortalIdentityProviderURL(ctx, "idp"), "has not signed in")
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminUsername, portalAdminUsername))
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminPassword, "Right-Pw9!"))
	require.NoError(t, steps.signInPortalAdmin(ctx))
	require.NoError(t, steps.keepPortalIdentityProviderURL(ctx, "idp"))
	require.Equal(t, site.idp.URL+fakeIdentityPrefix, optionalValue(ctx, "idp"))
}

func TestPortalListingItemIsCheckedForASecretOnItsOwnPage(t *testing.T) {
	site := newFakePortalSite(t)
	site.users[portalAdminUsername] = "Right-Pw9!"
	steps, ctx := signInSteps(t, site)
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminUsername, portalAdminUsername))
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminPassword, "Right-Pw9!"))
	require.NoError(t, steps.signInPortalAdmin(ctx))
	site.consumer.resources = map[string]map[string]any{}
	for i := range listPageSize {
		id := fmt.Sprintf("label-%03d", i)
		site.consumer.resources["labels/"+id] = map[string]any{"id": id}
	}
	// The item falls on the second page, past what a first-page read sees.
	last := fmt.Sprintf("label-%03d", listPageSize)
	site.consumer.resources["labels/"+last] = map[string]any{"id": last, "hasSecret": true}
	require.NoError(t, steps.assertPortalListingItemHides(ctx, "portal administrator", "/labels", last, "secret", "s3cret-value"))

	site.consumer.resources["labels/"+last] = map[string]any{"id": last, "secret": "x"}
	require.ErrorContains(t, steps.assertPortalListingItemHides(ctx, "portal administrator", "/labels", last, "secret", "s3cret-value"), "reports secret")
	site.consumer.resources["labels/"+last] = map[string]any{"id": last, "note": "holds s3cret-value"}
	err := steps.assertPortalListingItemHides(ctx, "portal administrator", "/labels", last, "secret", "s3cret-value")
	require.ErrorContains(t, err, "holds the hidden value")
	require.NotContains(t, err.Error(), "s3cret-value", "a failure never quotes the value")
	require.ErrorContains(t, steps.assertPortalListingItemHides(ctx, "portal administrator", "/labels", "label-missing", "secret", "s3cret-value"),
		"has no item with id")

	// The item's fields are checked on the page it falls on too.
	site.consumer.resources["labels/"+last] = map[string]any{"id": last, "type": "provision", "enabled": true}
	require.NoError(t, steps.assertPortalListingItemReports(ctx, "portal administrator", "/labels", last,
		valuesTable(t, []string{"type", "provision"}, []string{"enabled", "true"})))
	require.ErrorContains(t, steps.assertPortalListingItemReports(ctx, "portal administrator", "/labels", last,
		valuesTable(t, []string{"type", "discover"})), "type is provision, want discover")
	require.ErrorContains(t, steps.assertPortalListingItemReports(ctx, "portal administrator", "/labels", "label-missing",
		valuesTable(t, []string{"type", "provision"})), "has no item with id")
}

func TestPortalListingIsCheckedOnEveryPage(t *testing.T) {
	site := newFakePortalSite(t)
	site.users[portalAdminUsername] = "Right-Pw9!"
	steps, ctx := signInSteps(t, site)
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminUsername, portalAdminUsername))
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminPassword, "Right-Pw9!"))
	require.NoError(t, steps.signInPortalAdmin(ctx))
	site.consumer.resources = map[string]map[string]any{}
	for i := range listPageSize + 1 {
		id := fmt.Sprintf("label-%03d", i)
		site.consumer.resources["labels/"+id] = map[string]any{"id": id}
	}
	last := fmt.Sprintf("label-%03d", listPageSize)
	require.NoError(t, tcontext.Set(ctx, "labelId", last))
	require.NoError(t, steps.assertPortalListing(ctx, "portal administrator", "/labels", "contain", "", "${CTX:labelId}"))
	require.NoError(t, steps.assertPortalListing(ctx, "portal administrator", "labels/", "not contain", "", "label-missing"))
	require.ErrorContains(t, steps.assertPortalListing(ctx, "portal administrator", "/labels", "contain", "", "label-missing"), "should contain")
	require.ErrorContains(t, steps.assertPortalListing(ctx, "portal administrator", "/labels", "not contain", "", last), "should not contain")
	require.ErrorContains(t, steps.assertPortalListing(ctx, "portal administrator", "/labels?limit=1", "contain", "", "x"), "a listing is a path")
	site.consumer.resources["labels/zzz"] = map[string]any{"id": "zzz", "displayName": "Named Label"}
	require.NoError(t, steps.assertPortalListing(ctx, "portal administrator", "/labels", "contain", "an item named ", "Named Label"))
	require.NoError(t, steps.assertPortalListing(ctx, "portal administrator", "/labels", "not contain", "an item named ", "zzz"),
		"a name is matched against display names only")
}

func TestStarterRunsWithoutAPortalAdministratorAndSaysWhy(t *testing.T) {
	for name, c := range map[string]struct {
		setup func(t *testing.T)
		// prepareFails says whether asking for the administrator alone fails: a run with no
		// Identity Platform token skips it, while one that has a token and cannot make it fails.
		prepareFails bool
	}{
		"no Identity Platform token": {setup: func(t *testing.T) {
			t.Setenv(cloudIAMAccessTokenEnv, "")
			t.Setenv(cloudIAMAccessTokenFileEnv, "")
		}},
		"the portal reports no URL": {setup: func(t *testing.T) {
			t.Setenv(cloudIAMAccessTokenFileEnv, "")
			fake := newFakeIdentityPlatform(t)
			t.Setenv(cloudIAMAccessTokenEnv, fakeIdentityToken)
			t.Setenv(cloudIAMAPIURLEnv, fake.server.URL)
		}, prepareFails: true},
	} {
		t.Run(name, func(t *testing.T) {
			c.setup(t)
			platform := &starterPlatform{}
			starter := starterAgainst(t, platform)

			require.NoError(t, starter.checkScenario(context.Background(), "a publishing scenario", []precondition{preAPIPortal}),
				"the scenario runs")
			require.NoError(t, starter.Failures(), "the run does not fail for it")
			require.Contains(t, strings.Join(starter.Report(), "\n"), "the portal administrator was not made")

			named := starterAgainst(t, &starterPlatform{})
			// Asked for alone, the administrator first prepares the portal it is made on, so the
			// outcome is the administrator's own, never that the portal was not prepared.
			err := named.Prepare(context.Background(), []string{string(prePortalAdmin)})
			if c.prepareFails {
				require.ErrorContains(t, err, "making the portal administrator")
				require.NotContains(t, err.Error(), "was not prepared")
			} else {
				require.NoError(t, err, "with no token the administrator is skipped, not failed")
			}
			require.NotContains(t, strings.Join(named.Report(), "\n"), "was not prepared")
			require.Contains(t, strings.Join(named.Report(), "\n"), "the portal administrator was not made")

			swept, err := starter.SweepPortal(context.Background(), nil)
			require.NoError(t, err)
			require.Empty(t, swept)
		})
	}
}

func TestTryUpdateAPILeavesTheRefusalAndKeepsTheStoredDefinition(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	t.Setenv(backendEnv, "https://backend.example.test/")
	var sent map[string]any
	putStatus := http.StatusBadRequest
	held := map[string]any{"id": "api-1", "upstream": map[string]any{"main": map[string]any{"url": "https://backend.example.test"}}}
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/rest-apis/api-1":
			if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&sent)) {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if putStatus != http.StatusOK {
				writeJSON(w, putStatus, map[string]any{"code": "DESTINATION_NOT_ALLOWED", "errors": []map[string]string{{"field": "upstream.main.url"}}})
				return
			}
			writeJSON(w, http.StatusOK, sent)
		case r.Method == http.MethodGet && r.URL.Path == "/rest-apis/api-1":
			writeJSON(w, http.StatusOK, held)
		default:
			writeJSON(w, http.StatusNotFound, map[string]string{"code": "NOT_FOUND"})
		}
	})
	local.Set(keyAPIID, "api-1")
	local.Set(keyAPIDefinition, `{"id":"api-1","upstream":{"main":{"url":"https://backend.example.test"}}}`)
	refused := valuesTable(t, []string{"upstreamUrl", "http://169.254.169.254/latest"})

	require.NoError(t, steps.tryUpdateAPI(ctx, refused), "a refusal is the answer under test, not a step failure")
	require.Equal(t, map[string]any{"main": map[string]any{"url": "http://169.254.169.254/latest"}}, sent["upstream"])
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusBadRequest))
	require.NoError(t, steps.assertCloudErrorField(ctx, "upstream.main.url"))
	stored, err := steps.storedDefinition(ctx, primaryAPI)
	require.NoError(t, err)
	require.Equal(t, "https://backend.example.test", stored["upstream"].(map[string]any)["main"].(map[string]any)["url"], "a refused update changes nothing")
	require.NoError(t, steps.assertUpstreamIsTheBackend(ctx, "testbench backend"))
	require.Error(t, steps.updateAPI(ctx, refused), "the plain update step still fails on a refusal")

	held["upstream"] = map[string]any{"main": map[string]any{"url": "http://169.254.169.254/latest"}}
	require.ErrorContains(t, steps.assertUpstreamIsTheBackend(ctx, "testbench backend"), "expected the main upstream")
	held["upstream"] = nil
	require.Error(t, steps.assertUpstreamIsTheBackend(ctx, "testbench backend"), "an API with no upstream")

	t.Setenv(echoBackendEnv, "https://echo.example.test")
	held["upstream"] = map[string]any{"main": map[string]any{"url": "https://echo.example.test/"}}
	require.NoError(t, steps.assertUpstreamIsTheBackend(ctx, "echo backend"))
	require.ErrorContains(t, steps.assertUpstreamIsTheBackend(ctx, "testbench backend"), "expected the main upstream")

	require.Error(t, steps.tryUpdateAPI(ctx, valuesTable(t, []string{"upstream", "https://elsewhere.example.test"})))
	_, err = httpx.Published(ctx)
	require.Error(t, err, "a request that is never sent leaves no earlier answer behind")

	putStatus = http.StatusOK
	require.NoError(t, steps.updateAPI(ctx, valuesTable(t, []string{"upstreamUrl", "https://echo.example.test"})))
	stored, err = steps.storedDefinition(ctx, primaryAPI)
	require.NoError(t, err)
	require.Equal(t, "https://echo.example.test", stored["upstream"].(map[string]any)["main"].(map[string]any)["url"])
}

func TestAssertCloudErrorField(t *testing.T) {
	steps, ctx, _, _ := cloudSteps(t, nil)
	require.Error(t, steps.assertCloudErrorField(ctx, "sdlUrl"), "no answer")

	publishedResponse(t, steps, ctx, http.StatusBadRequest, `{"code":"DESTINATION_NOT_ALLOWED","errors":[{"field":"sdlUrl"},{"field":"upstream.main.url"}]}`)
	require.NoError(t, steps.assertCloudErrorField(ctx, "sdlUrl"))
	require.ErrorContains(t, steps.assertCloudErrorField(ctx, "upstream.main.url"), "names \"sdlUrl\"", "only the first field error counts")

	for name, body := range map[string]string{
		"no field errors":    `{"code":"DESTINATION_NOT_ALLOWED"}`,
		"empty field errors": `{"code":"DESTINATION_NOT_ALLOWED","errors":[]}`,
		"not json":           `not json`,
	} {
		publishedResponse(t, steps, ctx, http.StatusBadRequest, body)
		require.ErrorContains(t, steps.assertCloudErrorField(ctx, "sdlUrl"), "names no field error", name)
	}
	publishedResponse(t, steps, ctx, http.StatusBadRequest, `{"errors":[{"message":"no field"}]}`)
	require.ErrorContains(t, steps.assertCloudErrorField(ctx, "sdlUrl"), `names ""`)
}

func TestValidateGraphQLSchemaWithSendsTheNamedSource(t *testing.T) {
	steps, ctx, local, stub := graphQLSteps(t)
	local.Set("echo", "https://echo.example.test")

	stub.validation = `{"resolved":false,"sdl":"","sdlErrors":[{"message":"Syntax Error"}]}`
	require.NoError(t, steps.validateGraphQLSchemaWith(ctx, valuesTable(t, []string{"schemaSource", "url"}, []string{"sdlUrl", "${CTX:echo}"})))
	require.Equal(t, map[string]any{"schemaSource": "url", "sdlUrl": "https://echo.example.test"}, stub.validated)
	require.NoError(t, steps.assertGraphQLValidation(ctx, "not resolved"))

	require.NoError(t, steps.validateGraphQLSchemaWith(ctx, valuesTable(t, []string{"schemaSource", "introspection"}, []string{"upstreamUrl", "http://169.254.169.254/graphql"})))
	require.Equal(t, map[string]any{"schemaSource": "introspection", "upstream": map[string]any{"main": map[string]any{"url": "http://169.254.169.254/graphql"}}}, stub.validated)
	// A fetched schema resolves as any schema: the scenario does not know the text the URL serves.
	publishedResponse(t, steps, ctx, http.StatusOK, `{"resolved":true,"sdl":"type Query { other: String }"}`)
	require.NoError(t, steps.assertGraphQLValidation(ctx, "resolved"))
	publishedResponse(t, steps, ctx, http.StatusOK, `{"resolved":true,"sdl":"  "}`)
	require.Error(t, steps.assertGraphQLValidation(ctx, "resolved"), "an empty schema")

	for name, table := range map[string]*godog.Table{
		"an unsupported value": valuesTable(t, []string{"schemaSource", "inline"}, []string{"sdl", "type Query { a: String }"}),
		"no schema source":     valuesTable(t, []string{"sdlUrl", "https://echo.example.test"}),
		"an unknown context":   valuesTable(t, []string{"schemaSource", "url"}, []string{"sdlUrl", "${CTX:missing}"}),
	} {
		stub.validated = nil
		require.Error(t, steps.validateGraphQLSchemaWith(ctx, table), name)
		require.Nil(t, stub.validated, name+": nothing is sent")
		_, err := httpx.Published(ctx)
		require.Error(t, err, name+": no earlier answer is left behind")
	}
}

// serviceAccountPlatform answers the service-account create, delete and token exchange routes, and
// records what it was sent. "{{name}}" in createBody is the display name the step sent.
type serviceAccountPlatform struct {
	createStatus int
	createBody   string
	created      map[string]any
	deleted      []string
	tokenStatus  int
	tokenBody    string
	tokenForm    url.Values
	tokenAuth    string
	// listSuffix, when set, makes the account list name the last created account with this suffix
	// on its id, as the platform does when the id its name gives is taken. The list also holds a
	// person's account with the same display name, since display names are not unique.
	listSuffix string
	// failSecondPage makes the account list report a second page and refuse it.
	failSecondPage bool
	// accounts are what GET /service-accounts/{id} answers, by id.
	accounts map[string]map[string]any
}

func (p *serviceAccountPlatform) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/service-accounts/token":
			assert.NoError(t, r.ParseForm())
			assert.Equal(t, formContentType, r.Header.Get("Content-Type"))
			p.tokenForm, p.tokenAuth = r.PostForm, r.Header.Get("Authorization")
			w.WriteHeader(p.tokenStatus)
			_, _ = w.Write([]byte(p.tokenBody))
		case r.Method == http.MethodPost && r.URL.Path == "/service-accounts":
			p.created = nil
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&p.created))
			name, _ := p.created["displayName"].(string)
			w.WriteHeader(p.createStatus)
			_, _ = w.Write([]byte(strings.ReplaceAll(p.createBody, "{{name}}", name)))
		case r.Method == http.MethodGet && r.URL.Path == "/service-accounts" && p.listSuffix != "":
			name, _ := p.created["displayName"].(string)
			page := []map[string]any{
				{"id": "someone-elses", "displayName": name, "description": "A person's account"},
				{"id": name + p.listSuffix, "displayName": name, "description": p.created["description"]},
			}
			if !p.failSecondPage {
				writeJSON(w, http.StatusOK, map[string]any{"list": page})
				return
			}
			if r.URL.Query().Get("offset") != "" {
				writeJSON(w, http.StatusBadRequest, map[string]string{"code": "BAD_REQUEST"})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"list": page,
				"pagination": map[string]int{"total": 5, "offset": 0, "limit": 2}})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/service-accounts/"):
			account, ok := p.accounts[strings.TrimPrefix(r.URL.Path, "/service-accounts/")]
			if !ok {
				writeJSON(w, http.StatusNotFound, map[string]string{"code": "NOT_FOUND"})
				return
			}
			writeJSON(w, http.StatusOK, account)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/service-accounts/"):
			p.deleted = append(p.deleted, strings.TrimPrefix(r.URL.Path, "/service-accounts/"))
			w.WriteHeader(http.StatusNoContent)
		default:
			writeJSON(w, http.StatusNotFound, map[string]string{"code": "NOT_FOUND"})
		}
	}
}

func serviceAccountSteps(t *testing.T) (*Steps, context.Context, *cleanup.Registry, *serviceAccountPlatform) {
	t.Helper()
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	platform := &serviceAccountPlatform{createStatus: http.StatusCreated, tokenStatus: http.StatusOK}
	steps, ctx, _, registry := cloudSteps(t, platform.handler(t))
	return steps, ctx, registry, platform
}

func TestCreateServiceAccountKeepsTheCredentialsAndRegistersTheAccount(t *testing.T) {
	steps, ctx, registry, platform := serviceAccountSteps(t)
	platform.createBody = `{"serviceAccount":{"id":"{{name}}","displayName":"{{name}}"},` +
		`"clientId":"sa_client","clientSecret":"apsa_secret"}`

	require.NoError(t, steps.createServiceAccount(ctx, "ap_service_account"))
	name := optionalValue(ctx, keyServiceAccountID)
	require.Equal(t, name, platform.created["displayName"])
	require.Equal(t, []any{"ap_service_account"}, platform.created["roles"])
	require.Equal(t, "sa_client", optionalValue(ctx, keyServiceAccountClientID))
	require.Equal(t, "apsa_secret", optionalValue(ctx, keyServiceAccountClientSecret))
	require.Equal(t, []string{name}, pendingOf(registry, kindServiceAccount))
	_, err := httpx.Published(ctx)
	require.Error(t, err, "the answer that carries the secret is never published")

	// The platform may answer with another id than the name: that one is registered instead.
	platform.createBody = `{"serviceAccount":{"id":"other-id"},"clientId":"sa_client","clientSecret":"apsa_secret"}`
	require.NoError(t, steps.createServiceAccount(ctx, "ap_service_account"))
	require.Equal(t, "other-id", optionalValue(ctx, keyServiceAccountID))
	require.ElementsMatch(t, []string{name, "other-id"}, pendingOf(registry, kindServiceAccount))

	// The id is the account's, inside serviceAccount: an id beside the credentials is not read,
	// and the account stays registered under the name it was created with.
	platform.createBody = `{"id":"flat-id","clientId":"sa_client","clientSecret":"apsa_secret"}`
	err = steps.createServiceAccount(ctx, "ap_service_account")
	require.ErrorContains(t, err, "names no id")
	require.NotContains(t, pendingOf(registry, kindServiceAccount), "flat-id")
	require.Len(t, pendingOf(registry, kindServiceAccount), 3)

	// Malformed credentials fail the step, but the account the platform named is registered first.
	platform.createBody = `{"serviceAccount":{"id":"server-id"},"clientId":"sa_client","clientSecret":42}`
	require.ErrorContains(t, steps.createServiceAccount(ctx, "ap_service_account"), "client credentials are malformed")
	require.Contains(t, pendingOf(registry, kindServiceAccount), "server-id")

	// An answer with another id but no credentials still has that id registered before the step
	// fails, so the account it created is cleaned up.
	platform.createBody = `{"serviceAccount":{"id":"no-secret-id"},"clientId":"sa_client"}`
	err = steps.createServiceAccount(ctx, "ap_service_account")
	require.ErrorContains(t, err, "no client ID and secret")
	require.Contains(t, pendingOf(registry, kindServiceAccount), "no-secret-id")

	// A refused create stores nothing, so nothing stays registered; the answer has no secret.
	before := pendingOf(registry, kindServiceAccount)
	platform.createStatus, platform.createBody = http.StatusBadRequest, `{"code":"VALIDATION_FAILED"}`
	err = steps.createServiceAccount(ctx, "ap_service_account")
	require.ErrorContains(t, err, "VALIDATION_FAILED")
	require.ElementsMatch(t, before, pendingOf(registry, kindServiceAccount))

	// A created account whose answer cannot be read stays registered under its name, and the
	// error never repeats the answer, which may carry the secret.
	platform.createStatus, platform.createBody = http.StatusCreated, `{"clientSecret":"apsa_leak"}`
	err = steps.createServiceAccount(ctx, "ap_service_account")
	require.ErrorContains(t, err, "names no id")
	require.NotContains(t, err.Error(), "apsa_leak")
	require.Contains(t, pendingOf(registry, kindServiceAccount), optionalValue(ctx, keyServiceAccountID))

	// An unexpected success status with credentials never repeats the answer either.
	platform.createStatus, platform.createBody = http.StatusOK, `{"serviceAccount":{"id":"x"},"clientId":"sa_client","clientSecret":"apsa_leak"}`
	err = steps.createServiceAccount(ctx, "ap_service_account")
	require.ErrorContains(t, err, "body withheld")
	require.NotContains(t, err.Error(), "apsa_leak")

	require.Error(t, steps.createServiceAccount(ctx, " "), "a role is required")
}

func TestExchangeServiceAccountCredentialsSendsTheFormAndRedactsTheToken(t *testing.T) {
	steps, ctx, _, platform := serviceAccountSteps(t)
	local, ok := tcontext.LocalOf(ctx)
	require.True(t, ok)
	local.Set(keyServiceAccountClientID, "sa_client")
	local.Set(keyServiceAccountClientSecret, "apsa_s&cret")

	platform.tokenStatus, platform.tokenBody = http.StatusUnauthorized, `{"code":"UNAUTHORIZED","message":"Invalid or expired credentials."}`
	require.NoError(t, steps.exchangeServiceAccountCredentials(ctx, "", "", "", valuesTable(t,
		[]string{"client_id", "${CTX:" + keyServiceAccountClientID + "}"},
		[]string{"client_secret", "apsa_wrong"},
		[]string{"scope", ""})))
	require.Equal(t, url.Values{"grant_type": {"client_credentials"}, "client_id": {"sa_client"}, "client_secret": {"apsa_wrong"}, "scope": {""}},
		platform.tokenForm, "grant_type defaults, and an empty value is sent")
	require.Empty(t, platform.tokenAuth, "the exchange is sent without a console token")
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusUnauthorized))
	require.NoError(t, steps.assertCloudErrorMessage(ctx, "Invalid or expired credentials."))
	require.ErrorContains(t, steps.assertCloudErrorMessage(ctx, "other"), "expected error message")
	require.NoError(t, steps.assertNoAccessToken(ctx))

	// HTTP Basic form-encodes the id and the secret before joining them.
	require.NoError(t, steps.exchangeServiceAccountCredentials(ctx, " using HTTP Basic", "${CTX:"+keyServiceAccountClientID+"}",
		"${CTX:"+keyServiceAccountClientSecret+"}", valuesTable(t, []string{"scope", "ap:project:read"})))
	require.Equal(t, "Basic "+base64.StdEncoding.EncodeToString([]byte("sa_client:apsa_s%26cret")), platform.tokenAuth)
	require.Equal(t, url.Values{"grant_type": {"client_credentials"}, "scope": {"ap:project:read"}}, platform.tokenForm)

	// An issued token is published only redacted.
	platform.tokenStatus, platform.tokenBody = http.StatusOK, `{"access_token":"eyJ.token.sig","token_type":"Bearer","expires_in":900}`
	require.NoError(t, steps.exchangeServiceAccountCredentials(ctx, "", "", "", valuesTable(t, []string{"scope", "ap:project:read"})))
	published, err := httpx.Published(ctx)
	require.NoError(t, err)
	require.NotContains(t, string(published.Body), "eyJ.token.sig")
	require.ErrorContains(t, steps.assertNoAccessToken(ctx), "carries an access token")
	require.NoError(t, steps.funnel.Publish(ctx, &httpx.Response{StatusCode: http.StatusOK, Body: []byte(`{"Access_Token":"x"}`)}))
	require.ErrorContains(t, steps.assertNoAccessToken(ctx), "carries an access token", "whatever the key's case")

	for name, table := range map[string]*godog.Table{
		"a key named twice":  valuesTable(t, []string{"scope", "a"}, []string{"scope", "b"}),
		"an empty key":       valuesTable(t, []string{" ", "a"}),
		"an unknown context": valuesTable(t, []string{"scope", "${CTX:missing}"}),
		"a three-cell row":   valuesTable(t, []string{"scope", "a", "b"}),
		"no table":           nil,
	} {
		platform.tokenForm = nil
		require.Error(t, steps.exchangeServiceAccountCredentials(ctx, "", "", "", table), name)
		require.Nil(t, platform.tokenForm, name+": nothing is sent")
		_, err := httpx.Published(ctx)
		require.Error(t, err, name+": no earlier answer is left behind")
	}
	publishedResponse(t, steps, ctx, http.StatusBadRequest, `not json`)
	require.ErrorContains(t, steps.assertNoAccessToken(ctx), "not a JSON object")
}

func TestAssertCredentialsExchangeNeverReportsTheToken(t *testing.T) {
	steps, ctx, _, platform := serviceAccountSteps(t)
	publishedResponse(t, steps, ctx, http.StatusUnauthorized, `{"code":"UNAUTHORIZED"}`)
	require.ErrorContains(t, steps.assertCredentialsExchange(ctx, "", "ap:project:read"), keyServiceAccountClientID)
	_, stale := httpx.Published(ctx)
	require.Error(t, stale, "a control that fails before its exchange leaves no earlier answer to assert")
	local, ok := tcontext.LocalOf(ctx)
	require.True(t, ok)
	local.Set(keyServiceAccountClientID, "sa_client")
	local.Set(keyServiceAccountClientSecret, "apsa_secret")

	platform.tokenBody = `{"access_token":"eyJ.token.sig","token_type":"Bearer","expires_in":900,"scope":"ap:project:read"}`
	require.NoError(t, steps.assertCredentialsExchange(ctx, "", "ap:project:read"))
	require.Equal(t, url.Values{"grant_type": {"client_credentials"}, "client_id": {"sa_client"},
		"client_secret": {"apsa_secret"}, "scope": {"ap:project:read"}}, platform.tokenForm)
	require.NoError(t, steps.assertCredentialsExchange(ctx, " using HTTP Basic", "ap:project:read"))
	require.Empty(t, platform.tokenForm.Get("client_id"), "HTTP Basic sends no credential fields")
	require.Empty(t, platform.tokenForm.Get("client_secret"))
	require.Equal(t, basicClientCredentials("sa_client", optionalValue(ctx, keyServiceAccountClientSecret)), platform.tokenAuth)
	published, err := httpx.Published(ctx)
	require.NoError(t, err, "the control's answer is published, so no earlier answer is asserted after it")
	require.Equal(t, http.StatusOK, published.StatusCode)
	require.NotContains(t, string(published.Body), "eyJ.token.sig", "the issued token is never published")

	for name, body := range map[string]string{
		"another scope":   `{"access_token":"eyJ.token.sig","token_type":"Bearer","expires_in":900,"scope":"ap:other"}`,
		"no token":        `{"token_type":"Bearer","expires_in":900,"scope":"ap:project:read"}`,
		"another type":    `{"access_token":"eyJ.token.sig","token_type":"MAC","expires_in":900,"scope":"ap:project:read"}`,
		"no lifetime":     `{"access_token":"eyJ.token.sig","token_type":"Bearer","scope":"ap:project:read"}`,
		"not a JSON body": `access_token=eyJ.token.sig`,
	} {
		platform.tokenBody = body
		err := steps.assertCredentialsExchange(ctx, "", "ap:project:read")
		require.Error(t, err, name)
		require.NotContains(t, err.Error(), "eyJ.token.sig", name)
	}
	platform.tokenStatus, platform.tokenBody = http.StatusUnauthorized, `{"code":"UNAUTHORIZED"}`
	require.ErrorContains(t, steps.assertCredentialsExchange(ctx, "", "ap:project:read"), "refused the account's own credentials")
}

func TestRedactAccessToken(t *testing.T) {
	require.Nil(t, redactAccessToken(nil))
	plain := &httpx.Response{Body: []byte(`{"code":"UNAUTHORIZED"}`)}
	require.Same(t, plain, redactAccessToken(plain), "an answer without a token is kept")
	issued := &httpx.Response{Body: []byte(`{"access_token":"secret-token","expires_in":900}`)}
	redacted := redactAccessToken(issued)
	require.JSONEq(t, `{"access_token":"[redacted]","expires_in":900}`, string(redacted.Body))
	require.Contains(t, string(issued.Body), "secret-token", "the original answer is not changed")
	require.Equal(t, redactedValue, string(redactAccessToken(&httpx.Response{Body: []byte(`"access_token": secret-token`)}).Body),
		"an answer that is not JSON but names the field is dropped")
	require.Equal(t, redactedValue, string(redactAccessToken(&httpx.Response{Body: []byte(`access_token=secret-token&expires_in=900`)}).Body),
		"a form-encoded answer is dropped too")
	require.Equal(t, redactedValue, string(redactAccessToken(&httpx.Response{Body: []byte(`[{"access\u005ftoken":"secret-token"}]`)}).Body),
		"an answer that is not a JSON object is dropped, whatever spelling it uses")
	require.Equal(t, redactedValue, string(redactAccessToken(&httpx.Response{Body: []byte(`upstream unavailable`)}).Body))
	escaped := redactAccessToken(&httpx.Response{Body: []byte(`{"acc\u0065ss_token":"secret-token","expires_in":900}`)})
	require.NotContains(t, string(escaped.Body), "secret-token", "an escaped spelling of the key is the same key")
	require.JSONEq(t, `{"access_token":"[redacted]","expires_in":900}`, string(escaped.Body))
	upper := redactAccessToken(&httpx.Response{Body: []byte(`{"ACCESS_TOKEN":"secret-token","Access_Token":"other-token","expires_in":900}`)})
	require.NotContains(t, string(upper.Body), "secret-token", "encoding/json reads any case of the key as the token")
	require.NotContains(t, string(upper.Body), "other-token")
	require.JSONEq(t, `{"ACCESS_TOKEN":"[redacted]","Access_Token":"[redacted]","expires_in":900}`, string(upper.Body))
}

func TestServiceAccountCleanupDeletesTheAccount(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	platform := &serviceAccountPlatform{accounts: map[string]map[string]any{
		"syn-sa-1": {"id": "syn-sa-1", "displayName": "syn-sa-1", "description": serviceAccountDescription},
		"person":   {"id": "person", "displayName": "person", "description": "A person's account"},
	}}
	topo := cloudAPIStub(t, platform.handler(t))
	registry := cleanup.NewRegistry(slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, RegisterDeleters(registry, topo))
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	require.NoError(t, cleanup.Install(ctx, registry))
	require.NoError(t, registerServiceAccount(ctx, "syn-sa-1"))
	require.NoError(t, registerServiceAccount(ctx, "person"))
	require.NoError(t, registry.Sweep(ctx))
	require.Equal(t, []string{"syn-sa-1"}, platform.deleted, "only the test's account is deleted")
}

// planPlatform answers the subscription-plan routes and records what it was sent.
type planPlatform struct {
	createStatus int
	updateStatus int
	sent         []string
	bodies       []map[string]any
	query        url.Values
	plan         string
	page         string
	pricing      string
}

func (p *planPlatform) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p.sent = append(p.sent, r.Method+" "+r.URL.Path)
		var body map[string]any
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			p.bodies = append(p.bodies, body)
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/subscription-plans":
			w.Header().Set("Location", "/api/v0.9/subscription-plans/"+body["id"].(string))
			writeJSON(w, p.createStatus, map[string]any{"id": body["id"], "createdBy": "Randil", "limits": body["limits"]})
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/subscription-plans/"):
			writeJSON(w, p.updateStatus, map[string]any{"id": body["id"]})
		case r.Method == http.MethodGet && r.URL.Path == "/subscription-plans":
			p.query = r.URL.Query()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(p.page))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pricing"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(p.pricing))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/subscription-plans/"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(p.plan))
		default:
			writeJSON(w, http.StatusNotFound, map[string]string{"code": "NOT_FOUND"})
		}
	}
}

func planSteps(t *testing.T, claims map[string]any) (*Steps, context.Context, *cleanup.Registry, *planPlatform) {
	t.Helper()
	t.Setenv(cloudConsoleAccessTokenEnv, jwtFor(t, map[string]any{"alg": "RS256"}, claims))
	platform := &planPlatform{createStatus: http.StatusCreated, updateStatus: http.StatusOK}
	steps, ctx, _, registry := cloudSteps(t, platform.handler(t))
	return steps, ctx, registry, platform
}

func TestSubmitPlanCarriesTheScenarioWordAndRegistersThePlan(t *testing.T) {
	steps, ctx, registry, platform := planSteps(t, map[string]any{"name": "Randil", "sub": "user-1"})

	require.NoError(t, steps.submitPlan(ctx, "A", valuesTable(t,
		[]string{"status", "ACTIVE"}, []string{"limits", `[{"limitType":"REQUEST_COUNT","timeUnit":"MINUTE","limitCount":10}]`})))
	a, err := planID(ctx, "A")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(a, syntheticPlanPrefix), "the finalizer and the portal sweep find plans by the prefix")
	word := optionalValue(ctx, keyPlanWord)
	require.Equal(t, map[string]any{"id": a, "displayName": word + " Plan A", "status": "ACTIVE",
		"limits": []any{map[string]any{"limitType": "REQUEST_COUNT", "timeUnit": "MINUTE", "limitCount": float64(10)}}}, platform.bodies[0])
	require.Equal(t, []string{a}, pendingOf(registry, cleanup.KindSubscriptionPlan))
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusCreated))
	require.NoError(t, steps.assertPlanLocation(ctx, "A"))
	require.NoError(t, steps.assertPlanCreator(ctx))
	require.NoError(t, steps.assertPlanLimitCount(ctx, 1))
	require.ErrorContains(t, steps.assertPlanLimitCount(ctx, 0), "expected 0 limits")
	require.Error(t, steps.submitPlan(ctx, "A", valuesTable(t, []string{"status", "ACTIVE"})), "a label names one plan")

	// The second plan shares the word; a refused create drops its registration.
	platform.createStatus = http.StatusBadRequest
	require.NoError(t, steps.submitPlan(ctx, "B", valuesTable(t, []string{"status", "ACTIVE"})))
	require.Equal(t, word+" Plan B", platform.bodies[1]["displayName"])
	require.Equal(t, []string{a}, pendingOf(registry, cleanup.KindSubscriptionPlan))

	// A duplicate reuses the id and registers nothing new.
	platform.createStatus = http.StatusConflict
	require.NoError(t, steps.submitDuplicatePlan(ctx, "A", valuesTable(t, []string{"status", "ACTIVE"})))
	require.Equal(t, a, platform.bodies[2]["id"])
	require.Equal(t, word+" Duplicate", platform.bodies[2]["displayName"])
	require.Equal(t, []string{a}, pendingOf(registry, cleanup.KindSubscriptionPlan))

	for name, table := range map[string]*godog.Table{
		"an unknown field":         valuesTable(t, []string{"description", "x"}),
		"limits that are not JSON": valuesTable(t, []string{"limits", "[{"}),
	} {
		require.Error(t, steps.submitPlan(ctx, "bad-"+name, table), name)
		_, err := httpx.Published(ctx)
		require.Error(t, err, name+": no earlier answer is left behind")
	}
	require.ErrorContains(t, steps.updatePlan(ctx, "missing", valuesTable(t, []string{"status", "ACTIVE"})), `no synthetic subscription plan "missing"`)
	require.Error(t, steps.submitPlan(ctx, " ", valuesTable(t, []string{"status", "ACTIVE"})), "a label is required")
}

func TestPlanCreatorIsTheConsoleUsersNameOrItsID(t *testing.T) {
	for name, tc := range map[string]struct {
		claims map[string]any
		ok     bool
	}{
		"the name claim":          {map[string]any{"name": "Randil", "sub": "user-1"}, true},
		"another name":            {map[string]any{"name": "Someone", "sub": "user-1"}, false},
		"the sub without a name":  {map[string]any{"sub": "Randil"}, true},
		"no name and another sub": {map[string]any{"sub": "user-1"}, false},
		"neither claim":           {map[string]any{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			steps, ctx, _, _ := planSteps(t, tc.claims)
			require.NoError(t, steps.submitPlan(ctx, "A", valuesTable(t, []string{"status", "ACTIVE"})))
			if tc.ok {
				require.NoError(t, steps.assertPlanCreator(ctx))
			} else {
				require.Error(t, steps.assertPlanCreator(ctx))
			}
		})
	}
}

func TestPlanReadsListsAndUpdates(t *testing.T) {
	steps, ctx, _, platform := planSteps(t, map[string]any{"name": "Randil"})
	require.NoError(t, steps.submitPlan(ctx, "A", valuesTable(t, []string{"status", "ACTIVE"})))
	require.NoError(t, steps.submitPlan(ctx, "B", valuesTable(t, []string{"status", "ACTIVE"})))
	a, _ := planID(ctx, "A")
	b, _ := planID(ctx, "B")
	require.ErrorContains(t, steps.assertPlanLocation(ctx, "A"), "expected the Location", "the last answer locates B")

	platform.page = `{"list":[{"id":"` + a + `","limits":[{"limitType":"REQUEST_COUNT","timeUnit":"MINUTE","limitCount":10}]},{"id":"` + b + `","limits":[{"limitType":"REQUEST_COUNT","timeUnit":"HOUR","limitCount":100}]}],"pagination":{"total":3}}`
	require.NoError(t, steps.listPlans(ctx, 2))
	require.Equal(t, url.Values{"query": {optionalValue(ctx, keyPlanWord)}, "limit": {"2"}}, platform.query)
	require.NoError(t, steps.assertPlanPage(ctx, 2, 3, "A, B"))
	require.Error(t, steps.assertPlanPage(ctx, 3, 3, "A, B"))
	require.Error(t, steps.assertPlanPage(ctx, 2, 2, "A, B"))
	require.ErrorContains(t, steps.assertPlanPage(ctx, 2, 3, "A"), "not one of the scenario's plans", "an unrelated plan on the page fails")
	require.ErrorContains(t, steps.assertPlanPage(ctx, 2, 3, "A, Z"), `no synthetic subscription plan "Z"`)
	platform.page = `{"list":[{"id":"` + a + `"},{"id":"` + a + `"}],"pagination":{"total":2}}`
	require.NoError(t, steps.listPlans(ctx, 2))
	require.ErrorContains(t, steps.assertPlanPage(ctx, 2, 2, "A, B"), "listed twice", "a repeated plan cannot stand in for a missing one")
	platform.page = `{"list":[{"id":"` + a + `","limits":[{"limitType":"REQUEST_COUNT","timeUnit":"MINUTE","limitCount":10}]},{"id":"` + b + `","limits":[{"limitType":"REQUEST_COUNT","timeUnit":"HOUR","limitCount":100}]}],"pagination":{"total":3}}`
	require.NoError(t, steps.listPlans(ctx, 2))
	require.NoError(t, steps.assertListedPlanLimit(ctx, "A", 10, "MINUTE"))
	require.NoError(t, steps.assertListedPlanLimit(ctx, "B", 100, "HOUR"))
	require.Error(t, steps.assertListedPlanLimit(ctx, "A", 10, "HOUR"))
	require.Error(t, steps.assertListedPlanLimit(ctx, "B", 10, "HOUR"))
	platform.page = `{"list":[{"id":"` + a + `","limits":[{"limitType":"TOKEN_COUNT","timeUnit":"MINUTE","limitCount":10}]},{"id":"` + b + `","limits":[{"limitType":"REQUEST_COUNT","timeUnit":"HOUR","limitCount":100},{"limitType":"REQUEST_COUNT","timeUnit":"DAY","limitCount":5}]}],"pagination":{"total":3}}`
	require.NoError(t, steps.listPlans(ctx, 2))
	require.Error(t, steps.assertListedPlanLimit(ctx, "A", 10, "MINUTE"), "a limit of another type")
	require.Error(t, steps.assertListedPlanLimit(ctx, "B", 100, "HOUR"), "a limit the scenario did not submit")
	platform.page = `{"list":[],"pagination":{}}`
	require.NoError(t, steps.listPlans(ctx, 100))
	require.ErrorContains(t, steps.assertListedPlanLimit(ctx, "A", 10, "MINUTE"), "does not list")
	require.Error(t, steps.assertPlanPage(ctx, 0, 0, "A"), "a page without a total")

	require.NoError(t, steps.updatePlan(ctx, "A", valuesTable(t, []string{"status", "ACTIVE"}, []string{"pricing", `{"pricingType":"FLAT_RATE"}`})))
	require.Equal(t, "PUT /subscription-plans/"+a, platform.sent[len(platform.sent)-1])
	require.Equal(t, map[string]any{"pricingType": "FLAT_RATE"}, platform.bodies[len(platform.bodies)-1]["pricing"])

	platform.plan = `{"id":"` + a + `","limits":[]}`
	require.NoError(t, steps.readPlan(ctx, "synthetic subscription plan", "A"))
	require.Equal(t, "GET /subscription-plans/"+a, platform.sent[len(platform.sent)-1])
	require.NoError(t, steps.assertPlanLimitCount(ctx, 0))
	require.NoError(t, steps.assertPlanHasNoPricing(ctx))
	platform.plan = `{"id":"` + a + `","pricing":null}`
	require.NoError(t, steps.readPlan(ctx, "synthetic subscription plan", "A"))
	require.NoError(t, steps.assertPlanHasNoPricing(ctx), "a null pricing is no pricing")
	platform.plan = `{"id":"` + a + `","pricing":{"pricingType":"FLAT_RATE"}}`
	require.NoError(t, steps.readPlan(ctx, "synthetic subscription plan", "A"))
	require.ErrorContains(t, steps.assertPlanHasNoPricing(ctx), "expected no pricing")

	platform.pricing = `{"code":"SUBSCRIPTION_PLAN_PRICING_NOT_FOUND","message":"This subscription plan has no pricing."}`
	require.NoError(t, steps.readPlan(ctx, "pricing of the synthetic subscription plan", "A"))
	require.Equal(t, "GET /subscription-plans/"+a+"/pricing", platform.sent[len(platform.sent)-1])
	require.NoError(t, steps.assertCloudErrorCode(ctx, "SUBSCRIPTION_PLAN_PRICING_NOT_FOUND"))
	require.ErrorContains(t, steps.assertPlanLimitCount(ctx, 0), "not a subscription plan")
}

func TestSelfHostedGatewayNestedPropertiesAreComparedStructurally(t *testing.T) {
	steps, ctx, _, platform := selfHostedSteps(t, map[string]any{"name": "Randil"})
	require.NoError(t, steps.createSelfHostedGatewayWith(ctx, valuesTable(t,
		[]string{"endpoints", `["http://a.example.com"]`},
		[]string{"properties", `{"limits": {"rps": 10}, "zones": ["a", "b"]}`})))
	require.NotPanics(t, func() {
		require.NoError(t, steps.assertSelfHostedGatewayKeepsItsValues(ctx), "nested values that round-trip match")
	})
	gateway := platform.gateways[optionalValue(ctx, keySelfHostedGatewayID)]
	properties := gateway["properties"].(map[string]any)
	properties["zones"] = []any{"a"}
	require.NotPanics(t, func() {
		require.ErrorContains(t, steps.assertSelfHostedGatewayKeepsItsValues(ctx), `property "zones"`)
	})
}

func TestJSONBodyOfSizeIsExactAndValid(t *testing.T) {
	for _, size := range []int{14, 15, 1024} {
		body, err := jsonBodyOfSize(size)
		require.NoError(t, err)
		require.Len(t, body, size)
		require.True(t, json.Valid(body), size)
	}
	_, err := jsonBodyOfSize(13)
	require.ErrorContains(t, err, "at least 14 bytes")
}

func TestSendOnceSendsTheHeaderAndBodyAndPublishesAnyStatus(t *testing.T) {
	var gotHeader string
	var gotBody int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Get("X-Request-Id")
		body, _ := io.ReadAll(r.Body)
		gotBody = len(body)
		w.Header().Set("X-Request-Id", "answered")
		w.WriteHeader(http.StatusTeapot)
	}))
	defer server.Close()
	steps, ctx, local, _ := cloudSteps(t, nil)
	steps.dataPlaneURLResolver = func(_ context.Context, target string) (string, error) { return target, nil }
	local.Set("probe", "client-1")

	require.NoError(t, steps.sendOnceWithHeader(ctx, http.MethodGet, server.URL, "X-Request-Id", "${CTX:probe}"))
	require.Equal(t, "client-1", gotHeader)
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusTeapot), "a single send publishes whatever status it gets")
	require.NoError(t, steps.assertResponseHeader(ctx, "x-request-id", "be", "answered"))

	require.NoError(t, steps.sendOnceWithJSONBody(ctx, http.MethodPost, server.URL, 64))
	require.Equal(t, 64, gotBody)
	require.ErrorContains(t, steps.sendOnceWithHeader(ctx, http.MethodGet, server.URL, " ", "v"), "header name is required")
	_, err := httpx.Published(ctx)
	require.Error(t, err, "a refused send leaves no earlier answer published")
	require.NoError(t, steps.sendOnceWithJSONBody(ctx, http.MethodPost, server.URL, 64))
	require.ErrorContains(t, steps.sendOnceWithJSONBody(ctx, http.MethodPost, server.URL, 1), "at least 14 bytes")
	_, err = httpx.Published(ctx)
	require.Error(t, err, "a refused send leaves no earlier answer published")
}

func TestResponseHeaderAssertions(t *testing.T) {
	steps, ctx, _, _ := cloudSteps(t, nil)
	headers := http.Header{}
	headers.Set("Cache-Control", "public, max-age=300")
	headers.Set("X-Request-Id", "9b821994-8aa4-4fbb-a21f-f6cea5b78a0b")
	headers.Set("ETag", `"abc"`)
	require.NoError(t, steps.funnel.Publish(ctx, &httpx.Response{StatusCode: 200, Headers: headers}))

	require.NoError(t, steps.assertResponseHeader(ctx, "cache-control", "be", "public, max-age=300"))
	require.ErrorContains(t, steps.assertResponseHeader(ctx, "Cache-Control", "be", "no-store"), `want "no-store"`)
	require.NoError(t, steps.assertResponseHeader(ctx, "Cache-Control", "contain", "max-age"))
	require.ErrorContains(t, steps.assertResponseHeader(ctx, "Allow", "contain", "GET"), "want it to contain")
	require.NoError(t, steps.assertResponseHeader(ctx, "X-Request-Id", "not be", "policy-set-value"))
	require.ErrorContains(t, steps.assertResponseHeader(ctx, "ETag", "not be", `"abc"`), "want anything else")
	require.NoError(t, steps.assertResponseHeader(ctx, "Allow", "not be", "GET"), "an absent header is not the value")
	require.ErrorContains(t, steps.assertResponseHeader(ctx, "ETag", "match", "x"), "unsupported header relation")

	require.NoError(t, steps.storeResponseHeader(ctx, "ETag", "jwksETag"))
	got, err := requiredValue(ctx, "jwksETag")
	require.NoError(t, err)
	require.Equal(t, `"abc"`, got)
	require.ErrorContains(t, steps.storeResponseHeader(ctx, "Allow", "allow"), "no \"Allow\" header to store")

	require.NoError(t, steps.assertGeneratedRequestID(ctx))
	headers.Set("X-Request-Id", "client-request-id-123")
	require.ErrorContains(t, steps.assertGeneratedRequestID(ctx), "not one the gateway generated")
	headers.Del("X-Request-Id")
	require.ErrorContains(t, steps.assertGeneratedRequestID(ctx), "not one the gateway generated")
}

func TestBodyAssertions(t *testing.T) {
	steps, ctx, _, _ := cloudSteps(t, nil)
	publishedResponse(t, steps, ctx, 304, "")
	require.NoError(t, steps.assertEmptyBody(ctx))
	require.ErrorContains(t, steps.assertResponseField(ctx, "not report", "checks"), "not JSON")
	for _, body := range []string{"null", "[]", `"healthy"`, "1"} {
		publishedResponse(t, steps, ctx, 200, body)
		require.ErrorContains(t, steps.assertResponseField(ctx, "not report", "checks"), "not a JSON object", body)
	}

	publishedResponse(t, steps, ctx, 200, `{"status":"healthy","checks":{}}`)
	require.ErrorContains(t, steps.assertEmptyBody(ctx), "want none")
	require.NoError(t, steps.assertResponseField(ctx, "not report", "checks.policy_engine"))
	require.ErrorContains(t, steps.assertResponseField(ctx, "not report", "checks"), "want it absent")
	publishedResponse(t, steps, ctx, 200, `{"data":{"token":"leaked-credential"}}`)
	err := steps.assertResponseField(ctx, "not report", "data.token")
	require.ErrorContains(t, err, "reports data.token, want it absent")
	require.NotContains(t, err.Error(), "leaked-credential", "a value that should be absent is never repeated")
	publishedResponse(t, steps, ctx, 200, `{"status":"healthy","checks":{}}`)
	require.NoError(t, steps.assertResponseField(ctx, "report", "checks"))
	require.NoError(t, steps.assertResponseField(ctx, "report", "status"))
	require.ErrorContains(t, steps.assertResponseField(ctx, "report", "checks.policy_engine"), "does not report checks.policy_engine")
	require.ErrorContains(t, steps.assertResponseField(ctx, "include", "status"), "unsupported field relation")

	publishedResponse(t, steps, ctx, 200, `{"headers":{"x-request-id":"client-request-id-123"}}`)
	require.NoError(t, steps.assertEchoedHeader(ctx, "X-Request-Id", "client-request-id-123"))
	require.ErrorContains(t, steps.assertEchoedHeader(ctx, "X-Request-Id", "other"), `want "other"`)
	require.ErrorContains(t, steps.assertEchoedHeader(ctx, "X-Other", "x"), `no "X-Other" header`)
}

func TestSendUntilTimedOutNeedsTheStatusAfterTheTimeout(t *testing.T) {
	var delay atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(time.Duration(delay.Load()))
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	steps, ctx, _, _ := cloudSteps(t, nil)
	steps.dataPlaneURLResolver = func(_ context.Context, target string) (string, error) { return target, nil }

	delay.Store(int64(1100 * time.Millisecond))
	require.NoError(t, steps.sendUntilTimedOut(ctx, http.MethodGet, server.URL, 1, http.StatusServiceUnavailable))

	delay.Store(0)
	short, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	require.Error(t, steps.sendUntilTimedOut(short, http.MethodGet, server.URL, 1, http.StatusServiceUnavailable),
		"an immediate 503 is a refusal, not a timeout the gateway waited out")
	require.ErrorContains(t, steps.sendUntilTimedOut(ctx, http.MethodGet, server.URL, 0, http.StatusServiceUnavailable), "positive number of seconds")
}

func TestDefaultGatewaysFirstKeepsTheListingOrderOtherwise(t *testing.T) {
	items := []map[string]any{
		{"id": "development-syn-gw-1", "isDefault": false},
		{"id": "development-default", "isDefault": true},
		{"id": "other"},
		{"id": "production-default", "isDefault": true},
	}
	var ids []string
	for _, item := range defaultGatewaysFirst(items) {
		ids = append(ids, item["id"].(string))
	}
	require.Equal(t, []string{"development-default", "production-default", "development-syn-gw-1", "other"}, ids)
	require.Equal(t, "development-syn-gw-1", items[0]["id"], "the listing itself is not reordered")
}

func TestFindActiveGatewayPrefersTheDefaultGateway(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	t.Setenv(cloudGatewayPinEnv, "")
	topo := cloudAPIStub(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"list": []map[string]any{
			{"id": "development-syn-gw-qr8cz8", "isActive": true, "endpoints": []string{"https://syn.example.com"}},
			{"id": "development-default", "isActive": true, "isDefault": true, "endpoints": []string{"https://gw.example.com"}},
		}})
	})
	steps := &Steps{topo: topo, client: httpx.NewClient(httpx.Options{Timeout: 5 * time.Second}),
		dataPlaneURLResolver: func(_ context.Context, target string) (string, error) { return target, nil }}
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	require.NoError(t, steps.findActiveGateway(ctx))
	id, err := requiredValue(ctx, keyGatewayID)
	require.NoError(t, err)
	require.Equal(t, "development-default", id)
}

func TestSendUntilHeaderWaitsForTheHeaderValue(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) >= 3 {
			w.Header().Set("X-Matched-Operation", "inner")
		} else {
			w.Header().Set("X-Matched-Operation", "outer-wildcard")
		}
	}))
	defer server.Close()
	steps, ctx, _, _ := cloudSteps(t, nil)
	steps.dataPlaneURLResolver = func(_ context.Context, target string) (string, error) { return target, nil }
	require.NoError(t, steps.sendUntilHeader(ctx, http.MethodGet, server.URL, "X-Matched-Operation", "inner"))
	require.GreaterOrEqual(t, calls.Load(), int32(3))
	short, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	require.Error(t, steps.sendUntilHeader(short, http.MethodGet, server.URL, "X-Matched-Operation", "never"))
}

func TestSendUntilHeaderReadsTwoValuesAsTheAssertionDoes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Add("X-Route", "blue")
		w.Header().Add("X-Route", "canary")
	}))
	defer server.Close()
	steps, ctx, _, _ := cloudSteps(t, nil)
	steps.dataPlaneURLResolver = func(_ context.Context, target string) (string, error) { return target, nil }
	short, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	require.NoError(t, steps.sendUntilHeader(short, http.MethodGet, server.URL, "X-Route", "blue, canary"))
	require.NoError(t, steps.assertResponseHeader(ctx, "X-Route", "be", "blue, canary"))
}

func TestSendUntilHeaderRemovalWaitsForASuccessfulAnswer(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) <= 2 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	steps, ctx, _, _ := cloudSteps(t, nil)
	steps.dataPlaneURLResolver = func(_ context.Context, target string) (string, error) { return target, nil }
	short, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	require.NoError(t, steps.sendUntilHeader(short, http.MethodGet, server.URL, "X-Policy-Applied", ""))
	require.GreaterOrEqual(t, calls.Load(), int32(3), "a 404 without the header does not end the wait")
	require.Equal(t, http.StatusOK, publishedStatusOf(t, ctx))
}

func TestSendUntilHeaderRemovalWaitsForTheHeaderToBeGoneNotEmpty(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) <= 2 {
			w.Header()["X-Policy-Applied"] = []string{""}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	steps, ctx, _, _ := cloudSteps(t, nil)
	steps.dataPlaneURLResolver = func(_ context.Context, target string) (string, error) { return target, nil }
	short, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	require.NoError(t, steps.sendUntilHeader(short, http.MethodGet, server.URL, "X-Policy-Applied", ""))
	require.GreaterOrEqual(t, calls.Load(), int32(3), "a 200 with the header present but empty does not end the wait")
}

func TestSendOnceWithHeadersRefusesNamesThatDifferOnlyByCase(t *testing.T) {
	steps, ctx, _, _ := cloudSteps(t, nil)
	err := steps.sendOnceWithHeaders(ctx, http.MethodGet, "https://example.test/x", valuesTable(t,
		[]string{"Origin", "https://a.example"}, []string{"origin", "https://b.example"}))
	require.ErrorContains(t, err, "differ only by case")
}

func TestSendOnceWithHeadersSendsEveryHeader(t *testing.T) {
	var got http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	steps, ctx, local, _ := cloudSteps(t, nil)
	steps.dataPlaneURLResolver = func(_ context.Context, target string) (string, error) { return target, nil }
	local.Set("origin", "https://app.example.com")
	table := valuesTable(t, []string{"Origin", "${CTX:origin}"}, []string{"Access-Control-Request-Method", "POST"})
	require.NoError(t, steps.sendOnceWithHeaders(ctx, http.MethodOptions, server.URL, table))
	require.Equal(t, "https://app.example.com", got.Get("Origin"))
	require.Equal(t, "POST", got.Get("Access-Control-Request-Method"))
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusNoContent))

	require.Error(t, steps.sendOnceWithHeaders(ctx, http.MethodOptions, server.URL, valuesTable(t, []string{"Origin", "${CTX:missing}"})))
	_, err := httpx.Published(ctx)
	require.Error(t, err, "a refused send leaves no earlier answer published")
}

func TestSendGraphQLOncePublishesAnyStatus(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		require.Equal(t, http.MethodPost, r.Method)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()
	steps, ctx, local, _ := cloudSteps(t, nil)
	steps.dataPlaneURLResolver = func(_ context.Context, target string) (string, error) { return target, nil }
	local.Set(keyGatewayEndpoint, server.URL)
	local.Set(keyGraphQLAPIID, "syn-graphql-1")
	require.NoError(t, storeDefinition(ctx, graphQLAPI, map[string]any{"context": "/syn-graphql-1/v1"}))
	require.NoError(t, steps.sendGraphQLOnce(ctx, "{ hello }"))
	require.Equal(t, int32(1), calls.Load(), "a single send does not retry")
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusTooManyRequests))

	require.NoError(t, storeDefinition(ctx, graphQLAPI, map[string]any{}))
	require.ErrorContains(t, steps.sendGraphQLOnce(ctx, "{ hello }"), "has no context")
	_, err := httpx.Published(ctx)
	require.Error(t, err, "a refused send leaves no earlier answer published")
}

func TestTokenIssuerClaimReadsTheIssuer(t *testing.T) {
	encode := func(payload string) string { return base64.RawURLEncoding.EncodeToString([]byte(payload)) }
	issuer, err := tokenIssuerClaim("h." + encode(`{"iss":"http://mock-jwks/token","sub":"x"}`) + ".s")
	require.NoError(t, err)
	require.Equal(t, "http://mock-jwks/token", issuer)
	for name, token := range map[string]string{
		"not a JWT":     "abc",
		"bad encoding":  "h.!!!.s",
		"not JSON":      "h." + encode("nope") + ".s",
		"no issuer":     "h." + encode(`{"sub":"x"}`) + ".s",
		"too many dots": "a.b.c.d",
	} {
		_, err := tokenIssuerClaim(token)
		require.Error(t, err, name)
	}
}

func TestTrustTokenIssuerSavesAKeyManagerForTheTokensIssuer(t *testing.T) {
	encode := func(payload string) string { return base64.RawURLEncoding.EncodeToString([]byte(payload)) }
	issuerServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/token", r.URL.Path)
		_, _ = w.Write([]byte("h." + encode(`{"iss":"http://mock-jwks/token"}`) + ".s"))
	}))
	defer issuerServer.Close()
	t.Setenv(tokenIssuerEnv, issuerServer.URL)
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	var saved map[string]any
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPut, r.Method)
		require.Equal(t, "/managed-gateways/sg-1/configuration", r.URL.Path)
		require.NoError(t, json.NewDecoder(r.Body).Decode(&saved))
		_ = json.NewEncoder(w).Encode(map[string]any{"status": map[string]any{"phase": "applying"}})
	})
	steps.client = httpx.NewClient(httpx.Options{Timeout: 5 * time.Second, InsecureSkipVerify: true})
	local.Set(keyGatewayID, "development-default")
	require.ErrorContains(t, steps.trustTokenIssuer(ctx, "testbench-issuer"), "select a synthetic managed gateway",
		"without a selected synthetic gateway nothing is written, least of all to the shared one")
	require.Nil(t, saved)
	local.Set(keyConfigTarget, "sg-1")
	require.NoError(t, steps.trustTokenIssuer(ctx, "testbench-issuer"))
	require.Equal(t, []any{map[string]any{
		"name": "testbench-issuer", "issuer": "http://mock-jwks/token", "jwksUri": issuerServer.URL + "/.well-known/jwks.json",
	}}, saved["keyManagers"])

	require.NoError(t, steps.obtainIssuerToken(ctx))
	token, err := requiredValue(ctx, keyIssuerToken)
	require.NoError(t, err)
	require.Equal(t, 2, strings.Count(token, "."))
}

func TestUseSyntheticGatewayMakesItTheActiveGateway(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"list": []map[string]any{
			{"id": "development-default", "isActive": true, "isDefault": true, "endpoints": []string{"https://default.example.com"}},
			{"id": "development-sg-1", "isActive": true, "host": "sg.example.com", "endpoints": []string{"https://sg.example.com"}},
		}})
	})
	steps.dataPlaneURLResolver = func(_ context.Context, target string) (string, error) { return target, nil }
	local.Set(keyGatewayID, "development-default")
	local.Set(keyGatewayHost, "default.example.com")
	require.NoError(t, recordSyntheticGateway(ctx, "development-sg-1", "development"))
	require.NoError(t, steps.useSyntheticGateway(ctx, 1))
	for key, want := range map[string]string{
		keyGatewayID: "development-sg-1", keyGatewayEnv: "development",
		keyGatewayEndpoint: "https://sg.example.com", keyGatewayHost: "sg.example.com",
	} {
		got, err := requiredValue(ctx, key)
		require.NoError(t, err, key)
		require.Equal(t, want, got, key)
	}
	require.ErrorContains(t, steps.useSyntheticGateway(ctx, 2), "does not exist")
}

func TestWebhookReceiverStepsWaitForTheScenariosEventAndItsSignature(t *testing.T) {
	var mu sync.Mutex
	var deliveries []webhookDelivery
	sign := func(secret, body string) string {
		mac := hmac.New(sha256.New, []byte(secret))
		_, _ = mac.Write([]byte("1700000000." + body))
		return "t=1700000000,v1=" + hex.EncodeToString(mac.Sum(nil))
	}
	resets := 0
	mock := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/test/reset") {
			resets++
			w.WriteHeader(http.StatusNoContent)
			return
		}
		require.Equal(t, http.MethodGet, r.Method)
		require.True(t, strings.HasSuffix(r.URL.Path, "/test/deliveries"), r.URL.Path)
		mu.Lock()
		defer mu.Unlock()
		writeJSON(w, http.StatusOK, deliveries)
	}))
	defer mock.Close()
	t.Setenv(webhookReceiverEnv, mock.URL)
	webhookPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { webhookPollInterval = 2 * time.Second })
	steps, ctx, _, registry := cloudSteps(t, nil)
	steps.funnel = httpx.NewFunnel(httpx.NewClient(httpx.Options{Timeout: 5 * time.Second, InsecureSkipVerify: true}), 0, 0)
	steps.client = steps.funnel.Client()

	require.ErrorContains(t, steps.awaitWebhookEvent(ctx, "apikey.generated", "key-1"), "no webhook receiver of its own")
	require.NoError(t, steps.useWebhookReceiver(ctx))
	partition := optionalValue(ctx, keyWebhookPartition)
	require.True(t, strings.HasPrefix(partition, "syn-hook"), partition)
	require.Equal(t, mock.URL+"/"+partition+"/webhook", optionalValue(ctx, keyWebhookURL))

	other := `{"event_type":"apikey.generated","data":{"handle":"key-of-another-scenario"}}`
	mine := `{"event_type":"apikey.generated","data":{"handle":"key-1"}}`
	mu.Lock()
	deliveries = []webhookDelivery{
		{Headers: map[string][]string{"X-Api-Portal-Signature": {sign("s3cret", other)}}, Body: json.RawMessage(other)},
		{Headers: map[string][]string{"x-api-portal-signature": {sign("s3cret", mine)}}, Body: json.RawMessage(mine)},
	}
	mu.Unlock()
	require.NoError(t, steps.awaitWebhookEvent(ctx, "apikey.generated", "key-1"))
	require.NoError(t, steps.assertResponseReports(ctx, valuesTable(t, []string{"data.handle", "key-1"})), "the matching event is published")
	require.NoError(t, steps.assertWebhookSigned(ctx, "apikey.generated", "key-1", "s3cret"))
	require.ErrorContains(t, steps.assertNoWebhookEvent(ctx, "apikey.generated", "key-1"), "was delivered", "a delivered event fails at once")
	require.ErrorContains(t, steps.assertNoWebhookEvent(ctx, "apikey.*", "key-1"), "was delivered", "a family matches every type in it")
	require.NoError(t, steps.clearWebhookReceiver(ctx))
	require.Equal(t, 1, resets)
	require.Equal(t, []string{partition}, pendingOf(registry, kindWebhookPartition), "the partition is reset when the scenario ends")
	require.NoError(t, webhookPartitionDeleter(steps.client)(ctx, cleanup.Resource{Kind: kindWebhookPartition, ID: partition}))
	require.Equal(t, 2, resets, "cleanup empties the partition")
	require.ErrorContains(t, steps.assertWebhookSigned(ctx, "apikey.generated", "key-1", ""), "against a secret")
}

func TestAssertNoWebhookEventWatchesOnlyTheQuietWindow(t *testing.T) {
	delivered := []webhookDelivery{{Body: json.RawMessage(`{"event_type":"apikey.regenerated","data":{"handle":"key-1"}}`)}}
	var mu sync.Mutex
	requests := 0
	// answer returns the mock's reply to its n-th read, counted from 1.
	var answer func(n int) (int, []webhookDelivery)
	mock := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		status, deliveries := answer(requests)
		mu.Unlock()
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		writeJSON(w, status, deliveries)
	}))
	defer mock.Close()
	t.Setenv(webhookReceiverEnv, mock.URL)
	webhookPollInterval = 10 * time.Millisecond
	webhookQuietWindow = 500 * time.Millisecond
	t.Cleanup(func() {
		webhookPollInterval = 2 * time.Second
		webhookQuietWindow = 20 * time.Second
	})
	steps, ctx, _, _ := cloudSteps(t, nil)
	steps.funnel = httpx.NewFunnel(httpx.NewClient(httpx.Options{Timeout: 5 * time.Second, InsecureSkipVerify: true}), 0, 0)
	steps.client = steps.funnel.Client()
	require.NoError(t, steps.useWebhookReceiver(ctx))
	watch := func(reply func(n int) (int, []webhookDelivery)) error {
		mu.Lock()
		requests, answer = 0, reply
		mu.Unlock()
		return steps.assertNoWebhookEvent(ctx, "apikey.regenerated", "key-1")
	}

	start := time.Now()
	require.NoError(t, watch(func(int) (int, []webhookDelivery) { return http.StatusOK, nil }), "an empty receiver passes")
	elapsed := time.Since(start)
	require.GreaterOrEqual(t, elapsed, webhookQuietWindow, "the whole window is watched")
	require.Less(t, elapsed, 5*time.Second, "the window is not raised to the retry ceiling")

	require.ErrorContains(t, watch(func(n int) (int, []webhookDelivery) {
		if n == 1 {
			return http.StatusOK, nil
		}
		return http.StatusOK, delivered
	}), "was delivered", "a delivery seen on a later read fails")

	require.ErrorContains(t, watch(func(int) (int, []webhookDelivery) { return http.StatusBadGateway, nil }),
		"could not be checked", "an unreadable mock never passes")

	require.ErrorContains(t, watch(func(n int) (int, []webhookDelivery) {
		if n == 1 {
			return http.StatusOK, nil
		}
		return http.StatusBadGateway, nil
	}), "last read failed", "a window whose end was not observed fails")

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	mu.Lock()
	requests, answer = 0, func(int) (int, []webhookDelivery) { return http.StatusOK, nil }
	mu.Unlock()
	require.ErrorIs(t, steps.assertNoWebhookEvent(cancelled, "apikey.regenerated", "key-1"), context.Canceled,
		"a cancelled watch never passes")
}

func TestStoreResponseValueKeepsAHeaderOrAField(t *testing.T) {
	steps, ctx, _, _ := cloudSteps(t, nil)
	headers := http.Header{}
	headers.Set("ETag", `"abc"`)
	require.NoError(t, steps.funnel.Publish(ctx, &httpx.Response{StatusCode: 200, Headers: headers}))
	require.NoError(t, steps.storeResponseValue(ctx, "header", "ETag", "etagAgain"))
	require.Equal(t, `"abc"`, optionalValue(ctx, "etagAgain"))

	publishedResponse(t, steps, ctx, http.StatusCreated, `{"id":"sub-1","timeoutMs":5000,"nested":{"name":"n"},"enabled":true,"empty":""}`)
	require.NoError(t, steps.storeResponseValue(ctx, "field", "id", "subscriberId"))
	require.Equal(t, "sub-1", optionalValue(ctx, "subscriberId"))
	require.NoError(t, steps.storeResponseValue(ctx, "field", "timeoutMs", "timeout"))
	require.Equal(t, "5000", optionalValue(ctx, "timeout"))
	require.NoError(t, steps.storeResponseValue(ctx, "field", "nested.name", "nested"))
	require.Equal(t, "n", optionalValue(ctx, "nested"))
	for _, path := range []string{"missing", "enabled", "empty", "nested"} {
		require.ErrorContains(t, steps.storeResponseValue(ctx, "field", path, "k"), "no text or number", path)
	}
	publishedResponse(t, steps, ctx, http.StatusOK, `not json`)
	require.ErrorContains(t, steps.storeResponseValue(ctx, "field", "id", "k"), "not JSON")
	publishedResponse(t, steps, ctx, http.StatusOK, `{"id":9007199254740993,"ratio":1.50}`)
	require.NoError(t, steps.storeResponseValue(ctx, "field", "id", "bigId"))
	require.Equal(t, "9007199254740993", optionalValue(ctx, "bigId"), "an integer past 2^53 is stored as written")
	require.NoError(t, steps.storeResponseValue(ctx, "field", "ratio", "ratio"))
	require.Equal(t, "1.50", optionalValue(ctx, "ratio"))
	publishedResponse(t, steps, ctx, http.StatusOK, `{"id":"a"}{"id":"b"}`)
	require.ErrorContains(t, steps.storeResponseValue(ctx, "field", "id", "k"), "not one JSON value")
}

func TestValidWebhookSignature(t *testing.T) {
	body := []byte(`{"a":1}`)
	mac := hmac.New(sha256.New, []byte("k"))
	_, _ = mac.Write([]byte("42." + string(body)))
	good := hex.EncodeToString(mac.Sum(nil))
	require.True(t, validWebhookSignature("k", body, "t=42,v1="+good))
	require.True(t, validWebhookSignature("k", body, " t=42 , v1="+good+" "))
	for _, header := range []string{"", "t=42", "t=42,v1=" + good + ",v2=x", "t=x,v1=" + good, "t=42,v1=abc", "t=43,v1=" + good, "t=42,v0=" + good} {
		require.False(t, validWebhookSignature("k", body, header), header)
	}
	require.False(t, validWebhookSignature("other", body, "t=42,v1="+good))
}

func TestAwaitPortalDeliveryWaitsForTheScenariosOwnDelivery(t *testing.T) {
	site := newFakePortalSite(t)
	site.users[portalAdminUsername] = "Right-Pw9!"
	steps, ctx := signInSteps(t, site)
	var received []webhookDelivery
	mock := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "application.created", r.URL.Query().Get("eventType"))
		writeJSON(w, http.StatusOK, received)
	}))
	defer mock.Close()
	t.Setenv(webhookReceiverEnv, mock.URL)
	webhookPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { webhookPollInterval = 2 * time.Second })
	steps.client = httpx.NewClient(httpx.Options{Timeout: 5 * time.Second, InsecureSkipVerify: true})
	require.ErrorContains(t, steps.awaitPortalDelivery(ctx, "sub-1", "application.created", "app-1", "DELIVERED", ""), "has not signed in")
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminUsername, portalAdminUsername))
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminPassword, "Right-Pw9!"))
	require.NoError(t, steps.signInPortalAdmin(ctx))
	require.ErrorContains(t, steps.awaitPortalDelivery(ctx, "sub-1", "application.created", "app-1", "DELIVERED", ""), "no webhook receiver")
	require.NoError(t, steps.useWebhookReceiver(ctx))
	require.ErrorContains(t, steps.awaitPortalDelivery(ctx, "sub-1", "application.created", "", "DELIVERED", ""), "by a marker")

	delivery := func(id, body string) webhookDelivery {
		return webhookDelivery{Headers: map[string][]string{"X-Api-Portal-Delivery-Id": {id}}, Body: json.RawMessage(body)}
	}
	received = []webhookDelivery{delivery("del-other", `{"data":{"handle":"app-of-another"}}`), delivery("del-mine", `{"data":{"handle":"app-1"}}`)}
	site.consumer.deliveries = map[string][]any{"sub-1": {
		map[string]any{"deliveryId": "del-other", "eventType": "application.created", "status": "DELIVERED"},
		map[string]any{"deliveryId": "del-mine", "eventType": "application.created", "status": "PENDING"},
		map[string]any{"deliveryId": "del-mine", "eventType": "application.created", "status": "DELIVERED", "lastHttpStatus": 200},
	}}
	require.NoError(t, steps.awaitPortalDelivery(ctx, "sub-1", "application.created", "app-1", "DELIVERED", "200"))
	require.Equal(t, http.StatusOK, publishedStatusOf(t, ctx))

	site.consumer.deliveries = map[string][]any{"sub-1": {
		map[string]any{"deliveryId": "del-other", "eventType": "application.created", "status": "DELIVERED"},
	}}
	require.NoError(t, steps.awaitPortalDelivery(ctx, "sub-1", "application.created", "app-of-another", "DELIVERED", ""),
		"the other scenario's own marker finds its delivery")
}

func TestNoPortalDeliveryIsWatchedForItsWholeWindow(t *testing.T) {
	site := newFakePortalSite(t)
	site.users[portalAdminUsername] = "Right-Pw9!"
	steps, ctx := signInSteps(t, site)
	webhookPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { webhookPollInterval = 2 * time.Second })
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminUsername, portalAdminUsername))
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminPassword, "Right-Pw9!"))
	require.NoError(t, steps.signInPortalAdmin(ctx))

	site.consumer.deliveries = map[string][]any{"sub-1": {map[string]any{"deliveryId": "d-1", "eventType": "apikey.generated"}}}
	require.NoError(t, steps.assertNoPortalDelivery(ctx, "sub-1", "application.*", 1), "a delivery of another family is no failure")

	// A misrouted delivery recorded after the watch's first read still fails it: the portal records
	// it once the first page has been served without it.
	reads := 0
	site.mu.Lock()
	site.consumer.deliveriesRead = func(subscriber string) {
		if reads++; reads == 1 {
			site.consumer.deliveries[subscriber] = append(site.consumer.deliveries[subscriber],
				map[string]any{"deliveryId": "d-2", "eventType": "application.created"})
		}
	}
	site.mu.Unlock()
	require.ErrorContains(t, steps.assertNoPortalDelivery(ctx, "sub-1", "application.*", 2), `"application.created" delivery (d-2)`)
	require.ErrorContains(t, steps.assertNoPortalDelivery(ctx, "sub-1", "application.created", 1), "did not ask for")
	require.NoError(t, steps.assertNoPortalDelivery(ctx, "sub-1", "application.updated", 1), "an exact type matches only itself")
	require.ErrorContains(t, steps.assertNoPortalDelivery(ctx, "sub-1", "application.*", 0), "at least a second")
}

func TestHasDeliveryNeedsTheDeliveryTheEventAndTheStatus(t *testing.T) {
	answer := func(status int, body string) *httpx.Response {
		return &httpx.Response{StatusCode: status, Body: []byte(body)}
	}
	mine := map[string]bool{"del-1": true, "del-2": true}
	list := `{"list":[{"deliveryId":"del-1","eventType":"application.created","status":"PENDING"},{"deliveryId":"del-2","eventType":"apikey.generated","status":"DELIVERED"},{"deliveryId":"del-9","eventType":"application.created","status":"DELIVERED"}]}`
	require.False(t, hasDelivery(answer(200, list), mine, "application.created", "DELIVERED", ""), "pending is not delivered, and another scenario's delivery does not count")
	require.False(t, hasDelivery(answer(200, list), mine, "application.deleted", "DELIVERED", ""), "another event")
	require.True(t, hasDelivery(answer(200, list), mine, "apikey.generated", "DELIVERED", ""))
	require.False(t, hasDelivery(answer(200, list), nil, "apikey.generated", "DELIVERED", ""), "no delivery of the scenario's received yet")
	require.False(t, hasDelivery(answer(200, `{"list":[]}`), mine, "apikey.generated", "DELIVERED", ""))
	require.False(t, hasDelivery(answer(404, list), mine, "apikey.generated", "DELIVERED", ""), "an error answer lists nothing")
	require.False(t, hasDelivery(answer(200, `not json`), mine, "apikey.generated", "DELIVERED", ""))
	failed := `{"list":[{"deliveryId":"del-1","eventType":"application.created","status":"FAILED","lastHttpStatus":500}]}`
	require.True(t, hasDelivery(answer(200, failed), mine, "application.created", "FAILED", "500"))
	require.True(t, hasDelivery(answer(200, failed), mine, "application.created", "FAILED", ""), "no status asked for")
	require.False(t, hasDelivery(answer(200, failed), mine, "application.created", "FAILED", "502"), "another status")
}

func TestWebhookSecretHashIsTheLabelledSHA3OfTheSecret(t *testing.T) {
	sum := sha3.Sum256([]byte("api-portal-webhook-secret-hash-v1:s3cret"))
	require.Equal(t, hex.EncodeToString(sum[:]), webhookSecretHash("s3cret"))
	require.NotEqual(t, webhookSecretHash("s3cret"), webhookSecretHash("other"))
	steps, ctx, _, _ := cloudSteps(t, nil)
	require.NoError(t, tcontext.Set(ctx, "secret", "s3cret"))
	require.NoError(t, steps.storeWebhookSecretHash(ctx, "${CTX:secret}", "expectedHash"))
	require.Equal(t, webhookSecretHash("s3cret"), optionalValue(ctx, "expectedHash"))
	require.ErrorContains(t, steps.storeWebhookSecretHash(ctx, "", "k"), "from a secret")
}

// sealWebhookField seals a value the way the API Portal does, for the tests to open.
func sealWebhookField(t *testing.T, secret, plain string, iv []byte) map[string]any {
	t.Helper()
	key, err := hkdf.Key(sha3.New256, []byte(secret), nil, webhookFieldKeyInfo, 32)
	require.NoError(t, err)
	block, err := aes.NewCipher(key)
	require.NoError(t, err)
	gcm, err := cipher.NewGCM(block)
	require.NoError(t, err)
	sealed := gcm.Seal(nil, iv, []byte(plain), nil)
	cut := len(sealed) - gcm.Overhead()
	return map[string]any{
		"iv":         base64.StdEncoding.EncodeToString(iv),
		"ciphertext": base64.StdEncoding.EncodeToString(sealed[:cut]),
		"tag":        base64.StdEncoding.EncodeToString(sealed[cut:]),
	}
}

func TestEncryptedWebhookFieldOpensOnlyWithItsSecret(t *testing.T) {
	iv := []byte("twelve-bytes")
	sealed := sealWebhookField(t, "s3cret", "the-key", iv)
	plain, err := openWebhookField("s3cret", sealed)
	require.NoError(t, err)
	require.Equal(t, "the-key", plain)
	_, err = openWebhookField("other", sealed)
	require.ErrorContains(t, err, "does not open")
	for _, part := range []string{"iv", "tag", "ciphertext"} {
		broken := maps.Clone(sealed)
		delete(broken, part)
		_, err = openWebhookField("s3cret", broken)
		require.ErrorContains(t, err, "has no "+part)
	}
	short := maps.Clone(sealed)
	short["iv"] = base64.StdEncoding.EncodeToString([]byte("short"))
	_, err = openWebhookField("s3cret", short)
	require.ErrorContains(t, err, "wrong length")

	steps, ctx, _, _ := cloudSteps(t, nil)
	body, err := json.Marshal(map[string]any{"encrypted_fields": []string{"key"}, "data": map[string]any{"key": sealed}})
	require.NoError(t, err)
	publishedResponse(t, steps, ctx, http.StatusOK, string(body))
	require.NoError(t, steps.assertWebhookFieldDecrypts(ctx, "data.key", "the-key", "s3cret"))
	require.ErrorContains(t, steps.assertWebhookFieldDecrypts(ctx, "data.key", "another-key", "s3cret"), "does not open to the expected value")
	require.ErrorContains(t, steps.assertWebhookFieldDecrypts(ctx, "data.token", "the-key", "s3cret"), `has no "data.token"`)
	require.ErrorContains(t, steps.assertWebhookFieldDecrypts(ctx, "encrypted_fields", "the-key", "s3cret"), "not an encrypted envelope")
	require.ErrorContains(t, steps.assertWebhookFieldDecrypts(ctx, "data.key", "the-key", ""), "with a secret")
}

func envelopeDelivery(eventType, eventID, deliveryID string) webhookDelivery {
	body := fmt.Sprintf(`{"event_id":%q,"event_type":%q,"occurred_at":"2026-12-01T10:00:00Z","org":{"ref_id":"org-1"},"encrypted_fields":[],"data":{"handle":"app-1"}}`,
		eventID, eventType)
	return webhookDelivery{Headers: map[string][]string{
		"Content-Type":             {"application/json"},
		"X-Api-Portal-Event":       {eventType},
		"X-Api-Portal-Event-Id":    {eventID},
		"X-Api-Portal-Delivery-Id": {deliveryID},
	}, Body: json.RawMessage(body)}
}

func TestWebhookEnvelopesNeedTheirEventInHeadersAndBody(t *testing.T) {
	good := []webhookDelivery{envelopeDelivery("application.created", "e1", "d1"), envelopeDelivery("application.deleted", "e2", "d2")}
	require.NoError(t, checkWebhookEnvelopes(good))
	broken := func(change func(*webhookDelivery)) []webhookDelivery {
		d := envelopeDelivery("application.created", "e1", "d1")
		d.Headers = maps.Clone(d.Headers)
		change(&d)
		return []webhookDelivery{d}
	}
	cases := map[string]func(*webhookDelivery){
		"Content-Type":             func(d *webhookDelivery) { d.Headers["Content-Type"] = []string{"text/plain"} },
		"X-Api-Portal-Event is":    func(d *webhookDelivery) { d.Headers["X-Api-Portal-Event"] = []string{"application.updated"} },
		"X-Api-Portal-Event-Id is": func(d *webhookDelivery) { d.Headers["X-Api-Portal-Event-Id"] = []string{"e9"} },
		"Delivery-Id is missing":   func(d *webhookDelivery) { delete(d.Headers, "X-Api-Portal-Delivery-Id") },
		"not RFC 3339": func(d *webhookDelivery) {
			d.Body = []byte(strings.Replace(string(d.Body), "2026-12-01T10:00:00Z", "yesterday", 1))
		},
		"org.ref_id is missing": func(d *webhookDelivery) { d.Body = []byte(strings.Replace(string(d.Body), `"org-1"`, `""`, 1)) },
		"encrypted_fields is not": func(d *webhookDelivery) {
			d.Body = []byte(strings.Replace(string(d.Body), `"encrypted_fields":[]`, `"encrypted_fields":null`, 1))
		},
		"data is not an object": func(d *webhookDelivery) {
			d.Body = []byte(strings.Replace(string(d.Body), `{"handle":"app-1"}`, `[]`, 1))
		},
		"no event_id":           func(d *webhookDelivery) { d.Body = []byte(strings.Replace(string(d.Body), `"e1"`, `""`, 1)) },
		"not an event envelope": func(d *webhookDelivery) { d.Body = []byte(`[]`) },
	}
	for want, change := range cases {
		require.ErrorContains(t, checkWebhookEnvelopes(broken(change)), want)
	}
	repeated := []webhookDelivery{envelopeDelivery("application.created", "e1", "d1"), envelopeDelivery("application.deleted", "e2", "d1")}
	require.ErrorContains(t, checkWebhookEnvelopes(repeated), "repeats another delivery's")
	typed := func(eventTypes ...string) []webhookDelivery {
		var out []webhookDelivery
		for _, eventType := range eventTypes {
			out = append(out, webhookDelivery{Body: json.RawMessage(`{"event_type":"` + eventType + `"}`)})
		}
		return out
	}
	require.NoError(t, checkWebhookEventTypes(typed("b.deleted", "b.created", "b.updated"), []string{"b.created", " b.updated", "b.deleted "}))
	require.ErrorContains(t, checkWebhookEventTypes(typed("b.created", "b.created", "b.deleted"), []string{"b.created", "b.updated", "b.deleted"}),
		"want [b.created b.deleted b.updated]")
}

func TestWebhookEnvelopeStepCountsTheScenariosDeliveriesOfAMarker(t *testing.T) {
	var deliveries []webhookDelivery
	mock := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Empty(t, r.URL.Query().Get("eventType"), "every event type is read")
		writeJSON(w, http.StatusOK, deliveries)
	}))
	defer mock.Close()
	t.Setenv(webhookReceiverEnv, mock.URL)
	webhookPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { webhookPollInterval = 2 * time.Second })
	steps, ctx, _, _ := cloudSteps(t, nil)
	steps.client = httpx.NewClient(httpx.Options{Timeout: 5 * time.Second, InsecureSkipVerify: true})
	require.NoError(t, steps.useWebhookReceiver(ctx))

	other := envelopeDelivery("application.created", "e0", "d0")
	other.Body = json.RawMessage(strings.Replace(string(other.Body), "app-1", "app-of-another", 1))
	deliveries = []webhookDelivery{other, envelopeDelivery("application.created", "e1", "d1"), envelopeDelivery("application.deleted", "e2", "d2")}
	require.NoError(t, steps.assertWebhookEnvelopes(ctx, "app-1", 2, ""))
	require.ErrorContains(t, steps.assertWebhookEnvelopes(ctx, "app-1", 1, ""), "2 deliveries contain")
	require.ErrorContains(t, steps.assertWebhookEnvelopes(ctx, "app-1", 0, ""), "positive count")
}

func TestPortalEventStatusWaitsAndAnEventListsItsDeliveries(t *testing.T) {
	site := newFakePortalSite(t)
	site.users[portalAdminUsername] = "Right-Pw9!"
	steps, ctx := signInSteps(t, site)
	webhookPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { webhookPollInterval = 2 * time.Second })
	require.ErrorContains(t, steps.awaitPortalEventStatus(ctx, "ev-1", "FAILED"), "has not signed in")
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminUsername, portalAdminUsername))
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminPassword, "Right-Pw9!"))
	require.NoError(t, steps.signInPortalAdmin(ctx))

	site.consumer.events = map[string]map[string]any{
		"ev-1": {"eventType": "application.created", "status": "ALL_DELIVERED", "deliveries": []any{
			map[string]any{"targetUrl": "https://mock/p/webhook", "status": "DELIVERED"},
		}},
		"ev-2": {"eventType": "application.created", "status": "FAILED"},
	}
	require.NoError(t, steps.awaitPortalEventStatus(ctx, "ev-1", "ALL_DELIVERED"))
	require.NoError(t, steps.assertResponseReports(ctx, valuesTable(t, []string{"eventType", "application.created"})), "the event is published")
	require.NoError(t, steps.assertEventDelivery(ctx, "https://mock/p/webhook", "DELIVERED"))
	require.ErrorContains(t, steps.assertEventDelivery(ctx, "https://mock/p/webhook", "FAILED"), "no delivery to")
	require.ErrorContains(t, steps.assertEventDelivery(ctx, "https://mock/other/webhook", "DELIVERED"), "no delivery to")

	reads := site.consumer.eventReads["ev-2"]
	require.ErrorContains(t, steps.awaitPortalEventStatus(ctx, "ev-2", "ALL_DELIVERED"), "settled on FAILED")
	require.Equal(t, reads+1, site.consumer.eventReads["ev-2"], "a settled event is not asked again")
	_, err := httpx.Published(ctx)
	require.Error(t, err, "a refused wait leaves no answer published")
}

func TestOAuth2MockGivesTheScenarioAPartitionOfItsOwn(t *testing.T) {
	t.Setenv(oauth2MockEnv, "https://mock.example.test/oauth2/")
	steps, ctx, _, _ := cloudSteps(t, nil)
	require.NoError(t, steps.useOAuth2Mock(ctx))
	partition := optionalValue(ctx, keyOAuth2Partition)
	require.True(t, strings.HasPrefix(partition, "syn-oauth"), partition)
	require.Equal(t, "https://mock.example.test/oauth2/"+partition, optionalValue(ctx, keyOAuth2MockURL))
	t.Setenv(oauth2MockEnv, "http://mock.example.test/oauth2")
	require.ErrorContains(t, steps.useOAuth2Mock(ctx), "must be an https URL")
}

func TestImportConsumerOAuth2KeysRegistersTheKeysAndKeepsTheirID(t *testing.T) {
	_, steps, ctx, registry := consumerSteps(t)
	require.NoError(t, steps.importConsumerOAuth2Keys(ctx, "test-client", "thunder", "switchKeyId"))
	id := optionalValue(ctx, "switchKeyId")
	require.NotEmpty(t, id)
	require.Contains(t, pendingOf(registry, kindConsumerOAuth2Key), id)
	require.Len(t, pendingOf(registry, kindConsumerOAuth2KeysNamed), 1, "the client is registered by name before the create")
	require.Error(t, steps.importConsumerOAuth2Keys(ctx, "test-client", "unknown-km", "other"), "a refused import fails the step")
	require.ErrorContains(t, steps.importConsumerOAuth2Keys(ctx, "", "thunder", "other"), "for a client from a key manager")
}

func TestKeyMappingIsRegisteredUnderItsApplication(t *testing.T) {
	steps, ctx, _, registry := cloudSteps(t, nil)
	require.ErrorContains(t, steps.registerConsumerKeyMapping(ctx, "map-1", ""), keyConsumerApplicationID)
	require.NoError(t, tcontext.Set(ctx, keyConsumerApplicationID, "app-1"))
	require.NoError(t, steps.registerConsumerKeyMapping(ctx, "map-1", ""))
	require.Equal(t, []string{"app-1/map-1"}, pendingOf(registry, kindConsumerKeyMapping))
	require.ErrorContains(t, steps.registerConsumerKeyMapping(ctx, "a/b", ""), "named by its id")
	require.NoError(t, steps.registerConsumerKeyMapping(ctx, "map-2", "other-app"))
	require.Contains(t, pendingOf(registry, kindConsumerKeyMapping), "other-app/map-2")
	require.ErrorContains(t, steps.registerConsumerKeyMapping(ctx, "map-3", "a/b"), "named by its handle")
	path, err := keyMappingPath("app-1/map 1")
	require.NoError(t, err)
	require.Equal(t, "/applications/app-1/oauth-keys/map%201", path)
	_, err = keyMappingPath("app-1")
	require.ErrorContains(t, err, "names no application and mapping")
}

func TestListItemStepsFindTheItemByAField(t *testing.T) {
	steps, ctx, _, _ := cloudSteps(t, nil)
	publishedResponse(t, steps, ctx, http.StatusOK, `{"list":[{"id":"km-1","type":"provision","n":3,"tags":["x"],"version":"1.0"},{"id":"km-2"}]}`)
	require.NoError(t, steps.assertListHoldsItem(ctx, "list", "should", "id", "km-1"))
	require.NoError(t, steps.assertListHoldsItem(ctx, "list", "should not", "id", "km-3"))
	require.ErrorContains(t, steps.assertListHoldsItem(ctx, "list", "should", "id", "km-3"), "holds no item")
	require.NoError(t, tcontext.Set(ctx, "missingKm", "km-3"))
	require.ErrorContains(t, steps.assertListHoldsItem(ctx, "list", "should", "id", "${CTX:missingKm}"), `holds no item with id "km-3"`,
		"the failure names the value that was looked for")
	require.NoError(t, steps.assertListHoldsItem(ctx, "list", "should not", "id", "${CTX:missingKm}"))
	require.ErrorContains(t, steps.assertListHoldsItem(ctx, "list", "should not", "id", "km-1"), "holds an item")
	require.NoError(t, steps.assertListItemReports(ctx, "list", "id", "km-1", valuesTable(t, []string{"type", "provision"}, []string{"n", "3"})))
	require.ErrorContains(t, steps.assertListItemReports(ctx, "list", "id", "km-1", valuesTable(t, []string{"type", "import"})), "type is provision, want import")
	require.NoError(t, steps.assertListItemReports(ctx, "list", "id", "km-1", valuesTable(t, []string{"tags", `["x"]`}, []string{"version", "1.0"})),
		"an array cell is compared as JSON, as the response table does, and a text field by its text")
	require.ErrorContains(t, steps.assertListItemReports(ctx, "list", "id", "km-1", valuesTable(t, []string{"tags", `["y"]`})), "tags is [x]")
	require.ErrorContains(t, steps.assertListItemReports(ctx, "list", "id", "km-2", valuesTable(t, []string{"type", "provision"})), "type is <nil>")
	require.ErrorContains(t, steps.assertListItemReports(ctx, "list", "id", "km-9", valuesTable(t, []string{"type", "provision"})), "holds no item")
	require.ErrorContains(t, steps.assertListHoldsItem(ctx, "items", "should", "id", "km-1"), `has no list "items"`)
	publishedResponse(t, steps, ctx, http.StatusOK, `not json`)
	require.ErrorContains(t, steps.assertListHoldsItem(ctx, "list", "should not", "id", "km-1"), "not JSON")
}

func TestFieldMatchesAnAnchoredPattern(t *testing.T) {
	steps, ctx, _, _ := cloudSteps(t, nil)
	publishedResponse(t, steps, ctx, http.StatusCreated, `{"id":"0f1e2d3c-4b5a-6978-8a9b-0c1d2e3f4a5b","n":1,"total":12,"page":{"x":1}}`)
	uuid := "[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}"
	require.NoError(t, steps.assertFieldMatches(ctx, "field", "id", uuid))
	require.ErrorContains(t, steps.assertFieldMatches(ctx, "field", "id", "[0-9a-f]{8}"), "does not match", "the pattern must match the whole value")
	require.NoError(t, steps.assertFieldMatches(ctx, "number", "total", "([3-9]|[1-9][0-9]+)"), "a number is matched as it is written")
	require.ErrorContains(t, steps.assertFieldMatches(ctx, "number", "n", "([3-9]|[1-9][0-9]+)"), "does not match")
	require.ErrorContains(t, steps.assertFieldMatches(ctx, "field", "total", ".*"), "has no text total", "a number is not text")
	require.ErrorContains(t, steps.assertFieldMatches(ctx, "number", "id", ".*"), "has no number id", "text is not a number")
	require.ErrorContains(t, steps.assertFieldMatches(ctx, "field", "page", ".*"), "has no text page")
	require.ErrorContains(t, steps.assertFieldMatches(ctx, "field", "missing", uuid), "has no text missing")
	require.ErrorContains(t, steps.assertFieldMatches(ctx, "field", "id", "("), "invalid pattern")
	publishedResponse(t, steps, ctx, http.StatusOK, `{"pagination":{"total":"12"}}`)
	require.ErrorContains(t, steps.assertFieldMatches(ctx, "number", "pagination.total", "([3-9]|[1-9][0-9]+)"), "has no number",
		"a total sent as text is a type regression")
}

func TestUpstreamURLOverrideKeepsTheUpstreamsOtherSettings(t *testing.T) {
	_, ctx, _, _ := cloudSteps(t, nil)
	definition := map[string]any{"upstream": map[string]any{
		"main":    map[string]any{"url": "https://old.example.test", "auth": map[string]any{"type": "api-key", "header": "X-Key"}},
		"sandbox": map[string]any{"url": "https://sandbox.example.test"},
	}}
	require.NoError(t, applyAPIOverrides(ctx, definition, map[string]string{"upstreamUrl": "https://new.example.test"}))
	require.Equal(t, map[string]any{
		"main":    map[string]any{"url": "https://new.example.test", "auth": map[string]any{"type": "api-key", "header": "X-Key"}},
		"sandbox": map[string]any{"url": "https://sandbox.example.test"},
	}, definition["upstream"])

	created := map[string]any{"upstream": map[string]any{"main": map[string]string{"url": "https://backend.example.test"}}}
	require.NoError(t, applyAPIOverrides(ctx, created, map[string]string{"upstreamUrl": "https://new.example.test"}))
	require.Equal(t, map[string]any{"main": map[string]any{"url": "https://new.example.test"}}, created["upstream"])

	bare := map[string]any{}
	require.NoError(t, applyAPIOverrides(ctx, bare, map[string]string{"upstreamUrl": "https://new.example.test"}))
	require.Equal(t, map[string]any{"main": map[string]any{"url": "https://new.example.test"}}, bare["upstream"])
}

func TestNamedPortalResourcesAreRegisteredByCollectionAndName(t *testing.T) {
	steps, ctx, local, registry := cloudSteps(t, nil)
	local.Set("name", "syn-handle-1")
	require.NoError(t, steps.registerNamedPortalResources(ctx, "/webhook-subscribers/", "${CTX:name}"))
	require.Equal(t, []string{"/webhook-subscribers?syn-handle-1"}, pendingOf(registry, kindPortalAdminNamed))
	require.ErrorContains(t, steps.registerNamedPortalResources(ctx, "/", "x"), "a collection such as /views")
	require.ErrorContains(t, steps.registerNamedPortalResources(ctx, "/a/b", "x"), "a collection such as /views")
	require.ErrorContains(t, steps.registerNamedPortalResources(ctx, "/views", " "), "a display name")
}

func TestContentZipBuildsEachVariantInOneWrapperFolder(t *testing.T) {
	names := func(variant string) []string {
		archive, err := contentZip(variant)
		require.NoError(t, err, variant)
		reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
		require.NoError(t, err, variant)
		out := []string{}
		for _, file := range reader.File {
			out = append(out, file.Name)
		}
		return out
	}
	require.Equal(t, []string{"bundle/web/api-content.hbs", "bundle/web/api-icon.png"}, names("default"))
	require.Equal(t, []string{"bundle/web/api-content.hbs", "bundle/web/api-icon.png", "bundle/docs/HowTo/setup.md", "bundle/docs/overview.md"}, names("with-docs"))
	require.Equal(t, []string{"bundle/readme.txt"}, names("no-content-dirs"))
	require.Equal(t, []string{"bundle/web/api-icon.png", "bundle/docs/HowTo/extra.md"}, names("replace-and-add"))
	require.Contains(t, names("skips"), "bundle/web/run.sh")
	require.Len(t, names("alternate"), 2)
	for variant, size := range map[string]int{"near-limit": uploadNearLimitBytes, "oversized": uploadOversizedBytes} {
		archive, err := contentZip(variant)
		require.NoError(t, err, variant)
		reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
		require.NoError(t, err, variant)
		require.Equal(t, "bundle/web/large.png", reader.File[2].Name, variant)
		require.Equal(t, uint64(size), reader.File[2].UncompressedSize64, variant)
		require.Equal(t, zip.Store, reader.File[2].Method, "stored, so the upload is as large as the file")
	}
	require.Greater(t, uploadOversizedBytes, 10<<20)
	require.Less(t, uploadNearLimitBytes, 10<<20)
	_, err := contentZip("no-such-variant")
	require.ErrorContains(t, err, "unknown API content variant")
}

func TestBodyComparisonStepsCompareExactBytes(t *testing.T) {
	steps, ctx, _, _ := cloudSteps(t, nil)
	icon, err := hex.DecodeString(contentIconPNG)
	require.NoError(t, err)
	require.NoError(t, steps.funnel.Publish(ctx, &httpx.Response{StatusCode: http.StatusOK, Body: icon}))
	require.NoError(t, steps.assertBodyHex(ctx, contentIconPNG))
	require.ErrorContains(t, steps.assertBodyHex(ctx, contentAlternateIconPNG), "differ")
	require.NoError(t, steps.storeResponseBody(ctx, "originalImage"))
	require.NoError(t, steps.assertBodyStored(ctx, "originalImage"))
	alternate, err := hex.DecodeString(contentAlternateIconPNG)
	require.NoError(t, err)
	require.NoError(t, steps.funnel.Publish(ctx, &httpx.Response{StatusCode: http.StatusOK, Body: alternate}))
	require.ErrorContains(t, steps.assertBodyStored(ctx, "originalImage"), "differ")
	require.ErrorContains(t, steps.assertBodyStored(ctx, "missing"), "missing")
}

func TestArchiveEntryIsFoundAtItsPathBelowTheWrapper(t *testing.T) {
	files := map[string][]byte{"view-1/layout/main.hbs": nil, "view-1/images/logo.png": nil, "top.txt": nil}
	require.NoError(t, checkArchiveEntry(files, true, "layout/main.hbs"))
	require.NoError(t, checkArchiveEntry(files, true, "top.txt"))
	require.NoError(t, checkArchiveEntry(files, false, "images/brand-mark.png"))
	require.NoError(t, checkArchiveEntry(files, false, "main.hbs"), "a path names the folders below the wrapper")
	require.ErrorContains(t, checkArchiveEntry(files, false, "layout/main.hbs"), "want \"layout/main.hbs\" held false")
	require.ErrorContains(t, checkArchiveEntry(files, true, "styles/main.css"), "held true")
}

func TestImageFixturesAreValidAndDistinct(t *testing.T) {
	decoded := map[string][]byte{}
	for name, fixture := range map[string]string{"icon": contentIconPNG, "alternate": contentAlternateIconPNG, "theme": themeImagePNG} {
		image, err := hex.DecodeString(fixture)
		require.NoError(t, err, name)
		_, err = png.Decode(bytes.NewReader(image))
		require.NoError(t, err, name)
		decoded[name] = image
	}
	require.NotEqual(t, decoded["icon"], decoded["alternate"], "a replaced icon can be told apart")
	icon, err := hex.DecodeString(themeIconICO)
	require.NoError(t, err)
	require.Equal(t, []byte{0, 0, 1, 0, 1, 0}, icon[:6], "an icon directory with one image")
	size, offset := binary.LittleEndian.Uint32(icon[14:18]), binary.LittleEndian.Uint32(icon[18:22])
	require.Equal(t, len(icon), int(offset+size), "the directory names exactly the image that follows it")
	_, err = png.Decode(bytes.NewReader(icon[offset:]))
	require.NoError(t, err)
}

func TestExportedThemeMustHoldEveryUploadedFileBelowItsWrapper(t *testing.T) {
	uploaded, err := themeZip("default")
	require.NoError(t, err)
	exported := func(files map[string]string) []byte {
		var out bytes.Buffer
		archive := zip.NewWriter(&out)
		for name, content := range files {
			file, err := archive.Create(name)
			require.NoError(t, err)
			_, err = file.Write([]byte(content))
			require.NoError(t, err)
		}
		require.NoError(t, archive.Close())
		return out.Bytes()
	}
	image, err := hex.DecodeString(themeImagePNG)
	require.NoError(t, err)
	good := exported(map[string]string{"view-1/styles/main.css": themeCSS, "view-1/images/brand-mark.png": string(image), "extra.txt": "x"})
	require.NoError(t, checkExportedTheme(good, uploaded))
	require.NoError(t, checkExportedTheme(exported(map[string]string{"styles/main.css": themeCSS, "images/brand-mark.png": string(image)}), uploaded),
		"a theme at the export's root is the same theme")
	require.ErrorContains(t, checkExportedTheme(exported(map[string]string{"view/extra/styles/main.css": themeCSS, "view/extra/images/brand-mark.png": string(image)}), uploaded),
		"has no file", "a theme two directories down is not where the view reads it")
	require.ErrorContains(t, checkExportedTheme(exported(map[string]string{"styles/main.css": themeCSS}), uploaded), "has no file")
	require.ErrorContains(t, checkExportedTheme(exported(map[string]string{"styles/main.css": "body{}", "images/brand-mark.png": string(image)}), uploaded), "differs")
	require.ErrorContains(t, checkExportedTheme([]byte("not a zip"), uploaded), "not a usable archive")
	slip, err := themeZip("zip-slip")
	require.NoError(t, err)
	_, err = readThemeArchive(slip)
	require.ErrorContains(t, err, "outside the archive root")
	var twice bytes.Buffer
	archive := zip.NewWriter(&twice)
	for _, content := range []string{"body{}", themeCSS} {
		file, err := archive.Create("view-1/styles/main.css")
		require.NoError(t, err)
		_, err = file.Write([]byte(content))
		require.NoError(t, err)
	}
	require.NoError(t, archive.Close())
	require.ErrorContains(t, checkExportedTheme(twice.Bytes(), uploaded), "twice", "a later copy cannot hide an earlier one")
	var large bytes.Buffer
	archive = zip.NewWriter(&large)
	for i := range maxThemeArchiveBytes/maxThemeEntryBytes + 1 {
		file, err := archive.Create(fmt.Sprintf("images/%d.png", i))
		require.NoError(t, err)
		_, err = file.Write(make([]byte, maxThemeEntryBytes))
		require.NoError(t, err)
	}
	require.NoError(t, archive.Close())
	_, err = readThemeArchive(large.Bytes())
	require.ErrorContains(t, err, "in all", "each entry is within its limit, but not all of them together")
	for _, variant := range []string{"favicon", "new", "old", "unsupported", "scripts-only", "with-script", "script-in-template"} {
		_, err := themeZip(variant)
		require.NoError(t, err, variant)
	}
	oversized, err := themeZip("oversized")
	require.NoError(t, err)
	require.Greater(t, len(oversized), themeOversizedBytes, "the oversized theme is past the limit on the wire")
	_, err = themeZip("no-such-variant")
	require.ErrorContains(t, err, "unknown theme variant")
}

func TestServiceAccountWhoseAnswerNamesNoIdIsFoundByItsName(t *testing.T) {
	steps, ctx, registry, platform := serviceAccountSteps(t)
	platform.createBody, platform.listSuffix = `{"clientSecret":"apsa_leak"}`, "-x7k2"
	err := steps.createServiceAccount(ctx, "ap_service_account")
	require.ErrorContains(t, err, "names no id")
	require.NotContains(t, err.Error(), "apsa_leak")
	name := optionalValue(ctx, keyServiceAccountID)
	require.Equal(t, []string{name + "-x7k2"}, pendingOf(registry, kindServiceAccount),
		"the test's account is registered under the suffixed id the platform gave, and the guess is dropped")

	// When the account cannot be found, the step says it may be left behind.
	platform.listSuffix = ""
	err = steps.createServiceAccount(ctx, "ap_service_account")
	require.ErrorContains(t, err, "names no id")
	require.ErrorContains(t, err, "may be left behind")
}

func TestEachScenarioNamesItsOwnPlans(t *testing.T) {
	steps, ctx, registry, _ := planSteps(t, map[string]any{"name": "Randil", "sub": "user-1"})
	require.NoError(t, steps.submitPlan(ctx, "A", valuesTable(t, []string{"status", "ACTIVE"})))
	first := optionalValue(ctx, keyPlanWord)
	require.NotEmpty(t, first)

	forgetScenarioPlans(ctx) // what the scenario Before hook does
	require.Empty(t, optionalValue(ctx, keyPlanWord))
	require.NoError(t, steps.submitPlan(ctx, "A", valuesTable(t, []string{"status", "ACTIVE"})),
		"a later scenario of the runner may name its own plan A")
	require.NotEqual(t, first, optionalValue(ctx, keyPlanWord), "and searches its own word")
	require.Len(t, pendingOf(registry, cleanup.KindSubscriptionPlan), 2, "the earlier plan stays registered")
}

func TestDuplicatePlanAfterARefusedCreateIsRegistered(t *testing.T) {
	steps, ctx, registry, platform := planSteps(t, map[string]any{"name": "Randil", "sub": "user-1"})
	platform.createStatus = http.StatusBadRequest
	require.NoError(t, steps.submitPlan(ctx, "A", valuesTable(t, []string{"status", "ACTIVE"})))
	require.Empty(t, pendingOf(registry, cleanup.KindSubscriptionPlan), "a refused create stores nothing")

	platform.createStatus = http.StatusCreated
	require.NoError(t, steps.submitDuplicatePlan(ctx, "A", valuesTable(t, []string{"status", "ACTIVE"})))
	id, err := planID(ctx, "A")
	require.NoError(t, err)
	require.Equal(t, []string{id}, pendingOf(registry, cleanup.KindSubscriptionPlan), "the duplicate may be the create that stored it")
	require.NoError(t, steps.submitDuplicatePlan(ctx, "A", valuesTable(t, []string{"status", "ACTIVE"})))
	require.Equal(t, []string{id}, pendingOf(registry, cleanup.KindSubscriptionPlan), "a repeated registration is one")
}

func TestTimeoutWindowRejectsATimeoutThatDoubled(t *testing.T) {
	floor, ceiling := timeoutWindow(5)
	require.Equal(t, 4750*time.Millisecond, floor)
	require.Equal(t, 8*time.Second, ceiling)
	require.Less(t, ceiling, 10*time.Second, "an answer after twice the timeout does not count")
	for _, seconds := range []int{1, 2, 3} {
		_, ceiling := timeoutWindow(seconds)
		require.Less(t, ceiling, 2*time.Duration(seconds)*time.Second, "a short timeout that doubled does not count either: %ds", seconds)
	}
	_, ceiling = timeoutWindow(2)
	require.Equal(t, 3800*time.Millisecond, ceiling)
}

func TestPortalAdministratorCreatesAPortalAPIRegisteredBeforeTheCall(t *testing.T) {
	site := newFakePortalSite(t)
	site.users[portalAdminUsername] = "Right-Pw9!"
	steps, ctx := signInSteps(t, site)
	registry, err := cleanup.Of(ctx)
	require.NoError(t, err)
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminUsername, portalAdminUsername))
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminPassword, "Right-Pw9!"))
	require.NoError(t, steps.signInPortalAdmin(ctx))
	require.NoError(t, tcontext.Set(ctx, "apiId", "syn-handle-1"))
	// What is registered for cleanup as each create arrives: an API the portal commits is tracked
	// even when its answer is lost.
	var registeredAtCall [][]string
	site.consumer.onPortalAPICreate = func() {
		registeredAtCall = append(registeredAtCall, pendingOf(registry, kindPortalAdminResource))
	}

	// A definition past the limit is refused, and nothing stays registered.
	require.NoError(t, steps.createPortalAPI(ctx, "${CTX:apiId}", "rest oversized", "", portalAPIPublicEndpoint))
	require.Equal(t, http.StatusRequestEntityTooLarge, publishedStatusOf(t, ctx), "the refusal is published for the scenario to assert")
	require.Empty(t, pendingOf(registry, kindPortalAdminResource))
	require.Equal(t, []int{uploadOversizedBytes}, site.consumer.definitionSizes, "the definition is exactly the fixture's size")

	// One just under it is created with the scenario's id, endpoints and sandbox, and registered.
	require.NoError(t, steps.createPortalAPI(ctx, "${CTX:apiId}", "rest near-limit", "http://169.254.169.254/latest", portalAPIPublicEndpoint))
	require.Equal(t, http.StatusCreated, publishedStatusOf(t, ctx))
	require.Equal(t, []string{"/apis/syn-handle-1"}, pendingOf(registry, kindPortalAdminResource))
	require.Equal(t, [][]string{{"/apis/syn-handle-1"}, {"/apis/syn-handle-1"}}, registeredAtCall[:2],
		"each create is registered before the portal sees it")
	require.Equal(t, uploadNearLimitBytes, site.consumer.definitionSizes[1])
	created := site.consumer.portalAPIs["syn-handle-1"]
	require.Equal(t, "REST", created["type"])
	require.Equal(t, map[string]any{"productionURL": portalAPIPublicEndpoint, "sandboxURL": "http://169.254.169.254/latest"}, created["endPoints"])

	require.NoError(t, steps.createPortalAPI(ctx, "syn-handle-2", "rest", "", portalAPIPublicEndpoint))
	require.Equal(t, portalAPISandboxDefault, site.consumer.portalAPIs["syn-handle-2"]["endPoints"].(map[string]any)["sandboxURL"])
	// A second create with an existing id is refused, and the existing API stays registered.
	require.NoError(t, steps.createPortalAPI(ctx, "syn-handle-2", "rest", "", portalAPIPublicEndpoint))
	require.Equal(t, http.StatusConflict, publishedStatusOf(t, ctx))
	require.Contains(t, pendingOf(registry, kindPortalAdminResource), "/apis/syn-handle-2")
	// A repeat create the portal refuses with another status keeps the first create's record too.
	require.NoError(t, steps.createPortalAPI(ctx, "syn-handle-2", "rest oversized", "", portalAPIPublicEndpoint))
	require.Equal(t, http.StatusRequestEntityTooLarge, publishedStatusOf(t, ctx))
	require.Contains(t, pendingOf(registry, kindPortalAdminResource), "/apis/syn-handle-2",
		"a refused repeat create does not drop the record of the API the first create made")
	// The table may not send an id other than the step's, which is the one registered for cleanup.
	calls := len(site.consumer.definitionSizes)
	require.ErrorContains(t, steps.writePortalAPIWith(ctx, "portal administrator", "creates", "syn-handle-4", "rest",
		valuesTable(t, []string{"id", "syn-handle-other"})), "give the id in the step")
	require.Len(t, site.consumer.definitionSizes, calls, "nothing reaches the portal")
	require.NotContains(t, pendingOf(registry, kindPortalAdminResource), "/apis/syn-handle-4")
	require.ErrorContains(t, steps.createPortalAPI(ctx, "a/b", "rest", "", portalAPIPublicEndpoint), "without a slash")
	require.ErrorContains(t, steps.createPortalAPI(ctx, "x", "bogus", "", portalAPIPublicEndpoint), "unknown portal API definition")

	t.Setenv(backendEnv, "https://testbench.example.com/backend/")
	require.NoError(t, steps.createPortalAPIOnTestbench(ctx, "syn-handle-3", "rest", "http://127.0.0.1:9243/x"))
	require.Equal(t, map[string]any{"productionURL": "https://testbench.example.com/backend", "sandboxURL": "http://127.0.0.1:9243/x"},
		site.consumer.portalAPIs["syn-handle-3"]["endPoints"])
	require.Equal(t, "https://testbench.example.com/backend", optionalValue(ctx, keyPortalAPIProductionURL))
}

func TestConsumerRequestsAPortalPageWithAHeader(t *testing.T) {
	var seen http.Header
	var path string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen, path = r.Header.Clone(), r.URL.Path
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "invalid_request"})
	}))
	defer server.Close()
	steps, ctx, local, _ := cloudSteps(t, nil)
	steps.funnel = httpx.NewFunnel(httpx.NewClient(httpx.Options{Timeout: 5 * time.Second, InsecureSkipVerify: true}), 0, 0)
	steps.client = steps.funnel.Client()
	portal, err := url.Parse(server.URL)
	require.NoError(t, err)
	browser, err := newPortalBrowser(steps.client, portal)
	require.NoError(t, err)
	browser.jar.SetCookies(portal, []*http.Cookie{{Name: "session", Value: "consumer"}})
	local.Set(keyPortalBrowser, browser)

	target := "/api-portal/acme/views/default/api/a/tryout-proxy/http://169.254.169.254/latest/meta-data/"
	require.NoError(t, steps.consumerRequestsFromPortalWithHeader(ctx, target, "Sec-Fetch-Site", "same-origin"))
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusUnprocessableEntity), "the answer is published")
	require.Equal(t, "same-origin", seen.Get("Sec-Fetch-Site"))
	require.Equal(t, target, path, "the target URL in the path reaches the portal unchanged")
	require.Equal(t, "session=consumer", seen.Get("Cookie"), "the consumer's session goes with it")
	require.NoError(t, steps.consumerRequestsFromPortal(ctx, target))
	require.Empty(t, seen.Get("Sec-Fetch-Site"), "without the header step, none is sent")
	require.ErrorContains(t, steps.consumerRequestsFromPortalWithHeader(ctx, "/x", " ", "v"), "needs a name")
}

func TestPaddedDefinitionsStraddleTheUploadLimit(t *testing.T) {
	near, _, _, err := portalDefinition("rest near-limit")
	require.NoError(t, err)
	over, name, contentType, err := portalDefinition("rest oversized")
	require.NoError(t, err)
	require.Len(t, near, uploadNearLimitBytes)
	require.Len(t, over, uploadOversizedBytes)
	require.Equal(t, "definition.json", name)
	require.Equal(t, "application/json", contentType)
	require.True(t, json.Valid(over), "a padded definition is still a JSON document")
	archive, err := themeZip("near-limit")
	require.NoError(t, err)
	reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	require.NoError(t, err)
	require.Equal(t, uint64(uploadNearLimitBytes), reader.File[2].UncompressedSize64)
}

func TestConsumerCreatesApplicationsUnderTheirOwnOrADerivedHandle(t *testing.T) {
	_, steps, ctx, registry := consumerSteps(t)
	require.NoError(t, steps.createNamedApplication(ctx, "appId", valuesTable(t,
		[]string{"id", "app-1"}, []string{"displayName", "Orders"}, []string{"description", "d"})))
	require.Equal(t, http.StatusCreated, publishedStatusOf(t, ctx), "the answer is published for the scenario to assert")
	require.Equal(t, "app-1", optionalValue(ctx, "appId"))
	require.Contains(t, scenarioPending(registry), "portal-application:app-1")

	// A create the portal refuses as a conflict leaves the existing application registered.
	require.NoError(t, steps.createNamedApplication(ctx, "again", valuesTable(t,
		[]string{"id", "app-1"}, []string{"displayName", "Again"})))
	require.Equal(t, http.StatusConflict, publishedStatusOf(t, ctx))
	require.Contains(t, scenarioPending(registry), "portal-application:app-1")

	// Without an id, the handle the portal derives from the name is kept and registered.
	require.NoError(t, steps.createNamedApplication(ctx, "derived", valuesTable(t,
		[]string{"displayName", "Orders_App Name X1"}, []string{"description", "d"})))
	require.Equal(t, "orders-app-name-x1", optionalValue(ctx, "derived"))
	require.Contains(t, scenarioPending(registry), "portal-application:orders-app-name-x1")

	require.ErrorContains(t, steps.createNamedApplication(ctx, " ", valuesTable(t, []string{"displayName", "x"})), "stored under a key")
}

func TestConsumerGeneratesAnAPIKeyForAPortalAPIAndKeepsOnlyItsID(t *testing.T) {
	site, steps, ctx, registry := consumerSteps(t)
	require.NoError(t, tcontext.Set(ctx, "apiId", "api-1"))
	require.NoError(t, steps.generatePortalAPIKey(ctx, "${CTX:apiId}", "firstKeyId"))
	id := optionalValue(ctx, "firstKeyId")
	require.NotEmpty(t, id)
	require.Contains(t, site.consumer.keys, id)
	_, err := httpx.Published(ctx)
	require.Error(t, err, "the answer that carries the key is never published")
	require.Contains(t, scenarioPending(registry), "portal-api-keys:api-1")
	require.ErrorContains(t, steps.generatePortalAPIKey(ctx, "no-such-api", "k"), "404")
	require.ErrorContains(t, steps.generatePortalAPIKey(ctx, "api-1", " "), "stored under a key")
}

func TestListLengthAndOmittedFieldSteps(t *testing.T) {
	steps, ctx, _, _ := cloudSteps(t, nil)
	publishedResponse(t, steps, ctx, http.StatusOK, `{"list":[{"id":"k-1","appId":null,"status":"ACTIVE"},{"id":"k-2","key":"secret"}]}`)
	require.NoError(t, steps.assertListLength(ctx, "list", 2))
	require.ErrorContains(t, steps.assertListLength(ctx, "list", 3), "holds 2 items, want 3")
	require.ErrorContains(t, steps.assertListLength(ctx, "missing", 0), "has no list")
	require.NoError(t, steps.assertListItemOmits(ctx, "list", "id", "k-1", "key"))
	err := steps.assertListItemOmits(ctx, "list", "id", "k-2", "key")
	require.ErrorContains(t, err, "the list item with id \"k-2\" reports key (HTTP 200)")
	require.NotContains(t, err.Error(), "secret", "the listed credential is never quoted in a failure")
	err = steps.assertListItemOmits(ctx, "list", "id", "k-3", "key")
	require.ErrorContains(t, err, "holds no item with id \"k-3\"")
	require.NotContains(t, err.Error(), "secret")
	err = steps.assertListItemOmits(ctx, "missing", "id", "k-1", "key")
	require.ErrorContains(t, err, "has no list")
	require.NotContains(t, err.Error(), "secret")
	require.NoError(t, steps.assertListItemReports(ctx, "list", "id", "k-1", valuesTable(t, []string{"appId", "null"}, []string{"status", "ACTIVE"})),
		"null names a field that is present and null")
	require.ErrorContains(t, steps.assertListItemReports(ctx, "list", "id", "k-2", valuesTable(t, []string{"appId", "null"})), "appId is <nil>",
		"an absent field is not null")
}

func TestAPIKeyRouteStepPublishesTheAnswerWithoutTheKey(t *testing.T) {
	site, steps, ctx, registry := consumerSteps(t)
	require.NoError(t, steps.sendAPIKeyRouteWithoutBody(ctx, "consumer", "generate", "api-1"))
	resp, err := httpx.Published(ctx)
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	require.NotContains(t, string(resp.Body), "value-", "the key itself is never published")
	require.Contains(t, string(resp.Body), redactedValue, "a key was issued, and the answer says so")
	require.Contains(t, scenarioPending(registry), "portal-api-keys:api-1")
	require.NoError(t, steps.storeResponseValue(ctx, "field", "id", "keyId"))
	id := optionalValue(ctx, "keyId")
	require.Contains(t, site.consumer.keys, id)
	require.ErrorContains(t, steps.assertAPIKeyValueChanged(ctx, "${CTX:keyId}"), "not both issued and rotated")

	require.NoError(t, steps.sendAPIKeyRoute(ctx, "consumer", "regenerate", "api-1", valuesTable(t, []string{"keyId", "${CTX:keyId}"})))
	require.Equal(t, http.StatusOK, publishedStatusOf(t, ctx))
	require.NoError(t, steps.assertAPIKeyValueChanged(ctx, "${CTX:keyId}"))
	resp, err = httpx.Published(ctx)
	require.NoError(t, err)
	require.NotContains(t, string(resp.Body), "value-")

	// A rotation that keeps the value is caught.
	require.NoError(t, tcontext.Set(ctx, apiKeyHashKey(id)+":previous", optionalValue(ctx, apiKeyHashKey(id))))
	require.ErrorContains(t, steps.assertAPIKeyValueChanged(ctx, id), "kept its value")
}

func TestRedactJSONFieldCoversEverySpellingAndNonObjects(t *testing.T) {
	answer := &httpx.Response{Body: []byte(`{"id":"k","KEY":"secret","key":"secret"}`)}
	require.NotContains(t, string(redactJSONField(answer, "key").Body), "secret")
	listed := redactJSONField(&httpx.Response{Body: []byte(`{"list":[{"id":"a","Key":"secret"}],"more":[[{"key":"secret"}]]}`)}, "key")
	require.NotContains(t, string(listed.Body), "secret", "a key in any item of any list is redacted")
	require.Contains(t, string(listed.Body), `"id":"a"`)
	schema := &httpx.Response{Body: []byte("type Query { key: String }")}
	require.Same(t, schema, redactJSONField(schema, "key"), "an answer that is not JSON has no fields to redact")
	plain := &httpx.Response{Body: []byte(`{"id":"k"}`)}
	require.Same(t, plain, redactJSONField(plain, "key"), "an answer without the field is published as it is")
}

func TestPortalHandleOfALengthIsPaddedToIt(t *testing.T) {
	steps, ctx, _, _ := cloudSteps(t, nil)
	require.NoError(t, steps.generatePortalHandleOfLength(ctx, 128, "id"))
	id := optionalValue(ctx, "id")
	require.Len(t, id, 128)
	require.True(t, strings.HasPrefix(id, "syn-handle"))
	require.ErrorContains(t, steps.generatePortalHandleOfLength(ctx, 5, "short"), "more than the 5 asked for")
}

func TestGenericPortalCallsPublishNoCredential(t *testing.T) {
	site, steps, ctx, _ := consumerSteps(t)
	require.NoError(t, steps.portalActorSends(ctx, "consumer", http.MethodGet, "/subscriptions"))
	require.NoError(t, steps.portalActorSendsWith(ctx, "consumer", http.MethodPost, "/subscriptions",
		valuesTable(t, []string{"artifactId", "api-1"}, []string{"subscriptionPlanId", "plan-1"})))
	require.Equal(t, http.StatusCreated, publishedStatusOf(t, ctx))
	resp, err := httpx.Published(ctx)
	require.NoError(t, err)
	for _, sub := range site.consumer.subs {
		token, _ := sub["subscriptionToken"].(string)
		require.NotEmpty(t, token)
		require.NotContains(t, string(resp.Body), token, "a subscription token is never published")
	}
	require.NoError(t, steps.portalActorSendsWith(ctx, "consumer", http.MethodPost, "/apis/api-1/api-keys/generate",
		valuesTable(t, []string{"displayName", "k"})))
	resp, err = httpx.Published(ctx)
	require.NoError(t, err)
	require.NotContains(t, string(resp.Body), "value-", "an API key's value is never published")
}

func TestPortalAPISubscriptionsAreRegisteredForCleanup(t *testing.T) {
	_, steps, ctx, registry := consumerSteps(t)
	require.NoError(t, tcontext.Set(ctx, "apiId", "api-9"))
	require.NoError(t, steps.registerPortalAPISubscriptions(ctx, "${CTX:apiId}"))
	require.Contains(t, scenarioPending(registry), "portal-subscriptions:api-9")
	require.ErrorContains(t, steps.registerPortalAPISubscriptions(ctx, " "), "for a portal API")
}

func TestPortalActorSendsAnEmptyJSONObject(t *testing.T) {
	site := newFakePortalSite(t)
	site.users[portalAdminUsername] = "Right-Pw9!"
	steps, ctx := signInSteps(t, site)
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminUsername, portalAdminUsername))
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminPassword, "Right-Pw9!"))
	require.NoError(t, steps.signInPortalAdmin(ctx))
	require.NoError(t, steps.portalActorSendsEmptyObject(ctx, "portal administrator", http.MethodPost, "/labels"))
	require.Equal(t, "POST /labels", site.consumer.calls[len(site.consumer.calls)-1])
}

func TestDocumentPathIndexesArrays(t *testing.T) {
	var document any
	require.NoError(t, json.Unmarshal([]byte(`{"errors":[{"message":"first"},{"message":"second"}],"n":[1]}`), &document))
	got, ok := documentPath(document, "errors.1.message")
	require.True(t, ok)
	require.Equal(t, "second", got)
	_, ok = documentPath(document, "errors.2.message")
	require.False(t, ok, "an index past the end names nothing")
	_, ok = documentPath(document, "errors.x")
	require.False(t, ok, "an array is indexed only by a number")
	_, ok = documentPath(document, "errors.-1")
	require.False(t, ok)
}

func TestPortalDefinitionTakesATitle(t *testing.T) {
	content, name, contentType, err := portalDefinition("rest titled Pomegranate ledger x1")
	require.NoError(t, err)
	require.Equal(t, "definition.json", name)
	require.Equal(t, "application/json", contentType)
	var definition struct {
		OpenAPI string                 `json:"openapi"`
		Info    struct{ Title string } `json:"info"`
	}
	require.NoError(t, json.Unmarshal(content, &definition))
	require.Equal(t, "3.0.3", definition.OpenAPI)
	require.Equal(t, "Pomegranate ledger x1", definition.Info.Title)
	_, _, _, err = portalDefinition("rest titled  ")
	require.ErrorContains(t, err, "unknown portal API definition")
}

func TestPortalDefinitionCoversTheOtherAPITypes(t *testing.T) {
	for kind, want := range map[string]string{
		"graphql": "type Query { hello", "graphql updated": "updatedField", "soap": "schemas.xmlsoap.org/wsdl",
		"websocket": `"openapi":"3.0.3"`, "websub": `"openapi":"3.0.3"`, "not an OpenAPI document": "not an OpenAPI document",
	} {
		content, _, _, err := portalDefinition(kind)
		require.NoError(t, err, kind)
		require.Contains(t, string(content), want, kind)
	}
}

func TestPortalAdministratorCreatesAnMCPServerAndListingsAreReadAcrossPages(t *testing.T) {
	site := newFakePortalSite(t)
	site.users[portalAdminUsername] = "Right-Pw9!"
	steps, ctx := signInSteps(t, site)
	registry, err := cleanup.Of(ctx)
	require.NoError(t, err)
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminUsername, portalAdminUsername))
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminPassword, "Right-Pw9!"))
	require.NoError(t, steps.signInPortalAdmin(ctx))

	require.NoError(t, steps.createPortalMCPServer(ctx, "syn-mcp-1", valuesTable(t, []string{"tags", `["t"]`})))
	require.Equal(t, http.StatusCreated, publishedStatusOf(t, ctx))
	require.Equal(t, "MCP", site.consumer.portalAPIs["syn-mcp-1"]["type"])
	require.Equal(t, []string{"/mcp-servers/syn-mcp-1"}, pendingOf(registry, kindPortalAdminResource))

	for i := 0; i < listPageSize+1; i++ {
		site.consumer.portalAPIs[fmt.Sprintf("syn-api-%03d", i)] = map[string]any{}
	}
	require.NoError(t, steps.assertPortalAPIListing(ctx, "portal administrator", "contain", "syn-api-100"), "the last API is on the second page")
	require.NoError(t, steps.assertPortalAPIListing(ctx, "portal administrator", "not contain", "syn-missing"))
	require.ErrorContains(t, steps.assertPortalAPIListing(ctx, "portal administrator", "not contain", "syn-api-000"), "should not contain")
	site.consumer.failEvery = map[string]int{http.MethodGet + " /apis": http.StatusNotFound}
	require.ErrorContains(t, steps.assertPortalAPIListing(ctx, "portal administrator", "not contain", "syn-missing"), "answered 404",
		"a listing that answered 404 does not show the API is absent")
}

func TestServiceAccountRecoveryKeepsWhatAnEarlierPageListed(t *testing.T) {
	steps, ctx, registry, platform := serviceAccountSteps(t)
	platform.createBody, platform.listSuffix, platform.failSecondPage = `{}`, "-x7k2", true
	err := steps.createServiceAccount(ctx, "ap_service_account")
	require.ErrorContains(t, err, "names no id")
	require.NotContains(t, err.Error(), "may be left behind", "the account was on the page read before the failure")
	name := optionalValue(ctx, keyServiceAccountID)
	require.Equal(t, []string{name + "-x7k2"}, pendingOf(registry, kindServiceAccount))
}

func TestServiceAccountCleanupNeverDeletesAnAccountThatIsNotTheTests(t *testing.T) {
	steps, ctx, registry, platform := serviceAccountSteps(t)
	platform.createBody, platform.listSuffix = `{}`, "-x7k2"
	require.Error(t, steps.createServiceAccount(ctx, "ap_service_account"))
	name := optionalValue(ctx, keyServiceAccountID)
	require.Equal(t, []string{name + "-x7k2"}, pendingOf(registry, kindServiceAccount),
		"a guess whose handle another account holds is not left registered")

	// The handle the name gives belongs to a person's account; the test's has the suffix.
	platform.accounts = map[string]map[string]any{
		name:           {"id": name, "displayName": name, "description": "A person's account"},
		name + "-x7k2": {"id": name + "-x7k2", "displayName": name, "description": serviceAccountDescription},
		"other-run":    {"id": "other-run", "displayName": "someone", "description": serviceAccountDescription},
	}
	deleter := serviceAccountDeleter(steps.topo, steps.client)
	for _, id := range []string{name, "other-run", "gone"} {
		require.NoError(t, deleter(ctx, cleanup.Resource{Kind: kindServiceAccount, ID: id}), id)
	}
	require.Empty(t, platform.deleted, "a person's account, an account without a generated name and a missing one are left alone")
	require.NoError(t, deleter(ctx, cleanup.Resource{Kind: kindServiceAccount, ID: name + "-x7k2"}))
	require.Equal(t, []string{name + "-x7k2"}, platform.deleted, "the test's own account is deleted")
}

func TestStepListingsAreSentThroughTheFunnel(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		writeJSON(w, http.StatusOK, map[string]any{"list": []map[string]any{{"id": "a"}}})
	}))
	defer server.Close()
	_, ctx, _, _ := cloudSteps(t, nil)
	funnel := httpx.NewFunnel(httpx.NewClient(httpx.Options{}), 0, 0)
	// No raw client is given, so the page can only have gone through the funnel.
	items, err := listCollectionPages(ctx, nil, server.URL, "token", "/things", nil, funnel)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, int32(1), calls.Load())
	published, err := httpx.Published(ctx)
	require.NoError(t, err, "the funnel published the page")
	require.Equal(t, http.StatusOK, published.StatusCode)
}

func TestSessionWritesCanLeaveOutOrForgeTheCSRFToken(t *testing.T) {
	var seen http.Header
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		http.SetCookie(w, &http.Cookie{Name: "connect.sid", Value: "s2", Path: "/api-portal", HttpOnly: true, Secure: true})
		writeJSON(w, http.StatusForbidden, map[string]any{"message": "CSRF token missing or invalid"})
	}))
	defer server.Close()
	steps, ctx, local, _ := cloudSteps(t, nil)
	steps.funnel = httpx.NewFunnel(httpx.NewClient(httpx.Options{Timeout: 5 * time.Second, InsecureSkipVerify: true}), 0, 0)
	steps.client = steps.funnel.Client()
	portal, err := url.Parse(server.URL)
	require.NoError(t, err)
	browser, err := newPortalBrowser(steps.client, portal)
	require.NoError(t, err)
	browser.jar.SetCookies(portal, []*http.Cookie{{Name: portalCSRFCookie, Value: "real-token", Path: "/"}})
	local.Set(keyPortalBrowser, browser)
	table := valuesTable(t, []string{"displayName", "CSRF Label"})

	require.NoError(t, steps.portalActorSendsWith(ctx, "consumer", http.MethodPost, "/labels", table))
	require.Equal(t, "real-token", seen.Get(portalCSRFHeader), "a normal write sends the session's token")
	require.NoError(t, steps.portalActorSendsWithCSRF(ctx, "consumer", http.MethodPost, "/labels", "with no", table))
	require.Empty(t, seen.Values(portalCSRFHeader), "no CSRF header at all")
	require.NoError(t, steps.portalActorSendsWithCSRF(ctx, "consumer", http.MethodPost, "/labels", "with an invalid", table))
	require.Equal(t, forgedCSRFToken, seen.Get(portalCSRFHeader))
	require.NotEqual(t, "real-token", forgedCSRFToken)
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusForbidden), "the refusal is published")
	require.Len(t, browser.setCookies["connect.sid"], 3, "every Set-Cookie line is recorded, in order")
	require.Equal(t, portalAPIBasePath+"/labels", browser.setCookies["connect.sid"][0].path, "with the path it answered")

	empty, err := newPortalBrowser(steps.client, portal)
	require.NoError(t, err)
	local.Set(keyPortalBrowser, empty)
	require.ErrorIs(t, steps.portalActorSendsWithCSRF(ctx, "consumer", http.MethodPost, "/labels", "with no", table), errNoConsumerSession,
		"without a session of its own the write is not sent, so a refusal can only come from the header")
}

func TestSessionCookieChecks(t *testing.T) {
	steps, ctx, local, _ := cloudSteps(t, nil)
	portal, err := url.Parse("https://portal.example.com")
	require.NoError(t, err)
	browser, err := newPortalBrowser(steps.client, portal)
	require.NoError(t, err)
	local.Set(keyPortalBrowser, browser)
	page := func(raw string) setCookie { return setCookie{raw: raw, path: "/api-portal/acme/views/default/login"} }
	callback := func(raw string) setCookie { return setCookie{raw: raw, path: "/api-portal/acme/callback"} }
	before := page("connect.sid=before; Path=/api-portal; HttpOnly; Secure")
	good := []setCookie{
		page("connect.sid=first; Path=/api-portal; HttpOnly; Secure"),
		before,
		callback("connect.sid=after; Path=/api-portal; HttpOnly; Secure; SameSite=Lax"),
		page("connect.sid=rolled; Path=/; SameSite=Lax"),
	}
	browser.setCookies["connect.sid"] = good
	require.NoError(t, steps.assertSessionCookie(ctx, "connect.sid", "/api-portal"),
		"the callback's cookie is checked, against the one just before it; a later one does not count")

	for name, lines := range map[string][]setCookie{
		"not HttpOnly":     {before, callback("connect.sid=after; Path=/api-portal; Secure")},
		"not Secure":       {before, callback("connect.sid=after; Path=/api-portal; HttpOnly")},
		"its path is":      {before, callback("connect.sid=after; Path=/; HttpOnly; Secure")},
		"replaced none":    {callback("connect.sid=after; Path=/api-portal; HttpOnly; Secure")},
		"kept the session": {page("connect.sid=first; Path=/api-portal"), page("connect.sid=after; Path=/api-portal"), callback("connect.sid=after; Path=/api-portal; HttpOnly; Secure")},
		"callback set no":  {before, page("connect.sid=after; Path=/api-portal; HttpOnly; Secure")},
		// The callback's second header undoes its first, and the browser keeps the second.
		"kept the session ": {before, callback("connect.sid=after; Path=/api-portal; HttpOnly; Secure"),
			callback("connect.sid=before; Path=/api-portal; HttpOnly; Secure")},
		"not HttpOnly ": {before, callback("connect.sid=after; Path=/api-portal; HttpOnly; Secure"),
			callback("connect.sid=after; Path=/api-portal; Secure")},
	} {
		browser.setCookies["connect.sid"] = lines
		require.ErrorContains(t, steps.assertSessionCookie(ctx, "connect.sid", "/api-portal"), strings.TrimSpace(name))
	}
	delete(browser.setCookies, "connect.sid")
	require.ErrorContains(t, steps.assertSessionCookie(ctx, "connect.sid", "/api-portal"), "set no session cookie")
}

func TestEachActorRequestsPortalPagesWithTheirOwnSession(t *testing.T) {
	var cookie string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie = r.Header.Get("Cookie")
		w.Header().Set("Location", "/api-portal/acme/views/default/login")
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	steps, ctx, local, _ := cloudSteps(t, nil)
	steps.funnel = httpx.NewFunnel(httpx.NewClient(httpx.Options{Timeout: 5 * time.Second, InsecureSkipVerify: true}), 0, 0)
	steps.client = steps.funnel.Client()
	portal, err := url.Parse(server.URL)
	require.NoError(t, err)
	for key, session := range map[string]string{keyPortalBrowser: "consumer", keyPortalAdminBrowser: "admin"} {
		browser, err := newPortalBrowser(steps.client, portal)
		require.NoError(t, err)
		browser.jar.SetCookies(portal, []*http.Cookie{{Name: "connect.sid", Value: session}})
		local.Set(key, browser)
	}
	require.NoError(t, steps.actorRequestsFromPortal(ctx, "portal administrator", "/api-portal/acme/settings"))
	require.Equal(t, "connect.sid=admin", cookie)
	require.NoError(t, steps.actorRequestsFromPortal(ctx, "consumer", "/api-portal/acme/settings"))
	require.Equal(t, "connect.sid=consumer", cookie)
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusForbidden), "the answer is published")

	local.Set("org", "acme")
	require.NoError(t, steps.assertPortalAnswerHeader(ctx, "Location", "/api-portal/${CTX:org}/views/default/login"), "values are expanded")
	require.NoError(t, steps.assertPortalAnswerHeaderOmits(ctx, "Location", "undefined"))
	require.ErrorContains(t, steps.assertPortalAnswerHeaderOmits(ctx, "Location", "/LOGIN"), "want it to not contain", "case is ignored")
	require.ErrorContains(t, steps.actorRequestsFromPortal(ctx, "consumer", "https://elsewhere.example.test/x"), "would leave the portal")
}

func TestOrganizationDocumentFollowsTheOrganizationTemplate(t *testing.T) {
	read := func(values map[string]any) map[string]any {
		t.Helper()
		raw, err := organizationDocument(values)
		require.NoError(t, err)
		var doc map[string]any
		require.NoError(t, yaml.Unmarshal(raw, &doc))
		return doc
	}
	doc := read(map[string]any{"name": "acme", "displayName": "Acme", "spec.idpRefId": "idp-1", "spec.labels": []any{map[string]any{"id": "l1"}}})
	require.Equal(t, "api-portal.api-platform.wso2.com/v1", doc["apiVersion"])
	require.Equal(t, "Organization", doc["kind"])
	require.Equal(t, map[string]any{"name": "acme"}, doc["metadata"])
	spec := doc["spec"].(map[string]any)
	require.Equal(t, "Acme", spec["displayName"])
	require.Equal(t, "idp-1", spec["idpRefId"])
	require.Equal(t, []any{map[string]any{"id": "l1"}}, spec["labels"])

	doc = read(map[string]any{"kind": "Application", "name": "acme", "displayName": "Acme", "spec": map[string]any{"labels": "label"}})
	require.Equal(t, "Application", doc["kind"])
	require.Equal(t, map[string]any{"labels": "label"}, doc["spec"], "a whole spec replaces the built one")

	_, err := organizationDocument(map[string]any{"name": "acme", "colour": "red"})
	require.ErrorContains(t, err, `not "colour"`)
}

func TestPortalOrganizationIsRestoredToTheSettingsItHadBeforeTheScenario(t *testing.T) {
	var puts []map[string]any
	var uploads []string
	currentName := "Acme"
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == portalAPIBasePath+"/organizations/acme":
			writeJSON(w, http.StatusOK, map[string]any{"id": "acme", "idpRefId": "idp-1", "displayName": currentName, "cpRefId": "cp-1",
				"businessOwner": "", "configuration": map[string]any{"theme": "dark"}, "createdAt": "2026-12-07"})
		case r.Method == http.MethodPut && strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data"):
			file, header, err := r.FormFile("organization")
			if assert.NoError(t, err) {
				raw, _ := io.ReadAll(file)
				uploads = append(uploads, header.Filename+" "+header.Header.Get("Content-Type")+" "+string(raw))
			}
			writeJSON(w, http.StatusBadRequest, map[string]any{"message": "refused"})
		case r.Method == http.MethodPut && strings.Contains(r.Header.Get("Cookie"), "session=ended"):
			writeJSON(w, http.StatusUnauthorized, map[string]any{"message": "Unauthorized"})
		case r.Method == http.MethodPut:
			var body map[string]any
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			puts = append(puts, body)
			writeJSON(w, http.StatusOK, body)
		default:
			writeJSON(w, http.StatusNotFound, map[string]any{})
		}
	}))
	defer server.Close()
	steps, ctx, local, registry := cloudSteps(t, nil)
	steps.funnel = httpx.NewFunnel(httpx.NewClient(httpx.Options{Timeout: 5 * time.Second, InsecureSkipVerify: true}), 0, 0)
	steps.client = steps.funnel.Client()
	portal, err := url.Parse(server.URL)
	require.NoError(t, err)
	admin, err := newPortalBrowser(steps.client, portal)
	require.NoError(t, err)
	admin.jar.SetCookies(portal, []*http.Cookie{{Name: portalCSRFCookie, Value: "t", Path: "/"}})
	local.Set(keyPortalAdminBrowser, admin)
	local.Set("org", "acme")

	require.NoError(t, steps.restorePortalOrganizationAfterScenario(ctx, "${CTX:org}"))
	require.NoError(t, steps.restorePortalOrganizationAfterScenario(ctx, "acme"), "a second record is not taken")
	records := pendingOf(registry, kindPortalOrganization)
	require.Len(t, records, 1)
	var record portalOrganizationRestore
	require.NoError(t, json.Unmarshal([]byte(records[0]), &record))
	require.Equal(t, map[string]any{"id": "acme", "idpRefId": "idp-1", "displayName": "Acme", "cpRefId": "cp-1", "businessOwner": "",
		"configuration": map[string]any{"theme": "dark"}}, record.Settings, "an empty field is kept, and read-only ones are left out")

	require.NoError(t, steps.uploadOrganizationYAML(ctx, "portal administrator", "acme", valuesTable(t, []string{"name", "acme"}, []string{"displayName", "Renamed"})))
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusBadRequest), "the answer is published")
	require.Len(t, uploads, 1)
	require.Contains(t, uploads[0], "api-portal-organization.yaml application/yaml")
	require.Contains(t, uploads[0], "displayName: Renamed")

	deleter := portalOrganizationDeleter(func(context.Context) (*portalBrowser, error) { return nil, errors.New("not needed") })
	require.NoError(t, deleter(ctx, cleanup.Resource{Kind: kindPortalOrganization, ID: records[0]}))
	require.Len(t, puts, 1)
	require.Equal(t, "Acme", puts[0]["displayName"])
	require.Equal(t, map[string]any{"theme": "dark"}, puts[0]["configuration"])
	require.ErrorContains(t, steps.restorePortalOrganizationAfterScenario(ctx, "a/b"), "named by its handle")

	// The scenario's session has ended by cleanup: the administrator is signed in again, once.
	ended, err := newPortalBrowser(steps.client, portal)
	require.NoError(t, err)
	ended.jar.SetCookies(portal, []*http.Cookie{{Name: portalCSRFCookie, Value: "t", Path: "/"}, {Name: "session", Value: "ended", Path: "/"}})
	local.Set(keyPortalAdminBrowser, ended)
	signIns := 0
	deleter = portalOrganizationDeleter(func(context.Context) (*portalBrowser, error) { signIns++; return admin, nil })
	require.NoError(t, deleter(ctx, cleanup.Resource{Kind: kindPortalOrganization, ID: records[0]}))
	require.Equal(t, 1, signIns)
	require.Len(t, puts, 2, "the settings are restored with the new session")

	// The scenario's own synthetic name is put back; a name someone else set since is not overwritten.
	currentName = "syn-handle-abcde234-1"
	require.NoError(t, deleter(ctx, cleanup.Resource{Kind: kindPortalOrganization, ID: records[0]}))
	require.Len(t, puts, 3)
	currentName = "Renamed by an administrator"
	require.ErrorContains(t, deleter(ctx, cleanup.Resource{Kind: kindPortalOrganization, ID: records[0]}),
		`renamed to "Renamed by an administrator" after the scenario`)
	require.Len(t, puts, 3, "a later edit is left as it is")
}

func TestNamedApplicationIsRegisteredForTheConsumersCleanup(t *testing.T) {
	steps, ctx, local, registry := cloudSteps(t, nil)
	local.Set("appId", "syn-handle-1")
	require.NoError(t, steps.registerNamedApplication(ctx, "${CTX:appId}"))
	require.Equal(t, []string{"syn-handle-1"}, pendingOf(registry, kindConsumerApplication))
	require.ErrorContains(t, steps.registerNamedApplication(ctx, " "), "by its handle")
	require.ErrorContains(t, steps.registerNamedApplication(ctx, "a/b"), "by its handle")
}

func TestDoThroughEdgeLimitWaitsOutOnlyTheEdgesOwnRateLimit(t *testing.T) {
	wait, first := edgeLimitWait, edgeLimitFirstPause
	t.Cleanup(func() { edgeLimitWait, edgeLimitFirstPause = wait, first })
	edgeLimitWait, edgeLimitFirstPause = time.Second, time.Millisecond
	answers := func(responses ...*httpx.Response) (func() (*httpx.Response, error), *int) {
		calls := 0
		return func() (*httpx.Response, error) {
			resp := responses[calls]
			calls++
			return resp, nil
		}, &calls
	}
	edge := &httpx.Response{StatusCode: http.StatusTooManyRequests, Body: []byte("local_rate_limited"), Headers: http.Header{}}
	ok := &httpx.Response{StatusCode: http.StatusOK, Headers: http.Header{}}

	do, calls := answers(edge, edge, ok)
	resp, err := doThroughEdgeLimit(context.Background(), do)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, "the edge's refusals are waited out")
	require.Equal(t, 3, *calls)

	application := &httpx.Response{StatusCode: http.StatusTooManyRequests, Body: []byte(`{"code":"rate_limited"}`), Headers: http.Header{}}
	do, calls = answers(application, ok)
	resp, err = doThroughEdgeLimit(context.Background(), do)
	require.NoError(t, err)
	require.Equal(t, http.StatusTooManyRequests, resp.StatusCode, "an application's own 429 is its caller's to judge")
	require.Equal(t, 1, *calls)

	edgeLimitWait = 0
	do, calls = answers(edge, ok)
	resp, err = doThroughEdgeLimit(context.Background(), do)
	require.NoError(t, err)
	require.Equal(t, http.StatusTooManyRequests, resp.StatusCode, "the wait is bounded")
	require.Equal(t, 1, *calls)
}

func TestPortalArtifactZipBuildsEachVariant(t *testing.T) {
	entries := func(kind string) map[string]string {
		archive, err := portalArtifactZip(kind, "syn-handle-1", "syn-labels-1")
		require.NoError(t, err, kind)
		reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
		require.NoError(t, err, kind)
		files := map[string]string{}
		for _, file := range reader.File {
			opened, err := file.Open()
			require.NoError(t, err)
			content, err := io.ReadAll(opened)
			require.NoError(t, err)
			files[file.Name] = string(content)
		}
		return files
	}
	valid := entries("valid")
	require.Len(t, valid, 2)
	require.Contains(t, valid["api.yaml"], "name: syn-handle-1")
	require.Contains(t, valid["api.yaml"], `displayName: "Artifact API syn-handle-1"`)
	require.NotContains(t, valid["api.yaml"], "labels:")
	require.Contains(t, entries("valid-with-label")["api.yaml"], "labels: [syn-labels-1]")
	require.Contains(t, entries("labels-update-empty")["api.yaml"], "labels: []")
	require.Contains(t, entries("stable-update")["api.yaml"], "artifact upload updated")
	require.Contains(t, entries("mcp-type")["api.yaml"], "type: MCP")
	require.Contains(t, entries("invalid-status")["api.yaml"], "status: BOGUS")
	require.NotContains(t, entries("missing-metadata"), "api.yaml")
	require.NotContains(t, entries("missing-definition"), "definition.json")
	require.Contains(t, entries("zip-slip"), "../outside.txt")
	require.Contains(t, entries("absolute-path"), "/tmp/apip-absolute-entry.txt")
	require.Len(t, entries("too-many-entries"), 522)
	require.Len(t, entries("oversized")["large.bin"], 11*1024*1024)
	notZip, err := portalArtifactZip("not-a-zip", "syn-handle-1", "")
	require.NoError(t, err)
	_, err = zip.NewReader(bytes.NewReader(notZip), int64(len(notZip)))
	require.Error(t, err)
	_, err = portalArtifactZip("no-such-variant", "syn-handle-1", "")
	require.ErrorContains(t, err, "unknown artifact variant")
	_, err = portalArtifactZip("valid", "", "")
	require.ErrorContains(t, err, "the API's id")
}

func TestPortalArtifactUploadRegistersItsAPIBeforeTheCall(t *testing.T) {
	site := newFakePortalSite(t)
	site.users[portalAdminUsername] = "Right-Pw9!"
	steps, ctx := signInSteps(t, site)
	registry, err := cleanup.Of(ctx)
	require.NoError(t, err)
	require.ErrorContains(t, steps.uploadPortalArtifact(ctx, "portal administrator", http.MethodPost, "valid", "/apis"), "apiId")
	require.NoError(t, tcontext.Set(ctx, "apiId", "syn-handle-1"))
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminUsername, portalAdminUsername))
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminPassword, "Right-Pw9!"))
	require.NoError(t, steps.signInPortalAdmin(ctx))

	require.NoError(t, steps.uploadPortalArtifact(ctx, "portal administrator", http.MethodPost, "valid", "/apis"))
	require.Equal(t, http.StatusCreated, publishedStatusOf(t, ctx))
	require.Equal(t, []string{"/apis/syn-handle-1"}, pendingOf(registry, kindPortalAdminResource))
	require.True(t, strings.HasPrefix(site.consumer.artifactTypes[0], "multipart/form-data"), site.consumer.artifactTypes)

	require.NoError(t, tcontext.Set(ctx, "apiId", "syn-handle-2"))
	require.NoError(t, steps.uploadPortalArtifact(ctx, "portal administrator", http.MethodPost, "not-a-zip", "/apis"))
	require.Equal(t, http.StatusBadRequest, publishedStatusOf(t, ctx))
	require.Equal(t, []string{"/apis/syn-handle-1"}, pendingOf(registry, kindPortalAdminResource), "a refused upload leaves nothing registered")

	// A refused upload for an API an earlier step created keeps that API's registration.
	require.NoError(t, tcontext.Set(ctx, "apiId", "syn-handle-1"))
	require.NoError(t, steps.uploadPortalArtifact(ctx, "portal administrator", http.MethodPost, "not-a-zip", "/apis"))
	require.Equal(t, http.StatusBadRequest, publishedStatusOf(t, ctx))
	require.Equal(t, []string{"/apis/syn-handle-1"}, pendingOf(registry, kindPortalAdminResource), "the API created earlier is still cleaned up")
}

func TestReadPortalUntilReportedWaitsForTheChange(t *testing.T) {
	site := newFakePortalSite(t)
	site.users[portalAdminUsername] = "Right-Pw9!"
	steps, ctx := signInSteps(t, site)
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminUsername, portalAdminUsername))
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminPassword, "Right-Pw9!"))
	require.NoError(t, steps.signInPortalAdmin(ctx))
	portalReportWait, portalReportInterval = 2*time.Second, 10*time.Millisecond
	t.Cleanup(func() { portalReportWait, portalReportInterval = time.Minute, 2*time.Second })
	// The first read is stale; the portal applies the change only after serving it.
	reads := 0
	site.mu.Lock()
	site.consumer.resources = map[string]map[string]any{"views/v1": {"id": "v1", "labels": []any{"a"}}}
	site.consumer.resourceRead = func(key string) {
		if reads++; reads == 1 {
			site.consumer.resources[key] = map[string]any{"id": "v1", "labels": []any{}}
		}
	}
	site.mu.Unlock()
	require.NoError(t, steps.readPortalUntilReported(ctx, "portal administrator", "/views/v1", valuesTable(t, []string{"labels", "[]"})))
	site.mu.Lock()
	require.GreaterOrEqual(t, reads, 2, "the stale read and the changed one were both made")
	site.mu.Unlock()
	// retry raises a wait this short to its one-minute floor, so the never-met read is bounded by the
	// test's own deadline instead.
	short, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	require.ErrorContains(t, steps.readPortalUntilReported(short, "portal administrator", "/views/v1", valuesTable(t, []string{"labels", `["b"]`})),
		"labels is []")
}

func TestTwoGatewayStepsKeepTheFirstGatewayAndDeployment(t *testing.T) {
	var query string
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		writeJSON(w, http.StatusOK, map[string]any{"list": []any{}})
	})
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	require.ErrorContains(t, steps.keepFirstGateway(ctx), "no gateway to keep")
	local.Set(keyGatewayID, "managed")
	local.Set(keyGatewayEnv, "development")
	local.Set(keyGatewayEndpoint, "https://managed.example.test")
	require.NoError(t, steps.keepFirstGateway(ctx))
	local.Set(keyGatewayID, "self-hosted")
	local.Set(keyGatewayEndpoint, "http://localhost:9090")
	require.NoError(t, steps.useFirstGateway(ctx))
	require.Equal(t, "managed", optionalValue(ctx, keyGatewayID))
	require.Equal(t, "https://managed.example.test", optionalValue(ctx, keyGatewayEndpoint))

	require.ErrorContains(t, steps.keepDeployment(ctx, "synthetic REST API", "deployedId"), "no deployment to keep")
	require.ErrorContains(t, steps.deploySameBuild(ctx, "synthetic REST API"), "no deployed build")
	local.Set(keyDeploymentID, "dep-1")
	require.NoError(t, steps.keepDeployment(ctx, "synthetic REST API", "deployedId"))
	require.Equal(t, "dep-1", optionalValue(ctx, "deployedId"))

	local.Set(keyAPIID, "syn-api-1")
	require.NoError(t, steps.listDeployments(ctx, "synthetic REST API", "", ""))
	require.Empty(t, query)
	require.NoError(t, steps.listDeployments(ctx, "synthetic REST API", "gatewayId", "${CTX:cloudGatewayID}"))
	require.Equal(t, "gatewayId=managed", query)
	require.NoError(t, steps.listDeployments(ctx, "synthetic REST API", "status", "RUNNING"))
	require.Equal(t, "status=RUNNING", query)
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusOK), "the list is published")
}

// newTagOf builds an element of a godog tag list without naming the messages type.
func newTagOf[T any](_ []*T) *T { return new(T) }

func TestMarkFreshSignInReadsTheScenarioTag(t *testing.T) {
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	scenario := &godog.Scenario{}
	require.NoError(t, markFreshSignIn(ctx, scenario))
	require.Empty(t, optionalValue(ctx, keyFreshSignIn))
	tag := newTagOf(scenario.Tags)
	tag.Name = freshSignInTag
	scenario.Tags = append(scenario.Tags, tag)
	require.NoError(t, markFreshSignIn(ctx, scenario))
	require.Equal(t, "true", optionalValue(ctx, keyFreshSignIn))
}

func TestPortalSessionsAreReusedOnlyWhileThePortalTakesThem(t *testing.T) {
	signedIn := true
	var probes []string
	portal := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probes = append(probes, r.URL.Path)
		if !signedIn {
			if strings.Contains(r.URL.Path, "/views/") {
				http.Redirect(w, r, "/signin", http.StatusFound)
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"list": []any{}})
	}))
	defer portal.Close()
	base, err := url.Parse(portal.URL)
	require.NoError(t, err)
	client := httpx.NewClient(httpx.Options{Timeout: 5 * time.Second, InsecureSkipVerify: true})
	browser, err := newPortalBrowser(client, base)
	require.NoError(t, err)
	browser.org, browser.view = "acme", "default"
	steps := &Steps{client: client}
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))

	reused, err := steps.reuseConsumerSession(ctx)
	require.NoError(t, err)
	require.False(t, reused, "a runner with no session signs in")
	require.Nil(t, reusableAdminSession(ctx))

	require.NoError(t, keepRunnerSession(ctx, keyRunnerConsumerSession, browser))
	require.NoError(t, keepRunnerSession(ctx, keyRunnerAdminSession, browser))
	reused, err = steps.reuseConsumerSession(ctx)
	require.NoError(t, err)
	require.True(t, reused, "a session the portal takes is reused")
	got, err := scenarioBrowser(ctx)
	require.NoError(t, err)
	require.Same(t, browser, got)
	require.Same(t, browser, reusableAdminSession(ctx))

	signedIn = false
	reused, err = steps.reuseConsumerSession(ctx)
	require.NoError(t, err)
	require.False(t, reused, "a session the portal no longer takes is signed in again")
	require.Nil(t, reusableAdminSession(ctx))

	signedIn, probes = true, nil
	local, _ := tcontext.LocalOf(ctx)
	local.Set(keyFreshSignIn, "true")
	reused, err = steps.reuseConsumerSession(ctx)
	require.NoError(t, err)
	require.False(t, reused, "a scenario that tests its sign-in signs in afresh")
	require.Nil(t, reusableAdminSession(ctx))
	require.Empty(t, probes, "and the portal is not even asked")
}

// customPolicyPlatform serves the organisation's custom policies as platform-api does: a sync
// stores a version once, the list is paged, and a delete removes the record of that version.
type customPolicyPlatform struct {
	mu       sync.Mutex
	policies []map[string]any
	pageSize int
	// dropSyncAnswer stores a synced policy and closes the connection without answering.
	dropSyncAnswer bool
	syncs          []url.Values
	deletes        []string
	next           int
}

func (p *customPolicyPlatform) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == customPoliciesCollection+"/sync":
			query := r.URL.Query()
			p.syncs = append(p.syncs, query)
			for _, policy := range p.policies {
				if policy["name"] == query.Get("policyName") && policy["version"] == query.Get("policyVersion") {
					writeJSON(w, http.StatusConflict, map[string]any{"code": "POLICY_VERSION_CONFLICT"})
					return
				}
			}
			p.next++
			policy := map[string]any{
				"uuid": fmt.Sprintf("cp-%d", p.next), "name": query.Get("policyName"), "version": query.Get("policyVersion"),
				"displayName": "IT Custom Basic", "updatedAt": time.Now().UTC().Format(time.RFC3339Nano),
			}
			p.policies = append(p.policies, policy)
			if p.dropSyncAnswer {
				conn, _, err := w.(http.Hijacker).Hijack()
				require.NoError(t, err)
				_ = conn.Close()
				return
			}
			writeJSON(w, http.StatusOK, policy)
		case r.Method == http.MethodGet && r.URL.Path == customPoliciesCollection:
			offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
			limit := p.pageSize
			if requested, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && requested > 0 {
				limit = requested
			}
			offset = min(offset, len(p.policies))
			page := p.policies[offset:min(offset+limit, len(p.policies))]
			writeJSON(w, http.StatusOK, map[string]any{
				"count": len(page), "list": page,
				"pagination": map[string]any{"total": len(p.policies), "offset": offset, "limit": limit},
			})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, customPoliciesCollection+"/"):
			id, version, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, customPoliciesCollection+"/"), customPolicyVersionsPart)
			p.deletes = append(p.deletes, id+"/"+version)
			for i, policy := range p.policies {
				if policy["uuid"] == id && policy["version"] == version {
					p.policies = append(p.policies[:i], p.policies[i+1:]...)
					w.WriteHeader(http.StatusNoContent)
					return
				}
			}
			writeJSON(w, http.StatusNotFound, map[string]any{"code": "NOT_FOUND"})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusTeapot)
		}
	}
}

func TestManifestReportsCustomAndBuiltInPoliciesOnceThePlatformHoldsIt(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	reads := 0
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "/gateways/development-syn-shgw-1/manifest", r.URL.Path)
		reads++
		if reads == 1 {
			writeJSON(w, http.StatusNotFound, map[string]any{"code": "NOT_FOUND"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"policies": []map[string]any{
			{"name": "it-custom-basic", "version": "v1.0.0", "isCustomPolicy": true, "policyDefinition": map[string]any{"name": "it-custom-basic"}},
			{"name": "it-builtin", "version": "v1.0.0", "isCustomPolicy": false},
		}})
	})
	local.Set(keySelfHostedGatewayID, "development-syn-shgw-1")

	require.NoError(t, steps.assertManifestReportsPolicy(ctx, "it-custom-basic", "v1.0.0", "custom"))
	require.Equal(t, 2, reads, "a manifest the platform does not hold yet is waited for")
	require.NoError(t, steps.assertManifestReportsPolicy(ctx, "it-builtin", "v1.0.0", "built in"))
	require.ErrorContains(t, steps.assertManifestReportsPolicy(ctx, "it-builtin", "v1.0.0", "custom"), "want custom")
	require.ErrorContains(t, steps.assertManifestReportsPolicy(ctx, "it-custom-basic", "v1.0.0", "built in"), "want built in")
}

func TestManifestPolicyChecksTheFlagAndTheDefinition(t *testing.T) {
	for name, tc := range map[string]struct {
		policy map[string]any
		custom bool
		want   string
	}{
		"no flag":                     {map[string]any{"policyDefinition": map[string]any{"a": 1}}, true, "no boolean isCustomPolicy"},
		"custom without a definition": {map[string]any{"isCustomPolicy": true}, true, "without its definition"},
		"custom with an empty one":    {map[string]any{"isCustomPolicy": true, "policyDefinition": map[string]any{}}, true, "without its definition"},
		"built in with a definition":  {map[string]any{"isCustomPolicy": false, "policyDefinition": map[string]any{"a": 1}}, false, "with a definition"},
		"custom reported as built in": {map[string]any{"isCustomPolicy": false}, true, "want custom"},
		"built in reported as custom": {map[string]any{"isCustomPolicy": true, "policyDefinition": map[string]any{"a": 1}}, false, "want built in"},
	} {
		require.ErrorContains(t, checkManifestPolicy(tc.policy, "p", "v1.0.0", tc.custom), tc.want, name)
	}
	require.NoError(t, checkManifestPolicy(map[string]any{"isCustomPolicy": true, "policyDefinition": map[string]any{"a": 1}}, "p", "v1.0.0", true))
	require.NoError(t, checkManifestPolicy(map[string]any{"isCustomPolicy": false}, "p", "v1.0.0", false))

	policy, err := manifestPolicy([]byte(`{"policies":[{"name":"p","version":"v1.0.0"}]}`), "p", "v1.1.0")
	require.NoError(t, err)
	require.Nil(t, policy, "another version of the policy is not it")
	policy, err = manifestPolicy([]byte(`{}`), "p", "v1.0.0")
	require.NoError(t, err)
	require.Nil(t, policy, "a manifest with no policies does not report it yet")
	_, err = manifestPolicy([]byte(`not json`), "p", "v1.0.0")
	require.ErrorContains(t, err, "decoding the gateway manifest")
}

func TestACustomPolicyIsSyncedListedAndDeleted(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	platform := &customPolicyPlatform{pageSize: 2, policies: []map[string]any{
		{"uuid": "o-1", "name": "other-a", "version": "v1.0.0"},
		{"uuid": "o-2", "name": "other-b", "version": "v1.0.0"},
		{"uuid": "o-3", "name": "other-c", "version": "v1.0.0"},
	}}
	steps, ctx, local, registry := cloudSteps(t, platform.handler(t))
	local.Set(keySelfHostedGatewayID, "development-syn-shgw-1")
	local.Set(keyCustomPolicyName, "it-cp-run1")

	require.ErrorContains(t, steps.assertCustomPolicyListed(ctx, "list"), "sync a custom policy first")
	require.NoError(t, steps.syncCustomPolicy(ctx, "${CTX:"+keyCustomPolicyName+"}", "v1.0.0"))
	require.Equal(t, url.Values{
		"gatewayId": {"development-syn-shgw-1"}, "policyName": {"it-cp-run1"}, "policyVersion": {"v1.0.0"},
	}, platform.syncs[0])
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusOK), "the sync answer is published")
	id := optionalValue(ctx, keyCustomPolicyID)
	require.Equal(t, "cp-1", id)
	require.Equal(t, []string{"it-cp-run1"}, pendingOf(registry, kindCustomPolicy))
	require.NoError(t, steps.assertCustomPolicyListed(ctx, "list"), "the record is on the last page")
	require.ErrorContains(t, steps.assertCustomPolicyListed(ctx, "no longer list"), "still listed")

	platform.policies[3]["version"] = "v1.1.0"
	require.ErrorContains(t, steps.assertCustomPolicyListed(ctx, "list"), `listed at version "v1.1.0"`)
	platform.policies[3]["version"] = "v1.0.0"

	require.NoError(t, steps.syncCustomPolicy(ctx, "it-cp-run1", "v1.0.0"))
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusConflict))
	require.Empty(t, optionalValue(ctx, keyCustomPolicyID), "a refused sync leaves no record to work with")
	require.Equal(t, []string{"it-cp-run1"}, pendingOf(registry, kindCustomPolicy))

	local.Set(keyCustomPolicyID, id)
	local.Set(keyCustomPolicyVersion, "v1.0.0")
	require.NoError(t, steps.deleteSyncedCustomPolicy(ctx))
	require.NoError(t, steps.assertCloudResponseStatus(ctx, http.StatusNoContent))
	require.Equal(t, []string{"cp-1/v1.0.0"}, platform.deletes)
	require.Empty(t, pendingOf(registry, kindCustomPolicy), "a deleted record needs no cleanup")
	require.NoError(t, steps.assertCustomPolicyListed(ctx, "no longer list"))
	require.ErrorContains(t, steps.assertCustomPolicyListed(ctx, "list"), "is not among the 3 listed")
}

func TestASyncWhoseAnswerIsLostIsStillCleanedUp(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	platform := &customPolicyPlatform{pageSize: 2, dropSyncAnswer: true, policies: []map[string]any{
		{"uuid": "o-1", "name": "other-a", "version": "v1.0.0"},
	}}
	steps, ctx, local, registry := cloudSteps(t, platform.handler(t))
	local.Set(keySelfHostedGatewayID, "development-syn-shgw-1")

	require.Error(t, steps.syncCustomPolicy(ctx, "it-cp-run1", "v1.0.0"), "the answer never arrives")
	require.Len(t, platform.policies, 2, "the platform stored the policy")
	require.Empty(t, optionalValue(ctx, keyCustomPolicyID))
	require.Equal(t, []string{"it-cp-run1"}, pendingOf(registry, kindCustomPolicy), "it is registered before the request")

	require.NoError(t, customPolicyDeleter(steps.topo, steps.client)(ctx, cleanup.Resource{Kind: kindCustomPolicy, ID: "it-cp-run1"}))
	require.Equal(t, []string{"cp-1/v1.0.0"}, platform.deletes)
	require.Len(t, platform.policies, 1, "another policy stays")
}

func TestTheCustomPolicyDeleterRemovesEveryVersionOfItsName(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	platform := &customPolicyPlatform{pageSize: 2, policies: []map[string]any{
		{"uuid": "o-1", "name": "other-a", "version": "v1.0.0"},
		{"uuid": "s-1", "name": "it-cp-run1", "version": "v1.0.0"},
		{"uuid": "s-1", "name": "it-cp-run1", "version": "v2.0.0"},
	}}
	steps, ctx, _, _ := cloudSteps(t, platform.handler(t))

	deleter := customPolicyDeleter(steps.topo, steps.client)
	require.NoError(t, deleter(ctx, cleanup.Resource{Kind: kindCustomPolicy, ID: "it-cp-run1"}))
	require.Equal(t, []string{"s-1/v1.0.0", "s-1/v2.0.0"}, platform.deletes)
	require.Len(t, platform.policies, 1, "another policy stays")
	require.NoError(t, deleter(ctx, cleanup.Resource{Kind: kindCustomPolicy, ID: "it-cp-run1"}), "nothing left is not an error")
}

func TestTheCustomPolicySweepReportsARouteThatDisappearsAfterAListing(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	for name, tc := range map[string]struct {
		policies []map[string]any
		served   int
		want     []finalizer.Leftover
		wantErr  bool
	}{
		"after a listing with entries": {
			policies: []map[string]any{{"uuid": "s-1", "name": "it-cp-run1", "version": "v1.0.0"}},
			served:   1, wantErr: true,
			want: []finalizer.Leftover{{ID: "s-1/versions/v1.0.0", Names: []string{"it-cp-run1"}}},
		},
		"after an empty listing": {served: 1, wantErr: true, want: []finalizer.Leftover{}},
		"on the first listing":   {served: 0},
	} {
		t.Run(name, func(t *testing.T) {
			platform := &customPolicyPlatform{pageSize: 5, policies: tc.policies}
			handler := platform.handler(t)
			gets := 0
			steps, _, _, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
				if gets++; gets > tc.served {
					writeJSON(w, http.StatusNotFound, map[string]any{"code": "NOT_FOUND"})
					return
				}
				handler(w, r)
			})
			base, err := steps.topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
			require.NoError(t, err)

			leftovers, err := customPolicySweep(steps.client, base, "console-token").List(context.Background())
			if !tc.wantErr {
				require.NoError(t, err, "a route that was never served holds no leftovers")
				require.Empty(t, leftovers)
				return
			}
			require.ErrorIs(t, err, errCollectionNotServed)
			require.ErrorIs(t, err, errListingInterrupted, "an incomplete discovery is reported")
			require.Equal(t, tc.want, leftovers)
		})
	}
}

func TestTheListedCheckStopsAtItsDeadline(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	steps.policyListing = retry.Options{Timeout: 2 * time.Second, Interval: 10 * time.Millisecond}
	local.Set(keyCustomPolicyID, "cp-1")
	local.Set(keyCustomPolicyVersion, "v1.0.0")

	started := time.Now()
	require.Error(t, steps.assertCustomPolicyListed(ctx, "list"))
	require.Less(t, time.Since(started), 10*time.Second, "a hung listing does not outlive the step's deadline")
	require.Equal(t, customPolicyListingTimeout, (&Steps{}).customPolicyListingWait().Timeout, "the default deadline")
}

func TestStableListingRescansACollectionThatChangesBetweenListings(t *testing.T) {
	ctx := context.Background()
	id := func(s string) string { return s }
	listings := [][]string{{"a", "b"}, {"a", "c"}, {"c", "a"}}
	calls := 0
	got, err := stableListing(ctx, func(context.Context) ([]string, error) {
		listing := listings[min(calls, len(listings)-1)]
		calls++
		return listing, nil
	}, id)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"a", "c"}, got)
	require.Equal(t, 3, calls, "a listing of the same size but other entries is read again")

	calls = 0
	got, err = stableListing(ctx, func(context.Context) ([]string, error) {
		calls++
		return []string{fmt.Sprint(calls)}, nil
	}, id)
	require.ErrorContains(t, err, "kept changing")
	require.Equal(t, maxStableListings, calls, "the rescans are bounded")
	require.Equal(t, []string{"1", "2", "3", "4"}, got, "every entry read is kept")

	calls = 0
	got, err = stableListing(ctx, func(context.Context) ([]string, error) {
		calls++
		if calls == 1 {
			return []string{"a", "b"}, nil
		}
		return []string{"c"}, errors.New("boom")
	}, id)
	require.ErrorContains(t, err, "boom")
	require.ErrorIs(t, err, errListingInterrupted)
	require.Equal(t, []string{"a", "b", "c"}, got, "every entry read before the failure is kept")
}

func TestTheCustomPolicyCleanupRescansWhenARecordIsDeletedBetweenPages(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	for name, run := range map[string]func(*Steps, context.Context) error{
		"deleter": func(steps *Steps, ctx context.Context) error {
			return customPolicyDeleter(steps.topo, steps.client)(ctx, cleanup.Resource{Kind: kindCustomPolicy, ID: "it-cp-run1"})
		},
		"finalizer sweep": func(steps *Steps, ctx context.Context) error {
			base, err := steps.topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
			if err != nil {
				return err
			}
			sweep := customPolicySweep(steps.client, base, "console-token")
			leftovers, err := sweep.List(ctx)
			if err != nil {
				return err
			}
			for _, leftover := range leftovers {
				if leftover.Names[0] == "it-cp-run1" {
					if err := sweep.Delete(ctx, leftover.ID); err != nil {
						return err
					}
				}
			}
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			platform := &customPolicyPlatform{pageSize: 2, policies: []map[string]any{
				{"uuid": "o-1", "name": "other-a", "version": "v1.0.0"},
				{"uuid": "o-2", "name": "other-b", "version": "v1.0.0"},
				{"uuid": "s-1", "name": "it-cp-run1", "version": "v1.0.0"},
			}}
			handler := platform.handler(t)
			gets := 0
			steps, ctx, _, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					gets++
					if gets == 2 {
						// Another run deletes an earlier record after the first page was read.
						platform.mu.Lock()
						platform.policies = platform.policies[1:]
						platform.mu.Unlock()
					}
				}
				handler(w, r)
			})

			require.NoError(t, run(steps, ctx))
			require.Equal(t, []string{"s-1/v1.0.0"}, platform.deletes, "the policy the skipped page held is still deleted")
		})
	}
}

func TestTheListedChecksWaitForAListingThatSettles(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	platform := &customPolicyPlatform{pageSize: 5, policies: []map[string]any{
		{"uuid": "cp-1", "name": "it-cp-run1", "version": "v1.0.0"},
	}}
	handler := platform.handler(t)
	gets := 0
	steps, ctx, local, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		if gets++; gets <= maxStableListings {
			// Another run changes the collection between each of the first listings.
			platform.mu.Lock()
			platform.policies = append(platform.policies, map[string]any{"uuid": fmt.Sprintf("x-%d", gets), "name": "other", "version": "v1.0.0"})
			platform.mu.Unlock()
		}
		handler(w, r)
	})
	steps.policyListing = retry.Options{Interval: 10 * time.Millisecond}
	local.Set(keyCustomPolicyID, "cp-1")
	local.Set(keyCustomPolicyVersion, "v1.0.0")

	require.NoError(t, steps.assertCustomPolicyListed(ctx, "list"), "an unsettled collection is listed again")
	require.Greater(t, gets, maxStableListings+1)
	require.ErrorContains(t, steps.assertCustomPolicyListed(ctx, "no longer list"), "still listed")
}

func TestTheCustomPolicyDeleterStopsWhenTheListingNeverSettles(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	platform := &customPolicyPlatform{pageSize: 5, policies: []map[string]any{
		{"uuid": "s-1", "name": "it-cp-run1", "version": "v1.0.0"},
	}}
	handler := platform.handler(t)
	gets := 0
	steps, ctx, _, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			gets++
			platform.mu.Lock()
			platform.policies = append(platform.policies, map[string]any{"uuid": fmt.Sprintf("x-%d", gets), "name": "other", "version": "v1.0.0"})
			platform.mu.Unlock()
		}
		handler(w, r)
	})

	err := customPolicyDeleter(steps.topo, steps.client)(ctx, cleanup.Resource{Kind: kindCustomPolicy, ID: "it-cp-run1"})
	require.ErrorIs(t, err, errListingUnsettled, "a listing that never settled is reported")
	require.Empty(t, platform.deletes, "nothing is deleted from an unsettled listing")

	base, err := steps.topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)
	leftovers, err := customPolicySweep(steps.client, base, "console-token").List(ctx)
	require.ErrorIs(t, err, errListingUnsettled)
	require.Contains(t, leftovers, finalizer.Leftover{ID: "s-1/versions/v1.0.0", Names: []string{"it-cp-run1"}}, "the sweep still finds the policy")
}

func TestTheCustomPolicySweepRetriesADeleteThePlatformRefusesForAWhile(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	platform := &customPolicyPlatform{pageSize: 5, policies: []map[string]any{
		{"uuid": "s-1", "name": "it-cp-run1", "version": "v1.0.0"},
	}}
	handler := platform.handler(t)
	deletes := 0
	steps, ctx, _, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			if deletes++; deletes == 1 {
				writeJSON(w, http.StatusBadGateway, map[string]any{"code": "BAD_GATEWAY"})
				return
			}
		}
		handler(w, r)
	})
	base, err := steps.topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)

	require.NoError(t, customPolicySweep(steps.client, base, "console-token").Delete(ctx, "s-1/versions/v1.0.0"))
	require.Equal(t, 2, deletes, "the refused delete is retried")
	require.Empty(t, platform.policies)
	require.Error(t, customPolicySweep(steps.client, base, "console-token").Delete(ctx, "not-an-id"), "a malformed id is not retried")
}

func TestCustomPolicyLeftoversAreNamedByPolicyName(t *testing.T) {
	t.Setenv(cloudConsoleAccessTokenEnv, "console-token")
	platform := &customPolicyPlatform{pageSize: 2, policies: []map[string]any{
		{"uuid": "o-1", "name": "customer-policy", "version": "v1.0.0"},
		{"uuid": "s-1", "name": "it-cp-run1", "version": "v1.0.0"},
		{"uuid": "", "name": "broken", "version": "v1.0.0"},
	}}
	steps, ctx, _, _ := cloudSteps(t, platform.handler(t))
	base, err := steps.topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	require.NoError(t, err)

	leftovers, err := customPolicyLeftovers(ctx, steps.client, base, "console-token")
	require.NoError(t, err)
	require.Equal(t, []finalizer.Leftover{
		{ID: "o-1/versions/v1.0.0", Names: []string{"customer-policy"}},
		{ID: "s-1/versions/v1.0.0", Names: []string{"it-cp-run1"}},
	}, leftovers, "a record without a uuid cannot be deleted")

	require.NoError(t, deleteCustomPolicyVersion(ctx, steps.client, base, "console-token", "s-1/versions/v1.0.0"))
	require.NoError(t, deleteCustomPolicyVersion(ctx, steps.client, base, "console-token", "s-1/versions/v1.0.0"), "already gone")
	for _, id := range []string{"", "s-1", "/versions/v1.0.0", "s-1/versions/"} {
		require.Error(t, deleteCustomPolicyVersion(ctx, steps.client, base, "console-token", id), id)
	}
	require.Equal(t, "/gateway-custom-policies/a%2Fb/versions/v1.0.0", customPolicyVersionPath("a/b", "v1.0.0"))
	require.Equal(t, "/gateways/a%2Fb/manifest", gatewayManifestPath("a/b"))
}

func TestCustomPolicyFilesMakeTheGatewayReportItAsCustom(t *testing.T) {
	_, ctx, _, _ := cloudSteps(t, func(w http.ResponseWriter, r *http.Request) { t.Errorf("unexpected request %s", r.URL) })
	generated, err := newCustomPolicy(ctx)
	require.NoError(t, err)
	name := optionalValue(ctx, keyCustomPolicyName)
	require.Regexp(t, `^it-cp-[a-z0-9]+-[0-9]+$`, name, "a run-unique policy name")
	require.Equal(t, customPolicyFiles(name), generated)
	other, err := newCustomPolicy(ctx)
	require.NoError(t, err)
	require.NotEqual(t, generated, other, "each local gateway gets a policy of its own")

	files := customPolicyFiles("it-cp-run1")
	require.Len(t, files, 2)
	var definition struct {
		Name    string `yaml:"name"`
		Version string `yaml:"version"`
	}
	require.NoError(t, yaml.Unmarshal(files["custom-policies/definitions/it-cp-run1-v1.0.0.yaml"], &definition))
	require.Equal(t, "it-cp-run1", definition.Name)
	require.Equal(t, customPolicyVersion, definition.Version)
	var manifest struct {
		Policies []struct {
			Name     string `yaml:"name"`
			Version  string `yaml:"version"`
			FilePath string `yaml:"filePath"`
		} `yaml:"policies"`
	}
	require.NoError(t, yaml.Unmarshal(files["custom-policies/build-manifest.yaml"], &manifest))
	require.Len(t, manifest.Policies, 1, "it-builtin is left out, so the gateway reports it as built in")
	require.Equal(t, "it-cp-run1", manifest.Policies[0].Name)
	require.Equal(t, customPolicyVersion, manifest.Policies[0].Version)
	require.NotEmpty(t, manifest.Policies[0].FilePath)
}

func TestRawHeadBodyReadsWhatFollowsTheHeaders(t *testing.T) {
	serve := func(answer string) *url.URL {
		t.Helper()
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		t.Cleanup(func() { _ = listener.Close() })
		go func() {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			_, _ = bufio.NewReader(conn).ReadString('\n')
			_, _ = io.WriteString(conn, answer)
		}()
		return &url.URL{Scheme: "http", Host: listener.Addr().String(), Path: "/ready"}
	}
	headers := "HTTP/1.1 200 OK\r\nCache-Control: no-store\r\nContent-Length: 2\r\n\r\n"

	body, err := rawHeadBody(context.Background(), serve(headers), nil)
	require.NoError(t, err)
	require.Empty(t, body, "an answer that ends with its headers has no body")

	body, err = rawHeadBody(context.Background(), serve(headers+"ok"), nil)
	require.NoError(t, err)
	require.Equal(t, "ok", string(body), "bytes after a HEAD answer's headers are what the HTTP client hides")

	_, err = rawHeadBody(context.Background(), serve("HTTP/1.1 503 Service Unavailable\r\n\r\n"), nil)
	require.ErrorContains(t, err, "want status 200")
}

// An unconfirmed consumer is replaced only when the identity provider refuses its sign-in; a
// sign-in that fails on the way keeps the saved credentials for the next attempt.
func TestUnconfirmedConsumerIsKeptWhenItsSignInFailsOnTheWay(t *testing.T) {
	site := newFakePortalSite(t)
	steps, ctx := signInSteps(t, site)
	require.NoError(t, tcontext.Set(ctx, keyPortalConsumer, "syn-consumer-kept"))
	require.NoError(t, tcontext.Set(ctx, keyPortalConsumerPassword, "Syn-kept-Pw9!"))
	site.idp.Close()

	require.Error(t, steps.signInRunnerConsumerAfresh(ctx))
	username, password, err := consumerCredentials(ctx)
	require.NoError(t, err)
	require.Equal(t, "syn-consumer-kept", username, "a failed attempt does not sign a new consumer up")
	require.Equal(t, "Syn-kept-Pw9!", password)
	require.Empty(t, optionalValue(ctx, keyPortalConsumerConfirmed))
}

func TestUnconfirmedConsumerIsReplacedWhenItsSignInIsRefused(t *testing.T) {
	site := newFakePortalSite(t)
	steps, ctx := signInSteps(t, site)
	require.NoError(t, tcontext.Set(ctx, keyPortalConsumer, "syn-consumer-never-created"))
	require.NoError(t, tcontext.Set(ctx, keyPortalConsumerPassword, "Syn-lost-Pw9!"))

	require.NoError(t, steps.signInRunnerConsumerAfresh(ctx))
	username, _, err := consumerCredentials(ctx)
	require.NoError(t, err)
	require.NotEqual(t, "syn-consumer-never-created", username, "a refused account is replaced by a new sign-up")
	require.NotEmpty(t, optionalValue(ctx, keyPortalConsumerConfirmed))
}

// ensureRunnerConsumer leaves the scenario's own sign-in to sign in with a password: it signs a
// consumer up only when the runner has none, and does nothing once one is confirmed.
func TestEnsureRunnerConsumerSignsUpOnlyOnce(t *testing.T) {
	site := newFakePortalSite(t)
	steps, ctx := signInSteps(t, site)
	require.NoError(t, steps.ensureRunnerConsumer(ctx))
	first, _, err := consumerCredentials(ctx)
	require.NoError(t, err)
	flows := len(site.flows)
	require.NoError(t, steps.ensureRunnerConsumer(ctx))
	require.Len(t, site.flows, flows, "a confirmed consumer is not signed in again")

	require.NoError(t, steps.signInRunnerConsumerAfresh(ctx))
	again, _, err := consumerCredentials(ctx)
	require.NoError(t, err)
	require.Equal(t, first, again)
	require.Equal(t, []any{nil, flowActionSubmit}, flowActions(site.flows[flows:]), "the sign-in after it is a password sign-in")
}

func TestAPIKeyIssuedNeedsAValue(t *testing.T) {
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	answer := func(body string) *httpx.Response { return &httpx.Response{Body: []byte(body)} }
	require.NoError(t, rememberAPIKeyValue(ctx, answer(`{"id":"k-null","key":null}`), nil))
	require.NoError(t, rememberAPIKeyValue(ctx, answer(`{"id":"k-empty","key":""}`), nil))
	require.NoError(t, rememberAPIKeyValue(ctx, answer(`{"id":"k-issued","key":"value-1"}`), nil))
	steps := &Steps{}
	require.ErrorContains(t, steps.assertAPIKeyIssued(ctx, "k-null"), "not issued with a value")
	require.ErrorContains(t, steps.assertAPIKeyIssued(ctx, "k-empty"), "not issued with a value")
	require.NoError(t, steps.assertAPIKeyIssued(ctx, "k-issued"))
}

// A subscription the portal stored for an API it does not hold is found by the whole listing, both
// by the step that checks for one and by cleanup, since a filter on that API answers 404.
func TestSubscriptionToAMissingAPIIsFoundAndRemoved(t *testing.T) {
	site, steps, ctx, registry := consumerSteps(t)
	require.NoError(t, steps.createConsumerApplication(ctx))
	require.NoError(t, steps.registerPortalAPISubscriptions(ctx, "api-missing"))
	require.NoError(t, steps.assertPortalListing(ctx, "consumer", "/subscriptions", "not contain", "an item for the API ", "api-missing"))

	site.consumer.subs["sub-orphan"] = map[string]any{"subscriptionId": "sub-orphan", "artifactId": "api-missing", "status": "ACTIVE"}
	site.consumer.subs["sub-kept"] = map[string]any{"subscriptionId": "sub-kept", "artifactId": "api-1", "status": "ACTIVE"}
	require.ErrorContains(t, steps.assertPortalListing(ctx, "consumer", "/subscriptions", "not contain", "an item for the API ", "api-missing"),
		"should not contain an item with artifactId")

	require.NoError(t, registry.Sweep(ctx))
	require.NotContains(t, site.consumer.subs, "sub-orphan", "cleanup finds the orphan in the whole listing")
	require.Contains(t, site.consumer.subs, "sub-kept", "another API's subscription is left alone")
}

// A consumer's application or key mapping that a scenario deletes through the generic request
// step is dropped from cleanup; a refused delete keeps the entry.
func TestGenericDeleteDeregistersTheConsumersResource(t *testing.T) {
	ctx := tcontext.WithLocal(context.Background(), tcontext.NewLocal("cloud-runner"))
	registry := cleanup.NewRegistry(slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, cleanup.Install(ctx, registry))
	require.NoError(t, registerApplication(ctx, "app-1"))
	require.NoError(t, registerConsumerResource(ctx, cleanup.Resource{Kind: kindConsumerKeyMapping, ID: "app-1/map-1", Actor: consumerActor}))

	deregisterDeletedConsumerResource(ctx, "/applications/app-1/oauth-keys/map-1")
	require.Equal(t, []string{"portal-application:app-1"}, scenarioPending(registry))
	deregisterDeletedConsumerResource(ctx, "/applications/app-1/api-keys")
	require.Equal(t, []string{"portal-application:app-1"}, scenarioPending(registry), "another path drops nothing")
	deregisterDeletedConsumerResource(ctx, "/applications/app-1")
	require.Empty(t, scenarioPending(registry))
}

func TestNotedValuesMustEachAppearOnce(t *testing.T) {
	steps, ctx, _, _ := cloudSteps(t, nil)
	publishedResponse(t, steps, ctx, http.StatusOK, `{"list":[{"id":"a"},{"id":"b"}]}`)
	require.NoError(t, steps.noteListField(ctx, "id", "list", "paged"))
	publishedResponse(t, steps, ctx, http.StatusOK, `{"list":[{"id":"a"}]}`)
	require.NoError(t, steps.noteListField(ctx, "id", "list", "paged"))
	require.ErrorContains(t, steps.assertNotedValues(ctx, "paged", "a,b,c"), "each once", "a page that repeats a key hides the third")

	publishedResponse(t, steps, ctx, http.StatusOK, `{"list":[{"id":"c"}]}`)
	require.NoError(t, steps.noteListField(ctx, "id", "list", "fresh"))
	publishedResponse(t, steps, ctx, http.StatusOK, `{"list":[{"id":"b"},{"id":"a"}]}`)
	require.NoError(t, steps.noteListField(ctx, "id", "list", "fresh"))
	require.NoError(t, steps.assertNotedValues(ctx, "fresh", "a,b,c"), "any order")
	publishedResponse(t, steps, ctx, http.StatusOK, `{"list":[{"name":"x"}]}`)
	require.ErrorContains(t, steps.noteListField(ctx, "id", "list", "fresh"), `has no text "id"`)
	publishedResponse(t, steps, ctx, http.StatusOK, `{"items":[]}`)
	require.ErrorContains(t, steps.noteListField(ctx, "id", "list", "fresh"), `has no list "list"`)
}

func TestListItemOmitsChecksEveryMatchingRow(t *testing.T) {
	steps, ctx, _, _ := cloudSteps(t, nil)
	publishedResponse(t, steps, ctx, http.StatusOK, `{"list":[{"id":"k-1"},{"id":"k-1","key":"secret"}]}`)
	err := steps.assertListItemOmits(ctx, "list", "id", "k-1", "key")
	require.ErrorContains(t, err, "reports key")
	require.NotContains(t, err.Error(), "secret")
	publishedResponse(t, steps, ctx, http.StatusOK, `{"list":[{"id":"k-1"},{"id":"k-2","key":"other"}]}`)
	require.NoError(t, steps.assertListItemOmits(ctx, "list", "id", "k-1", "key"))
	require.ErrorContains(t, steps.assertListItemOmits(ctx, "list", "id", "k-9", "key"), "holds no item")
}

// A request that fails while the portal is still answering with the old value stops the wait with
// that failure, not with the earlier mismatch.
func TestReadPortalUntilReportedKeepsTheErrorThatStoppedIt(t *testing.T) {
	site := newFakePortalSite(t)
	site.users[portalAdminUsername] = "Right-Pw9!"
	steps, ctx := signInSteps(t, site)
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminUsername, portalAdminUsername))
	require.NoError(t, tcontext.Set(ctx, keyPortalAdminPassword, "Right-Pw9!"))
	require.NoError(t, steps.signInPortalAdmin(ctx))
	portalReportWait, portalReportInterval = 2*time.Second, 10*time.Millisecond
	t.Cleanup(func() { portalReportWait, portalReportInterval = time.Minute, 2*time.Second })
	// The run is cancelled during the second read, after the first answered with the old value.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	reads := 0
	site.mu.Lock()
	site.consumer.resources = map[string]map[string]any{"views/v1": {"id": "v1", "labels": []any{"a"}}}
	site.consumer.resourceRead = func(string) {
		if reads++; reads == 2 {
			cancel()
		}
	}
	site.mu.Unlock()

	err := steps.readPortalUntilReported(ctx, "portal administrator", "/views/v1", valuesTable(t, []string{"labels", "[]"}))
	require.ErrorIs(t, err, context.Canceled)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "after 2s", "the stop is not reported as the wait running out")
	require.ErrorContains(t, err, "the answer before it")
}

// Plan conditions steps.
func decodePlan(t *testing.T, raw string) map[string]any {
	t.Helper()
	var plan map[string]any
	if err := json.Unmarshal([]byte(raw), &plan); err != nil {
		t.Fatalf("decoding %s: %v", raw, err)
	}
	return plan
}

func TestPlanLimitsProblem(t *testing.T) {
	cases := []struct {
		name, plan, want string
	}{
		{"windows match, custom condition ignored",
			`{"conditions":[{"type":"custom","params":{"a":1}},{"type":"request-count","params":{"limits":[{"count":100,"timeAmount":1,"timeUnit":"MINUTE"},{"count":5000,"timeUnit":"DAY"}]}}],
			  "limits":[{"limitCount":100,"timeAmount":1,"timeUnit":"MINUTE"},{"limitCount":5000,"timeAmount":1,"timeUnit":"DAY"}]}`, ""},
		{"unlimited plan", `{"conditions":[],"limits":[]}`, ""},
		{"no request-count condition and no limits", `{"conditions":[{"type":"token-count","params":{"limits":[{"count":9,"timeUnit":"HOUR"}]}}]}`, ""},
		{"missing conditions", `{"limits":[]}`, "no conditions array"},
		{"null conditions", `{"conditions":null,"limits":[]}`, "no conditions array"},
		{"limits without a request-count condition",
			`{"conditions":[],"limits":[{"limitCount":10,"timeAmount":1,"timeUnit":"MINUTE"}]}`, "limits are [10/1/MINUTE]"},
		{"different count",
			`{"conditions":[{"type":"request-count","params":{"limits":[{"count":20,"timeAmount":1,"timeUnit":"MINUTE"}]}}],
			  "limits":[{"limitCount":10,"timeAmount":1,"timeUnit":"MINUTE"}]}`, "the request-count windows are [20/1/MINUTE]"},
		{"different order",
			`{"conditions":[{"type":"request-count","params":{"limits":[{"count":1,"timeUnit":"MINUTE"},{"count":2,"timeUnit":"DAY"}]}}],
			  "limits":[{"limitCount":2,"timeUnit":"DAY"},{"limitCount":1,"timeUnit":"MINUTE"}]}`, "limits are [2/1/DAY,1/1/MINUTE]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := planLimitsProblem(decodePlan(t, tc.plan))
			if tc.want == "" && got != "" {
				t.Fatalf("got %q, want no problem", got)
			}
			if tc.want != "" && !strings.Contains(got, tc.want) {
				t.Fatalf("got %q, want it to contain %q", got, tc.want)
			}
		})
	}
}

func TestPlanBodyWith(t *testing.T) {
	ctx := context.Background()
	body, err := planBodyWith(ctx, "syn-plan-1", valuesTable(t,
		[]string{"description", "Requests and regions"},
		[]string{"conditions", `[{"type":"request-count","params":{"limits":[{"count":5,"timeUnit":"MINUTE"}]}}]`},
	))
	if err != nil {
		t.Fatal(err)
	}
	if body["id"] != "syn-plan-1" || body["status"] != "ACTIVE" || body["displayName"] != publicationTitle+"syn-plan-1" {
		t.Fatalf("unexpected identity fields: %v", body)
	}
	if body["description"] != "Requests and regions" {
		t.Fatalf("description = %v", body["description"])
	}
	if conditions, ok := body["conditions"].([]any); !ok || len(conditions) != 1 {
		t.Fatalf("conditions = %v", body["conditions"])
	}
	if _, present := body["limits"]; present {
		t.Fatalf("limits sent though the table left them out: %v", body)
	}

	if _, err := planBodyWith(ctx, "syn-plan-1", valuesTable(t, []string{"status", "INACTIVE"})); err == nil {
		t.Fatal("a table setting status was accepted")
	}
	if _, err := planBodyWith(ctx, "syn-plan-1", valuesTable(t, []string{"limits", `{"count":1}`})); err == nil {
		t.Fatal("limits that are not an array were accepted")
	}
}

// The restore puts back what the organization had, as the portal writes an update: every field it
// names, an absent one as NULL, and the configuration only when it is sent.
func TestOrganizationRestoreKeepsEmptyAndNullSettings(t *testing.T) {
	var org map[string]any
	require.NoError(t, json.Unmarshal([]byte(`{"id":"acme","displayName":"Acme","businessOwner":"","businessOwnerEmail":null,`+
		`"configuration":null,"createdAt":"2026-12-07"}`), &org))
	settings := organizationRestoreSettings(org)
	require.Equal(t, map[string]any{"id": "acme", "displayName": "Acme", "businessOwner": "", "configuration": nil}, settings,
		"an empty string is restored as empty, a null configuration as null, and a null field is left for the portal to write as NULL")
	raw, err := json.Marshal(settings)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"configuration":null`, "the null configuration is sent, so the portal writes it back")

	require.NoError(t, json.Unmarshal([]byte(`{"id":"acme","configuration":"not an object"}`), &org))
	require.NotContains(t, organizationRestoreSettings(org), "configuration", "a configuration of another shape is not sent back")
}

func TestPortalAnswerHeaderChecksEveryValue(t *testing.T) {
	steps, ctx, _, _ := cloudSteps(t, nil)
	headers := http.Header{}
	headers.Add("Link", "</a>; rel=first")
	headers.Add("Link", "</undefined/b>; rel=second")
	require.NoError(t, steps.funnel.Publish(ctx, &httpx.Response{StatusCode: http.StatusOK, Headers: headers}))
	require.ErrorContains(t, steps.assertPortalAnswerHeaderOmits(ctx, "Link", "undefined"), "want it to not contain",
		"a later value of a repeated header counts too")
	require.NoError(t, steps.assertPortalAnswerHeader(ctx, "Link", "/UNDEFINED/b"))
	require.NoError(t, steps.assertPortalAnswerHeaderOmits(ctx, "Link", "/c"))
}

// TestDeleteOrDeprecatePlan checks the plan cleanup: an unused plan is deleted, a plan in use is
// deprecated instead, and any other refusal is an error.
func TestDeleteOrDeprecatePlan(t *testing.T) {
	cases := []struct {
		name       string
		deleteCode int
		deleteBody string
		want       []string
		wantErr    bool
	}{
		{name: "unused plan is deleted", deleteCode: http.StatusNoContent, want: []string{"DELETE /subscription-plans/p1"}},
		{name: "absent plan counts as deleted", deleteCode: http.StatusNotFound, want: []string{"DELETE /subscription-plans/p1"}},
		{name: "plan in use is deprecated", deleteCode: http.StatusConflict, deleteBody: `{"code":"SUBSCRIPTION_PLAN_IN_USE"}`,
			want: []string{"DELETE /subscription-plans/p1", `POST /subscription-plans/deprecate {"id":"p1"}`}},
		{name: "another conflict is an error", deleteCode: http.StatusConflict, deleteBody: `{"code":"SOMETHING_ELSE"}`,
			want: []string{"DELETE /subscription-plans/p1"}, wantErr: true},
		{name: "a server error is an error", deleteCode: http.StatusInternalServerError, deleteBody: `{"code":"internal_error"}`,
			want: []string{"DELETE /subscription-plans/p1"}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				entry := r.Method + " " + r.URL.Path
				if len(body) > 0 {
					entry += " " + string(body)
				}
				got = append(got, entry)
				if r.Method == http.MethodDelete {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.deleteCode)
					_, _ = io.WriteString(w, tc.deleteBody)
					return
				}
				var req map[string]string
				if json.Unmarshal(body, &req) != nil || req["id"] != "p1" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.WriteHeader(http.StatusOK)
			}))
			defer server.Close()

			client := httpx.NewClient(httpx.Options{Timeout: 5 * time.Second})
			err := deleteOrDeprecatePlan(context.Background(), client, server.URL, "token", "p1")
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, want error %v", err, tc.wantErr)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("requests = %q, want %q", got, tc.want)
			}
		})
	}
}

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

// Command testbench runs the mock services used by the integration suites.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/wso2/api-platform/tests/framework/testbench"
	"github.com/wso2/api-platform/tests/framework/testbench/services/agentcard"
	"github.com/wso2/api-platform/tests/framework/testbench/services/analytics"
	"github.com/wso2/api-platform/tests/framework/testbench/services/aws"
	"github.com/wso2/api-platform/tests/framework/testbench/services/backend"
	"github.com/wso2/api-platform/tests/framework/testbench/services/capture"
	"github.com/wso2/api-platform/tests/framework/testbench/services/contentsafety"
	"github.com/wso2/api-platform/tests/framework/testbench/services/echo"
	"github.com/wso2/api-platform/tests/framework/testbench/services/embeddings"
	"github.com/wso2/api-platform/tests/framework/testbench/services/entra"
	"github.com/wso2/api-platform/tests/framework/testbench/services/faultinjection"
	"github.com/wso2/api-platform/tests/framework/testbench/services/graphqlbackend"
	"github.com/wso2/api-platform/tests/framework/testbench/services/guardian"
	"github.com/wso2/api-platform/tests/framework/testbench/services/interceptor"
	"github.com/wso2/api-platform/tests/framework/testbench/services/jev"
	"github.com/wso2/api-platform/tests/framework/testbench/services/jwks"
	"github.com/wso2/api-platform/tests/framework/testbench/services/mcp"
	"github.com/wso2/api-platform/tests/framework/testbench/services/mcpscripted"
	"github.com/wso2/api-platform/tests/framework/testbench/services/moesif"
	"github.com/wso2/api-platform/tests/framework/testbench/services/oauth2"
	"github.com/wso2/api-platform/tests/framework/testbench/services/oidc"
	"github.com/wso2/api-platform/tests/framework/testbench/services/opa"
	"github.com/wso2/api-platform/tests/framework/testbench/services/openai"
	"github.com/wso2/api-platform/tests/framework/testbench/services/soapbackend"
	"github.com/wso2/api-platform/tests/framework/testbench/services/specs"
	"github.com/wso2/api-platform/tests/framework/testbench/services/stripe"
	"github.com/wso2/api-platform/tests/framework/testbench/services/tlsbackend"
	"github.com/wso2/api-platform/tests/framework/testbench/services/webhook"
)

func main() {
	if err := run(); err != nil {
		slog.Error("testbench stopped with an error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	log, err := newLogger()
	if err != nil {
		return err
	}
	reg := &testbench.Registry{}

	services, err := services()
	if err != nil {
		return err
	}

	for _, svc := range services {
		if err := reg.Register(svc); err != nil {
			return fmt.Errorf("registering service %q: %w", svc.Name(), err)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT)
	defer stop()

	return testbench.Serve(ctx, reg, log)
}

// services returns the mock services to run: the TLS backends alone when their environment
// is set, as in the container that serves them, otherwise the general-purpose set.
func services() ([]testbench.Service, error) {
	if value, set := os.LookupEnv(tlsbackend.EnvBackends); set {
		return tlsbackend.FromEnv(value)
	}
	jwksSvc, err := jwks.New()
	if err != nil {
		return nil, fmt.Errorf("building jwks service: %w", err)
	}
	oidcSvc, err := oidc.FromEnvironment()
	if err != nil {
		return nil, fmt.Errorf("building oidc service: %w", err)
	}
	oauth2Svc, err := oauth2.New()
	if err != nil {
		return nil, fmt.Errorf("building oauth2 service: %w", err)
	}
	jevSvc := jev.New()
	entraSvc := entra.New()
	specsSvc := specs.New()
	interceptorSvc := interceptor.New()
	stripeSvc := stripe.New()
	moesifSvc, err := moesif.New(stripeSvc)
	if err != nil {
		return nil, fmt.Errorf("building moesif service: %w", err)
	}
	services := []testbench.Service{
		jwksSvc,
		echo.New(),
		backend.New(),
		aws.NewBedrock(),
		openai.New(),
		interceptorSvc,
		mcp.New(),
		mcp.NewLegacy(),
		embeddings.New(),
		contentsafety.New(),
		analytics.New(),
		capture.New(),
		oauth2Svc,
		webhook.New(),
		agentcard.New(),
		oidcSvc,
		guardian.New(),
		graphqlbackend.New(),
		soapbackend.New(),
		opa.New(),
		jevSvc,
		mcpscripted.New(),
		stripeSvc,
		moesifSvc,
		specsSvc,
		aws.New(),
		faultinjection.New(),
		entraSvc,
	}
	if cert, key := os.Getenv(jev.EnvTLSCert), os.Getenv(jev.EnvTLSKey); cert != "" || key != "" {
		jevTLS, err := jevSvc.OverTLS([]byte(cert), []byte(key))
		if err != nil {
			return nil, fmt.Errorf("building jev TLS service: %w", err)
		}
		services = append(services, jevTLS)
	}
	// The gateway runtime trusts the Jev certificate, so the interceptor mock serves HTTPS with it
	// too: a policy can then call it at https://testbench with a certificate the runtime trusts.
	if cert, key := os.Getenv(jev.EnvTLSCert), os.Getenv(jev.EnvTLSKey); cert != "" || key != "" {
		interceptorTLS, err := interceptorSvc.OverTLS([]byte(cert), []byte(key))
		if err != nil {
			return nil, fmt.Errorf("building interceptor TLS service: %w", err)
		}
		services = append(services, interceptorTLS)
	}
	if cert, key := os.Getenv(entra.EnvTLSCert), os.Getenv(entra.EnvTLSKey); cert != "" || key != "" {
		entraTLS, err := entraSvc.OverTLS([]byte(cert), []byte(key))
		if err != nil {
			return nil, fmt.Errorf("building entra TLS service: %w", err)
		}
		services = append(services, entraTLS)
	}
	if cert, key := os.Getenv(specs.EnvTLSCert), os.Getenv(specs.EnvTLSKey); cert != "" || key != "" {
		specsTLS, err := specsSvc.OverTLS([]byte(cert), []byte(key))
		if err != nil {
			return nil, fmt.Errorf("building specs TLS service: %w", err)
		}
		services = append(services, specsTLS)
	}
	return services, nil
}

func newLogger() (*slog.Logger, error) {
	level := new(slog.LevelVar)
	switch strings.ToLower(os.Getenv("TESTBENCH_LOG_LEVEL")) {
	case "", "info":
		level.Set(slog.LevelInfo)
	case "debug":
		level.Set(slog.LevelDebug)
	case "warn", "warning":
		level.Set(slog.LevelWarn)
	case "error":
		level.Set(slog.LevelError)
	default:
		return nil, fmt.Errorf("invalid TESTBENCH_LOG_LEVEL %q", os.Getenv("TESTBENCH_LOG_LEVEL"))
	}

	options := &slog.HandlerOptions{Level: level}
	switch strings.ToLower(os.Getenv("TESTBENCH_LOG_FORMAT")) {
	case "", "text":
		return slog.New(slog.NewTextHandler(os.Stdout, options)), nil
	case "json":
		return slog.New(slog.NewJSONHandler(os.Stdout, options)), nil
	default:
		return nil, fmt.Errorf("invalid TESTBENCH_LOG_FORMAT %q", os.Getenv("TESTBENCH_LOG_FORMAT"))
	}
}

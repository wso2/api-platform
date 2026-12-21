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

package templateengine

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync/atomic"
	"text/template"

	"github.com/wso2/api-platform/common/redact"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine/funcs"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault"
)

// RenderResult holds the rendered config and the tracker with resolved secret values.
type RenderResult struct {
	// Config is the config with spec fields resolved (same concrete type as input).
	Config any
	// Tracker contains the resolved secret values for redaction.
	Tracker *redact.SecretTracker
}

// RenderError wraps a template rendering failure (e.g. missing secret, malformed template).
// It signals that the configuration is invalid as submitted — callers should treat this as a bad request.
type RenderError struct {
	Cause error
}

func (e *RenderError) Error() string {
	return fmt.Sprintf("failed to render configuration: %v", e.Cause)
}

func (e *RenderError) Unwrap() error {
	return e.Cause
}

// PostRenderCheck inspects a rendered artifact configuration (the same concrete
// type RenderSpec was given, with every template resolved) and returns an error
// to refuse it. kind is the stored artifact's kind, which can differ from the
// rendered value's: an LLM artifact hydrated by the event listener or at startup
// is rendered as its derived RestAPI.
type PostRenderCheck func(kind string, rendered any) error

var postRenderCheck atomic.Pointer[PostRenderCheck]

// SetPostRenderCheck installs a check RenderSpec runs on every rendered
// configuration before storing it, so every path that renders an artifact —
// the management API, control-plane deployments, replica sync and startup
// loading — enforces it. A refusal is returned as a *RenderError wrapping the
// check's error. Passing nil removes the check. No check is installed by
// default.
func SetPostRenderCheck(check PostRenderCheck) {
	if check == nil {
		postRenderCheck.Store(nil)
		return
	}
	postRenderCheck.Store(&check)
}

type scopedSecretResolver struct {
	ctx context.Context
	get func(context.Context, string) (string, error)
}

func (r scopedSecretResolver) Resolve(reference string) (string, error) {
	return r.get(r.ctx, reference)
}

// RenderSpecContext bounds secret reads by the deployment's context when the
// resolver supports contextual reads.
func RenderSpecContext(ctx context.Context, cfg *models.StoredConfig, resolver funcs.SecretResolver, logger *slog.Logger) error {
	if ctx == nil {
		return RenderSpec(cfg, resolver, logger)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if tracked, ok := resolver.(interface {
		GetTracked(context.Context, string) (string, string, string, error)
	}); ok {
		resolver = scopedTrackedResolver{SecretResolver: resolver, ctx: ctx, get: tracked.GetTracked}
	} else if contextual, ok := resolver.(interface {
		Get(context.Context, string) (string, error)
	}); ok {
		resolver = scopedSecretResolver{ctx: ctx, get: contextual.Get}
	}
	return RenderSpec(cfg, resolver, logger)
}

type scopedTrackedResolver struct {
	funcs.SecretResolver
	ctx context.Context
	get func(context.Context, string) (string, string, string, error)
}

func (r scopedTrackedResolver) ResolveTracked(reference string) (string, string, string, error) {
	return r.get(r.ctx, reference)
}

type trackedResolver interface {
	ResolveTracked(string) (value, key, revision string, err error)
}

type renderDependencies struct {
	resolver  trackedResolver
	revisions map[string]string
}

func (d *renderDependencies) Resolve(reference string) (string, error) {
	value, key, revision, err := d.resolver.ResolveTracked(reference)
	if err == nil && key != "" {
		if d.revisions == nil {
			d.revisions = make(map[string]string)
		}
		if previous, ok := d.revisions[key]; ok && previous != revision {
			// Never publish two fields from different revisions of one entry.
			return "", fmt.Errorf("%w: secret changed during rendering", vault.ErrUnavailable)
		}
		d.revisions[key] = revision
	}
	return value, err
}

// RenderSpec renders template expressions in the spec of a StoredConfig.
// It renders cfg.Configuration in place, leaving cfg.SourceConfiguration untouched (as stored in DB).
// cfg.SensitiveValues is populated with tracked resolved secret values for redaction.
//
// Callers must ensure cfg.Configuration holds the value to render before calling. For the deployment
// flow, both Configuration and SourceConfiguration are equal at the call site. For LLM configs in the
// event listener, hydration runs first and sets Configuration to a RestAPI, which is then rendered here.
//
// Returns *RenderError if rendering fails (e.g. missing secret, malformed template).
func RenderSpec(cfg *models.StoredConfig, secretResolver funcs.SecretResolver, logger *slog.Logger) error {
	if cfg.Configuration == nil {
		return nil
	}

	// An artifact being taken offline gets no route, so it needs no secret
	// values. Reading them anyway would make undeploying depend on the secret
	// store being reachable and the secret still existing.
	if cfg.DesiredState == models.StateUndeployed {
		secretResolver = &undeployedSecretResolver{}
	}

	var deps renderDependencies
	if resolver, ok := secretResolver.(trackedResolver); ok {
		deps.resolver = resolver
		secretResolver = &deps
	}
	renderResult, err := renderSpec(cfg.Configuration, secretResolver, logger)
	if err != nil {
		return &RenderError{Cause: fmt.Errorf("failed to render config %q (kind=%s): %w", cfg.Handle, cfg.Kind, err)}
	}

	// The post-render check guards destinations a route will dial. An
	// undeployed artifact gets no route, and its secret-derived fields hold
	// only the placeholder.
	if check := postRenderCheck.Load(); check != nil && cfg.DesiredState != models.StateUndeployed {
		if err := (*check)(cfg.Kind, renderResult.Config); err != nil {
			return &RenderError{Cause: fmt.Errorf("config %q (kind=%s) was refused: %w", cfg.Handle, cfg.Kind, err)}
		}
	}

	cfg.SecretRevisions = deps.revisions
	cfg.Configuration = renderResult.Config
	cfg.SensitiveValues = renderResult.Tracker.Values()
	return nil
}

// RenderString renders the template expressions in one spec value with the same functions RenderSpec uses, and
// returns it unchanged when it has none. Unlike RenderSpec it runs no post-render check, since a single value is not
// an artifact: use it to resolve a reference such as an LLM provider's spec.template.
func RenderString(value string, secretResolver funcs.SecretResolver, logger *slog.Logger) (string, error) {
	if !strings.Contains(value, "{{") {
		return value, nil
	}
	funcMap := funcs.BuildFuncMap(&funcs.Deps{
		SecretResolver: secretResolver,
		Tracker:        redact.NewSecretTracker(),
		Logger:         logger,
	})
	rendered, err := render([]byte(value), funcMap)
	if err != nil {
		return "", &RenderError{Cause: err}
	}
	return string(rendered), nil
}

// renderSpec renders Go template expressions in the "spec" portion of a parsed
// artifact config. Only spec fields are processed — apiVersion, kind, and
// metadata are left untouched.
//
// The config must be a struct with JSON tags (e.g., api.RestAPI, api.LLMProviderConfiguration).
// It is marshalled to a generic map, string values within the "spec" key are
// individually rendered through text/template, and the full map is unmarshalled
// back into a new instance of the original concrete type.
func renderSpec(config any, secretResolver funcs.SecretResolver, logger *slog.Logger) (*RenderResult, error) {
	tracker := redact.NewSecretTracker()

	// Marshal the entire config to a generic map so we can isolate "spec".
	configBytes, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal config: %w", err)
	}

	var configMap map[string]any
	if err := json.Unmarshal(configBytes, &configMap); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config to map: %w", err)
	}

	specVal, ok := configMap["spec"]
	if !ok {
		// No spec field — nothing to render, return as-is.
		return &RenderResult{Config: config, Tracker: tracker}, nil
	}

	// Build the FuncMap for template rendering.
	deps := &funcs.Deps{
		SecretResolver: secretResolver,
		Tracker:        tracker,
		Logger:         logger,
	}
	funcMap := funcs.BuildFuncMap(deps)

	// Walk the spec value recursively, rendering template expressions in string values.
	undeployed, _ := secretResolver.(*undeployedSecretResolver)
	renderedSpec, err := renderValue(specVal, funcMap, undeployed)
	if err != nil {
		return nil, fmt.Errorf("failed to render spec templates: %w", err)
	}

	// Replace spec in the map with the rendered version.
	configMap["spec"] = renderedSpec

	// Re-marshal the full map and unmarshal into a new instance of the original type.
	mergedBytes, err := json.Marshal(configMap)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal rendered config map: %w", err)
	}

	// Create a new zero-value of the same concrete type via reflect and unmarshal.
	newPtr := reflect.New(reflect.TypeOf(config)).Interface()
	if err := json.Unmarshal(mergedBytes, newPtr); err != nil {
		return nil, fmt.Errorf("failed to unmarshal rendered config into %T: %w", config, err)
	}

	// Dereference the pointer to return the value type (matching the input convention).
	result := reflect.ValueOf(newPtr).Elem().Interface()

	return &RenderResult{Config: result, Tracker: tracker}, nil
}

// renderValue recursively walks a JSON-decoded value and renders Go template
// expressions found in string values. Non-string values are returned as-is.
//
// Why walk the structure instead of rendering the whole spec as bytes:
// rendering at the leaf string level lets json.Marshal escape special characters
// (", \, newlines) automatically when the map is re-serialized. A byte-level
// render would require every template function to JSON-escape its output,
// which breaks function chaining (e.g. {{ secret "X" | upper }}) because
// intermediate functions would double-escape already-escaped input.
func renderValue(val any, funcMap template.FuncMap, undeployed *undeployedSecretResolver) (any, error) {
	switch v := val.(type) {
	case string:
		if !strings.Contains(v, "{{") {
			return v, nil
		}
		rendered, err := render([]byte(v), funcMap)
		if err != nil {
			return nil, err
		}
		return string(rendered), nil

	case map[string]any:
		result := make(map[string]any, len(v))
		for key, child := range v {
			reads := 0
			if undeployed != nil {
				reads = undeployed.reads
			}
			rendered, err := renderValue(child, funcMap, undeployed)
			if err != nil {
				return nil, fmt.Errorf("field %q: %w", key, err)
			}
			// On undeploy, replace the whole secret-dependent URL. Inserting
			// a placeholder into a fragment such as the port can make a
			// previously valid URL fail validation and block undeploying.
			if _, isString := child.(string); isString && undeployed != nil && undeployed.reads > reads {
				// Validate the structure of an inactive artifact without
				// interpreting a URL placeholder as a context or version.
				switch key {
				case "url":
					rendered = UndeployedSecretPlaceholder
				case "context":
					rendered = "/undeployed"
				case "version", "policyVersion":
					rendered = "v1.0.0"
				case "apiVersion":
					rendered = "gateway.api-platform.wso2.com/v1"
				}
			}
			result[key] = rendered
		}
		return result, nil

	case []any:
		result := make([]any, len(v))
		for i, child := range v {
			rendered, err := renderValue(child, funcMap, undeployed)
			if err != nil {
				return nil, fmt.Errorf("index %d: %w", i, err)
			}
			result[i] = rendered
		}
		return result, nil

	default:
		// Numbers, booleans, nil — return as-is.
		return val, nil
	}
}

// UndeployedSecretPlaceholder stands in for every {{ secret }} value while an
// artifact is rendered in the undeployed state. It is an http URL on the
// reserved .invalid domain, so an undeployed artifact whose upstream URL comes
// from a secret still passes the scheme and host checks of the validators.
const UndeployedSecretPlaceholder = "http://undeployed-secret-not-resolved.invalid"

type undeployedSecretResolver struct{ reads int }

func (r *undeployedSecretResolver) Resolve(string) (string, error) {
	r.reads++
	return UndeployedSecretPlaceholder, nil
}

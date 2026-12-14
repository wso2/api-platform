/*
Copyright 2025.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package config

import (
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/knadh/koanf/parsers/yaml"
	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/providers/env"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"

	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/valuespolicy"
)

// OperatorConfig holds the runtime configuration for the operator
type OperatorConfig struct {
	// Gateway configuration
	Gateway GatewayConfig `koanf:"gateway"`

	// GatewayAPI configures Kubernetes Gateway API reconciliation (Gateway + HTTPRoute).
	GatewayAPI GatewayAPIConfig `koanf:"gateway_api"`

	// Reconciliation configuration
	Reconciliation ReconciliationConfig `koanf:"reconciliation"`

	// Cache selects which objects the operator's informer cache holds.
	Cache CacheConfig `koanf:"cache"`

	// Logging configuration
	Logging LoggingConfig `koanf:"logging"`
}

// GatewayAPIConfig holds settings for gateway.networking.k8s.io resources.
type GatewayAPIConfig struct {
	// Enabled turns on the Gateway API controllers (GatewayClass, Gateway, HTTPRoute).
	// When false they are not started, nothing caches Gateway API resources, and the
	// Service and Deployment caches hold only the gateway chart's own objects. The
	// APIGateway flow and the management resources are unaffected.
	Enabled bool `koanf:"enabled"`

	// GatewayClassNames lists spec.gatewayClassName values this operator manages.
	// Only Gateway and HTTPRoute parentRefs targeting these classes are reconciled.
	GatewayClassNames []string `koanf:"gateway_class_names"`

	// ClusterDomain is the cluster DNS suffix for in-cluster Service URLs (e.g. cluster.local),
	// used when building http://<svc>.<ns>.svc.<ClusterDomain>:<port> for HTTPRoute backends.
	ClusterDomain string `koanf:"cluster_domain"`

	// NodePortAddressOverride, when set, is published verbatim as the Gateway status address
	// for NodePort-backed gateways instead of deriving node addresses from the cluster. This
	// is intended for local environments (e.g. Rancher Desktop / kind) where the node is only
	// reachable via loopback; set it to "127.0.0.1". Leave it empty on real clusters so the
	// operator advertises actual node addresses (ExternalIP, falling back to InternalIP).
	// Sourced from the GATEWAY_API_NODEPORT_ADDRESS_OVERRIDE environment variable.
	NodePortAddressOverride string `koanf:"nodeport_address_override"`
}

// GatewayConfig holds configuration for gateway deployments
type GatewayConfig struct {
	// Helm-only deployment is supported. Manifest/template fields are removed.

	// HelmChartPath is the path to the Helm chart directory
	HelmChartPath string `koanf:"helm_chart_path"`

	// HelmChartName is the name of the Helm chart (for remote charts)
	HelmChartName string `koanf:"helm_chart_name"`

	// HelmChartVersion is the version of the Helm chart
	HelmChartVersion string `koanf:"helm_chart_version"`

	// HelmValuesFilePath is the path to a custom values.yaml file (optional)
	// If not set, the chart's default values.yaml will be used
	HelmValuesFilePath string `koanf:"helm_values_file_path"`

	// InsecureRegistry allows insecure connections to OCI registries (useful for self-signed certs)
	// Note: This skips TLS verification but still uses HTTPS
	InsecureRegistry bool `koanf:"insecure_registry"`

	// PlainHTTP forces the use of plain HTTP (not HTTPS) for OCI registries
	// Useful for local/test registries without TLS
	PlainHTTP bool `koanf:"plain_http"`

	// RegistryCredentialsSecret holds the reference to the registry credentials secret
	RegistryCredentialsSecret *SecretReference `koanf:"registry_credentials_secret"`

	// ValuesPolicy restricts the per-gateway Helm values (the CR overlay merged
	// with the referenced ConfigMap) before the gateway chart is rendered.
	ValuesPolicy ValuesPolicyConfig `koanf:"values_policy"`
}

// ValuesPolicyConfig configures the per-gateway Helm values policy. See
// package valuespolicy for what it refuses.
type ValuesPolicyConfig struct {
	// Enabled turns the policy on (default true).
	Enabled bool `koanf:"enabled"`

	// AllowedImageRegistries lists the image repository prefixes per-gateway
	// values may use. Defaults to the registries the gateway chart uses.
	AllowedImageRegistries []string `koanf:"allowed_image_registries"`
}

// Policy returns the values policy described by this configuration.
func (c ValuesPolicyConfig) Policy() valuespolicy.Policy {
	return valuespolicy.Policy{
		Enabled:                c.Enabled,
		AllowedImageRegistries: c.AllowedImageRegistries,
	}
}

// SecretReference holds a reference to a Kubernetes Secret
type SecretReference struct {
	// Name is the name of the secret
	Name string `koanf:"name"`

	// Namespace is the namespace of the secret
	Namespace string `koanf:"namespace"`

	// UsernameKey is the key in the secret containing the username (default: "username")
	UsernameKey string `koanf:"username_key"`

	// PasswordKey is the key in the secret containing the password (default: "password")
	PasswordKey string `koanf:"password_key"`
}

// ReconciliationConfig holds reconciliation loop configuration
type ReconciliationConfig struct {
	// SyncPeriod is the minimum frequency at which watched resources are reconciled
	SyncPeriod time.Duration `koanf:"sync_period"`

	// MaxConcurrentReconciles is the maximum number of concurrent reconciles
	MaxConcurrentReconciles int `koanf:"max_concurrent_reconciles"`

	// MaxRetryAttempts is the maximum number of retry attempts for gateway operations
	MaxRetryAttempts int `koanf:"max_retry_attempts"`

	// MaxBackoffDuration is the maximum duration for exponential backoff
	MaxBackoffDuration time.Duration `koanf:"max_backoff_duration"`

	// InitialBackoff is the initial backoff duration used when retrying
	InitialBackoff time.Duration `koanf:"initial_backoff"`
}

// CacheConfig keeps objects the operator never reads out of its informer cache, and
// bounds how long a controller waits for that cache to fill at startup.
// Both exclusions are on by default; turn one off only if a resource references an
// object it excludes.
type CacheConfig struct {
	// SyncTimeout is how long each controller waits for the informers it watches to
	// complete their initial list before it fails to start, which stops the operator.
	// On a large cluster the initial list can take longer than the default.
	SyncTimeout time.Duration `koanf:"sync_timeout"`

	// ExcludeHelmReleaseSecrets leaves Secrets labeled owner=helm (Helm's release
	// storage) out of the cache.
	ExcludeHelmReleaseSecrets bool `koanf:"exclude_helm_release_secrets"`

	// ExcludeGatewayChartConfigMaps leaves ConfigMaps labeled
	// app.kubernetes.io/name=gateway (rendered by the gateway chart) out of the cache.
	ExcludeGatewayChartConfigMaps bool `koanf:"exclude_gateway_chart_config_maps"`
}

// LoggingConfig holds logging configuration
type LoggingConfig struct {
	// Level is the log level (debug, info, warn, error)
	Level string `koanf:"level"`

	// Development enables development mode logging
	// Deprecated: Use Format instead
	Development bool `koanf:"development"`

	// Format specifies the log format: "json" or "text"
	Format string `koanf:"format"`
}

// getDefaults returns default configuration as a map
func getDefaults() map[string]interface{} {
	return map[string]interface{}{
		"gateway": map[string]interface{}{
			"helm_chart_name":       "api-platform-gateway",
			"helm_chart_version":    "0.1.0",
			"helm_values_file_path": "",
			"values_policy": map[string]interface{}{
				"enabled":                  true,
				"allowed_image_registries": valuespolicy.DefaultAllowedImageRegistries,
			},
		},
		"gateway_api": map[string]interface{}{
			"enabled":             true,
			"gateway_class_names": []string{"wso2-api-platform"},
			"cluster_domain":      "cluster.local",
		},
		"reconciliation": map[string]interface{}{
			"sync_period":               "10m",
			"max_concurrent_reconciles": 1,
			"max_retry_attempts":        10,
			"max_backoff_duration":      "60s",
			"initial_backoff":           "1s",
		},
		"cache": map[string]interface{}{
			"sync_timeout":                      "2m",
			"exclude_helm_release_secrets":      true,
			"exclude_gateway_chart_config_maps": true,
		},
		"logging": map[string]interface{}{
			"level":       "info",
			"development": true,
			"format":      "text",
		},
	}
}

// LoadConfig loads configuration from file, environment variables, and defaults
// Priority: Environment variables > Config file > Defaults
func LoadConfig(configPath string) (*OperatorConfig, error) {
	k := koanf.New(".")

	// Load defaults
	defaults := getDefaults()
	if err := k.Load(confmap.Provider(defaults, "."), nil); err != nil {
		return nil, fmt.Errorf("failed to load defaults: %w", err)
	}

	// Apply secret reference defaults after defaults are loaded
	k.Set("gateway.registry_credentials_secret.username_key", "username")
	k.Set("gateway.registry_credentials_secret.password_key", "password")

	// Load config file if path is provided and exists
	if configPath != "" {
		if _, err := os.Stat(configPath); err == nil {
			if err := k.Load(file.Provider(configPath), yaml.Parser()); err != nil {
				return nil, fmt.Errorf("failed to load config file %s: %w", configPath, err)
			}
		} else if !os.IsNotExist(err) {
			return nil, fmt.Errorf("failed to access config file %s: %w", configPath, err)
		}
		// If file doesn't exist, just continue with defaults
	}

	// Load environment variables with prefix "GATEWAY_"
	// Example: GATEWAY_USE_HELM=true -> gateway.use_helm
	//          GATEWAY_HELM_CHART_PATH=/path -> gateway.helm_chart_path
	if err := k.Load(env.Provider("GATEWAY_", ".", func(s string) string {
		// Remove GATEWAY_ prefix
		s = strings.TrimPrefix(s, "GATEWAY_")
		// Convert to lowercase
		s = strings.ToLower(s)

		// Map specific environment variables to config keys
		switch s {
		case "helm_chart_path":
			return "gateway.helm_chart_path"
		case "helm_chart_name":
			return "gateway.helm_chart_name"
		case "helm_chart_version":
			return "gateway.helm_chart_version"
		case "helm_values_file_path":
			return "gateway.helm_values_file_path"
		case "values_policy_enabled":
			return "gateway.values_policy.enabled"
		case "values_policy_allowed_image_registries":
			// Comma-separated; parsed after unmarshalling below.
			return ""
		// Keys whose own names contain underscores; the generic mapping below would
		// split them into the wrong path (GATEWAY_API_ENABLED -> api.enabled).
		case "api_enabled":
			return "gateway_api.enabled"
		case "cache_sync_timeout":
			return "cache.sync_timeout"
		case "cache_exclude_helm_release_secrets":
			return "cache.exclude_helm_release_secrets"
		case "cache_exclude_gateway_chart_config_maps":
			return "cache.exclude_gateway_chart_config_maps"
		default:
			// For other vars, use standard mapping (underscore to dot)
			s = strings.ReplaceAll(s, "_", ".")
			return s
		}
	}), nil); err != nil {
		return nil, fmt.Errorf("failed to load environment variables: %w", err)
	}

	// Unmarshal into OperatorConfig struct
	var cfg OperatorConfig
	if err := k.Unmarshal("", &cfg); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config: %w", err)
	}

	if v := strings.TrimSpace(os.Getenv("GATEWAY_API_GATEWAY_CLASS_NAMES")); v != "" {
		var names []string
		for _, p := range strings.Split(v, ",") {
			p = strings.TrimSpace(p)
			if p != "" {
				names = append(names, p)
			}
		}
		if len(names) == 0 {
			return nil, fmt.Errorf("GATEWAY_API_GATEWAY_CLASS_NAMES is set but contains no valid class names")
		}
		cfg.GatewayAPI.GatewayClassNames = names
	}

	if v, ok := os.LookupEnv("GATEWAY_VALUES_POLICY_ALLOWED_IMAGE_REGISTRIES"); ok {
		registries := []string{}
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				registries = append(registries, p)
			}
		}
		cfg.Gateway.ValuesPolicy.AllowedImageRegistries = registries
	}

	if v := strings.TrimSpace(os.Getenv("CLUSTER_DOMAIN")); v != "" {
		cfg.GatewayAPI.ClusterDomain = v
	}

	if v := strings.TrimSpace(os.Getenv("GATEWAY_API_NODEPORT_ADDRESS_OVERRIDE")); v != "" {
		cfg.GatewayAPI.NodePortAddressOverride = v
	}

	// Validate configuration
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid configuration: %w", err)
	}

	return &cfg, nil
}

// Validate validates the configuration
func (c *OperatorConfig) Validate() error {
	c.GatewayAPI.ClusterDomain = strings.Trim(strings.TrimSpace(c.GatewayAPI.ClusterDomain), ".")
	if c.GatewayAPI.ClusterDomain == "" {
		c.GatewayAPI.ClusterDomain = "cluster.local"
	}

	if v := strings.TrimSpace(c.GatewayAPI.NodePortAddressOverride); v != "" {
		if net.ParseIP(v) == nil {
			return fmt.Errorf("gateway_api.nodeport_address_override must be a valid IP address")
		}
		c.GatewayAPI.NodePortAddressOverride = v
	}

	// Validate log level
	validLogLevels := map[string]bool{
		"debug": true,
		"info":  true,
		"warn":  true,
		"error": true,
	}
	if !validLogLevels[c.Logging.Level] {
		return fmt.Errorf("invalid log level: %s (must be debug, info, warn, or error)", c.Logging.Level)
	}

	// Validate log format
	if c.Logging.Format != "" && c.Logging.Format != "json" && c.Logging.Format != "text" {
		return fmt.Errorf("invalid log format: %s (must be json or text)", c.Logging.Format)
	}

	// Validate reconciliation config
	if c.Reconciliation.MaxConcurrentReconciles < 1 {
		return fmt.Errorf("max concurrent reconciles must be at least 1")
	}

	if c.Cache.SyncTimeout <= 0 {
		return fmt.Errorf("cache.sync_timeout must be a positive duration")
	}

	// Validate retry/backoff config
	if c.Reconciliation.MaxRetryAttempts < 1 {
		return fmt.Errorf("max retry attempts must be at least 1")
	}

	if c.Reconciliation.InitialBackoff <= 0 {
		return fmt.Errorf("initial backoff must be a positive duration")
	}

	if c.Reconciliation.MaxBackoffDuration <= 0 {
		return fmt.Errorf("max backoff duration must be a positive duration")
	}

	if c.Reconciliation.MaxBackoffDuration < c.Reconciliation.InitialBackoff {
		return fmt.Errorf("max backoff duration must be greater than or equal to initial backoff")
	}

	return nil
}

// ManagedGatewayClass reports whether the operator should reconcile Gateways and HTTPRoutes for this gatewayClassName.
func (c *OperatorConfig) ManagedGatewayClass(gClass string) bool {
	if gClass == "" {
		return false
	}
	for _, n := range c.GatewayAPI.GatewayClassNames {
		if n == gClass {
			return true
		}
	}
	return false
}

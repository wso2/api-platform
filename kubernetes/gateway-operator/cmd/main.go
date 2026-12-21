/*
 * Copyright (c) 2025-2026, Choreo Labs LLC. (https://choreolabs.com).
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
	"crypto/tls"
	"flag"
	"log/slog"
	"maps"
	"os"
	"strings"

	// Import all Kubernetes client auth plugins (e.g. Azure, GCP, OIDC, etc.)
	// to ensure that exec-entrypoint and run can make use of them.
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlconfig "sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
	gatewayv1beta1 "sigs.k8s.io/gateway-api/apis/v1beta1"

	"github.com/go-logr/logr"
	choreolabsv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/choreolabs/v1"
	apiv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1"
	apiv1alpha1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1alpha1"
	apiv2alpha1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v2alpha1"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/cachescope"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/config"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/controller"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/conversionwebhook"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/pkg/logger"
	//+kubebuilder:scaffold:imports
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(apiextensionsv1.AddToScheme(scheme))

	utilruntime.Must(apiv1.AddToScheme(scheme))
	utilruntime.Must(choreolabsv1.AddToScheme(scheme))
	utilruntime.Must(apiv1alpha1.AddToScheme(scheme))
	utilruntime.Must(apiv2alpha1.AddToScheme(scheme))
	utilruntime.Must(gatewayv1.AddToScheme(scheme))
	utilruntime.Must(gatewayv1beta1.AddToScheme(scheme))
	//+kubebuilder:scaffold:scheme
}

func main() {
	var metricsAddr string
	var enableLeaderElection bool
	var probeAddr string
	var secureMetrics bool
	var enableHTTP2 bool
	var configPath string
	var enableConversionWebhook bool
	var conversionWebhookPort int
	var conversionWebhookService string
	var conversionWebhookSecret string
	var conversionWebhookMaxRequestBytes int64
	var conversionWebhookPQCKeyExchange bool

	flag.StringVar(&metricsAddr, "metrics-bind-address", ":8080", "The address the metric endpoint binds to.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	flag.StringVar(&configPath, "config", "config/config.yaml", "Path to configuration file.")
	flag.BoolVar(&enableLeaderElection, "leader-elect", false,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	flag.BoolVar(&secureMetrics, "metrics-secure", false,
		"If set the metrics endpoint is served securely")
	flag.BoolVar(&enableHTTP2, "enable-http2", false,
		"If set, HTTP/2 will be enabled for the metrics and webhook servers")
	flag.BoolVar(&enableConversionWebhook, "enable-conversion-webhook", true,
		"Serve the APIGateway CRD conversion webhook (v1 <-> v2alpha1) and keep the CRD pointed at it. "+
			"Without it, APIGateway requests through v1alpha1 or v2alpha1 fail.")
	flag.IntVar(&conversionWebhookPort, "conversion-webhook-port", conversionwebhook.DefaultPort,
		"Container port the conversion webhook listens on.")
	flag.StringVar(&conversionWebhookService, "conversion-webhook-service-name", "gateway-operator-webhook",
		"Service in the operator's namespace that routes port 443 to the conversion webhook.")
	flag.StringVar(&conversionWebhookSecret, "conversion-webhook-cert-secret", "gateway-operator-webhook-cert",
		"Secret in the operator's namespace that holds the conversion webhook's CA and serving certificate.")
	flag.Int64Var(&conversionWebhookMaxRequestBytes, "conversion-webhook-max-request-bytes", conversionwebhook.DefaultMaxRequestBytes,
		"Largest ConversionReview request body the conversion webhook accepts.")
	flag.BoolVar(&conversionWebhookPQCKeyExchange, "conversion-webhook-pqc-key-exchange", true,
		"Prefer the hybrid X25519MLKEM768 TLS key exchange on the conversion webhook, with classical groups as fallback.")
	flag.Parse()

	// Load operator configuration first to get logging config
	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		// Use a plain fallback logger for config loading failure
		ctrl.SetLogger(logr.FromSlogHandler(slog.NewTextHandler(os.Stderr, nil)))
		setupLog.Error(err, "unable to load configuration")
		os.Exit(1)
	}

	// Build one shared slog handler/logger for both the controller-runtime
	// setup logger and the application/reconciler logger, so both produce
	// the same output shape.
	handler := logger.NewSlogHandler(logger.Config{
		Level:  cfg.Logging.Level,
		Format: cfg.Logging.Format,
	})
	appLog := slog.New(handler)
	ctrl.SetLogger(logr.FromSlogHandler(handler))

	// if the enable-http2 flag is false (the default), http/2 should be disabled
	// due to its vulnerabilities. More specifically, disabling http/2 will
	// prevent from being vulnerable to the HTTP/2 Stream Cancellation and
	// Rapid Reset CVEs. For more information see:
	// - https://github.com/advisories/GHSA-qppj-fm5r-hxr3
	// - https://github.com/advisories/GHSA-4374-p667-p6c8
	disableHTTP2 := func(c *tls.Config) {
		setupLog.Info("disabling http/2")
		c.NextProtos = []string{"http/1.1"}
	}

	tlsOpts := []func(*tls.Config){}
	if !enableHTTP2 {
		tlsOpts = append(tlsOpts, disableHTTP2)
	}

	// Parse WATCH_NAMESPACES env var
	watchNamespaces := os.Getenv("WATCH_NAMESPACES")
	var defaultNamespaces map[string]cache.Config
	if watchNamespaces != "" {
		nsList := strings.Split(watchNamespaces, ",")
		defaultNamespaces = make(map[string]cache.Config)
		for _, ns := range nsList {
			defaultNamespaces[strings.TrimSpace(ns)] = cache.Config{}
		}
		setupLog.Info("watching specific namespaces", "namespaces", nsList)
	} else {
		setupLog.Info("watching all namespaces (cluster-wide)")
	}

	cacheOpts, err := cachescope.Options(defaultNamespaces, cfg)
	if err != nil {
		setupLog.Error(err, "unable to build cache options")
		os.Exit(1)
	}
	setupLog.Info("informer cache settings",
		"syncTimeout", cfg.Cache.SyncTimeout.String(),
		"helmReleaseSecrets", cfg.Cache.ExcludeHelmReleaseSecrets,
		"gatewayChartConfigMaps", cfg.Cache.ExcludeGatewayChartConfigMaps,
		"servicesAndDeploymentsOutsideGatewayChart", !cfg.GatewayAPI.Enabled)
	// Only the APIGateway CRD, for the conversion webhook's CRD reconciler.
	if cacheOpts.ByObject == nil {
		cacheOpts.ByObject = map[client.Object]cache.ByObject{}
	}
	maps.Copy(cacheOpts.ByObject, conversionwebhook.CacheByObject())

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme: scheme,
		Cache:  cacheOpts,
		// Every controller waits this long for its informers' initial list; none sets
		// its own CacheSyncTimeout, so this is the bound for all of them.
		Controller: ctrlconfig.Controller{
			CacheSyncTimeout: cfg.Cache.SyncTimeout,
		},
		Metrics: metricsserver.Options{
			BindAddress:   metricsAddr,
			SecureServing: secureMetrics,
			TLSOpts:       tlsOpts,
		},
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         enableLeaderElection,
		LeaderElectionID:       "a5e4ae5b.gateway.api-platform.wso2.com",
		// LeaderElectionReleaseOnCancel defines if the leader should step down voluntarily
		// when the Manager ends. This requires the binary to immediately end when the
		// Manager is stopped, otherwise, this setting is unsafe. Setting this significantly
		// speeds up voluntary leader transitions as the new leader don't have to wait
		// LeaseDuration time first.
		//
		// In the default scaffold provided, the program ends immediately after
		// the manager stops, so would be fine to enable this option. However,
		// if you are doing or is intended to do any operation such as perform cleanups
		// after the manager stops then its usage might be unsafe.
		// LeaderElectionReleaseOnCancel: true,
	})
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		os.Exit(1)
	}

	if enableConversionWebhook {
		if err := conversionwebhook.Setup(mgr, conversionwebhook.Options{
			Namespace:       os.Getenv("POD_NAMESPACE"),
			ServiceName:     conversionWebhookService,
			SecretName:      conversionWebhookSecret,
			Port:            conversionWebhookPort,
			MaxRequestBytes: conversionWebhookMaxRequestBytes,
			PQCKeyExchange:  conversionWebhookPQCKeyExchange,
			EnableHTTP2:     enableHTTP2,
			Logger:          appLog,
		}); err != nil {
			setupLog.Error(err, "unable to set up the conversion webhook")
			os.Exit(1)
		}
	} else {
		setupLog.Info("conversion webhook disabled: APIGateway requests through v1alpha1 or v2alpha1 will fail")
	}

	if err = controller.NewGatewayReconciler(
		mgr.GetClient(),
		mgr.GetScheme(),
		cfg,
		appLog,
	).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "APIGateway")
		os.Exit(1)
	}
	if err = controller.NewRestApiReconciler(
		mgr.GetClient(),
		mgr.GetScheme(),
		cfg,
		appLog,
	).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "RestApi")
		os.Exit(1)
	}
	// Gateway API controllers (GatewayClass, Gateway, HTTPRoute). When they are off,
	// nothing watches Gateway API resources, so the operator also runs on clusters
	// without the Gateway API CRDs.
	if cfg.GatewayAPI.Enabled {
		if err = controller.NewK8sGatewayReconciler(
			mgr.GetClient(),
			mgr.GetScheme(),
			cfg,
			appLog,
		).SetupWithManager(mgr); err != nil {
			setupLog.Error(err, "unable to create controller", "controller", "K8sGateway")
			os.Exit(1)
		}
		if err = controller.NewK8sGatewayClassReconciler(
			mgr.GetClient(),
			mgr.GetScheme(),
			cfg,
			appLog,
		).SetupWithManager(mgr); err != nil {
			setupLog.Error(err, "unable to create controller", "controller", "K8sGatewayClass")
			os.Exit(1)
		}
		if err = controller.NewHTTPRouteReconciler(
			mgr.GetClient(),
			mgr.GetScheme(),
			cfg,
			appLog,
		).SetupWithManager(mgr); err != nil {
			setupLog.Error(err, "unable to create controller", "controller", "HTTPRoute")
			os.Exit(1)
		}
	} else {
		setupLog.Info("Gateway API support disabled; GatewayClass, Gateway and HTTPRoute resources are not reconciled")
	}

	// Management-API resource controllers (WSO2 APIGateway flow only).
	// All share one in-memory ResourceTracker keyed by kind+namespace/name.
	resourceTracker := controller.NewResourceTracker()
	managementControllers := []struct {
		name  string
		setup func(ctrl.Manager) error
	}{
		{"LlmProviderTemplate", controller.NewLlmProviderTemplateReconciler(mgr.GetClient(), cfg, appLog, resourceTracker).SetupWithManager},
		{"LlmProvider", controller.NewLlmProviderReconciler(mgr.GetClient(), cfg, appLog, resourceTracker).SetupWithManager},
		{"LlmProxy", controller.NewLlmProxyReconciler(mgr.GetClient(), cfg, appLog, resourceTracker).SetupWithManager},
		{"Mcp", controller.NewMcpReconciler(mgr.GetClient(), cfg, appLog, resourceTracker).SetupWithManager},
		{"Agent", controller.NewAgentReconciler(mgr.GetClient(), cfg, appLog, resourceTracker).SetupWithManager},
		{"ModelEndpoint", controller.NewModelEndpointReconciler(mgr.GetClient(), cfg, appLog, resourceTracker).SetupWithManager},
		{"Model", controller.NewModelReconciler(mgr.GetClient(), cfg, appLog, resourceTracker).SetupWithManager},
		{"Budget", controller.NewBudgetReconciler(mgr.GetClient(), cfg, appLog, resourceTracker).SetupWithManager},
		{"ManagedSecret", controller.NewManagedSecretReconciler(mgr.GetClient(), cfg, appLog, resourceTracker).SetupWithManager},
		{"Certificate", controller.NewCertificateReconciler(mgr.GetClient(), cfg, appLog, resourceTracker).SetupWithManager},
		{"Backend", controller.NewBackendReconciler(mgr.GetClient(), cfg, appLog, resourceTracker).SetupWithManager},
		{"ApiKey", controller.NewApiKeyReconciler(mgr.GetClient(), cfg, appLog, resourceTracker).SetupWithManager},
		{"SubscriptionPlan", controller.NewSubscriptionPlanReconciler(mgr.GetClient(), cfg, appLog, resourceTracker).SetupWithManager},
		{"Subscription", controller.NewSubscriptionReconciler(mgr.GetClient(), cfg, appLog, resourceTracker).SetupWithManager},
	}
	for _, mc := range managementControllers {
		if err := mc.setup(mgr); err != nil {
			setupLog.Error(err, "unable to create controller", "controller", mc.name)
			os.Exit(1)
		}
	}
	//+kubebuilder:scaffold:builder

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}

	setupLog.Info("starting manager")
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}
}

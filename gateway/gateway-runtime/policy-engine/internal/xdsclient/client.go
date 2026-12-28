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

package xdsclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	discoveryv3 "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/kernel"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/metrics"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/registry"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/resolver"
)

// maxRecvMsgSize bounds a single policy-xDS response this client will accept.
//
// It must stay equal to policyXDSMaxMessageSize in the controller's
// pkg/policyxds/server.go, which sets the matching grpc.MaxRecvMsgSize/
// MaxSendMsgSize on the serving side. The two live in separate modules, so the
// value is repeated here rather than shared.
//
// Left unset, gRPC-Go defaults a client's receive limit to 4 MiB
// (defaultClientMaxReceiveMessageSize) while leaving its send limit at
// MaxInt32 — a library default, not anything the gRPC wire protocol requires.
// That asymmetry is what makes the mismatch silent from the controller's side:
// a policy-xDS snapshot is state-of-the-world, one message carrying every
// policy chain for this node, so the controller would serialize and send a
// snapshot above 4 MiB that this client then rejects on receipt with
// ResourceExhausted.
const maxRecvMsgSize = 16 * 1024 * 1024

// Client is the xDS client that subscribes to policy chain configurations via ADS
type Client struct {
	config           *Config
	handler          *ResourceHandler
	reconnectManager *ReconnectManager

	// Connection state
	mu     sync.RWMutex
	state  ClientState
	conn   *grpc.ClientConn
	stream discoveryv3.AggregatedDiscoveryService_StreamAggregatedResourcesClient
	// Track versions separately for each resource type to avoid version confusion
	policyChainVersion       string
	apiKeyVersion            string
	lazyResourceVersion      string
	subscriptionStateVersion string
	routeConfigVersion       string
	currentNonce             string
	// disconnectedSince is when the connection to the controller was last lost; zero
	// while connected. It is kept across failed reconnect attempts, so it marks the
	// start of the whole outage.
	disconnectedSince time.Time
	// configReceived reports whether any configuration has ever been accepted from the
	// controller. It is never reset: the last configuration keeps being served while
	// the connection is down.
	configReceived bool
	// now is the clock used for connection state; replaceable in tests.
	now func() time.Time

	// resolvers is the frozen operation-resolver registry this runtime supports.
	// Advertised in Node.Metadata on every discovery request so the control plane
	// can withhold routes whose resolver this binary does not have.
	resolvers resolver.ResolverRegistry

	// replicaName is the name of this gateway replica, sent in Node.Metadata.
	replicaName string

	// Lifecycle management
	ctx         context.Context
	cancel      context.CancelFunc
	stopOnce    sync.Once
	stoppedCh   chan struct{}
	reconnectCh chan struct{}
}

// NewClient creates a new xDS client. resolvers is the frozen operation-resolver
// registry, used both to validate incoming route resolution config and to
// advertise this runtime's capabilities to the control plane.
func NewClient(config *Config, k *kernel.Kernel, reg *registry.PolicyRegistry, resolvers resolver.ResolverRegistry) (*Client, error) {
	if err := config.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}

	ctx, cancel := context.WithCancel(context.Background())

	return &Client{
		config:           config,
		handler:          NewResourceHandler(k, reg, resolvers),
		resolvers:        resolvers,
		replicaName:      replicaName(),
		reconnectManager: NewReconnectManager(config),
		state:            StateDisconnected,
		// The client starts without a connection.
		disconnectedSince: time.Now(),
		now:               time.Now,
		ctx:               ctx,
		cancel:            cancel,
		stoppedCh:         make(chan struct{}),
		reconnectCh:       make(chan struct{}, 1),
	}, nil
}

// Start starts the xDS client and begins receiving configuration updates
func (c *Client) Start() error {
	slog.InfoContext(c.ctx, "Starting xDS client",
		"server", c.config.ServerAddress,
		"node_id", constants.XDSNodeID,
		"replica", c.replicaName)

	go c.run()

	return nil
}

// Stop gracefully stops the xDS client
func (c *Client) Stop() {
	c.stopOnce.Do(func() {
		slog.InfoContext(c.ctx, "Stopping xDS client")

		c.setState(StateStopped)
		c.cancel()

		// Close connection if open
		c.mu.Lock()
		if c.conn != nil {
			if err := c.conn.Close(); err != nil {
				slog.WarnContext(c.ctx, "Failed to close xDS client connection during stop", "error", err)
			}
			c.conn = nil
		}
		c.mu.Unlock()

		close(c.stoppedCh)
		slog.InfoContext(c.ctx, "xDS client stopped")
	})
}

// Wait blocks until the client is fully stopped
func (c *Client) Wait() {
	<-c.stoppedCh
}

// GetState returns the current client state
func (c *Client) GetState() ClientState {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.state
}

// GetPolicyChainVersion returns the latest ACKed policy chain version from xDS.
func (c *Client) GetPolicyChainVersion() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.policyChainVersion
}

// ConnectionStatus describes the client's connection to the controller.
type ConnectionStatus struct {
	State ClientState
	// Connected reports whether the configuration stream is established.
	Connected bool
	// DisconnectedSince is when the connection was last lost; zero while connected.
	DisconnectedSince time.Time
	// ConfigReceived reports whether any configuration has ever been accepted.
	ConfigReceived bool
}

// ConnectionStatus returns the current state of the connection to the controller.
func (c *Client) ConnectionStatus() ConnectionStatus {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return ConnectionStatus{
		State:             c.state,
		Connected:         c.state == StateConnected,
		DisconnectedSince: c.disconnectedSince,
		ConfigReceived:    c.configReceived,
	}
}

// IsHealthy reports whether the xDS client has received its first policy chain configuration.
func (c *Client) IsHealthy() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.policyChainVersion != ""
}

// setState updates the client state
func (c *Client) setState(state ClientState) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.state != state {
		oldState := c.state
		c.state = state

		// Update metrics based on state. The active-connection gauge counts the
		// established stream, so it moves only on entering or leaving Connected;
		// otherwise every reconnect cycle would leave it one higher.
		if oldState == StateConnected {
			metrics.GRPCConnectionsActive.WithLabelValues("xds").Dec()
			c.disconnectedSince = c.now()
		}
		switch state {
		case StateConnected:
			c.disconnectedSince = time.Time{}
			metrics.XDSConnectionState.WithLabelValues("connected").Set(1)
			metrics.GRPCConnectionsActive.WithLabelValues("xds").Inc()
		case StateDisconnected, StateReconnecting, StateStopped:
			metrics.XDSConnectionState.WithLabelValues("connected").Set(0)
		}
		slog.InfoContext(c.ctx, "Client state changed",
			"old_state", oldState,
			"new_state", state)
	}
}

// run is the main client loop
func (c *Client) run() {
	for {
		select {
		case <-c.ctx.Done():
			return
		default:
		}

		// Attempt to connect and run stream
		if err := c.connectAndRun(); err != nil {
			if c.ctx.Err() != nil {
				// Context cancelled, exit gracefully
				return
			}

			slog.ErrorContext(c.ctx, "Stream error, will reconnect", "error", err)
		}

		// Check if we should stop
		select {
		case <-c.ctx.Done():
			return
		default:
		}

		// Wait before reconnecting
		c.setState(StateReconnecting)
		if err := c.reconnectManager.WaitWithContext(c.ctx); err != nil {
			// Context cancelled during wait
			return
		}
	}
}

// connectAndRun establishes connection and runs the ADS stream
func (c *Client) connectAndRun() error {
	startTime := time.Now()
	c.setState(StateConnecting)

	// Establish gRPC connection
	conn, err := c.dial()
	if err != nil {
		metrics.XDSUpdatesTotal.WithLabelValues("failed", "xds").Inc()
		return fmt.Errorf("failed to dial xDS server: %w", err)
	}

	c.mu.Lock()
	c.conn = conn
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		if c.conn != nil {
			if err := c.conn.Close(); err != nil {
				slog.WarnContext(c.ctx, "Failed to close xDS client connection", "error", err)
			}
			c.conn = nil
		}
		c.mu.Unlock()
	}()

	// Create ADS stream
	client := discoveryv3.NewAggregatedDiscoveryServiceClient(conn)
	stream, err := client.StreamAggregatedResources(c.ctx)
	if err != nil {
		metrics.XDSUpdatesTotal.WithLabelValues("failed", "xds").Inc()
		return fmt.Errorf("failed to create ADS stream: %w", err)
	}

	c.mu.Lock()
	c.stream = stream
	c.mu.Unlock()

	// Opening the stream does not mean the controller accepted it: a controller that
	// rejects every stream still lets it open. The client counts as connected, and the
	// reconnect backoff is reset, only once the first response arrives (see
	// processStream), so a stream that is rejected every cycle neither restarts the
	// outage clock nor redials at the minimum backoff.
	slog.InfoContext(c.ctx, "Opened xDS stream", "server", c.config.ServerAddress)

	// Send initial subscription request
	if err := c.sendDiscoveryRequest("", ""); err != nil {
		return fmt.Errorf("failed to send initial request: %w", err)
	}

	// Process responses
	return c.processStream(stream, func() {
		c.setState(StateConnected)
		c.reconnectManager.Reset()

		// Record successful connection metrics
		metrics.XDSUpdatesTotal.WithLabelValues("success", "xds").Inc()
		metrics.ContextBuildDurationSeconds.WithLabelValues("xds_connection").Observe(time.Since(startTime).Seconds())

		slog.InfoContext(c.ctx, "Connected to xDS server", "server", c.config.ServerAddress)
	})
}

// dial establishes a gRPC connection to the xDS server
func (c *Client) dial() (*grpc.ClientConn, error) {
	ctx, cancel := context.WithTimeout(c.ctx, c.config.ConnectTimeout)
	defer cancel()

	// Loaded on every dial, so certificate files rotated on disk are picked up.
	creds, err := TransportCredentials(c.config)
	if err != nil {
		return nil, fmt.Errorf("failed to load TLS config: %w", err)
	}
	opts := []grpc.DialOption{grpc.WithTransportCredentials(creds)}

	// The ADS stream is idle between config pushes, and the client only
	// writes after it receives a response. Without keepalive a connection
	// that dies silently (controller restart, dropped conntrack/NAT entry)
	// leaves processStream blocked in Recv forever and the engine stops
	// receiving config. The PING makes gRPC close the dead connection so
	// Recv returns an error and run() reconnects.
	opts = append(opts,
		grpc.WithBlock(),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(maxRecvMsgSize)),
		grpc.WithKeepaliveParams(keepaliveParams(c.config)),
	)

	conn, err := grpc.DialContext(ctx, c.config.ServerAddress, opts...)
	if err != nil {
		return nil, err
	}

	return conn, nil
}

// loadTLSConfig loads TLS configuration from files
// keepaliveParams returns the client keepalive settings for the xDS
// connection. PermitWithoutStream keeps pinging between the dial and the
// stream being opened; gateway-controller's EnforcementPolicy allows it.
func keepaliveParams(cfg *Config) keepalive.ClientParameters {
	return keepalive.ClientParameters{
		Time:                cfg.KeepaliveTime,
		Timeout:             cfg.KeepaliveTimeout,
		PermitWithoutStream: true,
	}
}

func (c *Client) loadTLSConfig() (*tls.Config, error) {
	return loadTLSConfig(c.config)
}

// TransportCredentials returns the credentials a connection to the controller's policy
// server uses: mTLS when cfg enables TLS, plaintext otherwise. The shared counter stream
// (internal/counters) connects with the same ones as the xDS stream.
func TransportCredentials(cfg *Config) (credentials.TransportCredentials, error) {
	if !cfg.TLSEnabled {
		return insecure.NewCredentials(), nil
	}
	tlsConfig, err := loadTLSConfig(cfg)
	if err != nil {
		return nil, err
	}
	return credentials.NewTLS(tlsConfig), nil
}

// loadTLSConfig loads the client TLS configuration cfg names.
func loadTLSConfig(cfg *Config) (*tls.Config, error) {
	cert, err := tls.LoadX509KeyPair(cfg.TLSCertPath, cfg.TLSKeyPath)
	if err != nil {
		return nil, fmt.Errorf("failed to load client certificate: %w", err)
	}

	caCert, err := os.ReadFile(cfg.TLSCAPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read CA certificate: %w", err)
	}

	caCertPool := x509.NewCertPool()
	if !caCertPool.AppendCertsFromPEM(caCert) {
		return nil, fmt.Errorf("failed to parse CA certificate")
	}

	// CipherSuites/CurvePreferences reuse the admin TLS listener's own
	// parsers (policy-engine/internal/config) rather than duplicating the
	// curve-name-to-tls.CurveID map here. CurvePreferences is what lets this
	// client offer the FIPS 203 X25519MLKEM768 hybrid group ahead of
	// classical curves when the operator opts in via xds.tls.ecdh_curves;
	// gateway-controller's policy xDS server falls back to a later classical
	// entry if it doesn't support the hybrid group.
	cipherSuites, err := config.ParseAdminCiphers(cfg.TLSCiphers)
	if err != nil {
		return nil, fmt.Errorf("invalid xds.tls.ciphers: %w", err)
	}
	curves, err := config.ParseAdminEcdhCurves(cfg.TLSEcdhCurves)
	if err != nil {
		return nil, fmt.Errorf("invalid xds.tls.ecdh_curves: %w", err)
	}

	return &tls.Config{
		Certificates:     []tls.Certificate{cert},
		RootCAs:          caCertPool,
		MinVersion:       tls.VersionTLS12,
		CipherSuites:     cipherSuites,
		CurvePreferences: curves,
	}, nil
}

// replicaName returns the name of this gateway replica: the one it was given, or else the
// hostname, which is the pod name on Kubernetes. docker-entrypoint.sh gives an empty name
// when it can't use the configured one; it is kept, so that the Router and the policy engine
// always go by the same name.
func replicaName() string {
	if name, set := os.LookupEnv(constants.ReplicaNameEnv); set {
		return name
	}
	name, err := os.Hostname()
	if err != nil {
		slog.Warn("Failed to read the hostname; the controller will show this replica by its address", "error", err)
		return ""
	}
	return name
}

// discoveryNode builds the Node this runtime presents on every discovery request.
//
// Beyond identity it advertises what this binary can actually do with the
// resources it is about to receive: the resolution protocol version it implements
// and the sorted list of operation resolvers it has registered. The control plane
// uses that to withhold a route whose resolver this runtime does not have, instead
// of sending it and having every request to it fail to resolve.
//
// The metadata is rebuilt per request rather than cached: it is a handful of string
// copies against a network round trip, and building it from the live registry means
// it cannot go stale relative to what the binary actually serves.
func (c *Client) discoveryNode() *corev3.Node {
	node := &corev3.Node{
		Id:      constants.XDSNodeID,
		Cluster: constants.XDSCluster,
	}

	names := []string{}
	if c.resolvers != nil {
		names = c.resolvers.Names()
	}
	supported := make([]*structpb.Value, 0, len(names))
	for _, name := range names {
		supported = append(supported, structpb.NewStringValue(name))
	}

	node.Metadata = &structpb.Struct{
		Fields: map[string]*structpb.Value{
			constants.NodeMetaResolutionProtocolVersion: structpb.NewNumberValue(float64(resolver.ProtocolVersion)),
			constants.NodeMetaSupportedResolvers: structpb.NewListValue(
				&structpb.ListValue{Values: supported},
			),
			constants.NodeMetaReplicaName: structpb.NewStringValue(c.replicaName),
		},
	}
	return node
}

// sendDiscoveryRequest sends a DiscoveryRequest to the xDS server
func (c *Client) sendDiscoveryRequest(versionInfo, responseNonce string) error {
	c.mu.RLock()
	stream := c.stream
	policyVersion := c.policyChainVersion
	apiKeyVersion := c.apiKeyVersion
	lazyResourceVersion := c.lazyResourceVersion
	subscriptionVersion := c.subscriptionStateVersion
	c.mu.RUnlock()

	if stream == nil {
		return fmt.Errorf("stream is not available")
	}

	// Send policy chain subscription with its own version
	policyReq := &discoveryv3.DiscoveryRequest{
		TypeUrl:       PolicyChainTypeURL,
		VersionInfo:   policyVersion,
		ResponseNonce: responseNonce,
		Node:          c.discoveryNode(),
	}

	slog.DebugContext(c.ctx, "Sending policy chain discovery request",
		"type_url", policyReq.TypeUrl,
		"version", policyVersion,
		"nonce", responseNonce)

	if err := stream.Send(policyReq); err != nil {
		return fmt.Errorf("failed to send policy chain request: %w", err)
	}

	// Send API key subscription with its own version
	apiKeyReq := &discoveryv3.DiscoveryRequest{
		TypeUrl:       APIKeyStateTypeURL,
		VersionInfo:   apiKeyVersion,
		ResponseNonce: responseNonce,
		Node:          c.discoveryNode(),
	}

	slog.DebugContext(c.ctx, "Sending API key discovery request",
		"type_url", apiKeyReq.TypeUrl,
		"version", apiKeyVersion,
		"nonce", responseNonce)

	if err := stream.Send(apiKeyReq); err != nil {
		return fmt.Errorf("failed to send API key request: %w", err)
	}

	// Send lazy resource subscription with its own version
	lazyResourceReq := &discoveryv3.DiscoveryRequest{
		TypeUrl:       LazyResourceTypeURL,
		VersionInfo:   lazyResourceVersion,
		ResponseNonce: responseNonce,
		Node:          c.discoveryNode(),
	}

	slog.DebugContext(c.ctx, "Sending lazy resource discovery request",
		"type_url", lazyResourceReq.TypeUrl,
		"version", lazyResourceVersion,
		"nonce", responseNonce)

	if err := stream.Send(lazyResourceReq); err != nil {
		return fmt.Errorf("failed to send lazy resource request: %w", err)
	}

	// Send subscription state subscription with its own version
	subscriptionReq := &discoveryv3.DiscoveryRequest{
		TypeUrl:       SubscriptionStateTypeURL,
		VersionInfo:   subscriptionVersion,
		ResponseNonce: responseNonce,
		Node:          c.discoveryNode(),
	}

	slog.DebugContext(c.ctx, "Sending subscription state discovery request",
		"type_url", subscriptionReq.TypeUrl,
		"version", subscriptionVersion,
		"nonce", responseNonce)

	if err := stream.Send(subscriptionReq); err != nil {
		return fmt.Errorf("failed to send subscription state request: %w", err)
	}

	// Send route config subscription
	routeConfigReq := &discoveryv3.DiscoveryRequest{
		TypeUrl:       RouteConfigTypeURL,
		VersionInfo:   "", // Initial request
		ResponseNonce: responseNonce,
		Node:          c.discoveryNode(),
	}

	slog.DebugContext(c.ctx, "Sending route config discovery request",
		"type_url", routeConfigReq.TypeUrl,
		"nonce", responseNonce)

	if err := stream.Send(routeConfigReq); err != nil {
		return fmt.Errorf("failed to send route config request: %w", err)
	}

	return nil
}

// processStream processes incoming DiscoveryResponse messages
// processStream reads responses until the stream ends. onFirstResponse, when not nil,
// runs once, when the first response arrives: that is when the controller has
// accepted the stream.
func (c *Client) processStream(stream discoveryv3.AggregatedDiscoveryService_StreamAggregatedResourcesClient, onFirstResponse func()) error {
	for {
		// Receive response
		resp, err := stream.Recv()
		if err == io.EOF {
			slog.InfoContext(c.ctx, "xDS stream closed by server")
			return err
		}
		if err != nil {
			return fmt.Errorf("error receiving from stream: %w", err)
		}
		if onFirstResponse != nil {
			onFirstResponse()
			onFirstResponse = nil
		}

		// Process response
		if err := c.handleDiscoveryResponse(resp); err != nil {
			slog.ErrorContext(c.ctx, "Failed to handle discovery response",
				"type_url", resp.TypeUrl,
				"version", resp.VersionInfo,
				"error", err)

			// Send NACK with the appropriate current version for this resource type
			c.mu.RLock()
			currentVersion := ""
			switch resp.TypeUrl {
			case PolicyChainTypeURL:
				currentVersion = c.policyChainVersion
			case APIKeyStateTypeURL:
				currentVersion = c.apiKeyVersion
			case LazyResourceTypeURL:
				currentVersion = c.lazyResourceVersion
			case SubscriptionStateTypeURL:
				currentVersion = c.subscriptionStateVersion
			case RouteConfigTypeURL:
				currentVersion = c.routeConfigVersion
			}
			c.mu.RUnlock()

			if sendErr := c.sendDiscoveryRequestForType(resp.TypeUrl, currentVersion, resp.Nonce, true); sendErr != nil {
				return fmt.Errorf("failed to send NACK: %w", sendErr)
			}

			// Record NACK metric
			metrics.XDSUpdatesTotal.WithLabelValues("nack", "xds").Inc()
			continue
		}

		// Update version for the specific resource type and send ACK
		c.mu.Lock()
		switch resp.TypeUrl {
		case PolicyChainTypeURL:
			c.policyChainVersion = resp.VersionInfo
		case APIKeyStateTypeURL:
			c.apiKeyVersion = resp.VersionInfo
		case LazyResourceTypeURL:
			c.lazyResourceVersion = resp.VersionInfo
		case SubscriptionStateTypeURL:
			c.subscriptionStateVersion = resp.VersionInfo
		case RouteConfigTypeURL:
			c.routeConfigVersion = resp.VersionInfo
		}
		c.currentNonce = resp.Nonce
		c.configReceived = true
		c.mu.Unlock()

		// Send ACK for this specific resource type
		if err := c.sendDiscoveryRequestForType(resp.TypeUrl, resp.VersionInfo, resp.Nonce, false); err != nil {
			return fmt.Errorf("failed to send ACK: %w", err)
		}

		// Record successful ACK metric
		metrics.XDSUpdatesTotal.WithLabelValues("ack", "xds").Inc()

		// Record snapshot size metric
		var resourceType string
		switch resp.TypeUrl {
		case PolicyChainTypeURL:
			resourceType = "policy_chain"
		case APIKeyStateTypeURL:
			resourceType = "api_key_state"
		case LazyResourceTypeURL:
			resourceType = "lazy_resource"
		case SubscriptionStateTypeURL:
			resourceType = "subscription_state"
		default:
			resourceType = "unknown"
		}

		// Calculate total size of resources in bytes
		var totalSize int
		for _, resource := range resp.Resources {
			totalSize += proto.Size(resource)
		}

		// Record snapshot size
		metrics.SnapshotSize.WithLabelValues(resourceType).Set(float64(totalSize))

		slog.InfoContext(c.ctx, "Successfully processed and ACKed discovery response",
			"type_url", resp.TypeUrl,
			"version", resp.VersionInfo,
			"num_resources", len(resp.Resources))
	}
}

// sendDiscoveryRequestForType sends a DiscoveryRequest for a specific resource type with its own version.
// rejected says that the response with this nonce was not applied (a NACK).
func (c *Client) sendDiscoveryRequestForType(typeURL, versionInfo, responseNonce string, rejected bool) error {
	c.mu.RLock()
	stream := c.stream
	c.mu.RUnlock()

	if stream == nil {
		return fmt.Errorf("stream is not available")
	}

	req := &discoveryv3.DiscoveryRequest{
		TypeUrl:       typeURL,
		VersionInfo:   versionInfo,
		ResponseNonce: responseNonce,
		Node:          c.discoveryNode(),
	}
	if rejected {
		// The reason stays in this replica's log: it can quote policy parameters.
		req.ErrorDetail = status.New(codes.InvalidArgument, "the policy engine could not apply the update; see its log for the reason").Proto()
	}

	slog.DebugContext(c.ctx, "Sending discovery request for specific type",
		"type_url", typeURL,
		"version", versionInfo,
		"nonce", responseNonce)

	if err := stream.Send(req); err != nil {
		return fmt.Errorf("failed to send request for %s: %w", typeURL, err)
	}

	return nil
}

// handleDiscoveryResponse processes a DiscoveryResponse
func (c *Client) handleDiscoveryResponse(resp *discoveryv3.DiscoveryResponse) error {
	slog.InfoContext(c.ctx, "Received discovery response",
		"type_url", resp.TypeUrl,
		"version", resp.VersionInfo,
		"nonce", resp.Nonce,
		"num_resources", len(resp.Resources))

	// Handle different resource types
	switch resp.TypeUrl {
	case PolicyChainTypeURL:
		// Handle policy chain updates
		return c.handler.HandlePolicyChainUpdate(c.ctx, resp.Resources, resp.VersionInfo)

	case APIKeyStateTypeURL:
		// Handle API key operation updates
		resourceMap := make(map[string]*anypb.Any)
		for i, resource := range resp.Resources {
			resourceMap[fmt.Sprintf("resource_%d", i)] = resource
		}
		return c.handler.apiKeyHandler.HandleAPIKeyOperation(c.ctx, resourceMap)

	case LazyResourceTypeURL:
		// Handle lazy resource updates
		resourceMap := make(map[string]*anypb.Any)
		for i, resource := range resp.Resources {
			resourceMap[fmt.Sprintf("resource_%d", i)] = resource
		}
		return c.handler.lazyResourceHandler.HandleLazyResourceUpdate(c.ctx, resourceMap)

	case SubscriptionStateTypeURL:
		// Handle subscription state updates
		resourceMap := make(map[string]*anypb.Any)
		for i, resource := range resp.Resources {
			resourceMap[fmt.Sprintf("resource_%d", i)] = resource
		}
		return c.handler.subscriptionHandler.HandleSubscriptionState(c.ctx, resourceMap)

	case RouteConfigTypeURL:
		// Handle route config updates (metadata + resolver)
		return c.handler.HandleRouteConfigUpdate(c.ctx, resp.Resources, resp.VersionInfo)

	default:
		return fmt.Errorf("unexpected type URL: %s", resp.TypeUrl)
	}
}

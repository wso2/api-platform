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

package controller

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"log/slog"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	apiv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/auth"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/config"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/gatewayclient"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/registry"
)

// ResourceTrackingStatus tracks the deployment state in memory. Mirrors
// APITrackingStatus on RestApiReconciler but is shared across the new kinds
// reconciled via GenericReconciler.
type ResourceTrackingStatus string

const (
	ResourceStatusProcessing ResourceTrackingStatus = "Processing"
	ResourceStatusRetrying   ResourceTrackingStatus = "Retrying"
	ResourceStatusDeployed   ResourceTrackingStatus = "Deployed"
	// ResourceStatusFailed is a terminal failure at the entry's generation. A status
	// that does not show it yet gets FailedCondition, never a success.
	ResourceStatusFailed ResourceTrackingStatus = "Failed"
)

// ResourceTrackingEntry mirrors APITrackingEntry but is decoupled from the
// RestApi-specific reconciler so the same tracker can be reused by the
// generic reconciler.
type ResourceTrackingEntry struct {
	Generation    int64
	Status        ResourceTrackingStatus
	GatewayKey    string
	Id            string
	Fingerprint   string
	RetryCount    int
	LastRetryTime time.Time
	NextRetryTime time.Time
	// GatewayDeploySucceeded is true after Adapter.Deploy returns nil while the
	// in-memory programmed condition / status write may still be pending. Used
	// so a failed Status().Update does not strand the tracker on Deployed with
	// stale observedGeneration (see decideAndProcess + handleDeploymentSuccess).
	GatewayDeploySucceeded bool
	// GatewayObserved is the target gateway's Programmed state when the latest
	// deployment attempt called it (see gatewayReprogrammedSinceFailure).
	GatewayObserved gatewayObservation
	// CertificatesObserved is the state of the certificates the resource names when
	// the latest deployment attempt called the gateway (certificateDependent adapters).
	CertificatesObserved certificateObservation
	// ExternalDepsObserved is the external-dependency fingerprint when the latest
	// deployment attempt called the gateway (externalDepsObserver adapters).
	ExternalDepsObserved externalDepsObservation
	// FailedCondition is the Programmed condition of a Failed entry, written again
	// while the status does not show it.
	FailedCondition *metav1.Condition
}

// externalDepsObservation is an externalDepsObserver fingerprint taken by a
// deployment attempt. Recorded is false until one is taken.
type externalDepsObservation struct {
	Recorded    bool
	Fingerprint string
}

// ResourceTracker is the shared in-memory tracker used by the generic
// reconciler. Keys are namespace/name/kind triples so multiple kinds can
// share a single tracker without collision.
type ResourceTracker struct {
	mu      sync.RWMutex
	entries map[string]*ResourceTrackingEntry
}

// NewResourceTracker constructs an empty ResourceTracker.
func NewResourceTracker() *ResourceTracker {
	return &ResourceTracker{entries: make(map[string]*ResourceTrackingEntry)}
}

// Get returns a copy of the entry under key (if any).
func (t *ResourceTracker) Get(key string) (*ResourceTrackingEntry, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	e, ok := t.entries[key]
	if !ok {
		return nil, false
	}
	c := *e
	return &c, true
}

// Set stores entry under key.
func (t *ResourceTracker) Set(key string, entry *ResourceTrackingEntry) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.entries[key] = entry
}

// Delete removes the entry under key.
func (t *ResourceTracker) Delete(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.entries, key)
}

// DeployResult captures the outcome of an adapter Deploy call. Id is set
// when the gateway-controller assigns a UUID (Subscription, SubscriptionPlan,
// Certificate) so the controller can persist it to Status.Id for use on
// subsequent update/delete.
type DeployResult struct {
	// Id is the gateway-issued identifier, when applicable.
	Id string
	// Fingerprint is the external-dependency fingerprint captured at deploy time.
	// When non-empty it is stored on the tracking entry and forwarded to
	// onExternalDepsApplied, and written to status for a deployedContentRecorder,
	// so the record reflects the exact state deployed rather than a re-computed
	// (potentially racy) value.
	Fingerprint string
}

// ResourceAdapter abstracts the per-kind specifics for the generic
// reconciler. Implementations are supplied by each per-kind controller and
// must be safe for concurrent use.
type ResourceAdapter interface {
	// Kind returns the controller's CR kind label, used in logs/keys.
	Kind() string

	// FinalizerName returns the finalizer attached to the CR.
	FinalizerName() string

	// NewObject returns a fresh empty CR pointer (e.g. &v1alpha1.LlmProvider{}).
	NewObject() client.Object

	// Handle returns the management-API handle for the CR. For envelope
	// kinds this is typically obj.GetName(); for UUID-keyed kinds it is
	// the persisted Status.Id (or empty when not yet deployed).
	Handle(obj client.Object) string

	// IsUUIDKeyed indicates that the resource is addressed by a
	// gateway-issued UUID after the first successful deploy. UUID-keyed
	// resources are never probed via Exists; the controller decides
	// POST vs PUT based on the persisted Status.Id.
	IsUUIDKeyed() bool

	// Status accessors for shared lifecycle fields.
	GetStatus(obj client.Object) *apiv1.ResourceStatus
	SetStatusId(obj client.Object, id string)

	// Selection: returns (namespace, labels) used to find a matching
	// gateway via registry.GatewayRegistry.FindMatchingGateways.
	GatewaySelectionKey(obj client.Object) (namespace string, labels map[string]string)

	// Deploy synchronises the CR to the gateway.
	Deploy(ctx context.Context, k8sClient client.Client, gatewayEndpoint string, obj client.Object, authFn gatewayclient.AuthHeaderFunc) (DeployResult, error)

	// Delete removes the CR from the gateway. Implementations must treat
	// "not found" / missing-id as success so finalizer removal is
	// idempotent.
	Delete(ctx context.Context, gatewayEndpoint string, obj client.Object, authFn gatewayclient.AuthHeaderFunc) error
}

// GenericReconciler hosts the shared decision/tracker/retry/cleanup logic
// extracted from RestApiReconciler. Per-kind controllers compose this by
// injecting a ResourceAdapter.
type GenericReconciler struct {
	client.Client
	Adapter ResourceAdapter
	Config  *config.OperatorConfig
	Logger  *slog.Logger
	Tracker *ResourceTracker
	// Recorder emits Kubernetes Events; nil emits none.
	Recorder record.EventRecorder
}

// bindEventRecorder gives the reconciler mgr's event recorder unless it has one.
func (r *GenericReconciler) bindEventRecorder(mgr ctrl.Manager) {
	if r.Recorder == nil {
		r.Recorder = mgr.GetEventRecorderFor("gateway-operator")
	}
}

// finalizerPatch patches only metadata.finalizers. A full Update would write back
// the whole object as this build's Go types see it, dropping any spec field a newer
// CRD added. The optimistic lock keeps a concurrent finalizer change from being lost.
func finalizerPatch(base client.Object) client.Patch {
	return client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})
}

// trackingKey is the per-CR key used in ResourceTracker.
func (r *GenericReconciler) trackingKey(req ctrl.Request) string {
	return fmt.Sprintf("%s|%s", r.Adapter.Kind(), req.String())
}

// Reconcile implements the controller-runtime Reconciler interface. It is
// expected to be wired up by the per-kind controller's SetupWithManager.
func (r *GenericReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := r.Logger.With(
		slog.String("controller", r.Adapter.Kind()),
		slog.String("namespace", req.Namespace),
		slog.String("name", req.Name),
	)

	obj := r.Adapter.NewObject()
	if err := r.Get(ctx, req.NamespacedName, obj); err != nil {
		if apierrors.IsNotFound(err) {
			r.Tracker.Delete(r.trackingKey(req))
			return ctrl.Result{}, nil
		}
		log.Error("unable to fetch resource", slog.Any("error", err))
		return ctrl.Result{}, err
	}

	log.Info("Reconciling",
		slog.String("name", obj.GetName()),
		slog.String("namespace", obj.GetNamespace()),
		slog.Int64("generation", obj.GetGeneration()))

	if !obj.GetDeletionTimestamp().IsZero() {
		return r.reconcileDeletion(ctx, obj)
	}

	if !controllerutil.ContainsFinalizer(obj, r.Adapter.FinalizerName()) {
		base := obj.DeepCopyObject().(client.Object)
		controllerutil.AddFinalizer(obj, r.Adapter.FinalizerName())
		if err := r.Patch(ctx, obj, finalizerPatch(base)); err != nil {
			log.Error("failed to add finalizer", slog.Any("error", err))
			return ctrl.Result{}, err
		}
		return ctrl.Result{Requeue: true}, nil
	}

	statusPtr := r.Adapter.GetStatus(obj)
	progCond := meta.FindStatusCondition(statusPtr.Conditions, apiv1.ConditionProgrammed)
	statusObservedGen := int64(0)
	if progCond != nil {
		statusObservedGen = progCond.ObservedGeneration
	}

	trackingKey := r.trackingKey(req)
	entry, hasEntry := r.Tracker.Get(trackingKey)

	return r.decideAndProcess(ctx, obj, trackingKey, obj.GetGeneration(), statusObservedGen, progCond, entry, hasEntry)
}

// externalDepsDrifter is implemented by adapters whose effective spec can change
// without a metadata.generation bump (for example an ApiKey value resolved from
// a watched Secret). The generic reconciler consults this before the
// "already deployed, skipping" short-circuit.
type externalDepsDrifter interface {
	needsRedeployForExternalDeps(ctx context.Context, c client.Client, obj client.Object) (bool, error)
	// onExternalDepsApplied is called after a successful deployment. fingerprint
	// is the value returned by Deploy so the annotation is set to the exact
	// state that was deployed, avoiding a racy re-computation.
	onExternalDepsApplied(ctx context.Context, c client.Client, obj client.Object, fingerprint string) error
}

// externalDepsObserver is implemented by adapters whose deployment can fail on an
// external dependency, such as a Secret created after the resource, that a later
// change fixes without a metadata.generation bump.
type externalDepsObserver interface {
	// observeExternalDeps fingerprints the dependencies. One that does not exist is
	// part of the fingerprint, not an error.
	observeExternalDeps(ctx context.Context, c client.Client, obj client.Object) (string, error)
}

// deployedContentRecorder is implemented by adapters that keep in status a fingerprint
// of what the gateway accepted (DeployResult.Fingerprint). It is written in the same
// status update as status.id, so a failed write or a restart cannot leave one without
// the other.
type deployedContentRecorder interface {
	// recordDeployedContent sets fingerprint on obj's status, reporting whether it changed.
	recordDeployedContent(obj client.Object, fingerprint string) bool
}

func deploymentAlreadySyncedToGeneration(status *apiv1.ResourceStatus, generation int64) bool {
	if status == nil {
		return false
	}
	acc := meta.FindStatusCondition(status.Conditions, apiv1.ConditionAccepted)
	prog := meta.FindStatusCondition(status.Conditions, apiv1.ConditionProgrammed)
	if acc == nil || prog == nil {
		return false
	}
	if acc.Status != metav1.ConditionTrue || prog.Status != metav1.ConditionTrue {
		return false
	}
	return acc.ObservedGeneration == generation && prog.ObservedGeneration == generation
}

func (r *GenericReconciler) decideAndProcess(
	ctx context.Context,
	obj client.Object,
	trackingKey string,
	crGeneration, statusObservedGen int64,
	progCond *metav1.Condition,
	entry *ResourceTrackingEntry,
	hasEntry bool,
) (ctrl.Result, error) {
	log := r.Logger.With(slog.String("controller", r.Adapter.Kind()), slog.String("name", obj.GetName()))

	if crGeneration == statusObservedGen && progCond != nil && progCond.Status == metav1.ConditionTrue {
		if drift, ok := r.Adapter.(externalDepsDrifter); ok {
			need, err := drift.needsRedeployForExternalDeps(ctx, r.Client, obj)
			if err != nil {
				return ctrl.Result{}, err
			}
			if need {
				log.Info("external dependency drift detected; redeploying gateway state",
					slog.String("name", obj.GetName()),
					slog.Int64("generation", crGeneration))
				return r.processDeployment(ctx, obj, trackingKey, crGeneration)
			}
		}
		if r.Adapter.IsUUIDKeyed() {
			if st := r.Adapter.GetStatus(obj); st != nil && st.Id == "" {
				log.Info("Programmed=True but status.id is empty; reconciling uuid-keyed gateway id",
					slog.String("name", obj.GetName()),
					slog.Int64("generation", crGeneration))
				return r.processDeployment(ctx, obj, trackingKey, crGeneration)
			}
		}
		next := &ResourceTrackingEntry{Generation: crGeneration, Status: ResourceStatusDeployed}
		if hasEntry && entry != nil {
			if entry.GatewayKey != "" {
				next.GatewayKey = entry.GatewayKey
			}
			if entry.Id != "" {
				next.Id = entry.Id
			}
		}
		if next.Id == "" {
			if st := r.Adapter.GetStatus(obj); st != nil && st.Id != "" {
				next.Id = st.Id
			}
		}
		r.Tracker.Set(trackingKey, next)
		log.Debug("already deployed, skipping",
			slog.String("name", obj.GetName()),
			slog.Int64("generation", crGeneration))
		return ctrl.Result{}, nil
	}

	// A terminal failure at the current generation is otherwise never retried. Retry it
	// once when the target gateway has become Programmed since the failure, for example
	// after an admin credential rotation rolled out or a missing admin Secret was created.
	if crGeneration == statusObservedGen && progCond != nil &&
		progCond.Status == metav1.ConditionFalse && progCond.Reason == apiv1.ReasonDeploymentFailed {
		var observed gatewayObservation
		if hasEntry && entry != nil && entry.Generation == crGeneration {
			observed = entry.GatewayObserved
		}
		if gw := r.findTargetGateway(obj); gw != nil &&
			gatewayReprogrammedSinceFailure(ctx, r.Client, gw, observed, r.Adapter.GetStatus(obj).LastUpdateTime) {
			log.Info("target gateway was programmed after this resource failed; retrying deployment",
				slog.String("name", obj.GetName()),
				slog.String("gateway", gw.Namespace+"/"+gw.Name),
				slog.Int64("generation", crGeneration))
			// Keeps the failed attempt's observation until the retry calls the gateway, so a
			// retry whose initial status write fails is not lost.
			retry := &ResourceTrackingEntry{Generation: crGeneration, Status: ResourceStatusRetrying, GatewayObserved: observed}
			if hasEntry && entry != nil {
				retry.Id = entry.Id
			}
			r.Tracker.Set(trackingKey, retry)
			return r.processDeployment(ctx, obj, trackingKey, crGeneration)
		}
	}

	// A deployment the gateway rejected because a certificate the resource names was
	// not uploaded yet is retried once such a certificate is uploaded or replaced.
	if dep, ok := r.Adapter.(certificateDependent); ok && deployRejectedAt(r.Adapter.GetStatus(obj).Conditions, crGeneration) {
		var observed certificateObservation
		var gwObserved gatewayObservation
		if hasEntry && entry != nil && entry.Generation == crGeneration {
			observed = entry.CertificatesObserved
			gwObserved = entry.GatewayObserved
		}
		if certificatesChangedSinceFailure(ctx, r.Client, dep.certificateRefs(obj), observed, r.Adapter.GetStatus(obj).LastUpdateTime) {
			log.Info("a certificate this resource names was uploaded after its deployment failed; retrying deployment",
				slog.String("name", obj.GetName()),
				slog.Int64("generation", crGeneration))
			retry := &ResourceTrackingEntry{Generation: crGeneration, Status: ResourceStatusRetrying,
				GatewayObserved: gwObserved, CertificatesObserved: observed}
			if hasEntry && entry != nil {
				retry.Id = entry.Id
			}
			r.Tracker.Set(trackingKey, retry)
			return r.processDeployment(ctx, obj, trackingKey, crGeneration)
		}
	}

	// A deployment that failed on an external dependency, such as a Secret that did not
	// exist yet, is retried once that dependency changes. Without an observation from the
	// failed attempt (the operator restarted since), it is retried once to take one.
	if obs, ok := r.Adapter.(externalDepsObserver); ok && deployRejectedAt(r.Adapter.GetStatus(obj).Conditions, crGeneration) {
		retry := &ResourceTrackingEntry{Generation: crGeneration, Status: ResourceStatusRetrying}
		if hasEntry && entry != nil && entry.Generation == crGeneration {
			retry.ExternalDepsObserved = entry.ExternalDepsObserved
			retry.GatewayObserved = entry.GatewayObserved
			retry.CertificatesObserved = entry.CertificatesObserved
		}
		now, err := obs.observeExternalDeps(ctx, r.Client, obj)
		if err != nil {
			return ctrl.Result{}, err
		}
		if !retry.ExternalDepsObserved.Recorded || now != retry.ExternalDepsObserved.Fingerprint {
			log.Info("an external dependency changed after this resource failed; retrying deployment",
				slog.String("name", obj.GetName()),
				slog.Int64("generation", crGeneration))
			if hasEntry && entry != nil {
				retry.Id = entry.Id
			}
			r.Tracker.Set(trackingKey, retry)
			return r.processDeployment(ctx, obj, trackingKey, crGeneration)
		}
	}

	if crGeneration > statusObservedGen {
		if hasEntry {
			if entry.Generation == crGeneration {
				switch entry.Status {
				case ResourceStatusProcessing:
					if entry.GatewayDeploySucceeded && entry.Generation == crGeneration {
						log.Info("retrying programmed status after gateway deploy",
							slog.String("name", obj.GetName()),
							slog.Int64("generation", crGeneration))
						return r.handleDeploymentSuccess(ctx, obj, trackingKey, entry, entry.GatewayKey)
					}
					log.Debug("already processing, skipping false positive",
						slog.String("name", obj.GetName()),
						slog.Int64("generation", crGeneration))
					return ctrl.Result{}, nil
				case ResourceStatusRetrying:
					log.Info("retrying deployment",
						slog.String("name", obj.GetName()),
						slog.Int64("generation", crGeneration),
						slog.Int("retryCount", entry.RetryCount))
					return r.processDeployment(ctx, obj, trackingKey, crGeneration)
				case ResourceStatusDeployed:
					if crGeneration > statusObservedGen {
						log.Info("retrying programmed status (tracker deployed, status not yet propagated)",
							slog.String("name", obj.GetName()),
							slog.Int64("generation", crGeneration))
						return r.handleDeploymentSuccess(ctx, obj, trackingKey, entry, entry.GatewayKey)
					}
					log.Debug("deployment and status in sync with tracker",
						slog.String("name", obj.GetName()),
						slog.Int64("generation", crGeneration))
					return ctrl.Result{}, nil
				case ResourceStatusFailed:
					// The status does not show the failure yet: the cache still has this attempt's
					// Pending status, or writing the failure failed. Write it rather than read
					// Pending as a success or as work in progress.
					if entry.FailedCondition != nil {
						log.Info("writing failure status (tracker failed, status not yet propagated)",
							slog.String("name", obj.GetName()),
							slog.Int64("generation", crGeneration))
						if err := r.updateProgrammed(ctx, obj, *entry.FailedCondition); err != nil {
							return ctrl.Result{}, err
						}
					}
					return ctrl.Result{}, nil
				}
			}
			if entry.Generation < crGeneration {
				log.Info("processing update",
					slog.String("name", obj.GetName()),
					slog.Int64("oldGeneration", entry.Generation),
					slog.Int64("newGeneration", crGeneration))
				return r.processDeployment(ctx, obj, trackingKey, crGeneration)
			}
		} else {
			log.Info("processing", slog.String("name", obj.GetName()), slog.Int64("generation", crGeneration))
			return r.processDeployment(ctx, obj, trackingKey, crGeneration)
		}
	}

	log.Debug("no action needed",
		slog.String("name", obj.GetName()),
		slog.Int64("crGeneration", crGeneration),
		slog.Int64("statusObservedGen", statusObservedGen))
	return ctrl.Result{}, nil
}

func (r *GenericReconciler) processDeployment(ctx context.Context, obj client.Object, trackingKey string, generation int64) (ctrl.Result, error) {
	gateway := r.findTargetGateway(obj)
	if gateway == nil {
		return r.handleNoGateway(ctx, obj)
	}
	gatewayKey := fmt.Sprintf("%s/%s", gateway.Namespace, gateway.Name)

	existingEntry, hasExisting := r.Tracker.Get(trackingKey)
	retryCount := 0
	var previouslyObserved gatewayObservation
	var previousCertificates certificateObservation
	var previousExternalDeps externalDepsObservation
	if hasExisting && existingEntry.Generation == generation {
		retryCount = existingEntry.RetryCount
		previouslyObserved = existingEntry.GatewayObserved
		previousCertificates = existingEntry.CertificatesObserved
		previousExternalDeps = existingEntry.ExternalDepsObserved
		if !existingEntry.NextRetryTime.IsZero() {
			wait := time.Until(existingEntry.NextRetryTime)
			if wait > 0 {
				r.Logger.Info("waiting for backoff",
					slog.String("kind", r.Adapter.Kind()),
					slog.String("name", obj.GetName()),
					slog.Duration("wait", wait))
				return ctrl.Result{RequeueAfter: wait}, nil
			}
		}
	}

	entry := &ResourceTrackingEntry{
		Generation:           generation,
		Status:               ResourceStatusProcessing,
		GatewayKey:           gatewayKey,
		Id:                   r.Adapter.GetStatus(obj).Id,
		RetryCount:           retryCount,
		GatewayObserved:      previouslyObserved,
		CertificatesObserved: previousCertificates,
		ExternalDepsObserved: previousExternalDeps,
	}
	r.Tracker.Set(trackingKey, entry)

	statusPtr := r.Adapter.GetStatus(obj)
	if retryCount == 0 && !deploymentAlreadySyncedToGeneration(statusPtr, generation) {
		if err := r.setInitialConditions(ctx, obj, generation); err != nil {
			return ctrl.Result{}, err
		}
	}

	// The gateway is observed once the attempt can proceed, right before the call, so a
	// gateway that recovers while this attempt fails still counts as re-programmed
	// afterwards. Until then the entry keeps the previous attempt's observation: a failed
	// initial status write neither consumes nor forgets a gateway transition, so the
	// retry after it is not lost.
	observed := *entry
	observed.GatewayObserved = observeGateway(ctx, r.Client, gateway)
	if dep, ok := r.Adapter.(certificateDependent); ok {
		observed.CertificatesObserved = observeCertificates(ctx, r.Client, dep.certificateRefs(obj))
	}
	if obs, ok := r.Adapter.(externalDepsObserver); ok {
		fp, err := obs.observeExternalDeps(ctx, r.Client, obj)
		observed.ExternalDepsObserved = externalDepsObservation{Recorded: err == nil, Fingerprint: fp}
	}
	entry = &observed
	r.Tracker.Set(trackingKey, entry)

	authFn := r.buildAuthFn(gateway)
	endpoint := gateway.GetGatewayServiceEndpoint()

	result, err := r.Adapter.Deploy(ctx, r.Client, endpoint, obj, authFn)
	if err != nil {
		return r.handleDeploymentError(ctx, obj, trackingKey, entry, err)
	}

	if result.Id != "" {
		r.Adapter.SetStatusId(obj, result.Id)
		entry.Id = result.Id
		r.Tracker.Set(trackingKey, entry)
	}

	if result.Fingerprint != "" {
		entry.Fingerprint = result.Fingerprint
	}

	entry.GatewayDeploySucceeded = true
	r.Tracker.Set(trackingKey, entry)

	return r.handleDeploymentSuccess(ctx, obj, trackingKey, entry, gatewayKey)
}

func (r *GenericReconciler) findTargetGateway(obj client.Object) *registry.GatewayInfo {
	registryInstance := registry.GetGatewayRegistry()
	ns, labels := r.Adapter.GatewaySelectionKey(obj)
	matched := registryInstance.FindMatchingGateways(ns, labels)
	if len(matched) == 0 {
		return nil
	}
	return matched[0]
}

func (r *GenericReconciler) buildAuthFn(gateway *registry.GatewayInfo) gatewayclient.AuthHeaderFunc {
	return func(ctx context.Context, req *http.Request) error {
		username, password, err := auth.ResolveBasicCredentials(ctx, r.Client, gateway)
		if err != nil {
			return fmt.Errorf("resolve admin credentials for gateway %q: %w", gateway.Name, err)
		}
		req.Header.Set("Authorization", "Basic "+auth.EncodeBasicAuth(username, password))
		return nil
	}
}

func (r *GenericReconciler) setInitialConditions(ctx context.Context, obj client.Object, generation int64) error {
	statusPtr := r.Adapter.GetStatus(obj)
	now := metav1.Now()

	meta.SetStatusCondition(&statusPtr.Conditions, metav1.Condition{
		Type:               apiv1.ConditionAccepted,
		Status:             metav1.ConditionTrue,
		ObservedGeneration: generation,
		Reason:             apiv1.ReasonAccepted,
		Message:            "Configuration accepted",
		LastTransitionTime: now,
	})
	meta.SetStatusCondition(&statusPtr.Conditions, metav1.Condition{
		Type:               apiv1.ConditionProgrammed,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: 0,
		Reason:             apiv1.ReasonProgrammedPending,
		Message:            "Deployment in progress",
		LastTransitionTime: now,
	})
	statusPtr.LastUpdateTime = &now

	return r.Status().Update(ctx, obj)
}

func (r *GenericReconciler) handleDeploymentSuccess(ctx context.Context, obj client.Object, trackingKey string, entry *ResourceTrackingEntry, gatewayKey string) (ctrl.Result, error) {
	log := r.Logger.With(slog.String("controller", r.Adapter.Kind()), slog.String("name", obj.GetName()))
	log.Info("deployment succeeded", slog.String("gateway", gatewayKey))

	// The id and fingerprint come from the entry: when this write is retried by a later
	// reconcile, obj was read before the deploy and has neither.
	id := entry.Id
	if id == "" {
		id = r.Adapter.GetStatus(obj).Id
	}
	if err := r.updateStatus(ctx, obj, metav1.Condition{
		Type:               apiv1.ConditionProgrammed,
		Status:             metav1.ConditionTrue,
		ObservedGeneration: entry.Generation,
		Reason:             apiv1.ReasonProgrammed,
		Message:            fmt.Sprintf("Successfully deployed to gateway %s", gatewayKey),
		LastTransitionTime: metav1.Now(),
	}, id, entry.Fingerprint); err != nil {
		return ctrl.Result{}, err
	}

	if deps, ok := r.Adapter.(externalDepsDrifter); ok {
		if err := deps.onExternalDepsApplied(ctx, r.Client, obj, entry.Fingerprint); err != nil {
			return ctrl.Result{}, err
		}
	}

	entry.Status = ResourceStatusDeployed
	entry.GatewayDeploySucceeded = false
	r.Tracker.Set(trackingKey, entry)
	return ctrl.Result{}, nil
}

func (r *GenericReconciler) handleDeploymentError(ctx context.Context, obj client.Object, trackingKey string, entry *ResourceTrackingEntry, err error) (ctrl.Result, error) {
	switch e := err.(type) {
	case *gatewayclient.RetryableError:
		return r.handleRetryableError(ctx, obj, trackingKey, entry, e)
	case *gatewayclient.NonRetryableError:
		return r.handleNonRetryableError(ctx, obj, trackingKey, entry, e)
	default:
		return r.handleRetryableError(ctx, obj, trackingKey, entry, &gatewayclient.RetryableError{Err: err})
	}
}

func (r *GenericReconciler) handleRetryableError(ctx context.Context, obj client.Object, trackingKey string, entry *ResourceTrackingEntry, err *gatewayclient.RetryableError) (ctrl.Result, error) {
	log := r.Logger.With(slog.String("controller", r.Adapter.Kind()), slog.String("name", obj.GetName()))
	entry.GatewayDeploySucceeded = false
	entry.RetryCount++
	entry.LastRetryTime = time.Now()

	maxRetries := r.Config.Reconciliation.MaxRetryAttempts
	if maxRetries <= 0 {
		maxRetries = 10
	}

	if entry.RetryCount >= maxRetries {
		log.Error("max retries exceeded",
			slog.Any("error", err.Err),
			slog.Int("retryCount", entry.RetryCount),
			slog.Int("maxRetries", maxRetries))
		return r.recordTerminalFailure(ctx, obj, trackingKey, entry, metav1.Condition{
			Type:               apiv1.ConditionProgrammed,
			Status:             metav1.ConditionFalse,
			ObservedGeneration: entry.Generation,
			Reason:             apiv1.ReasonDeploymentFailed,
			Message:            fmt.Sprintf("Max retries (%d) exceeded. Last error: %s", maxRetries, err.Error()),
			LastTransitionTime: metav1.Now(),
		})
	}

	backoff := r.calculateBackoff(entry.RetryCount)
	entry.NextRetryTime = time.Now().Add(backoff)

	log.Info("deployment failed, scheduling retry",
		slog.Int("retryCount", entry.RetryCount),
		slog.Int("maxRetries", maxRetries),
		slog.Duration("nextRetryIn", backoff),
		slog.String("error", err.Error()))

	// Recorded before the status write, so a failed write still leaves a retry due.
	entry.Status = ResourceStatusRetrying
	r.Tracker.Set(trackingKey, entry)
	if updateErr := r.updateProgrammed(ctx, obj, metav1.Condition{
		Type:               apiv1.ConditionProgrammed,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: 0,
		Reason:             apiv1.ReasonRetrying,
		Message:            fmt.Sprintf("Gateway unavailable, retrying (attempt %d/%d)", entry.RetryCount, maxRetries),
		LastTransitionTime: metav1.Now(),
	}); updateErr != nil {
		return ctrl.Result{}, updateErr
	}
	return ctrl.Result{RequeueAfter: backoff}, nil
}

func (r *GenericReconciler) handleNonRetryableError(ctx context.Context, obj client.Object, trackingKey string, entry *ResourceTrackingEntry, err *gatewayclient.NonRetryableError) (ctrl.Result, error) {
	log := r.Logger.With(slog.String("controller", r.Adapter.Kind()), slog.String("name", obj.GetName()))
	log.Error("non-retryable deployment error",
		slog.Any("error", err.Err),
		slog.Int("statusCode", err.StatusCode))

	reason := apiv1.ReasonDeploymentFailed
	if err.StatusCode == http.StatusBadRequest || err.StatusCode == http.StatusUnprocessableEntity {
		reason = apiv1.ReasonInvalid
	}
	return r.recordTerminalFailure(ctx, obj, trackingKey, entry, metav1.Condition{
		Type:               apiv1.ConditionProgrammed,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: entry.Generation,
		Reason:             reason,
		Message:            fmt.Sprintf("Deployment failed: %s", err.Error()),
		LastTransitionTime: metav1.Now(),
	})
}

// recordTerminalFailure marks the entry Failed before writing cond, so a status write
// that fails is written again by the next reconcile instead of leaving the resource
// looking in progress.
func (r *GenericReconciler) recordTerminalFailure(ctx context.Context, obj client.Object, trackingKey string, entry *ResourceTrackingEntry, cond metav1.Condition) (ctrl.Result, error) {
	entry.Status = ResourceStatusFailed
	entry.GatewayDeploySucceeded = false
	entry.FailedCondition = &cond
	r.Tracker.Set(trackingKey, entry)
	if err := r.updateProgrammed(ctx, obj, cond); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

func (r *GenericReconciler) handleNoGateway(ctx context.Context, obj client.Object) (ctrl.Result, error) {
	log := r.Logger.With(slog.String("controller", r.Adapter.Kind()), slog.String("name", obj.GetName()))
	log.Info("no matching gateway available")
	if err := r.updateProgrammed(ctx, obj, metav1.Condition{
		Type:               apiv1.ConditionProgrammed,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: 0,
		Reason:             apiv1.ReasonGatewayNotReady,
		Message:            "No matching gateway available",
		LastTransitionTime: metav1.Now(),
	}); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: 15 * time.Second}, nil
}

func (r *GenericReconciler) calculateBackoff(retryCount int) time.Duration {
	cfg := r.Config.Reconciliation
	initial := cfg.InitialBackoff
	maxBackoff := cfg.MaxBackoffDuration
	if initial <= 0 {
		initial = 1 * time.Second
	}
	if maxBackoff <= 0 {
		maxBackoff = 60 * time.Second
	}
	backoff := initial * time.Duration(math.Pow(2, float64(retryCount-1)))
	if backoff > maxBackoff {
		backoff = maxBackoff
	}
	return backoff
}

// updateProgrammed writes cond (the Programmed condition, or another type such as
// DeletionBlocked) on a fresh copy of the CR (mirrors
// RestApiReconciler.updateProgrammedCondition). It also persists Status.Id changes
// set by the adapter on the in-memory object.
func (r *GenericReconciler) updateProgrammed(ctx context.Context, obj client.Object, cond metav1.Condition) error {
	return r.updateStatus(ctx, obj, cond, r.Adapter.GetStatus(obj).Id, "")
}

// updateStatus writes cond, id and, for a deployedContentRecorder, fingerprint in one
// status update on a fresh copy of the CR. An empty id or fingerprint is left as stored.
func (r *GenericReconciler) updateStatus(ctx context.Context, obj client.Object, cond metav1.Condition, id, fingerprint string) error {
	latest := r.Adapter.NewObject()
	if err := r.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: obj.GetName()}, latest); err != nil {
		return err
	}
	latestStatus := r.Adapter.GetStatus(latest)

	changed := id != "" && latestStatus.Id != id
	if changed {
		latestStatus.Id = id
	}
	if rec, ok := r.Adapter.(deployedContentRecorder); ok && fingerprint != "" {
		changed = rec.recordDeployedContent(latest, fingerprint) || changed
	}

	existing := meta.FindStatusCondition(latestStatus.Conditions, cond.Type)
	if existing != nil {
		if existing.Status == cond.Status &&
			existing.Reason == cond.Reason &&
			existing.ObservedGeneration == cond.ObservedGeneration &&
			existing.Message == cond.Message &&
			!changed {
			return nil
		}
		if existing.Status == cond.Status {
			cond.LastTransitionTime = existing.LastTransitionTime
		}
	}

	meta.SetStatusCondition(&latestStatus.Conditions, cond)
	now := metav1.Now()
	latestStatus.LastUpdateTime = &now

	return r.Status().Update(ctx, latest)
}

func (r *GenericReconciler) reconcileDeletion(ctx context.Context, obj client.Object) (ctrl.Result, error) {
	log := r.Logger.With(slog.String("controller", r.Adapter.Kind()), slog.String("name", obj.GetName()))

	if !controllerutil.ContainsFinalizer(obj, r.Adapter.FinalizerName()) {
		return ctrl.Result{}, nil
	}

	if err := r.cleanupAllGateways(ctx, obj); err != nil {
		log.Error("failed to clean up deployments", slog.Any("error", err))
		r.reportDeletionBlocked(ctx, obj, err)
		return ctrl.Result{}, err
	}

	r.Tracker.Delete(r.trackingKey(ctrl.Request{NamespacedName: types.NamespacedName{Namespace: obj.GetNamespace(), Name: obj.GetName()}}))

	base := obj.DeepCopyObject().(client.Object)
	controllerutil.RemoveFinalizer(obj, r.Adapter.FinalizerName())
	if err := r.Patch(ctx, obj, finalizerPatch(base)); err != nil {
		log.Error("failed to remove finalizer", slog.Any("error", err))
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

func (r *GenericReconciler) cleanupAllGateways(ctx context.Context, obj client.Object) error {
	log := r.Logger.With(slog.String("controller", r.Adapter.Kind()), slog.String("name", obj.GetName()))
	registryInstance := registry.GetGatewayRegistry()
	ns, labels := r.Adapter.GatewaySelectionKey(obj)
	matched := registryInstance.FindMatchingGateways(ns, labels)

	var deleteErrs []error
	for _, gateway := range matched {
		authFn := r.buildAuthFn(gateway)
		if err := r.Adapter.Delete(ctx, gateway.GetGatewayServiceEndpoint(), obj, authFn); err != nil {
			log.Error("failed to delete from gateway",
				slog.Any("error", err),
				slog.String("gateway", gateway.Name))
			deleteErrs = append(deleteErrs, fmt.Errorf("%s/%s: %w", gateway.Namespace, gateway.Name, err))
		} else {
			log.Info("resource deleted from gateway", slog.String("gateway", gateway.Name))
		}
	}
	if len(deleteErrs) > 0 {
		return fmt.Errorf("cleanupAllGateways: %w", errors.Join(deleteErrs...))
	}
	return nil
}

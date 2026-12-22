/* SPDX-License-Identifier: Apache-2.0 */
/* Copyright(c) 2026 Wind River Systems, Inc. */
package hostconfig

import (
	"context"
	"time"

	perrors "github.com/pkg/errors"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/source"

	starlingxv1 "github.com/wind-river/cloud-platform-deployment-manager/api/v1"
	"github.com/wind-river/cloud-platform-deployment-manager/logger"
)

// HostConfigControllerName is the name of the HostConfig controller.
const HostConfigControllerName = "hostconfig-controller"

var logHostConfig = logger.New(log.Log.WithName("controller").WithName("hostconfig"))

// HostConfigReconciler is the single writer of HostConfig resources, spec and
// status.  It never talks to System Inventory.  Its input is the Hub, filled
// by the Host controller at the end of each reconcile pass of a host, and the
// Host resource itself (existence, deletion and owner reference).
//
// The HostConfig of a host is reconciled from the store whenever the Host
// controller signals the host, and whenever the Host or its HostConfig
// changes, so a HostConfig that was deleted or edited by hand is restored.
//
// Restart behavior: the store is in memory and empty after the Deployment
// Manager starts.  A host without an entry in the store is skipped: the
// existing HostConfig is neither deleted nor blanked, and it keeps its last
// content until the Host controller reconciles the host again and repopulates
// the entry (every Host is reconciled once at startup).
type HostConfigReconciler struct {
	client.Client
	Scheme *runtime.Scheme
	// Hub is shared with the Host controller.
	Hub *Hub
	// Recorder is optional.
	Recorder record.EventRecorder
	// APIReader is optional.  It confirms with the API server that a Host is
	// gone before its state is cleared, because the cached client can lag
	// behind a Host that was just created.
	APIReader client.Reader
}

// Reconcile publishes the HostConfig of the Host named by the request from the
// state the Host controller stored for it.
//
// +kubebuilder:rbac:groups=starlingx.windriver.com,resources=hosts,verbs=get;list;watch
// +kubebuilder:rbac:groups=starlingx.windriver.com,resources=hostconfigs,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=starlingx.windriver.com,resources=hostconfigs/status,verbs=get;update;patch
func (r *HostConfigReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	host := &starlingxv1.Host{}
	err := r.Get(ctx, request.NamespacedName, host)
	if errors.IsNotFound(err) && r.APIReader != nil {
		err = r.APIReader.Get(ctx, request.NamespacedName, host)
	}
	if err != nil {
		if errors.IsNotFound(err) {
			// The Host is gone: the HostConfig is removed by the garbage
			// collector through its owner reference.  Only the store entry has
			// to be cleared.
			r.Hub.Store().Delete(request.NamespacedName)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, perrors.Wrap(err, "failed to get Host")
	}
	if !host.DeletionTimestamp.IsZero() {
		// Leave the HostConfig as it is until the Host is gone.
		return ctrl.Result{}, nil
	}

	state, ok := r.Hub.Store().Get(request.NamespacedName)
	if !ok {
		logHostConfig.V(2).Info("no state from the Host controller yet, keeping the HostConfig as is",
			"host", request.NamespacedName)
		return ctrl.Result{}, nil
	}

	hc := &starlingxv1.HostConfig{}
	err = r.Get(ctx, request.NamespacedName, hc)
	created := false
	specChanged := false
	switch {
	case errors.IsNotFound(err):
		spec := published(starlingxv1.HostConfigSpec{}, state)
		if equality.Semantic.DeepEqual(spec, starlingxv1.HostConfigSpec{}) && !state.Accepted() {
			// Nothing applied yet: do not create an empty HostConfig that a
			// consumer would read as a real configuration.
			return ctrl.Result{}, nil
		}
		hc = &starlingxv1.HostConfig{
			ObjectMeta: metav1.ObjectMeta{Name: host.Name, Namespace: host.Namespace},
			Spec:       spec,
		}
		if err := controllerutil.SetControllerReference(host, hc, r.Scheme); err != nil {
			return ctrl.Result{}, perrors.Wrap(err, "failed to set HostConfig owner reference")
		}
		if err := r.Create(ctx, hc); err != nil {
			return r.invalid(host, err, "create")
		}
		created, specChanged = true, true
	case err != nil:
		return ctrl.Result{}, perrors.Wrap(err, "failed to get HostConfig")
	default:
		spec := published(hc.Spec, state)
		base := hc.DeepCopy()
		ownerFixed := false
		if metav1.GetControllerOf(hc) == nil {
			if err := controllerutil.SetControllerReference(host, hc, r.Scheme); err != nil {
				return ctrl.Result{}, perrors.Wrap(err, "failed to set HostConfig owner reference")
			}
			ownerFixed = true
		}
		specChanged = !equality.Semantic.DeepEqual(hc.Spec, spec)
		if specChanged || ownerFixed {
			hc.Spec = spec
			if err := r.Patch(ctx, hc, client.MergeFrom(base)); err != nil {
				return r.invalid(host, err, "update")
			}
		}
	}

	if state.Accepted() {
		if err := r.markApplied(ctx, hc, state, created, specChanged); err != nil {
			return ctrl.Result{}, err
		}
	}
	return ctrl.Result{}, nil
}

// published returns the spec to publish: the stored one overlaid with what the
// Host controller reports as applied.
func published(current starlingxv1.HostConfigSpec, state HostState) starlingxv1.HostConfigSpec {
	if !state.HaveCurrent {
		return *current.DeepCopy()
	}
	return AppliedHostConfigSpec(current, state.Desired, state.Current)
}

// invalid keeps a value of the schema that the API server rejects (for example
// a system value that does not match a pattern inherited from the profile
// types) from being retried forever: it is logged and raised as a warning
// event.  Other errors are returned.
func (r *HostConfigReconciler) invalid(host *starlingxv1.Host, err error, op string) (ctrl.Result, error) {
	if errors.IsInvalid(err) {
		logHostConfig.Error(err, "HostConfig rejected by schema validation", "host", host.Name)
		if r.Recorder != nil {
			r.Recorder.Event(host, "Warning", "HostConfigRejected", "HostConfig was not updated: "+err.Error())
		}
		return ctrl.Result{}, nil
	}
	return ctrl.Result{}, perrors.Wrapf(err, "failed to %s HostConfig", op)
}

// markApplied records that the whole Host reconcile succeeded:
// status.observedGeneration, deploymentScope, lastAppliedToInventory and
// Applied=True.  The status is written only when it changed, so consumers
// receive watch events for real changes only.
//
// The in-progress and failed Applied states (not implemented, the semantics
// are undecided) plug in here: this is the only place that writes the
// conditions, and HostState already carries Phase, Failure, Message,
// StartedAt and CompletedAt of the pass.
func (r *HostConfigReconciler) markApplied(ctx context.Context, hc *starlingxv1.HostConfig, state HostState, created, specChanged bool) error {
	newStatus := hc.Status.DeepCopy()
	newStatus.ObservedGeneration = state.Generation
	newStatus.DeploymentScope = state.DeploymentScope
	accepted := meta.IsStatusConditionTrue(hc.Status.Conditions, starlingxv1.ConditionApplied)
	if created || specChanged || !accepted || newStatus.LastAppliedToInventory == nil {
		// Refresh the applied timestamp only when something was (re)accepted.
		newStatus.LastAppliedToInventory = ptr.To(metav1.NewTime(time.Now()))
	}
	meta.SetStatusCondition(&newStatus.Conditions, metav1.Condition{
		Type:               starlingxv1.ConditionApplied,
		Status:             metav1.ConditionTrue,
		Reason:             starlingxv1.ReasonConfigurationAccepted,
		Message:            "Merged configuration successfully applied to system inventory",
		ObservedGeneration: state.Generation,
	})
	if equality.Semantic.DeepEqual(hc.Status, *newStatus) {
		return nil
	}
	base := hc.DeepCopy()
	hc.Status = *newStatus
	if err := r.Status().Patch(ctx, hc, client.MergeFrom(base)); err != nil {
		return perrors.Wrap(err, "failed to patch HostConfig status")
	}
	return nil
}

// hostPredicate filters the Host events: creation and deletion, a change of
// the generation (spec) and the start of a deletion.  Status updates of the
// Host, which are frequent, are not interesting: what the HostConfig needs
// from the Host status travels through the store.
func hostPredicate() predicate.Predicate {
	return predicate.Funcs{
		UpdateFunc: func(e event.UpdateEvent) bool {
			if e.ObjectOld == nil || e.ObjectNew == nil {
				return true
			}
			return e.ObjectOld.GetGeneration() != e.ObjectNew.GetGeneration() ||
				e.ObjectOld.GetDeletionTimestamp().IsZero() != e.ObjectNew.GetDeletionTimestamp().IsZero()
		},
	}
}

// SetupWithManager registers the controller.  It reconciles by Host key, owns
// the HostConfig so that a change or a deletion of it is reconciled, and
// listens to the signals of the Host controller on the hub channel.
func (r *HostConfigReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.Client = mgr.GetClient()
	r.Scheme = mgr.GetScheme()
	if r.Hub == nil {
		return perrors.New("HostConfigReconciler requires a Hub")
	}
	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}
	if r.Recorder == nil {
		r.Recorder = mgr.GetEventRecorderFor(HostConfigControllerName)
	}
	return ctrl.NewControllerManagedBy(mgr).
		Named("hostconfig").
		For(&starlingxv1.Host{}, builder.WithPredicates(hostPredicate())).
		Owns(&starlingxv1.HostConfig{}).
		WatchesRawSource(source.Channel(r.Hub.Events(), &handler.EnqueueRequestForObject{})).
		Complete(r)
}

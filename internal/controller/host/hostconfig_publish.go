/* SPDX-License-Identifier: Apache-2.0 */
/* Copyright(c) 2026 Wind River Systems, Inc. */
package host

import (
	"time"

	"github.com/gophercloud/gophercloud"
	"github.com/gophercloud/gophercloud/starlingx"
	perrors "github.com/pkg/errors"
	"k8s.io/apimachinery/pkg/types"

	starlingxv1 "github.com/wind-river/cloud-platform-deployment-manager/api/v1"
	"github.com/wind-river/cloud-platform-deployment-manager/internal/controller/common"
	"github.com/wind-river/cloud-platform-deployment-manager/internal/controller/hostconfig"
	cloudManager "github.com/wind-river/cloud-platform-deployment-manager/internal/controller/manager"
	v1info "github.com/wind-river/cloud-platform-deployment-manager/platform"
)

// The Host controller does not write HostConfig resources.  It reports what it
// knows about a host to the HostConfig controller through the hostconfig.Hub:
// the state goes into the shared store and the identity of the host is sent
// on a channel, without blocking.  See docs/hostconfig.md.

func hostConfigKey(instance *starlingxv1.Host) types.NamespacedName {
	return types.NamespacedName{Name: instance.Name, Namespace: instance.Namespace}
}

// startHostConfigPass records that a reconcile pass of the host started.  The
// previous desired and current specs are kept, so the HostConfig controller
// still sees the last known applied state.  Nothing is published today for
// this phase; it is the hook of the in-progress Applied state.
func (r *HostReconciler) startHostConfigPass(instance *starlingxv1.Host) {
	if r.HostConfigs == nil {
		return
	}
	key := hostConfigKey(instance)
	state, _ := r.HostConfigs.Store().Get(key)
	now := time.Now()
	state.Phase = hostconfig.PhaseApplying
	state.Failure = hostconfig.FailureNone
	state.Message = ""
	state.InSync = false
	state.Generation = instance.Generation
	state.DeploymentScope = instance.Status.DeploymentScope
	state.StartedAt = now
	state.CompletedAt = time.Time{}
	r.HostConfigs.Publish(key, state)
}

// publishHostConfigState stores the outcome of a reconcile pass and signals the
// HostConfig controller.  desired is the composite profile of the pass.
// current is the profile built from the inventory snapshot; nil means that
// updates may have been sent to the system since it was read, so it is
// rebuilt from the host info, which the group reconcilers refresh after every
// update.  It never fails the pass: a problem is logged and the HostConfig
// controller keeps the published spec.
func (r *HostReconciler) publishHostConfigState(instance *starlingxv1.Host, desired, current *starlingxv1.HostProfileSpec, hostInfo *v1info.HostInfo, passErr error) {
	if r.HostConfigs == nil {
		return
	}
	key := hostConfigKey(instance)
	state, _ := r.HostConfigs.Store().Get(key)
	state.Desired = hostconfig.BuildHostConfigSpec(desired)
	state.HaveCurrent = false
	state.Current = starlingxv1.HostConfigSpec{}
	if current == nil && hostInfo != nil {
		rebuilt, err := starlingxv1.NewHostProfileSpec(*hostInfo)
		if err != nil {
			logHost.Error(err, "failed to rebuild current profile for HostConfig", "host", instance.Name)
		} else {
			current = rebuilt
		}
	}
	if current != nil {
		state.Current = hostconfig.BuildHostConfigSpec(current)
		state.HaveCurrent = true
	}
	state.Generation = instance.Generation
	state.DeploymentScope = instance.Status.DeploymentScope
	state.Phase, state.Failure = classifyPass(passErr)
	state.InSync = passErr == nil
	state.Message = ""
	if passErr != nil {
		state.Message = passErr.Error()
	}
	state.CompletedAt = time.Now()
	if !r.HostConfigs.Publish(key, state) {
		logHost.V(1).Info("HostConfig signal channel full, state is in the store", "host", instance.Name)
	}
}

// removeHostConfigState clears the state of a Host that no longer exists.
func (r *HostReconciler) removeHostConfigState(key types.NamespacedName) {
	if r.HostConfigs == nil {
		return
	}
	r.HostConfigs.Remove(key)
}

// classifyPass maps the error of a reconcile pass to a phase and a failure
// class, following the classes of ErrorHandler.HandleReconcilerError.
func classifyPass(err error) (hostconfig.Phase, hostconfig.FailureClass) {
	if err == nil {
		return hostconfig.PhaseAccepted, hostconfig.FailureNone
	}
	switch typed := perrors.Cause(err).(type) {
	case cloudManager.WaitForMonitor, common.ErrResourceStatusDependency,
		common.PlatformNetworkReconciliationError, common.HostNotifyError,
		common.ErrSystemDependency:
		// Explicit wait states: something else is expected to move first.
		return hostconfig.PhaseWaiting, hostconfig.FailureNone
	case common.ChangeAfterReconciled:
		// A change after the in-sync state is not applied without a strategy
		// or the reconcile-after-in-sync annotation.
		return hostconfig.PhaseFailed, hostconfig.FailureStrategyRequired
	case common.ErrSystemAPI:
		return hostconfig.PhaseFailed, classifyRetry(typed)
	case starlingx.FaultError, *starlingx.FaultError,
		gophercloud.ErrUnexpectedResponseCode, *gophercloud.ErrUnexpectedResponseCode,
		gophercloud.ErrDefault401, gophercloud.ErrUnableToReauthenticate, *gophercloud.ErrUnableToReauthenticate:
		return hostconfig.PhaseFailed, classifyRetry(common.NewSystemAPIError("", err))
	case common.ValidationError, common.ErrUserDataError, cloudManager.ClientError,
		starlingxv1.ErrMissingSystemResource, common.ErrMissingKubernetesResource:
		return hostconfig.PhaseFailed, hostconfig.FailureUserAction
	default:
		return hostconfig.PhaseFailed, hostconfig.FailureTransient
	}
}

// classifyRetry derives the failure class of a rejected system API request from
// its retry policy.  A server error is transient although it shares the delay
// of RetryUserError, so the status is checked first.  Otherwise a policy that
// retries sooner than RetryUserError (a no response error, or an override with
// WithRetry such as an unlock rejection) is transient, and the rest is a
// request that the user has to correct.
func classifyRetry(apiErr common.ErrSystemAPI) hostconfig.FailureClass {
	if apiErr.Transient() || apiErr.ServerError() ||
		apiErr.Retry().RequeueAfter < common.RetryUserError.RequeueAfter {
		return hostconfig.FailureTransient
	}
	return hostconfig.FailureUserAction
}

/* SPDX-License-Identifier: Apache-2.0 */
/* Copyright(c) 2026 Wind River Systems, Inc. */
package host

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	perrors "github.com/pkg/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	starlingxv1 "github.com/wind-river/cloud-platform-deployment-manager/api/v1"
	"github.com/wind-river/cloud-platform-deployment-manager/internal/controller/common"
	"github.com/wind-river/cloud-platform-deployment-manager/internal/controller/hostconfig"
	cloudManager "github.com/wind-river/cloud-platform-deployment-manager/internal/controller/manager"
)

func hostConfigTestProfile() *starlingxv1.HostProfileSpec {
	return &starlingxv1.HostProfileSpec{
		Processors: starlingxv1.ProcessorNodeList{
			{Node: 0, Functions: starlingxv1.ProcessorFunctionList{{Function: "platform", Count: 4}}},
			{Node: 1, Functions: starlingxv1.ProcessorFunctionList{{Function: "platform", Count: 2}}},
		},
	}
}

var _ = Describe("Host controller reporting to the HostConfig controller", func() {
	var (
		r            *HostReconciler
		hub          *hostconfig.Hub
		instance     *starlingxv1.Host
		key          types.NamespacedName
		hostConfigIO atomic.Int32
	)

	BeforeEach(func() {
		scheme := runtime.NewScheme()
		Expect(starlingxv1.AddToScheme(scheme)).To(Succeed())
		hostConfigIO.Store(0)
		// Any request for a HostConfig made through the Host controller client
		// is counted: the Host controller must make none.
		count := func(obj client.Object) {
			if _, ok := obj.(*starlingxv1.HostConfig); ok {
				hostConfigIO.Add(1)
			}
		}
		c := interceptor.NewClient(
			fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&starlingxv1.HostConfig{}).Build(),
			interceptor.Funcs{
				Get: func(ctx context.Context, cl client.WithWatch, k client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					count(obj)
					return cl.Get(ctx, k, obj, opts...)
				},
				Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
					count(obj)
					return cl.Create(ctx, obj, opts...)
				},
				Patch: func(ctx context.Context, cl client.WithWatch, obj client.Object, p client.Patch, opts ...client.PatchOption) error {
					count(obj)
					return cl.Patch(ctx, obj, p, opts...)
				},
				Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
					count(obj)
					return cl.Update(ctx, obj, opts...)
				},
				SubResourcePatch: func(ctx context.Context, cl client.Client, sub string, obj client.Object, p client.Patch, opts ...client.SubResourcePatchOption) error {
					count(obj)
					return cl.SubResource(sub).Patch(ctx, obj, p, opts...)
				},
			})
		hub = hostconfig.NewHub(4)
		r = &HostReconciler{Client: c, Scheme: scheme, HostConfigs: hub}
		instance = &starlingxv1.Host{
			ObjectMeta: metav1.ObjectMeta{Name: "controller-0", Namespace: "deployment", Generation: 3},
			Status:     starlingxv1.HostStatus{DeploymentScope: "principal"},
		}
		key = types.NamespacedName{Name: "controller-0", Namespace: "deployment"}
	})

	It("stores the desired and current specs and signals, without any HostConfig API call", func() {
		desired := hostConfigTestProfile()
		current := hostConfigTestProfile()
		current.Processors[1].Functions[0].Count = 1

		r.publishHostConfigState(instance, desired, current, nil, nil)

		state, ok := hub.Store().Get(key)
		Expect(ok).To(BeTrue())
		Expect(state.Desired).To(Equal(hostconfig.BuildHostConfigSpec(desired)))
		Expect(state.Current).To(Equal(hostconfig.BuildHostConfigSpec(current)))
		Expect(state.HaveCurrent).To(BeTrue())
		Expect(state.Generation).To(Equal(int64(3)))
		Expect(state.DeploymentScope).To(Equal("principal"))
		Expect(state.Phase).To(Equal(hostconfig.PhaseAccepted))
		Expect(state.InSync).To(BeTrue())
		Expect(state.CompletedAt).NotTo(BeZero())
		// The signal carries the identity only.
		Expect(hub.Events()).To(HaveLen(1))
		evt := <-hub.Events()
		Expect(evt.Object.GetName()).To(Equal("controller-0"))
		Expect(evt.Object.GetNamespace()).To(Equal("deployment"))
		Expect(hostConfigIO.Load()).To(BeZero())
	})

	It("reports a failed pass as not in sync, with the classification", func() {
		r.publishHostConfigState(instance, hostConfigTestProfile(), hostConfigTestProfile(), nil,
			common.NewUserDataError("bad profile"))
		state, _ := hub.Store().Get(key)
		Expect(state.Phase).To(Equal(hostconfig.PhaseFailed))
		Expect(state.Failure).To(Equal(hostconfig.FailureUserAction))
		Expect(state.InSync).To(BeFalse())
		Expect(state.Message).To(Equal("bad profile"))
		// What was applied before the failure is still reported.
		Expect(state.HaveCurrent).To(BeTrue())
		Expect(hostConfigIO.Load()).To(BeZero())
	})

	It("keeps the previous state while a pass is in progress", func() {
		r.publishHostConfigState(instance, hostConfigTestProfile(), hostConfigTestProfile(), nil, nil)
		instance.Generation = 4
		r.startHostConfigPass(instance)
		state, _ := hub.Store().Get(key)
		Expect(state.Phase).To(Equal(hostconfig.PhaseApplying))
		Expect(state.InSync).To(BeFalse())
		Expect(state.Generation).To(Equal(int64(4)))
		Expect(state.StartedAt).NotTo(BeZero())
		Expect(state.Desired).To(Equal(hostconfig.BuildHostConfigSpec(hostConfigTestProfile())))
		Expect(state.HaveCurrent).To(BeTrue())
		Expect(hostConfigIO.Load()).To(BeZero())
	})

	It("does not report a current profile that could not be built", func() {
		r.publishHostConfigState(instance, hostConfigTestProfile(), nil, nil, errors.New("boom"))
		state, _ := hub.Store().Get(key)
		Expect(state.HaveCurrent).To(BeFalse())
		Expect(state.Desired).NotTo(Equal(starlingxv1.HostConfigSpec{}))
	})

	It("never blocks when the signal channel is full", func() {
		full := hostconfig.NewHub(1)
		r.HostConfigs = full
		done := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(done)
			for i := 0; i < 5; i++ {
				r.publishHostConfigState(instance, hostConfigTestProfile(), hostConfigTestProfile(), nil, nil)
			}
		}()
		Eventually(done, 2*time.Second).Should(BeClosed())
		Expect(full.Dropped()).To(Equal(int64(4)))
		_, ok := full.Store().Get(key)
		Expect(ok).To(BeTrue())
	})

	It("does nothing when no hub is configured", func() {
		r.HostConfigs = nil
		Expect(func() {
			r.startHostConfigPass(instance)
			r.publishHostConfigState(instance, hostConfigTestProfile(), hostConfigTestProfile(), nil, nil)
			r.removeHostConfigState(key)
		}).NotTo(Panic())
	})

	It("clears the state when the Host no longer exists", func() {
		r.publishHostConfigState(instance, hostConfigTestProfile(), hostConfigTestProfile(), nil, nil)
		<-hub.Events()
		_, err := r.Reconcile(context.TODO(), ctrl.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
		_, ok := hub.Store().Get(key)
		Expect(ok).To(BeFalse())
		Expect(hub.Events()).To(HaveLen(1))
		Expect(hostConfigIO.Load()).To(BeZero())
	})

	DescribeTable("classifies the error of a pass like the error handler",
		func(err error, phase hostconfig.Phase, class hostconfig.FailureClass) {
			p, c := classifyPass(err)
			Expect(p).To(Equal(phase))
			Expect(c).To(Equal(class))
		},
		Entry("no error", nil, hostconfig.PhaseAccepted, hostconfig.FailureNone),
		Entry("wait for monitor", cloudManager.NewWaitForMonitor("x"), hostconfig.PhaseWaiting, hostconfig.FailureNone),
		Entry("wrapped wait for monitor", perrors.Wrap(cloudManager.NewWaitForMonitor("x"), "w"), hostconfig.PhaseWaiting, hostconfig.FailureNone),
		Entry("status dependency", common.NewResourceStatusDependency("x"), hostconfig.PhaseWaiting, hostconfig.FailureNone),
		Entry("platform network", common.NewPlatformNetworkReconciliationError("x"), hostconfig.PhaseWaiting, hostconfig.FailureNone),
		Entry("change after in-sync", common.NewChangeAfterInSync("x"), hostconfig.PhaseFailed, hostconfig.FailureStrategyRequired),
		Entry("user data", common.NewUserDataError("x"), hostconfig.PhaseFailed, hostconfig.FailureUserAction),
		Entry("validation", common.NewValidationError("x"), hostconfig.PhaseFailed, hostconfig.FailureUserAction),
		Entry("system API rejected (409)", common.ErrSystemAPI{StatusCode: 409, Reason: "x"}, hostconfig.PhaseFailed, hostconfig.FailureUserAction),
		Entry("system API server error", common.ErrSystemAPI{StatusCode: 503, Reason: "x"}, hostconfig.PhaseFailed, hostconfig.FailureTransient),
		Entry("system API no response", common.ErrSystemAPI{Reason: "x"}, hostconfig.PhaseFailed, hostconfig.FailureTransient),
		Entry("unexpected error", errors.New("boom"), hostconfig.PhaseFailed, hostconfig.FailureTransient),
	)
})

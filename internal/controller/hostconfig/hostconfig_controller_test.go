/* SPDX-License-Identifier: Apache-2.0 */
/* Copyright(c) 2026 Wind River Systems, Inc. */
package hostconfig

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	starlingxv1 "github.com/wind-river/cloud-platform-deployment-manager/api/v1"
)

const testNamespace = "default"

// systemProfile returns what System Inventory holds: the desired profile with
// the CPU and/or memory still at a previous value.
func systemProfile(cpu, mem bool) *starlingxv1.HostProfileSpec {
	p := testProfile()
	if !cpu {
		p.Processors[0].Functions[0].Count = 1
		p.Processors[1].Functions[0].Count = 1
		p.Processors[2].Functions[0].Count = 2
	}
	if !mem {
		p.Memory[0].Functions[0].PageCount = 1000 * 256
	}
	return p
}

// passState is the state the Host controller stores after a pass.
func passState(desired, current *starlingxv1.HostProfileSpec, phase Phase, inSync bool) HostState {
	return HostState{
		Desired:         BuildHostConfigSpec(desired),
		Current:         BuildHostConfigSpec(current),
		HaveCurrent:     true,
		Generation:      3,
		DeploymentScope: "principal",
		Phase:           phase,
		InSync:          inSync,
	}
}

var _ = Describe("HostConfigReconciler", func() {
	var (
		ctx  = context.TODO()
		name string
		key  types.NamespacedName
		host *starlingxv1.Host
	)
	counter := 0

	BeforeEach(func() {
		counter++
		name = "host-" + string(rune('a'+counter))
		key = types.NamespacedName{Namespace: testNamespace, Name: name}
		host = &starlingxv1.Host{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace},
			Spec:       starlingxv1.HostSpec{Profile: "profile"},
		}
		Expect(k8sClient.Create(ctx, host)).To(Succeed())
	})

	AfterEach(func() {
		hub.Store().Delete(key)
		_ = k8sClient.Delete(ctx, host)
		_ = k8sClient.Delete(ctx, &starlingxv1.HostConfig{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace}})
	})

	get := func() (*starlingxv1.HostConfig, error) {
		hc := &starlingxv1.HostConfig{}
		err := k8sClient.Get(ctx, key, hc)
		return hc, err
	}
	mustGet := func() *starlingxv1.HostConfig {
		var hc *starlingxv1.HostConfig
		Eventually(func() error {
			var err error
			hc, err = get()
			return err
		}, 10*time.Second, 100*time.Millisecond).Should(Succeed())
		return hc
	}

	It("does not create a HostConfig before anything is applied", func() {
		hub.Publish(key, passState(testProfile(), systemProfile(false, false), PhaseFailed, false))
		Consistently(func() bool {
			_, err := get()
			return errors.IsNotFound(err)
		}, 2*time.Second, 200*time.Millisecond).Should(BeTrue())
	})

	It("creates an owned HostConfig with only the applied entries and no status on a partial apply", func() {
		hub.Publish(key, passState(testProfile(), systemProfile(true, false), PhaseFailed, false))
		hc := mustGet()
		Expect(hc.Spec.Processors).To(HaveLen(3))
		Expect(hc.Spec.Memory).To(BeEmpty())
		Expect(hc.OwnerReferences).To(HaveLen(1))
		Expect(hc.OwnerReferences[0].UID).To(Equal(host.UID))
		Expect(*hc.OwnerReferences[0].Controller).To(BeTrue())
		Consistently(func() bool {
			hc, _ := get()
			return meta.FindStatusCondition(hc.Status.Conditions, starlingxv1.ConditionApplied) == nil &&
				hc.Status.ObservedGeneration == 0
		}, time.Second, 200*time.Millisecond).Should(BeTrue())
	})

	It("adds the memory later and keeps the CPU (partial apply, then the rest)", func() {
		hub.Publish(key, passState(testProfile(), systemProfile(true, false), PhaseFailed, false))
		mustGet()
		hub.Publish(key, passState(testProfile(), systemProfile(true, true), PhaseFailed, false))
		Eventually(func() starlingxv1.HostConfigSpec {
			hc, _ := get()
			return hc.Spec
		}, 10*time.Second, 100*time.Millisecond).Should(Equal(BuildHostConfigSpec(testProfile())))
	})

	It("sets Applied only when the whole pass succeeded and the host is in sync", func() {
		hub.Publish(key, passState(testProfile(), testProfile(), PhaseWaiting, false))
		mustGet()
		Consistently(func() bool {
			hc, _ := get()
			return meta.FindStatusCondition(hc.Status.Conditions, starlingxv1.ConditionApplied) == nil
		}, time.Second, 200*time.Millisecond).Should(BeTrue())

		hub.Publish(key, passState(testProfile(), testProfile(), PhaseAccepted, false))
		Consistently(func() bool {
			hc, _ := get()
			return meta.FindStatusCondition(hc.Status.Conditions, starlingxv1.ConditionApplied) == nil
		}, time.Second, 200*time.Millisecond).Should(BeTrue())

		hub.Publish(key, passState(testProfile(), testProfile(), PhaseAccepted, true))
		Eventually(func() *metav1.Condition {
			hc, _ := get()
			return meta.FindStatusCondition(hc.Status.Conditions, starlingxv1.ConditionApplied)
		}, 10*time.Second, 100*time.Millisecond).ShouldNot(BeNil())
		hc := mustGet()
		c := meta.FindStatusCondition(hc.Status.Conditions, starlingxv1.ConditionApplied)
		Expect(c.Status).To(Equal(metav1.ConditionTrue))
		Expect(c.Reason).To(Equal(starlingxv1.ReasonConfigurationAccepted))
		Expect(hc.Status.ObservedGeneration).To(Equal(int64(3)))
		Expect(hc.Status.DeploymentScope).To(Equal("principal"))
		Expect(hc.Status.LastAppliedToInventory).NotTo(BeNil())
	})

	It("creates an empty accepted HostConfig when the host is in sync with nothing to publish", func() {
		st := passState(&starlingxv1.HostProfileSpec{}, &starlingxv1.HostProfileSpec{}, PhaseAccepted, true)
		hub.Publish(key, st)
		hc := mustGet()
		Expect(hc.Spec).To(Equal(starlingxv1.HostConfigSpec{}))
		Eventually(func() bool {
			hc, _ := get()
			return meta.IsStatusConditionTrue(hc.Status.Conditions, starlingxv1.ConditionApplied)
		}, 10*time.Second, 100*time.Millisecond).Should(BeTrue())
	})

	It("does not change the status when only some entries are applied after it was accepted", func() {
		hub.Publish(key, passState(testProfile(), testProfile(), PhaseAccepted, true))
		Eventually(func() bool {
			hc, _ := get()
			return meta.IsStatusConditionTrue(hc.Status.Conditions, starlingxv1.ConditionApplied)
		}, 10*time.Second, 100*time.Millisecond).Should(BeTrue())
		before := mustGet()

		changed := testProfile()
		changed.Processors[1].Functions[0].Count = 8
		cur := testProfile()
		cur.Processors[1].Functions[0].Count = 8
		st := passState(changed, cur, PhaseFailed, false)
		st.Generation = 4
		hub.Publish(key, st)
		Eventually(func() int {
			hc, _ := get()
			return hc.Spec.Processors[0].Functions[0].Count
		}, 10*time.Second, 100*time.Millisecond).Should(Equal(8))
		after := mustGet()
		Expect(after.Status).To(Equal(before.Status))
		Expect(after.Status.ObservedGeneration).To(Equal(int64(3)))
	})

	It("restores a deleted HostConfig from the store", func() {
		hub.Publish(key, passState(testProfile(), testProfile(), PhaseAccepted, true))
		hc := mustGet()
		Expect(k8sClient.Delete(ctx, hc)).To(Succeed())
		Eventually(func() types.UID {
			restored, err := get()
			if err != nil {
				return ""
			}
			return restored.UID
		}, 10*time.Second, 100*time.Millisecond).ShouldNot(Or(Equal(types.UID("")), Equal(hc.UID)))
		Expect(mustGet().Spec).To(Equal(BuildHostConfigSpec(testProfile())))
	})

	It("restores a hand-edited spec and a wiped status", func() {
		hub.Publish(key, passState(testProfile(), testProfile(), PhaseAccepted, true))
		Eventually(func() bool {
			hc, _ := get()
			return meta.IsStatusConditionTrue(hc.Status.Conditions, starlingxv1.ConditionApplied)
		}, 10*time.Second, 100*time.Millisecond).Should(BeTrue())

		hc := mustGet()
		hc.Spec.Processors[0].Functions[0].Count = 64
		Expect(k8sClient.Update(ctx, hc)).To(Succeed())
		Eventually(func() int {
			hc, _ := get()
			return hc.Spec.Processors[0].Functions[0].Count
		}, 10*time.Second, 100*time.Millisecond).Should(Equal(4))

		hc = mustGet()
		hc.Status.Conditions = nil
		hc.Status.ObservedGeneration = 0
		Expect(k8sClient.Status().Update(ctx, hc)).To(Succeed())
		Eventually(func() bool {
			hc, _ := get()
			return meta.IsStatusConditionTrue(hc.Status.Conditions, starlingxv1.ConditionApplied) &&
				hc.Status.ObservedGeneration == 3
		}, 10*time.Second, 100*time.Millisecond).Should(BeTrue())
	})

	It("keeps an existing HostConfig when the store has no entry, as after a restart", func() {
		hub.Publish(key, passState(testProfile(), testProfile(), PhaseAccepted, true))
		Eventually(func() bool {
			hc, _ := get()
			return meta.IsStatusConditionTrue(hc.Status.Conditions, starlingxv1.ConditionApplied)
		}, 10*time.Second, 100*time.Millisecond).Should(BeTrue())
		before := mustGet()

		// A restart: the store is empty; the controller is woken for the host.
		hub.Store().Delete(key)
		hub.Signal(key)
		Consistently(func() bool {
			hc, err := get()
			return err == nil && hc.UID == before.UID && hc.ResourceVersion == before.ResourceVersion
		}, 2*time.Second, 200*time.Millisecond).Should(BeTrue())
		Expect(mustGet().Spec).To(Equal(before.Spec))
		Expect(mustGet().Status).To(Equal(before.Status))
		Expect(hub.Store().Len()).To(BeZero())

		// The Host controller repopulates the entry: normal operation resumes.
		hub.Publish(key, passState(testProfile(), testProfile(), PhaseAccepted, true))
		Consistently(func() string {
			return mustGet().ResourceVersion
		}, time.Second, 200*time.Millisecond).Should(Equal(before.ResourceVersion))
	})

	It("clears the store entry when the Host is deleted", func() {
		hub.Publish(key, passState(testProfile(), testProfile(), PhaseAccepted, true))
		mustGet()
		Expect(k8sClient.Delete(ctx, host)).To(Succeed())
		// The garbage collector removes the HostConfig through the owner
		// reference; it does not run in envtest.
		Eventually(func() int {
			_, ok := hub.Store().Get(key)
			if ok {
				return 1
			}
			return 0
		}, 10*time.Second, 100*time.Millisecond).Should(BeZero())
	})
})

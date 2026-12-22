/* SPDX-License-Identifier: Apache-2.0 */
/* Copyright(c) 2026 Wind River Systems, Inc. */
package hostconfig

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/types"

	starlingxv1 "github.com/wind-river/cloud-platform-deployment-manager/api/v1"
)

var _ = Describe("Hub", func() {
	key := types.NamespacedName{Namespace: "deployment", Name: "controller-0"}

	It("stores deep copies, so a caller cannot change the stored state", func() {
		s := NewStore()
		state := HostState{Desired: starlingxv1.HostConfigSpec{
			Processors: starlingxv1.ProcessorNodeList{{Node: 0, Functions: starlingxv1.ProcessorFunctionList{{Function: "platform", Count: 2}}}}}}
		s.Put(key, state)
		state.Desired.Processors[0].Functions[0].Count = 99
		got, ok := s.Get(key)
		Expect(ok).To(BeTrue())
		Expect(got.Desired.Processors[0].Functions[0].Count).To(Equal(2))
		got.Desired.Processors[0].Functions[0].Count = 77
		again, _ := s.Get(key)
		Expect(again.Desired.Processors[0].Functions[0].Count).To(Equal(2))
		s.Delete(key)
		_, ok = s.Get(key)
		Expect(ok).To(BeFalse())
		Expect(s.Len()).To(BeZero())
	})

	It("signals the identity of the host only", func() {
		h := NewHub(4)
		Expect(h.Publish(key, HostState{Generation: 7})).To(BeTrue())
		evt := <-h.Events()
		Expect(evt.Object.GetName()).To(Equal("controller-0"))
		Expect(evt.Object.GetNamespace()).To(Equal("deployment"))
		got, ok := h.Store().Get(key)
		Expect(ok).To(BeTrue())
		Expect(got.Generation).To(Equal(int64(7)))
		Expect(got.UpdatedAt).NotTo(BeZero())
	})

	It("never blocks when the channel is full and still stores the latest state", func() {
		h := NewHub(1)
		done := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(done)
			Expect(h.Publish(key, HostState{Generation: 1})).To(BeTrue())
			Expect(h.Publish(key, HostState{Generation: 2})).To(BeFalse())
			Expect(h.Publish(key, HostState{Generation: 3})).To(BeFalse())
		}()
		Eventually(done, 2*time.Second).Should(BeClosed())
		Expect(h.Dropped()).To(Equal(int64(2)))
		got, _ := h.Store().Get(key)
		Expect(got.Generation).To(Equal(int64(3)))
		Expect(h.Events()).To(HaveLen(1))
	})

	It("clears the entry and signals on removal", func() {
		h := NewHub(2)
		h.Publish(key, HostState{})
		<-h.Events()
		Expect(h.Remove(key)).To(BeTrue())
		Expect(h.Store().Len()).To(BeZero())
		Expect(h.Events()).To(HaveLen(1))
	})
})

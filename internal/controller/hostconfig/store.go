/* SPDX-License-Identifier: Apache-2.0 */
/* Copyright(c) 2026 Wind River Systems, Inc. */
package hostconfig

import (
	"sync"
	"sync/atomic"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/event"

	starlingxv1 "github.com/wind-river/cloud-platform-deployment-manager/api/v1"
)

// Phase is the outcome of the last Host reconcile pass of a host, as reported
// by the Host controller.
type Phase string

const (
	// PhaseApplying means a pass started and has not finished.  The other
	// fields keep the values of the previous pass, so the HostConfig
	// controller can still publish the last known applied state.
	PhaseApplying Phase = "Applying"
	// PhaseAccepted means the whole pass succeeded: System Inventory holds the
	// configuration of the composite profile.
	PhaseAccepted Phase = "Accepted"
	// PhaseWaiting means the pass stopped on purpose to wait for something
	// that is expected to resolve by itself: a host monitor, a dependency or
	// another reconciler.
	PhaseWaiting Phase = "Waiting"
	// PhaseFailed means the pass ended with an error.  See FailureClass.
	PhaseFailed Phase = "Failed"
)

// FailureClass classifies the error of a failed pass.  It mirrors the error
// classes of the Host controller error handler (HandleReconcilerError, and
// ErrSystemAPI.Retry() for rejected system API requests).
type FailureClass string

const (
	// FailureNone is the class of a pass that did not fail.
	FailureNone FailureClass = ""
	// FailureTransient is an error that is expected to go away on retry
	// without any change of the configuration: no response, timeout, rate
	// limiting, a system API server error or an unexpected error.
	FailureTransient FailureClass = "Transient"
	// FailureUserAction is an error that needs the user to correct the
	// configuration or a dependency: a request rejected by the system API,
	// invalid or missing user data, a validation error.
	FailureUserAction FailureClass = "UserAction"
	// FailureStrategyRequired means the change cannot be applied by the
	// Deployment Manager alone because the host needs an orchestrated
	// strategy (for example a lock) or a change after in-sync is not allowed.
	FailureStrategyRequired FailureClass = "StrategyRequired"
)

// HostState is what the Host controller knows about one host and the HostConfig
// controller needs to publish its HostConfig.  It holds no secrets: both specs
// are built with BuildHostConfigSpec, which never copies board management or
// credentials.
type HostState struct {
	// Desired is the spec built from the composite profile.
	Desired starlingxv1.HostConfigSpec
	// Current is the spec built from the current profile, that is the host
	// inventory snapshot of the pass.  It is only compared with Desired, never
	// published.  Meaningful only when HaveCurrent is true.
	Current starlingxv1.HostConfigSpec
	// HaveCurrent is false when the pass could not build the current
	// profile.  The HostConfig controller then keeps the published spec.
	HaveCurrent bool

	// Generation is the Host generation the pass reconciled.
	Generation int64
	// DeploymentScope is the Host status.deploymentScope.
	DeploymentScope string
	// InSync is true when the whole pass succeeded and the host is in sync,
	// the only case in which status.Applied is set.
	InSync bool

	// Phase is the outcome of the pass.
	Phase Phase
	// Failure classifies the error when Phase is PhaseFailed or PhaseWaiting.
	Failure FailureClass
	// Message is the error text of a failed or waiting pass.  It is only
	// carried for the future in-progress and failed states and is not
	// published today.
	Message string

	// StartedAt is when the latest pass started, UpdatedAt when this entry was
	// last written and CompletedAt when the latest pass finished.
	StartedAt   time.Time
	UpdatedAt   time.Time
	CompletedAt time.Time
}

// Accepted reports whether the state allows setting the Applied condition.
func (s HostState) Accepted() bool {
	return s.Phase == PhaseAccepted && s.InSync
}

// Store is a concurrency safe map of HostState by namespace/name of the Host
// (which is also the key of its HostConfig).  Entries are only added by the
// Host controller and removed when the Host is gone, so the size is bounded by
// the number of hosts.  The store is in memory: it is empty after a restart of
// the Deployment Manager until the Host controller reconciles each host.
type Store struct {
	mu    sync.RWMutex
	hosts map[types.NamespacedName]HostState
}

// NewStore returns an empty store.
func NewStore() *Store {
	return &Store{hosts: map[types.NamespacedName]HostState{}}
}

// Get returns a copy of the state of a host.
func (s *Store) Get(key types.NamespacedName) (HostState, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	state, ok := s.hosts[key]
	if !ok {
		return HostState{}, false
	}
	return deepCopyState(state), true
}

// Put replaces the state of a host.
func (s *Store) Put(key types.NamespacedName, state HostState) {
	state = deepCopyState(state)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hosts[key] = state
}

// Delete removes the state of a host.
func (s *Store) Delete(key types.NamespacedName) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.hosts, key)
}

// Len returns the number of hosts in the store.
func (s *Store) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.hosts)
}

func deepCopyState(in HostState) HostState {
	out := in
	out.Desired = *in.Desired.DeepCopy()
	out.Current = *in.Current.DeepCopy()
	return out
}

// DefaultEventBuffer is the capacity of the signal channel.  It only has to
// absorb a burst of passes between two reads of the controller-runtime
// channel source, which drains it into the work queue.
const DefaultEventBuffer = 256

// Hub couples the Store with the channel the Host controller uses to wake the
// HostConfig controller.  The channel carries identities only (the name and
// namespace of a Host in a GenericEvent), never state: the latest state is
// always read from the store, and the work queue of the HostConfig controller
// coalesces repeated signals of one key.
type Hub struct {
	store   *Store
	events  chan event.GenericEvent
	dropped atomic.Int64
}

// NewHub returns a hub with an empty store and a signal channel of the given
// capacity (DefaultEventBuffer when not positive).
func NewHub(buffer int) *Hub {
	if buffer <= 0 {
		buffer = DefaultEventBuffer
	}
	return &Hub{store: NewStore(), events: make(chan event.GenericEvent, buffer)}
}

// Store returns the shared store.
func (h *Hub) Store() *Store { return h.store }

// Events returns the receive side of the signal channel, for the HostConfig
// controller.
func (h *Hub) Events() <-chan event.GenericEvent { return h.events }

// Dropped returns how many signals were dropped because the channel was full.
func (h *Hub) Dropped() int64 { return h.dropped.Load() }

// Publish stores the state of a host and signals the HostConfig controller.
// It never blocks.  It reports whether the signal was queued; when it was
// not, the channel is full, which means signals are already pending, and the
// state is still in the store for the next read.
func (h *Hub) Publish(key types.NamespacedName, state HostState) bool {
	state.UpdatedAt = time.Now()
	h.store.Put(key, state)
	return h.Signal(key)
}

// Remove clears the state of a host and signals the HostConfig controller.
func (h *Hub) Remove(key types.NamespacedName) bool {
	h.store.Delete(key)
	return h.Signal(key)
}

// Signal sends the identity of a host to the HostConfig controller without
// blocking.  It reports whether the event was queued.
func (h *Hub) Signal(key types.NamespacedName) bool {
	evt := event.GenericEvent{Object: &metav1.PartialObjectMetadata{
		ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
	}}
	select {
	case h.events <- evt:
		return true
	default:
		h.dropped.Add(1)
		return false
	}
}

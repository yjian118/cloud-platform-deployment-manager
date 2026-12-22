/* SPDX-License-Identifier: Apache-2.0 */
/* Copyright(c) 2026 Wind River Systems, Inc. */

package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	// ConditionApplied is the condition type that reports whether the merged
	// configuration was successfully applied to System Inventory.
	ConditionApplied = "Applied"

	// ReasonConfigurationAccepted is the reason set on the Applied condition
	// when System Inventory accepted the merged configuration.
	ReasonConfigurationAccepted = "ConfigurationAccepted"
)

// HostConfigSpec defines the merged configuration of a host, as computed by
// the Deployment Manager from the Host and its HostProfile chain.  It is
// written only by the Deployment Manager, and only after System Inventory has
// accepted the configuration.
//
// The groups reuse the HostProfile types and field names, so the content reads like the composite profile that the Host
// controller reconciles.  An absent field or list entry means "not applied
// yet".  Board management (credentials, secret references, address and type)
// and provisioningMode are never published.
type HostConfigSpec struct {
	// Processors defines the merged core allocations for each function across
	// all NUMA sockets/nodes.
	// +optional
	Processors ProcessorNodeList `json:"processors,omitempty"`

	// Memory defines the merged memory allocations for each function across
	// all NUMA sockets/nodes.
	// +optional
	Memory MemoryNodeList `json:"memory,omitempty"`

	// ProfileBaseAttributes defines the node level attributes (personality,
	// subfunctions, labels, location, console, devices, ptp instances, clock
	// synchronization, kernel, power and administrative state, ...), with the
	// same names as in a HostProfile.  The provisioningMode attribute is never
	// populated.
	ProfileBaseAttributes `json:",inline"`

	// Storage defines the merged storage configuration (ceph monitor, OSDs,
	// volume groups and file systems).
	// +optional
	Storage *ProfileStorageInfo `json:"storage,omitempty"`

	// Interfaces defines the merged ethernet, VLAN, bond and VF interfaces,
	// including their platform networks, data networks and PTP interfaces.
	// +optional
	Interfaces *InterfaceInfo `json:"interfaces,omitempty"`

	// Addresses defines the merged host addresses.
	// +optional
	Addresses AddressList `json:"addresses,omitempty"`

	// Routes defines the merged host routes.
	// +optional
	Routes RouteList `json:"routes,omitempty"`
}

// HostConfigStatus defines the observed state of HostConfig.
//
// +deepequal-gen=false
type HostConfigStatus struct {

	// ObservedGeneration is the generation of the owning Host whose merged
	// configuration was accepted by System Inventory and published in the spec.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration"`

	// DeploymentScope mirrors the deploymentScope of the owning Host.  With
	// "principal" the spec is the current, enforced configuration.  With
	// "bootstrap" the spec is the configuration last accepted by System
	// Inventory and is not kept in sync with the live system afterwards.
	// +kubebuilder:validation:Enum=bootstrap;principal;Bootstrap;Principal;BOOTSTRAP;PRINCIPAL
	// +optional
	DeploymentScope string `json:"deploymentScope,omitempty"`

	// LastAppliedToInventory is the time at which the spec was last accepted by
	// System Inventory.
	// +optional
	LastAppliedToInventory *metav1.Time `json:"lastAppliedToInventory,omitempty"`

	// Conditions reports the outcome of the most recent acceptance.  The
	// Applied condition is True (ConfigurationAccepted) once System Inventory
	// accepted the spec.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +deepequal-gen=false
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="scope",type="string",JSONPath=".status.deploymentScope",description="The deploymentScope of the owning host."
// +kubebuilder:printcolumn:name="generation",type="integer",JSONPath=".status.observedGeneration",description="The observed generation of the owning host."
// +kubebuilder:printcolumn:name="applied",type="string",JSONPath=".status.conditions[?(@.type=='Applied')].status",description="Whether the spec was accepted by system inventory."

// HostConfig exposes the merged configuration of a single host to domain
// operators.  It is a computed, read-only output owned by the Host it
// describes; consumers must not author it.
type HostConfig struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   HostConfigSpec   `json:"spec,omitempty"`
	Status HostConfigStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// HostConfigList contains a list of HostConfig
// +deepequal-gen=false
type HostConfigList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []HostConfig `json:"items"`
}

func init() {
	SchemeBuilder.Register(&HostConfig{}, &HostConfigList{})
}

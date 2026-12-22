/* SPDX-License-Identifier: Apache-2.0 */
/* Copyright(c) 2026 Wind River Systems, Inc. */

package hostconfig

import (
	starlingxv1 "github.com/wind-river/cloud-platform-deployment-manager/api/v1"
	com "github.com/wind-river/cloud-platform-deployment-manager/common"
)

// BuildHostConfigSpec derives the HostConfig content from the composite
// profile of a host (HostProfile chain merged with the Host overrides).  It
// does not read System Inventory.  The result is canonical: lists are sorted
// by their natural key, unordered string lists are sorted, empty groups are
// nil and system assigned UUIDs are dropped, so equal configurations always
// produce equal specs.  Board management and the provisioning mode are not
// copied (see docs/hostconfig.md).
func BuildHostConfigSpec(profile *starlingxv1.HostProfileSpec) starlingxv1.HostConfigSpec {
	spec := starlingxv1.HostConfigSpec{}
	if profile == nil {
		return spec
	}

	spec.Processors = buildProcessors(profile.Processors)
	spec.Memory = buildMemory(profile.Memory)
	spec.ProfileBaseAttributes = buildAttributes(&profile.ProfileBaseAttributes)
	spec.Storage = buildStorage(profile.Storage)
	spec.Interfaces = buildInterfaces(profile.Interfaces)
	spec.Addresses = buildAddresses(profile.Addresses)
	spec.Routes = buildRoutes(profile.Routes)

	return spec
}

// AppliedHostConfigSpec returns the HostConfig spec that reflects what has
// already been applied to the system.  It starts from the published spec and
// replaces, per entry of each group, only the entries whose desired value
// System Inventory already holds.  want is the spec built from the composite
// profile and have the spec built from the current profile (the inventory
// snapshot of the Host reconcile pass), both with BuildHostConfigSpec.  An
// entry is a NUMA node (processors, memory), an attribute, a label, a ptp instance, a
// subfunction, an interface, an address, a route, an OSD, a volume group or a
// file system.  The published values are never taken from the current profile,
// only the comparison is.  A group whose reconciler is disabled is not applied
// by the Deployment Manager and keeps the published value.
func AppliedHostConfigSpec(published, want, have starlingxv1.HostConfigSpec) starlingxv1.HostConfigSpec {
	spec := *published.DeepCopy()
	if com.IsReconcilerEnabled(com.Processor) {
		spec.Processors = overlayProcessors(published.Processors, want.Processors, have.Processors)
	}
	if com.IsReconcilerEnabled(com.Memory) {
		spec.Memory = overlayMemory(published.Memory, want.Memory, have.Memory)
	}
	spec.ProfileBaseAttributes = overlayAttributes(&published.ProfileBaseAttributes,
		&want.ProfileBaseAttributes, &have.ProfileBaseAttributes)
	if com.IsReconcilerEnabled(com.Storage) {
		spec.Storage = overlayStorage(published.Storage, want.Storage, have.Storage)
	}
	if com.IsReconcilerEnabled(com.Networking) {
		if com.IsReconcilerEnabled(com.Interface) {
			spec.Interfaces = overlayInterfaces(published.Interfaces, want.Interfaces, have.Interfaces)
		}
		if com.IsReconcilerEnabled(com.Address) {
			spec.Addresses = overlayAddresses(published.Addresses, want.Addresses, have.Addresses)
		}
	}
	if com.IsReconcilerEnabled(com.Route) {
		spec.Routes = overlayRoutes(published.Routes, want.Routes, have.Routes)
	}
	return spec
}

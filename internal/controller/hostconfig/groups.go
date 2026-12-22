/* SPDX-License-Identifier: Apache-2.0 */
/* Copyright(c) 2026 Wind River Systems, Inc. */

package hostconfig

import (
	"cmp"
	"fmt"
	"slices"
	"sort"

	"k8s.io/utils/ptr"

	starlingxv1 "github.com/wind-river/cloud-platform-deployment-manager/api/v1"
	com "github.com/wind-river/cloud-platform-deployment-manager/common"
)

// This file holds the per group canonicalization (build*) and the per entry
// "already applied" overlay (overlay*) used by BuildHostConfigSpec and
// AppliedHostConfigSpec.
//
// An entry (a keyed list element, a map key or a pointer attribute) is applied
// when the desired and the current profile agree on it: both lack it, or both
// hold equal values, using the DeepEqual of the existing profile types, which
// is what the Host reconcilers use.  Applied entries take the desired value.
// Any other entry keeps the published value, or stays absent.

// overlayKeyed returns the entries of one keyed list to publish.  See the file
// comment for the rule.  The result is sorted by key and nil when empty.
func overlayKeyed[T any, K cmp.Ordered](published, desired, current []T, key func(T) K, equal func(want, have T) bool) []T {
	index := func(list []T) map[K]T {
		m := make(map[K]T, len(list))
		for _, e := range list {
			m[key(e)] = e
		}
		return m
	}
	p, d, c := index(published), index(desired), index(current)
	keys := map[K]struct{}{}
	for _, m := range []map[K]T{p, d, c} {
		for k := range m {
			keys[k] = struct{}{}
		}
	}
	var result []T
	for k := range keys {
		dv, dok := d[k]
		cv, cok := c[k]
		if dok == cok && (!dok || equal(dv, cv)) {
			if dok {
				result = append(result, dv)
			}
			continue
		}
		if pv, ok := p[k]; ok {
			result = append(result, pv)
		}
	}
	slices.SortFunc(result, func(a, b T) int { return cmp.Compare(key(a), key(b)) })
	return result
}

func buildProcessors(in starlingxv1.ProcessorNodeList) starlingxv1.ProcessorNodeList {
	if len(in) == 0 {
		return nil
	}
	out := make(starlingxv1.ProcessorNodeList, len(in))
	for i := range in {
		out[i] = *in[i].DeepCopy()
		slices.SortFunc(out[i].Functions, func(a, b starlingxv1.ProcessorFunctionInfo) int {
			return cmp.Compare(a.Function, b.Function)
		})
	}
	slices.SortFunc(out, func(a, b starlingxv1.ProcessorInfo) int { return cmp.Compare(a.Node, b.Node) })
	return out
}

// overlayProcessors works per NUMA node, with all functions of the node as
// the value of the entry.
func overlayProcessors(published, desired, current starlingxv1.ProcessorNodeList) starlingxv1.ProcessorNodeList {
	out := overlayKeyed(published, desired, current,
		func(e starlingxv1.ProcessorInfo) int { return e.Node },
		func(w, h starlingxv1.ProcessorInfo) bool { return w.DeepEqual(&h) })
	if len(out) == 0 {
		return nil
	}
	return out
}

func buildMemory(in starlingxv1.MemoryNodeList) starlingxv1.MemoryNodeList {
	if len(in) == 0 {
		return nil
	}
	out := make(starlingxv1.MemoryNodeList, len(in))
	for i := range in {
		out[i] = *in[i].DeepCopy()
		slices.SortFunc(out[i].Functions, func(a, b starlingxv1.MemoryFunctionInfo) int {
			return cmp.Or(cmp.Compare(a.Function, b.Function), cmp.Compare(a.PageSize, b.PageSize))
		})
	}
	slices.SortFunc(out, func(a, b starlingxv1.MemoryNodeInfo) int { return cmp.Compare(a.Node, b.Node) })
	return out
}

// overlayMemory works per NUMA node, with all functions of the node as the
// value of the entry.
func overlayMemory(published, desired, current starlingxv1.MemoryNodeList) starlingxv1.MemoryNodeList {
	out := overlayKeyed(published, desired, current,
		func(e starlingxv1.MemoryNodeInfo) int { return e.Node },
		func(w, h starlingxv1.MemoryNodeInfo) bool { return w.DeepEqual(&h) })
	if len(out) == 0 {
		return nil
	}
	return out
}

// overlayPtr applies the overlay rule to one optional attribute.
func overlayPtr[T comparable](published, desired, current *T) *T {
	if (desired == nil) == (current == nil) && (desired == nil || *desired == *current) {
		if desired == nil {
			return nil
		}
		return ptr.To(*desired)
	}
	if published == nil {
		return nil
	}
	return ptr.To(*published)
}

// overlayMap applies the overlay rule to every key of a string map.
func overlayMap(published, desired, current map[string]string) map[string]string {
	keys := map[string]struct{}{}
	for _, m := range []map[string]string{published, desired, current} {
		for k := range m {
			keys[k] = struct{}{}
		}
	}
	result := map[string]string{}
	for k := range keys {
		dv, dok := desired[k]
		cv, cok := current[k]
		if dok == cok && (!dok || dv == cv) {
			if dok {
				result[k] = dv
			}
			continue
		}
		if pv, ok := published[k]; ok {
			result[k] = pv
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

// overlaySet applies the overlay rule to every member of a set.  A member is
// applied when the current profile has it as well.
func overlaySet[S ~[]E, E ~string](published, desired, current S) S {
	result := overlayKeyed([]E(published), []E(desired), []E(current),
		func(e E) E { return e },
		func(_, _ E) bool { return true })
	if len(result) == 0 {
		return nil
	}
	return S(result)
}

func sortedStrings[S ~[]E, E ~string](in S) S {
	if len(in) == 0 {
		return nil
	}
	out := slices.Clone(in)
	slices.Sort(out)
	return out
}

// buildAttributes copies the node level attributes that are published.  The
// provisioning mode is not applied by the Host reconciler for existing hosts
// and board management carries credentials, so neither is copied.
func buildAttributes(in *starlingxv1.ProfileBaseAttributes) starlingxv1.ProfileBaseAttributes {
	out := *in.DeepCopy()
	out.ProvisioningMode = nil
	out.SubFunctions = sortedStrings(out.SubFunctions)
	out.PtpInstances = sortedStrings(out.PtpInstances)
	if len(out.Labels) == 0 {
		out.Labels = nil
	}
	return out
}

func overlayAttributes(published, desired, current *starlingxv1.ProfileBaseAttributes) starlingxv1.ProfileBaseAttributes {
	out := starlingxv1.ProfileBaseAttributes{
		Personality:          overlayPtr(published.Personality, desired.Personality, current.Personality),
		AdministrativeState:  overlayPtr(published.AdministrativeState, desired.AdministrativeState, current.AdministrativeState),
		SubFunctions:         overlaySet(published.SubFunctions, desired.SubFunctions, current.SubFunctions),
		Location:             overlayPtr(published.Location, desired.Location, current.Location),
		Labels:               overlayMap(published.Labels, desired.Labels, current.Labels),
		InstallOutput:        overlayPtr(published.InstallOutput, desired.InstallOutput, current.InstallOutput),
		Console:              overlayPtr(published.Console, desired.Console, current.Console),
		BootDevice:           overlayPtr(published.BootDevice, desired.BootDevice, current.BootDevice),
		PowerOn:              overlayPtr(published.PowerOn, desired.PowerOn, current.PowerOn),
		BootMAC:              overlayPtr(published.BootMAC, desired.BootMAC, current.BootMAC),
		PtpInstances:         overlaySet(published.PtpInstances, desired.PtpInstances, current.PtpInstances),
		RootDevice:           overlayPtr(published.RootDevice, desired.RootDevice, current.RootDevice),
		ClockSynchronization: overlayPtr(published.ClockSynchronization, desired.ClockSynchronization, current.ClockSynchronization),
		MaxCPUMhzConfigured:  overlayPtr(published.MaxCPUMhzConfigured, desired.MaxCPUMhzConfigured, current.MaxCPUMhzConfigured),
		AppArmor:             overlayPtr(published.AppArmor, desired.AppArmor, current.AppArmor),
		HwSettle:             overlayPtr(published.HwSettle, desired.HwSettle, current.HwSettle),
		Kernel:               overlayPtr(published.Kernel, desired.Kernel, current.Kernel),
	}
	if !com.IsReconcilerEnabled(com.Kernel) {
		out.Kernel = published.DeepCopy().Kernel
	}
	return out
}

// normalizeCommon drops the system assigned UUID and sorts the unordered
// network lists of an interface.
func normalizeCommon(c *starlingxv1.CommonInterfaceInfo) {
	c.UUID = ""
	c.PlatformNetworks = sortedStrings(c.PlatformNetworks)
	c.DataNetworks = sortedStrings(c.DataNetworks)
	c.PtpInterfaces = sortedStrings(c.PtpInterfaces)
}

func buildInterfaces(in *starlingxv1.InterfaceInfo) *starlingxv1.InterfaceInfo {
	if in == nil {
		return nil
	}
	out := in.DeepCopy()
	for i := range out.Ethernet {
		normalizeCommon(&out.Ethernet[i].CommonInterfaceInfo)
	}
	for i := range out.VLAN {
		normalizeCommon(&out.VLAN[i].CommonInterfaceInfo)
	}
	for i := range out.Bond {
		normalizeCommon(&out.Bond[i].CommonInterfaceInfo)
	}
	for i := range out.VF {
		normalizeCommon(&out.VF[i].CommonInterfaceInfo)
	}
	sort.Slice(out.Ethernet, func(i, j int) bool { return out.Ethernet[i].Name < out.Ethernet[j].Name })
	sort.Slice(out.VLAN, func(i, j int) bool { return out.VLAN[i].Name < out.VLAN[j].Name })
	sort.Slice(out.Bond, func(i, j int) bool { return out.Bond[i].Name < out.Bond[j].Name })
	sort.Slice(out.VF, func(i, j int) bool { return out.VF[i].Name < out.VF[j].Name })
	if len(out.Ethernet)+len(out.VLAN)+len(out.Bond)+len(out.VF) == 0 {
		return nil
	}
	return out
}

// overlayInterfaces works per interface, keyed by interface name within each
// interface type.  An interface is applied as a whole: its networks, ptp
// interfaces, channels and type specific attributes.
func overlayInterfaces(published, desired, current *starlingxv1.InterfaceInfo) *starlingxv1.InterfaceInfo {
	if published == nil {
		published = &starlingxv1.InterfaceInfo{}
	}
	if desired == nil {
		desired = &starlingxv1.InterfaceInfo{}
	}
	if current == nil {
		current = &starlingxv1.InterfaceInfo{}
	}
	out := &starlingxv1.InterfaceInfo{
		Ethernet: overlayKeyed(published.Ethernet, desired.Ethernet, current.Ethernet,
			func(e starlingxv1.EthernetInfo) string { return e.Name },
			func(w, h starlingxv1.EthernetInfo) bool { return w.DeepEqual(&h) }),
		VLAN: overlayKeyed(published.VLAN, desired.VLAN, current.VLAN,
			func(e starlingxv1.VLANInfo) string { return e.Name },
			func(w, h starlingxv1.VLANInfo) bool { return w.DeepEqual(&h) }),
		Bond: overlayKeyed(published.Bond, desired.Bond, current.Bond,
			func(e starlingxv1.BondInfo) string { return e.Name },
			func(w, h starlingxv1.BondInfo) bool { return w.DeepEqual(&h) }),
		VF: overlayKeyed(published.VF, desired.VF, current.VF,
			func(e starlingxv1.VFInfo) string { return e.Name },
			func(w, h starlingxv1.VFInfo) bool { return w.DeepEqual(&h) }),
	}
	if len(out.Ethernet)+len(out.VLAN)+len(out.Bond)+len(out.VF) == 0 {
		return nil
	}
	return out
}

func addressKey(a starlingxv1.AddressInfo) string {
	return fmt.Sprintf("%s/%s", a.Interface, a.Address)
}

func buildAddresses(in starlingxv1.AddressList) starlingxv1.AddressList {
	if len(in) == 0 {
		return nil
	}
	out := slices.Clone(in)
	slices.SortFunc(out, func(a, b starlingxv1.AddressInfo) int { return cmp.Compare(addressKey(a), addressKey(b)) })
	return out
}

// overlayAddresses works per address, keyed by interface and address.  The
// prefix is the value of the entry.
func overlayAddresses(published, desired, current starlingxv1.AddressList) starlingxv1.AddressList {
	out := overlayKeyed(published, desired, current, addressKey,
		func(w, h starlingxv1.AddressInfo) bool { return w.DeepEqual(&h) })
	if len(out) == 0 {
		return nil
	}
	return out
}

func routeKey(r starlingxv1.RouteInfo) string {
	return fmt.Sprintf("%s/%s/%d/%s", r.Interface, r.Network, r.Prefix, r.Gateway)
}

func buildRoutes(in starlingxv1.RouteList) starlingxv1.RouteList {
	if len(in) == 0 {
		return nil
	}
	out := make(starlingxv1.RouteList, len(in))
	for i := range in {
		out[i] = *in[i].DeepCopy()
	}
	slices.SortFunc(out, func(a, b starlingxv1.RouteInfo) int { return cmp.Compare(routeKey(a), routeKey(b)) })
	return out
}

// overlayRoutes works per route, keyed by interface, subnet, prefix and
// gateway, the same identity the Host reconciler uses.  The metric is the
// value of the entry.
func overlayRoutes(published, desired, current starlingxv1.RouteList) starlingxv1.RouteList {
	out := overlayKeyed(published, desired, current, routeKey,
		func(w, h starlingxv1.RouteInfo) bool { return w.DeepEqual(&h) })
	if len(out) == 0 {
		return nil
	}
	return out
}

func buildStorage(in *starlingxv1.ProfileStorageInfo) *starlingxv1.ProfileStorageInfo {
	if in == nil {
		return nil
	}
	out := in.DeepCopy()
	sort.Slice(out.OSDs, func(i, j int) bool { return out.OSDs[i].Path < out.OSDs[j].Path })
	for i := range out.VolumeGroups {
		pvs := out.VolumeGroups[i].PhysicalVolumes
		sort.Slice(pvs, func(a, b int) bool {
			return pvs[a].Type+pvs[a].Path < pvs[b].Type+pvs[b].Path
		})
		if len(pvs) == 0 {
			out.VolumeGroups[i].PhysicalVolumes = nil
		}
	}
	sort.Slice(out.VolumeGroups, func(i, j int) bool { return out.VolumeGroups[i].Name < out.VolumeGroups[j].Name })
	sort.Slice(out.FileSystems, func(i, j int) bool { return out.FileSystems[i].Name < out.FileSystems[j].Name })
	if len(out.OSDs) == 0 {
		out.OSDs = nil
	}
	if len(out.VolumeGroups) == 0 {
		out.VolumeGroups = nil
	}
	if len(out.FileSystems) == 0 {
		out.FileSystems = nil
	}
	if out.Monitor == nil && out.OSDs == nil && out.VolumeGroups == nil && out.FileSystems == nil {
		return nil
	}
	return out
}

// overlayStorage works per OSD (keyed by device path), per volume group (keyed
// by name, including its physical volumes), per file system (keyed by name) and
// for the single ceph monitor.  Each sub group follows the reconciler that
// applies it.
func overlayStorage(published, desired, current *starlingxv1.ProfileStorageInfo) *starlingxv1.ProfileStorageInfo {
	if published == nil {
		published = &starlingxv1.ProfileStorageInfo{}
	}
	if desired == nil {
		desired = &starlingxv1.ProfileStorageInfo{}
	}
	if current == nil {
		current = &starlingxv1.ProfileStorageInfo{}
	}
	out := published.DeepCopy()
	if com.IsReconcilerEnabled(com.StorageMonitor) {
		out.Monitor = nil
		switch {
		case (desired.Monitor == nil) == (current.Monitor == nil) &&
			(desired.Monitor == nil || desired.Monitor.DeepEqual(current.Monitor)):
			out.Monitor = desired.Monitor.DeepCopy()
		case published.Monitor != nil:
			out.Monitor = published.Monitor.DeepCopy()
		}
	}
	if com.IsReconcilerEnabled(com.OSD) {
		out.OSDs = overlayKeyed(published.OSDs, desired.OSDs, current.OSDs,
			func(e starlingxv1.OSDInfo) string { return e.Path },
			func(w, h starlingxv1.OSDInfo) bool { return w.DeepEqual(&h) })
	}
	if com.IsReconcilerEnabled(com.VolumeGroup) {
		out.VolumeGroups = overlayKeyed(published.VolumeGroups, desired.VolumeGroups, current.VolumeGroups,
			func(e starlingxv1.VolumeGroupInfo) string { return e.Name },
			func(w, h starlingxv1.VolumeGroupInfo) bool { return w.DeepEqual(&h) })
	}
	if com.IsReconcilerEnabled(com.FileSystemSizes) || com.IsReconcilerEnabled(com.FileSystemTypes) {
		out.FileSystems = overlayKeyed(published.FileSystems, desired.FileSystems, current.FileSystems,
			func(e starlingxv1.FileSystemInfo) string { return e.Name },
			func(w, h starlingxv1.FileSystemInfo) bool { return w.DeepEqual(&h) })
	}
	if out.Monitor == nil && len(out.OSDs) == 0 && len(out.VolumeGroups) == 0 && len(out.FileSystems) == 0 {
		return nil
	}
	return out
}

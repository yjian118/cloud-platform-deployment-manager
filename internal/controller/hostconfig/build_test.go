/* SPDX-License-Identifier: Apache-2.0 */
/* Copyright(c) 2026 Wind River Systems, Inc. */

package hostconfig

import (
	"encoding/json"
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"k8s.io/utils/ptr"

	starlingxv1 "github.com/wind-river/cloud-platform-deployment-manager/api/v1"
)

func testProfile() *starlingxv1.HostProfileSpec {
	return &starlingxv1.HostProfileSpec{
		Processors: starlingxv1.ProcessorNodeList{
			{Node: 1, Functions: starlingxv1.ProcessorFunctionList{
				{Function: "platform", Count: 2},
				{Function: "vswitch", Count: 1},
			}},
			{Node: 0, Functions: starlingxv1.ProcessorFunctionList{
				{Function: "platform", Count: 4},
			}},
			{Node: 2, Functions: starlingxv1.ProcessorFunctionList{
				{Function: "vswitch", Count: 1},
			}},
		},
		Memory: starlingxv1.MemoryNodeList{
			{Node: 0, Functions: starlingxv1.MemoryFunctionList{
				{Function: "platform", PageSize: "4KB", PageCount: 12000 * 256},
				{Function: "vm", PageSize: "2MB", PageCount: 10},
				{Function: "vm", PageSize: "1GB", PageCount: 3},
			}},
		},
	}
}

// applied overlays the published spec with what the system already holds, from
// profiles as the Host controller builds the store state.
func applied(published starlingxv1.HostConfigSpec, desired, current *starlingxv1.HostProfileSpec) starlingxv1.HostConfigSpec {
	return AppliedHostConfigSpec(published, BuildHostConfigSpec(desired), BuildHostConfigSpec(current))
}

var _ = Describe("HostConfig", func() {
	Describe("BuildHostConfigSpec", func() {
		It("derives the processor and memory allocations from the composite profile", func() {
			spec := BuildHostConfigSpec(testProfile())
			Expect(spec.Processors).To(Equal(starlingxv1.ProcessorNodeList{
				{Node: 0, Functions: starlingxv1.ProcessorFunctionList{{Function: "platform", Count: 4}}},
				{Node: 1, Functions: starlingxv1.ProcessorFunctionList{
					{Function: "platform", Count: 2}, {Function: "vswitch", Count: 1}}},
				{Node: 2, Functions: starlingxv1.ProcessorFunctionList{{Function: "vswitch", Count: 1}}},
			}))
			Expect(spec.Memory).To(Equal(starlingxv1.MemoryNodeList{
				{Node: 0, Functions: starlingxv1.MemoryFunctionList{
					{Function: "platform", PageSize: "4KB", PageCount: 12000 * 256},
					{Function: "vm", PageSize: "1GB", PageCount: 3},
					{Function: "vm", PageSize: "2MB", PageCount: 10},
				}},
			}))
		})

		It("returns an empty spec for a nil profile", func() {
			Expect(BuildHostConfigSpec(nil)).To(Equal(starlingxv1.HostConfigSpec{}))
		})
	})

	Describe("AppliedHostConfigSpec", func() {
		// current returns a system profile that already holds the CPU values of
		// testProfile and, optionally, its memory values.
		current := func(cpu, mem bool) *starlingxv1.HostProfileSpec {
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
		published := BuildHostConfigSpec(current(false, false))
		want := BuildHostConfigSpec(testProfile())
		It("publishes applied CPU and keeps the previous memory", func() {
			spec := applied(published, testProfile(), current(true, false))
			Expect(spec.Processors).To(Equal(want.Processors))
			Expect(spec.Memory).To(Equal(published.Memory))
		})
		It("publishes applied memory and keeps the previous CPU", func() {
			spec := applied(published, testProfile(), current(false, true))
			Expect(spec.Processors).To(Equal(published.Processors))
			Expect(spec.Memory).To(Equal(want.Memory))
		})
		It("keeps the CPU of a node that is not applied yet, per node", func() {
			cur := current(true, true)
			cur.Processors[0].Functions[0].Count = 1 // node 1 not applied
			spec := applied(published, testProfile(), cur)
			Expect(spec.Processors).To(HaveLen(3))
			Expect(spec.Processors[0]).To(Equal(want.Processors[0]))
			Expect(spec.Processors[1]).To(Equal(published.Processors[1]))
			Expect(spec.Processors[2]).To(Equal(want.Processors[2]))
		})
		It("leaves unapplied groups unset when nothing was published", func() {
			spec := applied(starlingxv1.HostConfigSpec{}, testProfile(), current(true, false))
			Expect(spec.Processors).To(HaveLen(3))
			Expect(spec.Memory).To(BeEmpty())
			spec = applied(starlingxv1.HostConfigSpec{}, testProfile(), current(false, false))
			Expect(spec).To(Equal(starlingxv1.HostConfigSpec{}))
		})
		It("drops a node that is gone from both the desired and the system config", func() {
			desired := testProfile()
			cur := testProfile()
			desired.Processors = desired.Processors[1:2] // only node 0
			cur.Processors = cur.Processors[1:2]
			spec := applied(published, desired, cur)
			Expect(spec.Processors).To(Equal(BuildHostConfigSpec(desired).Processors))
		})
	})

	Describe("all configuration groups", func() {
		It("builds every group from the composite profile, sorted and without secrets", func() {
			spec := BuildHostConfigSpec(fullProfile())
			Expect(spec.Personality).To(HaveValue(Equal("worker")))
			Expect(spec.SubFunctions).To(Equal([]starlingxv1.SubFunction{"lowlatency", "worker"}))
			Expect(spec.Labels).To(HaveKeyWithValue("openstack-compute-node", "enabled"))
			Expect(spec.PtpInstances).To(Equal(starlingxv1.PtpInstanceItemList{"ptp1", "ptp2"}))
			Expect(spec.ProvisioningMode).To(BeNil())
			Expect(spec.Interfaces.Ethernet).To(HaveLen(2))
			Expect(spec.Interfaces.Ethernet[0].Name).To(Equal("eth0"))
			Expect(spec.Interfaces.Ethernet[0].UUID).To(BeEmpty())
			Expect(spec.Interfaces.Ethernet[0].PlatformNetworks).To(Equal(starlingxv1.PlatformNetworkItemList{"mgmt", "oam"}))
			Expect(spec.Interfaces.VLAN).To(HaveLen(1))
			Expect(spec.Interfaces.Bond).To(HaveLen(1))
			Expect(spec.Interfaces.VF).To(HaveLen(1))
			Expect(spec.Addresses).To(HaveLen(2))
			Expect(spec.Routes).To(HaveLen(2))
			Expect(spec.Storage.OSDs).To(HaveLen(1))
			Expect(spec.Storage.VolumeGroups).To(HaveLen(1))
			Expect(spec.Storage.FileSystems).To(HaveLen(2))
			Expect(spec.Storage.FileSystems[0].Name).To(Equal("backup"))
			Expect(spec.Storage.Monitor).NotTo(BeNil())
		})

		It("never publishes board management or credentials", func() {
			profile := fullProfile()
			spec := BuildHostConfigSpec(profile)
			applied := applied(starlingxv1.HostConfigSpec{}, profile, fullProfile())
			for _, s := range []starlingxv1.HostConfigSpec{spec, applied} {
				out, err := json.Marshal(s)
				Expect(err).NotTo(HaveOccurred())
				text := strings.ToLower(string(out))
				for _, forbidden := range []string{"boardmanagement", "bmc-secret", "bm-address", "10.9.9.9", "credentials", "password", "secret", "provisioningmode"} {
					Expect(text).NotTo(ContainSubstring(forbidden))
				}
			}
		})

		It("reflects the whole composite profile once everything is applied", func() {
			spec := applied(starlingxv1.HostConfigSpec{}, fullProfile(), fullProfile())
			Expect(spec).To(Equal(BuildHostConfigSpec(fullProfile())))
		})

		It("is deterministic: input order and published order never change the spec", func() {
			a := BuildHostConfigSpec(fullProfile())
			shuffled := fullProfile()
			reverse := func(n int, swap func(i, j int)) {
				for i, j := 0, n-1; i < j; i, j = i+1, j-1 {
					swap(i, j)
				}
			}
			ifs := shuffled.Interfaces
			reverse(len(ifs.Ethernet), func(i, j int) { ifs.Ethernet[i], ifs.Ethernet[j] = ifs.Ethernet[j], ifs.Ethernet[i] })
			reverse(len(shuffled.Routes), func(i, j int) { shuffled.Routes[i], shuffled.Routes[j] = shuffled.Routes[j], shuffled.Routes[i] })
			reverse(len(shuffled.Addresses), func(i, j int) {
				shuffled.Addresses[i], shuffled.Addresses[j] = shuffled.Addresses[j], shuffled.Addresses[i]
			})
			fs := shuffled.Storage.FileSystems
			reverse(len(fs), func(i, j int) { fs[i], fs[j] = fs[j], fs[i] })
			reverse(len(shuffled.SubFunctions), func(i, j int) {
				shuffled.SubFunctions[i], shuffled.SubFunctions[j] = shuffled.SubFunctions[j], shuffled.SubFunctions[i]
			})
			Expect(BuildHostConfigSpec(shuffled)).To(Equal(a))
			again := applied(a, shuffled, fullProfile())
			Expect(again).To(Equal(a))
		})

		// group removes one group from the system profile so that the group
		// is the only one not applied yet.
		type groupCase struct {
			name   string
			remove func(*starlingxv1.HostProfileSpec)
			absent func(starlingxv1.HostConfigSpec) bool
		}
		groups := []groupCase{
			{"attributes", func(p *starlingxv1.HostProfileSpec) {
				p.Personality, p.Location, p.Console, p.Kernel = nil, nil, nil, nil
			}, func(s starlingxv1.HostConfigSpec) bool {
				return s.Personality == nil && s.Location == nil && s.Console == nil && s.Kernel == nil &&
					s.Labels != nil && s.ClockSynchronization != nil
			}},
			{"labels", func(p *starlingxv1.HostProfileSpec) { p.Labels = nil },
				func(s starlingxv1.HostConfigSpec) bool { return s.Labels == nil && s.Personality != nil }},
			{"ptp instances", func(p *starlingxv1.HostProfileSpec) { p.PtpInstances = nil },
				func(s starlingxv1.HostConfigSpec) bool { return s.PtpInstances == nil && s.Personality != nil }},
			{"subfunctions", func(p *starlingxv1.HostProfileSpec) { p.SubFunctions = nil },
				func(s starlingxv1.HostConfigSpec) bool { return s.SubFunctions == nil && s.Personality != nil }},
			{"storage", func(p *starlingxv1.HostProfileSpec) { p.Storage = nil },
				func(s starlingxv1.HostConfigSpec) bool { return s.Storage == nil && s.Interfaces != nil }},
			{"interfaces", func(p *starlingxv1.HostProfileSpec) { p.Interfaces = nil },
				func(s starlingxv1.HostConfigSpec) bool { return s.Interfaces == nil && s.Storage != nil }},
			{"addresses", func(p *starlingxv1.HostProfileSpec) { p.Addresses = nil },
				func(s starlingxv1.HostConfigSpec) bool { return s.Addresses == nil && s.Routes != nil }},
			{"routes", func(p *starlingxv1.HostProfileSpec) { p.Routes = nil },
				func(s starlingxv1.HostConfigSpec) bool { return s.Routes == nil && s.Addresses != nil }},
		}
		for _, g := range groups {
			g := g
			It("publishes everything but the "+g.name+" that is not applied yet (first partial apply)", func() {
				cur := fullProfile()
				g.remove(cur)
				spec := applied(starlingxv1.HostConfigSpec{}, fullProfile(), cur)
				Expect(g.absent(spec)).To(BeTrue())
				Expect(spec.Processors).NotTo(BeEmpty())
			})
			It("keeps the previously applied "+g.name+" while the new value is not applied", func() {
				old := BuildHostConfigSpec(fullProfile())
				desired := fullProfile()
				cur := fullProfile()
				g.remove(cur)
				spec := applied(old, desired, cur)
				Expect(spec).To(Equal(old))
			})
		}

		It("is per interface: only the applied interface is published", func() {
			cur := fullProfile()
			cur.Interfaces.Ethernet = cur.Interfaces.Ethernet[:1]                                     // eth0 only
			cur.Interfaces.Ethernet[0].PlatformNetworks = starlingxv1.PlatformNetworkItemList{"mgmt"} // not applied
			spec := applied(starlingxv1.HostConfigSpec{}, fullProfile(), cur)
			names := []string{}
			for _, e := range spec.Interfaces.Ethernet {
				names = append(names, e.Name)
			}
			Expect(names).To(BeEmpty())
			cur = fullProfile()
			cur.Interfaces.Ethernet = cur.Interfaces.Ethernet[1:]
			spec = applied(starlingxv1.HostConfigSpec{}, fullProfile(), cur)
			Expect(spec.Interfaces.Ethernet).To(HaveLen(1))
			Expect(spec.Interfaces.Ethernet[0].Name).To(Equal("eth0"))
			Expect(spec.Interfaces.VLAN).To(HaveLen(1))
		})

		It("is per route and per address", func() {
			cur := fullProfile()
			cur.Routes = cur.Routes[:1]
			cur.Addresses = cur.Addresses[1:]
			spec := applied(starlingxv1.HostConfigSpec{}, fullProfile(), cur)
			Expect(spec.Routes).To(HaveLen(1))
			Expect(spec.Addresses).To(HaveLen(1))
			// A changed metric is a changed value of the same route.
			cur = fullProfile()
			cur.Routes[0].Metric = ptr.To(99)
			spec = applied(BuildHostConfigSpec(fullProfile()), func() *starlingxv1.HostProfileSpec {
				d := fullProfile()
				d.Routes[0].Metric = ptr.To(5)
				return d
			}(), cur)
			Expect(spec.Routes).To(Equal(BuildHostConfigSpec(fullProfile()).Routes))
		})

		It("is per label key", func() {
			desired := fullProfile()
			desired.Labels = map[string]string{"a": "1", "b": "2", "c": "3"}
			cur := fullProfile()
			cur.Labels = map[string]string{"a": "1", "b": "old"}
			published := starlingxv1.HostConfigSpec{}
			published.Labels = map[string]string{"b": "old", "z": "gone-later"}
			spec := applied(published, desired, cur)
			// z is gone from desired and current: removed. c is not applied: absent.
			Expect(spec.Labels).To(Equal(map[string]string{"a": "1", "b": "old"}))
		})

		It("is per storage entry", func() {
			cur := fullProfile()
			cur.Storage.FileSystems = cur.Storage.FileSystems[:1]
			cur.Storage.FileSystems[0].Size = 1 // backup not applied
			cur.Storage.OSDs = nil
			spec := applied(starlingxv1.HostConfigSpec{}, fullProfile(), cur)
			Expect(spec.Storage.OSDs).To(BeEmpty())
			Expect(spec.Storage.FileSystems).To(BeEmpty())
			Expect(spec.Storage.VolumeGroups).To(HaveLen(1))
			cur = fullProfile()
			cur.Storage.FileSystems = cur.Storage.FileSystems[1:]
			spec = applied(starlingxv1.HostConfigSpec{}, fullProfile(), cur)
			Expect(spec.Storage.FileSystems).To(HaveLen(1))
			Expect(spec.Storage.FileSystems[0].Name).To(Equal("backup"))
		})

		It("removes an entry gone from both desired and current, keeps one still on the system", func() {
			published := BuildHostConfigSpec(fullProfile())
			desired := fullProfile()
			desired.Routes = desired.Routes[:1]
			desired.Interfaces.VLAN = nil
			cur := fullProfile()
			cur.Interfaces.VLAN = nil // vlan removed from the system, route 2 still there
			spec := applied(published, desired, cur)
			Expect(spec.Interfaces.VLAN).To(BeEmpty())
			Expect(spec.Routes).To(HaveLen(2))
			cur.Routes = cur.Routes[:1]
			spec = applied(published, desired, cur)
			Expect(spec.Routes).To(HaveLen(1))
		})

		It("stays small enough for a large host", func() {
			p := fullProfile()
			for i := 0; i < 200; i++ {
				p.Labels[fmt.Sprintf("label-%d", i)] = "enabled"
				p.Routes = append(p.Routes, starlingxv1.RouteInfo{
					Interface: "eth0", Network: fmt.Sprintf("10.%d.%d.0", i/250, i%250),
					Prefix: 24, Gateway: "192.168.1.1", Metric: ptr.To(1)})
				p.Addresses = append(p.Addresses, starlingxv1.AddressInfo{
					Interface: "eth0", Address: fmt.Sprintf("172.16.%d.%d", i/250, i%250+1), Prefix: 24})
				p.Interfaces.VLAN = append(p.Interfaces.VLAN, starlingxv1.VLANInfo{
					CommonInterfaceInfo: starlingxv1.CommonInterfaceInfo{
						Name: fmt.Sprintf("vlan%d", 100+i), Class: "data",
						DataNetworks: starlingxv1.DataNetworkItemList{"datanet-a", "datanet-b"}},
					Lower: "eth1", VID: 100 + i})
			}
			out, err := json.Marshal(applied(starlingxv1.HostConfigSpec{}, p, p))
			Expect(err).NotTo(HaveOccurred())
			GinkgoWriter.Printf("large host HostConfig spec: %d bytes\n", len(out))
			Expect(len(out)).To(BeNumerically("<", 256*1024))
		})
	})
})

// fullProfile returns a composite profile that sets every published group and
// also the fields that must never be published.
func fullProfile() *starlingxv1.HostProfileSpec {
	p := testProfile()
	p.Personality = ptr.To("worker")
	p.AdministrativeState = ptr.To("unlocked")
	p.SubFunctions = []starlingxv1.SubFunction{"worker", "lowlatency"}
	p.Location = ptr.To("lab-1")
	p.Labels = map[string]string{"openstack-compute-node": "enabled", "sriov": "enabled"}
	p.Console = ptr.To("ttyS0,115200")
	p.BootDevice = ptr.To("/dev/disk/by-path/pci-0")
	p.RootDevice = ptr.To("/dev/disk/by-path/pci-0")
	p.PowerOn = ptr.To(true)
	p.BootMAC = ptr.To("08:00:27:aa:bb:cc")
	p.PtpInstances = starlingxv1.PtpInstanceItemList{"ptp2", "ptp1"}
	p.ClockSynchronization = ptr.To("ntp")
	p.Kernel = ptr.To("lowlatency")
	p.ProvisioningMode = ptr.To("static")
	p.BoardManagement = &starlingxv1.BMInfo{
		Type:    ptr.To("bmc"),
		Address: ptr.To("10.9.9.9"),
		Credentials: &starlingxv1.BMCredentials{
			Password: &starlingxv1.BMPasswordInfo{Secret: "bmc-secret"}},
	}
	p.Storage = &starlingxv1.ProfileStorageInfo{
		Monitor: &starlingxv1.MonitorInfo{Size: ptr.To(20)},
		OSDs:    starlingxv1.OSDList{{Function: "osd", Path: "/dev/disk/by-path/osd0"}},
		VolumeGroups: starlingxv1.VolumeGroupList{{
			Name: "nova-local",
			PhysicalVolumes: starlingxv1.PhysicalVolumeList{
				{Type: "disk", Path: "/dev/disk/by-path/b"}, {Type: "disk", Path: "/dev/disk/by-path/a"}},
		}},
		FileSystems: starlingxv1.FileSystemList{{Name: "docker", Size: 60}, {Name: "backup", Size: 25}},
	}
	p.Interfaces = &starlingxv1.InterfaceInfo{
		Ethernet: starlingxv1.EthernetList{
			{CommonInterfaceInfo: starlingxv1.CommonInterfaceInfo{
				UUID: "uuid-eth1", Name: "eth1", Class: "data",
				DataNetworks: starlingxv1.DataNetworkItemList{"datanet-a"}},
				Port: starlingxv1.EthernetPortInfo{Name: "enp0s9"}},
			{CommonInterfaceInfo: starlingxv1.CommonInterfaceInfo{
				UUID: "uuid-eth0", Name: "eth0", Class: "platform", MTU: ptr.To(1500),
				PlatformNetworks: starlingxv1.PlatformNetworkItemList{"oam", "mgmt"}},
				Port: starlingxv1.EthernetPortInfo{Name: "enp0s8"}},
		},
		VLAN: starlingxv1.VLANList{{
			CommonInterfaceInfo: starlingxv1.CommonInterfaceInfo{Name: "vlan10", Class: "data"},
			Lower:               "eth1", VID: 10}},
		Bond: starlingxv1.BondList{{
			CommonInterfaceInfo: starlingxv1.CommonInterfaceInfo{Name: "bond0", Class: "none"},
			Members:             []string{"eth2", "eth3"}, Mode: "802.3ad"}},
		VF: starlingxv1.VFList{{
			CommonInterfaceInfo: starlingxv1.CommonInterfaceInfo{Name: "vf0", Class: "pci-sriov"},
			Lower:               "eth1", VFCount: 4}},
	}
	p.Addresses = starlingxv1.AddressList{
		{Interface: "eth0", Address: "192.168.1.10", Prefix: 24},
		{Interface: "eth1", Address: "192.168.2.10", Prefix: 24},
	}
	p.Routes = starlingxv1.RouteList{
		{Interface: "eth0", Network: "10.0.0.0", Prefix: 8, Gateway: "192.168.1.1", Metric: ptr.To(1)},
		{Interface: "eth1", Network: "10.1.0.0", Prefix: 16, Gateway: "192.168.2.1", Metric: ptr.To(1)},
	}
	return p
}

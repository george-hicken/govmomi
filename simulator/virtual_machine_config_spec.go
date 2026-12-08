// © Broadcom. All Rights Reserved.
// The term "Broadcom" refers to Broadcom Inc. and/or its subsidiaries.
// SPDX-License-Identifier: Apache-2.0

package simulator

import (
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"time"

	"github.com/vmware/govmomi/vim25/types"
)

// A VirtualMachineConfigSpec field reaches the VM in one of four ways. A field
// with a ConfigInfo or VirtualHardware field of the same name and type is
// copied when set (configSpecCopies), unless it is declared in one of the
// tables below: configSpecHandlers apply fields with other semantics,
// configSpecAppliedBy names the function that applies a field needing the
// request context or able to fail, and configSpecIgnored gives why a field is
// not applied. As in vSphere, an unset field (nil, empty or zero) leaves the
// configuration unchanged. CreateVM and ReconfigVM fault a spec that sets any
// other field (checkConfigSpec).

// configSpecHandler applies one set ConfigSpec field.
type configSpecHandler struct {
	field string
	apply func(vm *VirtualMachine, spec *types.VirtualMachineConfigSpec)
}

// configSpecHandlers run in order, after the copies, for each set field.
var configSpecHandlers = []configSpecHandler{
	{"Name", func(vm *VirtualMachine, spec *types.VirtualMachineConfigSpec) {
		vm.Name = spec.Name
		vm.Config.Name = spec.Name
		vm.Summary.Config.Name = spec.Name
	}},
	{"GuestId", func(vm *VirtualMachine, spec *types.VirtualMachineConfigSpec) {
		vm.Config.GuestId = spec.GuestId
		vm.Config.GuestFullName = spec.GuestId
		vm.Summary.Guest.GuestId = spec.GuestId
		vm.Summary.Config.GuestId = spec.GuestId
		vm.Summary.Config.GuestFullName = spec.GuestId
		vm.Guest.GuestFamily = guestFamily(spec.GuestId)
	}},
	{"Uuid", func(vm *VirtualMachine, spec *types.VirtualMachineConfigSpec) {
		vm.Config.Uuid = spec.Uuid
		vm.Summary.Config.Uuid = spec.Uuid
	}},
	{"InstanceUuid", func(vm *VirtualMachine, spec *types.VirtualMachineConfigSpec) {
		vm.Config.InstanceUuid = spec.InstanceUuid
		vm.Summary.Config.InstanceUuid = spec.InstanceUuid
	}},
	{"Version", func(vm *VirtualMachine, spec *types.VirtualMachineConfigSpec) {
		vm.Config.Version = spec.Version
		vm.Summary.Config.HwVersion = spec.Version
	}},
	{"Files", func(vm *VirtualMachine, spec *types.VirtualMachineConfigSpec) {
		mergeSet(&vm.Config.Files, spec.Files)
		if spec.Files.VmPathName != "" {
			vm.Summary.Config.VmPathName = spec.Files.VmPathName
		}
	}},
	{"Flags", func(vm *VirtualMachine, spec *types.VirtualMachineConfigSpec) {
		vm.Config.Flags = *spec.Flags
	}},
	{"PowerOpInfo", func(vm *VirtualMachine, spec *types.VirtualMachineConfigSpec) {
		mergeSet(&vm.Config.DefaultPowerOps, spec.PowerOpInfo)
	}},
	{"ManagedBy", func(vm *VirtualMachine, spec *types.VirtualMachineConfigSpec) {
		// An empty extension key clears the owner.
		m := spec.ManagedBy
		if m.ExtensionKey == "" {
			m = nil
		}
		vm.Config.ManagedBy = m
		vm.Summary.Config.ManagedBy = m
	}},
	{"ExtensionCompatibilityConstraint", func(vm *VirtualMachine, spec *types.VirtualMachineConfigSpec) {
		// The set fully replaces the registered set; an empty set clears it.
		c := spec.ExtensionCompatibilityConstraint
		if len(c.Constraint) == 0 {
			c = nil
		}
		vm.Config.ExtensionCompatibilityConstraint = c
	}},
	{"NumCPUs", func(vm *VirtualMachine, spec *types.VirtualMachineConfigSpec) {
		vm.Config.Hardware.NumCPU = spec.NumCPUs
		vm.Summary.Config.NumCpu = spec.NumCPUs
	}},
	{"MemoryMB", func(vm *VirtualMachine, spec *types.VirtualMachineConfigSpec) {
		vm.Config.Hardware.MemoryMB = int32(spec.MemoryMB)
		vm.Summary.Config.MemorySizeMB = vm.Config.Hardware.MemoryMB
	}},
	{"VirtualNuma", applyVirtualNuma},
	{"NpivWorldWideNameOp", applyNpivWorldWideNameOp},
}

// configSpecAppliedBy names the function that applies each field outside
// apply, as it needs the request context or can fail.
var configSpecAppliedBy = map[string]string{
	"DeviceChange":      "configureDevices",
	"ExtraConfig":       "applyExtraConfig, which merges keys rather than replacing the list",
	"VAppConfig":        "updateVAppProperty",
	"VAppConfigRemoved": "configure",
	"Crypto":            "updateCrypto, and createVM.Run on create",
	"TagSpecs":          "updateTagSpec",
}

// configSpecIgnored gives, for each field the simulator does not apply, why.
var configSpecIgnored = map[string]string{
	"ChangeVersion":                    "a precondition on config.changeVersion, which the simulator does not check; the server sets the version",
	"CreateDate":                       "set by the server at create; vSphere ignores a client value",
	"FtInfo":                           "fault tolerance is not simulated",
	"CpuFeatureMask":                   "CPUID masks constrain a real guest CPU, which the simulator does not model",
	"SkipExtensionCompatibilityChecks": "a flag on the request, not configuration; the simulator runs no extension compatibility checks to skip",
	"VmProfile":                        "a storage policy association is SPBM state, which the pbm simulator does not record",
	"VmPlacementPolicies":              "placement policies steer DRS placement, which the simulator does not run",
}

// checkConfigSpec faults a spec that sets a field the simulator neither applies
// nor declares ignored, naming the field, so no setting is dropped silently.
// ignored is the registry's table if it has one, else configSpecIgnored.
func checkConfigSpec(ctx *Context, spec *types.VirtualMachineConfigSpec) types.BaseMethodFault {
	ignored := configSpecIgnored
	if ctx.Map.configSpecIgnored != nil {
		ignored = ctx.Map.configSpecIgnored
	}

	v := reflect.ValueOf(spec).Elem()
	for i := range v.NumField() {
		f := v.Type().Field(i)
		if f.Anonymous || !isSet(v.Field(i)) || configSpecApplied[f.Name] {
			continue
		}
		if _, ok := ignored[f.Name]; ok {
			continue
		}
		prop := "configSpec." + strings.Split(f.Tag.Get("xml"), ",")[0]
		fault := &types.InvalidArgument{InvalidProperty: prop}
		fault.FaultMessage = []types.LocalizableMessage{{
			Key:     "com.vmware.vcsim.configSpec.notApplied",
			Message: fmt.Sprintf("%s is set, but vcsim neither applies it nor declares it ignored", prop),
		}}
		return fault
	}
	return nil
}

// configSpecCopy is a ConfigSpec field copied, when set, to the field of the
// same name and type in ConfigInfo or, if hardware, VirtualHardware.
type configSpecCopy struct {
	src      int
	hardware bool
	dst      int
}

var (
	configSpecCopies       = newConfigSpecCopies()
	configSpecHandlerIndex = newConfigSpecHandlerIndex()
	configSpecApplied      = newConfigSpecApplied()
)

// configSpecDeclared reports whether a table above declares the field.
func configSpecDeclared(name string) bool {
	if _, ok := configSpecAppliedBy[name]; ok {
		return true
	}
	if _, ok := configSpecIgnored[name]; ok {
		return true
	}
	for _, h := range configSpecHandlers {
		if h.field == name {
			return true
		}
	}
	return false
}

func newConfigSpecCopies() []configSpecCopy {
	spec := reflect.TypeFor[types.VirtualMachineConfigSpec]()
	info := reflect.TypeFor[types.VirtualMachineConfigInfo]()
	hardware := reflect.TypeFor[types.VirtualHardware]()

	var copies []configSpecCopy
	for i := range spec.NumField() {
		f := spec.Field(i)
		if f.Anonymous || configSpecDeclared(f.Name) {
			continue
		}
		g, inInfo := info.FieldByName(f.Name)
		inInfo = inInfo && g.Type == f.Type
		h, inHardware := hardware.FieldByName(f.Name)
		inHardware = inHardware && h.Type == f.Type
		switch {
		case inInfo && inHardware:
			panic(fmt.Sprintf("ConfigSpec.%s matches both ConfigInfo and VirtualHardware; declare a handler", f.Name))
		case inInfo:
			copies = append(copies, configSpecCopy{src: i, dst: g.Index[0]})
		case inHardware:
			copies = append(copies, configSpecCopy{src: i, hardware: true, dst: h.Index[0]})
		}
	}
	return copies
}

// newConfigSpecApplied returns the names of the fields the simulator applies:
// by a copy, a handler or the function configSpecAppliedBy names.
func newConfigSpecApplied() map[string]bool {
	spec := reflect.TypeFor[types.VirtualMachineConfigSpec]()
	applied := map[string]bool{}
	for _, c := range configSpecCopies {
		applied[spec.Field(c.src).Name] = true
	}
	for _, h := range configSpecHandlers {
		applied[h.field] = true
	}
	for name := range configSpecAppliedBy {
		applied[name] = true
	}
	return applied
}

func newConfigSpecHandlerIndex() []int {
	spec := reflect.TypeFor[types.VirtualMachineConfigSpec]()
	index := make([]int, len(configSpecHandlers))
	for i, h := range configSpecHandlers {
		f, ok := spec.FieldByName(h.field)
		if !ok {
			panic(fmt.Sprintf("configSpecHandlers: ConfigSpec has no field %s", h.field))
		}
		index[i] = f.Index[0]
	}
	return index
}

// isSet reports whether a ConfigSpec field carries a value: vSphere leaves a
// nil, empty or zero field unchanged.
func isSet(v reflect.Value) bool {
	if v.Kind() == reflect.Slice {
		return v.Len() != 0
	}
	return !v.IsZero()
}

// mergeSet copies each set field of *src to *dst.
func mergeSet[T any](dst *T, src *T) {
	d, s := reflect.ValueOf(dst).Elem(), reflect.ValueOf(src).Elem()
	for i := range s.NumField() {
		if isSet(s.Field(i)) {
			d.Field(i).Set(s.Field(i))
		}
	}
}

// apply applies the ConfigSpec fields that cannot fail and need no request
// context: the copies, then the handlers.
func (vm *VirtualMachine) apply(spec *types.VirtualMachineConfigSpec) {
	src := reflect.ValueOf(spec).Elem()
	info := reflect.ValueOf(vm.Config).Elem()
	hardware := reflect.ValueOf(&vm.Config.Hardware).Elem()

	for _, c := range configSpecCopies {
		v := src.Field(c.src)
		if !isSet(v) {
			continue
		}
		dst := info
		if c.hardware {
			dst = hardware
		}
		dst.Field(c.dst).Set(v)
	}

	for i, h := range configSpecHandlers {
		if isSet(src.Field(configSpecHandlerIndex[i])) {
			h.apply(vm, spec)
		}
	}

	vm.Config.Modified = time.Now()
}

// applyVirtualNuma maps the vNUMA request onto config.numaInfo: zero cores per
// node clears a manual size and autosizes the nodes.
func applyVirtualNuma(vm *VirtualMachine, spec *types.VirtualMachineConfigSpec) {
	if vm.Config.NumaInfo == nil {
		vm.Config.NumaInfo = new(types.VirtualMachineVirtualNumaInfo)
	}
	info := vm.Config.NumaInfo
	if c := spec.VirtualNuma.CoresPerNumaNode; c != nil {
		info.AutoCoresPerNumaNode = types.NewBool(*c == 0)
		info.CoresPerNumaNode = nil
		if *c != 0 {
			info.CoresPerNumaNode = types.NewInt32(*c)
		}
	}
	if e := spec.VirtualNuma.ExposeVnumaOnCpuHotadd; e != nil {
		info.VnumaOnCpuHotaddExposed = types.NewBool(*e)
	}
}

// applyNpivWorldWideNameOp generates, extends or removes the NPIV world wide
// names. For "set" the copies have already stored the names the spec gives.
func applyNpivWorldWideNameOp(vm *VirtualMachine, spec *types.VirtualMachineConfigSpec) {
	wwns := func(have []int64, want int16) []int64 {
		for len(have) < max(int(want), 1) {
			// An NAA type 2 name: 0x2 in the top nibble.
			have = append(have, 0x2000000000000000|rand.Int63n(1<<48))
		}
		return have
	}

	switch types.VirtualMachineConfigSpecNpivWwnOp(spec.NpivWorldWideNameOp) {
	case types.VirtualMachineConfigSpecNpivWwnOpGenerate:
		vm.Config.NpivNodeWorldWideName = wwns(nil, spec.NpivDesiredNodeWwns)
		vm.Config.NpivPortWorldWideName = wwns(nil, spec.NpivDesiredPortWwns)
	case types.VirtualMachineConfigSpecNpivWwnOpExtend:
		vm.Config.NpivNodeWorldWideName = wwns(vm.Config.NpivNodeWorldWideName, spec.NpivDesiredNodeWwns)
		vm.Config.NpivPortWorldWideName = wwns(vm.Config.NpivPortWorldWideName, spec.NpivDesiredPortWwns)
	case types.VirtualMachineConfigSpecNpivWwnOpRemove:
		vm.Config.NpivNodeWorldWideName = nil
		vm.Config.NpivPortWorldWideName = nil
	}
}

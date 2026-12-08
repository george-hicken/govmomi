// © Broadcom. All Rights Reserved.
// The term "Broadcom" refers to Broadcom Inc. and/or its subsidiaries.
// SPDX-License-Identifier: Apache-2.0

package simulator

import (
	"context"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/vmware/govmomi/fault"
	"github.com/vmware/govmomi/find"
	"github.com/vmware/govmomi/object"
	"github.com/vmware/govmomi/vim25"
	"github.com/vmware/govmomi/vim25/mo"
	"github.com/vmware/govmomi/vim25/types"
)

func extCompatSet(kinds ...types.VirtualMachineExtensionCompatibilityConstraintType) *types.VirtualMachineExtensionCompatibilityConstraintSet {
	set := new(types.VirtualMachineExtensionCompatibilityConstraintSet)
	for _, k := range kinds {
		set.Constraint = append(set.Constraint, types.VirtualMachineExtensionCompatibilityConstraint{
			ConstraintName: "test",
			ConstraintType: string(k),
			ConstraintKind: string(types.VirtualMachineExtensionCompatibilityConstraintKindINVARIANT),
		})
	}
	return set
}

func readExtCompat(ctx context.Context, t *testing.T, vm *object.VirtualMachine) *types.VirtualMachineExtensionCompatibilityConstraintSet {
	t.Helper()
	var mvm mo.VirtualMachine
	if err := vm.Properties(ctx, vm.Reference(), []string{"config.extensionCompatibilityConstraint"}, &mvm); err != nil {
		t.Fatal(err)
	}
	if mvm.Config == nil {
		return nil
	}
	return mvm.Config.ExtensionCompatibilityConstraint
}

// TestExtensionCompatibilityConstraint checks the documented semantics: create
// persists the set, a reconfigure set fully replaces it, an unset field leaves
// it alone, an empty set clears it, and an undefined type is rejected.
func TestExtensionCompatibilityConstraint(t *testing.T) {
	Test(func(ctx context.Context, c *vim25.Client) {
		finder := find.NewFinder(c)
		pool, err := finder.ResourcePool(ctx, "DC0_C0/Resources")
		if err != nil {
			t.Fatal(err)
		}
		folder, err := finder.DefaultFolder(ctx)
		if err != nil {
			t.Fatal(err)
		}

		create := extCompatSet(types.VirtualMachineExtensionCompatibilityConstraintTypePOOL)
		task, err := folder.CreateVM(ctx, types.VirtualMachineConfigSpec{
			Name:                             "extcompat",
			Files:                            &types.VirtualMachineFileInfo{VmPathName: "[LocalDS_0]"},
			ExtensionCompatibilityConstraint: create,
		}, pool, nil)
		if err != nil {
			t.Fatal(err)
		}
		info, err := task.WaitForResult(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		vm := object.NewVirtualMachine(c, info.Result.(types.ManagedObjectReference))

		if got := readExtCompat(ctx, t, vm); !reflect.DeepEqual(got, create) {
			t.Fatalf("after create: got %#v, want %#v", got, create)
		}

		replace := extCompatSet(
			types.VirtualMachineExtensionCompatibilityConstraintTypeFOLDER,
			types.VirtualMachineExtensionCompatibilityConstraintTypeSERVICE,
		)
		undefined := extCompatSet(types.VirtualMachineExtensionCompatibilityConstraintType("ENOENT"))

		tests := []struct {
			name string
			spec *types.VirtualMachineExtensionCompatibilityConstraintSet
			fail bool
			want *types.VirtualMachineExtensionCompatibilityConstraintSet
		}{
			{"replace", replace, false, replace},
			{"unset keeps", nil, false, replace},
			{"undefined type rejected", undefined, true, replace},
			{"empty clears", &types.VirtualMachineExtensionCompatibilityConstraintSet{}, false, nil},
		}

		for _, test := range tests {
			task, err := vm.Reconfigure(ctx, types.VirtualMachineConfigSpec{ExtensionCompatibilityConstraint: test.spec})
			if err != nil {
				t.Fatal(err)
			}
			err = task.Wait(ctx)
			if test.fail != (err != nil) {
				t.Errorf("%s: fail=%t, err=%v", test.name, test.fail, err)
			}
			if got := readExtCompat(ctx, t, vm); !reflect.DeepEqual(got, test.want) {
				t.Errorf("%s: got %#v, want %#v", test.name, got, test.want)
			}
		}
	})
}

// configSpecValue gives the fields of VirtualMachineConfigSpec that need a
// specific value to be valid or to survive apply unchanged.
var configSpecValue = map[string]any{
	"GuestId":                          "otherGuest64",
	"Version":                          "vmx-21",
	"Firmware":                         string(types.GuestOsDescriptorFirmwareTypeEfi),
	"ManagedBy":                        &types.ManagedByInfo{ExtensionKey: "com.example", Type: "test"},
	"ExtensionCompatibilityConstraint": extCompatSet(types.VirtualMachineExtensionCompatibilityConstraintTypePOOL),
}

// testConfigSpecValue returns a non-zero value of field f for a reconfigure.
func testConfigSpecValue(t *testing.T, f reflect.StructField) reflect.Value {
	if v, ok := configSpecValue[f.Name]; ok {
		return reflect.ValueOf(v)
	}
	v := reflect.New(f.Type).Elem()
	switch f.Type.Kind() {
	case reflect.String:
		v.SetString("test")
	case reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(1)
	case reflect.Pointer:
		v.Set(reflect.New(f.Type.Elem()))
		if e := v.Elem(); e.Kind() == reflect.Bool {
			e.SetBool(true)
		}
	case reflect.Slice:
		v.Set(reflect.MakeSlice(f.Type, 1, 1))
		if e := v.Index(0); e.Kind() == reflect.Int64 {
			e.SetInt(1)
		}
	default:
		t.Fatalf("%s: no test value for %s; add one to configSpecValue", f.Name, f.Type)
	}
	return v
}

// TestReconfigVmAppliesConfigSpec reconfigures each VirtualMachineConfigSpec
// field that VirtualMachineConfigInfo or VirtualHardware shares by name and
// type, and reads it back. A field the simulator drops fails here unless
// configSpecIgnored or configSpecAppliedBy declares it.
func TestReconfigVmAppliesConfigSpec(t *testing.T) {
	Test(func(ctx context.Context, c *vim25.Client) {
		finder := find.NewFinder(c)
		vm, err := finder.VirtualMachine(ctx, "DC0_H0_VM0")
		if err != nil {
			t.Fatal(err)
		}

		spec := reflect.TypeFor[types.VirtualMachineConfigSpec]()
		info := reflect.TypeFor[types.VirtualMachineConfigInfo]()
		hardware := reflect.TypeFor[types.VirtualHardware]()
		for i := range spec.NumField() {
			f := spec.Field(i)
			if f.Anonymous {
				continue
			}
			if _, ok := configSpecIgnored[f.Name]; ok {
				continue
			}
			if _, ok := configSpecAppliedBy[f.Name]; ok {
				continue
			}
			read := func(c *types.VirtualMachineConfigInfo) reflect.Value {
				return reflect.ValueOf(c).Elem().FieldByName(f.Name)
			}
			if g, ok := info.FieldByName(f.Name); !ok || g.Type != f.Type {
				if g, ok := hardware.FieldByName(f.Name); !ok || g.Type != f.Type {
					continue
				}
				read = func(c *types.VirtualMachineConfigInfo) reflect.Value {
					return reflect.ValueOf(&c.Hardware).Elem().FieldByName(f.Name)
				}
			}

			t.Run(f.Name, func(t *testing.T) {
				want := testConfigSpecValue(t, f)
				var cs types.VirtualMachineConfigSpec
				reflect.ValueOf(&cs).Elem().FieldByIndex(f.Index).Set(want)

				task, err := vm.Reconfigure(ctx, cs)
				if err != nil {
					t.Fatal(err)
				}
				if err := task.Wait(ctx); err != nil {
					t.Fatal(err)
				}

				var mvm mo.VirtualMachine
				if err := vm.Properties(ctx, vm.Reference(), []string{"config"}, &mvm); err != nil {
					t.Fatal(err)
				}
				if got := read(mvm.Config); !reflect.DeepEqual(got.Interface(), want.Interface()) {
					t.Errorf("config.%s = %#v after reconfigure with %#v", f.Name, got.Interface(), want.Interface())
				}
			})
		}
	})
}

// TestReconfigVmVAppConfigRemoved checks that VAppConfigRemoved true removes
// the vApp configuration and false leaves it.
func TestReconfigVmVAppConfigRemoved(t *testing.T) {
	Test(func(ctx context.Context, c *vim25.Client) {
		vm, err := find.NewFinder(c).VirtualMachine(ctx, "DC0_H0_VM0")
		if err != nil {
			t.Fatal(err)
		}

		reconfigure := func(spec types.VirtualMachineConfigSpec) types.BaseVmConfigInfo {
			t.Helper()
			task, err := vm.Reconfigure(ctx, spec)
			if err != nil {
				t.Fatal(err)
			}
			if err := task.Wait(ctx); err != nil {
				t.Fatal(err)
			}
			var mvm mo.VirtualMachine
			if err := vm.Properties(ctx, vm.Reference(), []string{"config.vAppConfig"}, &mvm); err != nil {
				t.Fatal(err)
			}
			if mvm.Config == nil {
				return nil
			}
			return mvm.Config.VAppConfig
		}

		add := types.VirtualMachineConfigSpec{VAppConfig: &types.VmConfigSpec{
			Property: []types.VAppPropertySpec{{
				ArrayUpdateSpec: types.ArrayUpdateSpec{Operation: types.ArrayUpdateOperationAdd},
				Info:            &types.VAppPropertyInfo{Key: 1, Id: "user-data", Value: "x"},
			}},
		}}
		if got := reconfigure(add); got == nil || len(got.GetVmConfigInfo().Property) != 1 {
			t.Fatalf("after add: vAppConfig = %#v", got)
		}
		if got := reconfigure(types.VirtualMachineConfigSpec{VAppConfigRemoved: types.NewBool(false)}); got == nil {
			t.Fatal("VAppConfigRemoved false removed the vApp configuration")
		}
		if got := reconfigure(types.VirtualMachineConfigSpec{VAppConfigRemoved: types.NewBool(true)}); got != nil {
			t.Fatalf("VAppConfigRemoved true left vAppConfig = %#v", got)
		}
	})
}

// TestCreateVmEncryptsWithGivenKey checks that a CreateVM spec that encrypts
// with a named key stores that key as config.keyId.
func TestCreateVmEncryptsWithGivenKey(t *testing.T) {
	Test(func(ctx context.Context, c *vim25.Client) {
		finder := find.NewFinder(c)
		pool, err := finder.ResourcePool(ctx, "DC0_C0/Resources")
		if err != nil {
			t.Fatal(err)
		}
		folder, err := finder.DefaultFolder(ctx)
		if err != nil {
			t.Fatal(err)
		}

		want := types.CryptoKeyId{KeyId: "key-1", ProviderId: &types.KeyProviderId{Id: "provider-1"}}
		task, err := folder.CreateVM(ctx, types.VirtualMachineConfigSpec{
			Name:   "encrypted",
			Files:  &types.VirtualMachineFileInfo{VmPathName: "[LocalDS_0]"},
			Crypto: &types.CryptoSpecEncrypt{CryptoKeyId: want},
		}, pool, nil)
		if err != nil {
			t.Fatal(err)
		}
		info, err := task.WaitForResult(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}

		var mvm mo.VirtualMachine
		vm := object.NewVirtualMachine(c, info.Result.(types.ManagedObjectReference))
		if err := vm.Properties(ctx, vm.Reference(), []string{"config.keyId"}, &mvm); err != nil {
			t.Fatal(err)
		}
		if got := mvm.Config.KeyId; got == nil || !reflect.DeepEqual(*got, want) {
			t.Fatalf("config.keyId = %#v, want %#v", got, want)
		}
	})
}

// TestReconfigVmConfigSpecHandlers reconfigures, in order, each handler field
// that TestReconfigVmAppliesConfigSpec cannot read back by name, and checks
// the configuration it leaves.
func TestReconfigVmConfigSpecHandlers(t *testing.T) {
	steps := []struct {
		field string
		spec  types.VirtualMachineConfigSpec
		check func(c *types.VirtualMachineConfigInfo) bool
	}{
		{"Files", types.VirtualMachineConfigSpec{Files: &types.VirtualMachineFileInfo{LogDirectory: "[LocalDS_0] logs"}},
			func(c *types.VirtualMachineConfigInfo) bool {
				return c.Files.LogDirectory == "[LocalDS_0] logs" && c.Files.VmPathName != ""
			}},
		{"Flags", types.VirtualMachineConfigSpec{Flags: &types.VirtualMachineFlagInfo{EnableLogging: types.NewBool(true)}},
			func(c *types.VirtualMachineConfigInfo) bool { return isTrue(c.Flags.EnableLogging) }},
		{"PowerOpInfo", types.VirtualMachineConfigSpec{PowerOpInfo: &types.VirtualMachineDefaultPowerOpInfo{PowerOffType: "soft"}},
			func(c *types.VirtualMachineConfigInfo) bool { return c.DefaultPowerOps.PowerOffType == "soft" }},
		{"NumCPUs", types.VirtualMachineConfigSpec{NumCPUs: 4},
			func(c *types.VirtualMachineConfigInfo) bool { return c.Hardware.NumCPU == 4 }},
		{"MemoryMB", types.VirtualMachineConfigSpec{MemoryMB: 64},
			func(c *types.VirtualMachineConfigInfo) bool { return c.Hardware.MemoryMB == 64 }},
		{"VirtualNuma", types.VirtualMachineConfigSpec{VirtualNuma: &types.VirtualMachineVirtualNuma{
			CoresPerNumaNode: types.NewInt32(2), ExposeVnumaOnCpuHotadd: types.NewBool(true)}},
			func(c *types.VirtualMachineConfigInfo) bool {
				n := c.NumaInfo
				return n != nil && n.CoresPerNumaNode != nil && *n.CoresPerNumaNode == 2 &&
					isFalse(n.AutoCoresPerNumaNode) && isTrue(n.VnumaOnCpuHotaddExposed)
			}},
		{"VirtualNuma", types.VirtualMachineConfigSpec{VirtualNuma: &types.VirtualMachineVirtualNuma{CoresPerNumaNode: types.NewInt32(0)}},
			func(c *types.VirtualMachineConfigInfo) bool {
				n := c.NumaInfo
				return n.CoresPerNumaNode == nil && isTrue(n.AutoCoresPerNumaNode) && isTrue(n.VnumaOnCpuHotaddExposed)
			}},
		{"NpivWorldWideNameOp", types.VirtualMachineConfigSpec{
			NpivWorldWideNameOp: string(types.VirtualMachineConfigSpecNpivWwnOpGenerate), NpivDesiredNodeWwns: 2, NpivDesiredPortWwns: 3},
			func(c *types.VirtualMachineConfigInfo) bool {
				return len(c.NpivNodeWorldWideName) == 2 && len(c.NpivPortWorldWideName) == 3
			}},
		{"NpivWorldWideNameOp", types.VirtualMachineConfigSpec{
			NpivWorldWideNameOp: string(types.VirtualMachineConfigSpecNpivWwnOpExtend), NpivDesiredNodeWwns: 4, NpivDesiredPortWwns: 3},
			func(c *types.VirtualMachineConfigInfo) bool {
				return len(c.NpivNodeWorldWideName) == 4 && len(c.NpivPortWorldWideName) == 3
			}},
		{"NpivWorldWideNameOp", types.VirtualMachineConfigSpec{NpivWorldWideNameOp: string(types.VirtualMachineConfigSpecNpivWwnOpRemove)},
			func(c *types.VirtualMachineConfigInfo) bool {
				return c.NpivNodeWorldWideName == nil && c.NpivPortWorldWideName == nil
			}},
	}

	// Every handler is exercised here or read back by name.
	covered := map[string]bool{}
	for _, s := range steps {
		covered[s.field] = true
	}
	spec := reflect.TypeFor[types.VirtualMachineConfigSpec]()
	info := reflect.TypeFor[types.VirtualMachineConfigInfo]()
	for _, h := range configSpecHandlers {
		f, _ := spec.FieldByName(h.field)
		if g, ok := info.FieldByName(h.field); ok && g.Type == f.Type {
			continue
		}
		if !covered[h.field] {
			t.Errorf("handler %s has no step", h.field)
		}
	}

	Test(func(ctx context.Context, c *vim25.Client) {
		vm, err := find.NewFinder(c).VirtualMachine(ctx, "DC0_H0_VM0")
		if err != nil {
			t.Fatal(err)
		}
		for i, s := range steps {
			task, err := vm.Reconfigure(ctx, s.spec)
			if err != nil {
				t.Fatal(err)
			}
			if err := task.Wait(ctx); err != nil {
				t.Fatalf("step %d (%s): %s", i, s.field, err)
			}
			var mvm mo.VirtualMachine
			if err := vm.Properties(ctx, vm.Reference(), []string{"config"}, &mvm); err != nil {
				t.Fatal(err)
			}
			if !s.check(mvm.Config) {
				t.Errorf("step %d (%s): unexpected config after %#v", i, s.field, s.spec)
			}
		}
	})
}

// TestConfigSpecFieldsClassified checks that the simulator classifies each
// VirtualMachineConfigSpec field exactly once, as copied, handled, applied
// elsewhere or ignored with a reason, and that each table names a real field.
func TestConfigSpecFieldsClassified(t *testing.T) {
	spec := reflect.TypeFor[types.VirtualMachineConfigSpec]()

	classes := map[string][]string{}
	for _, c := range configSpecCopies {
		classes[spec.Field(c.src).Name] = append(classes[spec.Field(c.src).Name], "copy")
	}
	for _, h := range configSpecHandlers {
		classes[h.field] = append(classes[h.field], "configSpecHandlers")
	}
	for name := range configSpecAppliedBy {
		classes[name] = append(classes[name], "configSpecAppliedBy")
	}
	for name, reason := range configSpecIgnored {
		classes[name] = append(classes[name], "configSpecIgnored")
		if reason == "" {
			t.Errorf("configSpecIgnored[%s] gives no reason", name)
		}
	}

	for name := range classes {
		if f, ok := spec.FieldByName(name); !ok || f.Anonymous {
			t.Errorf("%s is classified but is not a ConfigSpec field", name)
		}
	}
	for i := range spec.NumField() {
		f := spec.Field(i)
		if f.Anonymous {
			continue
		}
		if c := classes[f.Name]; len(c) != 1 {
			t.Errorf("ConfigSpec.%s is classified %d times %v; classify it exactly once", f.Name, len(c), c)
		}
	}
}

// TestConfigSpecUnclassifiedFieldFails plants a field that is neither applied
// nor ignored, by dropping it from the registry's ignored table, and checks
// that CreateVM and ReconfigVM fail naming it, and that the same spec passes
// while the field is declared ignored.
func TestConfigSpecUnclassifiedFieldFails(t *testing.T) {
	const field, prop = "CpuFeatureMask", "configSpec.cpuFeatureMask"
	planted := types.VirtualMachineConfigSpec{
		CpuFeatureMask: []types.VirtualMachineCpuIdInfoSpec{{
			ArrayUpdateSpec: types.ArrayUpdateSpec{Operation: types.ArrayUpdateOperationAdd},
			Info:            &types.HostCpuIdInfo{Level: 1},
		}},
	}

	run := func(t *testing.T, ignored map[string]string, wantFail bool) {
		m := VPX()
		if err := m.Create(); err != nil {
			t.Fatal(err)
		}
		m.Map().configSpecIgnored = ignored

		Test(func(ctx context.Context, c *vim25.Client) {
			finder := find.NewFinder(c)
			vm, err := finder.VirtualMachine(ctx, "DC0_H0_VM0")
			if err != nil {
				t.Fatal(err)
			}
			pool, err := finder.ResourcePool(ctx, "DC0_C0/Resources")
			if err != nil {
				t.Fatal(err)
			}
			folder, err := finder.DefaultFolder(ctx)
			if err != nil {
				t.Fatal(err)
			}

			check := func(op string, task *object.Task, err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
				err = task.Wait(ctx)
				if !wantFail {
					if err != nil {
						t.Errorf("%s: %s", op, err)
					}
					return
				}
				var flt *types.InvalidArgument
				if _, ok := fault.As(err, &flt); !ok || flt.InvalidProperty != prop {
					t.Errorf("%s: err = %v, want InvalidArgument on %s", op, err, prop)
				}
				if err != nil && !strings.Contains(err.Error(), prop) {
					t.Errorf("%s: message %q does not name %s", op, err.Error(), prop)
				}
			}

			task, err := vm.Reconfigure(ctx, planted)
			check("ReconfigVM", task, err)

			create := planted
			create.Name = "planted"
			create.Files = &types.VirtualMachineFileInfo{VmPathName: "[LocalDS_0]"}
			task, err = folder.CreateVM(ctx, create, pool, nil)
			check("CreateVM", task, err)

			if _, err := finder.VirtualMachine(ctx, "planted"); wantFail == (err == nil) {
				t.Errorf("CreateVM: planted VM exists = %t", err == nil)
			}
		}, m)
	}

	unclassified := maps.Clone(configSpecIgnored)
	delete(unclassified, field)
	t.Run("unclassified", func(t *testing.T) { run(t, unclassified, true) })
	t.Run("ignored", func(t *testing.T) { run(t, nil, false) })
}

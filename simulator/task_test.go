// © Broadcom. All Rights Reserved.
// The term "Broadcom" refers to Broadcom Inc. and/or its subsidiaries.
// SPDX-License-Identifier: Apache-2.0

package simulator

import (
	"testing"

	"github.com/vmware/govmomi/vim25/mo"
	"github.com/vmware/govmomi/vim25/types"
)

type addWaterTask struct {
	*mo.Folder

	fault types.BaseMethodFault
}

func (a *addWaterTask) Run(task *Task) (types.AnyType, types.BaseMethodFault) {
	return nil, a.fault
}

func TestNewTask(t *testing.T) {
	ctx := NewContext()
	f := &mo.Folder{}
	ctx.Map.NewEntity(f)

	add := &addWaterTask{f, nil}
	task := NewTask(add)
	info := &task.Info

	if info.Name != "AddWater_Task" {
		t.Errorf("name=%s", info.Name)
	}

	if info.DescriptionId != "Folder.addWater" {
		t.Errorf("descriptionId=%s", info.DescriptionId)
	}

	task.RunBlocking(ctx)

	if info.State != types.TaskInfoStateSuccess {
		t.Fail()
	}

	add.fault = &types.ManagedObjectNotFound{}

	task.Run(ctx)
	task.Wait()

	if info.State != types.TaskInfoStateError {
		t.Fail()
	}

	if info.Key == "" {
		t.Error("empty info.key")
	}

	if info.Task.Type == "" {
		t.Error("empty info.task.type")
	}
}

func TestTaskFaultMessage(t *testing.T) {
	msg := func(m ...string) types.BaseMethodFault {
		f := new(types.InvalidArgument)
		for _, s := range m {
			f.FaultMessage = append(f.FaultMessage, types.LocalizableMessage{Key: "k", Message: s})
		}
		return f
	}

	tests := []struct {
		fault types.BaseMethodFault
		want  string
	}{
		{msg(), "*types.InvalidArgument"},
		{msg(""), "*types.InvalidArgument"},
		{msg("a"), "a"},
		{msg("a", "", "b"), "a b"},
	}
	for _, test := range tests {
		if got := taskFaultMessage(test.fault); got != test.want {
			t.Errorf("taskFaultMessage(%#v) = %q, want %q", test.fault, got, test.want)
		}
	}
}

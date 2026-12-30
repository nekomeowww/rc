//go:build !windows

/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

	http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/
package hotmountctrl

import (
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/rcnode/nodestate"
)

// testOtherClaim is a claim other than testClaim.
const testOtherClaim = "claim-2"

func TestPlanKeep(t *testing.T) {
	t.Parallel()

	visibleKey := nodestate.AttachmentKey(hotmount.RoleWorkspace, testMountPath)
	want := &wantedAttachment{Role: hotmount.RoleWorkspace, Rel: testMountPath, ClaimName: testClaim}

	recorded := func(state nodestate.AttachmentState, claim string) *nodestate.Attachment {
		return &nodestate.Attachment{Role: hotmount.RoleWorkspace, Rel: testMountPath, ClaimName: claim, State: state}
	}

	cases := []struct {
		name     string
		recorded map[string]*nodestate.Attachment
		action   keepAction
	}{
		{
			name:   "attaches when nothing is recorded",
			action: attachNew,
		},
		{
			name:     "keeps an attached mount of the same claim",
			recorded: map[string]*nodestate.Attachment{visibleKey: recorded(nodestate.StateAttached, testClaim)},
			action:   keepAttached,
		},
		{
			name:     "resumes an attach a restart interrupted",
			recorded: map[string]*nodestate.Attachment{visibleKey: recorded(nodestate.StateAttaching, testClaim)},
			action:   resumeAttaching,
		},
		{
			name:     "waits for a mount of another claim at the same path",
			recorded: map[string]*nodestate.Attachment{visibleKey: recorded(nodestate.StateAttached, testOtherClaim)},
			action:   waitForRelease,
		},
		{
			name:     "waits for a detaching mount of the same claim",
			recorded: map[string]*nodestate.Attachment{visibleKey: recorded(nodestate.StateDetached, testClaim)},
			action:   waitForRelease,
		},
		{
			name: "waits for a mount around the mount point",
			recorded: map[string]*nodestate.Attachment{
				nodestate.AttachmentKey(hotmount.RoleWorkspace, testMountPath+"/inner"): {Role: hotmount.RoleWorkspace, Rel: testMountPath + "/inner", ClaimName: testOtherClaim},
			},
			action: waitForRelease,
		},
		{
			name: "ignores a mount at the same path of the other bus",
			recorded: map[string]*nodestate.Attachment{
				nodestate.AttachmentKey(hotmount.RoleRoots, testMountPath+"/inner"): {Role: hotmount.RoleRoots, Rel: testMountPath + "/inner", ClaimName: testOtherClaim},
			},
			action: attachNew,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			record := nodestate.NewPodRecord(testPodUID, testNamespace, testPodName)
			maps.Copy(record.Attachments, tc.recorded)

			step := planKeep(record, visibleKey, want)
			assert.Equal(t, tc.action, step.action)

			if tc.action == waitForRelease {
				assert.NotNil(t, step.blocking, "a wait names what it waits for")
			}
		})
	}
}

func TestDetachKeys(t *testing.T) {
	t.Parallel()

	keyA := nodestate.AttachmentKey(hotmount.RoleWorkspace, "a")
	keyB := nodestate.AttachmentKey(hotmount.RoleWorkspace, "b")
	keyC := nodestate.AttachmentKey(hotmount.RoleWorkspace, "c")
	keyD := nodestate.AttachmentKey(hotmount.RoleWorkspace, "d")

	record := nodestate.NewPodRecord(testPodUID, testNamespace, testPodName)
	record.Attachments[keyA] = &nodestate.Attachment{Role: hotmount.RoleWorkspace, Rel: "a", ClaimName: testClaim, State: nodestate.StateAttached}
	record.Attachments[keyB] = &nodestate.Attachment{Role: hotmount.RoleWorkspace, Rel: "b", ClaimName: testClaim, State: nodestate.StateDetached}
	record.Attachments[keyC] = &nodestate.Attachment{Role: hotmount.RoleWorkspace, Rel: "c", ClaimName: testClaim, State: nodestate.StateAttached}
	record.Attachments[keyD] = &nodestate.Attachment{Role: hotmount.RoleWorkspace, Rel: "d", ClaimName: testClaim, State: nodestate.StateAttached}

	wanted := map[string]wantedAttachment{
		keyA: {Attachment: nodestate.Attachment{Role: hotmount.RoleWorkspace, Rel: "a", ClaimName: testClaim}},
		keyB: {Attachment: nodestate.Attachment{Role: hotmount.RoleWorkspace, Rel: "b", ClaimName: testClaim}},
		keyC: {Attachment: nodestate.Attachment{Role: hotmount.RoleWorkspace, Rel: "c", ClaimName: testOtherClaim}},
	}

	assert.Equal(t, []string{keyB, keyC, keyD}, detachKeys(record, wanted),
		"a detaching mount finishes, a changed claim and an unwanted mount are detached, in order")
}

func TestKeepOrder(t *testing.T) {
	t.Parallel()

	keyA := nodestate.AttachmentKey(hotmount.RoleWorkspace, "a")
	keyB := nodestate.AttachmentKey(hotmount.RoleWorkspace, "b")

	wanted := map[string]wantedAttachment{
		keyB:       {Attachment: nodestate.Attachment{Role: hotmount.RoleWorkspace}},
		"roots:wt": {Attachment: nodestate.Attachment{Role: hotmount.RoleRoots}},
		keyA:       {Attachment: nodestate.Attachment{Role: hotmount.RoleWorkspace}},
	}

	visible, roots := keepOrder(wanted)
	assert.Equal(t, []string{keyA, keyB}, visible)
	assert.Equal(t, []string{"roots:wt"}, roots)
}

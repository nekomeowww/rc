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

package k8stest

import (
	"context"
	"sync/atomic"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const statusSubResource = "status"

// CallCounts is an immutable snapshot of Kubernetes client operations recorded
// by a CallCounter.
type CallCounts struct {
	Gets                   int64
	Lists                  int64
	Creates                int64
	Updates                int64
	Patches                int64
	Deletes                int64
	StatusUpdates          int64
	StatusPatches          int64
	OtherSubResourceWrites int64
}

// Reads returns the total number of Get and List calls.
func (c CallCounts) Reads() int64 {
	return c.Gets + c.Lists
}

// ObjectWrites returns the total number of main-resource mutating calls.
func (c CallCounts) ObjectWrites() int64 {
	return c.Creates + c.Updates + c.Patches + c.Deletes
}

// StatusWrites returns the total number of status subresource Update and Patch
// calls.
func (c CallCounts) StatusWrites() int64 {
	return c.StatusUpdates + c.StatusPatches
}

// CallCounter wraps controller-runtime clients with an interceptor that counts
// reads, main-resource writes, and status subresource writes so unit tests can
// enforce reconcile QPS and single-flush budgets.
type CallCounter struct {
	gets                   atomic.Int64
	lists                  atomic.Int64
	creates                atomic.Int64
	updates                atomic.Int64
	patches                atomic.Int64
	deletes                atomic.Int64
	statusUpdates          atomic.Int64
	statusPatches          atomic.Int64
	otherSubResourceWrites atomic.Int64
}

// NewCallCounter creates a zeroed CallCounter.
func NewCallCounter() *CallCounter {
	return new(CallCounter)
}

// Wrap returns a client.WithWatch that records every operation forwarded to base.
func (c *CallCounter) Wrap(base client.WithWatch) client.WithWatch {
	return interceptor.NewClient(base, interceptor.Funcs{
		Get: func(ctx context.Context, cli client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			c.gets.Add(1)
			return cli.Get(ctx, key, obj, opts...)
		},
		List: func(ctx context.Context, cli client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			c.lists.Add(1)
			return cli.List(ctx, list, opts...)
		},
		Create: func(ctx context.Context, cli client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			c.creates.Add(1)
			return cli.Create(ctx, obj, opts...)
		},
		Update: func(ctx context.Context, cli client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			c.updates.Add(1)
			return cli.Update(ctx, obj, opts...)
		},
		Patch: func(ctx context.Context, cli client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			c.patches.Add(1)
			return cli.Patch(ctx, obj, patch, opts...)
		},
		Delete: func(ctx context.Context, cli client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			c.deletes.Add(1)
			return cli.Delete(ctx, obj, opts...)
		},
		SubResourceCreate: func(ctx context.Context, cli client.Client, subResourceName string, obj client.Object, subResource client.Object, opts ...client.SubResourceCreateOption) error {
			c.otherSubResourceWrites.Add(1)
			return cli.SubResource(subResourceName).Create(ctx, obj, subResource, opts...)
		},
		SubResourceUpdate: func(ctx context.Context, cli client.Client, subResourceName string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			if subResourceName == statusSubResource {
				c.statusUpdates.Add(1)
			} else {
				c.otherSubResourceWrites.Add(1)
			}

			return cli.SubResource(subResourceName).Update(ctx, obj, opts...)
		},
		SubResourcePatch: func(ctx context.Context, cli client.Client, subResourceName string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
			if subResourceName == statusSubResource {
				c.statusPatches.Add(1)
			} else {
				c.otherSubResourceWrites.Add(1)
			}

			return cli.SubResource(subResourceName).Patch(ctx, obj, patch, opts...)
		},
	})
}

// Reset clears every recorded counter back to zero.
func (c *CallCounter) Reset() {
	c.gets.Store(0)
	c.lists.Store(0)
	c.creates.Store(0)
	c.updates.Store(0)
	c.patches.Store(0)
	c.deletes.Store(0)
	c.statusUpdates.Store(0)
	c.statusPatches.Store(0)
	c.otherSubResourceWrites.Store(0)
}

// Snapshot returns the counts recorded since creation or the last Reset.
func (c *CallCounter) Snapshot() CallCounts {
	return CallCounts{
		Gets:                   c.gets.Load(),
		Lists:                  c.lists.Load(),
		Creates:                c.creates.Load(),
		Updates:                c.updates.Load(),
		Patches:                c.patches.Load(),
		Deletes:                c.deletes.Load(),
		StatusUpdates:          c.statusUpdates.Load(),
		StatusPatches:          c.statusPatches.Load(),
		OtherSubResourceWrites: c.otherSubResourceWrites.Load(),
	}
}

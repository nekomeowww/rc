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

package reconcilex

import (
	"context"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Await returns nil when ready is true, or a RequeueAfter control error when
// the reconcile step must wait for an external condition to converge.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use an Unhealthy Observation and a watch.
func Await(ready bool, after time.Duration) error {
	if ready {
		return nil
	}

	return RequeueAfter(after)
}

// AwaitUntil returns nil once now has reached or passed deadline, or a
// RequeueAfter control error for the remaining duration.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use Pass.RequeueAt.
func AwaitUntil(deadline, now time.Time) error {
	if remaining := deadline.Sub(now); remaining > 0 {
		return RequeueAfter(remaining)
	}

	return nil
}

// AwaitCondition updates cond inside conditions and returns a RequeueAfter
// control error so the Runner flushes the updated condition and retries after
// the given duration.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use a Phase that owns the condition.
func AwaitCondition(conditions *[]metav1.Condition, cond metav1.Condition, after time.Duration) error {
	meta.SetStatusCondition(conditions, cond)

	return RequeueAfter(after)
}

// awaitDeleted ensures obj is deleted and returns nil only once it is no
// longer found. While deletion is in flight it returns RequeueAfter(after).
func (k *Kube) awaitDeleted(ctx context.Context, key client.ObjectKey, obj client.Object, after time.Duration, opts ...client.DeleteOption) error {
	err := k.getCached(ctx, key, obj)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}

		return err
	}

	if obj.GetDeletionTimestamp().IsZero() {
		_, err = k.DeleteIfExists(ctx, obj, opts...)
		if err != nil {
			return err
		}
	}

	return RequeueAfter(after)
}

// AwaitDeletedOne ensures the object of type T at key is deleted and returns
// nil only once it is no longer found. While deletion is in flight it returns
// RequeueAfter(after).
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use Pass.Delete and an Observe step that reads Pass.Get.
func (k *Kube) AwaitDeletedOne[T client.Object](
	ctx context.Context,
	key client.ObjectKey,
	after time.Duration,
	opts ...client.DeleteOption,
) error {
	return k.awaitDeleted(ctx, key, newObject[T](), after, opts...)
}

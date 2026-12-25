//go:build integration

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

package workspaces_test

import (
	"context"
	"net/http"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// The cache in this suite filters Events as cmd/rc-manager does, so this
// scenario proves the API server applies the selector: the cache holds the
// Warning Events about PVCs and nothing else.
var _ = Describe("Manager cache with a field-filtered Event cache", Ordered, func() {
	var (
		namespace string
		recorder  *requestRecorder
		eventsIn  cache.Cache
	)

	newEvent := func(name, eventType, kind string) *corev1.Event {
		return &corev1.Event{
			Name:      name,
			Namespace: namespace,
			InvolvedObject: corev1.ObjectReference{
				Kind:      kind,
				Namespace: namespace,
				Name:      "subject",
			},
			Type:    eventType,
			Reason:  "Example",
			Message: "example message",
			Source:  corev1.EventSource{Component: "example"},
		}
	}

	BeforeAll(func() {
		cacheScheme := runtime.NewScheme()
		Expect(clientgoscheme.AddToScheme(cacheScheme)).To(Succeed())

		ns := &corev1.Namespace{GenerateName: "event-cache-"}
		Expect(k8sClient.Create(ctx, ns)).To(Succeed())
		namespace = ns.Name
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, ns)).To(Succeed()) })

		Expect(k8sClient.Create(ctx, newEvent("normal-claim", corev1.EventTypeNormal, "PersistentVolumeClaim"))).To(Succeed())
		Expect(k8sClient.Create(ctx, newEvent("warning-pod", corev1.EventTypeWarning, "Pod"))).To(Succeed())
		Expect(k8sClient.Create(ctx, newEvent("warning-claim", corev1.EventTypeWarning, "PersistentVolumeClaim"))).To(Succeed())

		recorder = newRequestRecorder("events")
		cacheCfg := rest.CopyConfig(cfg)
		cacheCfg.WrapTransport = recorder.wrap

		var err error

		eventsIn, err = cache.New(cacheCfg, cache.Options{
			Scheme:            cacheScheme,
			DefaultNamespaces: map[string]cache.Config{namespace: {}},
			ByObject: map[client.Object]cache.ByObject{
				&corev1.Event{}: {Field: volumeclaim.WarningEventCacheSelector()},
			},
		})
		Expect(err).NotTo(HaveOccurred())

		cacheCtx, stopCache := context.WithCancel(ctx)
		cacheDone := make(chan error, 1)

		go func() {
			cacheDone <- eventsIn.Start(cacheCtx)
		}()

		DeferCleanup(func() {
			stopCache()
			Eventually(cacheDone, 10*time.Second).Should(Receive(BeNil()))
		})
	})

	It("caches only the Warning Events about PVCs", func() {
		cachedNames := func(g Gomega) []string {
			events := new(corev1.EventList)
			g.Expect(eventsIn.List(ctx, events, client.InNamespace(namespace))).To(Succeed())

			names := make([]string, 0, len(events.Items))
			for _, ev := range events.Items {
				names = append(names, ev.Name)
			}

			return names
		}

		Eventually(cachedNames, 10*time.Second, 100*time.Millisecond).Should(ConsistOf("warning-claim"))
		Consistently(cachedNames, 2*time.Second, 200*time.Millisecond).Should(ConsistOf("warning-claim"))

		requests := recorder.recorded()
		Expect(requests).NotTo(BeEmpty(), "the cache lists and watches Events")

		for _, req := range requests {
			if strings.HasSuffix(req.URL.Path, "/events") && req.Method == http.MethodGet {
				Expect(req.URL.Query().Get("fieldSelector")).To(
					Equal(volumeclaim.WarningEventCacheSelector().String()),
					"every Event list and watch selects by the field selector: %s", req.URL,
				)
			}
		}
	})
})

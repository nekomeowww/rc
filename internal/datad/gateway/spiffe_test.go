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

package gateway

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/execd"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
)

const (
	testNamespace     = "team-a"
	testWorkspaceName = "dev-1"
)

func TestGatewaySPIFFEMTLSProxyAndPeerVerification(t *testing.T) {
	t.Parallel()

	td := spiffeid.RequireTrustDomainFromString("cluster.example.com")
	ca := providerspiffe.NewTestCA(t, td)

	gwID := spiffeid.RequireFromString("spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway")
	wsID, err := providerspiffe.WorkspaceID(td, testNamespace, testWorkspaceName)
	require.NoError(t, err)
	wrongWsID, err := providerspiffe.WorkspaceID(td, testNamespace, "dev-impostor")
	require.NoError(t, err)

	gwSrc := ca.CreateX509Source(t, gwID)
	wsSrc := ca.CreateX509Source(t, wsID)
	wrongWsSrc := ca.CreateX509Source(t, wrongWsID)

	startUpstream := func(src providerspiffe.X509Source) string {
		ln, listenErr := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, listenErr)

		tlsLn := tls.NewListener(ln, providerspiffe.MTLSServerConfig(src, gwID, nil))
		protocols := new(http.Protocols)
		protocols.SetHTTP1(true)
		protocols.SetHTTP2(true)

		srv := &http.Server{
			Protocols: protocols,
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("ok:" + r.URL.Path))
			}),
		}

		go func() { _ = srv.Serve(tlsLn) }()

		t.Cleanup(func() { _ = srv.Close() })

		return ln.Addr().String()
	}

	validAddr := startUpstream(wsSrc)
	impostorAddr := startUpstream(wrongWsSrc)

	const accessToken = "0123456789abcdef0123456789abcdef"

	resolver := staticResolver(map[string]Target{
		"team-a/dev-1": {
			Namespace:   testNamespace,
			Name:        testWorkspaceName,
			Ready:       true,
			Address:     validAddr,
			SPIFFEID:    wsID,
			AccessToken: accessToken,
		},
		"team-a/dev-spoofed": {
			Namespace:   testNamespace,
			Name:        "dev-spoofed",
			Ready:       true,
			Address:     impostorAddr,
			SPIFFEID:    wsID, // Gateway expects dev-1, but upstream presents dev-impostor!
			AccessToken: accessToken,
		},
	})

	gw := NewServer(resolver, gwSrc)

	t.Run("valid SPIFFE mTLS request succeeds", func(t *testing.T) {
		t.Parallel()

		req := httptest.NewRequest(http.MethodGet, "/namespaces/team-a/workspaces/dev-1/health", nil)
		rec := httptest.NewRecorder()
		gw.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		body, readErr := io.ReadAll(rec.Body)
		require.NoError(t, readErr)
		require.Equal(t, "ok:/health", string(body))
	})

	t.Run("mismatched server SPIFFE ID is rejected with 502", func(t *testing.T) {
		t.Parallel()

		req := httptest.NewRequest(http.MethodGet, "/namespaces/team-a/workspaces/dev-spoofed/health", nil)
		rec := httptest.NewRecorder()
		gw.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusBadGateway, rec.Code)
	})
}

func TestGatewaySPIFFEMTLSWebSocketUpgrade(t *testing.T) {
	t.Parallel()

	td := spiffeid.RequireTrustDomainFromString("cluster.example.com")
	ca := providerspiffe.NewTestCA(t, td)

	gwID := spiffeid.RequireFromString("spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway")
	wsID, err := providerspiffe.WorkspaceID(td, testNamespace, testWorkspaceName)
	require.NoError(t, err)

	gwSrc := ca.CreateX509Source(t, gwID)
	wsSrc := ca.CreateX509Source(t, wsID)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	tlsLn := tls.NewListener(ln, providerspiffe.MTLSServerConfig(wsSrc, gwID, nil))
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetHTTP2(true)

	upstreamSrv := &http.Server{
		Protocols: protocols,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/pty" {
				conn, acceptErr := websocket.Accept(w, r, &websocket.AcceptOptions{
					InsecureSkipVerify: true,
				})
				if acceptErr != nil {
					return
				}

				defer func() { _ = conn.CloseNow() }()

				msgType, data, readErr := conn.Read(r.Context())
				if readErr != nil {
					return
				}

				_ = conn.Write(r.Context(), msgType, append([]byte("echo:"), data...))
				_ = conn.Close(websocket.StatusNormalClosure, "done")

				return
			}

			_, _ = w.Write([]byte("ok:" + r.Proto))
		}),
	}

	go func() { _ = upstreamSrv.Serve(tlsLn) }()

	t.Cleanup(func() { _ = upstreamSrv.Close() })

	const accessToken = "0123456789abcdef0123456789abcdef"

	resolver := staticResolver(map[string]Target{
		"team-a/dev-1": {
			Namespace:    testNamespace,
			Name:         testWorkspaceName,
			Ready:        true,
			ExecdAddress: ln.Addr().String(),
			Address:      ln.Addr().String(),
			SPIFFEID:     wsID,
			AccessToken:  accessToken,
		},
	})

	gw := NewServer(resolver, gwSrc)
	ts := httptest.NewServer(gw.Handler())
	t.Cleanup(ts.Close)

	// Warm the SPIFFE transport pool with a normal HTTP/2 request first.
	pingResp, err := http.Get(ts.URL + "/namespaces/team-a/workspaces/dev-1/execd/ping")
	require.NoError(t, err)
	pingBody, err := io.ReadAll(pingResp.Body)
	_ = pingResp.Body.Close()

	require.NoError(t, err)
	require.Equal(t, http.StatusOK, pingResp.StatusCode)
	require.Equal(t, "ok:HTTP/2.0", string(pingBody))

	// WebSocket upgrade over the same SPIFFE mTLS upstream must negotiate HTTP/1.1 instead of failing with 502.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/namespaces/team-a/workspaces/dev-1/execd/pty"
	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{
			execd.AccessTokenHeader: {accessToken},
		},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}

	require.NoError(t, err)

	defer func() { _ = conn.CloseNow() }()

	require.NoError(t, conn.Write(ctx, websocket.MessageText, []byte("hello-pty")))

	msgType, payload, err := conn.Read(ctx)
	require.NoError(t, err)
	require.Equal(t, websocket.MessageText, msgType)
	require.Equal(t, "echo:hello-pty", string(payload))
}

func TestKubernetesResolverDetectsSPIFFEVolume(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	ws := &workspacesv1alpha1.Workspace{
		Name: testWorkspaceName, Namespace: testNamespace,
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			DataPlane:    &workspacesv1alpha1.WorkspaceDataPlaneSpec{Enabled: true},
		},
		Status: workspacesv1alpha1.WorkspaceStatus{RuntimePodName: testWorkspaceName},
	}
	readOnly := true
	pod := &corev1.Pod{
		Name: testWorkspaceName, Namespace: testNamespace,
		Spec: corev1.PodSpec{
			Volumes: []corev1.Volume{{
				Name: "spiffe-workload-api",
				CSI:  &corev1.CSIVolumeSource{Driver: providerspiffe.CSIDriverName, ReadOnly: &readOnly},
			}},
		},
		Status: corev1.PodStatus{
			PodIP: "192.0.2.5",
			Conditions: []corev1.PodCondition{{
				Type:   corev1.PodReady,
				Status: corev1.ConditionTrue,
			}},
		},
	}

	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, pod).Build()
	td := spiffeid.RequireTrustDomainFromString("cluster.example.com")
	resolver := &KubernetesResolver{
		Client:      kubeClient,
		TrustDomain: td,
	}

	target, err := resolver.Resolve(context.Background(), testNamespace, testWorkspaceName)
	require.NoError(t, err)
	require.True(t, target.Ready)
	require.Equal(t, "spiffe://cluster.example.com/ns/team-a/ws/dev-1", target.SPIFFEID.String())
}

type staticResolver map[string]Target

func (r staticResolver) Resolve(_ context.Context, namespace, name string) (Target, error) {
	if t, ok := r[namespace+"/"+name]; ok {
		return t, nil
	}

	return Target{}, ErrNotFound
}

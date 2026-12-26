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

package envdserver_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	fspb "github.com/nekomeowww/rc/apis/sdk/go/envd/filesystem"
	"github.com/nekomeowww/rc/apis/sdk/go/envd/filesystem/filesystemconnect"
	procpb "github.com/nekomeowww/rc/apis/sdk/go/envd/process"
	"github.com/nekomeowww/rc/apis/sdk/go/envd/process/processconnect"
	"github.com/nekomeowww/rc/internal/datad/envdserver"
	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
	"github.com/nekomeowww/rc/internal/testutil/nettest"
	"github.com/nekomeowww/rc/pkg/envd"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
)

const testShell = "/bin/sh"

func startTestEnvdServer(tb testing.TB) (string, *http.Client, *rcsupervisor.Supervisor, string) {
	tb.Helper()
	tmp := tb.TempDir()
	homeDir := filepath.Join(tmp, "home")
	workspaceDir := filepath.Join(tmp, "workspace")
	stateDir := filepath.Join(tmp, "state")
	runDir := filepath.Join(tmp, "run")

	require.NoError(tb, os.MkdirAll(homeDir, 0o755))
	require.NoError(tb, os.MkdirAll(workspaceDir, 0o755))

	td := spiffeid.RequireTrustDomainFromString("test.rc.internal")
	ca := providerspiffe.NewTestCA(tb, td)
	gwID := spiffeid.RequireFromString("spiffe://test.rc.internal/ns/rc-system/sa/data-plane-gateway")
	wsID, err := providerspiffe.WorkspaceID(td, "default", "demo")
	require.NoError(tb, err)
	gwSrc := ca.CreateX509Source(tb, gwID)
	wsSrc := ca.CreateX509Source(tb, wsID)

	supervisor := rcsupervisor.New(stateDir, 2*time.Second, rcsupervisor.WithRoots(homeDir, workspaceDir, runDir))
	tb.Cleanup(supervisor.Shutdown)

	srv := envdserver.NewServer(supervisor, homeDir, "agent")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(tb, err)

	ctx, cancel := context.WithCancel(context.Background())

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ServeListener(ctx, ln, envdserver.Config{
			SPIFFESource:          wsSrc,
			AllowedClientSPIFFEID: gwID,
			HomeDir:               homeDir,
		})
	}()

	tb.Cleanup(func() {
		cancel()
		require.NoError(tb, <-errCh)
	})

	tlsCfg := providerspiffe.MTLSClientConfig(gwSrc, wsID, nil)
	client := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig:   tlsCfg,
			ForceAttemptHTTP2: true,
		},
	}

	return "https://" + ln.Addr().String(), client, supervisor, homeDir
}

func TestEnvdHealthInitAndMTLSRejection(t *testing.T) {
	t.Parallel()

	baseURL, client, _, _ := startTestEnvdServer(t)

	resp, err := client.Get(baseURL + "/health")
	require.NoError(t, err)

	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, http.StatusNoContent, resp.StatusCode)
	assert.Equal(t, envd.Version, resp.Header.Get("X-Envd-Version"))

	initResp, err := client.Post(baseURL+"/init", "application/json", strings.NewReader("{}"))
	require.NoError(t, err)

	defer func() { _ = initResp.Body.Close() }()

	assert.Equal(t, http.StatusNotFound, initResp.StatusCode)

	// Connection without client certificate must be refused by mTLS.
	noCertClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
	}

	noCertResp, err := noCertClient.Get(baseURL + "/health")
	if noCertResp != nil {
		_ = noCertResp.Body.Close()
	}

	require.Error(t, err)
}

func TestEnvdMetricsAndNoActivityTouch(t *testing.T) {
	t.Parallel()

	baseURL, client, supervisor, _ := startTestEnvdServer(t)

	require.True(t, supervisor.LastActivity().IsZero(), "fresh supervisor should have zero activity")

	resp, err := client.Get(baseURL + "/metrics")
	require.NoError(t, err)

	defer func() { _ = resp.Body.Close() }()

	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, envd.Version, resp.Header.Get(envd.VersionHeader))

	var metrics envdserver.MetricsResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&metrics))

	assert.Positive(t, metrics.Timestamp)
	assert.Equal(t, runtime.NumCPU(), metrics.CPUCount)
	assert.Empty(t, metrics.OOMKills)

	assert.True(t, supervisor.LastActivity().IsZero(), "scraping /metrics must not touch supervisor activity")
}

func TestEnvdFilesRESTAndFilesystemRPC(t *testing.T) {
	t.Parallel()

	baseURL, client, _, homeDir := startTestEnvdServer(t)

	// 1. Multipart multi-file upload with metadata.
	var body bytes.Buffer

	mw := multipart.NewWriter(&body)
	p1, err := mw.CreateFormFile("file", "nested/hello.txt")
	require.NoError(t, err)
	_, err = p1.Write([]byte("hello world"))
	require.NoError(t, err)
	p2, err := mw.CreateFormFile("file", "nested/second.txt")
	require.NoError(t, err)
	_, err = p2.Write([]byte("second file"))
	require.NoError(t, err)
	require.NoError(t, mw.Close())

	req, err := http.NewRequest(http.MethodPost, baseURL+"/files", &body)
	require.NoError(t, err)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Metadata-Source", "unit-test")
	resp, err := client.Do(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var uploaded []map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&uploaded))
	_ = resp.Body.Close()

	require.Len(t, uploaded, 2)

	// 2. Download with Accept-Encoding: gzip.
	dlReq, err := http.NewRequest(http.MethodGet, baseURL+"/files?path=nested/hello.txt", nil)
	require.NoError(t, err)
	dlReq.Header.Set("Accept-Encoding", "gzip")
	dlResp, err := client.Do(dlReq)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, dlResp.StatusCode)
	assert.Equal(t, "gzip", dlResp.Header.Get("Content-Encoding"))
	gz, err := gzip.NewReader(dlResp.Body)
	require.NoError(t, err)
	gotBytes, err := io.ReadAll(gz)
	require.NoError(t, err)

	_ = gz.Close()
	_ = dlResp.Body.Close()

	assert.Equal(t, "hello world", string(gotBytes))

	// 3. Reject root user.
	rootResp, err := client.Get(baseURL + "/files?path=nested/hello.txt&username=root")
	require.NoError(t, err)

	_ = rootResp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, rootResp.StatusCode)

	// 4. ConnectRPC Filesystem: Stat, ListDir, MakeDir, Move, Remove, WatchDir.
	fsClient := filesystemconnect.NewFilesystemClient(connect.NewClient(connecthttp.NewTransport(client, baseURL)))
	ctx := context.Background()

	statResp, err := fsClient.Stat(ctx, &fspb.StatRequest{Path: "~/nested/hello.txt"})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(homeDir, "nested", "hello.txt"), statResp.GetEntry().GetPath())
	assert.Equal(t, "unit-test", statResp.GetEntry().GetMetadata()["source"])

	// Reject root via Basic auth header on ConnectRPC.
	rootCtx, rootCallInfo := connect.NewClientContext(ctx)
	rootCallInfo.RequestHeader().Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("root:")))

	_, err = fsClient.Stat(rootCtx, &fspb.StatRequest{Path: "~/nested/hello.txt"})
	require.Error(t, err)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))

	_, err = fsClient.MakeDir(ctx, &fspb.MakeDirRequest{Path: "watched"})
	require.NoError(t, err)

	cwResp, err := fsClient.CreateWatcher(ctx, &fspb.CreateWatcherRequest{
		Path:         "watched",
		IncludeEntry: true,
	})
	require.NoError(t, err)
	require.NotEmpty(t, cwResp.GetWatcherId())

	require.NoError(t, os.WriteFile(filepath.Join(homeDir, "watched", "ping.txt"), []byte("pong"), 0o644))
	require.Eventually(t, func() bool {
		evResp, evErr := fsClient.GetWatcherEvents(ctx, &fspb.GetWatcherEventsRequest{
			WatcherId: cwResp.GetWatcherId(),
		})

		return evErr == nil && len(evResp.GetEvents()) > 0
	}, 3*time.Second, 50*time.Millisecond)

	_, err = fsClient.RemoveWatcher(ctx, &fspb.RemoveWatcherRequest{WatcherId: cwResp.GetWatcherId()})
	require.NoError(t, err)

	listResp, err := fsClient.ListDir(ctx, &fspb.ListDirRequest{Path: "nested", Depth: 1})
	require.NoError(t, err)
	assert.Len(t, listResp.GetEntries(), 2)

	_, err = fsClient.Move(ctx, &fspb.MoveRequest{
		Source:      "nested/second.txt",
		Destination: "nested/moved.txt",
	})
	require.NoError(t, err)

	_, err = fsClient.Remove(ctx, &fspb.RemoveRequest{Path: "nested/moved.txt"})
	require.NoError(t, err)
}

func TestEnvdProcessRPCAndActivity(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell utilities (/bin/sh, /bin/cat)")
	}

	baseURL, client, supervisor, _ := startTestEnvdServer(t)
	procClient := processconnect.NewProcessClient(connect.NewClient(connecthttp.NewTransport(client, baseURL)))
	ctx := context.Background()

	// 1. Start process with separate stdout and stderr.
	stream, err := procClient.Start(ctx, &procpb.StartRequest{
		Process: &procpb.ProcessConfig{
			Cmd:  testShell,
			Args: []string{"-c", "echo out-line; echo err-line >&2"},
		},
	})
	require.NoError(t, err)

	defer func() { _ = stream.Close() }()

	var (
		stdout, stderr bytes.Buffer
		pid            uint32
		endEvent       *procpb.ProcessEvent_EndEvent
	)

	for {
		msg, recvErr := stream.Receive()
		if errors.Is(recvErr, io.EOF) {
			break
		}

		require.NoError(t, recvErr)

		ev := msg.GetEvent()
		switch e := ev.GetEvent().(type) {
		case *procpb.ProcessEvent_Start:
			pid = e.Start.GetPid()
		case *procpb.ProcessEvent_Data:
			stdout.Write(e.Data.GetStdout())
			stderr.Write(e.Data.GetStderr())
		case *procpb.ProcessEvent_End:
			endEvent = e.End
		}
	}

	assert.NotZero(t, pid)
	assert.Equal(t, "out-line\n", stdout.String())
	assert.Equal(t, "err-line\n", stderr.String())
	require.NotNil(t, endEvent)
	assert.Equal(t, int32(0), endEvent.GetExitCode())
	assert.True(t, endEvent.GetExited())

	// Verify supervisor recorded the envd_ process and activity.
	entries, err := supervisor.List()
	require.NoError(t, err)
	require.NotEmpty(t, entries)
	assert.True(t, strings.HasPrefix(entries[0].ID, "envd_"))
	assert.False(t, supervisor.LastActivity().IsZero())

	// 2. Interactive stdin + CloseStdin.
	stdinTrue := true
	tag := "cat-test"
	catStream, err := procClient.Start(ctx, &procpb.StartRequest{
		Process: &procpb.ProcessConfig{Cmd: "/bin/cat"},
		Tag:     &tag,
		Stdin:   &stdinTrue,
	})
	require.NoError(t, err)

	defer func() { _ = catStream.Close() }()

	firstCatMsg, err := catStream.Receive()
	require.NoError(t, err)

	catPID := firstCatMsg.GetEvent().GetStart().GetPid()
	require.NotZero(t, catPID)

	_, err = procClient.SendInput(ctx, &procpb.SendInputRequest{
		Process: &procpb.ProcessSelector{Selector: &procpb.ProcessSelector_Pid{Pid: catPID}},
		Input:   &procpb.ProcessInput{Input: &procpb.ProcessInput_Stdin{Stdin: []byte("hello stdin\n")}},
	})
	require.NoError(t, err)
	_, err = procClient.CloseStdin(ctx, &procpb.CloseStdinRequest{
		Process: &procpb.ProcessSelector{Selector: &procpb.ProcessSelector_Tag{Tag: tag}},
	})
	require.NoError(t, err)

	var catOut bytes.Buffer

	for {
		msg, recvErr := catStream.Receive()
		if errors.Is(recvErr, io.EOF) {
			break
		}

		require.NoError(t, recvErr)

		if d := msg.GetEvent().GetData(); d != nil {
			catOut.Write(d.GetStdout())
		}
	}

	assert.Equal(t, "hello stdin\n", catOut.String())

	// 3. PTY process + resize + signal.
	ptyStream, err := procClient.Start(ctx, &procpb.StartRequest{
		Process: &procpb.ProcessConfig{Cmd: testShell, Args: []string{"-c", "sleep 30"}},
		Pty:     &procpb.PTY{Size: &procpb.PTY_Size{Cols: 80, Rows: 24}},
	})
	require.NoError(t, err)

	defer func() { _ = ptyStream.Close() }()

	firstPtyMsg, err := ptyStream.Receive()
	require.NoError(t, err)

	ptyPID := firstPtyMsg.GetEvent().GetStart().GetPid()
	require.NotZero(t, ptyPID)

	listResp, err := procClient.List(ctx, &procpb.ListRequest{})
	require.NoError(t, err)
	require.Len(t, listResp.GetProcesses(), 1)
	assert.Equal(t, ptyPID, listResp.GetProcesses()[0].GetPid())

	_, err = procClient.Update(ctx, &procpb.UpdateRequest{
		Process: &procpb.ProcessSelector{Selector: &procpb.ProcessSelector_Pid{Pid: ptyPID}},
		Pty:     &procpb.PTY{Size: &procpb.PTY_Size{Cols: 120, Rows: 40}},
	})
	require.NoError(t, err)

	_, err = procClient.SendSignal(ctx, &procpb.SendSignalRequest{
		Process: &procpb.ProcessSelector{Selector: &procpb.ProcessSelector_Pid{Pid: ptyPID}},
		Signal:  procpb.Signal_SIGNAL_SIGKILL,
	})
	require.NoError(t, err)

	for {
		_, recvErr := ptyStream.Receive()
		if errors.Is(recvErr, io.EOF) {
			break
		}

		require.NoError(t, recvErr)
	}
}

func BenchmarkEnvd(b *testing.B) {
	url, client, _, root := startTestEnvdServer(b)
	b.Cleanup(client.CloseIdleConnections)
	client.Timeout = 15 * time.Second
	payload := make([]byte, 64<<10)

	require.NoError(b, os.Mkdir(filepath.Join(root, "src"), 0o755))
	require.NoError(b, os.WriteFile(filepath.Join(root, "src", "file"), payload, 0o600))

	nettest.BenchmarkGet(b, client, "Health", url+"/health", http.StatusNoContent, nil)
	nettest.BenchmarkGet(b, client, "Download64KiB", url+"/files?path=src/file", http.StatusOK, payload)
	nettest.BenchmarkUpload(b, client, url+"/files", "", payload)

	transport := connect.NewClient(connecthttp.NewTransport(client, url))
	fs := filesystemconnect.NewFilesystemClient(transport)
	b.Run("Stat", func(b *testing.B) {
		req := &fspb.StatRequest{Path: "src/file"}
		for b.Loop() {
			result, err := fs.Stat(b.Context(), req)
			if err != nil || result.GetEntry() == nil {
				b.Fatalf("stat: %v", err)
			}
		}
	})
	b.Run("ListDir", func(b *testing.B) {
		req := &fspb.ListDirRequest{Path: "src", Depth: 1}
		for b.Loop() {
			result, err := fs.ListDir(b.Context(), req)
			if err != nil || len(result.GetEntries()) != 1 {
				b.Fatalf("list: %v", err)
			}
		}
	})
	b.Run("ProcessStart", func(b *testing.B) {
		if runtime.GOOS == "windows" {
			b.Skip("requires /bin/sh")
		}

		proc := processconnect.NewProcessClient(transport)

		req := &procpb.StartRequest{Process: &procpb.ProcessConfig{
			Cmd:  testShell,
			Args: []string{"-c", "true"},
		}}
		for b.Loop() {
			stream, err := proc.Start(b.Context(), req)
			if err != nil {
				b.Fatal(err)
			}

			exited := false
			for {
				msg, recvErr := stream.Receive()
				if errors.Is(recvErr, io.EOF) {
					break
				}
				if recvErr != nil {
					b.Fatal(recvErr)
				}
				if end := msg.GetEvent().GetEnd(); end != nil {
					exited = end.GetExited() && end.GetExitCode() == 0
				}
			}

			_ = stream.Close()
			if !exited {
				b.Fatal("process did not exit successfully")
			}
		}
	})
}

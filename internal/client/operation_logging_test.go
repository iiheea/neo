package client

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"rain/internal/model"
	"rain/internal/probe"
)

func operationLogs(c *Controller) string {
	c.Poll()
	var text strings.Builder
	for _, r := range c.View().Logs {
		text.WriteString(r.Text)
		text.WriteByte('\n')
	}
	return text.String()
}

// Disk evidence is checked separately: a new session must never replay it.
func archivedOperationLogs(t *testing.T, dir string) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "kernel-logs", "kernel-*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	for _, file := range files {
		body, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(body)), "\n") {
			if line == "" {
				continue
			}
			var record struct {
				Text string `json:"text"`
			}
			if err := json.Unmarshal([]byte(line), &record); err != nil {
				t.Fatal("saved operation log is incomplete", err)
			}
			text.WriteString(record.Text)
			text.WriteByte('\n')
		}
	}
	return text.String()
}

func TestNodeExitOperationLogsStartCompletionAndCancellation(t *testing.T) {
	c := New(t.TempDir(), false)
	defer c.Close()
	c.state.Nodes = healthNodes(t)
	c.state.Subscriptions = []model.Subscription{{ID: "one"}, {ID: "two"}}
	c.nodeExitProbe = func(context.Context, model.Node, model.Settings, string) (probe.Exit, error) {
		return probe.Exit{IP: "192.0.2.1", Country: "TEST"}, nil
	}
	c.CheckNodeExits([]string{c.state.Nodes[0].ID})
	awaitNodeExit(t, c, func() bool { return c.nodeExits.cancel == nil })
	c.networkJobs.Wait() // Completion publication may precede worker teardown.
	requireLogParts(t, operationLogs(c), "开始节点出口检测", "节点出口检测完成")
	c.nodeExitProbe = func(ctx context.Context, _ model.Node, _ model.Settings, _ string) (probe.Exit, error) {
		<-ctx.Done()
		return probe.Exit{}, ctx.Err()
	}
	c.CheckNodeExits([]string{c.state.Nodes[1].ID})
	c.cancelNodeExits()
	c.networkJobs.Wait()
	c.Poll()
	requireLogParts(t, operationLogs(c), "节点出口检测已取消")
}
func requireLogParts(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Fatalf("missing %q in operation logs:\n%s", part, text)
		}
	}
}

func TestSubscriptionOperationLogsReachViewAndDisk(t *testing.T) {
	var failing atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failing.Load() {
			w.WriteHeader(503)
			return
		}
		w.Write([]byte(refreshNode))
	}))
	defer server.Close()
	c := refreshClient(t, server.URL+"/sub?token=never-export-this-token")
	c.Update("a")
	awaitRefresh(t, c)
	failing.Store(true)
	c.Update("a")
	awaitRefresh(t, c)
	text := operationLogs(c)
	requireLogParts(t, text, "开始更新订阅", "订阅更新完成", "订阅更新失败", "原节点已保留", "503")
	if strings.Contains(text, "never-export-this-token") {
		t.Fatal("live/exported log leaked subscription token")
	}
	c.core.Close() // No active workers; explicitly flush before reopening a reader.
	reloaded := New(c.dir, false)
	defer reloaded.Close()
	if current := operationLogs(reloaded); current != "" {
		t.Fatal("new session replayed historical operation logs")
	}
	saved := archivedOperationLogs(t, c.dir)
	requireLogParts(t, saved, "开始更新订阅", "订阅更新完成", "订阅更新失败", "503")
	if strings.Contains(saved, "never-export-this-token") {
		t.Fatal("persisted log leaked token")
	}
}

func TestImportFailureAndCancellationAreRecordedOnce(t *testing.T) {
	c := New(t.TempDir(), false)
	defer c.Close()
	c.Import("nodes", "", "this is not a node")
	awaitRefresh(t, c)
	requireLogParts(t, operationLogs(c), "开始导入节点", "导入节点失败")
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(started); <-r.Context().Done() }))
	defer server.Close()
	c.Import("subscription", "test", server.URL)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("local import did not start")
	}
	c.CloseModal()
	c.networkJobs.Wait()
	c.Poll()
	text := operationLogs(c)
	requireLogParts(t, text, "开始添加订阅", "添加订阅已取消")
	if strings.Count(text, "添加订阅已取消") != 1 || strings.Contains(text, "添加订阅完成") {
		t.Fatal("cancelled import duplicated a terminal record or claimed success")
	}
}

func TestTCPProbeLogsRealSuccessFailureAndCancellation(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	closed, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := closed.Addr().(*net.TCPAddr).Port
	closed.Close()
	c := New(t.TempDir(), false)
	defer c.Close()
	c.state.Settings.TCPOnly = true
	nodes := []model.Node{{ID: "ok", Name: "local success", Server: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port}, {ID: "fail", Name: "local failure", Server: "127.0.0.1", Port: closedPort}}
	c.startProbeNodes(nodes)
	deadline := time.Now().Add(4 * time.Second)
	for c.probeCancel != nil && time.Now().Before(deadline) {
		c.Poll()
		time.Sleep(time.Millisecond)
	}
	if c.probeCancel != nil {
		t.Fatal("local probe failed to end")
	}
	text := operationLogs(c)
	requireLogParts(t, text, "开始TCP 测速", "节点测速失败", "TCP 测速完成", "成功 1，失败 1")
	c.core.ClearLogs()
	c.startProbeNodes(nodes)
	c.startProbe()
	c.probeJobs.Wait()
	c.Poll()
	text = operationLogs(c)
	requireLogParts(t, text, "开始TCP 测速", "测速已取消")
	if strings.Contains(text, "测速完成") || strings.Contains(text, "节点测速失败") {
		t.Fatal("stale cancelled results reached the log")
	}
}

func TestCloseFlushesFinalBackgroundProducerLog(t *testing.T) {
	dir := t.TempDir()
	c := New(dir, false)
	release := make(chan struct{})
	finished := make(chan struct{})
	c.networkJobs.Add(1)
	go func() { defer c.networkJobs.Done(); <-release; c.core.Log("后台任务清理完成") }()
	go func() { c.Close(); close(finished) }()
	<-c.closed
	// Model a real network worker whose cleanup finishes after shutdown starts.
	time.Sleep(30 * time.Millisecond)
	close(release)
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not drain its producers")
	}
	reader := New(dir, false)
	defer reader.Close()
	if current := operationLogs(reader); current != "" {
		t.Fatal("new session replayed shutdown records")
	}
	requireLogParts(t, archivedOperationLogs(t, dir), "后台任务清理完成")
}

package rainui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"rain/internal/client"
)

func TestMaintenanceTerminalLogsIncludeSuccessFailurePauseAndIgnoreProgress(t *testing.T) {
	c := client.New(t.TempDir(), true)
	defer c.Close()
	g := &Game{controller: c}
	m := g.ensureMaintenance()
	defer g.closeMaintenance()
	events := []maintenanceEvent{
		{phase: "latest", message: "已是最新版本 1.2.3"},
		{phase: "done", message: "已更新至 1.2.4"},
		{err: errors.New("network interrupted")},
		{err: context.Canceled},
	}
	for i, event := range events {
		m.active = true
		m.sequence++
		m.activeID = "up-xray"
		m.pauseRequested = i == 3
		event.id, event.sequence = "up-xray", m.sequence
		g.applyMaintenanceEvent(event)
	}
	c.Poll()
	before := c.View().LogVersion
	m.active = true
	m.sequence++
	m.activeID = "up-xray"
	for range 100 {
		g.applyMaintenanceEvent(maintenanceEvent{id: "up-xray", sequence: m.sequence, phase: "progress", message: "50%"})
	}
	c.Poll()
	if c.View().LogVersion != before {
		t.Fatal("byte/progress notifications flooded the operation log")
	}
	var text strings.Builder
	for _, l := range c.View().Logs {
		text.WriteString(l.Text)
		text.WriteByte('\n')
	}
	for _, want := range []string{"已是最新版本", "已更新至", "network interrupted", "下载已暂停"} {
		if !strings.Contains(text.String(), want) {
			t.Fatalf("missing %s in %s", want, text.String())
		}
	}
	m.active = false
}

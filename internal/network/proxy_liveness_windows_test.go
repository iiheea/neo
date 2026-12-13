//go:build windows

package network

import (
	"golang.org/x/sys/windows"
	"os"
	"os/exec"
	"rain/internal/platform"
	"testing"
)

func TestProxyOwnerLivenessRejectsTerminatedButQueryableProcess(t *testing.T) {
	child := exec.Command(os.Args[0], "-test.run=^TestProxyLivenessHelper$", "-test.timeout=20s")
	child.Env = append(os.Environ(), "RAIN_PROXY_PID_HELPER=1")
	platform.HideCommand(child)
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	joined := false
	defer func() {
		if !joined {
			child.Process.Kill()
			child.Wait()
		}
	}()
	started, err := processStarted(child.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(child.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	backend := windowsProxyBackend{}
	if !backend.alive(child.Process.Pid, started) {
		t.Fatal("running owner reported dead")
	}
	if backend.alive(child.Process.Pid, started+1) {
		t.Fatal("reused PID identity accepted")
	}
	if err = child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	child.Wait()
	joined = true
	var creation, exit, kernel, user windows.Filetime
	if err = windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		t.Fatal("test must keep the dead process object queryable", err)
	}
	if backend.alive(child.Process.Pid, started) {
		t.Fatal("terminated process was incorrectly treated as a live lease owner")
	}
}

func TestProxyLivenessHelper(t *testing.T) {
	if os.Getenv("RAIN_PROXY_PID_HELPER") != "1" {
		t.Skip("child helper only")
	}
	select {}
}

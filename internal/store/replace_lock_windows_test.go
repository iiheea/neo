//go:build windows

package store

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// The optional fixture is read only. All writes are synthetic records beneath
// Rain/checks, inheriting the real directory's EFS and copying its file ACL.
func replacementFixture(t *testing.T) (source, destination string) {
	t.Helper()
	dir := t.TempDir()
	reference := os.Getenv("RAIN_STORE_REPLACE_FIXTURE")
	if reference != "" {
		base := filepath.Join(filepath.Dir(reference), "checks")
		if err := os.MkdirAll(base, 0700); err != nil {
			t.Fatal(err)
		}
		var err error
		dir, err = os.MkdirTemp(base, "store-replace-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
	}
	destination = filepath.Join(dir, "startup.json")
	if err := os.WriteFile(destination, []byte(`{"pid":100,"nodes":58}`), 0600); err != nil {
		t.Fatal(err)
	}
	if reference != "" {
		const info = windows.OWNER_SECURITY_INFORMATION | windows.GROUP_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION
		sd, err := windows.GetNamedSecurityInfo(reference, windows.SE_FILE_OBJECT, info)
		if err != nil {
			t.Fatal(err)
		}
		owner, _, err := sd.Owner()
		if err != nil {
			t.Fatal(err)
		}
		group, _, err := sd.Group()
		if err != nil {
			t.Fatal(err)
		}
		dacl, _, err := sd.DACL()
		if err != nil {
			t.Fatal(err)
		}
		if err := windows.SetNamedSecurityInfo(destination, windows.SE_FILE_OBJECT, info, owner, group, dacl, nil); err != nil {
			t.Fatal(err)
		}
		refPath, _ := windows.UTF16PtrFromString(reference)
		refAttributes, err := windows.GetFileAttributes(refPath)
		if err != nil {
			t.Fatal(err)
		}
		dstPath, _ := windows.UTF16PtrFromString(destination)
		dstAttributes, err := windows.GetFileAttributes(dstPath)
		if err != nil || dstAttributes&windows.FILE_ATTRIBUTE_ENCRYPTED != refAttributes&windows.FILE_ATTRIBUTE_ENCRYPTED {
			t.Fatalf("fixture did not inherit reference encryption: %v", err)
		}
		t.Logf("isolated real-directory fixture: EFS=%t, original ACL copied", dstAttributes&windows.FILE_ATTRIBUTE_ENCRYPTED != 0)
	}
	f, err := os.CreateTemp(dir, ".startup-*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write([]byte(`{"pid":200,"nodes":58}`)); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("flushing source: %v / %v", err, closeErr)
	}
	return f.Name(), destination
}

func holdReplacementReader(t *testing.T, destination string) func() {
	t.Helper()
	path, _ := windows.UTF16PtrFromString(destination)
	reader, err := windows.CreateFile(path, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	closeReader := func() { once.Do(func() { windows.CloseHandle(reader) }) }
	t.Cleanup(closeReader)
	return closeReader
}

func replacementSecurity(t *testing.T, path string) (string, uint32) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.GROUP_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := windows.UTF16PtrFromString(path)
	attributes, err := windows.GetFileAttributes(p)
	if err != nil {
		t.Fatal(err)
	}
	return sd.String(), attributes & windows.FILE_ATTRIBUTE_ENCRYPTED
}

func TestReplaceFileRetriesTransientReaderWithoutChangingACLOrEncryption(t *testing.T) {
	source, destination := replacementFixture(t)
	acl, encryption := replacementSecurity(t, destination)
	want, _ := os.ReadFile(source)
	closeReader := holdReplacementReader(t, destination)
	go func() {
		time.Sleep(120 * time.Millisecond)
		closeReader()
	}()
	if err := ReplaceFile(source, destination); err != nil {
		t.Fatalf("transient read lock was not retried: %v", err)
	}
	got, err := os.ReadFile(destination)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("replacement did not publish complete new record: %v", err)
	}
	newACL, newEncryption := replacementSecurity(t, destination)
	if newACL != acl || newEncryption != encryption {
		t.Fatal("replacement changed destination security or encryption")
	}
	if _, err := os.Stat(source); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("successful replacement retained its temporary source")
	}
}

func TestReplaceFilePersistentReaderReturnsBoundedErrorAndPreservesBothFiles(t *testing.T) {
	source, destination := replacementFixture(t)
	old, _ := os.ReadFile(destination)
	want, _ := os.ReadFile(source)
	acl, encryption := replacementSecurity(t, destination)
	holdReplacementReader(t, destination)
	started := time.Now()
	err := ReplaceFile(source, destination)
	if err == nil {
		t.Fatal("replacement bypassed a persistent reader lock")
	}
	if !errors.Is(err, windows.ERROR_UNABLE_TO_REMOVE_REPLACED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		t.Fatalf("original sharing error was lost: %v", err)
	}
	if elapsed := time.Since(started); elapsed < 500*time.Millisecond || elapsed > 3*time.Second {
		t.Fatalf("retry was missing or unbounded: %s", elapsed)
	}
	got, readErr := os.ReadFile(destination)
	remaining, sourceErr := os.ReadFile(source)
	if readErr != nil || sourceErr != nil || !bytes.Equal(got, old) || !bytes.Equal(remaining, want) {
		t.Fatal("failed replacement changed or removed old/source content")
	}
	newACL, newEncryption := replacementSecurity(t, destination)
	if newACL != acl || newEncryption != encryption {
		t.Fatal("failed replacement changed destination security or encryption")
	}
	t.Logf("persistent lock preserved both complete files and original errno: %v", err)
}

func TestReplaceFileRetriesEFS1175WithoutBypassingSafeReplacement(t *testing.T) {
	source, destination := replacementFixture(t)
	old, _ := os.ReadFile(destination)
	want, _ := os.ReadFile(source)
	attempts := 0
	err := retryFileReplacement(func() error {
		attempts++
		if attempts <= 2 {
			got, _ := os.ReadFile(destination)
			remaining, _ := os.ReadFile(source)
			if !bytes.Equal(got, old) || !bytes.Equal(remaining, want) {
				t.Fatal("1175 retry changed the old or replacement file")
			}
			// Root's normal-startup evidence captured actual Windows 1175.
			// Inject that OS failure here; real read locks above reproduce 32.
			return windows.ERROR_UNABLE_TO_REMOVE_REPLACED
		}
		return replaceFileOnce(source, destination)
	})
	if err != nil || attempts != 3 {
		t.Fatalf("1175 did not retry the original safe operation: attempts=%d err=%v", attempts, err)
	}
	got, _ := os.ReadFile(destination)
	if !bytes.Equal(got, want) {
		t.Fatal("1175 retry did not publish the new complete file")
	}
}

func TestReplaceFileDoesNotBypassReadOnlyPermission(t *testing.T) {
	source, destination := replacementFixture(t)
	old, _ := os.ReadFile(destination)
	want, _ := os.ReadFile(source)
	path, _ := windows.UTF16PtrFromString(destination)
	attributes, err := windows.GetFileAttributes(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetFileAttributes(path, attributes|windows.FILE_ATTRIBUTE_READONLY); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.SetFileAttributes(path, attributes) })
	started := time.Now()
	err = ReplaceFile(source, destination)
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("permission failure was bypassed or hidden: %v", err)
	}
	if time.Since(started) > 500*time.Millisecond {
		t.Fatal("permanent permission error was pointlessly retried")
	}
	got, _ := os.ReadFile(destination)
	remaining, _ := os.ReadFile(source)
	if !bytes.Equal(got, old) || !bytes.Equal(remaining, want) {
		t.Fatal("permission failure changed original or source data")
	}
}

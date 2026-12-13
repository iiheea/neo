package network

import (
	"errors"
	"net"
	"os"
	"reflect"
	"testing"
)

func legacyOrphan() proxyValues {
	zero := uint32(0)
	server := "http=127.0.0.1:21809;https=127.0.0.1:21809;socks=127.0.0.1:21808"
	return proxyValues{Enabled: &zero, Server: &server, Flags: 3, NativeServer: server}
}

func TestOrphanRecoveryRepairsNativeOnRegistryOff(t *testing.T) {
	f := &fakeProxyBackend{values: legacyOrphan()}
	p := NewProxyLease(t.TempDir())
	p.backend = f
	p.portInUse = func(int) bool { return false }
	if err := p.RecoverOrphaned(); err != nil {
		t.Fatal(err)
	}
	if f.writes != 1 || f.values.Flags != 1 || *f.values.Enabled != 0 {
		t.Fatal("dead native proxy was retained")
	}
	if err := p.RecoverOrphaned(); err != nil || f.writes != 1 {
		t.Fatal("recovery must be idempotent", err)
	}
}

func TestOrphanRecoveryPreservesForeignAndLiveConfigurations(t *testing.T) {
	for _, kind := range []string{"live_http", "live_socks", "unknown_port", "mixed_foreign", "remote", "pac", "native_pac", "autodetect", "unknown_flags", "malformed"} {
		t.Run(kind, func(t *testing.T) {
			v := legacyOrphan()
			live := 0
			switch kind {
			case "live_http":
				live = 21809
			case "live_socks":
				live = 21808
			case "unknown_port":
				v.NativeServer = "127.0.0.1:8888"
			case "mixed_foreign":
				v.NativeServer += ";https=127.0.0.1:8888"
			case "remote":
				v.NativeServer = "192.0.2.1:21809"
			case "pac":
				pac := "https://example.invalid/proxy.pac"
				v.PAC = &pac
			case "native_pac":
				v.NativePAC = "https://example.invalid/proxy.pac"
			case "autodetect":
				v.Flags |= 8
			case "unknown_flags":
				v.Flags |= 32
			case "malformed":
				v.NativeServer += ";"
			}
			f := &fakeProxyBackend{values: v}
			p := NewProxyLease(t.TempDir())
			p.backend = f
			p.portInUse = func(port int) bool { return port == live }
			if err := p.RecoverOrphaned(); err != nil || f.writes != 0 || !sameProxy(v, f.values) {
				t.Fatal("unowned proxy changed", err)
			}
		})
	}
}

func TestOrphanOriginalIsNotRestoredAfterDisconnectOrCrash(t *testing.T) {
	for _, crash := range []bool{false, true} {
		t.Run(map[bool]string{false: "disconnect", true: "crash"}[crash], func(t *testing.T) {
			f := &fakeProxyBackend{values: legacyOrphan()}
			p := NewProxyLease(t.TempDir())
			p.backend = f
			p.portInUse = func(int) bool { return false }
			if err := p.Enable(17891); err != nil {
				t.Fatal(err)
			}
			if crash {
				next := NewProxyLease(p.dir)
				next.backend = f
				next.portInUse = p.portInUse
				p = next
			}
			if err := p.Disable(); err != nil {
				t.Fatal(err)
			}
			if f.values.Flags != 1 || *f.values.Enabled != 0 {
				t.Fatal("restored an inherited dead proxy")
			}
		})
	}
}

func TestLoopbackProxyDetectionDoesNotResetARealListener(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if !loopbackProxyPortInUse(listener.Addr().(*net.TCPAddr).Port) {
		t.Fatal("live local listener reported dead")
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	if loopbackProxyPortInUse(port) {
		t.Fatal("confirmed closed IPv4/IPv6 listener was not recognized")
	}
}

type fakeProxyBackend struct {
	values     proxyValues
	writes     int
	failNext   bool
	ownerAlive bool
}

func (f *fakeProxyBackend) read() (proxyValues, error) { return f.values, nil }
func (f *fakeProxyBackend) write(v proxyValues) error {
	f.values = v
	f.writes++
	if f.failNext {
		f.failNext = false
		return errors.New("injected apply failure")
	}
	return nil
}
func (f *fakeProxyBackend) lock() (func(), error) { return func() {}, nil }
func (f *fakeProxyBackend) alive(int, int64) bool { return f.ownerAlive }

func originalProxy() proxyValues {
	zero := uint32(0)
	server := "existing.local:8080"
	pac := "https://existing.local/config.pac"
	return proxyValues{Enabled: &zero, Server: &server, PAC: &pac, Flags: 13, NativeServer: server, NativePAC: pac}
}

func TestProxyLeaseRestoresExactOriginalAndRemovesJournal(t *testing.T) {
	f := &fakeProxyBackend{values: originalProxy()}
	p := &ProxyLease{dir: t.TempDir(), backend: f}
	original := f.values
	if err := p.Enable(17891); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.path()); err != nil {
		t.Fatal("missing crash recovery journal", err)
	}
	state, err := p.State(17891)
	if err != nil || !state.Enabled || !state.Effective {
		t.Fatal("proxy not effective", state, err)
	}
	if err = p.Disable(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.values, original) {
		t.Fatalf("original was changed: %#v", f.values)
	}
	if _, err = os.Stat(p.path()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("journal not cleared")
	}
}

func TestProxyApplyFailureRollsBackBeforeReturning(t *testing.T) {
	f := &fakeProxyBackend{values: originalProxy(), failNext: true}
	p := &ProxyLease{dir: t.TempDir(), backend: f}
	original := f.values
	if err := p.Enable(17891); err == nil {
		t.Fatal("injected failure ignored")
	}
	if !reflect.DeepEqual(f.values, original) || f.writes != 2 {
		t.Fatal("partial apply not rolled back")
	}
}

func TestProxyLeaseCrashRecoveryAndForeignOwnership(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		t.Run(map[bool]string{false: "crash", true: "foreign"}[foreign], func(t *testing.T) {
			f := &fakeProxyBackend{values: originalProxy()}
			p := &ProxyLease{dir: t.TempDir(), backend: f}
			original := f.values
			if err := p.Enable(17891); err != nil {
				t.Fatal(err)
			}
			if foreign {
				x := "http=foreign.local:9999"
				f.values.Server = &x
				f.values.NativeServer = x
			}
			before := f.values
			next := &ProxyLease{dir: p.dir, backend: f}
			if err := next.Recover(); err != nil {
				t.Fatal(err)
			}
			wanted := original
			if foreign {
				wanted = before
			}
			if !reflect.DeepEqual(f.values, wanted) {
				t.Fatal("crash recovery changed the wrong owner's settings")
			}
		})
	}
}

func TestProxyLeaseDoesNotStealLiveOwner(t *testing.T) {
	f := &fakeProxyBackend{values: originalProxy()}
	p := &ProxyLease{dir: t.TempDir(), backend: f}
	if err := p.Enable(17891); err != nil {
		t.Fatal(err)
	}
	f.ownerAlive = true
	next := &ProxyLease{dir: p.dir, backend: f}
	if err := next.Enable(17892); err == nil {
		t.Fatal("live proxy lease overwritten")
	}
	if f.writes != 1 {
		t.Fatal("new owner changed live lease")
	}
}

func TestSystemProxyReadOnly(t *testing.T) {
	p := NewProxyLease(t.TempDir())
	state, err := p.State(17891)
	if err != nil {
		t.Fatal(err)
	}
	// Read-only: do not enable/disable the actual machine's proxy here.
	t.Logf("Windows proxy readable; enabled=%t effective=%t", state.Enabled, state.Effective)
}

func TestProxyRepairKeepsInitialSnapshot(t *testing.T) {
	f := &fakeProxyBackend{values: originalProxy()}
	p := &ProxyLease{dir: t.TempDir(), backend: f}
	original := f.values
	if err := p.Enable(17891); err != nil {
		t.Fatal(err)
	}
	zero := uint32(0)
	f.values.Enabled = &zero
	f.values.Flags = 1
	if err := p.Repair(17891); err != nil {
		t.Fatal(err)
	}
	if err := p.Disable(); err != nil {
		t.Fatal(err)
	}
	if !sameProxy(f.values, original) {
		t.Fatal("repair lost initial original configuration")
	}
}
func TestProxyRepairDoesNotStealForeignSettings(t *testing.T) {
	f := &fakeProxyBackend{values: originalProxy()}
	p := &ProxyLease{dir: t.TempDir(), backend: f}
	if err := p.Enable(17891); err != nil {
		t.Fatal(err)
	}
	foreign := "foreign:9999"
	f.values.NativeServer = foreign
	before, writes := f.values, f.writes
	if err := p.Repair(17891); !errors.Is(err, ErrProxyOwnershipChanged) {
		t.Fatal(err)
	}
	if !sameProxy(f.values, before) || f.writes != writes {
		t.Fatal("foreign proxy changed")
	}
	if err := p.Disable(); err != nil {
		t.Fatal(err)
	}
	if !sameProxy(f.values, before) {
		t.Fatal("cleanup changed foreign proxy")
	}
}

package network

import (
	"context"
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestMain(m *testing.M) {
	if HandleAdapterInventory(os.Args[1:]) {
		return
	}
	os.Exit(m.Run())
}

func TestRemovalAfterInventoryStillRequiresIdentityCheck(t *testing.T) {
	for _, mode := range []string{"gone", "changed", "stuck", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			queries := 0
			changed := errors.New("replaced")
			err := waitForTUNRemoval(ctx, "owned", "original", func(name, id string) (bool, error) {
				if name != "owned" || id != "original" {
					t.Fatal("identity changed")
				}
				if queries == 0 {
					return true, nil
				}
				if mode == "changed" {
					return false, changed
				}
				return mode != "gone", nil
			}, func(ctx context.Context) {
				queries++
				if mode == "cancelled" {
					cancel()
				}
			})
			wanted := map[string]error{"changed": changed, "stuck": context.DeadlineExceeded, "cancelled": context.Canceled}[mode]
			if queries != 1 || !errors.Is(err, wanted) {
				t.Fatalf("queries=%d err=%v", queries, err)
			}
		})
	}
}

func TestTUNRemovalNeedsConfirmedAbsence(t *testing.T) {
	for _, mode := range []string{"gone", "pending", "replaced", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			changed := errors.New("different interface")
			calls := 0
			err := waitForTUNRemoval(ctx, "owned", "original", func(name, id string) (bool, error) {
				if name != "owned" || id != "original" {
					t.Fatal("lost session identity")
				}
				calls++
				switch mode {
				case "replaced":
					return false, changed
				case "cancelled":
					cancel()
					return true, nil
				}
				return mode == "pending" && calls == 1, nil
			}, func(context.Context) { t.Fatal("unneeded inventory") })
			if mode == "replaced" {
				if !errors.Is(err, changed) || calls != 1 {
					t.Fatal(err, calls)
				}
				return
			}
			if mode == "cancelled" {
				if !errors.Is(err, context.Canceled) || calls != 1 {
					t.Fatal(err, calls)
				}
				return
			}
			if err != nil || (mode == "pending" && calls != 2) || (mode == "gone" && calls != 1) {
				t.Fatal(err, calls)
			}
		})
	}
}

func TestTUNAdapterGUIDIdentity(t *testing.T) {
	id := "{023ee841-99eb-477d-8b88-ce8c97f18852}"
	if !sameAdapterID(id, strings.ToUpper(strings.Trim(id, "{}"))) {
		t.Fatal("equivalent id rejected")
	}
	for _, other := range []string{"", "invalid", "{023ee841-99eb-477d-8b88-ce8c97f18853}", "00000000-0000-0000-0000-000000000000"} {
		if sameAdapterID(id, other) || sameAdapterID(other, "") {
			t.Fatal("unproven identity accepted")
		}
	}
}

func TestTUNIdentityLookupPreservesRenamedOrReplacedInterface(t *testing.T) {
	const original = "{023ee841-99eb-477d-8b88-ce8c97f18852}"
	const other = "{023ee841-99eb-477d-8b88-ce8c97f18853}"
	for _, tc := range []struct {
		label, alias, id string
		conflict, found  bool
	}{
		{"same", "Rain-TUN-test", original, false, true},
		{"renamed", "new alias", strings.ToUpper(original), true, false},
		{"same name replacement", "Rain-TUN-test", other, true, false},
		{"missing id", "Rain-TUN-test", "", true, false},
		{"unrelated", "other", other, false, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			name, err := windows.UTF16PtrFromString(tc.alias)
			if err != nil {
				t.Fatal(err)
			}
			id, err := windows.BytePtrFromString(tc.id)
			if err != nil {
				t.Fatal(err)
			}
			a := &windows.IpAdapterAddresses{FriendlyName: name, AdapterName: id}
			actual, ready, err := matchTUNIdentity(a, "Rain-TUN-test", original)
			if (err != nil) != tc.conflict || (actual != "") != tc.found || ready {
				t.Fatalf("id=%q ready=%v err=%v", actual, ready, err)
			}
		})
	}
}

func TestTUNStartOnlyIgnoresProvenRemovedDevice(t *testing.T) {
	const name = "Rain-TUN-a0b1c2d3"
	const guid = "{dcea8b5c-a494-60ea-7565-6c4140bf5047}"
	newRow := func() *windows.IpAdapterAddresses {
		n, _ := windows.UTF16PtrFromString(name)
		id, _ := windows.BytePtrFromString(guid)
		return &windows.IpAdapterAddresses{FriendlyName: n, AdapterName: id, OperStatus: windows.IfOperStatusDown}
	}
	for _, tc := range []struct {
		label                    string
		adjust                   func(*windows.IpAdapterAddresses)
		removed, clear, conflict bool
	}{
		{"removed", nil, true, true, false},
		{"disabled or unverifiable", nil, false, false, false},
		{"operational", func(a *windows.IpAdapterAddresses) { a.OperStatus = windows.IfOperStatusUp }, true, false, false},
		{"still addressed", func(a *windows.IpAdapterAddresses) { a.FirstUnicastAddress = new(windows.IpAdapterUnicastAddress) }, true, false, false},
		{"still DNS", func(a *windows.IpAdapterAddresses) { a.FirstDnsServerAddress = new(windows.IpAdapterDnsServerAdapter) }, true, false, false},
		{"still routed", func(a *windows.IpAdapterAddresses) { a.FirstGatewayAddress = new(windows.IpAdapterGatewayAddress) }, true, false, false},
		{"replacement", func(a *windows.IpAdapterAddresses) {
			a.AdapterName, _ = windows.BytePtrFromString("{023ee841-99eb-477d-8b88-ce8c97f18852}")
		}, true, false, false},
		{"missing id", func(a *windows.IpAdapterAddresses) { a.AdapterName = nil }, true, false, true},
		{"duplicate", func(a *windows.IpAdapterAddresses) { a.Next = newRow() }, true, false, true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			row := newRow()
			if tc.adjust != nil {
				tc.adjust(row)
			}
			id, ready, err := matchTUNSnapshot(row, name, "", func(id string) bool {
				if id != guid {
					t.Fatal("looked up an unrelated device")
				}
				return tc.removed
			})
			if (err != nil) != tc.conflict || ready || (err == nil && id == "") != tc.clear {
				t.Fatalf("id=%q ready=%t err=%v", id, ready, err)
			}
		})
	}
	row := newRow()
	for _, expected := range []string{"", guid} {
		id, ready, err := matchTUNIdentity(row, name, expected)
		if err != nil || id != guid || ready {
			t.Fatal("strict inventory lost inactive row", id, ready, err)
		}
	}
}

func TestTUNAdapterWaitsForDNSOnSameInterface(t *testing.T) {
	addr := func(last byte) windows.SocketAddress {
		p := new(syscall.RawSockaddrAny)
		v := (*windows.RawSockaddrInet4)(unsafe.Pointer(p))
		v.Family = windows.AF_INET
		v.Addr = [4]byte{172, 19, 8, last}
		return windows.SocketAddress{Sockaddr: p, SockaddrLength: int32(unsafe.Sizeof(*v))}
	}
	a := &windows.IpAdapterAddresses{OperStatus: windows.IfOperStatusUp}
	if tunIPv4Ready(nil) || tunIPv4Ready(a) {
		t.Fatal("new empty adapter was ready")
	}
	a.FirstUnicastAddress = &windows.IpAdapterUnicastAddress{Address: addr(1)}
	if tunIPv4Ready(a) {
		t.Fatal("IP before DNS was ready")
	}
	a.FirstDnsServerAddress = &windows.IpAdapterDnsServerAdapter{Address: addr(3)}
	if tunIPv4Ready(a) {
		t.Fatal("wrong DNS accepted")
	}
	a.FirstDnsServerAddress.Next = &windows.IpAdapterDnsServerAdapter{Address: addr(2)}
	if !tunIPv4Ready(a) {
		t.Fatal("matching DNS was skipped")
	}
	a.OperStatus = windows.IfOperStatusDown
	if tunIPv4Ready(a) {
		t.Fatal("inactive adapter was ready")
	}
	a.OperStatus = windows.IfOperStatusUp
	a.FirstUnicastAddress.Address = addr(3)
	if tunIPv4Ready(a) {
		t.Fatal("wrong local address accepted")
	}
}

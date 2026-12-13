// Package network owns Windows network ingress for one Rain data directory.
// Node transport remains in the existing Xray process.
package network

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
)

const proxyBypass = "<local>;localhost;127.*;10.*;172.16.*;172.17.*;172.18.*;172.19.*;172.20.*;172.21.*;172.22.*;172.23.*;172.24.*;172.25.*;172.26.*;172.27.*;172.28.*;172.29.*;172.30.*;172.31.*;192.168.*"

// Optional values retain the difference between a missing registry value and
// an explicitly empty value. Restore returns that exact original state.
type proxyValues struct {
	Enabled      *uint32 `json:"enabled,omitempty"`
	Server       *string `json:"server,omitempty"`
	Bypass       *string `json:"bypass,omitempty"`
	PAC          *string `json:"pac,omitempty"`
	Flags        uint32  `json:"flags"`
	NativeServer string  `json:"nativeServer"`
	NativeBypass string  `json:"nativeBypass"`
	NativePAC    string  `json:"nativePac"`
}

type proxyBackup struct {
	PID      int         `json:"pid"`
	Started  int64       `json:"started"`
	Original proxyValues `json:"original"`
	Owned    proxyValues `json:"owned"`
}

type proxyBackend interface {
	read() (proxyValues, error)
	write(proxyValues) error
	lock() (func(), error)
	alive(int, int64) bool
}

type ProxyState struct {
	Enabled   bool
	Effective bool
	Server    string
}

// ProxyLease records the original system configuration before changing it.
// Its on-disk lease also allows the next normal launch to recover a crashed
// process, without overwriting changes made later by another proxy program.
type ProxyLease struct {
	mu        sync.Mutex
	dir       string
	backend   proxyBackend
	backup    *proxyBackup
	ports     []int
	portInUse func(int) bool
}

func NewProxyLease(dir string, ports ...int) *ProxyLease {
	return &ProxyLease{dir: dir, backend: newProxyBackend(), ports: append([]int{21808, 21809}, ports...)}
}

// Old Rain used 21808/21809; the current account may use custom ports. Never
// reset an arbitrary localhost proxy, PAC or live listener on a matching port.
func proxyEndpointPorts(server string, known []int) ([]int, bool) {
	if strings.TrimSpace(server) == "" {
		return nil, false
	}
	ports := []int{}
	for _, part := range strings.Split(server, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, false
		}
		if scheme, endpoint, ok := strings.Cut(part, "="); ok {
			switch strings.ToLower(strings.TrimSpace(scheme)) {
			case "http", "https", "socks":
			default:
				return nil, false
			}
			part = strings.TrimSpace(endpoint)
		}
		host, portText, err := net.SplitHostPort(part)
		if err != nil {
			return nil, false
		}
		if host != "127.0.0.1" && host != "::1" && !strings.EqualFold(host, "localhost") {
			return nil, false
		}
		port, err := strconv.Atoi(portText)
		if err != nil || port < 1 || port > 65535 {
			return nil, false
		}
		owned := false
		for _, candidate := range known {
			if candidate == port {
				owned = true
				break
			}
		}
		if !owned {
			return nil, false
		}
		ports = append(ports, port)
	}
	return ports, len(ports) > 0
}

func loopbackProxyPortInUse(port int) bool {
	for _, host := range []string{"127.0.0.1", "::1"} {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 150*time.Millisecond)
		if err == nil {
			conn.Close()
			return true
		}
		// Timeout/access denied is not evidence that a proxy is abandoned.
		if !proxyConnectionRefused(err) {
			return true
		}
	}
	return false
}

func (p *ProxyLease) orphanRecovery(v proxyValues) proxyValues {
	registryActive := v.Enabled != nil && *v.Enabled != 0
	nativeActive := v.Flags&2 != 0
	if !registryActive && !nativeActive {
		return v
	}
	if v.Flags & ^uint32(3) != 0 || v.NativePAC != "" || v.PAC != nil && strings.TrimSpace(*v.PAC) != "" {
		return v
	}
	ports := []int{}
	// Check both nonempty representations, including a disabled stale field,
	// so repairing one backend cannot silently overwrite a foreign endpoint.
	for _, server := range []string{v.NativeServer, func() string {
		if v.Server != nil {
			return *v.Server
		}
		return ""
	}()} {
		if server == "" {
			continue
		}
		endpoints, ok := proxyEndpointPorts(server, p.ports)
		if !ok {
			return v
		}
		ports = append(ports, endpoints...)
	}
	if registryActive && (v.Server == nil || *v.Server == "") || nativeActive && v.NativeServer == "" || len(ports) == 0 {
		return v
	}
	inUse := p.portInUse
	if inUse == nil {
		inUse = loopbackProxyPortInUse
	}
	seen := map[int]bool{}
	for _, port := range ports {
		if !seen[port] {
			seen[port] = true
			if inUse(port) {
				return v
			}
		}
	}
	zero := uint32(0)
	v.Enabled = &zero
	v.Flags = 1
	return v
}

// RecoverOrphaned additionally handles a dead Rain endpoint without a lease,
// including registry-off/native-on disagreement inherited from older builds.
func (p *ProxyLease) RecoverOrphaned() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	unlock, err := p.backend.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if err = p.recoverLocked(); err != nil {
		return err
	}
	actual, err := p.backend.read()
	if err != nil {
		return err
	}
	wanted := p.orphanRecovery(actual)
	if sameProxy(actual, wanted) {
		return nil
	}
	if err = p.backend.write(wanted); err != nil {
		return fmt.Errorf("Rain 残留代理恢复失败：%w", err)
	}
	after, err := p.backend.read()
	if err != nil {
		return err
	}
	if !sameProxy(after, wanted) {
		return fmt.Errorf("Rain 残留代理恢复核对失败")
	}
	return nil
}

func desiredProxy(port int) (proxyValues, error) {
	if port < 1 || port > 65535 {
		return proxyValues{}, fmt.Errorf("系统代理端口无效")
	}
	server := "http=127.0.0.1:" + strconv.Itoa(port) + ";https=127.0.0.1:" + strconv.Itoa(port)
	one := uint32(1)
	bypass := proxyBypass
	empty := ""
	return proxyValues{Enabled: &one, Server: &server, Bypass: &bypass, PAC: &empty, Flags: 3, NativeServer: server, NativeBypass: bypass}, nil
}

func (p *ProxyLease) path() string { return filepath.Join(p.dir, "system-proxy-lease.json") }

func (p *ProxyLease) persist(b *proxyBackup) error {
	if err := os.MkdirAll(p.dir, 0700); err != nil {
		return err
	}
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(p.dir, ".proxy-lease-")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	// A new transaction never replaces a previous lease until it is recovered.
	return replaceLeaseFile(name, p.path())
}

func (p *ProxyLease) readBackup() (*proxyBackup, error) {
	f, err := os.Open(p.path())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > 64<<10 {
		return nil, fmt.Errorf("系统代理恢复记录无效，已保留")
	}
	var b proxyBackup
	if err = json.NewDecoder(f).Decode(&b); err != nil {
		return nil, fmt.Errorf("系统代理恢复记录读取失败，已保留：%w", err)
	}
	return &b, nil
}

func sameProxy(a, b proxyValues) bool { return reflect.DeepEqual(a, b) }

// recoverLocked only touches a configuration which still has our identity.
// An unrelated application's new proxy/PAC is preserved, not "cleaned".
func (p *ProxyLease) recoverLocked() error {
	b, err := p.readBackup()
	if err != nil || b == nil {
		return err
	}
	if p.backup == nil && p.backend.alive(b.PID, b.Started) {
		return fmt.Errorf("另一个 Rain 实例仍持有系统代理")
	}
	actual, err := p.backend.read()
	if err != nil {
		return err
	}
	original := p.orphanRecovery(b.Original)
	if sameProxy(actual, original) {
		if err = os.Remove(p.path()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		p.backup = nil
		return nil
	}
	if !restorableProxy(actual, b.Original, b.Owned) {
		// The user or another application has taken ownership. Leave the new
		// settings intact, and stop claiming that this lease owns them.
		if err = os.Remove(p.path()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		p.backup = nil
		return nil
	}
	if err = p.backend.write(original); err != nil {
		return fmt.Errorf("系统代理恢复失败，恢复记录已保留：%w", err)
	}
	after, err := p.backend.read()
	if err != nil {
		return err
	}
	if !sameProxy(after, original) {
		return fmt.Errorf("系统代理恢复核对失败，恢复记录已保留")
	}
	if err = os.Remove(p.path()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	p.backup = nil
	return nil
}

// Each field may be in its original or intended state after a partially failed
// write. Any third value means another program has changed it.
func restorableProxy(a, o, n proxyValues) bool {
	eq := func(v, x, y any) bool { return reflect.DeepEqual(v, x) || reflect.DeepEqual(v, y) }
	return eq(a.Enabled, o.Enabled, n.Enabled) && eq(a.Server, o.Server, n.Server) && eq(a.Bypass, o.Bypass, n.Bypass) && eq(a.PAC, o.PAC, n.PAC) &&
		eq(a.Flags, o.Flags, n.Flags) && eq(a.NativeServer, o.NativeServer, n.NativeServer) && eq(a.NativeBypass, o.NativeBypass, n.NativeBypass) && eq(a.NativePAC, o.NativePAC, n.NativePAC)
}

func (p *ProxyLease) Recover() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	unlock, err := p.backend.lock()
	if err != nil {
		return err
	}
	defer unlock()
	return p.recoverLocked()
}

// Enable is called only after the real HTTP listener is ready.
func (p *ProxyLease) Enable(httpPort int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	wanted, err := desiredProxy(httpPort)
	if err != nil {
		return err
	}
	unlock, err := p.backend.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if p.backup != nil {
		actual, readErr := p.backend.read()
		if readErr != nil {
			return readErr
		}
		if sameProxy(actual, wanted) {
			return nil
		}
		if err = p.recoverLocked(); err != nil {
			return err
		}
	} else if err = p.recoverLocked(); err != nil {
		return err
	}
	original, err := p.backend.read()
	if err != nil {
		return err
	}
	p.ports = append(p.ports, httpPort)
	original = p.orphanRecovery(original)
	started, err := currentProcessStarted()
	if err != nil {
		return err
	}
	b := &proxyBackup{PID: os.Getpid(), Started: started, Original: original, Owned: wanted}
	if err = p.persist(b); err != nil {
		return fmt.Errorf("无法保存系统代理恢复记录，未接管：%w", err)
	}
	p.backup = b
	if err = p.backend.write(wanted); err == nil {
		var actual proxyValues
		actual, err = p.backend.read()
		if err == nil && !sameProxy(actual, wanted) {
			err = fmt.Errorf("Windows 代理状态核对失败")
		}
	}
	if err != nil {
		rollbackErr := p.recoverLocked()
		return errors.Join(fmt.Errorf("系统代理接管失败：%w", err), rollbackErr)
	}
	return nil
}

func (p *ProxyLease) Disable() error { return p.Recover() }

// Repair re-enables an owned proxy after a plain enable toggle. Unlike the
// user's explicit Enable command, it refuses to steal a new foreign proxy or
// PAC configuration selected since this lease was acquired.
var ErrProxyOwnershipChanged = errors.New("系统代理已被其他程序修改，未抢占新的代理设置")

func (p *ProxyLease) Repair(httpPort int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.backup == nil {
		return ErrProxyOwnershipChanged
	}
	wanted, err := desiredProxy(httpPort)
	if err != nil {
		return err
	}
	unlock, err := p.backend.lock()
	if err != nil {
		return err
	}
	defer unlock()
	actual, err := p.backend.read()
	if err != nil {
		return err
	}
	// Only a plain on/off change is repaired. Keep the first original snapshot.
	owned := reflect.DeepEqual(actual.Server, wanted.Server) && reflect.DeepEqual(actual.Bypass, wanted.Bypass) && reflect.DeepEqual(actual.PAC, wanted.PAC) && actual.NativeServer == wanted.NativeServer && actual.NativeBypass == wanted.NativeBypass && actual.NativePAC == wanted.NativePAC && actual.Flags&^3 == 0
	if !owned {
		return ErrProxyOwnershipChanged
	}
	if err = p.backend.write(wanted); err != nil {
		return err
	}
	after, err := p.backend.read()
	if err != nil {
		return err
	}
	if !sameProxy(after, wanted) {
		return fmt.Errorf("Windows 代理修复核对失败")
	}
	return nil
}

func (p *ProxyLease) State(httpPort int) (ProxyState, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	actual, err := p.backend.read()
	if err != nil {
		return ProxyState{}, err
	}
	wanted, err := desiredProxy(httpPort)
	if err != nil {
		return ProxyState{}, err
	}
	server := ""
	if actual.Server != nil {
		server = *actual.Server
	}
	return ProxyState{Enabled: actual.Enabled != nil && *actual.Enabled == 1, Effective: sameProxy(actual, wanted), Server: server}, nil
}

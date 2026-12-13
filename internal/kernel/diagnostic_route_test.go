package kernel

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"rain/internal/model"
	"strings"
	"testing"
	"time"
)

func routeFrame(data []byte) []byte {
	frame := make([]byte, 5)
	binary.BigEndian.PutUint32(frame[1:], uint32(len(data)))
	return append(frame, data...)
}
func routeTag(tag string) []byte {
	return append(binary.AppendUvarint([]byte{98}, uint64(len(tag))), []byte(tag)...)
}

func TestDiagnosticRouteReadOnlyWireAndStrictEvidence(t *testing.T) {
	for _, kind := range []string{"proxy", "direct", "block", "default", "unavailable", "bad-default", "conflict", "compressed", "truncated", "oversize", "missing-status", "duplicate", "wrong-wire", "bad-utf8", "cancel"} {
		t.Run(kind, func(t *testing.T) {
			p := new(http.Protocols)
			p.SetUnencryptedHTTP2(true)
			s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				encoded, _ := encodeDiagnosticRoute("http-in", "example.invalid", 443, 12345, true)
				if r.ProtoMajor != 2 || r.URL.Path != "/xray.app.router.command.RoutingService/TestRoute" || !bytes.Equal(body, routeFrame(encoded)) || r.Header.Get("TE") != "trailers" {
					t.Error("wrong or publishing RPC")
				}
				if kind == "cancel" {
					<-r.Context().Done()
					return
				}
				w.Header().Set("Content-Type", "application/grpc")
				if kind != "missing-status" {
					w.Header().Set("Trailer", "Grpc-Status, Grpc-Message")
				}
				if kind == "conflict" {
					w.Header().Set("Grpc-Status", "13")
				}
				tag := "proxy"
				if kind == "direct" || kind == "block" {
					tag = kind
				}
				frame := routeFrame(routeTag(tag))
				if kind == "compressed" {
					frame[0] = 1
				}
				if kind == "truncated" {
					frame = frame[:len(frame)-1]
				}
				if kind == "oversize" {
					frame = make([]byte, (64<<10)+1)
				}
				if kind == "duplicate" {
					frame = routeFrame(append(routeTag("proxy"), routeTag("direct")...))
				}
				if kind == "wrong-wire" {
					frame = routeFrame([]byte{96, 1})
				}
				if kind == "bad-utf8" {
					frame = routeFrame([]byte{98, 1, 255})
				}
				if kind == "default" || kind == "bad-default" || kind == "unavailable" {
					w.WriteHeader(200)
					w.(http.Flusher).Flush()
					status, msg := "2", "not enough information for making a decision"
					if kind == "bad-default" {
						msg = "something else"
					}
					if kind == "unavailable" {
						status = "12"
					}
					w.Header().Set("Grpc-Status", status)
					w.Header().Set("Grpc-Message", url.PathEscape(msg))
					return
				}
				w.Write(frame)
				if kind != "missing-status" {
					w.Header().Set("Grpc-Status", "0")
				}
			}))
			s.Config.Protocols = p
			s.Start()
			defer s.Close()
			r := DiagnosticRouteContext{APIPort: s.Listener.Addr().(*net.TCPAddr).Port, InboundTag: "http-in", DefaultOutbound: "proxy", SniffTLS: true, OutboundTypes: map[string]string{"proxy": "vless", "direct": "freedom", "block": "blackhole"}}
			ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
			defer cancel()
			got := r.Query(ctx, "https://example.invalid/", 12345)
			want := "未确认"
			switch kind {
			case "proxy", "default":
				want = "代理"
			case "direct":
				want = "直连"
			case "block":
				want = "拦截"
			}
			if got.Path != want {
				t.Fatalf("%s: %+v", kind, got)
			}
		})
	}
}

func TestDiagnosticRouteContextOnlyCommitsActiveAndCopiesConfig(t *testing.T) {
	cfg, err := ConfigWithOptions(routingNode(), model.Default().Settings, Options{Mode: "rule"})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err = withStats(cfg, 19998)
	if err != nil {
		t.Fatal(err)
	}
	route := diagnosticRouteFromConfig(cfg)
	if route == nil || route.HTTPPort != model.Default().Settings.HTTPPort || route.APIPort != 19998 || !route.SniffTLS || route.DefaultOutbound != "proxy" {
		t.Fatal("runtime config not captured", route)
	}
	active := &Manager{status: Status{Phase: Running}, diagnosticRoute: route}
	retired := &Manager{status: Status{Phase: Running}, diagnosticRoute: &DiagnosticRouteContext{HTTPPort: 1}}
	parent := &Manager{status: Status{Phase: Running}, relay: &relayedSession{active: &coreSlot{core: active}, retiring: &coreSlot{core: retired}}}
	got, ok := parent.DiagnosticRoute()
	if !ok || got.HTTPPort != route.HTTPPort {
		t.Fatal("queried nonactive core")
	}
	got.OutboundTypes["proxy"] = "freedom"
	if route.OutboundTypes["proxy"] != "socks" {
		t.Fatal("caller changed immutable running config")
	}
	parent.relay.closing = true
	if _, ok := parent.DiagnosticRoute(); ok {
		t.Fatal("closing relay reported live")
	}
	parent.relay.closing = false
	parent.relay.active = nil
	if _, ok := parent.DiagnosticRoute(); ok {
		t.Fatal("retiring core substituted")
	}
	active.status.Phase = Stopping
	if _, ok := active.DiagnosticRoute(); ok {
		t.Fatal("stopping core reported live")
	}
	for _, data := range [][]byte{nil, []byte("{}"), []byte("bad")} {
		if diagnosticRouteFromConfig(data) != nil {
			t.Fatal("accepted missing HTTP ingress")
		}
	}
}

func TestActualXrayDiagnosticRulesDefaultAndSessionCleanup(t *testing.T) {
	exe := os.Getenv("RAIN_XRAY_TEST")
	if exe == "" {
		t.Skip("requires RAIN_XRAY_TEST")
	}
	for _, mode := range []string{"global", "direct", "rule"} {
		t.Run(mode, func(t *testing.T) {
			settings := model.Default().Settings
			settings.KernelPath = exe
			settings.SOCKSPort, settings.HTTPPort = freePorts(t)
			m := New(t.TempDir(), func() {})
			m.EnableTelemetry(nil)
			defer m.Close()
			if err := m.StartWithOptions(routingNode(), settings, Options{Mode: mode, BypassPrivate: true}); err != nil {
				t.Fatal(err)
			}
			await(t, m, Running)
			r, ok := m.DiagnosticRoute()
			if !ok || r.APIPort == 0 || r.HTTPPort == settings.HTTPPort {
				t.Fatal("committed private core missing", r)
			}
			for _, target := range []string{"https://example.invalid/", "https://localhost/"} {
				got := r.Query(context.Background(), target, 12345)
				want := "代理"
				if mode == "direct" || (mode == "rule" && strings.Contains(target, "localhost")) {
					want = "直连"
				}
				if got.Path != want {
					t.Fatalf("%s: %+v", target, got)
				}
			}
			m.Stop()
			await(t, m, Idle)
			if _, ok := m.DiagnosticRoute(); ok {
				t.Fatal("stopped session retained route context")
			}
		})
	}
}

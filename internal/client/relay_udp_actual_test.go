package client

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"strconv"
	"testing"
	"time"
)

// Keep UDP's SOCKS association on the same public TCP port used by TUN.
// The relayed server reply must retain the reachable backend UDP endpoint.
func checkActualRelayUDP(t *testing.T, socks, target int) {
	t.Helper()
	echo, e := net.ListenPacket("udp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(target)))
	if e != nil {
		t.Fatal(e)
	}
	defer echo.Close()
	done := make(chan struct{})
	defer func() { echo.Close(); <-done }()
	go func() {
		defer close(done)
		b := make([]byte, 2048)
		n, a, e := echo.ReadFrom(b)
		if e == nil {
			echo.WriteTo(b[:n], a)
		}
	}()
	control, e := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(socks)), time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer control.Close()
	control.SetDeadline(time.Now().Add(3 * time.Second))
	if _, e = control.Write([]byte{5, 1, 0}); e != nil {
		t.Fatal(e)
	}
	reply := make([]byte, 2)
	if _, e = io.ReadFull(control, reply); e != nil || !bytes.Equal(reply, []byte{5, 0}) {
		t.Fatal("SOCKS greeting", reply, e)
	}
	if _, e = control.Write([]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0}); e != nil {
		t.Fatal(e)
	}
	reply = make([]byte, 10)
	if _, e = io.ReadFull(control, reply); e != nil || reply[1] != 0 || reply[3] != 1 {
		t.Fatal("SOCKS UDP endpoint", reply, e)
	}
	endpoint := &net.UDPAddr{IP: net.IP(reply[4:8]), Port: int(binary.BigEndian.Uint16(reply[8:10]))}
	if endpoint.IP.IsUnspecified() {
		endpoint.IP = net.IPv4(127, 0, 0, 1)
	}
	udp, e := net.DialUDP("udp4", nil, endpoint)
	if e != nil {
		t.Fatal(e)
	}
	defer udp.Close()
	udp.SetDeadline(time.Now().Add(3 * time.Second))
	packet := []byte{0, 0, 0, 1, 127, 0, 0, 1, byte(target >> 8), byte(target)}
	packet = append(packet, []byte("rain-real-udp")...)
	if _, e = udp.Write(packet); e != nil {
		t.Fatal(e)
	}
	result := make([]byte, 2048)
	n, e := udp.Read(result)
	if e != nil || n < 10 || !bytes.Equal(result[10:n], []byte("rain-real-udp")) {
		t.Fatal("UDP did not traverse relayed real kernel", n, e)
	}
}

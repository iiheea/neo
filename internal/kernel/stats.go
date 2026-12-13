package kernel

// Direct, read-only unary gRPC, matching Neo.Core/Core/XrayStatsClient.cs.
// No subprocess, proxy environment, generated gRPC runtime or reset=true.
import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type Counters struct{ Upload, Download uint64 }
type statsClient struct {
	http      *http.Client
	transport *http.Transport
	endpoint  string
}

func newStatsClient(port int) *statsClient {
	p := new(http.Protocols)
	p.SetUnencryptedHTTP2(true)
	t := &http.Transport{Protocols: p, DialContext: (&net.Dialer{Timeout: time.Second}).DialContext, IdleConnTimeout: 15 * time.Second}
	return &statsClient{http: &http.Client{Transport: t, Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, transport: t, endpoint: "http://127.0.0.1:" + strconv.Itoa(port) + "/xray.app.stats.command.StatsService/QueryStats"}
}
func (s *statsClient) Close() { s.transport.CloseIdleConnections() }
func (s *statsClient) Query(ctx context.Context) (Counters, error) {
	r, err := http.NewRequestWithContext(ctx, "POST", s.endpoint, bytes.NewReader(make([]byte, 5)))
	if err != nil {
		return Counters{}, err
	}
	r.Header.Set("Content-Type", "application/grpc")
	r.Header.Set("TE", "trailers")
	r.Header.Set("Grpc-Timeout", "3S")
	res, err := s.http.Do(r)
	if err != nil {
		return Counters{}, err
	}
	defer res.Body.Close()
	if res.ProtoMajor != 2 || res.StatusCode != 200 || !strings.HasPrefix(strings.ToLower(res.Header.Get("Content-Type")), "application/grpc") {
		return Counters{}, errors.New("统计接口响应无效")
	}
	const limit = 8 << 20
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return Counters{}, err
	}
	if len(b) > limit {
		return Counters{}, errors.New("统计响应过大")
	}
	status := res.Trailer.Get("Grpc-Status")
	headerStatus := res.Header.Get("Grpc-Status")
	if headerStatus != "" && headerStatus != "0" {
		return Counters{}, errors.New("统计接口返回失败状态")
	}
	if status == "" {
		status = headerStatus
	}
	if status != "0" {
		return Counters{}, fmt.Errorf("统计接口状态 %q", status)
	}
	if len(b) < 5 || b[0] != 0 || uint64(binary.BigEndian.Uint32(b[1:5])) != uint64(len(b)-5) {
		return Counters{}, errors.New("统计帧无效")
	}
	return parseCounters(b[5:])
}

// Bounded protobuf reader: reject malformed, overflowing and truncated fields;
// tolerate unknown fields only for the non-group wire types used by protobuf.
func varint(b []byte) (uint64, []byte, error) {
	v, n := binary.Uvarint(b)
	if n <= 0 {
		return 0, nil, errors.New("统计整数无效")
	}
	return v, b[n:], nil
}
func field(b []byte) (uint64, uint64, []byte, []byte, error) {
	k, rest, err := varint(b)
	if err != nil || k>>3 == 0 || k>>3 > 1<<29-1 {
		return 0, 0, nil, nil, errors.New("统计字段无效")
	}
	w := k & 7
	if w == 0 {
		v, r, e := varint(rest)
		return k >> 3, v, nil, r, e
	}
	var n uint64
	switch w {
	case 1:
		n = 8
	case 5:
		n = 4
	case 2:
		n, rest, err = varint(rest)
	default:
		err = errors.New("不支持的统计字段")
	}
	if err != nil || n > uint64(len(rest)) {
		return 0, 0, nil, nil, errors.New("统计字段截断")
	}
	return k >> 3, 0, rest[:int(n)], rest[int(n):], nil
}
func parseCounters(b []byte) (Counters, error) {
	var c Counters
	up, down := false, false
	count := 0
	for len(b) > 0 {
		wire := b[0] & 7
		id, _, data, rest, err := field(b)
		if err != nil {
			return c, err
		}
		b = rest
		if id != 1 {
			continue
		}
		if wire != 2 {
			return c, errors.New("统计记录类型无效")
		}
		count++
		if count > 100000 {
			return c, errors.New("统计记录过多")
		}
		name := ""
		var value uint64
		hasName, hasValue := false, false
		for len(data) > 0 {
			w := data[0] & 7
			k, v, s, r, e := field(data)
			if e != nil {
				return c, e
			}
			data = r
			switch k {
			case 1:
				if w != 2 || hasName || !utf8.Valid(s) {
					return c, errors.New("统计名称无效")
				}
				name = string(s)
				hasName = true
			case 2:
				if w != 0 || hasValue || v > math.MaxInt64 {
					return c, errors.New("统计计数无效")
				}
				value = v
				hasValue = true
			}
		}
		if !hasName {
			return c, errors.New("统计名称缺失")
		}
		// Proto3 omits a zero int64. A present Stat with no value is real zero.
		switch name {
		case "outbound>>>proxy>>>traffic>>>uplink":
			if up {
				return c, errors.New("重复上传计数")
			}
			c.Upload = value
			up = true
		case "outbound>>>proxy>>>traffic>>>downlink":
			if down {
				return c, errors.New("重复下载计数")
			}
			c.Download = value
			down = true
		}
	}
	if !up || !down {
		return c, errors.New("代理统计尚未就绪")
	}
	return c, nil
}

package network

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"unicode/utf8"
)

// This is the CN-only port of neo/tools/gen-rulesets.py's geosite loader,
// not a second country list. Consume the current Xray asset at TUN start so
// a core/rules update cannot leave TUN DNS on an older or reduced snapshot.
// Plain, Regex, RootDomain and Full retain Xray's matching semantics.
const maxGeoSiteBytes = 64 << 20
const maxChinaDomains = 250_000

func chinaDNSRule(path string) (map[string]any, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("找不到或无法读取内核的 geosite.dat")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() > maxGeoSiteBytes || info.Size() < 1 {
		return nil, errors.New("geosite.dat 读取失败或超过 64 MB")
	}
	// Read only the selected country payload, not the complete multi-country
	// asset. The header scan keeps all protobuf length/type checks and also
	// supports country codes placed after domain records.
	rule, parseErr := chinaDNSRuleAt(f, info.Size())
	after, statErr := f.Stat()
	if statErr != nil || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return nil, errors.New("geosite.dat 读取期间发生变化")
	}
	var extra [1]byte
	if n, e := f.ReadAt(extra[:], info.Size()); n != 0 || e != io.EOF {
		return nil, errors.New("geosite.dat 读取期间发生变化")
	}
	return rule, parseErr
}

func chinaDNSRuleBytes(b []byte) (map[string]any, error) {
	if len(b) > maxGeoSiteBytes {
		return nil, errors.New("geosite.dat 超过 64 MB")
	}
	for len(b) > 0 {
		field, wire, value, _, rest, err := geoField(b)
		if err != nil {
			return nil, err
		}
		b = rest
		if field != 1 || wire != 2 {
			continue
		}
		entry := value
		country := ""
		for len(value) > 0 {
			fn, wt, v, _, tail, e := geoField(value)
			if e != nil {
				return nil, e
			}
			if fn == 1 && wt == 2 {
				country = string(v)
				break
			}
			value = tail
		}
		if !strings.EqualFold(country, "CN") {
			continue
		}
		return chinaGeoEntry(entry)
	}
	return nil, errors.New("geosite.dat 缺少 CN 分类")
}

func chinaGeoEntry(entry []byte) (map[string]any, error) {
	var names [4][]string
	count := 0
	for len(entry) > 0 {
		fn, wt, v, _, tail, err := geoField(entry)
		if err != nil {
			return nil, err
		}
		entry = tail
		if fn != 2 || wt != 2 {
			continue
		}
		count++
		if count > maxChinaDomains {
			return nil, errors.New("CN 分类超过安全条目上限")
		}
		kind, name := uint64(0), ""
		for len(v) > 0 {
			df, dw, data, number, rest, e := geoField(v)
			if e != nil {
				return nil, e
			}
			v = rest
			if df == 1 && dw == 0 {
				kind = number
			}
			if df == 2 && dw == 2 {
				if len(data) == 0 || len(data) > 4096 || !utf8.Valid(data) {
					return nil, errors.New("CN 分类包含无效域名条件")
				}
				name = string(data)
			}
		}
		if kind > 3 || name == "" {
			return nil, errors.New("CN 分类包含未知域名类型或空条件")
		}
		if kind != 1 {
			name = strings.ToLower(name)
		}
		names[kind] = append(names[kind], name)
	}
	if count == 0 {
		return nil, errors.New("geosite.dat 的 CN 分类为空")
	}
	rule := make(map[string]any)
	for i, key := range []string{"domain_keyword", "domain_regex", "domain_suffix", "domain"} {
		if len(names[i]) != 0 {
			slices.Sort(names[i])
			rule[key] = slices.Compact(names[i])
		}
	}
	return rule, nil
}

// Decode only the four protobuf wire types used by geosite.dat. Every length
// is checked before slicing; unknown fields of these types are skipped.
func geoField(b []byte) (field, wire uint64, value []byte, number uint64, rest []byte, err error) {
	bad := func() (uint64, uint64, []byte, uint64, []byte, error) {
		return 0, 0, nil, 0, nil, errors.New("geosite.dat 格式损坏")
	}
	key, n := binary.Uvarint(b)
	if n <= 0 || key>>3 == 0 {
		return bad()
	}
	b = b[n:]
	field, wire = key>>3, key&7
	switch wire {
	case 0:
		number, n = binary.Uvarint(b)
		if n <= 0 {
			return bad()
		}
		rest = b[n:]
	case 1:
		if len(b) < 8 {
			return bad()
		}
		value, rest = b[:8], b[8:]
	case 2:
		size, used := binary.Uvarint(b)
		if used <= 0 || size > uint64(len(b)-used) {
			return bad()
		}
		b = b[used:]
		value, rest = b[:int(size)], b[int(size):]
	case 5:
		if len(b) < 4 {
			return bad()
		}
		value, rest = b[:4], b[4:]
	default:
		return bad()
	}
	return
}

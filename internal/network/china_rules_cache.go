package network

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"

	"rain/internal/store"
)

const chinaRulesCacheName = "china-dns-cache.bin"
const chinaRulesCacheHeaderSize = 80
const chinaRulesCacheMagic = "RAINCN01"

// Exactly one replaceable disk entry, no resident payload or background work.
// Both current inputs are hashed before lookup and again before use/publication;
// timestamps alone never authorize a cache hit. The owned session always gets
// a separately verified copy, so an active core never reads a replaced cache.
func cachedChinaDNSRuleSet(ctx context.Context, cacheDir, dir, compiler, kernelPath string, compile func() (string, error)) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	key, keyErr := chinaRulesInputKey(ctx, compiler, kernelPath)
	cache := filepath.Join(cacheDir, chinaRulesCacheName)
	path := filepath.Join(dir, "china-dns.srs")
	if keyErr == nil {
		if err := readChinaRulesCache(ctx, cache, path, key); err == nil {
			confirmed, err := chinaRulesInputKey(ctx, compiler, kernelPath)
			if err == nil && confirmed == key {
				return path, nil
			}
			os.Remove(path)
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	path, err := compile()
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if keyErr == nil {
		confirmed, err := chinaRulesInputKey(ctx, compiler, kernelPath)
		if err == nil && confirmed == key {
			// Cache failures must not turn a valid fresh compilation into a failed
			// connection. Its ordinary config/check/cleanup path is unchanged.
			_ = writeChinaRulesCache(ctx, cache, path, key)
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return path, nil
}

type chinaRulesContextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r chinaRulesContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

func chinaRulesInputKey(ctx context.Context, compiler, kernelPath string) ([32]byte, error) {
	h := sha256.New()
	h.Write([]byte(chinaRulesCacheMagic))
	buffer := make([]byte, 32<<10)
	for _, input := range []struct {
		path  string
		limit int64
	}{
		{filepath.Join(filepath.Dir(kernelPath), "geosite.dat"), maxGeoSiteBytes},
		{compiler, 512 << 20},
	} {
		file, err := os.Open(input.path)
		if err != nil {
			return [32]byte{}, err
		}
		before, err := file.Stat()
		if err != nil || !before.Mode().IsRegular() || before.Size() < 1 || before.Size() > input.limit {
			file.Close()
			return [32]byte{}, errors.New("国内规则缓存输入无效")
		}
		digest := sha256.New()
		n, copyErr := io.CopyBuffer(digest, chinaRulesContextReader{ctx, io.LimitReader(file, input.limit+1)}, buffer)
		after, statErr := file.Stat()
		current, pathErr := os.Stat(input.path)
		file.Close()
		if copyErr != nil {
			return [32]byte{}, copyErr
		}
		if statErr != nil || pathErr != nil || n != before.Size() || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) || !os.SameFile(before, current) || current.Size() != before.Size() || !current.ModTime().Equal(before.ModTime()) {
			return [32]byte{}, errors.New("国内规则缓存输入读取期间变化")
		}
		h.Write(digest.Sum(nil))
	}
	var key [32]byte
	copy(key[:], h.Sum(nil))
	return key, ctx.Err()
}

func readChinaRulesCache(ctx context.Context, cache, target string, key [32]byte) (err error) {
	info, err := os.Lstat(cache)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() <= chinaRulesCacheHeaderSize || info.Size() > maxGeoSiteBytes+chinaRulesCacheHeaderSize {
		return errors.New("国内规则缓存大小无效")
	}
	input, err := os.Open(cache)
	if err != nil {
		return err
	}
	defer input.Close()
	var header [chinaRulesCacheHeaderSize]byte
	if _, err = io.ReadFull(input, header[:]); err != nil {
		return err
	}
	if string(header[:8]) != chinaRulesCacheMagic || [32]byte(header[8:40]) != key || binary.LittleEndian.Uint64(header[72:]) != uint64(info.Size()-chinaRulesCacheHeaderSize) {
		return errors.New("国内规则缓存签名失效")
	}
	output, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(target)
		}
	}()
	digest := sha256.New()
	n, copyErr := io.CopyBuffer(io.MultiWriter(output, digest), chinaRulesContextReader{ctx, io.LimitReader(input, maxGeoSiteBytes+1)}, make([]byte, 32<<10))
	closeErr := output.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if n != info.Size()-chinaRulesCacheHeaderSize || [32]byte(digest.Sum(nil)) != [32]byte(header[40:72]) {
		return errors.New("国内规则缓存内容校验失败")
	}
	return ctx.Err()
}

func writeChinaRulesCache(ctx context.Context, cache, source string, key [32]byte) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > maxGeoSiteBytes {
		return errors.New("国内规则编译结果大小无效")
	}
	output, err := os.CreateTemp(filepath.Dir(cache), ".china-rules-*")
	if err != nil {
		return err
	}
	temporary := output.Name()
	defer os.Remove(temporary)
	defer output.Close()
	var header [chinaRulesCacheHeaderSize]byte
	if _, err = output.Write(header[:]); err != nil {
		return err
	}
	digest := sha256.New()
	n, err := io.CopyBuffer(io.MultiWriter(output, digest), chinaRulesContextReader{ctx, io.LimitReader(input, maxGeoSiteBytes+1)}, make([]byte, 32<<10))
	if err != nil {
		return err
	}
	if n != info.Size() {
		return errors.New("国内规则编译结果读取期间变化")
	}
	copy(header[:8], chinaRulesCacheMagic)
	copy(header[8:40], key[:])
	copy(header[40:72], digest.Sum(nil))
	binary.LittleEndian.PutUint64(header[72:], uint64(n))
	if _, err = output.WriteAt(header[:], 0); err != nil {
		return err
	}
	if err = output.Sync(); err != nil {
		return err
	}
	if err = output.Close(); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return store.ReplaceFile(temporary, cache)
}

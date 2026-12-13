package rainui

import (
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"strings"

	"rain/internal/store"

	_ "golang.org/x/image/bmp"
)

type appearance struct {
	Wallpaper string  `json:"wallpaper,omitempty"`
	Name      string  `json:"name,omitempty"`
	Dim       float64 `json:"dim"`
	Shade     float64 `json:"shade"`
	CardBlur  float64 `json:"cardBlur"`
	Collapsed bool    `json:"collapsed,omitempty"`
}

func loadAppearance(dir string) (appearance, error) {
	a := appearance{Dim: .20, Shade: .56}
	b, err := os.ReadFile(filepath.Join(dir, "appearance.json"))
	if errors.Is(err, os.ErrNotExist) {
		return a, nil
	}
	if err != nil {
		return a, err
	}
	if err = json.Unmarshal(b, &a); err != nil {
		return appearance{Dim: .20, Shade: .56}, err
	}
	a.Dim = clamp(a.Dim, 0, 1)
	a.Shade = clamp(a.Shade, 0, 1)
	a.CardBlur = clamp(a.CardBlur, 0, 1)
	if a.Wallpaper != "" && filepath.Base(a.Wallpaper) != a.Wallpaper {
		return a, fmt.Errorf("壁纸路径无效")
	}
	return a, nil
}
func saveAppearance(dir string, a appearance) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".appearance-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return store.ReplaceFile(f.Name(), filepath.Join(dir, "appearance.json"))
}

func seedAppearance(dir, source string, a appearance) error {
	if a.Wallpaper != "" {
		data, err := os.ReadFile(filepath.Join(source, "wallpapers", a.Wallpaper))
		if err != nil {
			return err
		}
		if err = os.MkdirAll(filepath.Join(dir, "wallpapers"), 0700); err != nil {
			return err
		}
		if err = os.WriteFile(filepath.Join(dir, "wallpapers", a.Wallpaper), data, 0600); err != nil {
			return err
		}
	}
	return saveAppearance(dir, a)
}
func decodeWallpaper(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if stat.Size() > 20<<20 {
		return nil, fmt.Errorf("壁纸最大为 20 MB")
	}
	cfg, format, err := image.DecodeConfig(f)
	if err != nil {
		return nil, fmt.Errorf("无法读取图片")
	}
	if format != "png" && format != "jpeg" && format != "bmp" {
		return nil, fmt.Errorf("请选择 PNG、JPEG 或 BMP 图片")
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 12000 || cfg.Height > 12000 || int64(cfg.Width)*int64(cfg.Height) > 24_000_000 {
		return nil, fmt.Errorf("图片尺寸过大")
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	src, _, err := image.Decode(f)
	if err != nil {
		return nil, err
	}
	// Preserve the accepted source pixels. Cover/mipmap sampling belongs to the
	// renderer; pre-scaling here changes detail before the viewport is known.
	return src, nil
}
func importWallpaper(dir, path string, a appearance) (appearance, image.Image, error) {
	img, err := decodeWallpaper(path)
	if err != nil {
		return a, nil, err
	}
	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".jpeg" {
		ext = ".jpg"
	}
	if ext != ".png" && ext != ".jpg" && ext != ".bmp" {
		return a, nil, fmt.Errorf("图片扩展名无效")
	}
	if err = os.MkdirAll(filepath.Join(dir, "wallpapers"), 0700); err != nil {
		return a, nil, err
	}
	src, err := os.Open(path)
	if err != nil {
		return a, nil, err
	}
	defer src.Close()
	f, err := os.CreateTemp(filepath.Join(dir, "wallpapers"), "rain-*"+ext)
	if err != nil {
		return a, nil, err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			os.Remove(tmp)
		}
	}()
	_, err = io.Copy(f, io.LimitReader(src, (20<<20)+1))
	if err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err != nil {
		return a, nil, err
	}
	if ce != nil {
		return a, nil, ce
	}
	old := a.Wallpaper
	a.Wallpaper, a.Name = filepath.Base(tmp), filepath.Base(path)
	if err = saveAppearance(dir, a); err != nil {
		return a, nil, err
	}
	ok = true
	if old != "" && old != a.Wallpaper && filepath.Base(old) == old {
		os.Remove(filepath.Join(dir, "wallpapers", old))
	}
	return a, img, nil
}

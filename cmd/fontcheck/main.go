// Command fontcheck compares every glyph's native outline and advance before
// and after font-storage changes. It does not render UI or use a GPU.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"

	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
)

type fingerprint struct {
	Path, SourceSHA256 string
	Glyphs             int
	Weights            map[string]string
}

func main() {
	out := flag.String("out", "artifacts/font-outlines.json", "Full-glyph source fingerprints")
	reference := flag.String("reference", "", "Compare against this existing eager-parser fingerprint")
	flag.Parse()
	if err := run(*out, *reference); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run(out, reference string) error {
	paths := []string{filepath.Join(os.Getenv("WINDIR"), "Fonts", "SegUIVar.ttf")}
	mono, _ := filepath.Glob(filepath.Join(os.Getenv("ProgramFiles"), "WindowsApps", "Microsoft.WindowsTerminal_*_x64__8wekyb3d8bbwe", "CascadiaMono.ttf"))
	sort.Sort(sort.Reverse(sort.StringSlice(mono)))
	if len(mono) > 0 {
		paths = append(paths, mono[0])
	}
	var results []fingerprint
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		loader, err := ot.NewLoader(bytes.NewReader(data))
		if err != nil {
			return err
		}
		maxp, err := loader.RawTable(ot.MustNewTag("maxp"))
		if err != nil || len(maxp) < 6 {
			return fmt.Errorf("invalid maxp: %s", path)
		}
		n := int(binary.BigEndian.Uint16(maxp[4:]))
		sourceHash := sha256.Sum256(data)
		r := fingerprint{Path: path, SourceSHA256: hex.EncodeToString(sourceHash[:]), Glyphs: n, Weights: map[string]string{}}
		face, err := font.ParseTTF(bytes.NewReader(data))
		if err != nil {
			return err
		}
		for _, weight := range []float32{400, 500, 550, 600, 620, 640, 660, 700, 800} {
			face.SetVariations([]font.Variation{{Tag: ot.MustNewTag("wght"), Value: weight}, {Tag: ot.MustNewTag("opsz"), Value: 10.5}})
			h := sha256.New()
			enc := json.NewEncoder(h)
			for i := range n {
				outline, ok := face.GlyphDataOutline(font.GID(i))
				if err = enc.Encode([]any{i, face.HorizontalAdvance(font.GID(i)), ok, outline}); err != nil {
					return err
				}
			}
			r.Weights[fmt.Sprint(weight)] = hex.EncodeToString(h.Sum(nil))
		}
		results = append(results, r)
	}
	if reference != "" {
		data, err := os.ReadFile(reference)
		if err != nil {
			return err
		}
		var old []fingerprint
		if err = json.Unmarshal(data, &old); err != nil {
			return err
		}
		if !reflect.DeepEqual(old, results) {
			return fmt.Errorf("font outlines or advances changed from eager parser")
		}
	}
	data, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(out), 0700); err != nil {
		return err
	}
	if err = os.WriteFile(out, data, 0600); err == nil {
		fmt.Printf("Exact glyph fingerprints saved for %d fonts, 9 weights each\n", len(results))
	}
	return err
}

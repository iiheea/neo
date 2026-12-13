//go:build windows && amd64

package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"rain/internal/vulkan"
)

func checkKageCircles(device *vulkan.Device, pack, source, out string) ([]map[string]any, error) {
	var manifest struct {
		Shaders []struct {
			Shader       string `json:"shader"`
			SourceHash   string `json:"kage_sha256"`
			VertexHash   string `json:"vert_spirv_sha256"`
			FragmentHash string `json:"frag_spirv_sha256"`
			Bytes        int    `json:"uniform_buffer_bytes"`
			Uniforms     []struct {
				Name   string `json:"name"`
				Offset int    `json:"offset_bytes"`
				Size   int    `json:"size_bytes"`
			} `json:"uniforms"`
		} `json:"shaders"`
	}
	data, err := os.ReadFile(filepath.Join(pack, "kage-spirv.json"))
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &manifest); err != nil {
		return nil, err
	}
	index := -1
	for i, s := range manifest.Shaders {
		if s.Shader == "dots.kage" {
			index = i
			break
		}
	}
	if index < 0 {
		return nil, fmt.Errorf("actual project dots shader missing from SPIR-V pack")
	}
	shader := manifest.Shaders[index]
	original, err := os.ReadFile(filepath.Join(source, "dots.kage"))
	if err != nil {
		return nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(original)) != shader.SourceHash {
		return nil, fmt.Errorf("actual dots.kage differs from compiled SPIR-V source")
	}
	vertex, err := os.ReadFile(filepath.Join(pack, "dots.vert.spv"))
	if err != nil {
		return nil, err
	}
	fragment, err := os.ReadFile(filepath.Join(pack, "dots.frag.spv"))
	if err != nil {
		return nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(vertex)) != shader.VertexHash || fmt.Sprintf("%x", sha256.Sum256(fragment)) != shader.FragmentHash {
		return nil, fmt.Errorf("project SPIR-V stage hash mismatch")
	}
	rows := []map[string]any{}
	for _, scale := range []float32{1, 1.25, 1.5, 2} {
		width := int(128 * scale)
		center, radius := float32(width)/2, 32*scale
		uniforms := make([]byte, shader.Bytes)
		set := func(name string, values []float32) bool {
			for _, u := range shader.Uniforms {
				if u.Name == name {
					if len(values)*4 > u.Size {
						return false
					}
					for i, v := range values {
						binary.LittleEndian.PutUint32(uniforms[u.Offset+i*4:], math.Float32bits(v))
					}
					return true
				}
			}
			return false
		}
		if !set("__projectionMatrix", []float32{2 / float32(width), 0, 0, 0, 0, 2 / float32(width), 0, 0, 0, 0, 1, 0, -1, -1, 0, 1}) {
			return nil, fmt.Errorf("project Kage projection uniform metadata missing")
		}
		set("__imageDstTextureSize", []float32{float32(width), float32(width)})
		set("__imageDstRegionSize", []float32{float32(width), float32(width)})
		low, high := center-radius-1, center+radius+1
		vertices := []float32{}
		for _, p := range [][2]float32{{low, low}, {low, high}, {high, low}, {high, low}, {low, high}, {high, high}} {
			vertices = append(vertices, p[0], p[1], 0, 0, 1, 1, 1, 1, (p[0]-center)/radius, (p[1]-center)/radius, radius, 0)
		}
		pixels, err := device.DrawUniformRGBA(width, width, [4]float32{}, vertex, fragment, vulkan.DrawData{Vertices: vertices, Uniforms: uniforms})
		if err != nil {
			return nil, err
		}
		empty, solid, aa := 0, 0, 0
		for i := 0; i < len(pixels); i += 4 {
			if pixels[i] != pixels[i+3] || pixels[i+1] != pixels[i+3] || pixels[i+2] != pixels[i+3] {
				return nil, fmt.Errorf("project Kage white premultiplied-color invariant failed")
			}
			switch pixels[i+3] {
			case 0:
				empty++
			case 255:
				solid++
			default:
				aa++
			}
		}
		if pixels[(width/2*width+width/2)*4+3] != 255 || pixels[3] != 0 || empty == 0 || solid == 0 || aa == 0 {
			return nil, fmt.Errorf("project Kage circle interior/exterior/AA invariant failed at DPR %v", scale)
		}
		name := fmt.Sprintf("project-kage-circle-%g", scale)
		file, err := os.OpenFile(filepath.Join(out, name+".png"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return nil, err
		}
		err = png.Encode(file, &image.RGBA{Pix: pixels, Stride: width * 4, Rect: image.Rect(0, 0, width, width)})
		closeErr := file.Close()
		if err != nil {
			return nil, err
		}
		if closeErr != nil {
			return nil, closeErr
		}
		rows = append(rows, map[string]any{"name": name, "width": width, "height": width, "dpr": scale, "actual_project_kage_sha256": shader.SourceHash, "vert_spirv_sha256": shader.VertexHash, "frag_spirv_sha256": shader.FragmentHash, "transparent_pixels": empty, "solid_pixels": solid, "analytic_aa_pixels": aa, "invariants_passed": true, "scope": "Real project Kage executed with engine-format vertices/std140 uniforms in native Vulkan. Interior, exterior, premultiplication and AA invariants; no original-reference pixel comparison.", "original_pixel_acceptance": false})
	}
	return rows, nil
}

package relay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
)

const probeNamespace = "protocol_proof"
const probeThreshold = 1024

func probeImageBits(challenge string) string {
	hash := sha256.Sum256([]byte(challenge))
	return fmt.Sprintf("%08b%08b%08b%08b", hash[0], hash[1], hash[2], hash[3])
}

// The answer is present only in the pixels. No customer image, external
// image fetch, OCR service or locally installed font is required.
func probeImage(challenge string) string {
	const cell = 40
	grid := image.NewGray(image.Rect(0, 0, cell*8, cell*4))
	draw.Draw(grid, grid.Bounds(), image.White, image.Point{}, draw.Src)
	for i, bit := range probeImageBits(challenge) {
		x, y := i%8*cell, i/8*cell
		value := uint8(240)
		if bit == '1' {
			value = 0
		}
		draw.Draw(grid, image.Rect(x+2, y+2, x+cell-2, y+cell-2), image.NewUniform(color.Gray{Y: value}), image.Point{}, draw.Src)
	}
	var output bytes.Buffer
	if png.Encode(&output, grid) != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(output.Bytes())
}

func (v probeVector) nativeFeatures(m map[string]any) {
	switch v.feature {
	case "image", "image_detail":
		part := map[string]any{"type": "input_image", "image_url": probeImage(v.challenge)}
		if v.feature == "image_detail" {
			part["detail"] = "high"
		}
		m["input"] = []any{map[string]any{"role": "user", "content": []any{part}}}
		m["instructions"] = "Read the 8-column, 4-row image, row by row from the top left. Reply with 32 digits, 1 for a black cell and 0 for a light cell."
	case "include":
		m["include"] = []string{"reasoning.encrypted_content"}
	case "tool_output_parts":
		m["input"] = []any{
			map[string]any{"type": "function_call", "call_id": "proof_call", "name": "protocol_check", "arguments": "{}"},
			map[string]any{"type": "function_call_output", "call_id": "proof_call", "output": []any{map[string]any{"type": "input_text", "text": v.challenge}}},
		}
		m["instructions"] = "Return only the text in the tool result."
	case "text.verbosity":
		m["text"] = map[string]any{"verbosity": "low"}
	case "prompt_cache_key":
		m["prompt_cache_key"] = v.challenge
	case "ext.client_metadata":
		m["client_metadata"] = map[string]string{"challenge": v.challenge}
	case "stream_options":
		m["stream"] = true
		m["stream_options"] = map[string]any{"include_obfuscation": v.obfuscate}
	case "context_management", "compact_threshold":
		setting := map[string]any{"type": "compaction"}
		if v.feature == "compact_threshold" {
			setting["compact_threshold"] = probeThreshold
			m["input"] = []any{
				map[string]any{"role": "user", "content": strings.Repeat(" token", probeThreshold+128)},
				map[string]any{"role": "assistant", "content": "Acknowledged."},
				map[string]any{"role": "user", "content": v.challenge},
			}
		}
		m["context_management"] = []any{setting}
	case "item.compaction_trigger":
		m["input"] = []any{
			map[string]any{"type": "message", "role": "user", "content": v.challenge},
			map[string]any{"type": "compaction_trigger"},
		}
	case "compaction":
		if len(v.window) > 0 {
			m["input"] = v.window
			m["instructions"] = "Acknowledge the supplied compacted window."
			if v.windowSource != "" {
				m["instructions"] = "Confirm this window by returning only " + v.challenge
			}
		}
	}
}

// Opaque window replay is an input contract. Obtain a fresh window from the
// same registered endpoint and account, then pass every item back unchanged.
// The compacted bytes live only within this probe and are never logged.
func (t *probeTarget) compactWindow(ctx context.Context, credential string, v probeVector) ([]json.RawMessage, error) {
	compact := *t
	if v.windowSource != "" {
		v = probeVector{feature: v.windowSource, challenge: "probe_" + newRequestID()}
	} else {
		p, ok := lookupProfile(t.ch, t.profile.Model, ModeResponsesCompact)
		if !ok || p.Suspended || p.Features["compaction"].Level != levelNative || p.Project != t.profile.Project || p.Deployment != t.profile.Deployment || p.Region != t.profile.Region {
			return nil, ErrProbeTarget
		}
		spec, err := modeUpstreamSpec(t.ch, ModeResponsesCompact, p.Model)
		if err != nil {
			return nil, err
		}
		compact.profile, compact.spec = p, spec
	}
	req, err := compact.build(ctx, credential, v.request(compact.profile))
	if err != nil {
		return nil, err
	}
	raw, err := compact.fetch(req, false)
	if err != nil || v.verifyResponse(raw, compact.profile.Operation) != nil {
		return nil, ErrProbeFailed
	}
	return extractProbeWindow(raw)
}

func extractProbeWindow(raw []byte) ([]json.RawMessage, error) {
	var result nativeResponse
	if json.Unmarshal(raw, &result) != nil || !validateCompactWindow(result.Output) {
		return nil, ErrProbeFailed
	}
	return result.Output, nil
}

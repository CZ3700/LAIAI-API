package relay

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/invocation"
	_ "golang.org/x/image/webp"
)

const maxImageBytes = 32 << 20

// Read dimensions before allocating the decoded bitmap. A valid signature
// or header alone is insufficient (e.g. a download cut off after IHDR).
func validImageBytes(data []byte, declared string) bool {
	if len(data) == 0 || len(data) > maxImageBytes {
		return false
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 16384 || cfg.Height > 16384 || cfg.Width*cfg.Height > 64<<20 {
		return false
	}
	if declared != "" {
		typ, _, e := mime.ParseMediaType(declared)
		if e != nil || typ != "application/octet-stream" && typ != "image/"+format {
			return false
		}
	}
	switch format {
	case "png":
		if !bytes.HasSuffix(data, []byte("IEND\xaeB\x60\x82")) {
			return false
		}
	case "jpeg":
		if !bytes.HasSuffix(data, []byte{0xff, 0xd9}) {
			return false
		}
	case "gif":
		if data[len(data)-1] != 0x3b {
			return false
		}
	case "webp":
		if len(data) < 12 || uint64(binary.LittleEndian.Uint32(data[4:8]))+8 != uint64(len(data)) {
			return false
		}
	default:
		return false
	}
	_, _, err = image.Decode(bytes.NewReader(data))
	return err == nil
}

func validImageBase64(s, declared string) bool {
	if len(s) == 0 || len(s) > base64.StdEncoding.EncodedLen(maxImageBytes) {
		return false
	}
	data, err := base64.StdEncoding.Strict().DecodeString(s)
	return err == nil && validImageBytes(data, declared)
}

var mediaTaskID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,254}$`)

type imageDelivery struct {
	raw         []byte
	count, refs int
	state, task string
}

func rawString(obj map[string]json.RawMessage, key string) string {
	var s string
	_ = json.Unmarshal(obj[key], &s)
	return s
}

func imageRefusal(raw json.RawMessage) bool {
	var info struct {
		Code   string `json:"code"`
		Reason string `json:"finish_reason"`
		Prompt struct {
			Reason string `json:"blockReason"`
		} `json:"promptFeedback"`
		Candidates []struct {
			Reason string `json:"finishReason"`
		} `json:"candidates"`
		Output struct {
			Code   string `json:"code"`
			Reason string `json:"finish_reason"`
		} `json:"output"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &info)
	blocked := func(reason string) bool {
		switch strings.ToUpper(reason) {
		case "SAFETY", "IMAGE_SAFETY", "BLOCKLIST", "PROHIBITED_CONTENT", "IMAGE_PROHIBITED_CONTENT", "CONTENT_FILTER", "CONTENT_POLICY_VIOLATION", "RECITATION", "IMAGE_RECITATION":
			return true
		}
		return false
	}
	if blocked(info.Code) || blocked(info.Reason) || blocked(info.Prompt.Reason) || blocked(info.Output.Code) || blocked(info.Output.Reason) || blocked(info.Error.Code) {
		return true
	}
	for _, candidate := range info.Candidates {
		if blocked(candidate.Reason) {
			return true
		}
	}
	return false
}

func imageTask(obj map[string]json.RawMessage) (id string, failed bool) {
	status := strings.ToLower(rawString(obj, "task_status"))
	if status == "" {
		status = strings.ToLower(rawString(obj, "status"))
	}
	switch status {
	case "failed", "failure", "error", "cancelled", "canceled", "rejected", "expired":
		return "", true
	case "accepted", "submitted", "pending", "queued", "processing", "starting", "running", "in_progress", "":
		id = rawString(obj, "task_id")
		if id == "" && status != "" {
			id = rawString(obj, "id")
		}
		if mediaTaskID.MatchString(id) {
			return id, false
		}
	}
	return "", false
}

// Validate before committing any headers. Keep the original bytes and
// extensions when no conversion/filtering is necessary, including native
// responses. A partial batch never returns to the dispatch loop.
func classifyImages(raw []byte, want int, native bool, now time.Time, format string) imageDelivery {
	bad := imageDelivery{state: "image_invalid"}
	var obj, output, dataObject map[string]json.RawMessage
	if want < 1 || json.Unmarshal(raw, &obj) != nil || obj == nil {
		return bad
	}
	failure := func() imageDelivery {
		if imageRefusal(raw) {
			return imageDelivery{state: "image_refused", raw: raw}
		}
		return bad
	}
	_ = json.Unmarshal(obj["output"], &output)
	if data := obj["data"]; len(data) > 0 && data[0] == '{' {
		_ = json.Unmarshal(data, &dataObject)
	}
	var pending string
	for _, part := range []map[string]json.RawMessage{obj, output, dataObject} {
		task, failed := imageTask(part)
		if failed || mediaBusinessError(part) {
			return failure()
		}
		if task != "" {
			if pending != "" && pending != task {
				return bad
			}
			pending = task
		}
	}
	if pending != "" {
		return imageDelivery{state: "image_pending", task: pending, raw: raw}
	}
	var entries []json.RawMessage
	nested := !presentJSON(obj["data"]) && presentJSON(output["results"])
	src := obj["data"]
	if nested {
		src = output["results"]
	}
	if presentJSON(src) && json.Unmarshal(src, &entries) != nil {
		return bad
	}
	var valid []json.RawMessage
	references := 0
	for _, entry := range entries {
		if len(valid) >= want {
			break
		}
		var asset map[string]json.RawMessage
		if json.Unmarshal(entry, &asset) != nil || mediaBusinessError(asset) {
			continue
		}
		ref, b64 := rawString(asset, "url"), rawString(asset, "b64_json")
		switch {
		case ref != "" && b64 == "" && format != "b64_json":
			if !validMediaURL(ref) {
				continue
			}
			references++
		case b64 != "" && ref == "" && format != "url":
			if !validImageBase64(b64, rawString(asset, "mime_type")) {
				continue
			}
		default:
			continue
		}
		valid = append(valid, entry)
	}
	count := len(valid)
	if count > 0 {
		switch {
		case nested && !native:
			raw, _ = json.Marshal(map[string]any{"data": valid, "created": now.Unix()})
		case count != len(entries):
			filtered, _ := json.Marshal(valid)
			if nested {
				output["results"] = filtered
				obj["output"], _ = json.Marshal(output)
			} else {
				obj["data"] = filtered
			}
			raw, _ = json.Marshal(obj)
		}
	} else if candidates := obj["candidates"]; presentJSON(candidates) && format != "url" {
		var list []json.RawMessage
		if json.Unmarshal(candidates, &list) != nil {
			return bad
		}
		if native {
			items, changed := scanGeminiImages(list, want, true)
			count = len(items)
			if changed && count > 0 {
				obj["candidates"], _ = json.Marshal(list)
				raw, _ = json.Marshal(obj)
			}
		} else {
			items := extractGeminiInlineImages(list, want)
			count = len(items)
			if count > 0 {
				raw, _ = json.Marshal(map[string]any{"data": items, "created": now.Unix()})
			}
		}
	}
	if count == 0 {
		return failure()
	}
	state := "complete"
	if count < want {
		state = "partial"
	}
	return imageDelivery{state: state, count: count, refs: references, raw: raw}
}

func (r *Relay) prepareImages(c *gin.Context, inv *invocation.Invocation, holdID uint64, finish func(string, int, string), raw []byte, want int, format string) imageDelivery {
	path := c.Request.URL.Path
	native := path != "/v1/images/generations" && path != "/v1/images/edits" && path != "/v1/images/variations"
	result := classifyImages(raw, want, native, r.Now(), strings.ToLower(format))
	return r.prepareImageDelivery(c, inv, holdID, finish, result, native)
}

// Rejected or empty batches release their hold immediately. A verified
// batch remains in the handler until the charge has been reconciled.
func (r *Relay) prepareImageDelivery(c *gin.Context, inv *invocation.Invocation, holdID uint64, finish func(string, int, string), result imageDelivery, native bool) imageDelivery {
	attempt := c.MustGet(forwardKey).(*forwardAttempt)
	if result.count > 0 {
		if result.state == "partial" {
			attempt.delivery = "partial"
		}
		inv.UsageSource = invocation.UsageSourceUpstream
		c.Header("X-LAIAI-Delivery", result.state)
		c.Header("X-LAIAI-Image-References", strconv.Itoa(result.refs))
		return result
	}
	attempt.delivery = "none"
	r.release(holdID)
	inv.UpstreamErrorCode = result.state
	code := http.StatusBadGateway
	message := "upstream did not return a valid image"
	switch result.state {
	case "image_refused":
		code = http.StatusBadRequest
		message = "image was refused"
		c.Header("X-LAIAI-Delivery", "refused")
		if native {
			code = http.StatusOK
		}
	case "image_pending":
		code = http.StatusAccepted
		c.Header("X-LAIAI-Delivery", "pending")
	}
	switch {
	case native && code < 400:
		c.Data(code, "application/json", result.raw)
	case code == http.StatusAccepted:
		c.JSON(code, gin.H{"id": result.task, "status": "pending", "code": result.state})
	default:
		c.JSON(code, gin.H{"error": gin.H{"message": message, "code": result.state, "type": "image_error"}})
	}
	finish(invocation.StatusUpstreamError, code, result.state)
	return result
}

func (d imageDelivery) writeJSON(c *gin.Context) {
	if completeJSONWire(c.Writer) != nil {
		writeForwardJSON(c, d.raw)
		return
	}
	// A custom writer owns its framing. Never force its final flush.
	attempt := c.MustGet(forwardKey).(*forwardAttempt)
	c.Data(http.StatusOK, "application/json", d.raw)
	attempt.bodyWritten = attempt.wire.writeErr == nil && c.Request.Context().Err() == nil &&
		len(d.raw) > 0 && attempt.wire.bytes == int64(len(d.raw))
}

func (d imageDelivery) brief() string {
	if d.state == "partial" {
		return d.state
	}
	return ""
}

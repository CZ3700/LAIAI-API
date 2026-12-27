package task

import (
	"net/http"
	"strings"
)

// Generic task clients can reach the same built-in adaptors. Reject unbound
// account references there too, before asset conversion, holds or dispatch.
func creativeReferencesBound(provider string, in *SubmitInput) bool {
	switch provider {
	case "suno":
		for name := range in.Params {
			switch creativeField(name) {
			case "taskid", "parentid", "clipid", "continueclipid", "uploadid", "sourceclipid":
				return false
			}
		}
	case "midjourney":
		return mjReferenceBound(in)
	}
	return true
}

func mjReferenceBound(in *SubmitInput) bool {
	action := strings.TrimPrefix(in.Model, mjModelPrefix)
	if in.creativeVersion == "mjproxy-v1" {
		action = in.Action
	}
	for name := range in.Params {
		switch creativeField(name) {
		case "taskid":
			if name != "taskId" || in.parent == nil || in.Params[name] != in.parent.UpstreamTaskID {
				return false
			}
		case "customid":
			if name != "customId" || action != "action" {
				return false
			}
		case "content":
			if action != "simple-change" {
				return false
			}
		case "parentid", "jobid", "messageid", "accountfilter", "accountid", "instanceid":
			return false
		}
	}
	requiresParent := action == "change" || action == "modal" || action == "simple-change" || action == "action" || action == "video"
	if in.parent == nil {
		return !requiresParent
	}
	parent := in.parent
	if !requiresParent && action != "edits" {
		return false
	}
	if parent.Status != StatusSucceeded || parent.Provider != "midjourney" || parent.TaskID != in.ParentID ||
		parent.OrgID != in.OrgID || parent.APIKeyID != in.APIKeyID {
		return false
	}
	if parent.ChannelID != in.PinChannelID || parent.ChannelConfigID != in.PinChannelConfigID || parent.CredentialID != in.PinCredentialID ||
		mjMode(parseTaskRequestMeta(parent.RequestMetaJSON).InboundPath) != mjMode(in.InboundPath) {
		return false
	}
	if action == "simple-change" {
		id, model := mjSimpleCommand(strField(in.Params, "content"))
		return id == parent.UpstreamTaskID && model == in.Model
	}
	return in.Params["taskId"] == parent.UpstreamTaskID
}

func creativeField(name string) string {
	name = strings.ReplaceAll(name, "_", "")
	return strings.ToLower(strings.ReplaceAll(name, "-", ""))
}

// The provider may also read --fast, --relax or --turbo from a prompt.
// A contradictory flag must not silently change a pinned mode.
func mjPromptMatches(mode, prompt string) bool {
	if mode == "" {
		return true
	}
	for field := range strings.FieldsSeq(prompt) {
		switch strings.ToLower(field) {
		case "--fast", "--relax", "--turbo":
			if !strings.EqualFold(field[2:], mode[1:]) {
				return false
			}
		}
	}
	return true
}

// Unlike an arbitrary error page, a structured 400/422 refusal can release
// a hold. Apply the same size, trailing-data and duplicate checks to it.
// encoding/json matches struct fields case-insensitively, at every depth.
func readCreativeReceipt(resp *http.Response, limit int64) ([]byte, error) {
	raw, _, err := readCreativeObject(resp, limit)
	return raw, err
}

func readCreativeObject(resp *http.Response, limit int64) ([]byte, map[string]any, error) {
	raw, obj, err := readBoundedTaskObject(resp.Body, limit)
	if err != nil {
		return nil, nil, err
	}
	if !uniqueCreativeFields(obj) {
		return nil, nil, errRemoteConflict
	}
	return raw, obj, nil
}

func uniqueCreativeFields(value any) bool {
	switch fields := value.(type) {
	case map[string]any:
		seen := make(map[string]bool, len(fields))
		for name, field := range fields {
			folded := strings.ToUpper(strings.ToLower(name))
			if seen[folded] || !uniqueCreativeFields(field) {
				return false
			}
			seen[folded] = true
		}
	case []any:
		for _, item := range fields {
			if !uniqueCreativeFields(item) {
				return false
			}
		}
	}
	return true
}

package relay

import (
	"encoding/json"
	"strings"
)

// Calls with the same name can run concurrently. The output index and item
// ID must agree for every fragment and for the terminal snapshot. Keep
// complete arguments until then so a later event cannot replace a call.
type nativeCall struct {
	id, name, callID, kind    string
	args                      strings.Builder
	added, argsDone, itemDone bool
}

type nativeCalls struct {
	byIndex map[int]*nativeCall
	byItem  map[string]int
	bytes   int
}

func (calls *nativeCalls) call(index *int, id, kind string) (*nativeCall, error) {
	if index == nil || *index < 0 || *index > 65535 || id == "" || len(id) > 256 {
		return nil, errStreamReadFail
	}
	if calls.byIndex == nil {
		calls.byIndex = make(map[int]*nativeCall)
		calls.byItem = make(map[string]int)
	}
	if prior, ok := calls.byItem[id]; ok && prior != *index {
		return nil, errStreamReadFail
	}
	if call := calls.byIndex[*index]; call != nil {
		if call.id != id || call.kind != kind {
			return nil, errStreamReadFail
		}
		return call, nil
	}
	if len(calls.byIndex) >= 1024 {
		return nil, errStreamReadFail
	}
	call := &nativeCall{id: id, kind: kind}
	calls.byIndex[*index] = call
	calls.byItem[id] = *index
	return call, nil
}

func (calls *nativeCalls) append(call *nativeCall, delta string) error {
	if call.argsDone || call.itemDone || len(delta) > maxRequestBodySize-calls.bytes {
		return errStreamReadFail
	}
	calls.bytes += len(delta)
	call.args.WriteString(delta)
	return nil
}

// If there were no deltas, the first complete event supplies the arguments.
// Once any fragments arrive, require them to be a complete matching document.
func (calls *nativeCalls) complete(call *nativeCall, arguments string) error {
	if call.kind == "function_call" && !validToolArguments(arguments) {
		return errStreamReadFail
	}
	if call.args.Len() == 0 && !call.argsDone && !call.itemDone {
		return calls.append(call, arguments)
	}
	if call.args.String() != arguments {
		return errStreamReadFail
	}
	return nil
}

func (item *responseItem) validToolIdentity() bool {
	return strings.TrimSpace(item.CallID) != "" && strings.TrimSpace(item.Name) != ""
}

// Custom tools consume an arbitrary string. A function instead supplies a
// JSON object encoded as a string. Never count one as proof of the other.
func customToolInput(raw json.RawMessage) (string, error) {
	var input string
	if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &input) != nil {
		return "", errStreamReadFail
	}
	return input, nil
}

func (item *responseItem) toolPayload() (string, error) {
	if item.Kind == "custom_tool_call" {
		return customToolInput(item.Input)
	}
	return item.Arguments, nil
}

func (calls *nativeCalls) validateTool(ev *nativeEvent) error {
	switch ev.Type {
	case "response.function_call_arguments.delta", "response.function_call_arguments.done",
		"response.custom_tool_call_input.delta", "response.custom_tool_call_input.done":
		kind := "function_call"
		if strings.HasPrefix(ev.Type, "response.custom_tool_call_input.") {
			kind = "custom_tool_call"
		}
		call, err := calls.call(ev.Index, ev.ItemID, kind)
		if err != nil || call.itemDone || call.argsDone || ev.CallID != "" && call.callID != "" && ev.CallID != call.callID {
			return errStreamReadFail
		}
		if ev.CallID != "" {
			call.callID = ev.CallID
		}
		if strings.HasSuffix(ev.Type, ".delta") {
			var delta string
			if len(ev.Delta) == 0 || ev.Delta[0] != '"' || json.Unmarshal(ev.Delta, &delta) != nil {
				return errStreamReadFail
			}
			return calls.append(call, delta)
		}
		if ev.Name != "" && call.name != "" && ev.Name != call.name {
			return errStreamReadFail
		}
		if call.name == "" {
			call.name = ev.Name
		}
		payload := ev.Arguments
		if kind == "custom_tool_call" {
			payload, err = customToolInput(ev.Input)
			if err != nil {
				return err
			}
		}
		if err := calls.complete(call, payload); err != nil {
			return err
		}
		call.argsDone = true
	case "response.output_item.added", "response.output_item.done":
		var item responseItem
		if json.Unmarshal(ev.Item, &item) != nil || item.Kind == "" {
			return errStreamReadFail
		}
		if ev.ItemID != "" && ev.ItemID != item.ID || ev.CallID != "" && ev.CallID != item.CallID {
			return errStreamReadFail
		}
		if item.Kind != "function_call" && item.Kind != "custom_tool_call" {
			if ev.Index != nil && calls.byIndex[*ev.Index] != nil {
				return errStreamReadFail
			}
			return nil
		}
		if item.Status != "" && item.Status != "completed" && !(ev.Type == "response.output_item.added" && item.Status == "in_progress") {
			return errStreamReadFail
		}
		call, err := calls.call(ev.Index, item.ID, item.Kind)
		if err != nil || call.itemDone || !item.validToolIdentity() || !call.matches(&item) {
			return errStreamReadFail
		}
		payload, err := item.toolPayload()
		if err != nil {
			return err
		}
		call.callID, call.name = item.CallID, item.Name
		if ev.Type == "response.output_item.added" {
			if call.added || call.args.Len() != 0 {
				return errStreamReadFail
			}
			call.added = true
			return calls.append(call, payload)
		}
		if err := calls.complete(call, payload); err != nil {
			return err
		}
		call.itemDone = true
	}
	return nil
}

func (call *nativeCall) matches(item *responseItem) bool {
	return item.Kind == call.kind && item.ID == call.id && (call.name == "" || item.Name == call.name) && (call.callID == "" || item.CallID == call.callID)
}

func (calls *nativeCalls) validateOutput(output []json.RawMessage) error {
	for index, call := range calls.byIndex {
		var item responseItem
		if index >= len(output) || json.Unmarshal(output[index], &item) != nil || !call.matches(&item) {
			return errStreamReadFail
		}
		payload, err := item.toolPayload()
		if err != nil {
			return err
		}
		if err := calls.complete(call, payload); err != nil {
			return err
		}
	}
	return nil
}

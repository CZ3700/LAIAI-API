package relay

import (
	"encoding/json"
	"strings"
)

// Calls with the same name can run concurrently. The output index and item
// ID must agree for every fragment and for the terminal snapshot. Keep
// complete arguments until then so a later event cannot replace a call.
type nativeCall struct {
	id, name, callID          string
	args                      strings.Builder
	added, argsDone, itemDone bool
}

type nativeCalls struct {
	byIndex map[int]*nativeCall
	byItem  map[string]int
	bytes   int
}

func (calls *nativeCalls) call(index *int, id string) (*nativeCall, error) {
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
		if call.id != id {
			return nil, errStreamReadFail
		}
		return call, nil
	}
	if len(calls.byIndex) >= 1024 {
		return nil, errStreamReadFail
	}
	call := &nativeCall{id: id}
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
	if !validToolArguments(arguments) {
		return errStreamReadFail
	}
	if call.args.Len() == 0 {
		return calls.append(call, arguments)
	}
	if call.args.String() != arguments {
		return errStreamReadFail
	}
	return nil
}

func (calls *nativeCalls) validateTool(ev *nativeEvent) error {
	switch ev.Type {
	case "response.function_call_arguments.delta", "response.function_call_arguments.done":
		call, err := calls.call(ev.Index, ev.ItemID)
		if err != nil || call.itemDone || call.argsDone {
			return errStreamReadFail
		}
		if ev.Type == "response.function_call_arguments.delta" {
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
		if err := calls.complete(call, ev.Arguments); err != nil {
			return err
		}
		call.argsDone = true
	case "response.output_item.added", "response.output_item.done":
		var item responseItem
		if json.Unmarshal(ev.Item, &item) != nil || item.Kind == "" {
			return errStreamReadFail
		}
		if item.Kind != "function_call" {
			if ev.Index != nil && calls.byIndex[*ev.Index] != nil {
				return errStreamReadFail
			}
			return nil
		}
		call, err := calls.call(ev.Index, item.ID)
		if err != nil || call.itemDone || item.CallID == "" || item.Name == "" || !call.matches(&item) {
			return errStreamReadFail
		}
		call.callID, call.name = item.CallID, item.Name
		if ev.Type == "response.output_item.added" {
			if call.added || call.args.Len() != 0 {
				return errStreamReadFail
			}
			call.added = true
			return calls.append(call, item.Arguments)
		}
		if err := calls.complete(call, item.Arguments); err != nil {
			return err
		}
		call.itemDone = true
	}
	return nil
}

func (call *nativeCall) matches(item *responseItem) bool {
	return item.Kind == "function_call" && item.ID == call.id && (call.name == "" || item.Name == call.name) && (call.callID == "" || item.CallID == call.callID)
}

func (calls *nativeCalls) validateOutput(output []json.RawMessage) error {
	for index, call := range calls.byIndex {
		var item responseItem
		if index >= len(output) || json.Unmarshal(output[index], &item) != nil || !call.matches(&item) {
			return errStreamReadFail
		}
		if err := calls.complete(call, item.Arguments); err != nil {
			return err
		}
	}
	return nil
}

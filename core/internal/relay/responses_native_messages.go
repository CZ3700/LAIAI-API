package relay

import (
	"encoding/json"
	"strings"
)

// Text, refusal and tool streams can be interleaved. Their independent
// identities are (output_index, item_id, content_index), never arrival order.
type nativePart struct {
	Kind    string  `json:"type"`
	Text    *string `json:"text"`
	Refusal *string `json:"refusal"`
}

func (p nativePart) value() *string {
	switch p.Kind {
	case "output_text":
		if p.Refusal == nil {
			return p.Text
		}
	case "refusal":
		if p.Text == nil {
			return p.Refusal
		}
	}
	return nil
}

func (item *responseItem) messageParts() ([]nativePart, error) {
	var parts []nativePart
	if item.Kind != "message" || item.Role != "" && item.Role != "assistant" || item.Status != "" && item.Status != "completed" ||
		json.Unmarshal(item.Content, &parts) != nil || len(parts) == 0 {
		return nil, errStreamReadFail
	}
	for _, p := range parts {
		if p.value() == nil {
			return nil, errStreamReadFail
		}
	}
	return parts, nil
}

type nativeText struct {
	kind                            string
	text                            strings.Builder
	added, fragment, done, partDone bool
}
type nativeMessage struct {
	id          string
	parts       map[int]*nativeText
	added, done bool
}
type nativeMessages struct {
	messages     map[int]*nativeMessage
	identities   map[string]int
	bytes, parts int
}

func (m *nativeMessages) message(index *int, id string) (*nativeMessage, error) {
	if index == nil || *index < 0 || *index > 65535 || id == "" || len(id) > 256 {
		return nil, errStreamReadFail
	}
	if m.messages == nil {
		m.messages = map[int]*nativeMessage{}
		m.identities = map[string]int{}
	}
	if existing, ok := m.identities[id]; ok && existing != *index {
		return nil, errStreamReadFail
	}
	if msg := m.messages[*index]; msg != nil {
		if msg.id != id || msg.done {
			return nil, errStreamReadFail
		}
		return msg, nil
	}
	if len(m.messages) >= 4096 {
		return nil, errStreamReadFail
	}
	msg := &nativeMessage{id: id, parts: map[int]*nativeText{}}
	m.messages[*index] = msg
	m.identities[id] = *index
	return msg, nil
}

func (m *nativeMessages) text(msg *nativeMessage, index int, kind string) (*nativeText, error) {
	if index < 0 || index > 65535 {
		return nil, errStreamReadFail
	}
	if p := msg.parts[index]; p != nil {
		if p.kind != kind {
			return nil, errStreamReadFail
		}
		return p, nil
	}
	if m.parts >= 65536 {
		return nil, errStreamReadFail
	}
	p := &nativeText{kind: kind}
	msg.parts[index] = p
	m.parts++
	return p, nil
}

func (m *nativeMessages) accumulate(p *nativeText, v string, final bool) error {
	if final && (p.done || p.partDone || p.fragment || p.text.Len() > 0) {
		if p.text.String() != v {
			return errStreamReadFail
		}
		return nil
	}
	if p.done || p.partDone || len(v) > maxRequestBodySize-m.bytes {
		return errStreamReadFail
	}
	m.bytes += len(v)
	p.text.WriteString(v)
	return nil
}

// Some endpoints emit only a snapshot. Once any fragments are present every
// later done/terminal snapshot must agree, including the content type.
func (m *nativeMessages) verifySnapshot(msg *nativeMessage, item *responseItem) error {
	if item.ID != msg.id {
		return errStreamReadFail
	}
	parts, err := item.messageParts()
	if err != nil || msg.done && len(msg.parts) != len(parts) {
		return errStreamReadFail
	}
	for index := range msg.parts {
		if index >= len(parts) {
			return errStreamReadFail
		}
	}
	for i, part := range parts {
		p, err := m.text(msg, i, part.Kind)
		if err != nil || m.accumulate(p, *part.value(), true) != nil {
			return errStreamReadFail
		}
		p.partDone = true
	}
	msg.done = true
	return nil
}

func (m *nativeMessages) validateMessage(ev *nativeEvent) error {
	switch ev.Type {
	case "response.output_item.added", "response.output_item.done":
		var item responseItem
		if json.Unmarshal(ev.Item, &item) != nil {
			return errStreamReadFail
		}
		if item.Kind != "message" {
			if ev.Index != nil && m.messages[*ev.Index] != nil {
				return errStreamReadFail
			}
			return nil
		}
		msg, err := m.message(ev.Index, item.ID)
		if err != nil {
			return err
		}
		if ev.Type == "response.output_item.done" {
			return m.verifySnapshot(msg, &item)
		}
		if msg.added || len(msg.parts) != 0 || item.Role != "" && item.Role != "assistant" || item.Status != "" && item.Status != "in_progress" && item.Status != "completed" {
			return errStreamReadFail
		}
		msg.added = true
		var parts []nativePart
		if len(item.Content) > 0 && json.Unmarshal(item.Content, &parts) != nil {
			return errStreamReadFail
		}
		for i, part := range parts {
			p, err := m.text(msg, i, part.Kind)
			if err != nil || part.value() == nil || m.accumulate(p, *part.value(), false) != nil {
				return errStreamReadFail
			}
		}
		return nil
	case "response.output_text.delta", "response.output_text.done", "response.refusal.delta", "response.refusal.done", "response.content_part.added", "response.content_part.done":
	default:
		return nil
	}
	msg, err := m.message(ev.Index, ev.ItemID)
	if err != nil {
		return err
	}
	index := 0
	if ev.ContentIndex != nil {
		index = *ev.ContentIndex
	}
	if strings.HasPrefix(ev.Type, "response.content_part.") {
		var part nativePart
		if json.Unmarshal(ev.Part, &part) != nil || part.value() == nil {
			return errStreamReadFail
		}
		p, err := m.text(msg, index, part.Kind)
		if err != nil || p.partDone {
			return errStreamReadFail
		}
		if ev.Type == "response.content_part.added" {
			if p.added || p.fragment || p.done || p.text.Len() != 0 {
				return errStreamReadFail
			}
			p.added = true
			return m.accumulate(p, *part.value(), false)
		}
		if err := m.accumulate(p, *part.value(), true); err != nil {
			return err
		}
		p.partDone = true
		return nil
	}
	kind, raw := "output_text", ev.Text
	if strings.HasPrefix(ev.Type, "response.refusal.") {
		kind, raw = "refusal", ev.Refusal
	}
	p, err := m.text(msg, index, kind)
	if err != nil || p.done || p.partDone {
		return errStreamReadFail
	}
	done := strings.HasSuffix(ev.Type, ".done")
	if !done {
		raw = ev.Delta
	}
	var text *string
	if json.Unmarshal(raw, &text) != nil || text == nil {
		return errStreamReadFail
	}
	if err := m.accumulate(p, *text, done); err != nil {
		return err
	}
	p.done = done
	p.fragment = true
	return nil
}
func (m *nativeMessages) validateMessages(res *nativeResponse) error {
	for index, msg := range m.messages {
		if index >= len(res.Output) {
			return errStreamReadFail
		}
		item, err := res.terminalItem(res.Output[index])
		if err != nil || m.verifySnapshot(msg, &item) != nil {
			return errStreamReadFail
		}
	}
	return nil
}

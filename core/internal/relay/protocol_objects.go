package relay

import (
	"fmt"
	"maps"
	"slices"
)

// Only inspect positions whose protocol semantics dereference another object.
// Schema examples, function arguments, signatures and metadata remain opaque.
func (e *protocolEnvelope) inspectPromptVariables(raw any) *protocolProblem {
	if raw == nil {
		return nil
	}
	variables, ok := raw.(map[string]any)
	if !ok {
		return invalidField("prompt.variables")
	}
	for _, name := range slices.Sorted(maps.Keys(variables)) {
		if len(name) == 0 || len(name) > 128 {
			return invalidField("prompt.variables")
		}
		value := variables[name]
		if _, ok := value.(string); ok {
			continue
		}
		if issue := e.inspectEmbeddedPart(value, "prompt.variables."+name); issue != nil {
			return issue
		}
	}
	return nil
}

func (e *protocolEnvelope) inspectEmbeddedPart(raw any, path string) *protocolProblem {
	part, _ := raw.(map[string]any)
	b := protocolBlock{Kind: stringValue(part["type"])}
	switch b.Kind {
	case "input_text", "input_file", "input_image", "input_audio":
		return e.inspectPart(&b, part, path)
	}
	return invalidField(path + ".type")
}

func (e *protocolEnvelope) inspectToolOutput(raw any, path string) *protocolProblem {
	if _, ok := raw.(string); ok {
		return nil
	}
	parts, ok := raw.([]any)
	if !ok || len(parts) == 0 {
		return invalidField(path)
	}
	e.require("tool_output_parts", path)
	for i, v := range parts {
		if issue := e.inspectEmbeddedPart(v, fmt.Sprintf("%s[%d]", path, i)); issue != nil {
			return issue
		}
	}
	return nil
}

func (e *protocolEnvelope) inspectTools(raw any, path string, depth int) *protocolProblem {
	tools, ok := raw.([]any)
	if !ok || depth > 4 || len(tools) > 1024 {
		return invalidField(path)
	}
	for i, rawTool := range tools {
		tool, _ := rawTool.(map[string]any)
		field := fmt.Sprintf("%s[%d]", path, i)
		kind := stringValue(tool["type"])
		if kind == "" {
			return invalidField(field + ".type")
		}
		if kind != "function" {
			e.require("tools."+kind, field+".type")
		}
		e.require("tools", field+".type")
		switch kind {
		case "function":
			e.requireKnownFields(field, tool, "type", "name", "parameters", "strict", "description")
			if stringValue(tool["name"]) == "" {
				return invalidField(field + ".name")
			}
			if strict := tool["strict"]; strict != nil {
				e.noVendorBridge(field + ".strict")
				if _, ok := strict.(bool); !ok {
					return invalidField(field + ".strict")
				}
			}
			if params := tool["parameters"]; params != nil {
				if _, ok := params.(map[string]any); !ok {
					return invalidField(field + ".parameters")
				}
			}
		case "namespace", "allowed_tools":
			if issue := e.inspectTools(tool["tools"], field+".tools", depth+1); issue != nil {
				return issue
			}
		case "mcp":
			for _, k := range []string{"authorization", "headers"} {
				if tool[k] != nil {
					return invalidField(field + "." + k)
				}
			}
			key := "server_url"
			if tool["connector_id"] != nil {
				if tool["server_url"] != nil {
					return invalidField(field + ".connector_id")
				}
				key = "connector_id"
			}
			if issue := e.reference("mcp", stringValue(tool[key]), field+"."+key); issue != nil {
				return issue
			}
		case "code_interpreter":
			switch v := tool["container"].(type) {
			case string:
				if issue := e.reference("container", v, field+".container"); issue != nil {
					return issue
				}
			case map[string]any:
				if v["type"] != "auto" {
					return invalidField(field + ".container.type")
				}
				if ids := v["file_ids"]; ids != nil {
					e.require("file", field+".container.file_ids")
					if issue := e.inspectReferenceList("file", ids, field+".container.file_ids"); issue != nil {
						return issue
					}
				}
			default:
				return invalidField(field + ".container")
			}
		case "image_generation":
			if tool["input_image_mask"] != nil {
				mask, _ := tool["input_image_mask"].(map[string]any)
				if issue := e.inspectPart(&protocolBlock{Kind: "input_image"}, mask, field+".input_image_mask"); issue != nil {
					return issue
				}
			}
		case "file_search":
			if issue := e.inspectReferenceList("vector_store", tool["vector_store_ids"], field+".vector_store_ids"); issue != nil {
				return issue
			}
		}
	}
	return nil
}

func (e *protocolEnvelope) inspectReferenceList(kind string, raw any, path string) *protocolProblem {
	ids, ok := raw.([]any)
	if !ok || len(ids) == 0 {
		return invalidField(path)
	}
	for j, id := range ids {
		if issue := e.reference(kind, stringValue(id), fmt.Sprintf("%s[%d]", path, j)); issue != nil {
			return issue
		}
	}
	return nil
}

package relay

import (
	"context"
	"slices"
	"strings"

	"github.com/laiai/laiai-next/core/internal/identity"
)

const ModeGeminiGenerate RelayMode = "gemini.generate_content"

// A resource name identifies an object in an upstream project. A text probe
// verifies the target, not ownership of the resource. The owner additionally
// needs an explicit, versioned grant on this exact single-account endpoint.
func (e *protocolEnvelope) googleReferences(v *vendorIngress) *protocolProblem {
	if val, ok := v.input["cachedContent"]; ok {
		name := stringValue(val)
		id, ok := strings.CutPrefix(name, "cachedContents/")
		if v.interactions || !ok || !validGoogleModel(id) {
			return invalidField("cachedContent")
		}
		if err := e.reference("gemini.cachedContent", name, "cachedContent"); err != nil {
			return err
		}
	}
	return nil
}

func (r *Relay) googleResourceDecision(ch *Channel, model string, key *identity.APIKey, e *protocolEnvelope) protocolDecision {
	v := e.vendor
	decision := v.decision(ch, e)
	p, ok := lookupProfileVersion(ch, r.ResolveUpstreamModel(ch, model), ModeGeminiGenerate, v.version)
	if len(e.objects) == 0 && !ok {
		return decision
	}
	denied := protocolDecision{level: levelUnsupported, missing: "operation"}
	if len(e.objects) > 0 {
		denied.missing = e.objects[0].param
		if len(activeProtocolAccounts(ch)) != 1 {
			return denied
		}
	}
	if decision.level != levelNative {
		return denied
	}
	if !ok || p.Features["text"].Level != levelNative || !r.directProtocolTarget(ch, model, p, e.inboundPath) {
		return denied
	}
	if v.stream && p.Features["stream"].Level != levelNative {
		return protocolDecision{level: levelUnsupported, missing: "stream"}
	}
	for _, obj := range e.objects {
		grant := ProtocolObjectGrant{OrgID: key.OrgID, KeyID: key.ID, Type: obj.kind, Digest: obj.digest}
		if !slices.Contains(p.ObjectGrants, grant) {
			return denied
		}
	}
	return protocolDecision{level: levelNative, profile: p}
}

// A probe uses only a fresh synthetic prompt. It never fetches a real
// customer's cache object, even if an administrator supplied a grant.
func (t *probeTarget) checkGenerate(ctx context.Context, credential, feature string) error {
	challenge := "probe_" + newRequestID()
	stream := feature == "stream"
	in := map[string]any{"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "Reply with exactly " + challenge}}}}}
	v := vendorIngress{family: "gemini", version: t.profile.Version, input: in, stream: stream}
	req, err := v.googleRequest(ctx, t.ch, credential, t.profile.Model, false)
	if err != nil {
		return err
	}
	raw, err := t.fetch(req, stream)
	if err != nil {
		return err
	}
	s := googleOutputForChoices(1)
	var text strings.Builder
	consume := func(_ string, data []byte) error {
		obj, ok := strictObject(data)
		if !ok || s.generate(obj, &protocolEvent{}) != nil {
			return ErrProbeFailed
		}
		candidates, _ := obj["candidates"].([]any)
		for _, candidate := range candidates {
			item, _ := candidate.(map[string]any)
			content, _ := item["content"].(map[string]any)
			parts, _ := content["parts"].([]any)
			for _, part := range parts {
				p, _ := part.(map[string]any)
				if p["thought"] == true {
					continue
				}
				text.WriteString(stringValue(p["text"]))
				if text.Len() > len(challenge)+32 {
					return ErrProbeFailed
				}
			}
		}
		return nil
	}
	if stream {
		err = probeSSE(raw, consume)
	} else {
		err = consume("", raw)
	}
	if err != nil || !s.final || s.u.FinishReason != "stop" || strings.TrimSpace(text.String()) != challenge {
		return ErrProbeFailed
	}
	return nil
}

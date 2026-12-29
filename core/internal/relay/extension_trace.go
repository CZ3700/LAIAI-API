package relay

// TraceAdapterVersion names the exact signed package selected for this call.
// Never derive it from the provider, response body or a fresh registry lookup.
func (e *ExtensionCall) TraceAdapterVersion() string {
	if e == nil || e.adapter == nil {
		return ""
	}
	m := &e.adapter.manifest
	if !releaseName.MatchString(m.Version) {
		return ""
	}
	switch m.Driver {
	case "js":
		return "plugin-" + m.Version
	case "mapping":
		return "mapping-" + m.Version
	}
	return ""
}

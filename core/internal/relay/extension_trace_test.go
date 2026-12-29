package relay

import "testing"

func TestTraceAdapterVersion(t *testing.T) {
	for _, tc := range []struct{ driver, version, want string }{
		{"mapping", "1.0.0", "mapping-1.0.0"},
		{"js", "2.30.1", "plugin-2.30.1"},
		{"unknown", "2.0.0", ""},
		{"js", "1.0.0?private", ""},
	} {
		call := &ExtensionCall{adapter: &compiledAdapter{}}
		call.adapter.manifest.Driver, call.adapter.manifest.Version = tc.driver, tc.version
		if got := call.TraceAdapterVersion(); got != tc.want {
			t.Errorf("driver %q: got %q want %q", tc.driver, got, tc.want)
		}
	}
	if (*ExtensionCall)(nil).TraceAdapterVersion() != "" || (&ExtensionCall{}).TraceAdapterVersion() != "" {
		t.Error("missing release acquired a version")
	}
}

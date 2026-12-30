package forward

import (
	"encoding/json"
	"testing"
)

func TestM01NativeBooleanNumbers(t *testing.T) {
	for _, tc := range []struct {
		v    any
		want bool
	}{
		{json.Number("0"), false}, {json.Number("-0.0"), false}, {json.Number("1"), true},
		{json.Number("1e-2"), true}, {json.Number("1e500"), false}, {float64(1), true}, {"0", false},
	} {
		if JSONTruthy(tc.v) != tc.want {
			t.Errorf("unexpected flag for %v", tc.v)
		}
	}
}

package task

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestM01ExactNativeNumbers(t *testing.T) {
	const raw = `{"duration":8,"fps":24.0,"resolution":"1080p","fixture":{"id":9007199254740993,"opaque":0.12345678901234567891,"exponent":1e-20}}`
	legacy, err := decodeTaskObject([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	native, err := decodeTaskMap([]byte(raw), true)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(native)
	if err != nil {
		t.Fatal(err)
	}
	for _, literal := range []string{"9007199254740993", "0.12345678901234567891", "1e-20"} {
		if !strings.Contains(string(b), literal) {
			t.Errorf("numeric field %s lost in %s", literal, b)
		}
	}
	if _, ok := jsonFloat("8"); ok {
		t.Fatal("accepted quoted numeric input")
	}
	if a, b := (aliTask{}).EstimateOutputTokens("", nil, legacy), (aliTask{}).EstimateOutputTokens("", nil, native); a != b || a != 8000000 {
		t.Fatalf("price %d vs %d", a, b)
	}
	ark := volcengineTask{}
	if left, right := ark.EstimateOutputTokens("", nil, legacy), ark.EstimateOutputTokens("", nil, native); left != right || right <= 0 {
		t.Fatalf("Ark estimate legacy %d native %d", left, right)
	}
	for _, bad := range []string{`{"a":1e500}`, `{"a":[{"x":1,"\u0078":2}]}`, `{"a":1}{}`} {
		if _, err := decodeTaskMap([]byte(bad), true); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestM01TaskNumbersPreserveEstimates(t *testing.T) {
	for _, tc := range []struct {
		name    string
		ad      Adaptor
		example string
	}{
		{"vidu", viduTask{}, `{"duration":10.0,"resolution":"720p"}`},
		{"hailuo", hailuoTask{}, `{"duration":1e1}`},
		{"kling", klingTask{}, `{"duration":10.0,"mode":"pro"}`},
		{"sora", soraTask{}, `{"seconds":12.0}`},
		{"sora-duration", soraTask{}, `{"duration":8.0}`},
		{"veo", veoTask{}, `{"durationSeconds":4.0}`},
		{"veo-sora", veoTask{}, `{"seconds":4e0}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			legacy, err := decodeTaskObject([]byte(tc.example))
			if err != nil {
				t.Fatal(err)
			}
			exact, err := decodeTaskMap([]byte(tc.example), true)
			if err != nil {
				t.Fatal(err)
			}
			left, right := tc.ad.EstimateOutputTokens("model", nil, legacy), tc.ad.EstimateOutputTokens("model", nil, exact)
			if left <= 0 || left != right {
				t.Fatalf("before=%d after=%d", left, right)
			}
		})
	}
}

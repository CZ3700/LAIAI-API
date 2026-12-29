package v1compat

import (
	"testing"

	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/shopspring/decimal"
)

func TestMarketplaceLegacyAudioDisplayUnits(t *testing.T) {
	tts := decimal.RequireFromString("0.015")
	transcription := decimal.RequireFromString("0.000007")
	for _, tt := range []struct {
		price relay.ModelPrice
		rule  string
		rate  decimal.Decimal
	}{
		{relay.ModelPrice{TTSPer1KChars: tts}, "characters", decimal.RequireFromString("0.15")},
		{relay.ModelPrice{TranscriptionPerCall: transcription}, "fixed", transcription},
		{relay.ModelPrice{PerCallUSD: transcription, TTSPer1KChars: tts}, "fixed", transcription},
	} {
		dto := billingDTOFromPrice(&tt.price)
		got, ok := dto["fixed_rate"].(decimal.Decimal)
		if !ok || dto["billing_type"] != pricing.BillingTypeRequests || dto["billing_rule"] != tt.rule || !got.Equal(tt.rate) {
			t.Errorf("expected %s at %s, got %+v", tt.rule, tt.rate, dto)
		}
	}
}

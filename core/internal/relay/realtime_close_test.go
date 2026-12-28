package relay

import (
	"fmt"
	"io"
	"testing"

	"github.com/gorilla/websocket"
)

func TestM13CloseAfterDelivery(t *testing.T) {
	eof := fmt.Errorf("socket: %w", &websocket.CloseError{Code: websocket.CloseAbnormalClosure, Text: io.ErrUnexpectedEOF.Error()})
	client := classifyWSClose(eof, "client")
	provider := classifyWSClose(eof, "upstream")
	other := classifyWSClose(&websocket.CloseError{Code: websocket.CloseAbnormalClosure, Text: "reset"}, "client")
	if client != "client_eof" || provider != "upstream_read_error" || other != "client_read_error" {
		t.Fatalf("close classifications client=%s provider=%s other=%s", client, provider, other)
	}
	for _, tc := range []struct {
		cause                        string
		admitted, settled, delivered int
		cancelled                    bool
		result                       string
		code                         int
	}{
		{client, 2, 2, 2, false, "completed", 200},
		{client, 0, 0, 0, false, "cancelled", 499},
		{client, 2, 2, 1, false, "cancelled", 499},
		{client, 2, 1, 1, false, "cancelled", 499},
		{client, 2, 1, 2, false, "cancelled", 499},
		{client, 1, 1, 1, true, "cancelled", 499},
		{provider, 1, 1, 1, false, "failed", 502},
		{other, 1, 1, 1, false, "cancelled", 499},
		{"client_idle_timeout", 1, 1, 1, false, "cancelled", 499},
		{"client_write_failed", 1, 1, 1, false, "cancelled", 499},
		{"upstream_closed", 1, 1, 1, false, "completed", 200},
		{"client_closed", 0, 0, 0, false, "closed", 101},
	} {
		state := realtimeTurns{session: &realtimeSession{seq: tc.settled}, next: tc.admitted, delivered: tc.delivered, cancelled: tc.cancelled}
		if result, _, code := state.close(tc.cause); result != tc.result || code != tc.code {
			t.Errorf("%+v got %s %d", tc, result, code)
		}
	}
}

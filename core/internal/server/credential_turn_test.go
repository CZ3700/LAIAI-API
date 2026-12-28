package server

import (
	"github.com/gorilla/websocket"
	"github.com/laiai/laiai-next/core/internal/relay"
	"testing"
)

// Pausing a key happens in a different process, without an update to
// channels. The open connection may not start a new generation.
func TestM13PausedMidSession(t *testing.T) {
	r, cli, calls := realtimeKeyRig(t, false)
	issue := func() {
		t.Helper()
		if err := cli.WriteJSON(map[string]any{"type": "response.create"}); err != nil {
			t.Fatal(err)
		}
	}
	issue()
	if _, _, err := cli.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	var target relay.CredentialTarget
	if err := r.peer.Raw(`SELECT c.id channel_id,k.id credential_id FROM channels c JOIN channel_credentials k ON c.id=k.channel_id WHERE c.name='rt'`).Scan(&target).Error; err != nil || target.CredentialID == 0 {
		t.Fatalf("credential target %v %+v", err, target)
	}
	manager := r.other.srv.credentialLeases
	if err := manager.Enroll(t.Context(), target, relay.CredentialAPIKey, "test", "private", 0); err != nil {
		t.Fatal(err)
	}
	if err := manager.ChangeState(t.Context(), target, 1, "paused"); err != nil {
		t.Fatal(err)
	}
	issue()
	_, _, err := cli.ReadMessage()
	if !websocket.IsCloseError(err, websocket.ClosePolicyViolation) || calls.Load() != 1 {
		t.Fatalf("paused credential reused: calls %d err %v", calls.Load(), err)
	}
}

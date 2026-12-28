package relay

import (
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"net/http"
	"testing"
)

func TestE04DispatchObservations(t *testing.T) {
	db, peer := credentialTestPools(t)
	if err := peer.Exec(`INSERT INTO channels(id,name,provider,base_url,credential_enc,status,owner_org_id)
  VALUES(21,'test','openai','https://fixture.invalid','mirror',1,0)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := peer.Exec(`INSERT INTO channel_credentials(id,channel_id,credential_enc,status) VALUES (421,21,'first',1)`).Error; err != nil {
		t.Fatal(err)
	}
	q := &primaryReadCount{Interface: logger.Discard}
	traced := db.Session(&gorm.Session{Logger: q})
	ctx := t.Context()
	var ch Channel
	if err := peer.Take(&ch, 21).Error; err != nil {
		t.Fatal(err)
	}
	var dispatch CredentialDispatch
	check := func(id uint64, code int, wantRead bool) {
		t.Helper()
		q.reads.Store(0)
		dispatch.Record(ctx, traced, &ch, id, "m", "first", &http.Response{StatusCode: code})
		if (q.reads.Load() > 0) != wantRead {
			t.Errorf("id %d, status %d, reads %d", id, code, q.reads.Load())
		}
	}
	check(421, 200, true)
	for _, pool := range []bool{false, true} {
		if pool {
			if err := peer.Exec(`INSERT INTO channel_credentials(id,channel_id,credential_enc,status) VALUES (422,21,'inactive',0)`).Error; err != nil {
				t.Fatal(err)
			}
		}
		if err := dispatch.Validate(ctx, traced, &ch, 22, 421, "m", "first"); err != nil {
			t.Fatal(err)
		}
		if (dispatch.unmanaged.ChannelID == 0) != pool {
			t.Fatal("incorrect authority check path")
		}
		for _, code := range []int{101, 200, 202, 204} {
			check(421, code, false)
		}
		for _, code := range []int{401, 429} {
			check(421, code, true)
		}
		check(422, 200, true)
		if err := dispatch.Validate(ctx, traced, &ch, 22, 421, "m", "changed"); err == nil {
			t.Fatal("invalid binding accepted")
		}
		check(421, 200, true)
	}
}

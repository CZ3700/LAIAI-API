package ark

import (
	"testing"
	"time"
)

func TestManagedCredentialAssetConversion(t *testing.T) {
	db := openArkTestDB(t)
	if err := db.Exec("INSERT INTO channel_configs(id,name,base_url,api_key_enc,status) VALUES(9,'asset','https://fixture.invalid','synthetic',1)").Error; err != nil {
		t.Fatal(err)
	}
	binding := &UpstreamAssetBinding{SourceType: "channel", ChannelConfigID: 9}
	if _, err := buildBindingCreateAssetFn(t.Context(), db, nil, nil, binding, time.Second); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE credential_leases(config_id INTEGER PRIMARY KEY); INSERT INTO credential_leases(config_id) VALUES(9)").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := buildBindingCreateAssetFn(t.Context(), db, nil, nil, binding, time.Second); err == nil {
		t.Fatal("asset conversion read managed credentials without a dispatch grant")
	}
}

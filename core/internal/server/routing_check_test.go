package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"gorm.io/gorm"
)

func TestR01RoutingCheckReadOnly(t *testing.T) {
	db := routingMaintenanceDB(t)
	for _, query := range []string{
		`INSERT INTO channel_configs(id,name) VALUES (9811,'private-sample')`,
		`INSERT INTO channels(id,name,provider,base_url,models,user_groups_csv,config_json) VALUES
		  (9801,'private-sample','openai','https://private.invalid','one,one,two','partner,partner','{"sub_channels":[9811]}'),
		  (9802,'disabled','openai','https://old.invalid','disabled,removed','other','{"sub_channels":[]}')`,
		`INSERT INTO channel_models(channel_id,model,enabled) VALUES (9802,'disabled',0)`,
		`INSERT INTO channel_groups(channel_id,group_name,status) VALUES (9802,'old',0)`,
		`INSERT INTO model_rule_bindings(model) VALUES ('one')`,
	} {
		if err := db.Exec(query).Error; err != nil {
			t.Fatal(err)
		}
	}
	checking, observed := true, false
	// Check the database's actual transaction mode, not only the GORM options.
	if err := db.Callback().Query().Before("gorm:query").Register("test:routing-check", func(tx *gorm.DB) {
		if !checking || observed {
			return
		}
		var readOnly, isolation string
		err := tx.Statement.ConnPool.QueryRowContext(tx.Statement.Context,
			`SELECT current_setting('transaction_read_only'), current_setting('transaction_isolation')`).
			Scan(&readOnly, &isolation)
		if err != nil || readOnly != "on" || isolation != "repeatable read" {
			t.Errorf("mode=%q/%q err=%v", readOnly, isolation, err)
		}
		observed = true
	}); err != nil {
		t.Fatal(err)
	}
	first, err := InspectRoutingMaintenance(t.Context(), db)
	checking = false
	if err != nil || !observed || first.Blocked() || first.GroupRows != 1 || first.ModelRows != 2 ||
		first.TargetRows != 1 || first.DisabledModelSets != 1 || first.IgnoredModelNames != 1 ||
		first.MissingUIDs == 0 || first.MissingMIDs == 0 {
		t.Fatalf("unexpected preview: %+v err=%v observed=%v", first, err, observed)
	}
	raw, err := json.Marshal(first)
	if err != nil || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "partner") {
		t.Fatal("check must contain aggregate counts only")
	}
	second, err := InspectRoutingMaintenance(t.Context(), db)
	if err != nil || second != first {
		t.Fatalf("preview made changes: %+v %+v %v", first, second, err)
	}
	if err := RunRoutingMaintenance(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	after, err := InspectRoutingMaintenance(t.Context(), db)
	if err != nil || after.Blocked() || after.GroupRows+after.ModelRows+after.TargetRows+after.MissingUIDs+after.MissingMIDs != 0 ||
		after.DisabledModelSets != 1 || after.IgnoredModelNames != 1 {
		t.Fatalf("preview did not predict applied changes: %+v err=%v", after, err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := InspectRoutingMaintenance(canceled, db); err == nil {
		t.Fatal("canceled check reported success")
	}
}

func TestR01RoutingCheckMissingTarget(t *testing.T) {
	db := routingMaintenanceDB(t)
	if err := db.Exec(`INSERT INTO channels(id,name,provider,base_url,models,config_json) VALUES
		(9803,'orphan','openai','https://test.invalid','shared','{"sub_channels":[9812]}')`).Error; err != nil {
		t.Fatal(err)
	}
	p, err := InspectRoutingMaintenance(t.Context(), db)
	if err != nil || !p.Blocked() || p.MissingTargets != 1 || p.TargetRows != 0 {
		t.Fatalf("orphan target: %+v %v", p, err)
	}
	if err := RunRoutingMaintenance(t.Context(), db); err == nil {
		t.Fatal("missing child accepted")
	}
	var count int64
	if err := db.Table("channel_models").Where("channel_id=9803").Count(&count).Error; err != nil || count != 0 {
		t.Fatal("backfill failed to roll back")
	}
	if err := db.Exec(`INSERT INTO channel_sub_targets(channel_id,config_id) VALUES (9803,9813)`).Error; err != nil {
		t.Fatal(err)
	}
	p, err = InspectRoutingMaintenance(t.Context(), db)
	if err != nil || !p.Blocked() || p.MissingTargets != 1 || p.TargetRows != 0 {
		t.Fatalf("missing existing target must override stale configuration: %+v %v", p, err)
	}
}

func TestR01RoutingCheckInvalidTargets(t *testing.T) {
	db := routingMaintenanceDB(t)
	if err := db.Exec(`INSERT INTO channels(id,name,provider,base_url,config_json) VALUES
		(9804,'orphan','openai','https://test.invalid','{"sub_channels":"private-sample"}')`).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := InspectRoutingMaintenance(t.Context(), db); err == nil || strings.Contains(err.Error(), "private-sample") {
		t.Fatal("malformed child configuration must fail without returning stored values")
	}
}

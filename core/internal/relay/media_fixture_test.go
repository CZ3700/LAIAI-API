package relay

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/laiai/laiai-next/core/internal/crypto"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const mediaTestKey = "sk-laiai-test-only-media"

// Minimal isolated schema for exercising the actual HTTP/WS handlers, including
// route pinning, encrypted credentials, quota and the ledger. No external keys.
const mediaTestDDL = `
CREATE TABLE organizations(id INTEGER PRIMARY KEY, status INTEGER, group_name TEXT, credit_shards INTEGER);
INSERT INTO organizations VALUES(1,1,'default',1);
CREATE TABLE api_keys(id INTEGER PRIMARY KEY,org_id INTEGER,user_id INTEGER,status INTEGER,key_hash TEXT,tpm_limit INTEGER DEFAULT 0,quota_limit NUMERIC DEFAULT 0,used_amount NUMERIC DEFAULT 0,
 daily_quota_limit NUMERIC DEFAULT -1,weekly_quota_limit NUMERIC DEFAULT -1,monthly_quota_limit NUMERIC DEFAULT -1,
 daily_quota_used NUMERIC DEFAULT 0,weekly_quota_used NUMERIC DEFAULT 0,monthly_quota_used NUMERIC DEFAULT 0,
 last_reset_day TEXT,last_reset_week TEXT,last_reset_month TEXT,last_used_at DATETIME,updated_at DATETIME);
CREATE TABLE users(id INTEGER PRIMARY KEY,status INTEGER);
CREATE TABLE org_members(id INTEGER PRIMARY KEY,user_id INTEGER,org_id INTEGER);
CREATE TABLE ext_settings(name TEXT,value TEXT);
CREATE TABLE channels(id INTEGER PRIMARY KEY, name TEXT, provider TEXT, base_url TEXT, credential_enc TEXT, models TEXT,
 weight INTEGER DEFAULT 1, priority INTEGER DEFAULT 0, status INTEGER DEFAULT 1, model_mapping TEXT,
 owner_org_id INTEGER DEFAULT 0, strict_response INTEGER DEFAULT 1, config_json TEXT,suggest_disable_reason TEXT);
CREATE TABLE channel_credentials(id INTEGER PRIMARY KEY, channel_id INTEGER, status INTEGER DEFAULT 1, credential_enc TEXT);
CREATE TABLE model_prices(id INTEGER PRIMARY KEY,model TEXT,input_usd_per_1m NUMERIC, output_usd_per_1m NUMERIC,
 image_usd NUMERIC,tts_usd_per_1k_chars NUMERIC, transcription_usd_per_call NUMERIC,audio_input_usd_per_1m NUMERIC,audio_output_usd_per_1m NUMERIC);
INSERT INTO model_prices VALUES(1,'alias',1,2,0.04,0.015,0.006,5,10);
CREATE TABLE ledger_accounts(id INTEGER PRIMARY KEY, org_id INTEGER,type TEXT,shard INTEGER,posted_balance NUMERIC DEFAULT 0,
 held_amount NUMERIC DEFAULT 0,created_at DATETIME,updated_at DATETIME,UNIQUE(org_id,type,shard));
CREATE TABLE ledger_journal(id INTEGER PRIMARY KEY,idempotency_key TEXT UNIQUE,account_id INTEGER,kind TEXT,
 delta NUMERIC,balance_after NUMERIC,hold_id INTEGER,ref_type TEXT,ref_id TEXT,reason TEXT,created_at DATETIME);
CREATE TABLE ledger_holds(id INTEGER PRIMARY KEY,idempotency_key TEXT UNIQUE,account_id INTEGER,amount NUMERIC,captured_amount NUMERIC DEFAULT 0,
 status INTEGER DEFAULT 0,ref_type TEXT,ref_id TEXT,expires_at DATETIME,created_at DATETIME,updated_at DATETIME);
`

type mediaGateway struct {
	*Relay
	*httptest.Server
	wsSessions atomic.Int64
}

func newMediaGateway(t *testing.T, provider, actualModel, cfg string, handler http.HandlerFunc) *mediaGateway {
	t.Helper()
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	keyring, err := crypto.NewKeyring("fixture:"+base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{42}, 32)), "fixture")
	if err != nil {
		t.Fatal(err)
	}
	secured, err := keyring.Encrypt("fixture-provider")
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		if e := db.Exec(q, args...).Error; e != nil {
			t.Fatal(e)
		}
	}
	exec(mediaTestDDL)
	exec("INSERT INTO api_keys (id,org_id,status,key_hash) VALUES(1,1,1,?)", identity.KeyHash(mediaTestKey))
	mapping, _ := json.Marshal(map[string]string{"alias": actualModel})
	exec(`INSERT INTO channels(id,name,provider,base_url,credential_enc,models,model_mapping,config_json) VALUES(1,'local',?,?,?,'alias',?,?)`, provider, upstream.URL, secured, string(mapping), cfg)
	if err = db.Transaction(func(tx *gorm.DB) error {
		account, e := ledger.EnsureAccount(tx, 1, ledger.AccountUserCredit)
		if e != nil {
			return e
		}
		_, _, e = ledger.Post(tx, ledger.PostInput{AccountID: account.ID, Kind: ledger.KindCredit, Delta: decimal.NewFromInt(10), IdempotencyKey: "fixture"})
		return e
	}); err != nil {
		t.Fatal(err)
	}
	r := New(db, keyring, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(r.Client.CloseIdleConnections)
	engine := gin.New()
	for path, handle := range map[string]gin.HandlerFunc{
		"/v1/images/generations": r.HandleImages, "/v1/images/edits": r.HandleImageEdits, "/v1/images/variations": r.HandleImageVariations,
		"/api/v1/services/aigc/multimodal-generation/generation": r.HandleImages,
		"/v1/audio/speech": r.HandleAudioSpeech, "/v1/audio/transcriptions": r.HandleAudioTranscription, "/v1/audio/translations": r.HandleAudioTranslation,
		"/v1/embeddings": r.HandleEmbeddings, "/v1/rerank": r.HandleRerank,
		"/api/v3/embeddings/multimodal":                   r.HandleEmbeddings,
		"/api/v1/services/rerank/text-rerank/text-rerank": r.HandleRerank,
	} {
		engine.POST(path, handle)
	}
	g := &mediaGateway{Relay: r}
	engine.GET("/v1/realtime", func(c *gin.Context) {
		g.wsSessions.Add(1)
		defer g.wsSessions.Add(-1)
		r.HandleRealtime(c)
	})
	engine.POST("/api/v3/tts/unidirectional/sse", r.HandleAudioSpeech)
	server := httptest.NewServer(engine)
	t.Cleanup(server.Close)
	g.Server = server
	return g
}

func (g *mediaGateway) post(t *testing.T, ctx context.Context, path, ct string, body []byte) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.URL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+mediaTestKey)
	req.Header.Set("Content-Type", ct)
	resp, err := g.Server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func (g *mediaGateway) checkCost(t *testing.T, expected string) {
	t.Helper()
	var account ledger.Account
	if err := g.DB.First(&account).Error; err != nil {
		t.Fatal(err)
	}
	if !account.HeldAmount.IsZero() || !account.PostedBalance.Equal(decimal.NewFromInt(10).Sub(decimal.RequireFromString(expected))) {
		t.Fatalf("balance=%s held=%s expected cost=%s", account.PostedBalance, account.HeldAmount, expected)
	}
}

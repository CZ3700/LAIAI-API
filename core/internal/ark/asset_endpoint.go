package ark

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/laiai/laiai-next/core/internal/crypto"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

// Endpoint identities contain the account, project and API origin, not just
// the reusable configuration row ID. The digest is private to this subsystem.
type assetEndpoint struct {
	ns, source, targetScope, namespace string
	canDelete                          bool
	bindingID                          int64
	plugin                             *Client
	client                             *http.Client
	base, bearer                       string
}

var (
	errAssetUnavailable = errors.New("asset service temporarily unavailable")
	errAssetUnknown     = errors.New("asset acceptance unconfirmed")
	errAssetRejected    = errors.New("asset request rejected")
	errAssetOwner       = errors.New("asset access unavailable")
)

func hashParts(v ...string) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func loadAssetEndpoint(db *gorm.DB, client *http.Client, kr *crypto.Keyring, o ConvertRequestOptions) (*assetEndpoint, error) {
	if client == nil {
		client = defaultGuardedHTTPClient
	}
	isolated := *client
	isolated.Jar = nil
	isolated.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	e := &assetEndpoint{ns: cmp.Or(strings.TrimSpace(o.AssetConvertNS), PluginAssetManager), source: SourceRelayConvert, client: &isolated, canDelete: true}
	var cfg ClientConfig
	if o.UpstreamAssetConvert {
		var b UpstreamAssetBinding
		if o.UpstreamAssetBindingID < 1 || db.Where("id=? AND is_active=1", o.UpstreamAssetBindingID).Take(&b).Error != nil {
			return nil, errAssetUnavailable
		}
		e.ns, e.source, e.bindingID = BindingNS(b.ID), SourceUpstreamRelay, o.UpstreamAssetBindingID
		// External accounts own their assets. Retiring our reference gives
		// no permission to delete the object from that account.
		e.canDelete = false
		switch b.SourceType {
		case "volc_account":
			sk, err := decryptIfSealed(kr, b.VolcSKEnc)
			if err != nil {
				return nil, errAssetUnavailable
			}
			cfg = ClientConfig{AccessKey: b.VolcAK, SecretKey: sk, ProjectName: b.VolcProjectName, Region: b.VolcRegion, ThrottleScope: e.ns}
			if strings.HasPrefix(b.AssetBasePath, "http") {
				cfg.BaseURLOverride = b.AssetBasePath
			}
		case "channel", "":
			if !relay.NewCredentialManager(db, nil).AllowsUnmanagedAccess(db.Statement.Context, 0, b.ChannelConfigID) {
				return nil, relay.ErrCredentialUnavailable
			}
			var row struct{ BaseURL, APIKeyEnc string }
			if db.Table("channel_configs").Select("base_url,api_key_enc").Where("id=? AND status=1", b.ChannelConfigID).Take(&row).Error != nil {
				return nil, errAssetUnavailable
			}
			secret, err := decryptIfSealed(kr, row.APIKeyEnc)
			if err != nil || secret == "" {
				return nil, errAssetUnavailable
			}
			e.base, e.bearer = strings.TrimRight(row.BaseURL, "/"), secret
			if rel := strings.TrimSpace(b.AssetBasePath); rel != "" {
				if strings.HasPrefix(rel, "http://") || strings.HasPrefix(rel, "https://") {
					e.base = strings.TrimRight(rel, "/")
				} else {
					endpoint, err := forward.JoinUpstreamURL(e.base, rel)
					if err != nil {
						return nil, errAssetUnavailable
					}
					e.base = endpoint.String()
				}
			}
			if relay.ValidateAdvancedUpstreamURL(e.base, o.AllowPrivateFetch) != nil {
				return nil, errAssetUnavailable
			}
			e.targetScope = hashParts("bearer", e.base, e.bearer)
		default:
			return nil, errAssetUnavailable
		}
	} else {
		if !o.AssetConvert || (e.ns != PluginAssetManager && e.ns != PluginAssetManagerIntl) {
			return nil, errAssetUnavailable
		}
		cfgMap := loadExtSettingMap(db, "plugin_cfg:"+e.ns+":")
		sk, err := decryptIfSealed(kr, strings.TrimSpace(cfgMap["volc_secret_key"]))
		if err != nil {
			return nil, errAssetUnavailable
		}
		cfg = ClientConfig{AccessKey: strings.TrimSpace(cfgMap["volc_access_key"]), SecretKey: sk, Region: strings.TrimSpace(cfgMap["volc_region"]),
			ProjectName: strings.TrimSpace(cfgMap["volc_project_name"]), ThrottleScope: e.ns, BaseURLOverride: cmp.Or(o.OpenAIOverride, strings.TrimSpace(cfgMap["volc_endpoint"]))}
	}
	if e.bearer == "" {
		if cfg.AccessKey == "" || cfg.SecretKey == "" || (cfg.BaseURLOverride != "" && relay.ValidateAdvancedUpstreamURL(cfg.BaseURLOverride, o.AllowPrivateFetch) != nil) {
			return nil, errAssetUnavailable
		}
		e.plugin = NewClient(cfg, e.client)
		e.targetScope = hashParts("ark", cfg.AccessKey, e.plugin.cfg.Region, e.plugin.cfg.ProjectName, cfg.BaseURLOverride)
	}
	e.namespace = hashParts(e.ns, e.targetScope, o.DispatchScope)
	return e, nil
}

// Disable independent transport retries only for the durable converter.
// A request with an unknown response keeps its original dispatch identity.
type assetDispatchKey struct{}

func durableAssetDispatch(ctx context.Context) bool {
	b, _ := ctx.Value(assetDispatchKey{}).(bool)
	return b
}

func (e *assetEndpoint) call(ctx context.Context, action string, body map[string]any) (map[string]any, error) {
	ctx = context.WithValue(ctx, assetDispatchKey{}, true)
	var raw []byte
	var status int
	var err error
	if e.plugin != nil {
		if e.plugin.cfg.ProjectName != "" {
			body["ProjectName"] = e.plugin.cfg.ProjectName
		}
		raw, status, err = e.plugin.CallAPI(ctx, http.MethodPost, "ark", e.plugin.cfg.Region, action, DefaultArkAPIVersion, body, nil)
	} else {
		raw, status, err = CallUpstreamActionRaw(ctx, e.client, e.base, e.bearer, action, DefaultArkAPIVersion, body, 0)
	}
	if status == 400 || status == 422 {
		return nil, errAssetRejected
	}
	if err != nil || status < 200 || status >= 300 {
		return nil, errAssetUnknown
	}
	if status == 204 && action == "DeleteAsset" {
		return map[string]any{}, nil
	}
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil || value == nil || IsResponseBusinessFailed(raw) {
		return nil, errAssetUnknown
	}
	return value, nil
}
func (e *assetEndpoint) create(ctx context.Context, kind, group string, t MediaConvertTarget, moderation bool) (string, error) {
	action := "CreateAsset"
	body := map[string]any{"GroupId": group, "URL": t.URL, "AssetType": t.AssetType, "Name": "relay-" + strings.ToLower(t.AssetType)}
	if kind == "group" {
		action = "CreateAssetGroup"
		body = map[string]any{"GroupType": "AIGC", "Name": "laiai_auto_generated_group"}
	} else if moderation {
		body["Moderation"] = map[string]any{"Strategy": "Skip"}
	}
	result, err := e.call(ctx, action, body)
	if err != nil {
		return "", err
	}
	id := extractResultID(result)
	if id == "" || len(id) > 128 || strings.ContainsAny(id, " \r\n?#/") {
		return "", errAssetUnknown
	}
	return id, nil
}
func (e *assetEndpoint) ready(ctx context.Context, id string, interval time.Duration) error {
	for round := 0; round < 30; round++ {
		if err := sleepPollRound(ctx, round, interval); err != nil {
			return err
		}
		obj, err := e.call(ctx, "GetAsset", map[string]any{"Id": id})
		if err != nil {
			return errAssetUnavailable
		}
		if remote := extractResultID(obj); remote != "" && remote != id {
			return errAssetUnknown
		}
		switch strings.ToLower(extractResultField(obj, "Status")) {
		case "active":
			return nil
		case "failed":
			return errAssetRejected
		}
	}
	return errAssetUnavailable
}

// Always revalidate the source outside a DB transaction. A strong ETag and
// resource identity are sufficient. When either is missing, hash the byte
// stream, never the length, weak validator or URL alone.
func conversionFingerprint(ctx context.Context, t MediaConvertTarget, private bool) (string, error) {
	if relay.ValidateAdvancedUpstreamURL(t.URL, private) != nil {
		return "", errAssetUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	client := relay.NewGuardedMediaClient(30*time.Second, private)
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.URL, nil)
	if err != nil {
		return "", errAssetUnavailable
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := client.Do(req)
	if err != nil {
		return "", errAssetUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", errAssetUnavailable
	}
	tag := strings.TrimSpace(resp.Header.Get("ETag"))
	if len(tag) > 2 && strings.HasPrefix(tag, "\"") && strings.HasSuffix(tag, "\"") {
		return hashParts("etag", t.AssetType, resp.Request.URL.String(), tag), nil
	}
	h := sha256.New()
	n, err := io.Copy(h, resp.Body)
	if err != nil || n == 0 || resp.ContentLength >= 0 && resp.ContentLength != n {
		return "", errAssetUnavailable
	}
	return hashParts("bytes", t.AssetType, hex.EncodeToString(h.Sum(nil))), nil
}

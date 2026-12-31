// Package objectstore provides a unified facade over Volcengine/BytePlus TOS
// and Tencent Cloud COS using pure-Go REST signing (zero external cloud SDKs).
package objectstore

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// StoreKind identifies a supported object storage backend.
type StoreKind string

const (
	KindTOS StoreKind = "tos"
	KindCOS StoreKind = "cos"
)

// ParseStoreKind normalizes a provider string into a StoreKind (defaults to TOS).
func ParseStoreKind(raw string) StoreKind {
	if strings.EqualFold(strings.TrimSpace(raw), string(KindCOS)) {
		return KindCOS
	}
	return KindTOS
}

// SiteFolder names fixed top-level directories for site-owned assets.
type SiteFolder string

const (
	SiteFolderSettings     SiteFolder = "settings"
	SiteFolderChannelCache SiteFolder = "channel_cache"
)

// UserFolder names fixed subdirectories under users/{uid}/.
type UserFolder string

const (
	UserFolderKYC        UserFolder = "kyc"
	UserFolderAvatar     UserFolder = "avatar"
	UserFolderPlayground UserFolder = "playground"
)

// PresignedPut describes a client-side direct PUT upload URL and required headers.
type PresignedPut struct {
	UploadURL string            `json:"upload_url"`
	FileURL   string            `json:"file_url"`
	ObjectKey string            `json:"object_key"`
	Headers   map[string]string `json:"headers"`
	ExpiresIn int               `json:"expires_in"`
}

const (
	usersDir = "users"
)

// StorageSettings mirrors the JSON structure managed by StorageConfigPanel.
type StorageSettings struct {
	DefaultProvider string `json:"default_provider"`

	TOSAccessKey    string `json:"tos_access_key"`
	TOSSecretKey    string `json:"tos_secret_key"`
	TOSEndpoint     string `json:"tos_endpoint"`
	TOSRegion       string `json:"tos_region"`
	TOSBucket       string `json:"tos_bucket"`
	TOSPathPrefix   string `json:"tos_path_prefix"`
	TOSCustomDomain string `json:"tos_custom_domain"`

	COSSecretID     string `json:"cos_secret_id"`
	COSSecretKey    string `json:"cos_secret_key"`
	COSEndpoint     string `json:"cos_endpoint"`
	COSRegion       string `json:"cos_region"`
	COSBucket       string `json:"cos_bucket"`
	COSPathPrefix   string `json:"cos_path_prefix"`
	COSCustomDomain string `json:"cos_custom_domain"`
}

// ListedBucket describes a bucket returned by ListBuckets.
type ListedBucket struct {
	Name             string `json:"name"`
	Location         string `json:"location"`
	ExtranetEndpoint string `json:"extranet_endpoint"`
	IntranetEndpoint string `json:"intranet_endpoint"`
}

// ListBucketsQuery carries credentials supplied to the ListBuckets endpoint.
type ListBucketsQuery struct {
	Provider     string `json:"provider"`
	TOSAccessKey string `json:"tos_access_key"`
	TOSSecretKey string `json:"tos_secret_key"`
	TOSEndpoint  string `json:"tos_endpoint"`
	COSSecretID  string `json:"cos_secret_id"`
	COSSecretKey string `json:"cos_secret_key"`
	COSEndpoint  string `json:"cos_endpoint"`
}

// ObjectStore wraps either a TOSConfig or a COSConfig behind one API.
type ObjectStore struct {
	kind   StoreKind
	tosCfg *TOSConfig
	cosCfg *COSConfig
	client *http.Client
}

var defaultStorageHTTPClient = &http.Client{
	Timeout: 300 * time.Second,
}

func (s *ObjectStore) httpClient() *http.Client {
	if s != nil && s.client != nil {
		return s.client
	}
	return defaultStorageHTTPClient
}

// SetHTTPClient overrides the HTTP client (useful for unit/E2E tests).
func (s *ObjectStore) SetHTTPClient(c *http.Client) {
	if s != nil {
		s.client = c
	}
}

// FromSettings builds an ObjectStore from the configured default_provider.
func FromSettings(s StorageSettings) (*ObjectStore, bool) {
	p := strings.TrimSpace(s.DefaultProvider)
	if p == "" || strings.EqualFold(p, "none") {
		return nil, false
	}
	return FromSettingsFor(s, ParseStoreKind(p))
}

// FromSettingsFor builds an ObjectStore for an explicit provider kind.
func FromSettingsFor(s StorageSettings, kind StoreKind) (*ObjectStore, bool) {
	switch kind {
	case KindCOS:
		cfg, ok := cosConfigFromFields(
			s.COSSecretID,
			s.COSSecretKey,
			s.COSEndpoint,
			s.COSRegion,
			s.COSBucket,
			s.COSPathPrefix,
			s.COSCustomDomain,
		)
		if !ok {
			return nil, false
		}
		return &ObjectStore{kind: KindCOS, cosCfg: &cfg}, true
	default:
		cfg, ok := tosConfigFromFields(
			s.TOSAccessKey,
			s.TOSSecretKey,
			s.TOSEndpoint,
			s.TOSRegion,
			s.TOSBucket,
			s.TOSPathPrefix,
			s.TOSCustomDomain,
		)
		if !ok {
			return nil, false
		}
		return &ObjectStore{kind: KindTOS, tosCfg: &cfg}, true
	}
}

// Provider returns "tos" or "cos".
func (s *ObjectStore) Provider() StoreKind {
	return s.kind
}

// Bucket returns the configured bucket name.
func (s *ObjectStore) Bucket() string {
	if s.kind == KindCOS && s.cosCfg != nil {
		return s.cosCfg.Bucket
	}
	if s.tosCfg != nil {
		return s.tosCfg.Bucket
	}
	return ""
}

// FullKey prepends the configured path prefix (if any).
func (s *ObjectStore) FullKey(filename string) string {
	if s.kind == KindCOS && s.cosCfg != nil {
		return s.cosCfg.FullKey(filename)
	}
	if s.tosCfg != nil {
		return s.tosCfg.FullKey(filename)
	}
	return strings.TrimLeft(filename, "/")
}

// SiteKey returns "{prefix}/{folder}/{relative}".
func (s *ObjectStore) SiteKey(folder SiteFolder, relative string) string {
	return s.FullKey(string(folder) + "/" + strings.TrimLeft(relative, "/"))
}

// UserKey returns "{prefix}/users/{uid}/{folder}/{relative}".
func (s *ObjectStore) UserKey(uid string, folder UserFolder, relative string) string {
	return s.FullKey(usersDir + "/" + strings.TrimSpace(uid) + "/" + string(folder) + "/" + strings.TrimLeft(relative, "/"))
}

// FileURL returns the public URL for objectKey (preferring custom_domain when configured).
func (s *ObjectStore) FileURL(objectKey string) string {
	if s.kind == KindCOS && s.cosCfg != nil {
		return s.cosCfg.FileURL(objectKey)
	}
	if s.tosCfg != nil {
		return s.tosCfg.FileURL(objectKey)
	}
	return ""
}

// ExtractObjectKey reverses FileURL back into an object key when the URL belongs to this store.
func (s *ObjectStore) ExtractObjectKey(fileURL string) (string, bool) {
	if s.kind == KindCOS && s.cosCfg != nil {
		return s.cosCfg.ExtractObjectKey(fileURL)
	}
	if s.tosCfg != nil {
		return s.tosCfg.ExtractObjectKey(fileURL)
	}
	return "", false
}

// UploadFile uploads data under objectKey and returns its public URL.
func (s *ObjectStore) UploadFile(ctx context.Context, objectKey string, data []byte, contentType, tags string) (string, error) {
	if s.kind == KindCOS && s.cosCfg != nil {
		return cosUploadFile(ctx, s.httpClient(), s.cosCfg, objectKey, data, contentType, tags)
	}
	if s.tosCfg != nil {
		return tosUploadFile(ctx, s.httpClient(), s.tosCfg, objectKey, data, contentType, tags)
	}
	return "", errors.New("object store not initialized")
}

// PresignPutURL generates a presigned PUT URL for direct client uploads to objectKey.
func (s *ObjectStore) PresignPutURL(objectKey, contentType string, expires time.Duration) (PresignedPut, error) {
	if s == nil {
		return PresignedPut{}, errors.New("object store not initialized")
	}
	if expires <= 0 {
		expires = 15 * time.Minute
	}
	expires = min(max(expires, 60*time.Second), 3600*time.Second)
	now := time.Now().UTC()
	if s.kind == KindCOS && s.cosCfg != nil {
		return s.cosCfg.PresignPutURL(objectKey, contentType, expires, now)
	}
	if s.tosCfg != nil {
		return s.tosCfg.PresignPutURL(objectKey, contentType, expires, now)
	}
	return PresignedPut{}, errors.New("object store not initialized")
}

// PresignGetURL generates a presigned GET URL for private-bucket reads of objectKey.
func (s *ObjectStore) PresignGetURL(objectKey string, expires time.Duration) (string, error) {
	if s == nil {
		return "", errors.New("object store not initialized")
	}
	if expires <= 0 {
		expires = time.Hour
	}
	expires = min(max(expires, 60*time.Second), 3600*time.Second)
	now := time.Now().UTC()
	if s.kind == KindCOS && s.cosCfg != nil {
		return s.cosCfg.PresignGetURL(objectKey, expires, now)
	}
	if s.tosCfg != nil {
		return s.tosCfg.PresignGetURL(objectKey, expires, now)
	}
	return "", errors.New("object store not initialized")
}

// ResolveReadableURL returns a signed GET URL when objectKey or fallbackURL belongs to this store.
// Non-bucket external URLs and signing errors pass through fallbackURL unchanged.
func (s *ObjectStore) ResolveReadableURL(objectKey, fallbackURL string, expires time.Duration) string {
	rawURL := strings.TrimSpace(fallbackURL)
	if s == nil {
		return rawURL
	}
	key := strings.TrimSpace(objectKey)
	if key == "" && rawURL != "" {
		// Strip query string before matching canonical store URL prefixes.
		base := rawURL
		if qIdx := strings.IndexByte(base, '?'); qIdx >= 0 {
			base = base[:qIdx]
		}
		if extracted, ok := s.ExtractObjectKey(base); ok {
			key = extracted
		}
	}
	if key == "" {
		return rawURL
	}
	signed, err := s.PresignGetURL(key, expires)
	if err != nil || signed == "" {
		return rawURL
	}
	return signed
}

var ErrObjectNotFound = errors.New("object not found")

// FileSize verifies a direct upload at the storage origin, without reading
// the body or relying on a possibly cached public URL.
func (s *ObjectStore) FileSize(ctx context.Context, objectKey string) (int64, error) {
	key := strings.TrimLeft(objectKey, "/")
	if key == "" {
		return 0, errors.New("missing object key")
	}
	var resp *http.Response
	var err error
	const timeout = 15 * time.Second
	switch {
	case s.kind == KindCOS && s.cosCfg != nil:
		scheme, host := s.cosCfg.requestSchemeHost()
		resp, err = cosSignedRequest(ctx, s.httpClient(), s.cosCfg, http.MethodHead, scheme, host, cosObjectPath(key), nil, nil, nil, timeout)
	case s.tosCfg != nil:
		scheme, host, path := s.tosCfg.requestHostPath(key)
		resp, err = tosSignedRequest(ctx, s.httpClient(), s.tosCfg, http.MethodHead, scheme, host, path, nil, nil, nil, timeout)
	default:
		return 0, errors.New("object store not initialized")
	}
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return 0, ErrObjectNotFound
	}
	if resp.StatusCode != http.StatusOK || resp.ContentLength < 0 || resp.Header.Get("Content-Length") == "" {
		return 0, fmt.Errorf("object size unavailable (status %d)", resp.StatusCode)
	}
	return resp.ContentLength, nil
}

// DeleteFile deletes objectKey; HTTP 404 is treated as success.
func (s *ObjectStore) DeleteFile(ctx context.Context, objectKey string) error {
	if s.kind == KindCOS && s.cosCfg != nil {
		return cosDeleteFile(ctx, s.httpClient(), s.cosCfg, objectKey)
	}
	if s.tosCfg != nil {
		return tosDeleteFile(ctx, s.httpClient(), s.tosCfg, objectKey)
	}
	return errors.New("object store not initialized")
}

// TestConnection verifies write and delete permissions by creating and removing a tiny probe object.
func (s *ObjectStore) TestConnection(ctx context.Context) (string, error) {
	key := s.FullKey(fmt.Sprintf("_connection_test/%d.txt", time.Now().UnixMilli()))
	payload := []byte("laiai storage connection test")
	if _, err := s.UploadFile(ctx, key, payload, "text/plain", ""); err != nil {
		return "", fmt.Errorf("写入测试文件失败: %w", err)
	}
	if err := s.DeleteFile(ctx, key); err != nil {
		return "", fmt.Errorf("测试文件已写入 %s，但删除失败: %w", key, err)
	}
	return fmt.Sprintf("读写正常，已写入并删除测试文件 %s", key), nil
}

// ListBucketsAuto lists buckets for TOS or COS, filling empty/masked credentials from saved values.
func ListBucketsAuto(
	ctx context.Context,
	client *http.Client,
	req ListBucketsQuery,
	savedTOSAK, savedTOSSK, savedCOSID, savedCOSSK string,
) ([]ListedBucket, error) {
	if client == nil {
		client = defaultStorageHTTPClient
	}
	provider := strings.TrimSpace(req.Provider)
	if provider == "" {
		if req.COSSecretID != "" && req.TOSAccessKey == "" {
			provider = string(KindCOS)
		} else {
			provider = string(KindTOS)
		}
	}
	if strings.EqualFold(provider, string(KindCOS)) {
		id := resolveCred(req.COSSecretID, savedCOSID, false)
		key := resolveCred(req.COSSecretKey, savedCOSSK, true)
		if id == "" || key == "" {
			return nil, errors.New("请先填写 SecretId 和 SecretKey")
		}
		return cosListBuckets(ctx, client, id, key, req.COSEndpoint)
	}
	ak := resolveCred(req.TOSAccessKey, savedTOSAK, false)
	sk := resolveCred(req.TOSSecretKey, savedTOSSK, true)
	if ak == "" || sk == "" {
		return nil, errors.New("请先填写 Access Key 和 Secret Key")
	}
	return tosListBuckets(ctx, client, ak, sk, req.TOSEndpoint)
}

// IsMaskedSecret reports whether a submitted secret looks blank or masked.
func IsMaskedSecret(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return true
	}
	return strings.Contains(s, "****") || strings.Contains(s, "••••")
}

func resolveCred(input, saved string, isSecret bool) string {
	val := strings.TrimSpace(input)
	if val == "" || (isSecret && IsMaskedSecret(val)) {
		return strings.TrimSpace(saved)
	}
	return val
}

// UploadExt extracts a safe lowercase alphanumeric extension (max 8 chars) or returns fallback.
func UploadExt(fileName, fallback string) string {
	idx := strings.LastIndexByte(fileName, '.')
	if idx < 0 || idx+1 >= len(fileName) {
		return fallback
	}
	ext := strings.ToLower(fileName[idx+1:])
	if len(ext) == 0 || len(ext) > 8 {
		return fallback
	}
	for i := range len(ext) {
		c := ext[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
			return fallback
		}
	}
	return ext
}

// SanitizeToken keeps only ASCII alphanumeric, '_' and '-' characters up to maxLen.
func SanitizeToken(raw, fallback string, maxLen int) string {
	var b strings.Builder
	for i := range len(raw) {
		if maxLen > 0 && b.Len() >= maxLen {
			break
		}
		c := raw[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			b.WriteByte(c)
		}
	}
	if b.Len() == 0 {
		return fallback
	}
	return b.String()
}

func endpointSchemeHost(endpoint string) (scheme, host string) {
	ep := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if rest, ok := strings.CutPrefix(ep, "http://"); ok {
		return "http", strings.TrimRight(rest, "/")
	}
	if rest, ok := strings.CutPrefix(ep, "https://"); ok {
		return "https", strings.TrimRight(rest, "/")
	}
	return "https", ep
}

func customDomainURL(customDomain, objectKey string) string {
	key := strings.TrimLeft(objectKey, "/")
	scheme, host := endpointSchemeHost(customDomain)
	if host == "" {
		return ""
	}
	return scheme + "://" + host + "/" + key
}

func joinPrefixKey(prefix, filename string) string {
	p := strings.Trim(strings.TrimSpace(prefix), "/")
	f := strings.TrimLeft(filename, "/")
	if p == "" {
		return f
	}
	return p + "/" + f
}

func extractXMLValue(xml, tag string) string {
	open := "<" + tag + ">"
	closeTag := "</" + tag + ">"
	_, after, ok := strings.Cut(xml, open)
	if !ok {
		return ""
	}
	val, _, ok := strings.Cut(after, closeTag)
	if !ok {
		return ""
	}
	return strings.TrimSpace(val)
}

func isRetryableStatus(code int) bool {
	return code == http.StatusRequestTimeout || code == http.StatusTooManyRequests || code >= 500
}

func sleepBackoff(ctx context.Context, attempt int) error {
	if attempt <= 0 {
		return nil
	}
	d := min(time.Duration(100<<(attempt-1))*time.Millisecond, time.Second)
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

package objectstore

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// TOS4Authorization signature uses the empty payload SHA256 digest (matching SDK sign_header).
	tosEmptyPayloadHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	tosMaxRetry         = 2
)

// TOSConfig holds Volcengine / BytePlus TOS configuration.
type TOSConfig struct {
	AccessKey    string
	SecretKey    string
	Endpoint     string
	Region       string
	Bucket       string
	PathPrefix   string
	CustomDomain string
}

func tosConfigFromFields(ak, sk, endpoint, region, bucket, pathPrefix, customDomain string) (TOSConfig, bool) {
	ak = strings.TrimSpace(ak)
	sk = strings.TrimSpace(sk)
	endpoint = strings.TrimSpace(endpoint)
	region = strings.TrimSpace(region)
	bucket = strings.TrimSpace(bucket)
	if ak == "" || sk == "" || endpoint == "" || region == "" || bucket == "" {
		return TOSConfig{}, false
	}
	return TOSConfig{
		AccessKey:    ak,
		SecretKey:    sk,
		Endpoint:     endpoint,
		Region:       region,
		Bucket:       bucket,
		PathPrefix:   strings.TrimSpace(pathPrefix),
		CustomDomain: strings.TrimSpace(customDomain),
	}, true
}

// FullKey prepends PathPrefix when configured.
func (c *TOSConfig) FullKey(filename string) string {
	return joinPrefixKey(c.PathPrefix, filename)
}

// FileURL returns the public URL (custom_domain preferred).
func (c *TOSConfig) FileURL(objectKey string) string {
	if strings.TrimSpace(c.CustomDomain) != "" {
		return customDomainURL(c.CustomDomain, objectKey)
	}
	_, _, targetURL := c.officialRequestTarget(strings.TrimLeft(objectKey, "/"))
	return targetURL
}

// ExtractObjectKey reverses FileURL back to the object key when matching this config.
func (c *TOSConfig) ExtractObjectKey(fileURL string) (string, bool) {
	tryBase := func(base string) (string, bool) {
		prefix := strings.TrimRight(base, "/") + "/"
		return strings.CutPrefix(fileURL, prefix)
	}
	if key, ok := tryBase(c.FileURL("")); ok {
		return key, true
	}
	if strings.TrimSpace(c.CustomDomain) != "" {
		_, _, officialBase := c.officialRequestTarget("")
		return tryBase(officialBase)
	}
	return "", false
}

func (c *TOSConfig) requestHostPath(objectKey string) (scheme, host, path string) {
	scheme, ep := endpointSchemeHost(c.Endpoint)
	if strings.Contains(c.Bucket, ".") {
		if objectKey == "" {
			return scheme, ep, "/" + c.Bucket
		}
		return scheme, ep, "/" + c.Bucket + "/" + objectKey
	}
	if objectKey == "" {
		return scheme, c.Bucket + "." + ep, "/"
	}
	return scheme, c.Bucket + "." + ep, "/" + objectKey
}

func (c *TOSConfig) officialRequestTarget(key string) (host, path, fullURL string) {
	scheme, host, path := c.requestHostPath(key)
	return host, path, scheme + "://" + host + path
}

func hmacSHA256(key, data []byte) []byte {
	m := hmac.New(sha256.New, key)
	_, _ = m.Write(data)
	return m.Sum(nil)
}

func tos4Signature(secretKey, dateShort, region, stringToSign string) string {
	kDate := hmacSHA256([]byte(secretKey), []byte(dateShort))
	kRegion := hmacSHA256(kDate, []byte(region))
	kService := hmacSHA256(kRegion, []byte("tos"))
	kSigning := hmacSHA256(kService, []byte("request"))
	return hex.EncodeToString(hmacSHA256(kSigning, []byte(stringToSign)))
}

func tosRequestURL(scheme, host, path string, query url.Values) (string, error) {
	if path == "" {
		path = "/"
	}
	u, err := url.Parse(scheme + "://" + host + path)
	if err != nil {
		return "", fmt.Errorf("tos invalid url: %w", err)
	}
	if len(query) > 0 {
		u.RawQuery = query.Encode()
	}
	return u.String(), nil
}

// PresignPutURL generates a TOS4 query-string presigned PUT URL (UNSIGNED-PAYLOAD).
func (c *TOSConfig) PresignPutURL(objectKey, contentType string, expires time.Duration, now time.Time) (PresignedPut, error) {
	if c == nil {
		return PresignedPut{}, fmt.Errorf("tos config is nil")
	}
	key := strings.TrimLeft(strings.TrimSpace(objectKey), "/")
	if key == "" {
		return PresignedPut{}, fmt.Errorf("tos object key is empty")
	}
	if expires <= 0 {
		expires = 15 * time.Minute
	}
	expSec := int(min(max(int64(expires/time.Second), 60), 3600))
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	dateStr := now.Format("20060102T150405Z")
	dateShort := now.Format("20060102")
	credScope := dateShort + "/" + c.Region + "/tos/request"
	scheme, host, path := c.requestHostPath(key)
	parsed, err := url.Parse(scheme + "://" + host + path)
	if err != nil {
		return PresignedPut{}, fmt.Errorf("tos invalid presign url: %w", err)
	}
	escPath := parsed.EscapedPath()
	if escPath == "" {
		escPath = "/"
	}

	q := url.Values{}
	q.Set("X-Tos-Algorithm", "TOS4-HMAC-SHA256")
	q.Set("X-Tos-Credential", c.AccessKey+"/"+credScope)
	q.Set("X-Tos-Date", dateStr)
	q.Set("X-Tos-Expires", strconv.Itoa(expSec))
	q.Set("X-Tos-SignedHeaders", "host")
	canonicalQuery := q.Encode()
	canonicalHdrs := "host:" + host + "\n"
	canonicalReq := fmt.Sprintf("PUT\n%s\n%s\n%s\nhost\nUNSIGNED-PAYLOAD",
		escPath, canonicalQuery, canonicalHdrs)
	canonicalHash := sha256.Sum256([]byte(canonicalReq))
	stringToSign := fmt.Sprintf("TOS4-HMAC-SHA256\n%s\n%s\n%s",
		dateStr, credScope, hex.EncodeToString(canonicalHash[:]))
	sig := tos4Signature(c.SecretKey, dateShort, c.Region, stringToSign)
	q.Set("X-Tos-Signature", sig)

	headers := map[string]string{}
	if ct := strings.TrimSpace(contentType); ct != "" {
		headers["Content-Type"] = ct
	}
	return PresignedPut{
		UploadURL: scheme + "://" + host + escPath + "?" + q.Encode(),
		FileURL:   c.FileURL(key),
		ObjectKey: key,
		Headers:   headers,
		ExpiresIn: expSec,
	}, nil
}

// PresignGetURL generates a TOS4 query-string presigned GET URL for private-bucket reads.
func (c *TOSConfig) PresignGetURL(objectKey string, expires time.Duration, now time.Time) (string, error) {
	if c == nil {
		return "", fmt.Errorf("tos config is nil")
	}
	key := strings.TrimLeft(strings.TrimSpace(objectKey), "/")
	if key == "" {
		return "", fmt.Errorf("tos object key is empty")
	}
	if expires <= 0 {
		expires = time.Hour
	}
	expSec := int(min(max(int64(expires/time.Second), 60), 3600))
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	dateStr := now.Format("20060102T150405Z")
	dateShort := now.Format("20060102")
	credScope := dateShort + "/" + c.Region + "/tos/request"
	scheme, host, path := c.requestHostPath(key)
	parsed, err := url.Parse(scheme + "://" + host + path)
	if err != nil {
		return "", fmt.Errorf("tos invalid presign get url: %w", err)
	}
	escPath := parsed.EscapedPath()
	if escPath == "" {
		escPath = "/"
	}

	q := url.Values{}
	q.Set("X-Tos-Algorithm", "TOS4-HMAC-SHA256")
	q.Set("X-Tos-Credential", c.AccessKey+"/"+credScope)
	q.Set("X-Tos-Date", dateStr)
	q.Set("X-Tos-Expires", strconv.Itoa(expSec))
	q.Set("X-Tos-SignedHeaders", "host")
	canonicalQuery := q.Encode()
	canonicalHdrs := "host:" + host + "\n"
	canonicalReq := fmt.Sprintf("GET\n%s\n%s\n%s\nhost\nUNSIGNED-PAYLOAD",
		escPath, canonicalQuery, canonicalHdrs)
	canonicalHash := sha256.Sum256([]byte(canonicalReq))
	stringToSign := fmt.Sprintf("TOS4-HMAC-SHA256\n%s\n%s\n%s",
		dateStr, credScope, hex.EncodeToString(canonicalHash[:]))
	sig := tos4Signature(c.SecretKey, dateShort, c.Region, stringToSign)
	q.Set("X-Tos-Signature", sig)

	return scheme + "://" + host + escPath + "?" + q.Encode(), nil
}

func tosSignedRequest(
	ctx context.Context,
	client *http.Client,
	cfg *TOSConfig,
	method, scheme, host, path string,
	query url.Values,
	extraHeaders [][2]string,
	body []byte,
	timeout time.Duration,
) (*http.Response, error) {
	reqURL, err := tosRequestURL(scheme, host, path, query)
	if err != nil {
		return nil, err
	}
	for attempt := 0; ; attempt++ {
		if err := sleepBackoff(ctx, attempt); err != nil {
			return nil, err
		}
		resp, err := tosSignedRequestOnce(ctx, client, cfg, method, reqURL, extraHeaders, body, timeout)
		if err != nil {
			if attempt >= tosMaxRetry {
				return nil, err
			}
			continue
		}
		if (resp.StatusCode >= 200 && resp.StatusCode < 300) || !isRetryableStatus(resp.StatusCode) || attempt >= tosMaxRetry {
			return resp, nil
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
}

func tosSignedRequestOnce(
	ctx context.Context,
	client *http.Client,
	cfg *TOSConfig,
	method, reqURL string,
	extraHeaders [][2]string,
	body []byte,
	timeout time.Duration,
) (*http.Response, error) {
	parsed, err := url.Parse(reqURL)
	if err != nil {
		return nil, fmt.Errorf("tos parse url: %w", err)
	}
	host := parsed.Host
	path := parsed.EscapedPath()
	if path == "" {
		path = "/"
	}
	queryStr := parsed.RawQuery

	now := time.Now().UTC()
	dateStr := now.Format("20060102T150405Z")
	dateShort := now.Format("20060102")

	signHdrs := [][2]string{
		{"host", host},
		{"x-tos-date", dateStr},
	}
	for _, h := range extraHeaders {
		lk := strings.ToLower(h[0])
		if lk == "content-type" || strings.HasPrefix(lk, "x-tos-") {
			signHdrs = append(signHdrs, [2]string{lk, strings.TrimSpace(h[1])})
		}
	}
	slices.SortFunc(signHdrs, func(a, b [2]string) int {
		return cmp.Compare(a[0], b[0])
	})

	signedNames := make([]string, 0, len(signHdrs))
	var canonicalHdrs strings.Builder
	for _, h := range signHdrs {
		signedNames = append(signedNames, h[0])
		canonicalHdrs.WriteString(h[0])
		canonicalHdrs.WriteByte(':')
		canonicalHdrs.WriteString(h[1])
		canonicalHdrs.WriteByte('\n')
	}
	signedHeaders := strings.Join(signedNames, ";")
	canonicalReq := fmt.Sprintf("%s\n%s\n%s\n%s\n%s\n%s",
		method, path, queryStr, canonicalHdrs.String(), signedHeaders, tosEmptyPayloadHash)
	credScope := dateShort + "/" + cfg.Region + "/tos/request"
	canonicalHashBytes := sha256.Sum256([]byte(canonicalReq))
	stringToSign := fmt.Sprintf("TOS4-HMAC-SHA256\n%s\n%s\n%s",
		dateStr, credScope, hex.EncodeToString(canonicalHashBytes[:]))
	sig := tos4Signature(cfg.SecretKey, dateShort, cfg.Region, stringToSign)
	auth := fmt.Sprintf("TOS4-HMAC-SHA256 Credential=%s/%s,SignedHeaders=%s,Signature=%s",
		cfg.AccessKey, credScope, signedHeaders, sig)

	reqCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		reqCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(reqCtx, method, reqURL, bodyReader)
	if err != nil {
		return nil, fmt.Errorf("tos build request: %w", err)
	}
	req.Host = host
	req.Header.Set("x-tos-date", dateStr)
	req.Header.Set("Authorization", auth)
	for _, h := range extraHeaders {
		req.Header.Set(h[0], h[1])
	}
	if body != nil {
		req.ContentLength = int64(len(body))
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("tos request failed: %w", err)
	}
	return resp, nil
}

func tosListBuckets(ctx context.Context, client *http.Client, accessKey, secretKey, preferEndpoint string) ([]ListedBucket, error) {
	type target struct {
		scheme string
		region string
		host   string
	}
	targets := []target{
		{scheme: "https", region: "cn-beijing", host: "tos-cn-beijing.volces.com"},
		{scheme: "https", region: "ap-southeast-1", host: "tos-ap-southeast-1.bytepluses.com"},
	}
	if strings.Contains(preferEndpoint, "bytepluses.com") {
		targets[0], targets[1] = targets[1], targets[0]
	}
	var lastErr error
	for _, t := range targets {
		cfg := &TOSConfig{
			AccessKey: accessKey,
			SecretKey: secretKey,
			Endpoint:  t.scheme + "://" + t.host,
			Region:    t.region,
			Bucket:    "list",
		}
		buckets, err := tosListBucketsAt(ctx, client, cfg, t.scheme, t.host)
		if err == nil {
			return buckets, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func tosListBucketsAt(ctx context.Context, client *http.Client, cfg *TOSConfig, scheme, host string) ([]ListedBucket, error) {
	resp, err := tosSignedRequest(ctx, client, cfg, http.MethodGet, scheme, host, "/", nil, nil, nil, 15*time.Second)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("读取存储桶列表失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := string(body)
		if len(snippet) > 300 {
			snippet = snippet[:300]
		}
		return nil, fmt.Errorf("列举存储桶失败 (%d): %s", resp.StatusCode, snippet)
	}
	return parseTOSBuckets(string(body)), nil
}

func parseTOSBuckets(body string) []ListedBucket {
	trimmed := strings.TrimSpace(body)
	if strings.HasPrefix(trimmed, "{") {
		var payload struct {
			Buckets []struct {
				Name             string `json:"Name"`
				Location         string `json:"Location"`
				ExtranetEndpoint string `json:"ExtranetEndpoint"`
				IntranetEndpoint string `json:"IntranetEndpoint"`
			} `json:"Buckets"`
		}
		if json.Unmarshal([]byte(trimmed), &payload) == nil && payload.Buckets != nil {
			out := make([]ListedBucket, 0, len(payload.Buckets))
			for _, b := range payload.Buckets {
				name := strings.TrimSpace(b.Name)
				if name == "" {
					continue
				}
				out = append(out, ListedBucket{
					Name:             name,
					Location:         b.Location,
					ExtranetEndpoint: b.ExtranetEndpoint,
					IntranetEndpoint: b.IntranetEndpoint,
				})
			}
			return out
		}
	}
	parts := strings.Split(body, "<Bucket>")
	out := make([]ListedBucket, 0, max(0, len(parts)-1))
	for _, block := range parts[1:] {
		name := extractXMLValue(block, "Name")
		if name == "" {
			continue
		}
		loc := cmp.Or(extractXMLValue(block, "Location"), extractXMLValue(block, "LocationConstraint"))
		out = append(out, ListedBucket{
			Name:             name,
			Location:         loc,
			ExtranetEndpoint: extractXMLValue(block, "ExtranetEndpoint"),
			IntranetEndpoint: extractXMLValue(block, "IntranetEndpoint"),
		})
	}
	return out
}

func tosUploadFile(ctx context.Context, client *http.Client, cfg *TOSConfig, objectKey string, data []byte, contentType, tags string) (string, error) {
	key := strings.TrimLeft(objectKey, "/")
	scheme, host, path := cfg.requestHostPath(key)
	extras := [][2]string{{"x-tos-acl", "default"}}
	if contentType != "" {
		extras = append(extras, [2]string{"Content-Type", contentType})
	}
	if tags != "" {
		extras = append(extras, [2]string{"x-tos-tagging", tags})
	}
	resp, err := tosSignedRequest(ctx, client, cfg, http.MethodPut, scheme, host, path, nil, extras, data, 300*time.Second)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", fmt.Errorf("上传失败 (%d): %s", resp.StatusCode, string(body))
	}
	return cfg.FileURL(objectKey), nil
}

func tosDeleteFile(ctx context.Context, client *http.Client, cfg *TOSConfig, objectKey string) error {
	key := strings.TrimLeft(objectKey, "/")
	scheme, host, path := cfg.requestHostPath(key)
	resp, err := tosSignedRequest(ctx, client, cfg, http.MethodDelete, scheme, host, path, nil, nil, nil, 15*time.Second)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if (resp.StatusCode >= 200 && resp.StatusCode < 300) || resp.StatusCode == http.StatusNotFound {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return fmt.Errorf("删除失败 (%d): %s", resp.StatusCode, string(body))
}

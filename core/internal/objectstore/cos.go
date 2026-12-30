package objectstore

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // required by Tencent Cloud COS XML REST q-sign-algorithm=sha1
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

const cosMaxRetry = 2

// COSConfig holds Tencent Cloud COS configuration.
type COSConfig struct {
	SecretID     string
	SecretKey    string
	Endpoint     string
	Region       string
	Bucket       string
	PathPrefix   string
	CustomDomain string
}

func cosConfigFromFields(secretID, secretKey, endpoint, region, bucket, pathPrefix, customDomain string) (COSConfig, bool) {
	secretID = strings.TrimSpace(secretID)
	secretKey = strings.TrimSpace(secretKey)
	endpoint = strings.TrimSpace(endpoint)
	region = strings.TrimSpace(region)
	bucket = strings.TrimSpace(bucket)
	if secretID == "" || secretKey == "" || endpoint == "" || region == "" || bucket == "" {
		return COSConfig{}, false
	}
	return COSConfig{
		SecretID:     secretID,
		SecretKey:    secretKey,
		Endpoint:     endpoint,
		Region:       region,
		Bucket:       bucket,
		PathPrefix:   strings.TrimSpace(pathPrefix),
		CustomDomain: strings.TrimSpace(customDomain),
	}, true
}

// FullKey prepends PathPrefix when configured.
func (c *COSConfig) FullKey(filename string) string {
	return joinPrefixKey(c.PathPrefix, filename)
}

func (c *COSConfig) requestSchemeHost() (scheme, host string) {
	scheme, ep := endpointSchemeHost(c.Endpoint)
	return scheme, c.Bucket + "." + ep
}

func cosObjectPath(objectKey string) string {
	key := strings.TrimLeft(objectKey, "/")
	if key == "" {
		return "/"
	}
	return "/" + cosURIEncode(key, false)
}

func (c *COSConfig) officialURL(key string) string {
	scheme, host := c.requestSchemeHost()
	key = strings.TrimLeft(key, "/")
	if key == "" {
		return scheme + "://" + host + "/"
	}
	return scheme + "://" + host + "/" + key
}

// FileURL returns the public URL (custom_domain preferred).
func (c *COSConfig) FileURL(objectKey string) string {
	if strings.TrimSpace(c.CustomDomain) != "" {
		return customDomainURL(c.CustomDomain, objectKey)
	}
	return c.officialURL(objectKey)
}

// ExtractObjectKey reverses FileURL back to the object key when matching this config.
func (c *COSConfig) ExtractObjectKey(fileURL string) (string, bool) {
	tryBase := func(base string) (string, bool) {
		prefix := strings.TrimRight(base, "/") + "/"
		return strings.CutPrefix(fileURL, prefix)
	}
	if key, ok := tryBase(c.FileURL("")); ok {
		return key, true
	}
	if strings.TrimSpace(c.CustomDomain) != "" {
		return tryBase(c.officialURL(""))
	}
	return "", false
}

func cosURIEncode(s string, encodeSlash bool) string {
	var b strings.Builder
	b.Grow(len(s))
	const hexDigits = "0123456789ABCDEF"
	for i := range len(s) {
		c := s[i]
		isUnreserved := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~'
		if isUnreserved || (c == '/' && !encodeSlash) {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&0x0F])
		}
	}
	return b.String()
}

func hmacSHA1Hex(key, data []byte) string {
	m := hmac.New(sha1.New, key)
	_, _ = m.Write(data)
	return hex.EncodeToString(m.Sum(nil))
}

func sha1Hex(data []byte) string {
	sum := sha1.Sum(data) //nolint:gosec // required by COS q-sign-algorithm=sha1
	return hex.EncodeToString(sum[:])
}

func cosKVSig(pairs [][2]string) (list, joined string) {
	names := make([]string, 0, len(pairs))
	kvs := make([]string, 0, len(pairs))
	for _, p := range pairs {
		ek := cosURIEncode(p[0], true)
		names = append(names, ek)
		kvs = append(kvs, ek+"="+cosURIEncode(p[1], true))
	}
	return strings.Join(names, ";"), strings.Join(kvs, "&")
}

func cosSignRequest(cfg *COSConfig, method, host, uriPath string, queryPairs, extraHeaders [][2]string, signTime string) string {
	hdrs := make([][2]string, 0, 1+len(extraHeaders))
	hdrs = append(hdrs, [2]string{"host", host})
	for _, h := range extraHeaders {
		hdrs = append(hdrs, [2]string{strings.ToLower(h[0]), h[1]})
	}
	slices.SortFunc(hdrs, func(a, b [2]string) int { return cmp.Compare(a[0], b[0]) })
	headerList, httpHeaders := cosKVSig(hdrs)

	params := make([][2]string, 0, len(queryPairs))
	for _, q := range queryPairs {
		params = append(params, [2]string{strings.ToLower(q[0]), q[1]})
	}
	slices.SortFunc(params, func(a, b [2]string) int { return cmp.Compare(a[0], b[0]) })
	paramList, httpParams := cosKVSig(params)

	httpString := strings.ToLower(method) + "\n" + uriPath + "\n" + httpParams + "\n" + httpHeaders + "\n"
	stringToSign := "sha1\n" + signTime + "\n" + sha1Hex([]byte(httpString)) + "\n"
	signKey := hmacSHA1Hex([]byte(cfg.SecretKey), []byte(signTime))
	signature := hmacSHA1Hex([]byte(signKey), []byte(stringToSign))

	return fmt.Sprintf(
		"q-sign-algorithm=sha1&q-ak=%s&q-sign-time=%s&q-key-time=%s&q-header-list=%s&q-url-param-list=%s&q-signature=%s",
		cfg.SecretID, signTime, signTime, headerList, paramList, signature,
	)
}

// PresignPutURL generates a Tencent COS query-string presigned PUT URL.
func (c *COSConfig) PresignPutURL(objectKey, contentType string, expires time.Duration, now time.Time) (PresignedPut, error) {
	if c == nil {
		return PresignedPut{}, fmt.Errorf("cos config is nil")
	}
	key := strings.TrimLeft(strings.TrimSpace(objectKey), "/")
	if key == "" {
		return PresignedPut{}, fmt.Errorf("cos object key is empty")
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
	startUnix := now.Unix()
	signTime := fmt.Sprintf("%d;%d", startUnix, startUnix+int64(expSec))
	scheme, host := c.requestSchemeHost()
	uriPath := cosObjectPath(key)
	sig := cosSignRequest(c, http.MethodPut, host, uriPath, nil, nil, signTime)
	headers := map[string]string{}
	if ct := strings.TrimSpace(contentType); ct != "" {
		headers["Content-Type"] = ct
	}
	return PresignedPut{
		UploadURL: scheme + "://" + host + uriPath + "?" + sig,
		FileURL:   c.FileURL(key),
		ObjectKey: key,
		Headers:   headers,
		ExpiresIn: expSec,
	}, nil
}

// PresignGetURL generates a Tencent COS query-string presigned GET URL for private-bucket reads.
func (c *COSConfig) PresignGetURL(objectKey string, expires time.Duration, now time.Time) (string, error) {
	if c == nil {
		return "", fmt.Errorf("cos config is nil")
	}
	key := strings.TrimLeft(strings.TrimSpace(objectKey), "/")
	if key == "" {
		return "", fmt.Errorf("cos object key is empty")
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
	startUnix := now.Unix()
	signTime := fmt.Sprintf("%d;%d", startUnix, startUnix+int64(expSec))
	scheme, host := c.requestSchemeHost()
	uriPath := cosObjectPath(key)
	sig := cosSignRequest(c, http.MethodGet, host, uriPath, nil, nil, signTime)
	return scheme + "://" + host + uriPath + "?" + sig, nil
}

func cosSignedRequest(
	ctx context.Context,
	client *http.Client,
	cfg *COSConfig,
	method, scheme, host, uriPath string,
	queryPairs, extraHeaders [][2]string,
	body []byte,
	timeout time.Duration,
) (*http.Response, error) {
	reqURL := scheme + "://" + host + uriPath
	if len(queryPairs) > 0 {
		qs := make([]string, 0, len(queryPairs))
		for _, q := range queryPairs {
			qs = append(qs, cosURIEncode(q[0], true)+"="+cosURIEncode(q[1], true))
		}
		reqURL += "?" + strings.Join(qs, "&")
	}
	for attempt := 0; ; attempt++ {
		if err := sleepBackoff(ctx, attempt); err != nil {
			return nil, err
		}
		resp, err := cosSignedRequestOnce(ctx, client, cfg, method, host, uriPath, reqURL, queryPairs, extraHeaders, body, timeout)
		if err != nil {
			if attempt >= cosMaxRetry {
				return nil, err
			}
			continue
		}
		if (resp.StatusCode >= 200 && resp.StatusCode < 300) || !isRetryableStatus(resp.StatusCode) || attempt >= cosMaxRetry {
			return resp, nil
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
}

func cosSignedRequestOnce(
	ctx context.Context,
	client *http.Client,
	cfg *COSConfig,
	method, host, uriPath, reqURL string,
	queryPairs, extraHeaders [][2]string,
	body []byte,
	timeout time.Duration,
) (*http.Response, error) {
	now := time.Now().UTC().Unix()
	signTime := fmt.Sprintf("%d;%d", now, now+3600)
	signedExtras := make([][2]string, 0, len(extraHeaders)+1)
	for _, h := range extraHeaders {
		signedExtras = append(signedExtras, [2]string{strings.ToLower(h[0]), h[1]})
	}
	if body != nil {
		signedExtras = append(signedExtras, [2]string{"content-length", strconv.Itoa(len(body))})
	}
	auth := cosSignRequest(cfg, method, host, uriPath, queryPairs, signedExtras, signTime)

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
		return nil, fmt.Errorf("cos build request: %w", err)
	}
	req.Host = host
	req.Header.Set("Authorization", auth)
	for _, h := range extraHeaders {
		req.Header.Set(h[0], h[1])
	}
	if body != nil {
		req.ContentLength = int64(len(body))
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cos request failed: %w", err)
	}
	return resp, nil
}

func cosListBuckets(ctx context.Context, client *http.Client, secretID, secretKey, preferEndpoint string) ([]ListedBucket, error) {
	type target struct {
		scheme string
		host   string
	}
	targets := []target{{scheme: "https", host: "service.cos.myqcloud.com"}}
	if strings.TrimSpace(preferEndpoint) != "" {
		ps, ph := endpointSchemeHost(preferEndpoint)
		if ph != "" && ph != targets[0].host {
			targets = append(targets, target{scheme: ps, host: ph})
		}
	}
	var lastErr error
	for _, t := range targets {
		cfg := &COSConfig{SecretID: secretID, SecretKey: secretKey, Endpoint: t.scheme + "://" + t.host}
		buckets, err := cosListBucketsAt(ctx, client, cfg, t.scheme, t.host)
		if err == nil {
			return buckets, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func cosListBucketsAt(ctx context.Context, client *http.Client, cfg *COSConfig, scheme, host string) ([]ListedBucket, error) {
	resp, err := cosSignedRequest(ctx, client, cfg, http.MethodGet, scheme, host, "/", nil, nil, nil, 15*time.Second)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("读取存储桶列表失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := cmp.Or(extractXMLValue(string(body), "Message"), extractXMLValue(string(body), "Code"))
		if msg == "" {
			msg = string(body)
			if len(msg) > 300 {
				msg = msg[:300]
			}
		}
		return nil, fmt.Errorf("列举存储桶失败 (%d): %s", resp.StatusCode, msg)
	}
	return parseCOSBuckets(string(body)), nil
}

func parseCOSBuckets(body string) []ListedBucket {
	parts := strings.Split(body, "<Bucket>")
	out := make([]ListedBucket, 0, max(0, len(parts)-1))
	for _, block := range parts[1:] {
		name := extractXMLValue(block, "Name")
		if name == "" {
			continue
		}
		loc := cmp.Or(extractXMLValue(block, "Location"), extractXMLValue(block, "LocationConstraint"))
		ext, intra := "", ""
		if loc != "" {
			ext = "https://cos." + loc + ".myqcloud.com"
			intra = "https://cos-internal." + loc + ".tencentcos.cn"
		}
		out = append(out, ListedBucket{
			Name:             name,
			Location:         loc,
			ExtranetEndpoint: ext,
			IntranetEndpoint: intra,
		})
	}
	return out
}

func cosUploadFile(ctx context.Context, client *http.Client, cfg *COSConfig, objectKey string, data []byte, contentType, tags string) (string, error) {
	key := strings.TrimLeft(objectKey, "/")
	scheme, host := cfg.requestSchemeHost()
	path := cosObjectPath(key)
	var extras [][2]string
	if contentType != "" {
		extras = append(extras, [2]string{"Content-Type", contentType})
	}
	if tags != "" {
		extras = append(extras, [2]string{"x-cos-tagging", tags})
	}
	resp, err := cosSignedRequest(ctx, client, cfg, http.MethodPut, scheme, host, path, nil, extras, data, 300*time.Second)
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

func cosDeleteFile(ctx context.Context, client *http.Client, cfg *COSConfig, objectKey string) error {
	key := strings.TrimLeft(objectKey, "/")
	scheme, host := cfg.requestSchemeHost()
	path := cosObjectPath(key)
	resp, err := cosSignedRequest(ctx, client, cfg, http.MethodDelete, scheme, host, path, nil, nil, nil, 15*time.Second)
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

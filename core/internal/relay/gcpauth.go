package relay

// GCP service account → OAuth2 access token（丝滑度批 C，Google Vertex AI 用）。纯 stdlib
// 手写——与 sigv4/kling JWT 同哲学：**刻意不引 google.golang.org/api 或 oauth2 巨型依赖**。
//
// 流程（Google 服务账号 JWT-bearer 授权，标准算法）：
//   SA JSON（client_email + RSA private_key）→ 签一个 RS256 JWT assertion
//   → POST token_uri（grant_type=jwt-bearer）→ 拿短期 access_token（默认 1h）
//   → Bearer 调 Vertex。access_token 按 SA 缓存，按有效期比例提前刷新，避免每请求换 token。
//
// 安全：private_key 是敏感凭证——只在内存签名，绝不入日志/错误消息；缓存 key 用
// 账户、项目、令牌端点与密钥摘要；缓存的 access_token 短期、仅内存（与其它 provider 凭证同）。

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const gcpDefaultTokenURI = "https://oauth2.googleapis.com/token"
const gcpScope = "https://www.googleapis.com/auth/cloud-platform"

// gcpServiceAccount：SA JSON 的子集（下载的服务账号密钥文件）。
type gcpServiceAccount struct {
	Type        string `json:"type"`
	ProjectID   string `json:"project_id"`
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"` // PEM（PKCS#8 或 PKCS#1）
	TokenURI    string `json:"token_uri"`
}

// parseGCPServiceAccount 解析 + 校验 SA JSON。缺 token_uri 时补官方默认。
func parseGCPServiceAccount(saJSON string) (*gcpServiceAccount, error) {
	var sa gcpServiceAccount
	if err := json.Unmarshal([]byte(saJSON), &sa); err != nil {
		return nil, fmt.Errorf("vertex: service account 不是合法 JSON: %w", err)
	}
	if sa.ClientEmail == "" || sa.PrivateKey == "" || sa.ProjectID == "" {
		return nil, fmt.Errorf("vertex: service account 缺 client_email/private_key/project_id")
	}
	if sa.TokenURI == "" {
		sa.TokenURI = gcpDefaultTokenURI
	}
	return &sa, nil
}

type gcpCachedToken struct {
	token   string
	expiry  time.Time
	refresh time.Time
}

var (
	gcpTokenMu    sync.Mutex
	gcpFlights    singleflight.Group
	gcpTokenCache = map[string]gcpCachedToken{}
	// token_uri 由 admin 凭证提供，信任级别与渠道 base_url 同类，走裸 client。
	// ⚠️ 若未来把 vertex 加进 BYOK 白名单（byok.go），此处必须换 NewGuardedClient
	// 并在 parseGCPServiceAccount 校验 token_uri 的 scheme/host——否则租户可借 token_uri SSRF。
	gcpTokenHTTPClient = NewUpstreamClient(15 * time.Second)
)

// gcpAccessToken 用 SA 换 access token（带缓存）。now 便于测试注入；生产传 time.Now()。
func gcpAccessToken(ctx context.Context, sa *gcpServiceAccount, now time.Time) (string, error) {
	if token, managed, err := managedVertexToken(ctx, sa); err != nil || managed {
		return token, err
	}
	cacheKey := fmt.Sprintf("%x", sha256.Sum256([]byte(sa.ClientEmail+"|"+sa.ProjectID+"|"+sa.TokenURI+"|"+sa.PrivateKey)))
	started := time.Now()
	result, err, _ := gcpFlights.Do(cacheKey, func() (any, error) {
		gcpTokenMu.Lock()
		prior, ok := gcpTokenCache[cacheKey]
		gcpTokenMu.Unlock()
		if ok && now.Before(prior.expiry) && now.Before(prior.refresh) {
			return prior, nil
		}
		token, ttl, err := exchangeGCPToken(ctx, sa, now)
		if err != nil {
			if ok && now.Before(prior.expiry) {
				return prior, nil
			}
			return nil, err
		}
		expiry := now.Add(time.Duration(ttl) * time.Second)
		fresh := gcpCachedToken{token: token, expiry: expiry, refresh: time.Unix(refreshAt(now.Unix(), ttl, cacheKey), 0)}
		gcpTokenMu.Lock()
		gcpTokenCache[cacheKey] = fresh
		gcpTokenMu.Unlock()
		return fresh, nil
	})
	if err != nil {
		return "", err
	}
	cached := result.(gcpCachedToken)
	if !now.Add(time.Since(started)).Before(cached.expiry) {
		return "", ErrCredentialUnavailable
	}
	return cached.token, nil
}

func exchangeGCPToken(ctx context.Context, sa *gcpServiceAccount, now time.Time) (string, int64, error) {
	assertion, err := signGCPJWT(sa, now)
	if err != nil {
		return "", 0, ErrCredentialUnavailable
	}
	form := url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
		"assertion":  {assertion},
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, sa.TokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, ErrCredentialUnavailable
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := gcpTokenHTTPClient.Do(httpReq)
	if err != nil {
		return "", 0, ErrCredentialUnavailable
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || len(respBody) > 1<<20 {
		return "", 0, ErrCredentialUnavailable
	}
	if resp.StatusCode != http.StatusOK {
		// Do not echo identity-provider payloads, assertions or request URLs.
		return "", 0, fmt.Errorf("vertex: token exchange HTTP %d", resp.StatusCode)
	}
	var tr struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(respBody, &tr); err != nil || tr.AccessToken == "" {
		return "", 0, ErrCredentialUnavailable
	}
	if tr.ExpiresIn <= 0 || tr.ExpiresIn > 86400 || len(tr.AccessToken) > 16384 || strings.ContainsAny(tr.AccessToken, "\r\n") {
		return "", 0, ErrCredentialUnavailable
	}
	return tr.AccessToken, tr.ExpiresIn, nil
}

// signGCPJWT 构造并 RS256 签名 JWT assertion（iss=SA 邮箱，scope=cloud-platform，aud=token_uri）。
func signGCPJWT(sa *gcpServiceAccount, now time.Time) (string, error) {
	headerSeg := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims := map[string]any{
		"iss":   sa.ClientEmail,
		"scope": gcpScope,
		"aud":   sa.TokenURI,
		"iat":   now.Unix(),
		"exp":   now.Add(time.Hour).Unix(),
	}
	cb, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signingInput := headerSeg + "." + base64.RawURLEncoding.EncodeToString(cb)

	priv, err := parseRSAPrivateKey(sa.PrivateKey)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, h[:])
	if err != nil {
		return "", fmt.Errorf("vertex: JWT 签名失败: %w", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// parseRSAPrivateKey 解析 PEM RSA 私钥（SA 用 PKCS#8，兼容回退 PKCS#1）。
func parseRSAPrivateKey(pemStr string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemStr))
	if block == nil {
		return nil, fmt.Errorf("vertex: private_key 非 PEM 格式")
	}
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rk, ok := k.(*rsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("vertex: private_key 非 RSA")
		}
		return rk, nil
	}
	if rk, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return rk, nil
	}
	return nil, fmt.Errorf("vertex: private_key 无法解析（既非 PKCS#8 也非 PKCS#1）")
}

func gcpTruncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

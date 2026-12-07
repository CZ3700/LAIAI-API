package relay

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// GET /v1/models（OpenAI 兼容必备端点——LangChain/SDK 工具链普遍依赖）。
// 口径：已定价 且 至少有一个当前密钥分组可见活跃渠道服务 的模型才对外可见。
func (r *Relay) HandleListModels(c *gin.Context) {
	rdb := r.DB.WithContext(c.Request.Context()) // 纯读端点绑 ctx（审查 M-6）
	auth := c.GetHeader("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		relayErr(c, http.StatusUnauthorized, "missing api key")
		return
	}
	key, err := r.VerifyAPIKey(c.Request.Context(), strings.TrimPrefix(auth, "Bearer "))
	if err != nil {
		relayErr(c, http.StatusUnauthorized, "invalid api key")
		return
	}

	var prices []ModelPrice
	if err := rdb.Order("model").Find(&prices).Error; err != nil {
		relayErr(c, http.StatusInternalServerError, "model list failed")
		return
	}
	snap, err := r.cachedRouteSnapshot()
	if err != nil {
		relayErr(c, http.StatusInternalServerError, "model list failed")
		return
	}

	// model → 服务它的首个对当前 Key 分组可见活跃渠道 provider（owned_by 语义）
	servedBy := func(model string) (string, bool) {
		if !key.AllowsModel(model) {
			return "", false
		}
		if cands := snap.eligibleCandidates(key, model, nil, nil, nil); len(cands) > 0 {
			return cands[0].ch.Provider, true
		}
		if key.OrgID != 0 {
			for _, ch := range snap.byokByOrg[key.OrgID] {
				if ch.ServesModel(model) {
					return ch.Provider, true
				}
			}
		}
		return "", false
	}

	data := make([]gin.H, 0, len(prices))
	for _, p := range prices {
		provider, ok := servedBy(p.Model)
		if !ok {
			continue
		}
		data = append(data, gin.H{
			"id":       p.Model,
			"object":   "model",
			"owned_by": provider,
		})
	}
	c.JSON(http.StatusOK, gin.H{"object": "list", "data": data})
}

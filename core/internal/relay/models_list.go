package relay

import (
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
)

// GET /v1/models（OpenAI 兼容必备端点——LangChain/SDK 工具链普遍依赖）。
// 口径：已定价 且 至少有一个当前密钥分组可见活跃渠道服务 的模型才对外可见。
func (r *Relay) HandleListModels(c *gin.Context) {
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

	snap, err := r.cachedRouteSnapshot()
	if err != nil || r.checkViewAccess(c.Request.Context(), key, snap) != nil {
		relayErr(c, http.StatusServiceUnavailable, "model list unavailable")
		return
	}
	served := snap.visibleModels(key, r.Extensions)
	models := make([]string, 0, len(served))
	for model := range served {
		if snap.catalog.prices[model] != nil {
			models = append(models, model)
		}
	}
	slices.Sort(models)
	data := make([]gin.H, 0, len(models))
	for _, model := range models {
		provider := served[model]
		data = append(data, gin.H{
			"id":       model,
			"object":   "model",
			"owned_by": provider,
		})
	}
	c.JSON(http.StatusOK, gin.H{"object": "list", "data": data})
}

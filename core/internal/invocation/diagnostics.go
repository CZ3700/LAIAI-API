package invocation

import (
	"encoding/json"
	"github.com/laiai/laiai-next/core/internal/crypto"
	"strings"
	"time"
)

// A sealed diagnostic is never interchangeable with another organization,
// request or column. The existing keyring supports rotation and authenticated
// encryption. Expiry is checked on every read, independently of the sweeper.
const DiagnosticLifetime = 30 * 24 * time.Hour

type diagnostic struct {
	Org     uint64 `json:"org"`
	Request string `json:"request"`
	Field   string `json:"field"`
	Expires int64  `json:"expires"`
	Value   string `json:"value"`
}

func SealDiagnostic(kr *crypto.Keyring, orgID uint64, reqID, field, value string, now time.Time) string {
	if value == "" || kr == nil || reqID == "" {
		return ""
	}
	blob, err := json.Marshal(diagnostic{orgID, reqID, field, now.Add(DiagnosticLifetime).Unix(), value})
	if err != nil {
		return ""
	}
	out, err := kr.Encrypt(string(blob))
	if err != nil {
		return ""
	}
	return out
}

func OpenDiagnostic(kr *crypto.Keyring, orgID uint64, reqID, field, blob string, now time.Time) string {
	if blob == "" || kr == nil || !strings.HasPrefix(blob, "enc:v1:") {
		return ""
	}
	data, err := kr.Decrypt(blob)
	if err != nil {
		return ""
	}
	var d diagnostic
	if json.Unmarshal([]byte(data), &d) != nil || d.Org != orgID || d.Request != reqID || d.Field != field || d.Expires <= now.Unix() {
		return ""
	}
	return d.Value
}

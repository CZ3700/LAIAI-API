package adapterhost

import (
	"github.com/laiai/laiai-next/core/internal/adapterhost/wire"
	"github.com/laiai/laiai-next/core/internal/forward"
)

func decodeReply(raw []byte, out *wire.Reply) error {
	return forward.DecodeAdapterJSON(raw, out)
}

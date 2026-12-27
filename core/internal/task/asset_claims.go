package task

import (
	"context"

	"github.com/laiai/laiai-next/core/internal/relay"
)

type assetContextKey struct{}

// AssetReservation is an immutable proof of a live task owner. The converter
// rechecks it at dispatch and again when acquiring a durable reference.
type AssetReservation struct {
	TaskID       string
	Epoch        uint64
	Namespace    string
	DisableReuse bool
}

func ReservationForAssets(ctx context.Context) AssetReservation {
	v, _ := ctx.Value(assetContextKey{}).(AssetReservation)
	return v
}

func assetContext(ctx context.Context, run *taskRun, policy mediaPolicy, ch *relay.Channel, key string) context.Context {
	if run == nil {
		return ctx
	}
	return context.WithValue(ctx, assetContextKey{}, AssetReservation{TaskID: run.TaskID, Epoch: run.LeaseEpoch, Namespace: accountScope(policy, ch, key), DisableReuse: policy.DisableAssetReuse})
}

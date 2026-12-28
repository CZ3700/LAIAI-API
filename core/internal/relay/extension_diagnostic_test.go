package relay

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/laiai/laiai-next/core/internal/adapterhost"
)

func TestE02ResponseCode(t *testing.T) {
	for _, c := range []struct {
		err  error
		code string
	}{
		{adapterhost.ErrTimeout, "adapter_transform_timeout"},
		{adapterhost.ErrTransform, "adapter_transform_failed"},
		{adapterhost.ErrUnavailable, "adapter_worker_unavailable"},
		{adapterhost.ErrIsolation, "adapter_worker_unavailable"},
		{ErrAdapterUnavailable, "adapter_worker_unavailable"},
		{adapterhost.ErrInvalid, "adapter_output_invalid"},
		{adapterhost.ErrSequence, "adapter_output_invalid"},
		{ErrAdapterOutput, "adapter_output_invalid"},
		{errors.New(adapterhost.ErrTimeout.Error()), ""},
		{errUpstreamReported, ""},
	} {
		err := fmt.Errorf("synthetic detail: %w", c.err)
		if got := extensionResponseCode(err); got != c.code {
			t.Errorf("got code %q want %q", got, c.code)
		}
		if got := upstreamFailureStatus(err); got != http.StatusBadGateway {
			t.Errorf("public status=%d", got)
		}
		if code, brief := streamDiagnostic(err); code != "" || brief != "" {
			t.Error("internal code reached public stream")
		}
		for _, committed := range []bool{false, true} {
			r := resolveAttempt(usage{}, err, &wireWriter{committed: committed}, nil)
			if r.healthy() || r.capacity || (r.terminal == "timeout") != (c.err == adapterhost.ErrTimeout) ||
				(committed && r.delivery != "partial") || (!committed && r.delivery != "none") {
				t.Fatalf("unexpected stream outcome %+v", r)
			}
		}
	}
}

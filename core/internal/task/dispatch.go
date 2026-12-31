package task

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/relay"
)

type submitterKey struct{}
type readerKey struct{}

// Each slot spans one HTTP operation, never the lifetime of a video.
// In-progress jobs retain their durable account and credential checks even
// if a submitter subsequently loses permission to create new work.
type dispatchSlot struct {
	context.Context
	credential relay.CredentialDispatch
	once       sync.Once
	lease      *admission.Lease
	counter    *admission.Receipt
	breaker    *relay.CircuitPermit
	release    func()
	sent       bool
}

func (l *dispatchSlot) Close() {
	l.once.Do(func() {
		if !l.sent {
			_ = l.counter.Settle(l.Context, 0, true)
		}
		if l.breaker != nil {
			l.breaker.Finish(relay.CircuitCanceled)
		}
		l.lease.Close()
		if l.release != nil {
			l.release()
		}
	})
}

func (l *dispatchSlot) outcome(resp *http.Response, err error) {
	if l.breaker == nil {
		return
	}
	switch {
	case l.Err() != nil:
		l.breaker.Finish(relay.CircuitCanceled)
	case resp != nil && (resp.StatusCode < 200 || resp.StatusCode >= 300):
		l.breaker.Rejected(resp.StatusCode)
	case err != nil:
		l.breaker.Finish(relay.CircuitFailure)
	default:
		l.breaker.Finish(relay.CircuitSuccess)
	}
}

// Gate can be decorated to control selection. Keep the concrete route
// authority and dispatch checks even when the picker is wrapped.
func (s *Service) routeAuthority() (*relay.Relay, bool) {
	if r, ok := s.Dispatch.(*relay.Relay); ok && r != nil {
		return r, true
	}
	r, ok := s.Gate.(*relay.Relay)
	return r, ok && r != nil
}

func (s *Service) acquireDispatch(ctx context.Context, ch *relay.Channel, t *Task, attempt int, class string) (slot *dispatchSlot, err error) {
	download := class == "download"
	if download {
		class = "media"
	}
	guard, standard := s.Dispatch.(*relay.Relay)
	l := &dispatchSlot{Context: ctx}
	complete := false
	defer func() {
		if !complete {
			l.Close()
		}
	}()
	if !standard {
		if s.Dispatch != nil {
			var code int
			l.release, code = s.Dispatch.AcquireDispatch(ctx, ch, t.TaskID, attempt, class)
			if code == 429 {
				return nil, ErrConcurrencyLimit
			}
			if code != 0 || l.release == nil {
				return nil, errUnavailable
			}
		}
		guard, _ = s.Gate.(*relay.Relay)
	}
	if guard != nil {
		var code int
		l.lease, code = guard.AcquireDispatchLease(ctx, ch, t.OrgID, t.TaskID, attempt, class)
		if code == 429 {
			return nil, ErrConcurrencyLimit
		}
		if code != 0 {
			return nil, errUnavailable
		}
		l.Context = l.lease.Context
		if download {
			if key, _ := ctx.Value(readerKey{}).(*identity.APIKey); key != nil {
				if key.OrgID != t.OrgID || !key.AllowsModel(t.Model) || guard.CheckReader(l.Context, key) != nil {
					return nil, errUnavailable
				}
			}
		} else if class == "media" {
			if key, _ := ctx.Value(submitterKey{}).(*identity.APIKey); key != nil {
				if key.ID != t.APIKeyID || key.OrgID != t.OrgID || guard.CheckDispatch(l.Context, key, ch) != nil {
					return nil, errUnavailable
				}
			}
		}
		l.breaker, _, err = guard.AdmitTarget(l.Context, ch)
		if err != nil || l.breaker == nil {
			return nil, errUnavailable
		}
		l.counter, code = guard.DispatchWindow(l.Context, ch, t.TaskID, attempt)
		if code == 429 {
			return nil, errCreateWindow
		}
		if code != 0 {
			return nil, errUnavailable
		}
	}
	complete = true
	return l, nil
}

// The durable intent may have waited on a database lock. Recheck its owner
// and the authorization epoch before making the irreversible network call.
func (s *Service) canSend(ctx context.Context, ch *relay.Channel, t *Task) bool {
	if ctx.Err() != nil {
		return false
	}
	key, ok := ctx.Value(submitterKey{}).(*identity.APIKey)
	if !ok {
		return true
	}
	rl, ok := s.routeAuthority()
	return !ok || key.ID == t.APIKeyID && key.OrgID == t.OrgID && rl.CheckDispatch(ctx, key, ch) == nil
}

// Keep the dispatch alive until the last response byte is consumed and the
// caller closes the body. Each redirect is a separate, accounted exchange.
type downloadTransport struct {
	http.RoundTripper
	service *Service
	task    *Task
	target  *relay.Channel
}
type downloadBody struct {
	io.ReadCloser
	slot     *dispatchSlot
	response *http.Response
}

func (b *downloadBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF {
		b.slot.outcome(b.response, nil)
	} else if err != nil {
		b.slot.outcome(b.response, err)
	}
	return n, err
}
func (b *downloadBody) Close() error {
	defer b.slot.Close()
	return b.ReadCloser.Close()
}
func (d downloadTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	slot, err := d.service.acquireDispatch(req.Context(), d.target, d.task, 0, "download")
	if err != nil {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, err
	}
	handedOff := false
	defer func() {
		if !handedOff {
			slot.Close()
		}
	}()
	slot.sent = true
	resp, err := d.RoundTripper.RoundTrip(req.WithContext(slot.Context))
	if err != nil {
		slot.outcome(nil, err)
		return nil, err
	}
	if resp.StatusCode >= 400 || req.Method == http.MethodHead || resp.Body == http.NoBody {
		slot.outcome(resp, nil)
	}
	resp.Body = &downloadBody{ReadCloser: resp.Body, slot: slot, response: resp}
	handedOff = true
	return resp, nil
}

func (s *Service) downloadClient(ctx context.Context, t *Task, client *http.Client) (*http.Client, error) {
	if _, ok := s.routeAuthority(); !ok && s.Dispatch == nil {
		return client, nil
	}
	ch := &relay.Channel{}
	db := s.DB.WithContext(ctx)
	if err := db.First(ch, t.ChannelID).Error; err != nil {
		return nil, errUnavailable
	}
	if t.ChannelConfigID != 0 {
		relay.HydrateChannelConfig(db, ch, t.ChannelConfigID)
		if ch.Status != 1 || ch.SelectedConfigID != t.ChannelConfigID {
			return nil, errUnavailable
		}
	}
	if !taskTargetMatches(t, ch) {
		return nil, errUnavailable
	}
	transport := client.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	copy := *client
	copy.Transport = downloadTransport{RoundTripper: transport, service: s, task: t, target: ch}
	return &copy, nil
}

// Keep both protections. The signed adapter owns its original network
// policy (including the private-network and redirect rules). Every download
// still acquires a slot before the final live credential check and HTTP hop.
func (s *Service) resultClient(ctx context.Context, t *Task, ad Adaptor, client *http.Client, ch *relay.Channel, id uint64, model, enc string) (*http.Client, error) {
	ext, signed := ad.(*extensionTask)
	if signed {
		client = ext.client
	}
	copy := *client
	s.guardTaskClient(&copy, ch, t.OrgID, id, model, enc, !signed)
	return s.downloadClient(ctx, t, &copy)
}

func downloadLimited(c *gin.Context, err error) bool {
	switch {
	case errors.Is(err, ErrConcurrencyLimit), errors.Is(err, errCreateWindow):
		c.Header("Retry-After", "2")
		taskErr(c, 429, "download capacity exhausted")
	case errors.Is(err, errUnavailable):
		denyUnavailable(c)
	default:
		return false
	}
	return true
}

// Validate after acquiring a permit. A rotation or pause may have completed
// while the request was being constructed or waiting for a remote lease.
func (s *Service) continuationSlot(ctx context.Context, t *Task, ch *relay.Channel, attempt int, credID uint64, model, enc string) (*dispatchSlot, error) {
	return s.checkedContinuationSlot(ctx, t, ch, attempt, func(slot *dispatchSlot) error {
		return slot.credential.Validate(slot.Context, s.DB, ch, t.OrgID, credID, model, enc)
	})
}

func (s *Service) checkedContinuationSlot(ctx context.Context, t *Task, ch *relay.Channel, attempt int, validate func(*dispatchSlot) error) (*dispatchSlot, error) {
	slot, err := s.acquireDispatch(ctx, ch, t, attempt, "poll")
	if err != nil {
		return nil, err
	}
	if validate(slot) != nil || slot.Err() != nil {
		slot.Close()
		return nil, errPinnedCredential
	}
	return slot, nil
}

// A second-hop query spends a new permit. Release the query slot before
// fetching artifacts or starting the next stage, including under a cap of one.
func (s *Service) queryLegacy(ctx context.Context, t *Task, ad Adaptor, ch *relay.Channel, fwd *forward.ResolvedForward, credID uint64, model, remote string) (QueryResult, error) {
	cm := parseTaskRequestMeta(t.RequestMetaJSON).Cascade
	selected, credential, enc, err := s.matchContinuation(ctx, ch, t.OrgID, credID, model, func(id uint64, plain string) bool {
		if _, enhancer := ad.(volcMediaEnhanceTask); enhancer && cm != nil && cm.Stage == 2 {
			return cm.S2RouteEnc == "" || s.matchesSnapshot(cm.S2RouteEnc, ch, plain)
		}
		return s.matchesTaskAccount(ctx, t, ch, id, plain)
	})
	if err != nil {
		return QueryResult{}, err
	}
	ctx, err = s.authorizeVeo(ctx, ad, selected, credential)
	if err != nil {
		return QueryResult{}, errPinnedCredential
	}
	req, err := buildTaskQueryRequest(ctx, ad, ch, fwd, credential, remote)
	if err != nil {
		return QueryResult{}, errUnavailable
	}
	slot, err := s.continuationSlot(ctx, t, ch, 0, selected, model, enc)
	if err != nil {
		return QueryResult{}, err
	}
	defer slot.Close()
	slot.sent = true
	resp, err := s.adapterClient(ad).Do(req.WithContext(slot.Context))
	if err != nil {
		slot.outcome(nil, err)
		return QueryResult{}, errUnavailable
	}
	defer resp.Body.Close()
	slot.credential.Record(ctx, s.DB, ch, selected, model, enc, resp)
	result, err := parseTaskQuery(ad, resp, remote)
	slot.outcome(resp, err)
	return result, err
}
func (s *Service) fetchArtifactURL(ctx context.Context, t *Task, ch *relay.Channel, fetcher ResultFetcher, ref string) (string, error) {
	id, key, enc, err := s.taskCredential(ctx, t, ch)
	if err != nil {
		return "", errPinnedCredential
	}
	slot, err := s.continuationSlot(ctx, t, ch, 0, id, t.dispatchModel(), enc)
	if err != nil {
		return "", err
	}
	defer slot.Close()
	slot.sent = true
	if !taskTargetMatches(t, ch) || !s.acceptsNativeTask(ctx, t.OrgID, t.APIKeyID, t.TaskID) {
		return "", errPinnedCredential
	}
	client := s.credentialClient(ch, t.OrgID, id, t.dispatchModel(), enc)
	url, err := fetcher.FetchResultURL(slot.Context, client, ch, key, ref)
	slot.outcome(nil, err)
	return url, err
}

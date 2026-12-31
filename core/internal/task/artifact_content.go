package task

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/relay"
)

// ContentRequester is optional. The host owns HTTP, redirects, Range and headers.
type ContentRequester interface {
	ContentRequest(context.Context, *relay.Channel, string, string) (*http.Request, error)
}

func (veoTask) ContentRequest(ctx context.Context, ch *relay.Channel, credential, uri string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, errUnavailable
	}
	origin, err := url.Parse(ch.BaseURL)
	if err != nil {
		return nil, errUnavailable
	}
	// A pre-signed CDN URL may be used without the vendor's API header.
	if strings.EqualFold(origin.Scheme, req.URL.Scheme) && strings.EqualFold(origin.Host, req.URL.Host) {
		req.Header.Set("X-Goog-Api-Key", credential)
	}
	return req, nil
}
func (soraTask) ContentRequest(ctx context.Context, ch *relay.Channel, credential, videoID string) (*http.Request, error) {
	if videoID == "" || strings.ContainsAny(videoID, "/\\?#") || videoID == "." || videoID == ".." {
		return nil, errUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(ch.BaseURL, "/")+"/videos/"+url.PathEscape(videoID)+"/content", nil)
	if err != nil {
		return nil, errUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+credential)
	return req, nil
}

func (s *Service) artifactTask(c *gin.Context) *Task {
	key, ok := s.authKey(c)
	if !ok {
		return nil
	}
	if !key.AllowsIP(c.ClientIP()) {
		taskErr(c, 403, "this api key is not allowed from your ip address")
		return nil
	}
	t, err := s.getForKey(c.Request.Context(), key, c.Param("id"), true)
	if err != nil {
		taskLookupError(c, err)
		return nil
	}
	if t.WorkflowVersion != 2 || t.hideArtifacts {
		taskErr(c, 404, "task not found")
		return nil
	}
	return t
}

func (s *Service) HandleArtifacts(c *gin.Context) {
	t := s.artifactTask(c)
	if t == nil {
		return
	}
	if t.Artifacts == nil {
		t.Artifacts = []ArtifactView{}
	}
	c.Header("Cache-Control", "private, no-store")
	c.JSON(200, gin.H{"id": t.TaskID, "artifacts": t.Artifacts, "status": t.Status, "phase": t.Phase})
}
func (s *Service) HandleArtifactContent(c *gin.Context) {
	t := s.artifactTask(c)
	if t == nil {
		return
	}
	ordinal, err := strconv.Atoi(c.Param("ordinal"))
	if err != nil || ordinal < 1 {
		taskErr(c, 404, "artifact not found")
		return
	}
	s.serveArtifact(c, t, ordinal)
}

// Only a single byte interval is supported. Avoid forwarding ambiguous values,
// multiple Range lines and multi-part range requests.
func singleRange(h http.Header) bool {
	values := h.Values("Range")
	if len(values) == 0 {
		return true
	}
	if len(values) != 1 {
		return false
	}
	interval, ok := strings.CutPrefix(values[0], "bytes=")
	if !ok {
		return false
	}
	left, right, ok := strings.Cut(interval, "-")
	if !ok || left == "" && right == "" {
		return false
	}
	number := func(s string) (uint64, bool) {
		if s == "" {
			return 0, true
		}
		value, err := strconv.ParseUint(s, 10, 63)
		return value, err == nil
	}
	start, sok := number(left)
	end, eok := number(right)
	return sok && eok && (left != "" || end > 0) && (right == "" || end >= start)
}

var downloadHeaders = [...]string{"Range", "If-Range", "If-Match", "If-None-Match", "If-Modified-Since", "If-Unmodified-Since"}

func conditionalDownload(req *http.Request) bool {
	if req.Method == http.MethodHead {
		return true
	}
	for _, name := range downloadHeaders {
		if len(req.Header.Values(name)) != 0 {
			return true
		}
	}
	return false
}

func legacyDownloadClient(c *gin.Context, private bool) *http.Client {
	if !singleRange(c.Request.Header) {
		c.Status(http.StatusRequestedRangeNotSatisfiable)
		return nil
	}
	return guardedDownload(private, c.Request.Header)
}

func copyValidators(dst, src http.Header) {
	for _, name := range downloadHeaders {
		if v := src.Get(name); v != "" {
			dst.Set(name, v)
		}
	}
	dst.Set("Accept-Encoding", "identity")
}

// Resolve a neutral storage MIME type only for the expected media kind.
// Never promote an explicit error document or unrelated media to a file.
func safeContentType(raw, kind string) string {
	typ, _, err := mime.ParseMediaType(raw)
	if err != nil && raw != "" || strings.HasSuffix(typ, "+xml") || strings.HasSuffix(typ, "+json") {
		return ""
	}
	defaultType := ""
	switch kind {
	case "video":
		if strings.HasPrefix(typ, "video/") {
			return typ
		}
		defaultType = "video/mp4"
	case "audio":
		if strings.HasPrefix(typ, "audio/") {
			return typ
		}
		if typ == "application/ogg" {
			return "audio/ogg"
		}
		defaultType = "audio/mpeg"
	case "image", "cover", "last_frame":
		switch typ {
		case "image/jpeg", "image/png", "image/webp", "image/gif", "image/avif":
			return typ
		}
		defaultType = "image/jpeg"
	}
	switch typ {
	case "", "application/octet-stream", "binary/octet-stream", "application/binary", "text/plain":
		return defaultType
	default:
		return ""
	}
}

// Some signed links return XML, HTML or JSON errors with HTTP 200 and a
// generic binary MIME type. Check the beginning without draining the media.
// A byte range inside a file has no signature. Only verify its envelope.
func checkedArtifactStream(resp *http.Response, kind string, head bool) (string, io.Reader, error) {
	ct := safeContentType(resp.Header.Get("Content-Type"), kind)
	if ct == "" || len(resp.Header.Values("Content-Type")) > 1 || !head && resp.ContentLength == 0 {
		return "", nil, errUnavailable
	}
	if head || resp.StatusCode == 206 && !strings.HasPrefix(resp.Header.Get("Content-Range"), "bytes 0-") {
		return ct, resp.Body, nil
	}
	reader := bufio.NewReaderSize(resp.Body, 512)
	// Probe only past a possible BOM and leading whitespace. The first
	// ordinary binary byte releases the reader, including for live streams.
	for n := 1; n <= reader.Size(); n++ {
		b, err := reader.Peek(n)
		if err != nil {
			return "", nil, errUnavailable
		}
		if n < 3 && b[0] == 0xef {
			continue
		}
		if n == 3 && bytes.Equal(b, []byte{0xef, 0xbb, 0xbf}) {
			continue
		}
		switch b[n-1] {
		case ' ', '\n', '\t', '\r':
			continue
		case '<', '{', '[':
			return "", nil, errUnavailable
		default:
			return ct, reader, nil
		}
	}
	return "", nil, errUnavailable
}

func guardedDownload(allowPrivate bool, headers http.Header) *http.Client {
	client := relay.NewGuardedMediaClient(2*time.Minute, allowPrivate)
	policy := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := policy(req, via); err != nil {
			return err
		}
		if relay.ValidateAdvancedUpstreamURL(req.URL.String(), allowPrivate) != nil {
			return http.ErrUseLastResponse
		}
		req.Header.Del("Referer")
		copyValidators(req.Header, headers)
		return nil
	}
	return client
}

func (s *Service) openArtifact(req *http.Request, t *Task, ordinal int, a Artifact, client *http.Client, allowPrivate bool) (*http.Response, error) {
	ctx := req.Context()
	var err error
	var out *http.Request
	if a.URL != "" {
		if !s.acceptsNativeTask(ctx, t.OrgID, t.APIKeyID, t.TaskID) {
			return nil, errUnavailable
		}
		client, err = s.downloadClient(ctx, t, client)
		if err != nil {
			return nil, err
		}
		out, err = http.NewRequestWithContext(ctx, req.Method, a.URL, nil)
	} else {
		ch, credID, key, enc, chErr := s.continuationChannel(ctx, t)
		if chErr != nil {
			return nil, errUnavailable
		}
		fwd, fwdErr := s.fixedRoute(t, ch)
		if fwdErr != nil {
			return nil, errUnavailable
		}
		ad, adErr := s.taskAdaptor(ctx, ch, fwd, t.OrgID, t.APIKeyID, t.dispatchModel(), t.TaskID, t)
		if adErr != nil {
			return nil, errUnavailable
		}
		ctx, err = s.authorizeVeo(ctx, ad, credID, key)
		if err != nil || s.validateDispatchCredential(ctx, ch, t.OrgID, credID, t.dispatchModel(), enc) != nil {
			return nil, errUnavailable
		}
		if ext, ok := ad.(*extensionTask); ok {
			ext.customerTask, ext.ordinal = t, ordinal
		}
		client, err = s.resultClient(ctx, t, ad, client, ch, credID, t.dispatchModel(), enc)
		if err != nil {
			return nil, err
		}
		switch impl := ad.(type) {
		case ContentRequester:
			out, err = impl.ContentRequest(ctx, ch, key, a.Ref)
		case ContentStreamer:
			// Legacy plugins may not support range. A full response remains 200.
			stream, ct, streamErr := impl.StreamResult(ctx, client, ch, key, a.Ref)
			if streamErr != nil {
				return nil, streamErr
			}
			return &http.Response{StatusCode: 200, Body: stream, ContentLength: -1, Header: http.Header{"Content-Type": []string{ct}}}, nil
		default:
			return nil, errUnavailable
		}
	}
	if err != nil {
		return nil, errUnavailable
	}
	return requestArtifact(req, out, client, allowPrivate)
}

func requestArtifact(req, out *http.Request, client *http.Client, allowPrivate bool) (*http.Response, error) {
	if out == nil || out.URL == nil || relay.ValidateAdvancedUpstreamURL(out.URL.String(), allowPrivate) != nil {
		return nil, errUnavailable
	}
	out.Method = req.Method
	copyValidators(out.Header, req.Header)
	return client.Do(out)
}

// A syntactically valid 206 for another interval would silently splice
// different bytes into a resumed file. Match the requested interval, including
// suffix and clipped ranges, and confirm the strong validator if supplied.
func validContentRange(resp *http.Response, request http.Header) bool {
	var start, end, total int64
	value := resp.Header.Get("Content-Range")
	n, err := fmt.Sscanf(value, "bytes %d-%d/%d", &start, &end, &total)
	if n != 3 || err != nil || len(resp.Header.Values("Content-Range")) != 1 || start < 0 || end < start || total <= end || value != fmt.Sprintf("bytes %d-%d/%d", start, end, total) {
		return false
	}
	if resp.ContentLength >= 0 && resp.ContentLength != end-start+1 {
		return false
	}
	if validator := request.Get("If-Range"); validator != "" {
		if strings.HasPrefix(validator, `"`) {
			if validator != resp.Header.Get("ETag") {
				return false
			}
		} else {
			date, err := http.ParseTime(validator)
			if err != nil || date.UTC().Format(http.TimeFormat) != resp.Header.Get("Last-Modified") {
				return false
			}
		}
	}
	interval, ok := strings.CutPrefix(request.Get("Range"), "bytes=")
	if !ok || !singleRange(request) {
		return false
	}
	left, right, _ := strings.Cut(interval, "-")
	first, _ := strconv.ParseInt(left, 10, 64)
	last, _ := strconv.ParseInt(right, 10, 64)
	if left == "" {
		first = max(0, total-last)
	}
	if left == "" || right == "" {
		last = total - 1
	}
	if start != first || end != min(last, total-1) {
		return false
	}
	// Bound chunked responses by the interval the client was promised.
	resp.ContentLength = end - start + 1
	return true
}

func (s *Service) serveArtifact(c *gin.Context, t *Task, ordinal int) {
	ctx := c.Request.Context()
	row, a, err := s.loadArtifact(ctx, t, ordinal)
	if err != nil {
		taskLookupError(c, err)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	if !singleRange(c.Request.Header) {
		c.Status(416)
		return
	}
	if a.Kind == "text" {
		c.Header("Content-Type", "text/plain; charset=utf-8")
		http.ServeContent(c.Writer, c.Request, "result.txt", t.SubmittedAt, strings.NewReader(a.Text))
		if c.Request.Method == "GET" && c.Writer.Status() == 200 && c.Writer.Size() == len(a.Text) {
			s.markDownloaded(ctx, t, ordinal, int64(len(a.Text)), "text/plain")
		}
		return
	}
	private := relay.AllowPrivateFromDB(s.DB.WithContext(ctx))
	client := guardedDownload(private, c.Request.Header)
	defer client.CloseIdleConnections()
	resp, err := s.openArtifact(c.Request, t, row.Ordinal, a, client, private)
	if err == nil && (resp.StatusCode == 403 || resp.StatusCode == 404 || resp.StatusCode == 410) {
		resp.Body.Close()
		if a, err = s.refreshArtifact(ctx, t, row, a); err == nil {
			resp, err = s.openArtifact(c.Request, t, row.Ordinal, a, client, private)
		}
	}
	if err != nil {
		if downloadLimited(c, err) {
			return
		}
		taskErr(c, 502, "content unavailable, retry later")
		return
	}
	defer resp.Body.Close()
	s.writeArtifactResponse(c, t, ordinal, a.Kind, resp)
}

// The legacy caller supplies the authorized, capacity-limited client. Read
// only the original artifact. No route reconstruction or link renewal here.
func (s *Service) legacyVideoResponse(c *gin.Context, t *Task, client *http.Client, private bool, out *http.Request) {
	resp, err := requestArtifact(c.Request, out, client, private)
	// Preserve the old GET-backed HEAD only when the origin explicitly
	// lacks HEAD. Re-enter the same transport and close GET without copying.
	if err == nil && c.Request.Method == http.MethodHead &&
		(resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented) {
		resp.Body.Close()
		get := out.Clone(out.Context())
		get.Method = http.MethodGet
		resp, err = client.Do(get)
	}
	if err != nil {
		if !downloadLimited(c, err) {
			taskErr(c, 502, "content unavailable, retry later")
		}
		return
	}
	defer resp.Body.Close()
	c.Header("Cache-Control", "private, max-age=3600")
	c.Header("X-Content-Type-Options", "nosniff")
	s.writeArtifactResponse(c, t, 0, "video", resp)
}

func (s *Service) writeArtifactResponse(c *gin.Context, t *Task, ordinal int, kind string, resp *http.Response) {
	switch resp.StatusCode {
	case 200, 304, 412, 416:
	case 206:
		if !validContentRange(resp, c.Request.Header) {
			taskErr(c, 502, "invalid content range")
			return
		}
	default:
		taskErr(c, 502, "content unavailable, retry later")
		return
	}
	if !boundedCreativeContent(c, t, kind, resp) {
		return
	}
	var ct string
	var src io.Reader
	if resp.StatusCode == 200 || resp.StatusCode == 206 {
		var err error
		ct, src, err = checkedArtifactStream(resp, kind, c.Request.Method == http.MethodHead)
		if err != nil {
			taskErr(c, 502, "invalid artifact response")
			return
		}
	}
	for _, key := range []string{"ETag", "Last-Modified", "Accept-Ranges"} {
		if v := resp.Header.Get(key); v != "" {
			c.Header(key, v)
		}
	}
	if resp.StatusCode == 206 || resp.StatusCode == 416 {
		if v := resp.Header.Get("Content-Range"); v != "" {
			c.Header("Content-Range", v)
		}
	}
	if resp.StatusCode != 200 && resp.StatusCode != 206 {
		c.Status(resp.StatusCode)
		return
	}
	c.Header("Content-Type", ct)
	if resp.ContentLength >= 0 {
		c.Header("Content-Length", strconv.FormatInt(resp.ContentLength, 10))
	}
	c.Status(resp.StatusCode)
	if c.Request.Method == http.MethodHead {
		return
	}
	if resp.StatusCode == 206 {
		src = io.LimitReader(src, resp.ContentLength)
	}
	n, err := io.Copy(c.Writer, src)
	if err != nil || resp.ContentLength >= 0 && resp.ContentLength != n {
		// Headers may already be committed. Notify in-process consumers, too,
		// without exposing the transport error (it can contain a signed URL).
		c.Abort()
		s.Log.Warn("artifact download interrupted", "task", t.TaskID, "ordinal", ordinal)
		return
	}
	if ordinal > 0 && resp.StatusCode == 200 && n > 0 {
		s.markDownloaded(c.Request.Context(), t, ordinal, n, ct)
	}
}

func (s *Service) markDownloaded(ctx context.Context, t *Task, ordinal int, n int64, mediaType string) {
	if err := s.customerArtifacts(ctx, t).Where("ordinal=?", ordinal).
		Updates(map[string]any{"byte_size": n, "state": "downloaded", "media_type": mediaType}).Error; err != nil {
		s.Log.Warn("artifact download receipt unavailable", "task", t.TaskID, "ordinal", ordinal)
	}
}

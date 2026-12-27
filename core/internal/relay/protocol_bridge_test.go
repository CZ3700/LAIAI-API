package relay

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

type brokenBridgeClient struct {
	gin.ResponseWriter
	writes int
}

func (w *brokenBridgeClient) Write(b []byte) (int, error) { w.writes++; return 0, io.ErrClosedPipe }

const bridgeTestChat = `{"id":"c","choices":[{"message":{"content":"hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":1}}`
const bridgeTestStream = "data: " + `{"id":"c","choices":[{"delta":{"content":"hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":1}}` + "\n\ndata: [DONE]\n\n"

func TestP07BridgeClientFailure(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, cancelled := range []bool{false, true} {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			client := &brokenBridgeClient{ResponseWriter: c.Writer}
			c.Writer = client
			data := bridgeTestChat
			if stream {
				data = bridgeTestStream
			}
			if cancelled {
				ctx, cancel := context.WithCancel(c.Request.Context())
				cancel()
				c.Request = c.Request.WithContext(ctx)
			}
			_, _, err := (responsesBridge{adapter: openaiAdapter{}}).pipe(c, strings.NewReader(data), stream)
			if !cancelled && (!errors.Is(err, io.ErrClosedPipe) || client.writes != 1) {
				t.Errorf("stream=%v writes=%d err=%v", stream, client.writes, err)
			}
			if cancelled && (err == nil || client.writes != 0) {
				t.Errorf("cancelled stream=%v writes=%d err=%v", stream, client.writes, err)
			}
		}
	}
}

func TestP07BridgeEventFraming(t *testing.T) {
	multi := strings.Replace(bridgeTestStream, `"choices":`, "\"choices\":\r\ndata: ", 1)
	multi = strings.Replace(multi, `"usage":`, "\"usage\":\r\ndata: ", 1)
	for _, data := range []string{bridgeTestStream, multi} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
		u, _, err := (responsesBridge{adapter: openaiAdapter{}}).pipe(c, strings.NewReader(data), true)
		if err != nil || !bytes.Contains(rec.Body.Bytes(), []byte("event: response.completed")) || !u.Present || u.PromptTokens != 3 || u.CompletionTokens != 1 {
			t.Errorf("multiline=%v usage=%v err=%v", data == multi, u, err)
		}
	}
}

func TestP07BridgeClientCancelledDuringGrace(t *testing.T) {
	client, cancel := context.WithCancel(context.Background())
	cancel()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	grace := withStreamRuntime(c.Request.Context(), streamRuntimeCfg{origClientCtx: client})
	c.Request = c.Request.WithContext(grace)
	_, _, err := (responsesBridge{adapter: openaiAdapter{}}).pipe(c, strings.NewReader(bridgeTestStream), true)
	if !errors.Is(err, context.Canceled) || rec.Body.Len() != 0 {
		t.Errorf("wrote after original client left: bytes=%d err=%v", rec.Body.Len(), err)
	}
}

func TestP07BridgeInvalidUsage(t *testing.T) {
	for _, body := range []string{
		`{"prompt_tokens":3,"completion_tokens":-1}`,
		`{"prompt_tokens":3,"completion_tokens":1,"total_tokens":5}`,
		`{"prompt_tokens":3,"completion_tokens":1,"completion_tokens_details":{"reasoning_tokens":2}}`,
		`{"prompt_tokens":3,"completion_tokens":1,"prompt_tokens_details":{"cached_tokens":4}}`,
		`{"prompt_tokens":3}`,
	} {
		for _, stream := range []bool{false, true} {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			data := bridgeTestChat
			if stream {
				data = bridgeTestStream
			}
			data = strings.Replace(data, `{"prompt_tokens":3,"completion_tokens":1}`, body, 1)
			u, _, err := (responsesBridge{adapter: openaiAdapter{}}).pipe(c, strings.NewReader(data), stream)
			if err == nil || u.Present || u.PromptTokens != 0 || u.CompletionTokens != 0 || strings.Contains(rec.Body.String(), "response.completed") {
				t.Errorf("invalid usage escaped stream=%v usage=%+v err=%v", stream, u, err)
			}
		}
	}
}

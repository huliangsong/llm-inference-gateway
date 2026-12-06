package chat

import (
	"net/http"

	"gateway/internal/logic/chat"
	"gateway/internal/svc"
	"gateway/internal/types"
	"github.com/zeromicro/go-zero/rest/httpx"
)

func ChatHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.ChatRequest
		if err := httpx.Parse(r, &req); err != nil {
			httpx.ErrorCtx(r.Context(), w, err)
			return
		}

		l := chat.NewChatLogic(r.Context(), svcCtx)

		// 流式请求：SSE 逐块推送
		if req.Stream {
			flusher, ok := w.(http.Flusher)
			if !ok {
				httpx.ErrorCtx(r.Context(), w, &streamError{msg: "不支持流式响应", code: 500})
				return
			}
			if err := l.ChatStream(&req, w, flusher); err != nil {
				// 错误已在 ChatStream 内部通过 SSE 写回，这里不重复
				return
			}
			return
		}

		// 非流式请求
		resp, err := l.Chat(&req)
		if err != nil {
			httpx.ErrorCtx(r.Context(), w, err)
		} else {
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}

type streamError struct {
	msg  string
	code int
}

func (e *streamError) Error() string { return e.msg }
func (e *streamError) Code() int     { return e.code }
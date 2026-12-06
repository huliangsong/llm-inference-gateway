// Code scaffolded by goctl. Safe to edit.
// goctl 1.9.2

package chat

import (
	"net/http"

	"gateway/internal/logic/chat"
	"gateway/internal/svc"
	"github.com/zeromicro/go-zero/rest/httpx"
)

func TaskStatusHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		l := chat.NewTaskStatusLogic(r.Context(), svcCtx)
		resp, err := l.TaskStatus()
		if err != nil {
			httpx.ErrorCtx(r.Context(), w, err)
		} else {
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}

package emby

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	p115 "github.com/Alumos/foyer/p115client-go"
)

func (h *Handler) playbackInfo(w http.ResponseWriter, r *http.Request) {
	it, err := h.find(r)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{
		"MediaSources": []any{mediaSource(it, readToken(r))}, "PlaySessionId": rand.Text(),
	})
}

// stream 跳转到 115 的直链，视频流量不经过 Foyer。
//
// 直链只认换取时的 User-Agent，所以用播放器这次请求的 User-Agent 去换。
func (h *Handler) stream(w http.ResponseWriter, r *http.Request) {
	it, err := h.find(r)
	if err != nil {
		h.fail(w, err)
		return
	}
	link, err := h.links.Link(r.Context(), it.File.AccountID, it.File.PickCode, r.UserAgent())
	switch {
	case errors.Is(err, p115.ErrNotFound):
		h.log.Warn("115 上找不到影片文件", "item", it.ID)
		http.Error(w, "Not Found", http.StatusNotFound)
	case err != nil:
		if !errors.Is(err, context.Canceled) {
			h.log.Warn("换取直链失败", "item", it.ID, "error", err)
		}
		http.Error(w, "Service Unavailable", http.StatusServiceUnavailable)
	default:
		w.Header().Set("Location", link)
		// 有的播放器每取一段都先回来问地址，一秒几十次。直链至少还有一分钟有效，让它先记住。
		w.Header().Set("Cache-Control", "private, max-age=60")
		w.Header().Set("Vary", "User-Agent")
		w.WriteHeader(http.StatusFound)
	}
}

func (h *Handler) playing(w http.ResponseWriter, r *http.Request) { h.report(w, r, h.library.Progress) }

func (h *Handler) stopped(w http.ResponseWriter, r *http.Request) { h.report(w, r, h.library.Stop) }

func (h *Handler) report(w http.ResponseWriter, r *http.Request,
	save func(ctx context.Context, userID, id int64, position time.Duration) error) {
	var in struct {
		ItemID        string `json:"ItemId"`
		PositionTicks *int64
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}
	it, err := h.findID(r, in.ItemID)
	// 有的客户端在开始时不带位置，这时保留原来的。
	if err == nil && in.PositionTicks != nil {
		err = save(r.Context(), currentUser(r).ID, it.ID, fromTicks(*in.PositionTicks))
	}
	if err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

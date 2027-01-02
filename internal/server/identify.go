package server

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/Alumos/foyer/internal/ai"
	"github.com/Alumos/foyer/internal/library"
	"github.com/Alumos/foyer/internal/settings"
	"github.com/Alumos/foyer/internal/tmdb"
)

const (
	maxSecret  = 2048
	maxAIName  = 100
	maxMatches = 2000
)

// registerIdentify 注册识别的设置和待处理接口，只给管理员用。密钥只进不出。
func (h *handler) registerIdentify(api *http.ServeMux) {
	handle := func(pattern string, next func(http.ResponseWriter, *http.Request) error) {
		api.HandleFunc(pattern, requireAdmin(func(w http.ResponseWriter, r *http.Request) {
			if err := next(w, r); err != nil {
				h.identifyError(w, err)
			}
		}))
	}
	// changed 在设置改好后，让等着重试的文件马上再试。
	changed := func(w http.ResponseWriter, r *http.Request, err error) error {
		if err == nil {
			err = h.identify.Retry(r.Context())
		}
		if err == nil {
			w.WriteHeader(http.StatusNoContent)
		}
		return err
	}

	handle("GET /api/settings/tmdb", func(w http.ResponseWriter, r *http.Request) error {
		key, err := h.settings.TMDbKey(r.Context())
		if err == nil {
			writeJSON(w, http.StatusOK, map[string]bool{"saved": key != ""})
		}
		return err
	})
	handle("PUT /api/settings/tmdb", func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			Key string `json:"key"`
		}
		if !decode(w, r, &in) {
			return nil
		}
		in.Key = strings.TrimSpace(in.Key)
		if !validSecret(in.Key) {
			return errInvalid
		}
		return changed(w, r, h.settings.SetTMDbKey(r.Context(), in.Key))
	})
	handle("POST /api/settings/tmdb/check", func(w http.ResponseWriter, r *http.Request) error {
		err := h.tmdb.Check(r.Context())
		if err == nil {
			w.WriteHeader(http.StatusNoContent)
		}
		return err
	})
	handle("GET /api/settings/proxy", func(w http.ResponseWriter, r *http.Request) error {
		p, err := h.settings.Proxy(r.Context())
		if err == nil {
			writeJSON(w, http.StatusOK, p)
		}
		return err
	})
	handle("PUT /api/settings/proxy", func(w http.ResponseWriter, r *http.Request) error {
		var in settings.Proxy
		if !decode(w, r, &in) {
			return nil
		}
		in.URL = strings.TrimSpace(in.URL)
		if len(in.URL) > maxSecret {
			return errInvalid
		}
		return changed(w, r, h.settings.SetProxy(r.Context(), in))
	})

	type provider struct {
		settings.Provider
		Key string `json:"key"`
	}
	save := func(w http.ResponseWriter, r *http.Request, id int64) error {
		var in provider
		if !decode(w, r, &in) {
			return nil
		}
		in.ID, in.Name, in.Model, in.Key = id, strings.TrimSpace(in.Name), strings.TrimSpace(in.Model), strings.TrimSpace(in.Key)
		if in.Name == "" || utf8.RuneCountInString(in.Name) > maxAIName || in.Model == "" || len(in.Model) > maxSecret || len(in.BaseURL) > maxSecret || !validSecret(in.Key) {
			return errInvalid
		}
		return changed(w, r, h.settings.SaveProvider(r.Context(), in.Provider, in.Key))
	}
	handle("GET /api/ai/providers", func(w http.ResponseWriter, r *http.Request) error {
		providers, err := h.settings.Providers(r.Context())
		if err == nil {
			writeJSON(w, http.StatusOK, providers)
		}
		return err
	})
	handle("POST /api/ai/providers", func(w http.ResponseWriter, r *http.Request) error { return save(w, r, 0) })
	handle("PUT /api/ai/providers/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, ok := pathID(w, r)
		if !ok {
			return nil
		}
		return save(w, r, id)
	})
	handle("DELETE /api/ai/providers/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, ok := pathID(w, r)
		if !ok {
			return nil
		}
		return changed(w, r, h.settings.RemoveProvider(r.Context(), id))
	})
	handle("PUT /api/ai/order", func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			IDs []int64 `json:"ids"`
		}
		if !decode(w, r, &in) {
			return nil
		}
		return changed(w, r, h.settings.SortProviders(r.Context(), in.IDs))
	})
	// 取模型列表也就核对了地址和密钥，不另设测试接口。
	handle("POST /api/ai/models", func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			ID      int64  `json:"id"`
			BaseURL string `json:"baseUrl"`
			Key     string `json:"key"`
		}
		if !decode(w, r, &in) {
			return nil
		}
		if in.Key = strings.TrimSpace(in.Key); !validSecret(in.Key) {
			return errInvalid
		}
		models, err := h.settings.Models(r.Context(), in.ID, in.BaseURL, in.Key)
		if err == nil {
			writeJSON(w, http.StatusOK, models)
		}
		return err
	})

	handle("GET /api/pending", func(w http.ResponseWriter, r *http.Request) error {
		pending, err := h.identify.Pending(r.Context())
		if err == nil {
			writeJSON(w, http.StatusOK, pending)
		}
		return err
	})
	handle("POST /api/pending/match", func(w http.ResponseWriter, r *http.Request) error {
		in, err := decodeMatch(w, r)
		if in == nil {
			return err
		}
		if err := h.identify.Match(r.Context(), in.Kind, in.TMDbID, in.Files); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
	handle("GET /api/tmdb/search", func(w http.ResponseWriter, r *http.Request) error {
		kind, query := r.URL.Query().Get("kind"), strings.TrimSpace(r.URL.Query().Get("query"))
		if !validKind(kind) || query == "" || len(query) > maxSecret {
			return errInvalid
		}
		works, err := h.identify.SearchWorks(r.Context(), kind, query)
		if err == nil {
			writeJSON(w, http.StatusOK, works)
		}
		return err
	})
	handle("GET /api/tmdb/posters/{name}", func(w http.ResponseWriter, r *http.Request) error {
		data, contentType, err := h.tmdb.Poster(r.Context(), r.PathValue("name"))
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, max-age=86400")
		_, _ = w.Write(data)
		return nil
	})
}

type matchRequest struct {
	Kind   string                `json:"kind"`
	TMDbID int                   `json:"tmdbId"`
	Files  []library.PendingFile `json:"files"`
}

// decodeMatch 读出用户选定的作品和视频。返回 nil 时不用再处理，已经写了错误或要返回 err。
func decodeMatch(w http.ResponseWriter, r *http.Request) (*matchRequest, error) {
	var in matchRequest
	if !decode(w, r, &in) {
		return nil, nil
	}
	if !validKind(in.Kind) || in.TMDbID <= 0 || len(in.Files) == 0 || len(in.Files) > maxMatches {
		return nil, errInvalid
	}
	for _, f := range in.Files {
		for _, n := range []*int{f.Season, f.Episode, f.EpisodeEnd} {
			if n != nil && (*n < 0 || *n > 9999) {
				return nil, errInvalid
			}
		}
	}
	return &in, nil
}

var errInvalid = errors.New("请求内容无效")

func validKind(kind string) bool { return kind == library.KindMovie || kind == library.KindSeries }

// validSecret 检查密钥能不能放进请求头。
func validSecret(s string) bool {
	return len(s) <= maxSecret && strings.IndexFunc(s, func(r rune) bool { return r <= ' ' || r > '~' }) < 0
}

func (h *handler) identifyError(w http.ResponseWriter, err error) {
	for _, known := range []struct {
		err    error
		status int
		code   string
	}{
		{errInvalid, http.StatusUnprocessableEntity, "invalid_change"},
		{settings.ErrBadURL, http.StatusUnprocessableEntity, "invalid_url"},
		{settings.ErrNeedKey, http.StatusUnprocessableEntity, "need_key"},
		{settings.ErrBadOrder, http.StatusUnprocessableEntity, "invalid_change"},
		{settings.ErrNotFound, http.StatusNotFound, "not_found"},
		{library.ErrHandled, http.StatusConflict, "pending_changed"},
		{library.ErrNeedEpisode, http.StatusUnprocessableEntity, "need_episode"},
		{library.ErrMoving, http.StatusConflict, "files_moving"},
		{library.ErrReadOnly, http.StatusConflict, "read_only"},
		{library.ErrNoUndo, http.StatusConflict, "cannot_undo"},
		{library.ErrBadCategory, http.StatusUnprocessableEntity, "bad_library"},
		{library.ErrNotFound, http.StatusNotFound, "not_found"},
		{tmdb.ErrNoKey, http.StatusConflict, "tmdb_no_key"},
		{tmdb.ErrUnauthorized, http.StatusConflict, "tmdb_unauthorized"},
		{tmdb.ErrNotFound, http.StatusNotFound, "not_found"},
		{tmdb.ErrUnavailable, http.StatusBadGateway, "tmdb_unavailable"},
		{ai.ErrUnauthorized, http.StatusConflict, "ai_unauthorized"},
		{ai.ErrUnreachable, http.StatusBadGateway, "ai_unreachable"},
		{ai.ErrResponse, http.StatusBadGateway, "ai_response"},
	} {
		if errors.Is(err, known.err) {
			if known.status == http.StatusBadGateway {
				h.log.Warn("外部服务请求失败", "error", err)
			}
			writeError(w, known.status, known.code)
			return
		}
	}
	h.unavailable(w, err)
}

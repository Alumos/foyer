package server

import (
	"net/http"
	"strconv"
)

const (
	worksPerPage   = 20
	changesPerPage = 50
	// 通常一部影片就是一个视频和几条字幕，这样一眼能看全。
	changesPreview = 5
	// 一次最多确认或撤回这么多次整理：几部各集散放的长剧。
	maxRuns = 5000
)

// registerOrganize 注册整理的预览、执行、记录和撤回接口，只给管理员用。
func (h *handler) registerOrganize(api *http.ServeMux) {
	handle := func(pattern string, next func(http.ResponseWriter, *http.Request) error) {
		api.HandleFunc(pattern, requireAdmin(func(w http.ResponseWriter, r *http.Request) {
			if err := next(w, r); err != nil {
				h.identifyError(w, err)
			}
		}))
	}
	// reply 返回查询结果。
	reply := func(w http.ResponseWriter, v any, err error) error {
		if err == nil {
			writeJSON(w, http.StatusOK, v)
		}
		return err
	}
	done := func(w http.ResponseWriter, err error) error {
		if err == nil {
			w.WriteHeader(http.StatusNoContent)
		}
		return err
	}
	// ids 读出请求里的编号，返回 nil 时已经写了错误。
	ids := func(w http.ResponseWriter, r *http.Request) ([]int64, error) {
		var in struct {
			IDs []int64 `json:"ids"`
		}
		if !decode(w, r, &in) {
			return nil, nil
		}
		if len(in.IDs) == 0 || len(in.IDs) > maxRuns {
			return nil, errInvalid
		}
		return in.IDs, nil
	}
	act := func(pattern string, next func(r *http.Request, ids []int64) error) {
		handle(pattern, func(w http.ResponseWriter, r *http.Request) error {
			list, err := ids(w, r)
			if list == nil {
				return err
			}
			return done(w, next(r, list))
		})
	}
	offset := func(r *http.Request) int {
		n, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		return max(n, 0)
	}

	handle("GET /api/organize/settings", func(w http.ResponseWriter, r *http.Request) error {
		auto, err := h.settings.AutoOrganize(r.Context())
		return reply(w, map[string]bool{"auto": auto, "readOnly": h.organize.ReadOnly}, err)
	})
	handle("PUT /api/organize/settings", func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			Auto bool `json:"auto"`
		}
		if !decode(w, r, &in) {
			return nil
		}
		return done(w, h.settings.SetAutoOrganize(r.Context(), in.Auto))
	})
	handle("GET /api/organize/plans", func(w http.ResponseWriter, r *http.Request) error {
		page, err := h.organize.Plans(r.Context(), offset(r), worksPerPage, changesPreview)
		return reply(w, page, err)
	})
	handle("GET /api/organize/records", func(w http.ResponseWriter, r *http.Request) error {
		page, err := h.organize.Records(r.Context(), offset(r), worksPerPage)
		return reply(w, page, err)
	})
	// 一部长剧的编号放不进地址，所以这两个查询也用 POST。
	handle("POST /api/organize/changes", func(w http.ResponseWriter, r *http.Request) error {
		list, err := ids(w, r)
		if list == nil {
			return err
		}
		page, err := h.organize.Changes(r.Context(), list, offset(r), changesPerPage)
		return reply(w, page, err)
	})
	handle("POST /api/organize/videos", func(w http.ResponseWriter, r *http.Request) error {
		list, err := ids(w, r)
		if list == nil {
			return err
		}
		files, err := h.organize.VideosOf(r.Context(), list)
		return reply(w, files, err)
	})
	act("POST /api/organize/confirm", func(r *http.Request, ids []int64) error {
		_, err := h.organize.Confirm(r.Context(), ids)
		return err
	})
	act("POST /api/organize/undo", func(r *http.Request, ids []int64) error { return h.organize.Undo(r.Context(), ids...) })
	act("POST /api/organize/retry", func(r *http.Request, ids []int64) error { return h.organize.Retry(r.Context(), ids) })
	act("POST /api/organize/again", func(r *http.Request, ids []int64) error { return h.organize.Again(r.Context(), ids) })

	handle("PUT /api/works/{id}/library", func(w http.ResponseWriter, r *http.Request) error {
		id, ok := pathID(w, r)
		if !ok {
			return nil
		}
		var in struct {
			LibraryID int64 `json:"libraryId"`
		}
		if !decode(w, r, &in) {
			return nil
		}
		return done(w, h.organize.SetCategory(r.Context(), id, in.LibraryID))
	})
	handle("POST /api/organize/match", func(w http.ResponseWriter, r *http.Request) error {
		in, err := decodeMatch(w, r)
		if in == nil {
			return err
		}
		work, err := h.identify.Lookup(r.Context(), in.Kind, in.TMDbID)
		if err != nil {
			return err
		}
		return done(w, h.organize.Correct(r.Context(), work, in.Files))
	})

	handle("GET /api/organize/problems", func(w http.ResponseWriter, r *http.Request) error {
		problems, err := h.organize.Problems(r.Context())
		return reply(w, problems, err)
	})
	handle("POST /api/organize/subtitles", func(w http.ResponseWriter, r *http.Request) error {
		var in []struct {
			ID      int64 `json:"id"`
			VideoID int64 `json:"videoId"` // 0 表示不属于任何视频
		}
		if !decode(w, r, &in) {
			return nil
		}
		if len(in) == 0 || len(in) > maxMatches {
			return errInvalid
		}
		owners := map[int64]int64{}
		for _, s := range in {
			owners[s.ID] = s.VideoID
		}
		return done(w, h.organize.AssignSubtitles(r.Context(), owners))
	})
}

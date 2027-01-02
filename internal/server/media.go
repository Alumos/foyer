package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Alumos/foyer/internal/drive"
	"github.com/Alumos/foyer/internal/library"
	p115 "github.com/Alumos/foyer/p115client-go"
)

const (
	recentScans      = 20
	filePerPage      = 50
	maxLibraryName   = 50
	maxMediaJSONBody = 256 << 10 // 人工匹配时会带上一整部剧的各集
)

var (
	folderRoles  = []string{library.RolePending, library.RoleLibrary, library.RoleUnmatched}
	taskStatuses = []string{"", "open", "done", "failed"}
)

// registerMedia 注册媒体目录、媒体库分类、扫描和任务接口，只给管理员用。
func (h *handler) registerMedia(api *http.ServeMux) {
	handle := func(pattern string, next http.HandlerFunc) { api.HandleFunc(pattern, requireAdmin(next)) }

	handle("GET /api/media/folders", func(w http.ResponseWriter, r *http.Request) {
		folders, err := h.scans.Folders(r.Context())
		h.mediaResult(w, folders, err)
	})
	handle("POST /api/drive/accounts/{id}/media", h.withID(func(r *http.Request, id int64) error {
		return h.scans.Enable(r.Context(), id)
	}))
	handle("PUT /api/drive/accounts/{id}/media/{role}", func(w http.ResponseWriter, r *http.Request) {
		// dir 为空时改回默认位置。
		var in struct {
			Dir string `json:"dir"`
		}
		role := r.PathValue("role")
		if !decode(w, r, &in) {
			return
		}
		if !slices.Contains(folderRoles, role) || in.Dir != "" && !validFileID(in.Dir) {
			writeError(w, http.StatusUnprocessableEntity, "invalid_change")
			return
		}
		h.withID(func(r *http.Request, id int64) error { return h.scans.SetFolder(r.Context(), id, role, in.Dir) })(w, r)
	})

	handle("GET /api/libraries", func(w http.ResponseWriter, r *http.Request) {
		categories, err := h.library.Categories(r.Context())
		h.mediaResult(w, categories, err)
	})
	handle("PATCH /api/libraries/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name    *string `json:"name"`
			Enabled *bool   `json:"enabled"`
		}
		if !decode(w, r, &in) {
			return
		}
		if in.Name != nil {
			// 名称也是网盘里的文件夹名，按同样的规则检查。
			*in.Name = strings.TrimSpace(*in.Name)
			if !validFileName(*in.Name) || utf8.RuneCountInString(*in.Name) > maxLibraryName {
				writeError(w, http.StatusUnprocessableEntity, "invalid_change")
				return
			}
		}
		h.withID(func(r *http.Request, id int64) error {
			return h.library.UpdateCategory(r.Context(), id, in.Name, in.Enabled)
		})(w, r)
	})
	handle("PUT /api/libraries/order", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			IDs []int64 `json:"ids"`
		}
		if !decode(w, r, &in) {
			return
		}
		if err := h.library.SortCategories(r.Context(), in.IDs); err != nil {
			h.mediaError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	handle("GET /api/scans", func(w http.ResponseWriter, r *http.Request) {
		scans, err := h.scans.Scans(r.Context(), recentScans)
		h.mediaResult(w, scans, err)
	})
	handle("POST /api/drive/accounts/{id}/scan", h.withID(func(r *http.Request, id int64) error {
		return h.scans.Start(r.Context(), id)
	}))
	handle("POST /api/scans/{id}/stop", h.withID(func(r *http.Request, id int64) error {
		return h.scans.Stop(r.Context(), id)
	}))
	handle("POST /api/scans/{id}/resume", h.withID(func(r *http.Request, id int64) error {
		return h.scans.Resume(r.Context(), id)
	}))
	handle("GET /api/probes/stopped", func(w http.ResponseWriter, r *http.Request) {
		stopped, err := h.inspect.Stopped(r.Context())
		h.mediaResult(w, stopped, err)
	})
	handle("POST /api/drive/accounts/{id}/probe/resume", h.withID(func(r *http.Request, id int64) error {
		return h.inspect.Resume(r.Context(), id)
	}))
	handle("GET /api/tasks/files", func(w http.ResponseWriter, r *http.Request) {
		status := r.URL.Query().Get("status")
		if !slices.Contains(taskStatuses, status) {
			writeError(w, http.StatusUnprocessableEntity, "invalid_status")
			return
		}
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		files, err := h.scans.FileTasks(r.Context(), status, max(offset, 0), filePerPage)
		h.mediaResult(w, files, err)
	})
}

func decode(w http.ResponseWriter, r *http.Request, in any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxMediaJSONBody)).Decode(in); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request")
		return false
	}
	return true
}

// withID 用在只有路径编号、没有返回内容的操作上。
func (h *handler) withID(do func(*http.Request, int64) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		if err := do(r, id); err != nil {
			h.mediaError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h *handler) mediaResult(w http.ResponseWriter, v any, err error) {
	if err != nil {
		h.unavailable(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h *handler) mediaError(w http.ResponseWriter, err error) {
	for _, known := range []struct {
		err    error
		status int
		code   string
	}{
		{library.ErrNotFound, http.StatusNotFound, "not_found"},
		{library.ErrFolderConflict, http.StatusUnprocessableEntity, "folder_conflict"},
		{library.ErrNameTaken, http.StatusConflict, "name_taken"},
		{library.ErrFallback, http.StatusUnprocessableEntity, "library_fallback"},
		{library.ErrBadOrder, http.StatusUnprocessableEntity, "invalid_change"},
		{library.ErrScanActive, http.StatusConflict, "scan_active"},
		{library.ErrMoving, http.StatusConflict, "unmatched_moving"},
		{library.ErrCannotStart, http.StatusConflict, "scan_stale"},
		{library.ErrNotEnabled, http.StatusConflict, "media_not_enabled"},
		{drive.ErrPaused, http.StatusServiceUnavailable, "drive_blocked"},
	} {
		if errors.Is(err, known.err) {
			writeError(w, known.status, known.code)
			return
		}
	}
	var api *p115.Error
	if errors.As(err, &api) || errors.Is(err, drive.ErrNoAccount) || errors.Is(err, p115.ErrLoginRequired) {
		h.driveError(w, err)
		return
	}
	h.unavailable(w, err)
}

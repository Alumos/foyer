package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	p115 "github.com/Alumos/foyer/p115client-go"
)

const (
	filePageSize = 200
	// 一次最多移动或删除这么多项。
	maxFileIDs = 1000
)

type driveFile struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Dir      bool       `json:"dir"`
	Size     int64      `json:"size"`
	Modified *time.Time `json:"modified,omitempty"`
}

func (h *handler) driveFiles(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	dir := r.URL.Query().Get("dir")
	if dir == "" {
		dir = p115.RootID
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	page, err := h.drive.List(r.Context(), id, dir, max(offset, 0), filePageSize)
	if err != nil {
		h.driveError(w, err)
		return
	}
	files := make([]driveFile, 0, len(page.Files))
	for _, f := range page.Files {
		file := driveFile{ID: f.ID, Name: f.Name, Dir: f.Dir, Size: f.Size}
		if !f.Modified.IsZero() {
			file.Modified = &f.Modified
		}
		files = append(files, file)
	}
	// 根目录不放进路径，网页用账号名表示。
	path := slices.DeleteFunc(slices.Clone(page.Path), func(f p115.Folder) bool { return f.ID == p115.RootID })
	writeJSON(w, http.StatusOK, struct {
		Files []driveFile   `json:"files"`
		Total int           `json:"total"`
		Path  []p115.Folder `json:"path"`
	}{files, page.Total, append([]p115.Folder{}, path...)})
}

// fileChange 是几种改动共用的请求，各用其中几项。
type fileChange struct {
	IDs    []string `json:"ids"`
	Parent string   `json:"parent"`
	Name   string   `json:"name"`
}

func (h *handler) driveChange(valid func(fileChange) bool, do func(*http.Request, int64, fileChange) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		var in fileChange
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil || !valid(in) {
			writeError(w, http.StatusUnprocessableEntity, "invalid_change")
			return
		}
		if err := do(r, id, in); err != nil {
			h.driveError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h *handler) registerFiles(api *http.ServeMux) {
	const base = "/api/drive/accounts/{id}/files"
	api.HandleFunc("GET "+base, requireAdmin(h.driveFiles))
	api.HandleFunc("POST "+base+"/folder", requireAdmin(h.driveChange(
		func(in fileChange) bool { return validFileID(in.Parent) && validFileName(in.Name) },
		func(r *http.Request, id int64, in fileChange) error {
			_, err := h.drive.Mkdir(r.Context(), id, in.Parent, in.Name)
			return err
		})))
	api.HandleFunc("POST "+base+"/rename", requireAdmin(h.driveChange(
		func(in fileChange) bool { return len(in.IDs) == 1 && validFileIDs(in.IDs) && validFileName(in.Name) },
		func(r *http.Request, id int64, in fileChange) error {
			return h.drive.Rename(r.Context(), id, in.IDs[0], in.Name)
		})))
	api.HandleFunc("POST "+base+"/move", requireAdmin(h.driveChange(
		// 115 允许把目录移进它自己，之后就找不到了。
		func(in fileChange) bool {
			return validFileIDs(in.IDs) && validFileID(in.Parent) && !slices.Contains(in.IDs, in.Parent)
		},
		func(r *http.Request, id int64, in fileChange) error {
			return h.drive.Move(r.Context(), id, in.IDs, in.Parent)
		})))
	api.HandleFunc("POST "+base+"/delete", requireAdmin(h.driveChange(
		func(in fileChange) bool { return validFileIDs(in.IDs) },
		func(r *http.Request, id int64, in fileChange) error { return h.drive.Delete(r.Context(), id, in.IDs) })))
}

func validFileID(id string) bool {
	_, err := strconv.ParseUint(id, 10, 64)
	return err == nil
}

// validFileIDs 也挡住根目录，它不能移动、改名或删除。
func validFileIDs(ids []string) bool {
	return len(ids) > 0 && len(ids) <= maxFileIDs &&
		!slices.ContainsFunc(ids, func(id string) bool { return !validFileID(id) || id == p115.RootID })
}

// 115 的名称不能超过 255 个字，也不能有这几个字符。
func validFileName(name string) bool {
	return strings.TrimSpace(name) != "" && utf8.RuneCountInString(name) <= 255 && !strings.ContainsAny(name, `"<>/`)
}

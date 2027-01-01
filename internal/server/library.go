package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/Alumos/foyer/internal/library"
	p115 "github.com/Alumos/foyer/p115client-go"
)

// driveFile 是网盘文件在网页接口里的样子，添加影片时原样传回。
type driveFile struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Dir      bool   `json:"dir"`
	Video    bool   `json:"video"`
	Size     int64  `json:"size"`
	SHA1     string `json:"sha1"`
	PickCode string `json:"pickCode"`
	Seconds  int64  `json:"seconds"`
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
	page, err := h.drive.List(r.Context(), id, dir, max(offset, 0), p115.MaxPageSize)
	if err != nil {
		h.driveError(w, err)
		return
	}
	files := make([]driveFile, 0, len(page.Files))
	for _, f := range page.Files {
		files = append(files, driveFile{ID: f.ID, Name: f.Name, Dir: f.Dir, Video: !f.Dir && library.IsVideo(f.Name),
			Size: f.Size, SHA1: f.SHA1, PickCode: f.PickCode, Seconds: int64(f.Duration.Seconds())})
	}
	path := page.Path
	if path == nil {
		path = []p115.Folder{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": files, "total": page.Total, "path": path})
}

type libraryItem struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Year  int    `json:"year,omitempty"`
}

func (h *handler) libraryItems(w http.ResponseWriter, r *http.Request) {
	items, _, err := h.library.Items(r.Context(), currentUser(r.Context()).ID, library.Query{})
	if err != nil {
		h.unavailable(w, err)
		return
	}
	out := make([]libraryItem, 0, len(items))
	for _, it := range items {
		out = append(out, libraryItem{ID: it.ID, Title: it.Title, Year: it.Year})
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) libraryAdd(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AccountID int64       `json:"accountId"`
		Files     []driveFile `json:"files"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil || len(in.Files) == 0 {
		writeError(w, http.StatusBadRequest, "bad_request")
		return
	}
	files := make([]p115.File, 0, len(in.Files))
	for _, f := range in.Files {
		if f.ID == "" || f.PickCode == "" || !library.IsVideo(f.Name) {
			writeError(w, http.StatusUnprocessableEntity, "invalid_file")
			return
		}
		files = append(files, p115.File{ID: f.ID, Name: f.Name, Size: f.Size, SHA1: f.SHA1, PickCode: f.PickCode,
			Duration: time.Duration(f.Seconds) * time.Second})
	}
	added, err := h.library.Add(r.Context(), in.AccountID, files)
	if err != nil {
		h.unavailable(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int{"added": added})
}

func (h *handler) libraryRemove(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	switch err := h.library.Remove(r.Context(), id); err {
	case nil:
		w.WriteHeader(http.StatusNoContent)
	case library.ErrNotFound:
		writeError(w, http.StatusNotFound, "not_found")
	default:
		h.unavailable(w, err)
	}
}

// Package server 提供 HTTP 接口和网页。
package server

import (
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Alumos/foyer/internal/auth"
	"github.com/Alumos/foyer/internal/jobs"
)

type handler struct {
	pool    *pgxpool.Pool
	auth    *auth.Service
	log     *slog.Logger
	version string
}

func New(pool *pgxpool.Pool, log *slog.Logger, version string, web fs.FS) http.Handler {
	h := &handler{pool: pool, auth: auth.New(pool), log: log, version: version}

	// 新接口注册在这里，默认都要登录。
	api := http.NewServeMux()
	api.HandleFunc("GET /api/session", h.session)
	api.HandleFunc("DELETE /api/session", h.logout)
	api.HandleFunc("GET /api/system", h.system)
	api.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found")
	})

	// 只有这里列出的不用登录。
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", h.health)
	mux.HandleFunc("POST /api/setup", h.setup)
	mux.HandleFunc("POST /api/session", h.login)
	mux.Handle("/api/", h.requireSession(api))
	mux.Handle("/", spa(web))
	return http.NewCrossOriginProtection().Handler(mux)
}

// health 只看 Foyer 能否连上数据库，供容器健康检查使用。
func (h *handler) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := h.pool.Ping(ctx); err != nil {
		h.log.Warn("健康检查：数据库不可用", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type systemStatus struct {
	Version  string `json:"version"`
	Database bool   `json:"database"`
	Queue    bool   `json:"queue"`
}

func (h *handler) system(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	// 这条查询同时说明数据库可用。
	queue, err := jobs.QueueHealthy(ctx, h.pool)
	if err != nil {
		h.log.Warn("读取系统状态失败", "error", err)
	}
	writeJSON(w, http.StatusOK, systemStatus{Version: h.version, Database: err == nil, Queue: queue})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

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
	"github.com/Alumos/foyer/internal/drive"
	"github.com/Alumos/foyer/internal/emby"
	"github.com/Alumos/foyer/internal/jobs"
	"github.com/Alumos/foyer/internal/library"
	"github.com/Alumos/foyer/internal/settings"
	"github.com/Alumos/foyer/internal/tmdb"
)

type handler struct {
	pool     *pgxpool.Pool
	auth     *auth.Service
	drive    *drive.Service
	library  *library.Service
	scans    *library.Scanner
	identify *library.Identifier
	organize *library.Organizer
	settings *settings.Service
	tmdb     *tmdb.Client
	log      *slog.Logger
	version  string
}

// Options 是 HTTP 服务依赖的东西。
type Options struct {
	Pool     *pgxpool.Pool
	Drive    *drive.Service
	Scans    *library.Scanner
	Identify *library.Identifier
	Organize *library.Organizer
	Settings *settings.Service
	TMDb     *tmdb.Client
	Log      *slog.Logger
	Version  string
	ServerID string // Emby 客户端用来认服务器
	Web      fs.FS
}

func New(o Options) http.Handler {
	h := &handler{pool: o.Pool, auth: auth.New(o.Pool), drive: o.Drive, library: library.New(o.Pool), scans: o.Scans,
		identify: o.Identify, organize: o.Organize, settings: o.Settings, tmdb: o.TMDb, log: o.Log, version: o.Version}

	// 新接口注册在这里，默认都要登录。
	api := http.NewServeMux()
	api.HandleFunc("GET /api/session", h.session)
	api.HandleFunc("DELETE /api/session", h.logout)
	api.HandleFunc("GET /api/system", h.system)
	api.HandleFunc("GET /api/drive/accounts", requireAdmin(h.driveAccounts))
	api.HandleFunc("POST /api/drive/accounts/{id}/check", requireAdmin(h.driveCheck))
	api.HandleFunc("DELETE /api/drive/accounts/{id}", requireAdmin(h.driveRemove))
	h.registerFiles(api)
	h.registerMedia(api)
	h.registerIdentify(api)
	h.registerOrganize(api)
	api.HandleFunc("POST /api/drive/logins", requireAdmin(h.driveLoginStart))
	api.HandleFunc("GET /api/drive/logins/{id}", requireAdmin(h.driveLoginStatus))
	api.HandleFunc("DELETE /api/drive/logins/{id}", requireAdmin(h.driveLoginCancel))
	api.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found")
	})

	// 只有这里列出的不用登录。
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", h.health)
	mux.HandleFunc("POST /api/setup", h.setup)
	mux.HandleFunc("POST /api/session", h.login)
	mux.Handle("/api/", h.requireSession(api))
	mux.Handle("/", spa(o.Web))
	// Emby 接口只认令牌，不看 Cookie，不需要跨站保护。
	return emby.New(h.auth, h.library, o.Drive, o.Log, o.ServerID).Wrap(http.NewCrossOriginProtection().Handler(mux))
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

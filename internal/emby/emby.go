// Package emby 把 Emby 协议转换成 Foyer 的媒体库和播放。只做格式转换，不存数据。
package emby

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/Alumos/foyer/internal/auth"
	"github.com/Alumos/foyer/internal/library"
)

// 部分客户端按版本号决定功能，所以报告一个真实存在的 Emby 版本。
const serverVersion = "4.8.11.0"

// Linker 换取播放直链，由 drive.Service 实现。
type Linker interface {
	Link(ctx context.Context, account int64, pickCode, userAgent string) (string, error)
}

type Handler struct {
	auth     *auth.Service
	library  *library.Service
	links    Linker
	log      *slog.Logger
	serverID string
	mux      *http.ServeMux
}

// New 的 serverID 必须长期不变，客户端用它认服务器。
func New(accounts *auth.Service, lib *library.Service, links Linker, log *slog.Logger, serverID string) *Handler {
	h := &Handler{auth: accounts, library: lib, links: links, log: log, serverID: serverID, mux: http.NewServeMux()}

	// 路由都写小写：Emby 的路径不区分大小写。
	public := h.mux.HandleFunc
	public("GET /system/info/public", h.publicInfo)
	public("GET /system/ping", ping)
	public("POST /system/ping", ping)
	public("GET /users/public", empty)
	public("POST /users/authenticatebyname", h.login)
	// 图片地址不带令牌。封面在阶段 2 做。
	public("GET /items/{id}/images/{rest...}", http.NotFound)

	private := func(pattern string, next http.HandlerFunc) { h.mux.HandleFunc(pattern, h.requireSession(next)) }
	private("GET /system/info", h.info)
	private("GET /system/endpoint", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]bool{"IsLocal": true, "IsInNetwork": true})
	})
	private("POST /sessions/logout", h.logout)
	private("POST /sessions/capabilities", noContent)
	private("POST /sessions/capabilities/full", noContent)
	private("GET /sessions", empty)
	private("GET /displaypreferences/{id}", h.displayPreferences)
	private("POST /displaypreferences/{id}", noContent)

	private("GET /users/me", h.user)
	private("GET /users/{user}", h.user)
	private("GET /users/{user}/views", h.views)
	private("GET /library/mediafolders", h.views)
	private("GET /users/{user}/items", h.items)
	private("GET /items", h.items)
	private("GET /items/counts", h.counts)
	private("GET /users/{user}/items/latest", h.latest)
	private("GET /items/latest", h.latest)
	private("GET /users/{user}/items/resume", h.resume)
	private("GET /users/{user}/items/{id}", h.item)
	private("GET /items/{id}", h.item)
	private("POST /users/{user}/playeditems/{id}", h.setPlayed(true))
	private("DELETE /users/{user}/playeditems/{id}", h.setPlayed(false))
	private("POST /users/{user}/playeditems/{id}/delete", h.setPlayed(false))

	// 客户端会顺带请求的内容，Foyer 目前没有。
	for _, path := range []string{"/shows/nextup", "/shows/upcoming", "/items/{id}/similar", "/movies/{id}/similar",
		"/genres", "/persons", "/studios", "/tags", "/artists", "/collections", "/playlists", "/livetv/channels"} {
		private("GET "+path, emptyPage)
	}
	for _, path := range []string{"/users/{user}/items/{id}/intros", "/items/{id}/thememedia", "/items/{id}/themesongs",
		"/items/{id}/themevideos", "/videos/{id}/additionalparts"} {
		private("GET "+path, emptyPage)
	}
	for _, path := range []string{"/users/{user}/items/{id}/specialfeatures", "/users/{user}/items/{id}/localtrailers",
		"/movies/recommendations"} {
		private("GET "+path, empty)
	}

	private("GET /items/{id}/playbackinfo", h.playbackInfo)
	private("POST /items/{id}/playbackinfo", h.playbackInfo)
	for _, path := range []string{"/videos/{id}/{file}", "/items/{id}/download", "/items/{id}/file"} {
		private("GET "+path, h.stream) // 也匹配 HEAD
	}
	private("POST /sessions/playing", h.playing)
	private("POST /sessions/playing/progress", h.playing)
	private("POST /sessions/playing/stopped", h.stopped)
	private("POST /sessions/playing/ping", noContent)
	return h
}

// Wrap 先处理 Emby 请求，其余的交给 next。
//
// 客户端有的带 /emby 前缀，有的不带。不带前缀的只在路由匹配时才算；浏览器打开网页时不算，避免和网页地址冲突。
func (h *Handler) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.ToLower(r.URL.Path)
		rest, prefixed := strings.CutPrefix(path, "/emby")
		if prefixed = prefixed && (rest == "" || rest[0] == '/'); prefixed {
			path = rest
		} else if strings.HasPrefix(path, "/api/") || strings.Contains(r.Header.Get("Accept"), "text/html") {
			next.ServeHTTP(w, r)
			return
		}

		inner := r.Clone(r.Context())
		inner.URL.Path, inner.URL.RawPath = path, ""
		handler, pattern := h.mux.Handler(inner)
		if pattern == "" {
			if !prefixed {
				next.ServeHTTP(w, r)
				return
			}
			// 不记查询参数，里面有令牌。
			h.log.Info("Foyer 没有的 Emby 接口", "method", r.Method, "path", path, "client", r.UserAgent())
			handler.ServeHTTP(w, inner)
			return
		}
		h.log.Debug("Emby 请求", "method", r.Method, "path", path, "range", r.Header.Get("Range"), "client", r.UserAgent())
		// 由 mux 再分发一次，PathValue 才有值。
		h.mux.ServeHTTP(w, inner)
	})
}

type userKey struct{}

func currentUser(r *http.Request) auth.User { return r.Context().Value(userKey{}).(auth.User) }

func (h *Handler) requireSession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, _, err := h.auth.Session(r.Context(), auth.KindEmby, readToken(r))
		if errors.Is(err, auth.ErrNoSession) {
			http.Error(w, "Access token is invalid or expired.", http.StatusUnauthorized)
			return
		}
		if err != nil {
			h.fail(w, err)
			return
		}
		// 地址里的用户必须是自己，不能读写别人的播放记录。
		if id := r.PathValue("user"); id != "" && id != userID(user) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), userKey{}, user)))
	}
}

func (h *Handler) fail(w http.ResponseWriter, err error) {
	if errors.Is(err, library.ErrNotFound) {
		http.Error(w, "Not Found", http.StatusNotFound)
		return
	}
	if !errors.Is(err, context.Canceled) {
		h.log.Warn("Emby 请求处理失败", "error", err)
	}
	http.Error(w, "Service Unavailable", http.StatusServiceUnavailable)
}

// clientInfo 取出客户端在请求头里的自我介绍，例如
// MediaBrowser Client="SenPlayer", Device="iPhone", DeviceId="x", Token="y"。
func clientInfo(r *http.Request) map[string]string {
	info := map[string]string{}
	for _, name := range []string{"Authorization", "X-Emby-Authorization"} {
		scheme, rest, _ := strings.Cut(r.Header.Get(name), " ")
		if !strings.EqualFold(scheme, "MediaBrowser") && !strings.EqualFold(scheme, "Emby") {
			continue
		}
		for part := range strings.SplitSeq(rest, ",") {
			key, value, ok := strings.Cut(part, "=")
			if !ok {
				continue
			}
			value = strings.Trim(strings.TrimSpace(value), `"`)
			if decoded, err := url.PathUnescape(value); err == nil {
				value = decoded
			}
			info[strings.ToLower(strings.TrimSpace(key))] = value
		}
	}
	// 也有客户端分开放，或者放在查询参数里。
	query := lowerQuery(r)
	for key, name := range map[string]string{"client": "X-Emby-Client", "device": "X-Emby-Device-Name", "deviceid": "X-Emby-Device-Id"} {
		if info[key] == "" {
			info[key] = r.Header.Get(name)
		}
		if info[key] == "" {
			info[key] = query.Get(strings.ToLower(name))
		}
	}
	return info
}

func readToken(r *http.Request) string {
	for _, name := range []string{"X-Emby-Token", "X-MediaBrowser-Token"} {
		if token := r.Header.Get(name); token != "" {
			return token
		}
	}
	if token := clientInfo(r)["token"]; token != "" {
		return token
	}
	query := lowerQuery(r)
	if token := query.Get("api_key"); token != "" {
		return token
	}
	return query.Get("x-emby-token")
}

// lowerQuery 把参数名转成小写：各客户端的大小写不一样。
func lowerQuery(r *http.Request) url.Values {
	out := url.Values{}
	for key, values := range r.URL.Query() {
		key = strings.ToLower(key)
		out[key] = append(out[key], values...)
	}
	return out
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var in struct{ Username, Pw, Password string }
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		if r.ParseForm() == nil {
			in.Username, in.Pw = r.PostForm.Get("Username"), r.PostForm.Get("Pw")
		}
	} else if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}
	// 老客户端的 Password 是 SHA-1，验证不了，只认明文的 Pw。
	info := clientInfo(r)
	device := auth.Device{Client: info["client"], ID: info["deviceid"], Name: info["device"]}
	peer, _ := netip.ParseAddrPort(r.RemoteAddr)
	grant, err := h.auth.LoginEmby(r.Context(), in.Username, in.Pw, device, peer.Addr())
	var limited *auth.LimitedError
	switch {
	case errors.As(err, &limited):
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(limited.RetryAfter.Seconds()))))
		http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
	case errors.Is(err, auth.ErrBadCredentials):
		h.log.Warn("Emby 登录失败", "addr", peer.Addr().String())
		http.Error(w, "Invalid username or password entered.", http.StatusUnauthorized)
	case err != nil:
		h.fail(w, err)
	default:
		h.log.Info("Emby 客户端登录", "client", device.Client, "device", device.Name)
		writeJSON(w, map[string]any{
			"User": h.userDTO(grant.User), "AccessToken": grant.Token, "ServerId": h.serverID,
			"SessionInfo": map[string]any{
				"Id": device.ID, "UserId": userID(grant.User), "UserName": grant.User.Name, "ServerId": h.serverID,
				"Client": device.Client, "DeviceId": device.ID, "DeviceName": device.Name,
			},
		})
	}
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	if err := h.auth.Logout(r.Context(), readToken(r)); err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) publicInfo(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]any{"ServerName": "Foyer", "Version": serverVersion, "Id": h.serverID})
}

func (h *Handler) info(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]any{
		"ServerName": "Foyer", "Version": serverVersion, "Id": h.serverID, "OperatingSystem": "Linux",
		"HasPendingRestart": false, "IsShuttingDown": false, "SupportsLibraryMonitor": false, "CanSelfRestart": false,
	})
}

func (h *Handler) displayPreferences(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"Id": r.PathValue("id"), "SortBy": "SortName", "SortOrder": "Ascending",
		"CustomPrefs": map[string]string{}})
}

func ping(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("Foyer")) }

func noContent(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }

func empty(w http.ResponseWriter, _ *http.Request) { writeJSON(w, []any{}) }

func emptyPage(w http.ResponseWriter, _ *http.Request) { writeJSON(w, page{Items: []any{}}) }

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

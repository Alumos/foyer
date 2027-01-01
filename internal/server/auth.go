package server

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/Alumos/foyer/internal/auth"
)

const (
	sessionCookie = "foyer_session"
	deviceCookie  = "foyer_device"
	deviceTTL     = 365 * 24 * time.Hour
)

type userKey struct{}

// currentUser 返回已登录的用户，只能在 requireSession 之后的处理函数里用。
func currentUser(ctx context.Context) auth.User {
	return ctx.Value(userKey{}).(auth.User)
}

// requireSession 挡住未登录的请求，并说明该去登录还是先创建管理员。
func (h *handler) requireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := cookieValue(r, sessionCookie)
		user, renewed, err := h.auth.Session(r.Context(), auth.KindWeb, token)
		if errors.Is(err, auth.ErrNoSession) {
			needed, err := h.auth.NeedsSetup(r.Context())
			switch {
			case err != nil:
				h.unavailable(w, err)
			case needed:
				writeError(w, http.StatusUnauthorized, "setup_required")
			default:
				writeError(w, http.StatusUnauthorized, "login_required")
			}
			return
		}
		if err != nil {
			h.unavailable(w, err)
			return
		}
		if renewed {
			setCookie(w, r, sessionCookie, token, auth.SessionTTL)
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, user)))
	})
}

type credentials struct {
	Name     string `json:"name"`
	Password string `json:"password"`
}

func (h *handler) setup(w http.ResponseWriter, r *http.Request) {
	in, ok := readCredentials(w, r)
	if !ok {
		return
	}
	grant, err := h.auth.CreateAdmin(r.Context(), in.Name, in.Password)
	switch {
	case errors.Is(err, auth.ErrSetupDone):
		writeError(w, http.StatusConflict, "setup_done")
	case errors.Is(err, auth.ErrInvalidName):
		writeError(w, http.StatusUnprocessableEntity, "invalid_name")
	case errors.Is(err, auth.ErrInvalidPassword):
		writeError(w, http.StatusUnprocessableEntity, "invalid_password")
	case err != nil:
		h.unavailable(w, err)
	default:
		h.log.Info("已创建管理员")
		signIn(w, r, http.StatusCreated, grant)
	}
}

func (h *handler) login(w http.ResponseWriter, r *http.Request) {
	in, ok := readCredentials(w, r)
	if !ok {
		return
	}
	// 解析失败时是零值，所有这类请求共用一个限速来源。
	peer, _ := netip.ParseAddrPort(r.RemoteAddr)
	grant, err := h.auth.Login(r.Context(), in.Name, in.Password, cookieValue(r, deviceCookie), peer.Addr())
	var limited *auth.LimitedError
	switch {
	case errors.As(err, &limited):
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(limited.RetryAfter.Seconds()))))
		writeError(w, http.StatusTooManyRequests, "too_many_attempts")
	case errors.Is(err, auth.ErrBadCredentials):
		// 不记账号：有人会把密码误填到账号栏。
		h.log.Warn("登录失败", "addr", peer.Addr().String())
		writeError(w, http.StatusUnauthorized, "bad_credentials")
	case err != nil:
		h.unavailable(w, err)
	default:
		signIn(w, r, http.StatusOK, grant)
	}
}

func (h *handler) session(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, currentUser(r.Context()))
}

func (h *handler) logout(w http.ResponseWriter, r *http.Request) {
	if err := h.auth.Logout(r.Context(), cookieValue(r, sessionCookie)); err != nil {
		h.unavailable(w, err)
		return
	}
	// 设备 Cookie 留着，它只用来区分限速。
	setCookie(w, r, sessionCookie, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) unavailable(w http.ResponseWriter, err error) {
	h.log.Warn("请求处理失败", "error", err)
	writeError(w, http.StatusServiceUnavailable, "unavailable")
}

func readCredentials(w http.ResponseWriter, r *http.Request) (in credentials, ok bool) {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request")
		return in, false
	}
	return in, true
}

func signIn(w http.ResponseWriter, r *http.Request, status int, grant auth.Grant) {
	setCookie(w, r, sessionCookie, grant.Token, auth.SessionTTL)
	setCookie(w, r, deviceCookie, grant.Device, deviceTTL)
	writeJSON(w, status, grant.User)
}

// setCookie 的 ttl 为负时删除 Cookie。
func setCookie(w http.ResponseWriter, r *http.Request, name, value string, ttl time.Duration) {
	maxAge := int(ttl.Seconds())
	if ttl < 0 {
		maxAge = -1
	}
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
		// 内网常用 HTTP，只有浏览器这一侧是 HTTPS 时才加 Secure。
		Secure: r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
	})
}

func cookieValue(r *http.Request, name string) string {
	c, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return c.Value
}

func writeError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"error": code})
}

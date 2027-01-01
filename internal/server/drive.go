package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/Alumos/foyer/internal/auth"
	"github.com/Alumos/foyer/internal/drive"
	p115 "github.com/Alumos/foyer/p115client-go"
)

// requireAdmin 用在 requireSession 之后。
func requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if currentUser(r.Context()).Role != auth.RoleAdmin {
			writeError(w, http.StatusForbidden, "admin_required")
			return
		}
		next(w, r)
	}
}

func (h *handler) driveAccounts(w http.ResponseWriter, r *http.Request) {
	accounts, err := h.drive.Accounts(r.Context())
	if err != nil {
		h.unavailable(w, err)
		return
	}
	writeJSON(w, http.StatusOK, accounts)
}

func (h *handler) driveCheck(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	err := h.drive.Check(r.Context(), id)
	// 登录失效和风控已经记进账号状态，对“检查”来说是正常结果。
	if err != nil && !errors.Is(err, p115.ErrLoginRequired) && !errors.Is(err, p115.ErrBlocked) {
		h.driveError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) driveRemove(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := h.drive.Remove(r.Context(), id); err != nil {
		h.driveError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) driveLoginStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		App string `json:"app"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request")
		return
	}
	id, image, err := h.drive.StartLogin(r.Context(), in.App)
	if err != nil {
		h.driveError(w, err)
		return
	}
	// []byte 在 JSON 里是 base64，网页直接拼成 data: 地址。
	writeJSON(w, http.StatusCreated, struct {
		ID    string `json:"id"`
		Image []byte `json:"image"`
	}{id, image})
}

func (h *handler) driveLoginStatus(w http.ResponseWriter, r *http.Request) {
	status, err := h.drive.LoginStatus(r.PathValue("id"))
	if err != nil {
		h.driveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": status})
}

func (h *handler) driveLoginCancel(w http.ResponseWriter, r *http.Request) {
	h.drive.CancelLogin(r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

// driveError 的错误代码带 drive_ 前缀，和网页自己的登录失效区分开。
func (h *handler) driveError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, drive.ErrNoAccount), errors.Is(err, drive.ErrNoLogin), errors.Is(err, p115.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found")
	case errors.Is(err, drive.ErrInvalidApp):
		writeError(w, http.StatusUnprocessableEntity, "invalid_app")
	case errors.Is(err, p115.ErrLoginRequired):
		writeError(w, http.StatusConflict, "drive_login_required")
	case errors.Is(err, p115.ErrExists):
		writeError(w, http.StatusConflict, "drive_exists")
	case errors.Is(err, p115.ErrBusy):
		writeError(w, http.StatusConflict, "drive_busy")
	case errors.Is(err, p115.ErrBlocked):
		h.log.Warn("115 请求被风控拦截", "error", err)
		writeError(w, http.StatusServiceUnavailable, "drive_blocked")
	default:
		h.log.Warn("115 请求失败", "error", err)
		writeError(w, http.StatusBadGateway, "drive_unavailable")
	}
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found")
		return 0, false
	}
	return id, true
}

package p115

import (
	"errors"
	"fmt"
	"net/http"
)

// 调用方用 errors.Is 判断的几类错误，其余都按普通失败处理。
var (
	ErrLoginRequired = errors.New("115 登录已失效")
	ErrBlocked       = errors.New("115 触发风控")
	ErrNotFound      = errors.New("115 上没有这个文件或目录")
	ErrQRExpired     = errors.New("二维码已过期")
	ErrExists        = errors.New("115 上已有同名目录")
	ErrBusy          = errors.New("115 正在处理上一个操作")
)

// Error 是 115 返回的失败。Message 是 115 的原文，不含凭据。
type Error struct {
	Op      string
	Status  int
	Code    int
	Message string
	kind    error
}

func (e *Error) Error() string {
	return fmt.Sprintf("115 %s失败: HTTP %d，代码 %d，%s", e.Op, e.Status, e.Code, e.Message)
}

func (e *Error) Unwrap() error { return e.kind }

func newError(op string, status, code int, message string) *Error {
	e := &Error{Op: op, Status: status, Code: code, Message: message}
	switch {
	case status == http.StatusMethodNotAllowed, status == http.StatusTooManyRequests:
		// 115 的防火墙用 405 拦截。
		e.kind = ErrBlocked
	case code == 911, code == 590075, code == 40101004:
		// 请验证账号、操作太频繁、IP 登录异常。
		e.kind = ErrBlocked
	case code == 99, code == 990001, code == 40101032, code == 40101035, code == 40101037:
		e.kind = ErrLoginRequired
	case code == 20013, code == 20018, code == 31003, code == 50003, code == 50015, code == 70005,
		code == 90008, code == 231011, code == 430004, code == 800001:
		e.kind = ErrNotFound
	case code == 40199002:
		e.kind = ErrQRExpired
	case code == 20004:
		e.kind = ErrExists
	case code == 990009:
		e.kind = ErrBusy
	}
	return e
}

package auth

import (
	"net/netip"
	"sync"
	"time"
)

const (
	limitBurst    = 10
	limitInterval = 30 * time.Second
)

// limiter 允许连续输错 limitBurst 次，之后每 limitInterval 恢复一次机会。
// 只在内存里计数，重启后清零。
type limiter struct {
	mu sync.Mutex
	// full 是该来源恢复到满额的时间。
	full map[string]time.Time
}

// take 用掉一次机会；机会用完时返回还要等多久。
func (l *limiter) take(key string, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.full) >= 1024 {
		for k, t := range l.full {
			if !t.After(now) {
				delete(l.full, k)
			}
		}
	}
	full := l.full[key]
	if full.Before(now) {
		full = now
	}
	if wait := full.Add(limitInterval).Sub(now) - limitBurst*limitInterval; wait > 0 {
		return wait
	}
	l.full[key] = full.Add(limitInterval)
	return 0
}

// refund 退还登录成功的那一次。不清零，否则同一来源的攻击者会跟着受益。
func (l *limiter) refund(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if full, ok := l.full[key]; ok {
		l.full[key] = full.Add(-limitInterval)
	}
}

// addrKey 把同一个 IPv6 /64 算作一个来源，它通常属于同一户。
func addrKey(addr netip.Addr) string {
	addr = addr.Unmap().WithZone("")
	if addr.Is6() {
		if prefix, err := addr.Prefix(64); err == nil {
			return "ip:" + prefix.String()
		}
	}
	return "ip:" + addr.String()
}

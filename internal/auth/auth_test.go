package auth

import (
	"crypto/rand"
	"net/netip"
	"testing"
	"time"
)

func TestPassword(t *testing.T) {
	password := rand.Text()
	hash := hashPassword(password)
	if !verifyPassword(hash, password) {
		t.Error("正确的密码没有通过")
	}
	if verifyPassword(hash, password+"x") {
		t.Error("错误的密码通过了")
	}
	if hash == hashPassword(password) {
		t.Error("相同密码的哈希应当不同")
	}
	for _, bad := range []string{"", "$argon2id$v=19$m=1,t=0,p=0$AA$AA", "$argon2id$v=19$m=8,t=1,p=1$AA$"} {
		if verifyPassword(bad, password) {
			t.Errorf("损坏的哈希 %q 通过了", bad)
		}
	}
}

func TestLimiter(t *testing.T) {
	l := limiter{full: map[string]time.Time{}}
	now := time.Now()
	for range limitBurst {
		if wait := l.take("a", now); wait != 0 {
			t.Fatalf("额度内被拒，要等 %v", wait)
		}
	}
	if wait := l.take("a", now); wait != limitInterval {
		t.Errorf("用完后应等 %v，得到 %v", limitInterval, wait)
	}
	if wait := l.take("b", now); wait != 0 {
		t.Error("不同来源互相影响")
	}
	l.refund("a")
	if wait := l.take("a", now); wait != 0 {
		t.Error("退还后仍被拒")
	}
	if wait := l.take("a", now.Add(limitInterval)); wait != 0 {
		t.Error("过了间隔仍被拒")
	}
	if wait := l.take("a", now.Add(limitInterval)); wait == 0 {
		t.Error("一个间隔只应恢复一次")
	}
}

func TestAddrKey(t *testing.T) {
	same := func(a, b string) bool {
		return addrKey(netip.MustParseAddr(a)) == addrKey(netip.MustParseAddr(b))
	}
	if !same("2001:db8::1", "2001:db8::2") || same("2001:db8::1", "2001:db8:0:1::1") {
		t.Error("IPv6 应按 /64 区分")
	}
	if !same("192.0.2.1", "::ffff:192.0.2.1") || same("192.0.2.1", "192.0.2.2") {
		t.Error("IPv4 应按单个地址区分")
	}
	_ = addrKey(netip.Addr{})
}

func TestDevice(t *testing.T) {
	device := newDevice(1, "hash")
	if !validDevice(device, 1, "hash") {
		t.Error("有效的设备令牌没有通过")
	}
	if validDevice(device, 2, "hash") || validDevice(device, 1, "changed") || validDevice("x", 1, "hash") || validDevice("", 1, "hash") {
		t.Error("无效的设备令牌通过了")
	}
}

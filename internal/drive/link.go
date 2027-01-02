package drive

import (
	"context"
	"fmt"
	"maps"
	"time"

	p115 "github.com/Alumos/foyer/p115client-go"
)

const (
	linkTTL = 10 * time.Minute
	// 离到期太近的直链不再交给播放器。
	linkMargin  = time.Minute
	linkTimeout = 30 * time.Second
)

// 直链绑定换取时的 User-Agent，所以它也是键的一部分。
type linkKey struct {
	account   int64
	pickCode  string
	userAgent string
}

type cachedLink struct {
	url   string
	until time.Time
}

// Link 返回播放用的直链。直链只在内存里短暂缓存，不写数据库，也不能写进日志。
func (s *Service) Link(ctx context.Context, account int64, pickCode, userAgent string) (string, error) {
	key := linkKey{account, pickCode, userAgent}
	if url, ok := s.cached(key); ok {
		return url, nil
	}
	// 播放器常同时发出几个相同的请求，合并成一次。其中一个断开不影响其他的。
	result := s.flight.DoChan(fmt.Sprintf("%d\x00%s\x00%s", account, pickCode, userAgent), func() (any, error) {
		if url, ok := s.cached(key); ok {
			return url, nil
		}
		ctx, cancel := context.WithTimeout(s.ctx, linkTimeout)
		defer cancel()
		se, err := s.connect(ctx, account, false)
		if err != nil {
			return "", err
		}
		link, err := se.Link(ctx, pickCode, userAgent)
		s.record(ctx, se, err)
		if err != nil {
			return "", err
		}
		s.remember(key, link)
		s.log.Debug("向 115 换取了直链", "account", account, "client", userAgent)
		return link.URL, nil
	})
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case r := <-result:
		return r.Val.(string), r.Err
	}
}

// BackgroundLinks 供后台任务换取直链，键是提取码，不缓存：按账号限速，风控暂停期内返回 ErrPaused。
func (s *Service) BackgroundLinks(ctx context.Context, id int64, pickCodes []string, userAgent string) (map[string]p115.Link, error) {
	if err := s.wait(ctx, id); err != nil {
		return nil, err
	}
	se, err := s.connect(ctx, id, true)
	if err != nil {
		return nil, err
	}
	links, err := se.Links(ctx, pickCodes, userAgent)
	s.record(ctx, se, err)
	return links, err
}

func (s *Service) cached(key linkKey) (string, bool) {
	s.linkMu.Lock()
	defer s.linkMu.Unlock()
	link, ok := s.links[key]
	return link.url, ok && time.Now().Before(link.until)
}

func (s *Service) remember(key linkKey, link p115.Link) {
	now := time.Now()
	until := now.Add(linkTTL)
	if expires := link.Expires.Add(-linkMargin); !link.Expires.IsZero() && expires.Before(until) {
		until = expires
	}
	s.linkMu.Lock()
	defer s.linkMu.Unlock()
	maps.DeleteFunc(s.links, func(_ linkKey, l cachedLink) bool { return !now.Before(l.until) })
	if now.Before(until) {
		s.links[key] = cachedLink{link.URL, until}
	}
}

func (s *Service) dropLinks(account int64) {
	s.linkMu.Lock()
	defer s.linkMu.Unlock()
	maps.DeleteFunc(s.links, func(k linkKey, _ cachedLink) bool { return k.account == account })
}

package settings

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Alumos/foyer/internal/ai"
)

// Provider 是一个 AI 服务商，不含密钥。
type Provider struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	BaseURL string `json:"baseUrl"`
	Model   string `json:"model"`
	Enabled bool   `json:"enabled"`
}

// Providers 按主备顺序返回。
func (s *Service) Providers(ctx context.Context) ([]Provider, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, base_url, model, enabled FROM ai_providers ORDER BY position, id`)
	if err != nil {
		return nil, fmt.Errorf("查询 AI 服务商: %w", err)
	}
	providers, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Provider])
	if err != nil {
		return nil, fmt.Errorf("查询 AI 服务商: %w", err)
	}
	return providers, nil
}

// SaveProvider 新增（ID 为 0）或修改。key 为空时沿用原来的，换了地址必须重填，免得把密钥发给别的地址。
func (s *Service) SaveProvider(ctx context.Context, p Provider, key string) error {
	base, err := cleanBase(p.BaseURL)
	if err != nil {
		return err
	}
	if p.ID == 0 {
		_, err = s.pool.Exec(ctx, `
			INSERT INTO ai_providers (name, base_url, api_key, model, enabled, position)
			SELECT $1, $2, $3, $4, $5, coalesce(max(position), 0) + 1 FROM ai_providers`, p.Name, base, s.sealKey(base, key), p.Model, p.Enabled)
		if err != nil {
			return fmt.Errorf("保存 AI 服务商: %w", err)
		}
		return nil
	}
	if key == "" {
		if key, err = s.providerKey(ctx, p.ID, base); err != nil {
			return err
		}
	}
	tag, err := s.pool.Exec(ctx, `UPDATE ai_providers SET name = $2, base_url = $3, api_key = $4, model = $5, enabled = $6 WHERE id = $1`,
		p.ID, p.Name, base, s.sealKey(base, key), p.Model, p.Enabled)
	if err != nil {
		return fmt.Errorf("保存 AI 服务商: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Service) RemoveProvider(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM ai_providers WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("删除 AI 服务商: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SortProviders 调整主备顺序，必须正好是全部服务商。
func (s *Service) SortProviders(ctx context.Context, ids []int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var total int64
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM ai_providers`).Scan(&total); err != nil {
			return fmt.Errorf("调整 AI 服务商顺序: %w", err)
		}
		tag, err := tx.Exec(ctx, `
			UPDATE ai_providers p SET position = o.position
			FROM unnest($1::bigint[]) WITH ORDINALITY AS o (id, position) WHERE p.id = o.id`, ids)
		if err != nil {
			return fmt.Errorf("调整 AI 服务商顺序: %w", err)
		}
		if tag.RowsAffected() != total || int64(len(ids)) != total {
			return ErrBadOrder
		}
		return nil
	})
}

// Models 向服务商要模型列表。id 不为 0 且 key 为空时，用已保存的密钥。
func (s *Service) Models(ctx context.Context, id int64, baseURL, key string) ([]string, error) {
	base, err := cleanBase(baseURL)
	if err != nil {
		return nil, err
	}
	if id != 0 && key == "" {
		if key, err = s.providerKey(ctx, id, base); err != nil {
			return nil, err
		}
	}
	client, err := s.aiClient(ctx)
	if err != nil {
		return nil, err
	}
	return ai.Models(ctx, ai.Endpoint{HTTP: client, BaseURL: base, Key: key})
}

// Identify 依次请求启用的服务商，第一个成功的为准。
func (s *Service) Identify(ctx context.Context, paths []string) (answer ai.Answer, err error) {
	providers, err := s.Providers(ctx)
	if err != nil {
		return answer, err
	}
	client, err := s.aiClient(ctx)
	if err != nil {
		return answer, err
	}
	var failed error
	for _, p := range providers {
		if !p.Enabled {
			continue
		}
		key, err := s.providerKey(ctx, p.ID, p.BaseURL)
		if err == nil {
			answer, err = ai.Identify(ctx, ai.Endpoint{HTTP: client, BaseURL: p.BaseURL, Key: key, Model: p.Model}, paths)
		}
		if err == nil {
			return answer, nil
		}
		s.log.Warn("AI 识别失败，换下一个服务商", "provider", p.Name, "error", err)
		failed = errors.Join(failed, err)
	}
	if failed == nil {
		return answer, ai.ErrNotConfigured
	}
	return answer, failed
}

// 地址一起认证，密钥只能发给保存时的地址。
func (s *Service) sealKey(base, key string) []byte {
	return s.aead.Seal(nil, nil, []byte(key), []byte("ai:"+base))
}

func (s *Service) providerKey(ctx context.Context, id int64, base string) (string, error) {
	var sealed []byte
	err := s.pool.QueryRow(ctx, `SELECT api_key FROM ai_providers WHERE id = $1`, id).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("查询 AI 服务商: %w", err)
	}
	plain, err := s.aead.Open(nil, nil, sealed, []byte("ai:"+base))
	if err != nil {
		return "", ErrNeedKey
	}
	return string(plain), nil
}

func cleanBase(raw string) (string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", ErrBadURL
	}
	return u.String(), nil
}

// Package tmdb 访问 TMDb，只实现 Foyer 用得到的部分。
package tmdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	KindMovie  = "movie"
	KindSeries = "series"

	maxResponse = 16 << 20
	maxImage    = 2 << 20
)

var (
	ErrNoKey        = errors.New("没有填写 TMDb 密钥")
	ErrUnauthorized = errors.New("TMDb 密钥无效")
	ErrNotFound     = errors.New("TMDb 里没有这个编号")
	// ErrUnavailable 表示连不上、限流或服务异常，稍后重试。
	ErrUnavailable = errors.New("TMDb 暂时不可用")
)

// Work 是一部电影或剧集。搜索结果里没有 Names、Countries、Type 和 Seasons。
type Work struct {
	Kind          string
	ID            int
	Title         string
	OriginalTitle string
	Names         []string // 别名和各语言的译名
	Year          int
	Poster        string
	Genres        []int
	Type          string
	Language      string
	Countries     []string
	Seasons       []Season
	Votes         int // 评分人数，用来看出重复建的空条目
}

type Season struct {
	Number, Episodes, Year int
}

type Episode struct {
	Number int
	Date   string
}

// Access 返回当前的连接和密钥，每次请求都重新取，改了设置立即生效。
type Access func(ctx context.Context) (*http.Client, string, error)

type Client struct {
	access     Access
	api, image string
}

func New(access Access) *Client {
	return &Client{access: access, api: "https://api.themoviedb.org/3", image: "https://image.tmdb.org/t/p"}
}

// At 改用别的地址，供测试使用。
func (c *Client) At(base string) *Client { return &Client{access: c.access, api: base, image: base} }

// Check 核对密钥和连接。
func (c *Client) Check(ctx context.Context) error {
	return c.get(ctx, "/configuration", nil, &struct{}{})
}

type item struct {
	ID            int    `json:"id"`
	Title         string `json:"title"`
	Name          string `json:"name"`
	OriginalTitle string `json:"original_title"`
	OriginalName  string `json:"original_name"`
	ReleaseDate   string `json:"release_date"`
	FirstAirDate  string `json:"first_air_date"`
	Poster        string `json:"poster_path"`
	GenreIDs      []int  `json:"genre_ids"`
	Language      string `json:"original_language"`
	Votes         int    `json:"vote_count"`
}

func (i item) work(kind string) Work {
	return Work{Kind: kind, ID: i.ID, Title: i.Title + i.Name, OriginalTitle: i.OriginalTitle + i.OriginalName,
		Year: year(i.ReleaseDate + i.FirstAirDate), Poster: strings.TrimPrefix(i.Poster, "/"), Genres: i.GenreIDs, Language: i.Language, Votes: i.Votes}
}

// Search 按名称搜索，年份为 0 时不限。
func (c *Client) Search(ctx context.Context, kind, query string, inYear int) ([]Work, error) {
	q := url.Values{"query": {query}, "language": {"zh-CN"}, "include_adult": {"false"}}
	if inYear > 0 {
		q.Set(map[string]string{KindMovie: "year", KindSeries: "first_air_date_year"}[kind], strconv.Itoa(inYear))
	}
	var out struct {
		Results []item `json:"results"`
	}
	if err := c.get(ctx, "/search/"+path(kind), q, &out); err != nil {
		return nil, err
	}
	works := make([]Work, len(out.Results))
	for i, r := range out.Results {
		works[i] = r.work(kind)
	}
	return works, nil
}

// Work 取一部作品的资料，含别名、译名和各季集数。
func (c *Client) Work(ctx context.Context, kind string, id int) (Work, error) {
	type name struct {
		Title string `json:"title"`
		Name  string `json:"name"`
	}
	var out struct {
		item
		Genres []struct {
			ID int `json:"id"`
		} `json:"genres"`
		Type       string   `json:"type"`
		Origin     []string `json:"origin_country"`
		Production []struct {
			Code string `json:"iso_3166_1"`
		} `json:"production_countries"`
		Seasons []struct {
			Number   int    `json:"season_number"`
			Episodes int    `json:"episode_count"`
			Date     string `json:"air_date"`
		} `json:"seasons"`
		Alternative struct {
			Titles  []name `json:"titles"`
			Results []name `json:"results"`
		} `json:"alternative_titles"`
		Translations struct {
			Translations []struct {
				Data name `json:"data"`
			} `json:"translations"`
		} `json:"translations"`
	}
	if err := c.get(ctx, fmt.Sprintf("/%s/%d", path(kind), id),
		url.Values{"language": {"zh-CN"}, "append_to_response": {"alternative_titles,translations"}}, &out); err != nil {
		return Work{}, err
	}
	w := out.work(kind)
	w.Type = out.Type
	w.Genres = []int{}
	for _, g := range out.Genres {
		w.Genres = append(w.Genres, g.ID)
	}
	w.Countries = []string{}
	for _, p := range out.Production {
		w.Countries = append(w.Countries, p.Code)
	}
	// 剧集的 origin_country 更准：production_countries 经常为空，或只列出资方。
	if len(out.Origin) > 0 && (kind == KindSeries || len(w.Countries) == 0) {
		w.Countries = out.Origin
	}
	for _, s := range out.Seasons {
		w.Seasons = append(w.Seasons, Season{s.Number, s.Episodes, year(s.Date)})
	}
	for _, n := range append(out.Alternative.Titles, out.Alternative.Results...) {
		w.Names = append(w.Names, n.Title+n.Name)
	}
	for _, t := range out.Translations.Translations {
		if n := t.Data.Title + t.Data.Name; n != "" {
			w.Names = append(w.Names, n)
		}
	}
	return w, nil
}

// Episodes 列出一季的各集，用来按播出日期对应。
func (c *Client) Episodes(ctx context.Context, id, season int) ([]Episode, error) {
	var out struct {
		Episodes []struct {
			Number int    `json:"episode_number"`
			Date   string `json:"air_date"`
		} `json:"episodes"`
	}
	if err := c.get(ctx, fmt.Sprintf("/tv/%d/season/%d", id, season), nil, &out); err != nil {
		return nil, err
	}
	episodes := make([]Episode, len(out.Episodes))
	for i, e := range out.Episodes {
		episodes[i] = Episode(e)
	}
	return episodes, nil
}

var posterName = regexp.MustCompile(`^[A-Za-z0-9]+\.(?:jpg|png)$`)

// Poster 取小尺寸海报。浏览器不一定连得上 TMDb，所以由服务端经代理取。
func (c *Client) Poster(ctx context.Context, name string) (data []byte, contentType string, err error) {
	if !posterName.MatchString(name) {
		return nil, "", ErrNotFound
	}
	client, _, err := c.access(ctx)
	if err != nil {
		return nil, "", err
	}
	data, err = send(ctx, client, c.image+"/w154/"+name, "", maxImage)
	if err != nil {
		return nil, "", err
	}
	contentType = http.DetectContentType(data)
	if !strings.HasPrefix(contentType, "image/") {
		return nil, "", ErrUnavailable
	}
	return data, contentType, nil
}

func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	client, key, err := c.access(ctx)
	if err != nil {
		return err
	}
	if key == "" {
		return ErrNoKey
	}
	if q == nil {
		q = url.Values{}
	}
	// 两种密钥都支持：长的“读访问令牌”放在请求头，短的“API 密钥”只能放在地址里。
	bearer := ""
	if strings.Count(key, ".") == 2 {
		bearer = key
	} else {
		q.Set("api_key", key)
	}
	data, err := send(ctx, client, c.api+path+"?"+q.Encode(), bearer, maxResponse)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%w: 返回的内容无法解析", ErrUnavailable)
	}
	return nil
}

func send(ctx context.Context, client *http.Client, target, bearer string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: 地址无效", ErrUnavailable) // 原错误里有密钥
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := client.Do(req)
	if err != nil {
		// url.Error 带完整地址，里面有密钥，只留下原因。
		if u, ok := errors.AsType[*url.Error](err); ok {
			err = u.Err
		}
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return nil, ErrUnauthorized
	case http.StatusNotFound:
		return nil, ErrNotFound
	default:
		return nil, fmt.Errorf("%w: HTTP %d", ErrUnavailable, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return data, nil
}

func path(kind string) string {
	if kind == KindSeries {
		return "tv"
	}
	return "movie"
}

func year(date string) int {
	if len(date) < 4 {
		return 0
	}
	n, _ := strconv.Atoi(date[:4])
	return n
}

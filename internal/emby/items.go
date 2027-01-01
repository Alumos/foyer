package emby

import (
	"cmp"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Alumos/foyer/internal/auth"
	"github.com/Alumos/foyer/internal/library"
)

// moviesID 是目前唯一的媒体库。条目编号从 1000 开始，不会重复。
const moviesID = "1"

type page struct {
	Items            any
	TotalRecordCount int
	StartIndex       int
}

// Emby 的用户编号是 32 位十六进制。
func userID(u auth.User) string { return fmt.Sprintf("%032x", u.ID) }

// Emby 的时间单位是 100 纳秒。
func ticks(d time.Duration) int64 { return int64(d / 100) }

func fromTicks(t int64) time.Duration { return time.Duration(t) * 100 }

func (h *Handler) userDTO(u auth.User) map[string]any {
	return map[string]any{
		"Name": u.Name, "Id": userID(u), "ServerId": h.serverID,
		"HasPassword": true, "HasConfiguredPassword": true, "HasConfiguredEasyPassword": false,
		"Configuration": map[string]any{
			"PlayDefaultAudioTrack": true, "SubtitleMode": "Smart", "OrderedViews": []string{},
			"LatestItemsExcludes": []string{}, "MyMediaExcludes": []string{}, "EnableNextEpisodeAutoPlay": true,
		},
		"Policy": map[string]any{
			// 管理功能只在网页里提供。
			"IsAdministrator": false, "IsHidden": false, "IsDisabled": false,
			"EnableAllFolders": true, "EnableAllDevices": true, "EnableAllChannels": true,
			"EnableRemoteAccess": true, "EnableMediaPlayback": true, "EnableContentDownloading": true,
			"EnableVideoPlaybackTranscoding": false, "EnableAudioPlaybackTranscoding": false, "EnablePlaybackRemuxing": false,
			"EnableContentDeletion": false, "EnableUserPreferenceAccess": true,
		},
	}
}

func (h *Handler) user(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, h.userDTO(currentUser(r)))
}

func (h *Handler) moviesView() map[string]any {
	return map[string]any{
		"Name": "影片", "Id": moviesID, "Guid": moviesID, "ServerId": h.serverID, "SortName": "影片",
		"Type": "CollectionFolder", "CollectionType": "movies", "IsFolder": true,
		"ImageTags": map[string]string{}, "BackdropImageTags": []string{},
		"UserData": map[string]any{"PlaybackPositionTicks": 0, "PlayCount": 0, "IsFavorite": false, "Played": false},
	}
}

func (h *Handler) views(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, page{Items: []any{h.moviesView()}, TotalRecordCount: 1})
}

func container(name string) string {
	return strings.TrimPrefix(strings.ToLower(filepath.Ext(name)), ".")
}

func sourceID(f library.File) string { return "mediasource_" + strconv.FormatInt(f.ID, 10) }

// itemDTO 里的播放地址要带令牌，所以需要 token。
func (h *Handler) itemDTO(it library.Item, token string) map[string]any {
	id := strconv.FormatInt(it.ID, 10)
	data := map[string]any{
		"PlaybackPositionTicks": ticks(it.State.Position), "PlayCount": it.State.PlayCount,
		"IsFavorite": false, "Played": it.State.Played, "Key": id,
	}
	if it.State.LastPlayedAt != nil {
		data["LastPlayedDate"] = it.State.LastPlayedAt.UTC()
	}
	if it.File.Duration > 0 && it.State.Position > 0 {
		data["PlayedPercentage"] = 100 * float64(it.State.Position) / float64(it.File.Duration)
	}
	dto := map[string]any{
		"Name": it.Title, "SortName": it.Title, "Id": id, "ServerId": h.serverID, "ParentId": moviesID,
		"Type": "Movie", "MediaType": "Video", "IsFolder": false, "CanDownload": true, "CanDelete": false,
		"DateCreated": it.CreatedAt.UTC(), "Container": container(it.File.Name), "Size": it.File.Size,
		"FileName": it.File.Name, "Path": "/" + it.File.Name,
		"ImageTags": map[string]string{}, "BackdropImageTags": []string{}, "UserData": data,
		"MediaSources": []any{mediaSource(it, token)}, "MediaStreams": []any{},
		"Genres": []string{}, "People": []any{}, "Studios": []any{}, "ProviderIds": map[string]string{}, "Chapters": []any{},
	}
	if it.Year > 0 {
		dto["ProductionYear"] = it.Year
	}
	if it.File.Duration > 0 {
		dto["RunTimeTicks"] = ticks(it.File.Duration)
	}
	return dto
}

func mediaSource(it library.Item, token string) map[string]any {
	ext := container(it.File.Name)
	source := map[string]any{
		"Id": sourceID(it.File), "ItemId": strconv.FormatInt(it.ID, 10), "Name": it.File.Name,
		"Path": "/" + it.File.Name, "Protocol": "File", "Type": "Default", "Container": ext, "Size": it.File.Size,
		"IsRemote": false, "IsInfiniteStream": false, "RequiresOpening": false, "RequiresClosing": false, "RequiresLooping": false,
		"SupportsDirectPlay": true, "SupportsDirectStream": true, "SupportsTranscoding": false, "SupportsProbing": false,
		// 轨道信息要读文件头才知道，阶段 2 再做；播放器会自己读。
		"MediaStreams": []any{}, "Formats": []string{}, "RequiredHttpHeaders": map[string]string{},
		"DirectStreamUrl": fmt.Sprintf("/videos/%d/original.%s?%s", it.ID, ext, url.Values{
			"MediaSourceId": {sourceID(it.File)}, "Static": {"true"}, "api_key": {token}}.Encode()),
		"AddApiKeyToDirectStreamUrl": false,
	}
	if it.File.Duration > 0 {
		source["RunTimeTicks"] = ticks(it.File.Duration)
		source["Bitrate"] = int64(float64(it.File.Size*8) / it.File.Duration.Seconds())
	}
	return source
}

func splitList(values []string) []string {
	return strings.FieldsFunc(strings.ToLower(strings.Join(values, ",")), func(r rune) bool { return r == ',' || r == '|' })
}

var sortNames = map[string]library.Sort{
	"sortname": library.SortTitle, "name": library.SortTitle, "datecreated": library.SortAdded,
	"datelastcontentadded": library.SortAdded, "productionyear": library.SortYear, "premieredate": library.SortYear,
	"dateplayed": library.SortPlayed, "runtime": library.SortDuration, "random": library.SortRandom,
}

// parseQuery 翻译列表参数。none 为真表示要的是 Foyer 没有的内容，结果应为空。
func parseQuery(r *http.Request) (q library.Query, none bool) {
	in := lowerQuery(r)
	q.Search = strings.TrimSpace(in.Get("searchterm"))
	q.Offset, _ = strconv.Atoi(in.Get("startindex"))
	q.Limit, _ = strconv.Atoi(in.Get("limit"))
	q.Desc = strings.HasPrefix(strings.ToLower(in.Get("sortorder")), "desc")
	for _, name := range splitList(in["sortby"]) {
		if sort, ok := sortNames[name]; ok {
			q.Sort = sort
			break
		}
	}
	if ids := splitList(in["ids"]); len(ids) > 0 {
		q.IDs = []int64{} // 没有一个有效时结果为空，而不是全部
		for _, id := range ids {
			if n, err := strconv.ParseInt(id, 10, 64); err == nil {
				q.IDs = append(q.IDs, n)
			}
		}
	}
	yes, no := true, false
	filters := splitList(in["filters"])
	switch {
	case slices.Contains(filters, "isplayed"), strings.EqualFold(in.Get("isplayed"), "true"):
		q.Played = &yes
	case slices.Contains(filters, "isunplayed"), strings.EqualFold(in.Get("isplayed"), "false"):
		q.Played = &no
	}
	q.Resumable = slices.Contains(filters, "isresumable")

	types := splitList(in["includeitemtypes"])
	parent := in.Get("parentid")
	none = len(types) > 0 && !slices.Contains(types, "movie") && !slices.Contains(types, "video") ||
		slices.Contains(splitList(in["excludeitemtypes"]), "movie") ||
		parent != "" && parent != "0" && parent != moviesID ||
		slices.Contains(filters, "isfavorite") || strings.EqualFold(in.Get("isfavorite"), "true") ||
		in.Get("personids") != "" || in.Get("genreids") != "" || in.Get("studioids") != ""
	return q, none
}

func (h *Handler) list(r *http.Request, q library.Query) ([]any, int, error) {
	items, total, err := h.library.Items(r.Context(), currentUser(r).ID, q)
	if err != nil {
		return nil, 0, err
	}
	token := readToken(r)
	out := make([]any, 0, len(items))
	for _, it := range items {
		out = append(out, h.itemDTO(it, token))
	}
	return out, total, nil
}

func (h *Handler) items(w http.ResponseWriter, r *http.Request) {
	in := lowerQuery(r)
	// 不指定任何条件时列出的是根目录，也就是各个媒体库。
	if in.Get("parentid") == "" && in.Get("ids") == "" && in.Get("searchterm") == "" && in.Get("includeitemtypes") == "" &&
		in.Get("filters") == "" && !strings.EqualFold(in.Get("recursive"), "true") {
		h.views(w, r)
		return
	}
	q, none := parseQuery(r)
	h.writePage(w, r, q, none)
}

func (h *Handler) writePage(w http.ResponseWriter, r *http.Request, q library.Query, none bool) {
	if none {
		emptyPage(w, r)
		return
	}
	items, total, err := h.list(r, q)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, page{Items: items, TotalRecordCount: total, StartIndex: q.Offset})
}

func (h *Handler) latest(w http.ResponseWriter, r *http.Request) {
	q, none := parseQuery(r)
	if none {
		empty(w, r)
		return
	}
	q.Sort, q.Desc, q.Limit = library.SortAdded, true, cmp.Or(q.Limit, 20)
	items, _, err := h.list(r, q)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, items)
}

func (h *Handler) resume(w http.ResponseWriter, r *http.Request) {
	q, none := parseQuery(r)
	q.Resumable, q.Sort, q.Desc = true, library.SortPlayed, true
	h.writePage(w, r, q, none)
}

func (h *Handler) counts(w http.ResponseWriter, r *http.Request) {
	_, total, err := h.library.Items(r.Context(), currentUser(r).ID, library.Query{Limit: 1})
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, map[string]int{"MovieCount": total, "SeriesCount": 0, "EpisodeCount": 0, "ItemCount": total})
}

func (h *Handler) find(r *http.Request) (library.Item, error) {
	return h.findID(r, r.PathValue("id"))
}

func (h *Handler) findID(r *http.Request, id string) (library.Item, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return library.Item{}, library.ErrNotFound
	}
	return h.library.Item(r.Context(), currentUser(r).ID, n)
}

func (h *Handler) item(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("id") == moviesID {
		writeJSON(w, h.moviesView())
		return
	}
	it, err := h.find(r)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, h.itemDTO(it, readToken(r)))
}

func (h *Handler) setPlayed(played bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		it, err := h.find(r)
		if err == nil {
			err = h.library.SetPlayed(r.Context(), currentUser(r).ID, it.ID, played)
		}
		if err == nil {
			it, err = h.find(r)
		}
		if err != nil {
			h.fail(w, err)
			return
		}
		writeJSON(w, h.itemDTO(it, readToken(r))["UserData"])
	}
}

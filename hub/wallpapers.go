package hub

import (
	"context"
	"encoding/json"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The wallpaper library. The list of pictures is a file shipped with the app (wallpapers/library.json on the site the page came from, about 1,900 pictures in a public GitHub
// repository); the pictures load straight from GitHub, and previews and screen-size copies come through the public image proxy wsrv.nl (it resizes, and allows web pages to use
// the pictures). A picture the person adds is kept in the hub's files (uploads/<id>).

const (
	wallTree    = "https://api.github.com/repos/not-ayan/storage/git/trees/main?recursive=1"
	wallRaw     = "https://raw.githubusercontent.com/not-ayan/storage/main/"
	wallSample  = "https://wallwidgy.vercel.app/api/wallpapers?count=10"
	wallProxy   = "https://wsrv.nl/"
	wallFile    = "cache/wallpaper-library.json"
	wallStale   = 7 * 24 * time.Hour
	wallPartial = 10 * time.Minute
)

var reWallImage = regexp.MustCompile(`(?i)\.(png|jpe?g|webp)$`)

func proxied(u string, w, q int, out string) string {
	return wallProxy + "?url=" + url.QueryEscape(u) + "&w=" + strconv.Itoa(w) + "&output=" + out + "&q=" + strconv.Itoa(q)
}
func previewOf(u string) string { return proxied(u, 360, 70, "webp") }
func screenOf(u string) string  { return proxied(u, 2560, 88, "webp") }

type wallIndex struct {
	At      int64    `json:"at"`
	Partial bool     `json:"partial"`
	Items   []string `json:"items"`
}

type wallpapers struct {
	h        *Hub
	mu       sync.Mutex
	cache    *wallIndex
	building bool
	shipped  []string
}

func (w *wallpapers) get(ctx context.Context, u string) ([]byte, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	res, err := w.h.o.Fetch(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return nil, &hubErr{"answered " + strconv.Itoa(res.StatusCode)}
	}
	return io.ReadAll(io.LimitReader(res.Body, 32<<20))
}

// shippedList is the list the site carries; it answers at once and when GitHub will not (its anonymous limit is a few calls an hour).
func (w *wallpapers) shippedList(ctx context.Context) []string {
	w.mu.Lock()
	if w.shipped != nil {
		defer w.mu.Unlock()
		return w.shipped
	}
	site := w.h.site
	w.mu.Unlock()
	list := []string{}
	if site != "" {
		if b, err := w.get(ctx, strings.TrimRight(site, "/")+"/wallpapers/library.json"); err == nil {
			var j struct{ Items []string }
			if json.Unmarshal(b, &j) == nil && j.Items != nil {
				list = j.Items
			}
		}
	}
	if len(list) > 0 {
		w.mu.Lock()
		w.shipped = list
		w.mu.Unlock()
	}
	return list
}

// shuffled puts the list in one fixed order seeded by the repository's tree id, so a page means the same pictures every time.
func shuffled(list []string, seed string) []string {
	var s uint32 = 7
	for _, c := range seed {
		s = s*31 + uint32(c)
	}
	rnd := func() float64 {
		s += 0x6d2b79f5
		t := s
		t = (t ^ (t >> 15)) * (1 | t)
		return float64(t) / 4294967296
	}
	out := append([]string(nil), list...)
	for i := len(out) - 1; i > 0; i-- {
		j := int(rnd() * float64(i+1))
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func (w *wallpapers) read() *wallIndex {
	t, ok := w.h.o.Files.Read(wallFile)
	var idx wallIndex
	if !ok || json.Unmarshal([]byte(t), &idx) != nil {
		return nil
	}
	return &idx
}

func (w *wallpapers) save(idx *wallIndex) {
	b, _ := json.Marshal(idx)
	_ = w.h.o.Files.Write(wallFile, string(b))
	w.mu.Lock()
	w.cache = idx
	w.mu.Unlock()
}

func (w *wallpapers) build(ctx context.Context) *wallIndex {
	b, err := w.get(ctx, wallTree)
	if err != nil {
		return nil
	}
	var tree struct {
		SHA  string
		Tree []struct{ Type, Path string }
	}
	if json.Unmarshal(b, &tree) != nil {
		return nil
	}
	var urls []string
	for _, e := range tree.Tree {
		if e.Type == "blob" && strings.HasPrefix(e.Path, "main/") && reWallImage.MatchString(e.Path) {
			urls = append(urls, wallRaw+(&url.URL{Path: e.Path}).EscapedPath())
		}
	}
	if len(urls) < 100 {
		return nil // the list was short
	}
	idx := &wallIndex{At: time.Now().UnixMilli(), Items: shuffled(urls, orDefault(tree.SHA, strconv.Itoa(len(urls))))}
	w.save(idx)
	return idx
}

func (w *wallpapers) refresh() {
	w.mu.Lock()
	if w.building {
		w.mu.Unlock()
		return
	}
	w.building = true
	w.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		w.build(ctx)
		w.mu.Lock()
		w.building = false
		w.mu.Unlock()
	}()
}

func (w *wallpapers) sample(ctx context.Context) []string {
	seen := map[string]bool{}
	for round := 0; round < 3; round++ {
		for i := 0; i < 6; i++ {
			b, err := w.get(ctx, wallSample+"&r="+strconv.FormatInt(rand.Int63(), 36))
			var j struct{ Wallpapers []string }
			if err == nil && json.Unmarshal(b, &j) == nil {
				for _, u := range j.Wallpapers {
					seen[u] = true
				}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for u := range seen {
		out = append(out, u)
	}
	sort.Strings(out)
	return out
}

// list is every picture, in library order: what is kept (looked at again after a week), else the shipped copy, else GitHub's own list, else a sample.
func (w *wallpapers) list(ctx context.Context) []string {
	w.mu.Lock()
	idx := w.cache
	w.mu.Unlock()
	if idx == nil {
		idx = w.read()
	}
	if idx != nil {
		age := time.Since(time.UnixMilli(idx.At))
		limit := wallStale
		if idx.Partial {
			limit = wallPartial
		}
		w.mu.Lock()
		w.cache = idx
		w.mu.Unlock()
		if age < limit {
			return idx.Items
		}
	}
	have := []string(nil)
	if idx != nil {
		have = idx.Items
	}
	if len(have) == 0 {
		have = w.shippedList(ctx)
	}
	if len(have) > 0 {
		w.refresh() // looked at again in the background; this page already has a list
		return have
	}
	if built := w.build(ctx); built != nil {
		return built.Items
	}
	items := w.sample(ctx)
	if len(items) > 0 {
		w.save(&wallIndex{At: time.Now().UnixMilli(), Partial: true, Items: items})
	}
	return items
}

// route answers the wallpaper routes; ok is false for one that is not its own.
func (w *wallpapers) route(ctx context.Context, method, path, search, body string) (Reply, bool) {
	switch {
	case path == "/api/wallpaper/library":
		q, _ := url.ParseQuery(strings.TrimPrefix(search, "?"))
		list := w.list(ctx)
		offset, _ := strconv.Atoi(orDefault(q.Get("offset"), "0"))
		limit, err := strconv.Atoi(orDefault(q.Get("limit"), "24"))
		if err != nil {
			limit = 24
		}
		limit = min(200, max(1, limit))
		items := []map[string]any{} // offset -1 asks for the pictures already kept on this computer in full: none are, so the splash picks one from the list
		if offset >= 0 {
			for i := offset; i < len(list) && i < offset+limit; i++ {
				items = append(items, map[string]any{"url": list[i], "thumb": previewOf(list[i])})
			}
		}
		return jsonReply(map[string]any{"ok": true, "total": len(list), "ready": len(list), "offset": max(0, offset), "items": items}), true
	case path == "/api/wallpaper/cache" && method == "POST":
		u := str(bodyMap(body)["url"])
		if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
			return jsonReply(map[string]any{"ok": true, "url": screenOf(u)}), true
		}
		return jsonReply(map[string]any{"ok": false, "error": "an address is needed"}), true
	case path == "/api/wallpaper/save" && method == "POST":
		d := str(bodyMap(body)["dataUrl"])
		if !regexp.MustCompile(`^data:image/(png|jpe?g|webp|gif);base64,`).MatchString(d) {
			return jsonReply(map[string]any{"ok": false, "error": "a picture is needed"}), true
		}
		id := strconv.FormatInt(time.Now().UnixMilli(), 36) + newID("")[8:]
		_ = w.h.o.Files.Write("uploads/"+id, d)
		return jsonReply(map[string]any{"ok": true, "url": "/api/wallpaper/upload/" + id}), true
	case strings.HasPrefix(path, "/api/wallpaper/upload/") && method == "GET":
		id, _ := url.PathUnescape(strings.TrimPrefix(path, "/api/wallpaper/upload/"))
		if regexp.MustCompile(`^[a-z0-9]+$`).MatchString(id) {
			if d, ok := w.h.o.Files.Read("uploads/" + id); ok {
				return Reply{Status: 200, DataURL: d}, true
			}
		}
		return jsonReply(map[string]any{"ok": false, "error": "not found"}, 404), true
	case path == "/api/wallpaper/desktop":
		return jsonReply(map[string]any{"ok": false, "error": "setting the desktop picture needs the Zod daemon on a computer"}), true
	}
	return Reply{}, false
}

// wallpaperManage is the chat's wallpaper_manage tool: pictures from the library (addresses name their folders, so a word finds them), and setting one.
func (h *Hub) wallpaperManage(r *run, a map[string]any) (bool, string) {
	if orDefault(str(a["op"]), "list") == "set" {
		u := str(a["url"])
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			return false, "give the address of a wallpaper from list"
		}
		h.Emit("", map[string]any{"kind": "ui_command", "action": "set_wallpaper", "params": map[string]any{"url": u}})
		return true, "wallpaper set"
	}
	all := h.walls.list(r.ctx)
	words := strings.Fields(strings.ToLower(strings.NewReplacer(",", " ").Replace(str(a["query"]))))
	pool := all
	if len(words) > 0 {
		pool = nil
		for _, u := range all {
			ok := true
			for _, w := range words {
				ok = ok && strings.Contains(strings.ToLower(u), w)
			}
			if ok {
				pool = append(pool, u)
			}
		}
	}
	count := int(num(a["count"]))
	if count <= 0 {
		count = 6
	}
	count = min(12, max(1, count))
	pick := append([]string(nil), pool...)
	rand.Shuffle(len(pick), func(i, j int) { pick[i], pick[j] = pick[j], pick[i] })
	if len(pick) > count {
		pick = pick[:count]
	}
	if len(pick) == 0 {
		return true, "no wallpaper matches \"" + str(a["query"]) + "\" (" + strconv.Itoa(len(all)) + " in the library: try a colour, a place or a mood word)"
	}
	var lines []string
	for i, u := range pick {
		lines = append(lines, strconv.Itoa(i+1)+". ![wallpaper "+strconv.Itoa(i+1)+"]("+previewOf(u)+") "+u)
	}
	match := " match"
	if len(words) == 0 {
		match += " (all)"
	}
	return true, strconv.Itoa(len(pool)) + match + ". Show them as pictures with their addresses so the person can choose, then set the chosen one with op set and its address:\n" + strings.Join(lines, "\n")
}

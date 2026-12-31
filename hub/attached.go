package hub

import (
	"context"
	"encoding/base64"
	"net/http"
	"path"
	"regexp"
	"strings"
)

// What the person attached to a message. Nothing is uploaded: the app ends the message with a list of paths (and of skills and agents, as @[name]), and the model reads what it needs.
//
//	Attached (by path, read when needed):
//	- file: /home/me/news.md
//	- folder: /home/me/Work
//	- skill: @[haiku]

var (
	reAttached     = regexp.MustCompile(`(?:^|\n\n)Attached \(by path, read when needed\):((?:\n- (?:file|folder|skill|agent): [^\n]+)+)\s*$`)
	reAttachedPath = regexp.MustCompile(`(?m)^- (?:file|folder): (.+)$`)
	rePicture      = regexp.MustCompile(`(?i)\.(png|jpe?g|gif|webp|bmp|avif)$`)
)

const maxPicture = 12 << 20

// attachedPaths are the files and folders attached to the person's own messages of a chat. Only their stored words count, never a file's text or a tool's answer.
func attachedPaths(msgs []Message) []string {
	var out []string
	for _, m := range msgs {
		if m["role"] != "user" {
			continue
		}
		if b := reAttached.FindStringSubmatch(str(m["text"])); b != nil {
			for _, p := range reAttachedPath.FindAllStringSubmatch(b[1], -1) {
				out = append(out, strings.TrimSpace(p[1]))
			}
		}
	}
	return out
}

// saidWords is a message without its list of attachments, for a title; a message that is only attachments is named after them.
func saidWords(text string) string {
	at := reAttached.FindStringSubmatchIndex(text)
	if at == nil {
		return text
	}
	if at[0] > 0 {
		return text[:at[0]]
	}
	var names []string
	for _, l := range strings.Split(strings.TrimSpace(text[at[2]:at[3]]), "\n") {
		_, what, _ := strings.Cut(l, ": ")
		names = append(names, path.Base(strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(what, "@["), "]"), `\`, "/")))
	}
	return strings.Join(names, ", ")
}

// underAttached: p is an attached path, or inside an attached folder.
func underAttached(attached []string, p string) bool {
	p = strings.TrimSpace(p)
	if !reAbs.MatchString(p) && !strings.HasPrefix(p, "~") {
		return false
	}
	for _, a := range attached {
		if _, bad := inside(a, p); bad == "" {
			return true
		}
	}
	return false
}

// attachedNote tells the model that the attached paths may be read even when the chat works in another folder.
func attachedNote(attached []string) string {
	if len(attached) == 0 {
		return ""
	}
	return " The person attached files or folders by their path. Read them there with the file tools when the request needs them, also outside the chat's folder."
}

// pickFiles opens the system's own file window and answers with the paths chosen: { ok, paths }, { ok: false, cancelled } or { ok: false, error }.
func (h *Hub) pickFiles(ctx context.Context, body map[string]any) map[string]any {
	if h.o.PickFiles == nil {
		return map[string]any{"ok": false, "error": needsDaemon}
	}
	l, err := h.o.PickFiles(ctx, str(body["title"]), str(body["start"]))
	switch {
	case err != nil:
		return map[string]any{"ok": false, "error": clipRunes(err.Error(), 300)}
	case len(l) == 0:
		return map[string]any{"ok": false, "cancelled": true}
	}
	return map[string]any{"ok": true, "paths": l}
}

// pictureKinds are the pictures the app can preview, by what their bytes say, and the ending each is saved with.
var pictureKinds = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp", "image/bmp": ".bmp", "image/avif": ".avif"}

// pictureKind is what kind of picture these bytes are, "" when they are none the app can show.
func pictureKind(data []byte) string {
	kind := http.DetectContentType(data)
	if len(data) > 12 && string(data[4:12]) == "ftypavif" {
		kind = "image/avif"
	}
	if pictureKinds[kind] == "" {
		return ""
	}
	return kind
}

// pastePicture keeps a picture from the clipboard (a screenshot has no file) as a file of this computer, so that it is attached by its path like any other: { ok, path }.
func (h *Hub) pastePicture(body map[string]any) map[string]any {
	no := func(why string) map[string]any { return map[string]any{"ok": false, "error": why} }
	if h.o.SavePicture == nil {
		return no(needsDaemon)
	}
	b64 := str(body["data"])
	if len(b64) > base64.StdEncoding.EncodedLen(maxPicture) {
		return no("the picture is too big to paste (12 MB at most): save it as a file and attach that")
	}
	data, err := base64.StdEncoding.DecodeString(b64)
	kind := pictureKind(data)
	if err != nil || kind == "" {
		return no("what was pasted is not a picture Zod can show")
	}
	p, err := h.o.SavePicture(data, pictureKinds[kind])
	if err != nil {
		return no("the picture could not be saved: " + clipRunes(err.Error(), 200))
	}
	return map[string]any{"ok": true, "path": p}
}

// picture is a picture file of this computer, for the preview of an attachment. Only what really is a picture is given.
func (h *Hub) picture(ctx context.Context, p string) Reply {
	if h.o.Link == nil || !rePicture.MatchString(path.Base(p)) {
		return textReply("", 404)
	}
	doc := parseArgs(h.o.Link.Call(ctx, "fs_read", map[string]any{"path": p, "encoding": "base64", "fresh": true, "limit": float64(maxPicture)}, "").Text)
	data, err := base64.StdEncoding.DecodeString(str(doc["content"]))
	if err != nil || truthy(doc["truncated"]) {
		return textReply("", 404)
	}
	kind := pictureKind(data)
	if kind == "" {
		return textReply("", 404)
	}
	return Reply{Status: 200, DataURL: "data:" + kind + ";base64," + base64.StdEncoding.EncodeToString(data)}
}

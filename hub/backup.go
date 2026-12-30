package hub

import (
	"context"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Backup of what Zod keeps (chats, notes, routines, settings) into a folder the person chooses on this computer, and restore from it: one readable JSON file, zod-backup-<date>.json.
// The daemon writes it (its file tools). Model keys are not in the store, and a file that holds something key-shaped is left out.

var (
	reBackupSkip = regexp.MustCompile(`^(cache|wallpapers|journal)/`)
	reBackupName = regexp.MustCompile(`^zod-backup-.*\.json$`)
	reKeyShaped  = regexp.MustCompile(`(?i)\b(sk-[a-z0-9_-]{16,}|sk-or-[a-z0-9_-]{16,}|ghp_[a-z0-9]{20,}|xox[abp]-[a-z0-9-]{10,}|AIza[0-9A-Za-z_-]{30,}|bearer\s+[a-z0-9._-]{24,}|-----BEGIN [A-Z ]*PRIVATE KEY-----)`)
)

const backupMaxRead = 16 << 20

func (h *Hub) allFiles(dir string) map[string]string {
	out := map[string]string{}
	for _, e := range h.o.Files.List(dir) {
		p := e.Name
		if dir != "" {
			p = dir + "/" + e.Name
		}
		if e.Dir {
			for k, v := range h.allFiles(p) {
				out[k] = v
			}
		} else if !reBackupSkip.MatchString(p) {
			t, _ := h.o.Files.Read(p)
			out[p] = t
		}
	}
	return out
}

func (h *Hub) backupFolder(given string) string {
	return strings.TrimSpace(orDefault(given, str(h.Settings()["backupFolder"])))
}

func (h *Hub) newestBackup(ctx context.Context, folder string) string {
	r := h.o.Link.Call(ctx, "fs_list", map[string]any{"path": folder}, "")
	if !r.OK {
		return ""
	}
	var doc struct{ Entries []map[string]any }
	_ = json.Unmarshal([]byte(r.Text), &doc)
	var names []string
	for _, e := range doc.Entries {
		if str(e["type"]) == "file" && reBackupName.MatchString(str(e["name"])) {
			names = append(names, str(e["name"]))
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		return ""
	}
	return names[len(names)-1]
}

// backup answers /api/backup (status), /api/backup/run and /api/backup/restore.
func (h *Hub) backup(ctx context.Context, path string, body map[string]any) map[string]any {
	h.Refresh()
	if h.o.Link == nil {
		return map[string]any{"ok": false, "error": needsDaemon}
	}
	folder := h.backupFolder(str(body["folder"]))
	noFolder := map[string]any{"ok": false, "error": "Choose a folder first (for example ~/Zod backup)."}
	join := func(name string) string { return strings.TrimRight(folder, `\/`) + "/" + name }
	switch path {
	case "/api/backup/run":
		if folder == "" {
			return noFolder
		}
		all := h.allFiles("")
		kept := map[string]string{}
		for p, t := range all {
			if !reKeyShaped.MatchString(t) { // a file holding a key never leaves
				kept[p] = t
			}
		}
		name := "zod-backup-" + time.Now().Format("2006-01-02-15-04") + ".json"
		doc, _ := json.Marshal(map[string]any{"app": "zod", "made": time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), "files": kept})
		r := h.o.Link.Call(ctx, "fs_write", map[string]any{"path": join(name), "content": string(doc), "createDirs": true}, "")
		if !r.OK {
			return map[string]any{"ok": false, "error": "could not write the backup: " + clipRunes(r.Text, 160)}
		}
		return map[string]any{"ok": true, "file": name, "files": len(kept), "skipped": len(all) - len(kept), "bytes": len(doc)}
	case "/api/backup/restore":
		if folder == "" {
			return noFolder
		}
		name := h.newestBackup(ctx, folder)
		if name == "" {
			return map[string]any{"ok": false, "error": "no Zod backup in " + folder}
		}
		r := h.o.Link.Call(ctx, "fs_read", map[string]any{"path": join(name), "limit": float64(backupMaxRead)}, "")
		if !r.OK {
			return map[string]any{"ok": false, "error": "could not read " + name + ": " + clipRunes(r.Text, 160)}
		}
		var wrap map[string]any
		_ = json.Unmarshal([]byte(r.Text), &wrap)
		doc := wrap
		if c, ok := wrap["content"].(string); ok {
			doc = nil
			_ = json.Unmarshal([]byte(c), &doc)
		}
		files := asMap(doc["files"])
		if str(doc["app"]) != "zod" || files == nil {
			return map[string]any{"ok": false, "error": name + " is not a Zod backup"}
		}
		n := 0
		for p, v := range files {
			t, ok := v.(string)
			if !ok || strings.Contains("/"+p+"/", "/../") || reBackupSkip.MatchString(p) {
				continue
			}
			_ = h.o.Files.Write(p, t)
			n++
		}
		h.Emit("", map[string]any{"kind": "state_patch", "patch": map[string]any{"settings": h.Refresh()}})
		return map[string]any{"ok": true, "file": name, "files": n, "made": doc["made"]}
	}
	if folder == "" {
		return map[string]any{"ok": true, "paired": true, "folder": "", "last": ""}
	}
	return map[string]any{"ok": true, "paired": true, "folder": folder, "last": h.newestBackup(ctx, folder)}
}

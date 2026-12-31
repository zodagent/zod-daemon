//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"strings"

	"github.com/godbus/dbus/v5"
)

// pathDialog asks the desktop portal (GNOME, KDE and the rest show their own window), and a dialog program when there is no portal.
func pathDialog(ctx context.Context, title, start string, files bool) ([]string, error) {
	p, err := portalPaths(ctx, title, start, files)
	if err == nil || ctx.Err() != nil {
		return p, err
	}
	closed := func(code int, stderr string) bool { return code == 1 && !strings.Contains(stderr, "display") }
	if exe, e := exec.LookPath("zenity"); e == nil {
		how := []string{"--directory"}
		if files {
			how = []string{"--multiple", "--separator=\n"}
		}
		c := exec.CommandContext(ctx, exe, append([]string{"--file-selection", "--title=" + title, "--filename=" + strings.TrimRight(start, "/") + "/"}, how...)...)
		setupCmd(c)
		return dialogOutput(c, closed)
	}
	if exe, e := exec.LookPath("kdialog"); e == nil {
		how := []string{"--getexistingdirectory", start}
		if files {
			how = []string{"--multiple", "--separate-output", "--getopenfilename", start}
		}
		c := exec.CommandContext(ctx, exe, append([]string{"--title", title}, how...)...)
		setupCmd(c)
		return dialogOutput(c, closed)
	}
	return nil, fmt.Errorf("%w: %v", errNoFolderDialog, err)
}

// portalPaths is org.freedesktop.portal.FileChooser.OpenFile for one folder, or for files. None when the person closed the window.
func portalPaths(ctx context.Context, title, start string, files bool) ([]string, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("no desktop session bus: %v", err)
	}
	defer conn.Close()
	const request = "org.freedesktop.portal.Request"
	token := "zod" + randomHex(6)
	sender := strings.ReplaceAll(strings.TrimPrefix(conn.Names()[0], ":"), ".", "_")
	path := dbus.ObjectPath("/org/freedesktop/portal/desktop/request/" + sender + "/" + token)
	ch := make(chan *dbus.Signal, 8)
	conn.Signal(ch)
	listen := func(p dbus.ObjectPath) error {
		return conn.AddMatchSignal(dbus.WithMatchObjectPath(p), dbus.WithMatchInterface(request), dbus.WithMatchMember("Response"))
	}
	if err := listen(path); err != nil {
		return nil, err
	}
	opts := map[string]dbus.Variant{
		"handle_token":   dbus.MakeVariant(token),
		"directory":      dbus.MakeVariant(!files),
		"multiple":       dbus.MakeVariant(files),
		"current_folder": dbus.MakeVariant(append([]byte(start), 0)),
	}
	var handle dbus.ObjectPath
	portal := conn.Object("org.freedesktop.portal.Desktop", "/org/freedesktop/portal/desktop")
	if err := portal.CallWithContext(ctx, "org.freedesktop.portal.FileChooser.OpenFile", 0, "", title, opts).Store(&handle); err != nil {
		return nil, fmt.Errorf("the desktop portal has no file window: %v", err)
	}
	if handle != path && handle != "" { // an old portal does not honour the token: listen on the path it gave
		_ = listen(handle)
	}
	for {
		select {
		case <-ctx.Done():
			_ = conn.Object("org.freedesktop.portal.Desktop", handle).Call(request+".Close", 0)
			return nil, ctx.Err()
		case sig, ok := <-ch:
			if !ok {
				return nil, errors.New("the desktop session bus went away")
			}
			if sig.Name != request+".Response" || sig.Path != path && sig.Path != handle || len(sig.Body) < 2 {
				continue
			}
			code, _ := sig.Body[0].(uint32)
			res, _ := sig.Body[1].(map[string]dbus.Variant)
			switch code {
			case 0:
			case 1:
				return nil, nil
			default:
				return nil, errors.New("the desktop ended the window")
			}
			uris, _ := res["uris"].Value().([]string)
			if len(uris) == 0 {
				return nil, errors.New("the desktop portal answered without a path")
			}
			var paths []string
			for _, uri := range uris {
				u, err := url.Parse(uri)
				if err != nil || u.Scheme != "file" {
					return nil, fmt.Errorf("that is not on this computer (%s)", uri)
				}
				paths = append(paths, u.Path)
			}
			return paths, nil
		}
	}
}

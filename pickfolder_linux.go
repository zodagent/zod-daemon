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

// folderDialog asks the desktop portal (GNOME, KDE and the rest show their own window), and a dialog program when there is no portal.
func folderDialog(ctx context.Context, title, start string) (string, error) {
	p, err := portalFolder(ctx, title, start)
	if err == nil || ctx.Err() != nil {
		return p, err
	}
	closed := func(code int, stderr string) bool { return code == 1 && !strings.Contains(stderr, "display") }
	if exe, e := exec.LookPath("zenity"); e == nil {
		c := exec.CommandContext(ctx, exe, "--file-selection", "--directory", "--title="+title, "--filename="+strings.TrimRight(start, "/")+"/")
		setupCmd(c)
		return dialogOutput(c, closed)
	}
	if exe, e := exec.LookPath("kdialog"); e == nil {
		c := exec.CommandContext(ctx, exe, "--title", title, "--getexistingdirectory", start)
		setupCmd(c)
		return dialogOutput(c, closed)
	}
	return "", fmt.Errorf("%w: %v", errNoFolderDialog, err)
}

// portalFolder is org.freedesktop.portal.FileChooser.OpenFile for one folder. "" when the person closed the window.
func portalFolder(ctx context.Context, title, start string) (string, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return "", fmt.Errorf("no desktop session bus: %v", err)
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
		return "", err
	}
	opts := map[string]dbus.Variant{
		"handle_token":   dbus.MakeVariant(token),
		"directory":      dbus.MakeVariant(true),
		"current_folder": dbus.MakeVariant(append([]byte(start), 0)),
	}
	var handle dbus.ObjectPath
	portal := conn.Object("org.freedesktop.portal.Desktop", "/org/freedesktop/portal/desktop")
	if err := portal.CallWithContext(ctx, "org.freedesktop.portal.FileChooser.OpenFile", 0, "", title, opts).Store(&handle); err != nil {
		return "", fmt.Errorf("the desktop portal has no folder window: %v", err)
	}
	if handle != path && handle != "" { // an old portal does not honour the token: listen on the path it gave
		_ = listen(handle)
	}
	for {
		select {
		case <-ctx.Done():
			_ = conn.Object("org.freedesktop.portal.Desktop", handle).Call(request+".Close", 0)
			return "", ctx.Err()
		case sig, ok := <-ch:
			if !ok {
				return "", errors.New("the desktop session bus went away")
			}
			if sig.Name != request+".Response" || sig.Path != path && sig.Path != handle || len(sig.Body) < 2 {
				continue
			}
			code, _ := sig.Body[0].(uint32)
			res, _ := sig.Body[1].(map[string]dbus.Variant)
			switch code {
			case 0:
			case 1:
				return "", nil
			default:
				return "", errors.New("the desktop ended the folder window")
			}
			uris, _ := res["uris"].Value().([]string)
			if len(uris) == 0 {
				return "", errors.New("the desktop portal answered without a folder")
			}
			u, err := url.Parse(uris[0])
			if err != nil || u.Scheme != "file" {
				return "", fmt.Errorf("that folder is not on this computer (%s)", uris[0])
			}
			return u.Path, nil
		}
	}
}

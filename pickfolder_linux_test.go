//go:build linux

package main

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

type portalAnswer struct {
	code uint32
	uri  string
}

// fakePortal answers OpenFile as a desktop would, on a session bus of its own.
type fakePortal struct {
	conn *dbus.Conn
	next chan portalAnswer // what the person does with the next window
	opts chan map[string]dbus.Variant
}

func (f *fakePortal) OpenFile(sender dbus.Sender, _ string, _ string, opts map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
	who := strings.ReplaceAll(strings.TrimPrefix(string(sender), ":"), ".", "_")
	p := dbus.ObjectPath("/org/freedesktop/portal/desktop/request/" + who + "/" + opts["handle_token"].Value().(string))
	a := <-f.next
	f.opts <- opts
	go func() {
		time.Sleep(20 * time.Millisecond)
		_ = f.conn.Emit(p, "org.freedesktop.portal.Request.Response", a.code, map[string]dbus.Variant{"uris": dbus.MakeVariant([]string{a.uri})})
	}()
	return p, nil
}

func startPortal(t *testing.T) *fakePortal {
	t.Helper()
	exe, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("no dbus-daemon here")
	}
	c := exec.Command(exe, "--session", "--nofork", "--print-address=1")
	out, _ := c.StdoutPipe()
	if err := c.Start(); err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Skip("dbus-daemon did not start: ", err)
	}
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", strings.TrimSpace(addr))
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	f := &fakePortal{conn: conn, next: make(chan portalAnswer, 4), opts: make(chan map[string]dbus.Variant, 4)}
	if err := conn.Export(f, "/org/freedesktop/portal/desktop", "org.freedesktop.portal.FileChooser"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.RequestName("org.freedesktop.portal.Desktop", dbus.NameFlagDoNotQueue); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestPickFolderThroughTheDesktopPortal(t *testing.T) {
	f := startPortal(t)
	want := filepath.Join(t.TempDir(), "my folder é")
	if err := os.Mkdir(want, 0o755); err != nil {
		t.Fatal(err)
	}
	f.next <- portalAnswer{uri: "file://" + strings.ReplaceAll(strings.ReplaceAll(want, " ", "%20"), "é", "%C3%A9")}
	start := t.TempDir()
	got, err := pickFolder(context.Background(), "Pick", start)
	if err != nil || got != want {
		t.Fatalf("got %q, %v", got, err)
	}
	o := <-f.opts
	if o["directory"].Value() != true || string(o["current_folder"].Value().([]byte)) != start+"\x00" {
		t.Fatalf("options: %v", o)
	}
	file := filepath.Join(want, "news.md")
	_ = os.WriteFile(file, nil, 0o600)
	f.next <- portalAnswer{uri: "file://" + strings.ReplaceAll(strings.ReplaceAll(file, " ", "%20"), "é", "%C3%A9")}
	if got, err := pickFiles(context.Background(), "", start); err != nil || len(got) != 1 || got[0] != file {
		t.Fatalf("a file: %q, %v", got, err)
	}
	if o := <-f.opts; o["directory"].Value() != false || o["multiple"].Value() != true {
		t.Fatalf("file options: %v", o)
	}
	f.next <- portalAnswer{code: 1} // the person closed it
	if got, err := pickFolder(context.Background(), "", ""); got != "" || err != nil {
		t.Fatalf("closed: %q, %v", got, err)
	}
}

func TestPickFolderFallsBackToADialogProgram(t *testing.T) {
	bin, want := t.TempDir(), t.TempDir()
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent/bus")
	t.Setenv("PATH", bin)
	if _, err := pickFolder(context.Background(), "", ""); err == nil || !strings.Contains(err.Error(), "desktop session") {
		t.Fatalf("nothing to open it with: %v", err)
	}
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(bin, "zenity"), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("echo '" + want + "'")
	if got, err := pickFolder(context.Background(), "", ""); err != nil || got != want {
		t.Fatalf("got %q, %v", got, err)
	}
	write("exit 1")
	if got, err := pickFolder(context.Background(), "", ""); err != nil || got != "" {
		t.Fatalf("closed: %q, %v", got, err)
	}
	one, two := filepath.Join(want, "a b.md"), filepath.Join(want, "c.md")
	_ = os.WriteFile(one, nil, 0o600)
	_ = os.WriteFile(two, nil, 0o600)
	write("printf '%s\\n%s\\n' '" + one + "' '" + two + "'")
	if got, err := pickFiles(context.Background(), "", ""); err != nil || len(got) != 2 || got[0] != one || got[1] != two {
		t.Fatalf("files: %q, %v", got, err)
	}
	pickFolderMu.Lock()
	defer pickFolderMu.Unlock()
	if _, err := pickFolder(context.Background(), "", ""); err == nil || !strings.Contains(err.Error(), "already open") {
		t.Fatalf("a second window: %v", err)
	}
}

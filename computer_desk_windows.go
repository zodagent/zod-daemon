//go:build windows

package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Windows. WRITTEN FROM MICROSOFT'S DOCUMENTATION AND NOT YET RUN BY THE AUTHORS (no Windows machine was available): one long-lived PowerShell compiles a
// small C# helper once (user32: SetCursorPos, mouse_event, keybd_event, SendInput with KEYEVENTF_UNICODE for text, EnumWindows, SetForegroundWindow;
// System.Drawing for the screenshot; UI Automation to find a control by name) and then answers one-line commands, so a keystroke does not pay for starting
// PowerShell. The process is DPI aware, so every coordinate is a physical pixel and a screenshot is one pixel per coordinate.
// Windows has no permission dialog for any of this; programs running as administrator ignore input from a program that is not.

const winHelper = `
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Drawing
Add-Type -AssemblyName UIAutomationClient
Add-Type -AssemblyName UIAutomationTypes
Add-Type @"
using System; using System.Runtime.InteropServices; using System.Text; using System.Collections.Generic;
public class Z {
 [DllImport("user32.dll")] public static extern bool SetProcessDPIAware();
 [DllImport("user32.dll")] public static extern bool SetCursorPos(int x, int y);
 [DllImport("user32.dll")] public static extern int GetSystemMetrics(int n);
 [DllImport("user32.dll")] public static extern void mouse_event(uint f, uint dx, uint dy, int d, UIntPtr e);
 [DllImport("user32.dll")] public static extern void keybd_event(byte vk, byte scan, uint flags, UIntPtr e);
 [DllImport("user32.dll")] public static extern uint SendInput(uint n, INPUT[] i, int size);
 [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow();
 [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr h);
 [DllImport("user32.dll")] public static extern bool ShowWindow(IntPtr h, int cmd);
 [DllImport("user32.dll")] public static extern bool IsIconic(IntPtr h);
 [DllImport("user32.dll")] public static extern bool IsWindowVisible(IntPtr h);
 [DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern int GetWindowText(IntPtr h, StringBuilder s, int n);
 [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr h, out RECT r);
 [DllImport("user32.dll")] public static extern uint GetWindowThreadProcessId(IntPtr h, out uint pid);
 [DllImport("user32.dll")] public static extern bool EnumWindows(EnumProc p, IntPtr l);
 [DllImport("dwmapi.dll")] public static extern int DwmGetWindowAttribute(IntPtr h, int attr, out int v, int size);
 public delegate bool EnumProc(IntPtr h, IntPtr l);
 [StructLayout(LayoutKind.Sequential)] public struct RECT { public int L, T, R, B; }
 [StructLayout(LayoutKind.Sequential)] public struct KEYBDINPUT { public ushort vk; public ushort scan; public uint flags; public uint time; public IntPtr extra; }
 [StructLayout(LayoutKind.Sequential)] public struct MOUSEINPUT { public int dx; public int dy; public uint data; public uint flags; public uint time; public IntPtr extra; }
 [StructLayout(LayoutKind.Explicit)] public struct IU { [FieldOffset(0)] public MOUSEINPUT mi; [FieldOffset(0)] public KEYBDINPUT ki; }
 [StructLayout(LayoutKind.Sequential)] public struct INPUT { public uint type; public IU u; }
 public static void Unicode(ushort ch, bool up) {
  INPUT[] a = new INPUT[1]; a[0].type = 1; a[0].u.ki.scan = ch; a[0].u.ki.flags = 4u | (up ? 2u : 0u);
  SendInput(1, a, Marshal.SizeOf(typeof(INPUT)));
 }
 public static List<IntPtr> Wins() {
  List<IntPtr> l = new List<IntPtr>();
  EnumWindows(delegate(IntPtr h, IntPtr p) { if (IsWindowVisible(h)) l.Add(h); return true; }, IntPtr.Zero);
  return l;
 }
}
"@
[void][Z]::SetProcessDPIAware()
function Title($h) { $sb = New-Object System.Text.StringBuilder 512; [void][Z]::GetWindowText($h, $sb, 512); $sb.ToString() }
function Wins() {
  $fg = [Z]::GetForegroundWindow(); $out = @()
  foreach ($h in [Z]::Wins()) {
    $t = Title $h; if (-not $t) { continue }
    $c = 0; [void][Z]::DwmGetWindowAttribute($h, 14, [ref]$c, 4); if ($c -ne 0) { continue }   # cloaked: a hidden UWP window
    $r = New-Object Z+RECT; [void][Z]::GetWindowRect($h, [ref]$r)
    if (($r.R - $r.L) -lt 50 -or ($r.B - $r.T) -lt 30) { continue }
    $pid2 = 0; [void][Z]::GetWindowThreadProcessId($h, [ref]$pid2)
    $app = ''; try { $app = (Get-Process -Id $pid2).ProcessName } catch {}
    $out += @{ id = [string]$h.ToInt64(); app = $app; title = $t; role = 'window'; focused = ($h -eq $fg); x = $r.L; y = $r.T; w = ($r.R - $r.L); h = ($r.B - $r.T) }
  }
  ,$out
}
Write-Output 'READY'
while (($line = [Console]::In.ReadLine()) -ne $null) {
  try {
    $p = $line.Split(' ', 2); $cmd = $p[0]; $arg = if ($p.Length -gt 1) { $p[1] } else { '' }
    $v = $arg.Split(' ')
    switch ($cmd) {
      'info' { $s = @{ w = [Z]::GetSystemMetrics(0); h = [Z]::GetSystemMetrics(1) }; 'OK ' + ($s | ConvertTo-Json -Compress) }
      'move' { [void][Z]::SetCursorPos([int]$v[0], [int]$v[1]); 'OK' }
      'btn' { $f = @{ 'L1' = 2; 'L0' = 4; 'R1' = 8; 'R0' = 16; 'M1' = 32; 'M0' = 64 }[$v[0] + $v[1]]; [Z]::mouse_event([uint32]$f, 0, 0, 0, [UIntPtr]::Zero); 'OK' }
      'wheel' { if ([int]$v[1] -ne 0) { [Z]::mouse_event(0x800, 0, 0, [int](-120 * [int]$v[1]), [UIntPtr]::Zero) }; if ([int]$v[0] -ne 0) { [Z]::mouse_event(0x1000, 0, 0, [int](120 * [int]$v[0]), [UIntPtr]::Zero) }; 'OK' }
      'key' { $fl = [uint32]$v[2]; if ($v[1] -eq '0') { $fl = $fl -bor 2 }; [Z]::keybd_event([byte][int]$v[0], 0, $fl, [UIntPtr]::Zero); 'OK' }
      'text' {
        $t = [System.Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($v[0])); $d = [int]$v[1]
        foreach ($ch in $t.ToCharArray()) { if ($ch -eq [char]10 -or $ch -eq [char]13) { [Z]::keybd_event(13, 0, 0, [UIntPtr]::Zero); [Z]::keybd_event(13, 0, 2, [UIntPtr]::Zero) } else { [Z]::Unicode([uint16]$ch, $false); [Z]::Unicode([uint16]$ch, $true) }; if ($d -gt 0) { Start-Sleep -Milliseconds $d } }
        'OK'
      }
      'shot' { $w = [Z]::GetSystemMetrics(0); $h = [Z]::GetSystemMetrics(1); $b = New-Object System.Drawing.Bitmap $w, $h; $g = [System.Drawing.Graphics]::FromImage($b); $g.CopyFromScreen(0, 0, 0, 0, $b.Size); $g.Dispose(); $b.Save($arg, [System.Drawing.Imaging.ImageFormat]::Png); $b.Dispose(); 'OK' }
      'windows' { 'OK ' + (ConvertTo-Json -Compress -InputObject (Wins)) }
      'focus' {
        $h = [IntPtr][int64]$arg; if ([Z]::IsIconic($h)) { [void][Z]::ShowWindow($h, 9) }
        [Z]::keybd_event(0x12, 0, 0, [UIntPtr]::Zero); [Z]::keybd_event(0x12, 0, 2, [UIntPtr]::Zero)   # a tap of Alt lets a background program take the foreground
        [void][Z]::SetForegroundWindow($h); Start-Sleep -Milliseconds 150
        if ([Z]::GetForegroundWindow() -eq $h) { 'OK' } else { 'ERR the system did not let the window take the foreground' }
      }
      'find' {
        $q = $arg.Split("` + "`t" + `"); $h = [IntPtr][int64]$q[0]; $root = [System.Windows.Automation.AutomationElement]::FromHandle($h)
        $cond = New-Object System.Windows.Automation.PropertyCondition ([System.Windows.Automation.AutomationElement]::NameProperty), $q[1]
        $e = $root.FindFirst([System.Windows.Automation.TreeScope]::Descendants, $cond)
        if ($e -eq $null) { 'ERR no control with that name' } else { $r = $e.Current.BoundingRectangle; 'OK ' + (@{ x = [int]$r.X; y = [int]$r.Y; w = [int]$r.Width; h = [int]$r.Height } | ConvertTo-Json -Compress) }
      }
      default { 'ERR unknown command ' + $cmd }
    }
  } catch { 'ERR ' + ($_.Exception.Message -replace "[\r\n]+", ' ') }
}
`

type winDesk struct {
	mu      sync.Mutex
	cmd     *exec.Cmd
	in      *bufio.Writer
	out     *bufio.Reader
	script  string
	w, h    int
	pressed map[string]bool
}

func newDesktop() (desktop, error) { return &winDesk{}, nil }

func (d *winDesk) start() error {
	if d.cmd != nil {
		return nil
	}
	f, err := os.CreateTemp("", "zod-win-*.ps1")
	if err != nil {
		return err
	}
	// a UTF-8 file with a byte order mark, so Windows PowerShell reads it as UTF-8
	if _, err := f.WriteString("\xef\xbb\xbf" + winHelper); err != nil {
		f.Close()
		return err
	}
	f.Close()
	d.script = f.Name()
	c := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", d.script)
	stdin, err := c.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := c.StdoutPipe()
	if err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		os.Remove(d.script)
		return fmt.Errorf("cannot start PowerShell: %v", err)
	}
	d.cmd, d.in, d.out = c, bufio.NewWriter(stdin), bufio.NewReader(stdout)
	ready := make(chan error, 1)
	go func() {
		for {
			line, err := d.out.ReadString('\n')
			if err != nil {
				ready <- errors.New("PowerShell stopped while starting (is script execution blocked by policy?)")
				return
			}
			if strings.TrimSpace(line) == "READY" {
				ready <- nil
				return
			}
		}
	}()
	select {
	case err := <-ready:
		if err != nil {
			d.close()
			return err
		}
	case <-time.After(30 * time.Second):
		d.close()
		return errors.New("PowerShell did not start the input helper in 30 s")
	}
	return nil
}

// run sends one command line and returns the text after OK.
func (d *winDesk) run(ctx context.Context, line string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.start(); err != nil {
		return "", err
	}
	if _, err := d.in.WriteString(line + "\n"); err != nil {
		d.closeLocked()
		return "", err
	}
	if err := d.in.Flush(); err != nil {
		d.closeLocked()
		return "", err
	}
	type res struct {
		s   string
		err error
	}
	ch := make(chan res, 1)
	go func() {
		s, err := d.out.ReadString('\n')
		ch <- res{strings.TrimRight(s, "\r\n"), err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			d.closeLocked()
			return "", fmt.Errorf("the PowerShell helper stopped: %v", r.err)
		}
		if strings.HasPrefix(r.s, "ERR") {
			return "", errors.New(strings.TrimSpace(strings.TrimPrefix(r.s, "ERR")))
		}
		return strings.TrimSpace(strings.TrimPrefix(r.s, "OK")), nil
	case <-ctx.Done():
		d.closeLocked()
		return "", ctx.Err()
	case <-time.After(60 * time.Second):
		d.closeLocked()
		return "", errors.New("the PowerShell helper did not answer in 60 s")
	}
}

func (d *winDesk) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closeLocked()
}

func (d *winDesk) closeLocked() {
	if d.cmd != nil {
		if d.cmd.Process != nil {
			_ = d.cmd.Process.Kill()
		}
		_ = d.cmd.Wait()
		d.cmd = nil
	}
	if d.script != "" {
		os.Remove(d.script)
		d.script = ""
	}
}

func (d *winDesk) info(ctx context.Context) (screenInfo, error) {
	if d.w == 0 {
		s, err := d.run(ctx, "info")
		if err != nil {
			return screenInfo{}, err
		}
		var v struct{ W, H int }
		if err := json.Unmarshal([]byte(s), &v); err != nil || v.W == 0 {
			return screenInfo{}, fmt.Errorf("could not read the screen size from %q", s)
		}
		d.w, d.h = v.W, v.H
	}
	return screenInfo{Width: d.w, Height: d.h, PhysicalWidth: d.w, PhysicalHeight: d.h, Scale: 1, Session: "windows", Screenshot: "System.Drawing (untested)",
		Input: "user32 SendInput via PowerShell (untested); the main display only"}, nil
}

func (d *winDesk) capture(ctx context.Context) (image.Image, error) {
	f, err := os.CreateTemp("", "zod-shot-*.png")
	if err != nil {
		return nil, err
	}
	f.Close()
	defer os.Remove(f.Name())
	if _, err := d.run(ctx, "shot "+filepath.ToSlash(f.Name())); err != nil {
		return nil, err
	}
	g, err := os.Open(f.Name())
	if err != nil {
		return nil, err
	}
	defer g.Close()
	return png.Decode(g)
}

func (d *winDesk) movePointer(ctx context.Context, x, y int) error {
	_, err := d.run(ctx, fmt.Sprintf("move %d %d", x, y))
	return err
}

func (d *winDesk) button(ctx context.Context, b int, down bool) error {
	_, err := d.run(ctx, fmt.Sprintf("btn %s %d", map[int]string{1: "L", 2: "M", 3: "R"}[b], map[bool]int{true: 1, false: 0}[down]))
	return err
}

func (d *winDesk) wheel(ctx context.Context, dx, dy int) error {
	_, err := d.run(ctx, fmt.Sprintf("wheel %d %d", dx, dy))
	return err
}

func (d *winDesk) key(ctx context.Context, name string, down bool) error {
	if name == "plus" {
		if down {
			if err := d.key(ctx, "shift", true); err != nil {
				return err
			}
			return d.key(ctx, "equal", true)
		}
		if err := d.key(ctx, "equal", false); err != nil {
			return err
		}
		return d.key(ctx, "shift", false)
	}
	vk, ok := windowsVK[name]
	if !ok {
		return fmt.Errorf("no key %q on Windows", name)
	}
	ext := 0
	if extendedVK[name] {
		ext = 1
	}
	_, err := d.run(ctx, fmt.Sprintf("key %d %d %d", vk, map[bool]int{true: 1, false: 0}[down], ext))
	return err
}

func (d *winDesk) typeText(ctx context.Context, text string) (string, error) {
	// the text goes as UTF-16 code units through SendInput's Unicode mode: any character, whatever the keyboard layout
	_, err := d.run(ctx, fmt.Sprintf("text %s %d", base64.StdEncoding.EncodeToString([]byte(text)), int(typeDelay(ctx)/time.Millisecond)))
	return "", err
}

// windower: windows, focus and controls by name through user32 and UI Automation.
func (d *winDesk) windows(ctx context.Context) ([]winInfo, error) {
	s, err := d.run(ctx, "windows")
	if err != nil {
		return nil, err
	}
	var raw []struct {
		ID, App, Title, Role string
		Focused              bool
		X, Y, W, H           int
	}
	if strings.HasPrefix(s, "{") { // PowerShell writes a single window as an object, not a list
		s = "[" + s + "]"
	}
	if err := json.Unmarshal([]byte(s), &raw); err != nil {
		return nil, fmt.Errorf("could not read the window list: %v", err)
	}
	out := make([]winInfo, len(raw))
	for i, r := range raw {
		out[i] = winInfo{ID: r.ID, App: r.App, Title: r.Title, Role: r.Role, Focused: r.Focused, X: r.X, Y: r.Y, W: r.W, H: r.H}
	}
	return out, nil
}

func (d *winDesk) findElement(ctx context.Context, win winInfo, name, role string) (x, y, w, h int, err error) {
	s, err := d.run(ctx, "find "+win.ID+"\t"+strings.ReplaceAll(name, "\t", " "))
	if err != nil {
		return 0, 0, 0, 0, fmt.Errorf("no control named %q in the window %q (%v)", name, win.Title, err)
	}
	var v struct{ X, Y, W, H int }
	if err := json.Unmarshal([]byte(s), &v); err != nil || v.W <= 0 {
		return 0, 0, 0, 0, fmt.Errorf("the control %q has no box on the screen", name)
	}
	return v.X, v.Y, v.W, v.H, nil
}

func (d *winDesk) grabFocus(ctx context.Context, win winInfo) error {
	_, err := d.run(ctx, "focus "+win.ID)
	return err
}

func (d *winDesk) invoke(ctx context.Context, win winInfo, name, role string) error {
	return errNoInvoke
}

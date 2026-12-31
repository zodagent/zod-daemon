//go:build windows

package main

import (
	"context"
	"os"
	"os/exec"
	"syscall"
)

// The title and the start folder come in the environment, so nothing in them is ever read as PowerShell. The owner is a top-most window, or the dialog opens behind the browser.
const folderScript = `$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false
Add-Type -AssemblyName System.Windows.Forms
$owner = New-Object System.Windows.Forms.Form -Property @{ TopMost = $true; ShowInTaskbar = $false }
$d = New-Object System.Windows.Forms.FolderBrowserDialog
$d.Description = $env:ZOD_PICK_TITLE
$d.SelectedPath = $env:ZOD_PICK_START
if ($d.ShowDialog($owner) -eq [System.Windows.Forms.DialogResult]::OK) { [Console]::Out.Write($d.SelectedPath) }`

const filesScript = `$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false
Add-Type -AssemblyName System.Windows.Forms
$owner = New-Object System.Windows.Forms.Form -Property @{ TopMost = $true; ShowInTaskbar = $false }
$d = New-Object System.Windows.Forms.OpenFileDialog
$d.Title = $env:ZOD_PICK_TITLE
$d.InitialDirectory = $env:ZOD_PICK_START
$d.Multiselect = $true
if ($d.ShowDialog($owner) -eq [System.Windows.Forms.DialogResult]::OK) { [Console]::Out.Write($d.FileNames -join [string][char]10) }`

// pathDialog is Windows' own folder or file window, through PowerShell (nothing to install). It prints nothing when the person closes it.
func pathDialog(ctx context.Context, title, start string, files bool) ([]string, error) {
	const createNoWindow = 0x08000000
	script := folderScript
	if files {
		script = filesScript
	}
	c := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-STA", "-ExecutionPolicy", "Bypass", "-Command", script)
	c.Env = append(os.Environ(), "ZOD_PICK_TITLE="+title, "ZOD_PICK_START="+start)
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow} // no console; not HideWindow, which would hide the dialog too
	return dialogOutput(c, func(int, string) bool { return false })
}

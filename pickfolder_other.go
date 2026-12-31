//go:build !linux && !darwin && !windows

package main

import "context"

func folderDialog(context.Context, string, string) (string, error) { return "", errNoFolderDialog }

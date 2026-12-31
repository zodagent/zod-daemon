//go:build !linux && !darwin && !windows

package main

import "context"

func pathDialog(context.Context, string, string, bool) ([]string, error) {
	return nil, errNoFolderDialog
}

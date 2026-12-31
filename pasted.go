package main

import (
	"os"
	"path/filepath"
	"time"
)

// savePasted keeps a picture pasted in the Zod app as a file only this user can read, and answers with its path. It stays: the chat it was attached to shows it from there.
func savePasted(data []byte, ext string) (string, error) {
	dir := path("pasted")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	p := filepath.Join(dir, "pasted-"+time.Now().Format("20060102-150405")+"-"+randomHex(3)+ext)
	return p, writeAtomic(p, data, 0o600)
}

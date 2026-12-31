package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPastedPictureIsKept(t *testing.T) {
	t.Setenv("ZOD_DAEMON_DIR", t.TempDir())
	a, err := savePasted([]byte("one"), ".png")
	b, err2 := savePasted([]byte("two"), ".png")
	if err != nil || err2 != nil || a == b || !filepath.IsAbs(a) || filepath.Ext(a) != ".png" {
		t.Fatal(a, b, err, err2)
	}
	if got, _ := os.ReadFile(a); string(got) != "one" {
		t.Fatalf("%q", got)
	}
}

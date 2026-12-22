// Signs the daemon's release checksums so an installed daemon can check an update really comes from the owner before it replaces itself.
//
//	go run ./tools/sign keygen <private-key-file>     makes a key pair; the private key is written (0600), the public key is printed
//	go run ./tools/sign sign <private-key-file> <file>  writes <file>.sig (base64 ed25519 over the file's bytes)
//
// The private key never goes in a repository. Whoever holds it can publish updates every installed daemon will accept.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
	"strings"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: sign keygen <key-file> | sign sign <key-file> <file>")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "keygen":
		if _, err := os.Stat(os.Args[2]); err == nil {
			fmt.Fprintln(os.Stderr, "refusing to overwrite", os.Args[2])
			os.Exit(1)
		}
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		check(err)
		check(os.WriteFile(os.Args[2], []byte(base64.StdEncoding.EncodeToString(priv)+"\n"), 0o600))
		fmt.Println(base64.StdEncoding.EncodeToString(pub))
	case "sign":
		if len(os.Args) < 4 {
			fmt.Fprintln(os.Stderr, "usage: sign sign <key-file> <file>")
			os.Exit(2)
		}
		raw, err := os.ReadFile(os.Args[2])
		check(err)
		priv, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		check(err)
		data, err := os.ReadFile(os.Args[3])
		check(err)
		sig := ed25519.Sign(ed25519.PrivateKey(priv), data)
		check(os.WriteFile(os.Args[3]+".sig", []byte(base64.StdEncoding.EncodeToString(sig)+"\n"), 0o644))
		fmt.Println("signed", os.Args[3])
	default:
		fmt.Fprintln(os.Stderr, "unknown command", os.Args[1])
		os.Exit(2)
	}
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "sign:", err)
		os.Exit(1)
	}
}

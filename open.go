package main

import (
	"fmt"
	"net/url"
	"runtime"
)

// appURL is where the Zod web app lives.
const appURL = "https://zodagent.github.io/zod-pwa/"

// appLink is the web app's address with a one-time pairing code in its fragment (the part after #, which a browser never sends to any server):
// the app reads it, trades the code for access to this daemon and clears it from the address bar.
func appLink(port int, code string) string {
	v := url.Values{}
	v.Set("daemon", fmt.Sprint(port))
	v.Set("code", code)
	return appURL + "#" + v.Encode()
}

// openURL opens an address in the person's default browser, each system its own way.
func openURL(u string) bool {
	switch runtime.GOOS {
	case "darwin":
		return tryStart("open", u)
	case "windows":
		return tryStart("rundll32", "url.dll,FileProtocolHandler", u)
	}
	return tryStart("xdg-open", u)
}

// cliOpen opens the web app, already paired with this daemon.
func cliOpen(args []string) error {
	out, err := api("POST", "/api/daemon/pair-code", nil)
	if err != nil {
		return err
	}
	link := appLink(loadStatePort(), fmt.Sprint(out["code"]))
	if has(args, "--print") || !openURL(link) {
		fmt.Println("Open this address in your browser (the code works once, for five minutes):")
		fmt.Println(link)
		return nil
	}
	fmt.Println("Opened the Zod web app, paired with this daemon.")
	return nil
}

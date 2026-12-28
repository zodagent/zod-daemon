package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zodagent/zod-daemon/modelpack"
)

// The blind controller's model pack (a JSON data file, specification MODEL_PACK.md in github.com/zodagent/zod-blind-controller). The daemon downloads it, checks it,
// keeps it in its own folder and re-checks it every time it is loaded. It is SHADOW-ONLY, whatever the pack says: nothing in the daemon lets it act, running it makes
// no network call, and nothing it sees is logged or sent. The code is in the modelpack package; this file is the command line, the config switch and the optional
// background check.

const modelUpdateEvery = 24 * time.Hour // the background check looks at most this often

// modelDir is where the pack and the record of the last attempt are kept: a folder of the daemon's own.
func modelDir() string { return path("models") }

// modelSource is the folder the model is downloaded from: ZOD_DAEMON_MODEL_URL, then config.json, then the model repository on GitHub (private until its owner
// publishes it: until then a download answers 404 and says so).
func modelSource(c Config) string {
	if v := strings.TrimSpace(os.Getenv("ZOD_DAEMON_MODEL_URL")); v != "" {
		return v
	}
	if c.ModelURL != "" {
		return c.ModelURL
	}
	return modelpack.DefaultBase
}

// modelAutoOn says whether the daemon fetches and updates the model by itself: ZOD_DAEMON_MODEL_AUTOUPDATE, then config.json, then OFF (never by default, whether the
// daemon is on this computer or beyond it).
func modelAutoOn() bool {
	if v, ok := envBool("ZOD_DAEMON_MODEL_AUTOUPDATE"); ok {
		return v
	}
	if c := loadConfig(); c.ModelAutoUpdate != nil {
		return *c.ModelAutoUpdate
	}
	return false
}

func newModelManager() *modelpack.Manager {
	return &modelpack.Manager{Dir: modelDir(), Base: modelSource(loadConfig()), UserAgent: "zod-daemon/" + Version}
}

func cliModel(a []string) error { return runModel(os.Stdout, a) }

func runModel(out io.Writer, a []string) error {
	sub := "status"
	if len(a) > 0 {
		sub, a = a[0], a[1:]
	}
	m := newModelManager()
	switch sub {
	case "status":
		return modelStatus(out, m, has(a, "--json"))
	case "install":
		return modelInstall(out, m)
	case "remove":
		had, err := m.Remove()
		if err != nil {
			return err
		}
		if had {
			fmt.Fprintln(out, "removed the model pack")
		} else {
			fmt.Fprintln(out, "no model pack was installed")
		}
		return nil
	case "auto":
		return modelAuto(out, a)
	}
	return fmt.Errorf("usage: zod-daemon model status [--json] | install | remove | auto [on|off]")
}

// what each step of an install is, in words a person can use
var modelSteps = map[string]string{
	"download":  "the download: getting the files",
	"manifest":  "the manifest: reading the list of models",
	"verify":    "verify: checking the file against the manifest's SHA-256",
	"validate":  "validate: checking the pack's shape, weights and protocol",
	"self-test": "self-test: running the pack's test vectors through this program's own forward pass",
	"install":   "install: writing the file to disk",
}

func modelInstall(out io.Writer, m *modelpack.Manager) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := m.Install(ctx, func(s string) { fmt.Fprintln(out, s) })
	if err != nil {
		step, msg := "install", err.Error()
		var se *modelpack.StepError
		if errors.As(err, &se) {
			step, msg = se.Step, se.Msg
		}
		kept := "Nothing was installed."
		if p, _ := m.Load(); p != nil {
			kept = fmt.Sprintf("Nothing was changed: %s %s is still installed.", p.Name, p.Version)
		}
		return fmt.Errorf("the model was not installed. It failed at the %s step (%s): %s\n%s", step, modelSteps[step], modelpack.Clean(msg, 600), kept)
	}
	if res.Changed {
		fmt.Fprintf(out, "Installed %s %s (%s). It is shadow only: the daemon keeps and checks it and never lets it act.\n", res.Installed.Name, res.Installed.Version, m.PackPath())
	} else {
		fmt.Fprintf(out, "%s %s is installed and up to date (%s).\n", res.Installed.Name, res.Installed.Version, m.PackPath())
	}
	return nil
}

func modelAuto(out io.Writer, a []string) error {
	if len(a) == 0 {
		how := "default"
		if loadConfig().ModelAutoUpdate != nil {
			how = "set"
		}
		fmt.Fprintf(out, "model auto-update %s (%s). Change: zod-daemon model auto on|off  (ZOD_DAEMON_MODEL_AUTOUPDATE overrides it)\n", onOff(modelAutoOn()), how)
		return nil
	}
	if len(a) != 1 || (a[0] != "on" && a[0] != "off") {
		return fmt.Errorf("usage: zod-daemon model auto [on|off]")
	}
	cfg := loadConfig()
	v := a[0] == "on"
	cfg.ModelAutoUpdate = &v
	if err := saveConfig(cfg); err != nil {
		return err
	}
	fmt.Fprintln(out, "model auto-update is now", a[0])
	if v {
		fmt.Fprintf(out, "A running daemon will, a few minutes after it starts and then at most once a day, look at %s and install the latest model pack if it is new. Nothing else is downloaded or sent, and the model is never run on anything.\n", modelSource(cfg))
	}
	return nil
}

func onOff(v bool) string { return map[bool]string{true: "on", false: "off"}[v] }

// natural orders gate names G1, G2, ... G10 by their number.
func natural(keys []string) {
	num := func(s string) (int, bool) {
		n, err := strconv.Atoi(strings.TrimLeft(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"))
		return n, err == nil
	}
	sort.Slice(keys, func(i, j int) bool {
		a, okA := num(keys[i])
		b, okB := num(keys[j])
		if okA && okB && a != b {
			return a < b
		}
		return keys[i] < keys[j]
	})
}

func gatesLine(g map[string]string) string {
	keys := make([]string, 0, len(g))
	for k := range g {
		keys = append(keys, k)
	}
	natural(keys)
	var parts []string
	for i, k := range keys {
		if i == 24 {
			parts = append(parts, fmt.Sprintf("... (%d more)", len(keys)-i))
			break
		}
		parts = append(parts, modelpack.Clean(k, 12)+" "+modelpack.Clean(g[k], 20))
	}
	return strings.Join(parts, ", ")
}

func short(s string) string {
	if len(s) > 16 {
		return s[:16] + "…"
	}
	return s
}

func modelStatus(out io.Writer, m *modelpack.Manager, asJSON bool) error {
	st := m.Status()
	auto := modelAutoOn()
	if asJSON {
		v := map[string]any{"installed": st.Installed, "problem": st.Problem, "source": st.Source, "path": st.Path, "autoUpdate": auto, "shadowOnly": true}
		if st.LastFailure != nil {
			v["lastFailure"] = st.LastFailure
		}
		if !st.NextTry.IsZero() {
			v["nextTry"] = st.NextTry
		}
		if !st.LastSuccess.IsZero() {
			v["lastSuccess"] = st.LastSuccess
		}
		b, _ := json.Marshal(v)
		fmt.Fprintln(out, string(b))
		return nil
	}
	switch p := st.Installed; {
	case p != nil:
		fmt.Fprintf(out, "model     %s %s is installed, and checks out: %d of %d test vectors give the reference's answers\n", p.Name, p.Version, p.Vectors, p.Vectors)
		fmt.Fprintf(out, "mode      shadow only. The daemon keeps and checks it; nothing runs it yet, and nothing it says would be acted on. (The pack declares: %s.)\n", modelpack.Clean(p.DeclaredMode, 20))
		fmt.Fprintf(out, "shape     %d inputs (%s), %d hidden, %d outputs; %d trained weights\n", p.Inputs, p.Sense, p.Hidden, p.Outputs, p.Trainable)
		if len(p.Gates) > 0 {
			fmt.Fprintf(out, "gates     %s\n", gatesLine(p.Gates))
		}
		fmt.Fprintf(out, "file      %s (%d bytes, SHA-256 %s)\n", st.Path, p.Size, short(p.FileSHA256))
	case st.Problem != "":
		fmt.Fprintf(out, "model     %s\n          Fix it with: zod-daemon model install\n", modelpack.Clean(st.Problem, 600))
	default:
		fmt.Fprintln(out, "model     none installed. Install it: zod-daemon model install")
	}
	fmt.Fprintf(out, "source    %s\n", modelpack.Clean(st.Source, 200))
	if f := st.LastFailure; f != nil {
		hold := ""
		if !st.NextTry.IsZero() {
			hold = ", and automatic tries wait until " + st.NextTry.Local().Format("15:04")
		}
		fmt.Fprintf(out, "last try  failed at the %s step on %s%s: %s\n", modelpack.Clean(f.Step, 20), f.At.Local().Format("2006-01-02 15:04"), hold, modelpack.Clean(f.Message, 300))
	} else if !st.LastSuccess.IsZero() {
		fmt.Fprintf(out, "last try  worked, %s\n", st.LastSuccess.Local().Format("2006-01-02 15:04"))
	}
	fmt.Fprintf(out, "auto      %s (zod-daemon model auto on|off)\n", onOff(auto))
	return nil
}

// modelOnce is one look of the background check: nothing unless the person switched it on, the daemon is not paused, the last success is over a day old and the last
// failure over half an hour. It returns what to log ("" for nothing to say).
func (d *Daemon) modelOnce() string {
	if !modelAutoOn() || d.paused.Load() {
		return ""
	}
	m := newModelManager()
	if last := m.LastSuccess(); !last.IsZero() && time.Since(last) < modelUpdateEvery {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := m.Ensure(ctx, nil)
	var held *modelpack.Throttled
	switch {
	case errors.As(err, &held):
		return ""
	case err != nil:
		step, msg := "install", err.Error()
		var se *modelpack.StepError
		if errors.As(err, &se) {
			step, msg = se.Step, se.Msg
		}
		return "model: update failed at the " + step + " step: " + modelpack.Clean(msg, 300) + " (the installed model, if any, was left as it was; the next try is in half an hour)"
	case res.Changed:
		return "model: installed " + res.Installed.Name + " " + res.Installed.Version + " (shadow only)"
	}
	return ""
}

// modelLoop is the optional background check: a few minutes after the daemon starts and then every quarter of an hour it asks modelOnce, which does nothing unless
// the person switched model auto-update on. It only ever downloads the pack; it does not run it.
func (d *Daemon) modelLoop(stop <-chan struct{}) {
	wait := 5 * time.Minute
	for {
		select {
		case <-stop:
			return
		case <-time.After(wait):
		}
		wait = 15 * time.Minute
		if msg := d.modelOnce(); msg != "" {
			d.logf("%s", msg)
		}
	}
}

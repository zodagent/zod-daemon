package modelpack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	// DefaultBase is where the model repository publishes (the folder that holds manifest.json). The repository is private until its owner makes it public:
	// until then every download from here answers 404, and says so.
	DefaultBase = "https://raw.githubusercontent.com/zodagent/zod-blind-controller/main/model/"
	// ManifestName is the model a manifest must be for.
	ManifestName = "blind-controller"
	// MaxManifestBytes: a manifest larger than this is refused.
	MaxManifestBytes = 100_000
	// RetryAfter: after a failed attempt, no automatic new attempt for half an hour (GitHub is not to be hammered).
	RetryAfter = 30 * time.Minute

	manifestFormat = "zod-model-manifest/1"
	packFileName   = "blind-controller.pack.json"
	stateFileName  = "blind-controller.state.json"
	requestTimeout = 15 * time.Second
	maxRedirects   = 5
)

var (
	packPathRe = regexp.MustCompile(`^packs/[a-z0-9.-]+\.pack\.json$`)
	sha256Re   = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Manager downloads, checks, keeps and loads the model pack. It never throws away what is installed unless asked: a failed update leaves the stored pack as it was.
type Manager struct {
	// Dir is where the pack and its small state file are kept; it is created when the first pack is written.
	Dir string
	// Base is the address of the folder that holds manifest.json (DefaultBase when empty). It must be https, or http for this computer only (tests, a local mirror).
	Base string
	// Client is the HTTP client (nil: one with a 15-second timeout). Redirects are limited to the same host over an allowed scheme whatever the client says.
	Client *http.Client
	// UserAgent is sent with each request; nothing else about the person or the machine is.
	UserAgent string
	// Now is the clock (nil: time.Now); tests move it to check the retry throttle.
	Now func() time.Time

	mu sync.Mutex // one install at a time in this process
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Manager) packPath() string  { return filepath.Join(m.Dir, packFileName) }
func (m *Manager) statePath() string { return filepath.Join(m.Dir, stateFileName) }

// PackPath is the file the installed pack is kept in.
func (m *Manager) PackPath() string { return m.packPath() }

// Source is the address the model is downloaded from.
func (m *Manager) Source() string {
	if m.Base == "" {
		return DefaultBase
	}
	return m.Base
}

func loopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func schemeAllowed(u *url.URL) bool {
	return u.Scheme == "https" || (u.Scheme == "http" && loopbackHost(u.Hostname()))
}

// base is the validated folder address, with a trailing slash.
func (m *Manager) base() (*url.URL, *StepError) {
	u, err := url.Parse(m.Source())
	switch {
	case err != nil || u.Host == "":
		return nil, stepf("download", "the model address %q is not a web address", m.Source())
	case u.User != nil || u.RawQuery != "" || u.Fragment != "":
		return nil, stepf("download", "the model address must be a plain folder address (no login, query or fragment)")
	case !schemeAllowed(u):
		return nil, stepf("download", "the model address must start with https:// (plain http is allowed for this computer only)")
	}
	if !strings.HasSuffix(u.Path, "/") {
		u.Path += "/"
	}
	return u, nil
}

func (m *Manager) client() *http.Client {
	c := &http.Client{Timeout: requestTimeout}
	if m.Client != nil {
		cp := *m.Client
		c = &cp
	}
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		switch {
		case len(via) >= maxRedirects:
			return errors.New("too many redirects")
		case !schemeAllowed(req.URL):
			return fmt.Errorf("redirected to %s, which is not allowed", req.URL.Host)
		case req.URL.Host != via[0].URL.Host:
			return fmt.Errorf("redirected to another host (%s)", req.URL.Host)
		}
		return nil
	}
	return c
}

// get fetches one file, refusing it above max bytes (checked from the announced length and again while reading, so a server cannot talk past it).
func (m *Manager) get(ctx context.Context, u string, max int64) ([]byte, *StepError) {
	host := u
	if pu, err := url.Parse(u); err == nil {
		host = pu.Host
	}
	name := u[strings.LastIndex(u, "/")+1:]
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, stepf("download", "bad address %q", u)
	}
	req.Header.Set("User-Agent", m.userAgent())
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := m.client().Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // without the address, which is said once already
		}
		return nil, stepf("download", "could not reach %s: %v", host, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		hint := ""
		if resp.StatusCode == http.StatusNotFound {
			hint = " (the repository may not be public yet)"
		}
		return nil, stepf("download", "%s answered %d for %s%s", host, resp.StatusCode, name, hint)
	}
	if resp.ContentLength > max {
		return nil, stepf("download", "%s is larger than %d bytes", name, max)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, stepf("download", "the download of %s from %s broke off: %v", name, host, err)
	}
	if int64(len(body)) > max {
		return nil, stepf("download", "%s is larger than %d bytes", name, max)
	}
	return body, nil
}

func (m *Manager) userAgent() string {
	if m.UserAgent != "" {
		return m.UserAgent
	}
	return "zod-daemon"
}

type manifestEntry struct{ File, SHA256 string }

// parseManifest finds the latest pack in a manifest and refuses anything else: another format or model, a version that is not x.y.z, a file path that is not
// exactly packs/<name>.pack.json (so no "../", no other host, no query), a hash that is not 64 lowercase hex characters.
func parseManifest(data []byte) (latest string, e manifestEntry, err *StepError) {
	fail := func(why string) (string, manifestEntry, *StepError) {
		return "", manifestEntry{}, stepf("manifest", "the manifest does not list a usable model (%s)", why)
	}
	var root any
	if json.Unmarshal(data, &root) != nil {
		return fail("it is not JSON")
	}
	m := asObj(root)
	if f, _ := m["format"].(string); f != manifestFormat {
		return fail("its format is not " + manifestFormat)
	}
	if n, _ := m["name"].(string); n != ManifestName {
		return fail("it is for another model")
	}
	latest, _ = m["latest"].(string)
	if !versionRe.MatchString(latest) {
		return fail("its latest version is not x.y.z")
	}
	en, ok := asObj(m["packs"])[latest].(object)
	if !ok {
		return fail("it has no entry for its latest version")
	}
	e.File, _ = en["file"].(string)
	e.SHA256, _ = en["sha256"].(string)
	if !packPathRe.MatchString(e.File) {
		return fail("its file path is not packs/<name>.pack.json")
	}
	if !sha256Re.MatchString(e.SHA256) {
		return fail("its sha256 is not 64 hex characters")
	}
	return latest, e, nil
}

// ── what is kept ─────────────────────────────────────────────────────────────────

// Summary is what is known about a pack that passed every check; nothing in it is a weight or an observation.
type Summary struct {
	Name, Version, Sense string
	DeclaredMode         string // what the pack says about itself
	Mode                 string // what the daemon does with it: always ShadowOnly
	Inputs, Hidden       int
	Outputs, Weights     int
	Trainable, Vectors   int
	Gates                map[string]string
	Note                 string
	WeightsSHA256        string
	ProtocolHash         string
	FileSHA256           string
	Size                 int
}

// Summarize describes a pack.
func Summarize(p *Pack) Summary {
	return Summary{
		Name: p.Name, Version: p.Version, Sense: p.Sense, DeclaredMode: p.Declared.Mode, Mode: p.Mode(),
		Inputs: p.Shape.Inputs, Hidden: p.Shape.Hidden, Outputs: p.Shape.Outputs, Weights: len(p.Weights), Trainable: p.Trainable, Vectors: len(p.Conformance),
		Gates: p.Declared.Gates, Note: p.Declared.Note, WeightsSHA256: p.WeightsSHA256, ProtocolHash: p.ProtocolHash, FileSHA256: p.FileSHA256, Size: p.Size,
	}
}

// Failure is the last attempt that did not work.
type Failure struct {
	Step    string    `json:"step"`
	Message string    `json:"message"`
	At      time.Time `json:"at"`
}

type state struct {
	LastFailure *Failure  `json:"lastFailure,omitempty"`
	NextTry     time.Time `json:"nextTry,omitempty"`
	LastSuccess time.Time `json:"lastSuccess,omitempty"`
}

func (m *Manager) readState() state {
	var s state
	if m.Dir == "" {
		return s
	}
	if b, err := os.ReadFile(m.statePath()); err == nil && len(b) < 1<<16 {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func (m *Manager) writeState(s state) {
	if m.Dir == "" { // no folder is set: write nothing, and above all nothing into the working directory
		return
	}
	if b, err := json.Marshal(s); err == nil {
		_ = writeAtomic(m.statePath(), b) // advisory: failing to remember a failure only means a retry may come sooner
	}
}

// writeAtomic writes next to the target and renames over it: a reader sees the old file or the new one, never half of either, and a failure leaves no stray file.
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".blind-controller-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	return nil
}

// Load reads what is installed and runs every check on it again (validation and the conformance vectors): a stored file can be damaged or edited. It returns
// (nil, nil) when nothing is installed and a *StepError when what is stored is not usable.
func (m *Manager) Load() (*Pack, error) {
	if m.Dir == "" {
		return nil, stepf("install", "no folder is set to keep the model in")
	}
	f, err := os.Open(m.packPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, stepf("install", "cannot read the installed model: %v", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxPackBytes+1))
	if err != nil {
		return nil, stepf("install", "cannot read the installed model: %v", err)
	}
	return Open(data)
}

// Status is what a person asks first: what is installed, whether it still checks out, and how the last attempt to fetch one went.
type Status struct {
	Installed   *Summary
	Problem     string    // why what is stored is not used ("" when it is fine or nothing is stored)
	LastFailure *Failure  // the last download or install that failed, until one succeeds
	NextTry     time.Time // no automatic attempt before this (zero: none is held back)
	LastSuccess time.Time
	Source      string
	Path        string
}

// Status looks at the installed pack (checking it again) and at the saved record of the last attempt. It makes no network call.
func (m *Manager) Status() Status {
	st := Status{Source: m.Source(), Path: m.packPath()}
	p, err := m.Load()
	switch {
	case err != nil:
		st.Problem = "the installed model is not usable and was ignored: " + err.Error()
	case p != nil:
		s := Summarize(p)
		st.Installed = &s
	}
	rec := m.readState()
	st.LastFailure, st.LastSuccess = rec.LastFailure, rec.LastSuccess
	if m.now().Before(rec.NextTry) {
		st.NextTry = rec.NextTry
	}
	return st
}

// LastSuccess is when an install last worked (or found the stored pack already current); the zero time when it never has.
func (m *Manager) LastSuccess() time.Time { return m.readState().LastSuccess }

// Remove deletes the installed pack and the record of the last attempt. It reports whether a pack was there.
func (m *Manager) Remove() (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, statErr := os.Stat(m.packPath())
	had := statErr == nil
	for _, p := range []string{m.packPath(), m.statePath()} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return had, err
		}
	}
	if left, _ := filepath.Glob(filepath.Join(m.Dir, ".blind-controller-*.tmp")); len(left) > 0 {
		for _, p := range left {
			_ = os.Remove(p)
		}
	}
	return had, nil
}

// ── install ──────────────────────────────────────────────────────────────────────

// Result is what an install did.
type Result struct {
	Installed Summary
	Changed   bool   // false: the stored pack already was this one, and nothing was written
	Latest    string // the version the manifest names
}

// Throttled says an automatic attempt was held back: the last one failed, and the next is not due yet.
type Throttled struct{ Until time.Time }

func (t *Throttled) Error() string {
	return "the last attempt failed; the next automatic try is after " + t.Until.Local().Format("15:04")
}

// Install fetches the manifest, takes its latest pack, and installs that pack only when every step passes: the download is within its size limit, its SHA-256 is the
// manifest's (step "verify"), it validates (step "validate") and its conformance vectors pass through this program's own forward pass (step "self-test"). The file is
// then written beside the old one and renamed over it. A failure at any step leaves what was installed exactly as it was, is remembered, and holds automatic retries
// back for half an hour; a person who asks again is never held back. say, if not nil, is told each step in plain words.
func (m *Manager) Install(ctx context.Context, say func(string)) (Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if say == nil {
		say = func(string) {}
	}
	res, err := m.install(ctx, say)
	if err != nil {
		step, msg := "install", err.Error()
		var se *StepError
		if errors.As(err, &se) {
			step, msg = se.Step, se.Msg
		}
		now := m.now()
		m.writeState(state{LastFailure: &Failure{step, msg, now}, NextTry: now.Add(RetryAfter), LastSuccess: m.readState().LastSuccess})
		return res, err
	}
	m.writeState(state{LastSuccess: m.now()})
	return res, nil
}

// Ensure is Install for something that runs by itself (a background check): it does nothing, and makes no network call, while the last failure is less than
// RetryAfter old, and returns *Throttled then.
func (m *Manager) Ensure(ctx context.Context, say func(string)) (Result, error) {
	if next := m.readState().NextTry; m.now().Before(next) {
		return Result{}, &Throttled{next}
	}
	return m.Install(ctx, say)
}

func (m *Manager) install(ctx context.Context, say func(string)) (Result, error) {
	if m.Dir == "" {
		return Result{}, stepf("install", "no folder is set to keep the model in")
	}
	base, serr := m.base()
	if serr != nil {
		return Result{}, serr
	}
	manifestURL := base.String() + "manifest.json"
	say("Fetching the manifest from " + manifestURL + " ...")
	mb, serr := m.get(ctx, manifestURL, MaxManifestBytes)
	if serr != nil {
		return Result{}, serr
	}
	latest, entry, serr := parseManifest(mb)
	if serr != nil {
		return Result{}, serr
	}
	say("The latest model is " + latest + ".")

	installed, _ := m.Load() // nil when nothing is installed, or what is stored is not usable (then it is replaced)
	if installed != nil && installed.FileSHA256 == entry.SHA256 {
		say("The installed pack is the one the manifest lists: nothing to download.")
		return Result{Installed: Summarize(installed), Latest: latest}, nil
	}

	packURL := base.String() + entry.File // entry.File matched packs/<name>.pack.json: it cannot leave the folder or the host
	say("Downloading " + entry.File + " ...")
	pb, serr := m.get(ctx, packURL, MaxPackBytes)
	if serr != nil {
		return Result{}, serr
	}
	say(fmt.Sprintf("Checking the %d bytes against the manifest's SHA-256 ...", len(pb)))
	if got := SHA256Hex(pb); got != entry.SHA256 {
		return Result{}, stepf("verify", "the downloaded file is not the one the manifest lists (its SHA-256 differs)")
	}
	say("Validating the pack (shape, weights, protocol) ...")
	p, problems := Parse(pb)
	if len(problems) > 0 {
		return Result{}, &StepError{"validate", strings.Join(problems, "; ")}
	}
	if p.Name != ManifestName || p.Version != latest {
		return Result{}, stepf("verify", "the manifest lists %s %s but the file is %s %s", ManifestName, latest, show(p.Name), show(p.Version))
	}
	say(fmt.Sprintf("Self-test: %d conformance vectors through this program's own forward pass ...", len(p.Conformance)))
	if serr := p.selfTestError(); serr != nil {
		return Result{}, serr
	}
	p.FileSHA256, p.Size = SHA256Hex(pb), len(pb)

	if installed != nil && installed.Version == p.Version && installed.WeightsSHA256 == p.WeightsSHA256 {
		say("It is the same version and the same weights as the installed pack: nothing written.")
		return Result{Installed: Summarize(installed), Latest: latest}, nil
	}
	say("Installing ...")
	if err := writeAtomic(m.packPath(), pb); err != nil {
		return Result{}, stepf("install", "cannot write %s: %v", m.packPath(), err)
	}
	return Result{Installed: Summarize(p), Changed: true, Latest: latest}, nil
}

// Clean makes text that came from a pack or a server safe to print: control characters (escape sequences, newlines) become spaces, and it is cut to max characters.
func Clean(s string, max int) string {
	r := []rune(s)
	if len(r) > max {
		r = append(r[:max], '…')
	}
	for i, c := range r {
		if unicode.IsControl(c) || c == ' ' || c == ' ' {
			r[i] = ' '
		}
	}
	return strings.TrimSpace(string(r))
}

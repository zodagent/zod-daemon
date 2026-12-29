// Package modelpack is the daemon's side of the blind controller's model pack: a JSON data file (a shape, 1,100 numbers, what the inputs and outputs mean, and test
// vectors) that this program downloads, checks, keeps and can run. Specification: MODEL_PACK.md in github.com/zodagent/zod-blind-controller; this is a port of that
// repository's reference implementation (src/client/runtime/micro/blind/pack.js, controller.js and net.js), and the same shipped pack must pass both.
//
// A pack is data, never code. Whatever it says about itself, this package treats it as SHADOW-ONLY: it can compute a proposed order and nothing in here (or anywhere
// else in the daemon) acts on it. Running a pack makes no network call and nothing it sees is logged.
package modelpack

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strings"
)

const (
	// PackFormat is the only pack format this version reads.
	PackFormat = "zod-model-pack/1"
	// MaxPackBytes: a pack larger than this is refused before it is parsed.
	MaxPackBytes = 2_000_000
	// MaxWeights, MaxHidden and MaxVectors bound what a pack may ask the runtime to hold.
	MaxWeights = 100_000
	MaxHidden  = 512
	MaxVectors = 64
	// weightLimit: a weight larger than this is not a trained weight.
	weightLimit = 1000
	// Tolerance is the conformance tolerance on every logit. The same IEEE double arithmetic in the same order gives the same bits, so this absorbs nothing but a
	// different, equivalent order of summation.
	Tolerance = 1e-9
	// ShadowOnly is what this program does with every pack: it may propose, nothing acts.
	ShadowOnly = "shadow-only"
)

var (
	nameRe    = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)
	versionRe = regexp.MustCompile(`^\d{1,4}\.\d{1,4}\.\d{1,4}$`)
)

// Legal says which orders the harness allows right now: the operations, for each operation the target slots, and the free agents.
type Legal struct {
	Ops     [numOps]bool
	Targets [numOps][slots]bool
	Agents  [agents]bool
}

// Order is a proposal: an operation (an index into Ops), the objective slot it is aimed at and the helper agent it needs (0 when the operation takes none).
// It is data. Nothing here carries it out.
type Order struct{ Op, Target, Agent int }

// Vector is one conformance test: an observation and exactly what the network must give for it.
type Vector struct {
	Observation []float64
	Legal       Legal
	Logits      []float64
	Order       Order
}

// Shape is the network's size.
type Shape struct {
	Inputs, Hidden, Outputs int
	Stateless               bool
}

// Declaration is what the pack says about itself: information, not permission.
type Declaration struct {
	Mode     string // "shadow-only" or "promoted", as the pack declares it
	Promoted bool
	Gates    map[string]string
	Note     string
}

// Pack is a pack that passed every structural check (Parse) and, when it came from Open, the conformance vectors too.
type Pack struct {
	Format, Name, Version, Description string
	Declared                           Declaration
	Sense, ProtocolHash                string
	Shape                              Shape
	Trainable                          int
	Weights                            []float64 // every weight stored (inputs·hidden + hidden·hidden + hidden + hidden·outputs + outputs)
	WeightsSHA256                      string
	Conformance                        []Vector
	// FileSHA256 and Size describe the bytes this pack was read from (set by Open).
	FileSHA256 string
	Size       int
}

// Mode is what this program does with the pack: ShadowOnly, always. A pack that declares itself "promoted" is information about the pack, not permission for
// the daemon: "status.mode = promoted" changes nothing here, and there is no setting that makes a pack act.
func (*Pack) Mode() string { return ShadowOnly }

// StepError says which step of installing a pack failed: "download", "manifest", "verify", "validate", "self-test" or "install".
type StepError struct{ Step, Msg string }

func (e *StepError) Error() string { return e.Step + ": " + e.Msg }

func stepf(step, format string, a ...any) *StepError {
	return &StepError{step, fmt.Sprintf(format, a...)}
}

// show renders a value from a pack for a message: as JSON, cut short, so that a hostile pack cannot fill a terminal or smuggle control characters into one.
func show(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "?"
	}
	s := string(b)
	if r := []rune(s); len(r) > 60 {
		s = string(r[:60]) + "..."
	}
	return s
}

// ── hashes ───────────────────────────────────────────────────────────────────────

// fixed6 writes a weight the way JavaScript's toFixed(6) does, with "-0.000000" written "0.000000": six decimals, the exact value of the double rounded half away
// from zero. That equals strconv.FormatFloat(w, 'f', 6, 64) except where the double is exactly halfway between two six-decimal numbers (0.0078125 is
// "0.007813" in JavaScript and "0.007812" from FormatFloat, which rounds half to even), so the exact rounding is done here: the pack's hash was made by
// JavaScript. The shipped weights are already rounded to six decimals, where the two never differ.
func fixed6(w float64) string {
	x := new(big.Rat)
	if x.SetFloat64(math.Abs(w)) == nil {
		return "NaN"
	}
	x.Mul(x, big.NewRat(1_000_000, 1))
	x.Add(x, big.NewRat(1, 2))
	n := new(big.Int).Quo(x.Num(), x.Denom()) // x >= 0: truncation is the floor
	d := n.String()
	if len(d) < 7 {
		d = strings.Repeat("0", 7-len(d)) + d
	}
	s := d[:len(d)-6] + "." + d[len(d)-6:]
	if w < 0 && n.Sign() != 0 {
		s = "-" + s
	}
	return s
}

// CanonicalWeights is the weights as text: six decimals each, joined by commas, no spaces. The same bytes in any language.
func CanonicalWeights(w []float64) string {
	var b strings.Builder
	for i, v := range w {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(fixed6(v))
	}
	return b.String()
}

// WeightsSHA256 is what a pack's integrity.sha256 is the hash of.
func WeightsSHA256(w []float64) string {
	sum := sha256.Sum256([]byte(CanonicalWeights(w)))
	return hex.EncodeToString(sum[:])
}

// SHA256Hex is the SHA-256 of bytes as 64 lowercase hex characters.
func SHA256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ── validation ───────────────────────────────────────────────────────────────────

type object = map[string]any

// asObj is x as an object, or a nil object (which reads as empty): a hostile pack must not make a type assertion panic.
func asObj(x any) object {
	o, _ := x.(object)
	return o
}

func finite(x any) (float64, bool) {
	f, ok := x.(float64)
	return f, ok && !math.IsNaN(f) && !math.IsInf(f, 0)
}

func integer(x any) (int, bool) {
	f, ok := finite(x)
	if !ok || f != math.Trunc(f) || math.Abs(f) > 1<<31 {
		return 0, false
	}
	return int(f), true
}

func boolList(x any, n int) ([]bool, bool) {
	l, ok := x.([]any)
	if !ok || len(l) != n {
		return nil, false
	}
	out := make([]bool, n)
	for i, v := range l {
		if out[i], ok = v.(bool); !ok {
			return nil, false
		}
	}
	return out, true
}

func numberList(x any, n int) ([]float64, bool) {
	l, ok := x.([]any)
	if !ok || (n >= 0 && len(l) != n) {
		return nil, false
	}
	out := make([]float64, len(l))
	for i, v := range l {
		if out[i], ok = finite(v); !ok {
			return nil, false
		}
	}
	return out, true
}

// Parse reads and checks everything that can be checked about a pack without running it (section 4 of the specification): that it is a JSON object of the right
// format, name and version, a status that agrees with itself, a shape that fits the protocol, exactly the right number of finite, bounded weights, the protocol hash against
// THIS program's protocol, the weights against their hash, and well-formed conformance vectors. It returns the pack, or the list of problems (never both) and never panics.
func Parse(data []byte) (*Pack, []string) {
	if len(data) > MaxPackBytes {
		return nil, []string{fmt.Sprintf("the file is larger than %d bytes", MaxPackBytes)}
	}
	var root any
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, []string{"the file is not valid JSON: " + err.Error()}
	}
	top, ok := root.(object)
	if !ok {
		return nil, []string{"the pack is not an object"}
	}
	var problems []string
	bad := func(format string, a ...any) { problems = append(problems, fmt.Sprintf(format, a...)) }
	p := &Pack{}
	checkMeta(top, p, bad)
	checkShape(top, p, bad, func() int { return len(problems) })
	if len(problems) == 0 {
		if h, _ := asObj(top["protocol"])["hash"].(string); h != ProtocolHash(p.Sense) {
			bad("this program reads different inputs or outputs than the pack was trained on (protocol hash differs)")
		}
		p.ProtocolHash = ProtocolHash(p.Sense)
		if h, _ := asObj(top["integrity"])["sha256"].(string); h != WeightsSHA256(p.Weights) {
			bad("the weights do not match their hash")
		}
		p.WeightsSHA256 = WeightsSHA256(p.Weights)
	}
	checkVectors(top, p, bad)
	if len(problems) > 0 {
		return nil, problems
	}
	return p, nil
}

func checkMeta(top object, p *Pack, bad func(string, ...any)) {
	if f, _ := top["format"].(string); f != PackFormat {
		bad("format is %s, expected %s", show(top["format"]), PackFormat)
	} else {
		p.Format = f
	}
	if n, _ := top["name"].(string); !nameRe.MatchString(n) {
		bad("name is not a short lowercase slug")
	} else {
		p.Name = n
	}
	if v, _ := top["version"].(string); !versionRe.MatchString(v) {
		bad("version is not x.y.z")
	} else {
		p.Version = v
	}
	p.Description, _ = top["description"].(string)
	st, isObj := top["status"].(object)
	mode, _ := st["mode"].(string)
	promoted, hasPromoted := st["promoted"].(bool)
	switch {
	case !isObj || (mode != ShadowOnly && mode != "promoted") || !hasPromoted:
		bad("status is missing or has no mode and promoted flag")
	case promoted != (mode == "promoted"):
		bad("status.promoted disagrees with status.mode")
	default:
		p.Declared = Declaration{Mode: mode, Promoted: promoted, Gates: map[string]string{}}
		p.Declared.Note, _ = st["note"].(string)
		if g, ok := st["gates"].(object); ok {
			for k, v := range g {
				if s, ok := v.(string); ok {
					p.Declared.Gates[k] = s
				}
			}
		}
	}
}

func checkShape(top object, p *Pack, bad func(string, ...any), count func() int) {
	net, okNet := top["network"].(object)
	shape, okShape := net["shape"].(object)
	sense, _ := asObj(top["protocol"])["sense"].(string)
	if _, known := senses[sense]; !okNet || !okShape || !known {
		bad("network or protocol.sense is missing or unknown")
		return
	}
	p.Sense = sense
	want := inputsOf(sense)
	inputs, okIn := finite(shape["inputs"])
	if !okIn || inputs != float64(want) {
		bad("shape.inputs %s is not %d for sense %s", show(shape["inputs"]), want, sense)
	}
	if o, ok := finite(shape["outputs"]); !ok || o != Outputs {
		bad("shape.outputs %s is not %d", show(shape["outputs"]), Outputs)
	}
	hidden, okHidden := finite(shape["hidden"])
	if !okHidden || hidden != math.Trunc(hidden) || hidden < 1 || hidden > MaxHidden {
		bad("shape.hidden is not an integer in 1..%d", MaxHidden)
	}
	stateless, okStateless := shape["stateless"].(bool)
	if !okStateless {
		bad("shape.stateless is not a boolean")
	}
	if count() > 0 {
		return
	}
	p.Shape = Shape{Inputs: want, Hidden: int(hidden), Outputs: Outputs, Stateless: stateless}
	vector := paramCount(p.Shape.Inputs, p.Shape.Hidden, false)
	list, isList := net["weights"].([]any)
	switch {
	case !isList || len(list) != vector || vector > MaxWeights:
		bad("weights is not a list of %d numbers (at most %d)", vector, MaxWeights)
	default:
		w, ok := make([]float64, vector), true
		for i, v := range list {
			var f float64
			if f, ok = finite(v); !ok || math.Abs(f) > weightLimit {
				ok = false
				break
			}
			w[i] = f
		}
		if !ok {
			bad("a weight is not a finite number of reasonable size")
		} else {
			p.Weights = w
		}
	}
	trainable := paramCount(p.Shape.Inputs, p.Shape.Hidden, stateless)
	if t, ok := finite(net["trainable"]); !ok || t != float64(trainable) {
		bad("trainable is not %d", trainable)
	} else {
		p.Trainable = trainable
	}
}

func checkVectors(top object, p *Pack, bad func(string, ...any)) {
	list, ok := top["conformance"].([]any)
	if !ok || len(list) < 1 || len(list) > MaxVectors {
		bad("conformance is not a list of 1..%d vectors", MaxVectors)
		return
	}
	inputs := p.Shape.Inputs
	if inputs == 0 { // the shape was refused: there is nothing to measure the vectors against
		return
	}
	for i, item := range list {
		v, ok := parseVector(item, inputs)
		if !ok {
			bad("conformance vector %d is malformed", i)
			return
		}
		p.Conformance = append(p.Conformance, v)
	}
}

// parseVector is strict about what the specification says: an observation of `inputs` finite numbers; legal as 16 booleans, 16 lists of 3 booleans and 2 booleans;
// 21 finite logits; an order of three integers. (The reference implementation only counts the entries of the legal lists; every shipped pack has booleans.)
func parseVector(item any, inputs int) (Vector, bool) {
	var v Vector
	c, ok := item.(object)
	if !ok {
		return v, false
	}
	if v.Observation, ok = numberList(c["observation"], inputs); !ok {
		return v, false
	}
	if v.Logits, ok = numberList(c["logits"], Outputs); !ok {
		return v, false
	}
	legal, ok := c["legal"].(object)
	if !ok {
		return v, false
	}
	opsL, ok := boolList(legal["ops"], numOps)
	if !ok {
		return v, false
	}
	copy(v.Legal.Ops[:], opsL)
	targets, ok := legal["targets"].([]any)
	if !ok || len(targets) != numOps {
		return v, false
	}
	for i, t := range targets {
		row, ok := boolList(t, slots)
		if !ok {
			return v, false
		}
		copy(v.Legal.Targets[i][:], row)
	}
	ag, ok := boolList(legal["agents"], agents)
	if !ok {
		return v, false
	}
	copy(v.Legal.Agents[:], ag)
	order, ok := c["order"].(object)
	if !ok {
		return v, false
	}
	var o [3]int
	for i, k := range []string{"op", "target", "agent"} {
		if o[i], ok = integer(order[k]); !ok {
			return v, false
		}
	}
	v.Order = Order{o[0], o[1], o[2]}
	return v, true
}

// ── the forward pass ─────────────────────────────────────────────────────────────

func clip(x float64) float64 { return math.Max(-1, math.Min(1, x)) }

// forward is the network of section 5: from an observation x and a hidden state h (updated in place) to the raw scores out. All arithmetic is IEEE double precision
// in exactly this order of summation. Every product is converted to float64 before it is added: Go may otherwise fuse a multiply and an add into one rounding on
// some processors (arm64), which would change the last bit; an explicit conversion forbids that, so every system gives the same bits.
func forward(inputs, hidden, outputs int, w, x, h, out []float64) {
	next := make([]float64, hidden)
	p := 0
	for j := 0; j < hidden; j++ {
		a := 0.0
		for i := 0; i < inputs; i++ {
			a += float64(w[p] * x[i])
			p++
		}
		for i := 0; i < hidden; i++ { // a stateless network has h = 0 here: these weights contribute nothing
			a += float64(w[p] * h[i])
			p++
		}
		next[j] = clip(a + w[p]) // hard clip: no exp, no tanh
		p++
	}
	copy(h, next)
	for k := 0; k < outputs; k++ {
		a := 0.0
		for j := 0; j < hidden; j++ {
			a += float64(w[p] * h[j])
			p++
		}
		out[k] = a + w[p]
		p++
	}
}

// Runner runs a pack. A stateless pack starts every call from a zero hidden state; otherwise the state is carried from one call to the next.
type Runner struct {
	p *Pack
	h []float64
}

// NewRunner starts a runner with a zero hidden state. It makes no network call and keeps no record of what it is given.
func (p *Pack) NewRunner() *Runner { return &Runner{p: p, h: make([]float64, p.Shape.Hidden)} }

// Logits runs the network on one observation and returns the raw scores. first (or a stateless pack) resets the hidden state first.
func (r *Runner) Logits(obs []float64, first bool) ([]float64, error) {
	s := r.p.Shape
	if len(obs) != s.Inputs {
		return nil, fmt.Errorf("the observation has %d numbers, the model reads %d", len(obs), s.Inputs)
	}
	for i, v := range obs {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, fmt.Errorf("observation input %d is not a finite number", i)
		}
	}
	if first || s.Stateless {
		clear(r.h)
	}
	out := make([]float64, s.Outputs)
	forward(s.Inputs, s.Hidden, s.Outputs, r.p.Weights, obs, r.h, out)
	return out, nil
}

// Propose is the order the network would give, from an observation and what is legal now. It is a proposal: a value, with nothing attached that could carry it out.
func (r *Runner) Propose(obs []float64, legal Legal, first bool) (Order, error) {
	out, err := r.Logits(obs, first)
	if err != nil {
		return Order{}, err
	}
	return Decode(out, legal)
}

// Logits is the raw scores for one observation from a fresh hidden state: what a conformance vector holds.
func (p *Pack) Logits(obs []float64) ([]float64, error) { return p.NewRunner().Logits(obs, true) }

// ErrNoLegalOrder: the harness allows no operation at all, so there is nothing to propose.
var ErrNoLegalOrder = errors.New("no operation is legal")

func bestOf(out []float64, lo int, mask []bool) int {
	best := -1
	for k, ok := range mask {
		if ok && (best < 0 || out[lo+k] > out[lo+best]) { // the first one wins a tie
			best = k
		}
	}
	return best
}

// Decode turns the output scores and what is legal into an order (section 5): out[0..15] score the operations, out[16..18] the three target slots, out[19..20] the
// two agents. The operation is the highest-scoring legal one; the target is the best legal slot for that operation if it takes one, else 0; the agent is the best free
// agent if it takes one, else 0.
func Decode(out []float64, legal Legal) (Order, error) {
	if len(out) != Outputs {
		return Order{}, fmt.Errorf("expected %d scores, got %d", Outputs, len(out))
	}
	op := bestOf(out, 0, legal.Ops[:])
	if op < 0 {
		return Order{}, ErrNoLegalOrder
	}
	o := Order{Op: op}
	if ops[op].Target {
		o.Target = max(0, bestOf(out, numOps, legal.Targets[op][:]))
	}
	if ops[op].Agent {
		o.Agent = max(0, bestOf(out, numOps+slots, legal.Agents[:]))
	}
	return o, nil
}

// SelfTest runs the conformance vectors through this program's own forward pass: the logits must match the pack's to within Tolerance in every entry and the decoded
// order must be exactly the pack's. It catches a forward pass that differs in layout, summation order, clipping or decoding, and weights that were altered and
// re-hashed. It does not catch a pack altered together with its vectors (the specification says so too). It returns the problems; empty means it conforms.
func (p *Pack) SelfTest() []string {
	var problems []string
	r := p.NewRunner()
	for i, c := range p.Conformance {
		out, err := r.Logits(c.Observation, true)
		if err != nil {
			problems = append(problems, fmt.Sprintf("vector %d: %v", i, err))
			continue
		}
		worst := 0.0
		for k := range out {
			d := math.Abs(out[k] - c.Logits[k])
			if math.IsNaN(d) {
				worst = d
				break
			}
			worst = math.Max(worst, d)
		}
		if !(worst <= Tolerance) {
			problems = append(problems, fmt.Sprintf("vector %d: logits differ by %g", i, worst))
		}
		order, err := Decode(out, c.Legal)
		if err != nil || order != c.Order {
			problems = append(problems, fmt.Sprintf("vector %d: the order is %+v (%v), expected %+v", i, order, err, c.Order))
		}
	}
	return problems
}

// Open is every check a pack owes before it may be used, in order: it parses and validates data (a *StepError at "validate") and then runs the conformance vectors
// (at "self-test"). A pack that Open returns has passed both; nothing is half-checked.
func Open(data []byte) (*Pack, error) {
	p, problems := Parse(data)
	if len(problems) > 0 {
		return nil, &StepError{"validate", strings.Join(problems, "; ")}
	}
	if serr := p.selfTestError(); serr != nil {
		return nil, serr
	}
	p.FileSHA256, p.Size = SHA256Hex(data), len(data)
	return p, nil
}

// selfTestError is SelfTest as a refusal: nil when the pack conforms.
func (p *Pack) selfTestError() *StepError {
	wrong := p.SelfTest()
	if len(wrong) == 0 {
		return nil
	}
	more := ""
	if len(wrong) > 1 {
		more = fmt.Sprintf(" (and %d more)", len(wrong)-1)
	}
	return stepf("self-test", "this program's forward pass disagrees with the pack: %s%s", wrong[0], more)
}

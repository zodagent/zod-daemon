package modelpack

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
)

// The pack under test is a byte-for-byte copy of model/packs/blind-controller-1.0.0.pack.json from github.com/zodagent/zod-blind-controller, which is private until the
// owner publishes it: the tests use the copy, and nothing here touches the network.
const (
	fixtureFile    = "testdata/blind-controller-1.0.0.pack.json"
	fixtureSHA256  = "6003b1499a49d9d78a9fc174f9cc39fe1220b1fef67a8d7e039725cc24ddd28e" // the manifest's sha256 for it
	fixtureWeights = "c92ab19862dedf23409db00f91a34d31295d735b39142a2f0f3556d8ea6add70"
	// the protocol hash of the "core" sense, pinned: this is what the pack says it was trained against, and what this daemon's own table must reproduce
	coreProtocolHash = "89507751b5f8e768b88052680484e731ace3ded2b9d5611a0957899ccec3ef23"
)

func fixture(t testing.TB) []byte {
	t.Helper()
	b, err := os.ReadFile(fixtureFile)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// damaged is the fixture after change has altered its parsed JSON.
func damaged(t testing.TB, change func(p map[string]any)) []byte {
	t.Helper()
	var p map[string]any
	if err := json.Unmarshal(fixture(t), &p); err != nil {
		t.Fatal(err)
	}
	change(p)
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func sub(m map[string]any, key string) map[string]any { return m[key].(map[string]any) }

func weightsOf(p map[string]any) []any { return sub(p, "network")["weights"].([]any) }

func vectors(p map[string]any) []any { return p["conformance"].([]any) }

func vector(p map[string]any, i int) map[string]any { return vectors(p)[i].(map[string]any) }

// ── the shipped pack ──────────────────────────────────────────────────────────────

func TestShippedPackPassesEverything(t *testing.T) {
	data := fixture(t)
	if got := SHA256Hex(data); got != fixtureSHA256 {
		t.Fatalf("the fixture is not the file the manifest lists: %s", got)
	}
	p, err := Open(data)
	if err != nil {
		t.Fatalf("the shipped pack must pass validation and the self-test: %v", err)
	}
	if len(p.Conformance) != 24 {
		t.Fatalf("expected the 24 conformance vectors, got %d", len(p.Conformance))
	}
	if p.Name != "blind-controller" || p.Version != "1.0.0" || p.Sense != "core" {
		t.Fatalf("unexpected identity: %s %s %s", p.Name, p.Version, p.Sense)
	}
	if s := p.Shape; s.Inputs != 48 || s.Hidden != 13 || s.Outputs != 21 || !s.Stateless {
		t.Fatalf("unexpected shape %+v", s)
	}
	if len(p.Weights) != 1100 || p.Trainable != 931 {
		t.Fatalf("weights %d trainable %d", len(p.Weights), p.Trainable)
	}
	if p.WeightsSHA256 != fixtureWeights || p.ProtocolHash != coreProtocolHash {
		t.Fatalf("hashes: %s %s", p.WeightsSHA256, p.ProtocolHash)
	}
	if p.FileSHA256 != fixtureSHA256 || p.Size != 48724 {
		t.Fatalf("file hash/size: %s %d", p.FileSHA256, p.Size)
	}
	if p.Declared.Mode != ShadowOnly || p.Declared.Promoted || p.Declared.Gates["G1"] != "pass" || p.Declared.Gates["G6"] != "fail" || p.Declared.Gates["G9"] != "not-demonstrated" {
		t.Fatalf("status: %+v", p.Declared)
	}
	if p.Mode() != ShadowOnly {
		t.Fatal("a pack is shadow-only")
	}
}

// Every conformance vector, individually and exactly: the logits within 1e-9 AND the order identical. (The spec only asks 1e-9; on this machine they are the same bits.)
func TestAll24ConformanceVectors(t *testing.T) {
	p, err := Open(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range p.Conformance {
		out, err := p.Logits(c.Observation)
		if err != nil {
			t.Fatalf("vector %d: %v", i, err)
		}
		for k := range out {
			if d := math.Abs(out[k] - c.Logits[k]); !(d <= Tolerance) {
				t.Errorf("vector %d logit %d: %v vs %v (difference %g)", i, k, out[k], c.Logits[k], d)
			}
		}
		o, err := Decode(out, c.Legal)
		if err != nil || o != c.Order {
			t.Errorf("vector %d: order %+v (%v), want %+v", i, o, err, c.Order)
		}
	}
}

// A re-encoded copy of the pack (so the damage tests start from something that still passes) is the same pack.
func TestReencodedFixtureStillPasses(t *testing.T) {
	if _, err := Open(damaged(t, func(map[string]any) {})); err != nil {
		t.Fatalf("the control for the damage tests must pass: %v", err)
	}
}

// ── a damaged pack is refused: the cases of the reference's tests/unit/blind-pack.test.js ───────────────

func TestDamagedPackIsRefused(t *testing.T) {
	cases := []struct {
		name   string
		damage func(p map[string]any)
		want   string // a word the refusal must contain
	}{
		{"a changed weight", func(p map[string]any) { w := weightsOf(p); w[7] = w[7].(float64) + 0.01 }, "hash"},
		{"a weight that is null", func(p map[string]any) { weightsOf(p)[3] = nil }, "finite"},
		{"a weight that is a string", func(p map[string]any) { weightsOf(p)[3] = "0.5" }, "finite"},
		{"a huge weight", func(p map[string]any) { weightsOf(p)[3] = 1e9 }, "finite"},
		{"a weight just over the limit", func(p map[string]any) { weightsOf(p)[3] = 1000.000001 }, "finite"},
		{"a negative huge weight", func(p map[string]any) { weightsOf(p)[3] = -1001.0 }, "finite"},
		{"one weight too few", func(p map[string]any) { n := sub(p, "network"); w := n["weights"].([]any); n["weights"] = w[:len(w)-1] }, "weights is not a list"},
		{"one weight too many", func(p map[string]any) { n := sub(p, "network"); n["weights"] = append(n["weights"].([]any), 0.0) }, "weights is not a list"},
		{"no weights", func(p map[string]any) { delete(sub(p, "network"), "weights") }, "weights is not a list"},
		{"another protocol hash", func(p map[string]any) { sub(p, "protocol")["hash"] = strings.Repeat("0", 64) }, "protocol hash"},
		{"no protocol hash", func(p map[string]any) { delete(sub(p, "protocol"), "hash") }, "protocol hash"},
		{"another sense (so 75 inputs, and another protocol)", func(p map[string]any) { sub(p, "protocol")["sense"] = "full" }, "inputs"},
		{"an unknown sense", func(p map[string]any) { sub(p, "protocol")["sense"] = "bogus" }, "sense"},
		{"49 inputs", func(p map[string]any) { sub(sub(p, "network"), "shape")["inputs"] = 49.0 }, "inputs"},
		{"22 outputs", func(p map[string]any) { sub(sub(p, "network"), "shape")["outputs"] = 22.0 }, "outputs"},
		{"hidden far too large", func(p map[string]any) { sub(sub(p, "network"), "shape")["hidden"] = 100000.0 }, "hidden"},
		{"hidden 0", func(p map[string]any) { sub(sub(p, "network"), "shape")["hidden"] = 0.0 }, "hidden"},
		{"hidden not an integer", func(p map[string]any) { sub(sub(p, "network"), "shape")["hidden"] = 13.5 }, "hidden"},
		{"stateless not a boolean", func(p map[string]any) { sub(sub(p, "network"), "shape")["stateless"] = "yes" }, "stateless"},
		{"no shape", func(p map[string]any) { delete(sub(p, "network"), "shape") }, "sense is missing"},
		{"no network", func(p map[string]any) { delete(p, "network") }, "sense is missing"},
		{"trainable that does not add up", func(p map[string]any) { sub(p, "network")["trainable"] = 1100.0 }, "trainable"},
		{"another format", func(p map[string]any) { p["format"] = "zod-model-pack/2" }, "format"},
		{"a format that is not a string", func(p map[string]any) { p["format"] = 1.0 }, "format"},
		{"a path as the name", func(p map[string]any) { p["name"] = "../../etc/passwd" }, "name"},
		{"an upper-case name", func(p map[string]any) { p["name"] = "Blind" }, "name"},
		{"a name of 41 characters", func(p map[string]any) { p["name"] = strings.Repeat("a", 41) }, "name"},
		{"an empty name", func(p map[string]any) { p["name"] = "" }, "name"},
		{"the version 'latest'", func(p map[string]any) { p["version"] = "latest" }, "version"},
		{"a version of two parts", func(p map[string]any) { p["version"] = "1.0" }, "version"},
		{"a version with a newline", func(p map[string]any) { p["version"] = "1.0.0\n" }, "version"},
		{"promoted that contradicts the mode", func(p map[string]any) { sub(p, "status")["promoted"] = true }, "disagrees"},
		{"promoted mode with promoted false", func(p map[string]any) { sub(p, "status")["mode"] = "promoted" }, "disagrees"},
		{"an unknown mode", func(p map[string]any) { sub(p, "status")["mode"] = "autonomous" }, "status"},
		{"no status", func(p map[string]any) { delete(p, "status") }, "status"},
		{"a conformance observation one short", func(p map[string]any) { o := vector(p, 0)["observation"].([]any); vector(p, 0)["observation"] = o[:47] }, "vector 0 is malformed"},
		{"a conformance observation with a string", func(p map[string]any) { vector(p, 1)["observation"].([]any)[5] = "x" }, "vector 1 is malformed"},
		{"conformance logits with a null", func(p map[string]any) { vector(p, 2)["logits"].([]any)[0] = nil }, "vector 2 is malformed"},
		{"conformance logits one short", func(p map[string]any) { l := vector(p, 2)["logits"].([]any); vector(p, 2)["logits"] = l[:20] }, "vector 2 is malformed"},
		{"legal ops that are not booleans", func(p map[string]any) { vector(p, 3)["legal"].(map[string]any)["ops"].([]any)[2] = 1.0 }, "vector 3 is malformed"},
		{"legal targets with a short row", func(p map[string]any) {
			l := vector(p, 3)["legal"].(map[string]any)["targets"].([]any)
			l[4] = l[4].([]any)[:2]
		}, "vector 3 is malformed"},
		{"legal targets with too few rows", func(p map[string]any) {
			l := vector(p, 3)["legal"].(map[string]any)
			l["targets"] = l["targets"].([]any)[:15]
		}, "vector 3 is malformed"},
		{"legal agents of three", func(p map[string]any) {
			l := vector(p, 3)["legal"].(map[string]any)
			l["agents"] = append(l["agents"].([]any), true)
		}, "vector 3 is malformed"},
		{"an order that is not integers", func(p map[string]any) { vector(p, 4)["order"].(map[string]any)["op"] = 1.5 }, "vector 4 is malformed"},
		{"an order with a missing field", func(p map[string]any) { delete(vector(p, 4)["order"].(map[string]any), "agent") }, "vector 4 is malformed"},
		{"a vector that is not an object", func(p map[string]any) { vectors(p)[6] = "vector" }, "vector 6 is malformed"},
		{"no conformance vectors", func(p map[string]any) { p["conformance"] = []any{} }, "conformance"},
		{"conformance that is not a list", func(p map[string]any) { p["conformance"] = "none" }, "conformance"},
		{"65 conformance vectors", func(p map[string]any) {
			v := vectors(p)
			for len(v) <= MaxVectors {
				v = append(v, v[0])
			}
			p["conformance"] = v
		}, "conformance"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			data := damaged(t, c.damage)
			if p, problems := Parse(data); p != nil || len(problems) == 0 {
				t.Fatalf("the damaged pack was accepted")
			} else if joined := strings.Join(problems, "; "); !strings.Contains(joined, c.want) {
				t.Fatalf("refused, but for another reason: %q (wanted %q)", joined, c.want)
			}
			_, err := Open(data)
			var se *StepError
			if !errors.As(err, &se) || se.Step != "validate" {
				t.Fatalf("Open must refuse it at the validate step, got %v", err)
			}
		})
	}
}

func TestAnythingThatIsNotAPackIsRefused(t *testing.T) {
	for _, in := range []string{"", "{", "null", "3", `"pack"`, "[]", "true", `{"a":1} {"b":2}`, `{} extra`, "\xef\xbb\xbf{}", "{}", `{"network":null,"protocol":3,"status":[],"integrity":"x","conformance":{}}`} {
		if p, problems := Parse([]byte(in)); p != nil || len(problems) == 0 {
			t.Errorf("%q was accepted", in)
		}
	}
	// a number JSON can write but a double cannot hold is not a finite weight either
	data := strings.Replace(string(fixture(t)), `"weights": [`, `"weights": [1e999, `, 1)
	if p, problems := Parse([]byte(data)); p != nil || len(problems) == 0 {
		t.Error("a weight of 1e999 was accepted")
	}
}

func TestOversizeFileIsRefusedBeforeParsing(t *testing.T) {
	big := []byte(`{"padding":"` + strings.Repeat("x", MaxPackBytes) + `"}`)
	if _, problems := Parse(big); len(problems) != 1 || !strings.Contains(problems[0], "larger than") {
		t.Fatalf("an oversize file must be refused for its size: %v", problems)
	}
}

// The checks that need the weights to be checked against the vectors: these pass validation and fail the self-test.
func TestSelfTestCatchesWhatTheHashCannot(t *testing.T) {
	t.Run("tampered logits", func(t *testing.T) {
		data := damaged(t, func(p map[string]any) { l := vector(p, 2)["logits"].([]any); l[4] = l[4].(float64) + 0.001 })
		p, problems := Parse(data)
		if len(problems) > 0 {
			t.Fatalf("validation alone must not catch it: %v", problems)
		}
		if wrong := p.SelfTest(); len(wrong) != 1 || !strings.Contains(wrong[0], "vector 2: logits differ") {
			t.Fatalf("self-test: %v", wrong)
		}
		var se *StepError
		if _, err := Open(data); !errors.As(err, &se) || se.Step != "self-test" {
			t.Fatalf("Open must refuse it at the self-test step: %v", err)
		}
	})
	t.Run("a tampered order", func(t *testing.T) {
		data := damaged(t, func(p map[string]any) {
			o := vector(p, 5)["order"].(map[string]any)
			o["op"] = float64((int(o["op"].(float64)) + 1) % 16)
		})
		p, problems := Parse(data)
		if len(problems) > 0 {
			t.Fatalf("validation alone must not catch it: %v", problems)
		}
		if wrong := p.SelfTest(); len(wrong) != 1 || !strings.Contains(wrong[0], "vector 5: the order is") {
			t.Fatalf("self-test: %v", wrong)
		}
	})
	t.Run("weights re-hashed by an attacker still have to reproduce the vectors", func(t *testing.T) {
		data := damaged(t, func(p map[string]any) {
			w := weightsOf(p)
			w[11] = w[11].(float64) + 0.5
			ws := make([]float64, len(w))
			for i, v := range w {
				ws[i] = v.(float64)
			}
			sub(p, "integrity")["sha256"] = WeightsSHA256(ws)
		})
		p, problems := Parse(data)
		if len(problems) > 0 {
			t.Fatalf("the re-hashed pack must pass validation (that is the attack): %v", problems)
		}
		if len(p.SelfTest()) == 0 {
			t.Fatal("the self-test must catch re-hashed weights")
		}
		if _, err := Open(data); err == nil {
			t.Fatal("Open must refuse it")
		}
	})
	t.Run("the tolerance is 1e-9", func(t *testing.T) {
		within := damaged(t, func(p map[string]any) { l := vector(p, 0)["logits"].([]any); l[0] = l[0].(float64) + 5e-10 })
		if _, err := Open(within); err != nil {
			t.Fatalf("a difference of 5e-10 is within the tolerance: %v", err)
		}
		outside := damaged(t, func(p map[string]any) { l := vector(p, 0)["logits"].([]any); l[0] = l[0].(float64) + 2e-9 })
		if _, err := Open(outside); err == nil {
			t.Fatal("a difference of 2e-9 is outside the tolerance")
		}
	})
}

// "promoted" is information, not permission.
func TestEveryPackIsShadowOnlyWhateverItSays(t *testing.T) {
	data := damaged(t, func(p map[string]any) {
		sub(p, "status")["mode"] = "promoted"
		sub(p, "status")["promoted"] = true
	})
	p, err := Open(data)
	if err != nil {
		t.Fatalf("a pack that declares itself promoted is still a valid pack: %v", err)
	}
	if p.Declared.Mode != "promoted" || !p.Declared.Promoted {
		t.Fatalf("what the pack says about itself is kept: %+v", p.Declared)
	}
	if p.Mode() != ShadowOnly {
		t.Fatalf("the daemon must treat it as %s, got %s", ShadowOnly, p.Mode())
	}
}

// ── the hashes, reproduced from another language ───────────────────────────────────

func TestProtocolHashIsPinned(t *testing.T) {
	if got := ProtocolHash("core"); got != coreProtocolHash {
		t.Fatalf("the daemon's own protocol table hashes to %s, the pack says %s", got, coreProtocolHash)
	}
	// the other senses, as the reference implementation (JavaScript) computes them
	for sense, want := range map[string]string{
		"hist":   "aa74972f0026b817453f2cf8f07a70db5eb61a382dcaba2d4ebf471def92c493",
		"full":   "aa285ab2d7275e56d04308f36f9815da86a5d705837d658e423767bf372240ea",
		"oracle": "3a64bb250607aa969320ff7809749831ff14410bcd8d27fcd178947a1d99380f",
	} {
		if got := ProtocolHash(sense); got != want {
			t.Errorf("%s: %s, want %s", sense, got, want)
		}
	}
	if ProtocolHash("bogus") != "" {
		t.Error("an unknown sense has no hash")
	}
}

// The text that is hashed, byte for byte as JSON.stringify writes it in the reference (its length, start and end are taken from that run).
func TestProtocolSpecTextIsWhatJSONStringifyWrites(t *testing.T) {
	text, err := protocolSpecJSON("core")
	if err != nil {
		t.Fatal(err)
	}
	if len(text) != 1307 {
		t.Errorf("the text is %d bytes, the reference's is 1307", len(text))
	}
	const start = `{"senseVersion":1,"actVersion":1,"sense":"core","slots":3,"agents":2,"classes":4,"outputs":21,"ops":[["wait",false,false],["tool",true,false],["fast",true,false],["strong",true,false],["agent",true,true],["verify",true,false],["recover",false,false],["compact",false,false],["finish",true,false],`
	if !strings.HasPrefix(text, start) {
		t.Errorf("the start differs: %s", text[:min(len(text), len(start))])
	}
	const end = `["repeat0",0,1],["confirmed0",0,1],["present1",0,1],["value1",0,1],["slack1",0,1],["progress1",0,1],["scale1",0,1],["status1",-1,1],["repeat1",0,1],["confirmed1",0,1],["present2",0,1],["value2",0,1],["slack2",0,1],["progress2",0,1],["scale2",0,1],["status2",-1,1],["repeat2",0,1],["confirmed2",0,1]]}`
	if !strings.HasSuffix(text, end) {
		t.Errorf("the end differs: %s", text[max(0, len(text)-len(end)):])
	}
	for sense, n := range map[string]int{"core": 48, "hist": 66, "full": 75, "oracle": 90} {
		if got := len(Features(sense)); got != n {
			t.Errorf("%s has %d inputs, want %d", sense, got, n)
		}
	}
	f := Features("core")
	if f[0].Name != "tokensLeft" || f[11].Name != "lastResult" || f[11].Lo != -1 || f[24].Name != "present0" || f[29].Name != "status0" || f[29].Lo != -1 || f[47].Name != "confirmed2" {
		t.Errorf("the inputs are not in the protocol's order: %+v %+v %+v", f[11], f[29], f[47])
	}
	if len(Ops()) != 16 || Outputs != 21 {
		t.Error("16 operations and 21 outputs")
	}
}

type crosscheck struct {
	ToFixed []struct {
		Value float64
		Text  string
	}
	Forward []struct {
		Observation []float64
		Legal       struct {
			Ops     []bool
			Targets [][]bool
			Agents  []bool
		}
		Logits []float64
		Order  struct{ Op, Target, Agent int }
	}
	ProtocolHash map[string]string
}

// crosscheck.json is made by the reference implementation (testdata/gen-crosscheck.mjs).
func loadCrosscheck(t testing.TB) crosscheck {
	t.Helper()
	b, err := os.ReadFile("testdata/crosscheck.json")
	if err != nil {
		t.Fatal(err)
	}
	var c crosscheck
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestWeightTextMatchesToFixedInJavaScript(t *testing.T) {
	c := loadCrosscheck(t)
	if len(c.ToFixed) < 500 {
		t.Fatalf("only %d cases", len(c.ToFixed))
	}
	ties := 0
	for _, x := range c.ToFixed {
		if got := CanonicalWeights([]float64{x.Value}); got != x.Text {
			t.Errorf("%v: %s, JavaScript writes %s", x.Value, got, x.Text)
		}
		// the specification's suggestion, strconv.FormatFloat(w, 'f', 6, 64), agrees everywhere except at an exact tie, where it rounds half to even
		std := strconv.FormatFloat(x.Value, 'f', 6, 64)
		if std == "-0.000000" {
			std = "0.000000"
		}
		if std != x.Text {
			ties++
		}
	}
	if ties == 0 {
		t.Error("the cases include exact ties, where the exact rounding matters")
	}
	t.Logf("%d cases; FormatFloat differs from JavaScript in %d of them (exact binary ties)", len(c.ToFixed), ties)
}

func TestNegativeZeroAndSixDecimals(t *testing.T) {
	negZero := math.Copysign(0, -1)
	a := WeightsSHA256([]float64{0, 1.5, -2.25})
	if WeightsSHA256([]float64{negZero, 1.5, -2.25}) != a {
		t.Error("-0 must hash as 0")
	}
	if WeightsSHA256([]float64{-1e-9, 1.5, -2.25}) != a {
		t.Error("a negative number that rounds to zero is written 0.000000")
	}
	if want := SHA256Hex([]byte("0.000000,1.500000,-2.250000")); a != want {
		t.Errorf("the text is not what the specification says: %s vs %s", a, want)
	}
	if got := CanonicalWeights([]float64{1000, -1000, 0.1234565, 123456.7}); got != "1000.000000,-1000.000000,0.123456,123456.700000" {
		t.Errorf("%s", got)
	}
}

// ── the forward pass ──────────────────────────────────────────────────────────────

// 100 random observations (a quarter far outside the protocol's bounds) with the logits and order the reference gives: the same bits, not only 1e-9.
func TestForwardPassMatchesTheReferenceBitForBit(t *testing.T) {
	p, err := Open(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	c := loadCrosscheck(t)
	if len(c.Forward) != 100 {
		t.Fatalf("%d vectors", len(c.Forward))
	}
	for i, v := range c.Forward {
		out, err := p.Logits(v.Observation)
		if err != nil {
			t.Fatal(err)
		}
		for k := range out {
			if out[k] != v.Logits[k] {
				t.Fatalf("vector %d logit %d: %v, the reference gives %v", i, k, out[k], v.Logits[k])
			}
		}
		var legal Legal
		copy(legal.Ops[:], v.Legal.Ops)
		for o := range legal.Targets {
			copy(legal.Targets[o][:], v.Legal.Targets[o])
		}
		copy(legal.Agents[:], v.Legal.Agents)
		o, err := Decode(out, legal)
		if err != nil || o != (Order{v.Order.Op, v.Order.Target, v.Order.Agent}) {
			t.Fatalf("vector %d: order %+v (%v), the reference gives %+v", i, o, err, v.Order)
		}
	}
	for sense, want := range c.ProtocolHash {
		if ProtocolHash(sense) != want {
			t.Errorf("protocol hash of %s", sense)
		}
	}
}

// A network small enough to work out by hand: 2 inputs, 2 hidden units, 1 output. Per hidden unit: its input weights, its recurrent weights, its bias; then the output's
// hidden weights and bias.
func TestForwardPassByHand(t *testing.T) {
	w := []float64{
		1, 2, 0.5, 0, 0.25, // hidden 0
		-1, 0, 0, 1, 0, // hidden 1
		2, 3, 1, // the output
	}
	x := []float64{0.5, 0.25}
	h := []float64{0, 0}
	out := []float64{0}
	forward(2, 2, 1, w, x, h, out)
	// hidden 0: 1*0.5 + 2*0.25 + 0.25 = 1.25, clipped to 1; hidden 1: -0.5; output: 2*1 + 3*(-0.5) + 1 = 1.5
	if h[0] != 1 || h[1] != -0.5 || out[0] != 1.5 {
		t.Fatalf("h %v out %v", h, out)
	}
	// the state is carried when the caller keeps it: hidden 0: 0.5+0.5 + 0.5*1 + 0.25 = 1.75 -> 1; hidden 1: -0.5 + 1*(-0.5) = -1; output 2 - 3 + 1 = 0
	forward(2, 2, 1, w, x, h, out)
	if h[0] != 1 || h[1] != -1 || out[0] != 0 {
		t.Fatalf("second step: h %v out %v", h, out)
	}
	// far outside the bounds the hard clip holds at -1 and 1
	forward(2, 2, 1, w, []float64{100, 100}, []float64{0, 0}, out)
	if out[0] != 2*1+3*(-1)+1 {
		t.Fatalf("clip: %v", out)
	}
}

func TestRunnerStateAndInputChecks(t *testing.T) {
	w := []float64{1, 2, 0.5, 0, 0.25, -1, 0, 0, 1, 0, 2, 3, 1}
	mk := func(stateless bool) *Runner {
		return (&Pack{Shape: Shape{Inputs: 2, Hidden: 2, Outputs: 1, Stateless: stateless}, Weights: w}).NewRunner()
	}
	x := []float64{0.5, 0.25}
	r := mk(false)
	first, _ := r.Logits(x, true)
	second, _ := r.Logits(x, false)
	again, _ := r.Logits(x, true)
	if first[0] != 1.5 || second[0] != 0 || again[0] != 1.5 {
		t.Fatalf("a recurrent network carries its state and first resets it: %v %v %v", first, second, again)
	}
	s := mk(true)
	a, _ := s.Logits(x, true)
	b, _ := s.Logits(x, false)
	if a[0] != 1.5 || b[0] != 1.5 {
		t.Fatalf("a stateless network starts every call from zero: %v %v", a, b)
	}
	if _, err := r.Logits([]float64{1}, true); err == nil {
		t.Error("a short observation must be refused")
	}
	if _, err := r.Logits([]float64{1, math.NaN()}, true); err == nil {
		t.Error("a NaN must be refused")
	}
	if _, err := r.Logits([]float64{math.Inf(1), 0}, true); err == nil {
		t.Error("an infinity must be refused")
	}
}

func TestDecode(t *testing.T) {
	score := func(set map[int]float64) []float64 {
		out := make([]float64, Outputs)
		for k, v := range set {
			out[k] = v
		}
		return out
	}
	var all Legal
	for i := range all.Ops {
		all.Ops[i] = true
		for j := range all.Targets[i] {
			all.Targets[i][j] = true
		}
	}
	all.Agents = [agents]bool{true, true}

	// the highest score among the legal operations; the first wins a tie
	if o, err := Decode(score(map[int]float64{3: 2, 5: 2, 1: 1}), all); err != nil || o.Op != 3 {
		t.Errorf("a tie goes to the first: %+v %v", o, err)
	}
	legal := all
	legal.Ops[3] = false
	if o, _ := Decode(score(map[int]float64{3: 9, 5: 2, 1: 1}), legal); o.Op != 5 {
		t.Errorf("an illegal operation is never chosen: %+v", o)
	}
	// the target is the best legal slot FOR THAT OPERATION (16..18), 0 for an operation that takes none
	legal = all
	legal.Targets[1] = [slots]bool{true, false, true}
	if o, _ := Decode(score(map[int]float64{1: 5, 16: 1, 17: 9, 18: 2}), legal); o != (Order{1, 2, 0}) {
		t.Errorf("target: %+v", o)
	}
	if o, _ := Decode(score(map[int]float64{6: 5, 16: 1, 17: 9, 18: 2, 19: 1, 20: 3}), all); o != (Order{6, 0, 0}) {
		t.Errorf("recover takes neither a target nor an agent: %+v", o)
	}
	// the agent (19..20) only for the operation that takes one, the best free one
	legal = all
	if o, _ := Decode(score(map[int]float64{4: 5, 16: 9, 19: 1, 20: 3}), legal); o != (Order{4, 0, 1}) {
		t.Errorf("agent: %+v", o)
	}
	legal.Agents = [agents]bool{true, false}
	if o, _ := Decode(score(map[int]float64{4: 5, 19: 1, 20: 3}), legal); o.Agent != 0 {
		t.Errorf("a busy agent is not chosen: %+v", o)
	}
	legal.Agents = [agents]bool{}
	legal.Targets[4] = [slots]bool{}
	if o, err := Decode(score(map[int]float64{4: 5, 19: 1, 20: 3}), legal); err != nil || o != (Order{4, 0, 0}) {
		t.Errorf("with no legal target or agent the index is 0: %+v %v", o, err)
	}
	// nothing legal at all: there is nothing to propose
	if _, err := Decode(score(nil), Legal{}); !errors.Is(err, ErrNoLegalOrder) {
		t.Errorf("no legal operation: %v", err)
	}
	if _, err := Decode(make([]float64, 20), all); err == nil {
		t.Error("the wrong number of scores")
	}
	// scores that are not numbers never choose anything but the first legal one
	nan := score(nil)
	for i := range nan {
		nan[i] = math.NaN()
	}
	if o, err := Decode(nan, all); err != nil || o.Op != 0 {
		t.Errorf("NaN: %+v %v", o, err)
	}
}

// A pack must never make the parser panic, whatever it holds. (Run longer with: go test ./modelpack -fuzz FuzzParse)
func FuzzParse(f *testing.F) {
	f.Add(fixture(f))
	for _, s := range []string{"", "{}", "null", `{"format":"zod-model-pack/1"}`, `{"status":{"mode":"shadow-only","promoted":false},"network":{"shape":{}},"protocol":{"sense":"core"}}`, `{"conformance":[null,1,"x",[],{}]}`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if p, problems := Parse(data); (p == nil) == (len(problems) == 0) {
			t.Fatalf("a pack or its problems, never both or neither: %v %v", p, problems)
		} else if p != nil {
			p.SelfTest()
		}
	})
}

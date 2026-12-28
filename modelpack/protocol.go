package modelpack

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
)

// The blind controller's protocol, version 1: what its inputs and outputs mean. It is the daemon's own copy of the table in the model repository
// (src/client/runtime/micro/blind/protocol.js; research/blind-controller/SENSORY_PROTOCOL.md describes it). A pack carries the hash of the protocol it was
// trained against, and a daemon accepts it only when that equals the hash of THIS table: a pack cannot be fed inputs that mean something else.
// A change to what any input or output means is a new protocol version, a new hash and a new pack, never an edit here.
const (
	senseVersion = 1
	actVersion   = 1
	slots        = 3 // objectives the controller sees and acts on at once
	agents       = 2 // helper agents it can hand work to
	classes      = 4 // observable task classes
	// Outputs is the width of the output vector: one score per operation, then per slot, then per agent.
	Outputs = numOps + slots + agents
	numOps  = 16
)

// Op is one order the controller can propose: whether it is aimed at an objective slot, and whether it needs a helper agent.
type Op struct {
	Name   string
	Target bool
	Agent  bool
}

// ops are the orders, in the order of their ids (stable: new ones are appended with a new actVersion).
var ops = [numOps]Op{
	{"wait", false, false},
	{"tool", true, false},
	{"fast", true, false},
	{"strong", true, false},
	{"agent", true, true},
	{"verify", true, false},
	{"recover", false, false},
	{"compact", false, false},
	{"finish", true, false},
	{"stop", true, false},
	{"learn_skill", true, false},
	{"decompose", true, false},
	{"cache_store", true, false},
	{"cache_reuse", true, false},
	{"routine", true, false},
	{"ask_person", true, false},
}

// Ops returns a copy of the order table.
func Ops() []Op { return append([]Op(nil), ops[:]...) }

// Feature is one input: its name and the bounds its value is scaled into.
type Feature struct {
	Name   string
	Lo, Hi int
	Group  string
}

var slotGroups = map[string][]string{
	"core":  {"present", "value", "slack", "progress", "scale", "status", "repeat", "confirmed"},
	"hist":  {"cheapTried", "cheapFail", "strongTried", "strongFail", "agentTried", "agentFail"},
	"class": {"clsCheap", "clsStrong", "skill"},
}

var globalInputs = []struct {
	name   string
	lo, hi int
}{
	{"tokensLeft", 0, 1}, {"timeLeft", 0, 1}, {"ctxFill", 0, 1}, {"quotaLeft", 0, 1},
	{"upTool", 0, 1}, {"upFast", 0, 1}, {"upStrong", 0, 1}, {"freeAgents", 0, 1},
	{"backlog", 0, 1}, {"failRate", 0, 1}, {"consecFails", 0, 1}, {"lastResult", -1, 1},
	{"lastInvalid", 0, 1}, {"bounce", 0, 1}, {"routines", 0, 1}, {"skills", 0, 1},
	{"cacheFill", 0, 1}, {"priceFast", 0, 1}, {"priceStrong", 0, 1}, {"priceAgent", 0, 1},
	{"haveValue", 0, 1}, {"haveScale", 0, 1}, {"haveProgress", 0, 1}, {"havePrice", 0, 1},
}

// allFeatures is every input the protocol can carry, in the order of the vector: the global ones, then for each group (core, hist, class) every slot's
// inputs together (slot-major), then the privileged "oracle" inputs.
var allFeatures = func() []Feature {
	var fs []Feature
	for _, g := range globalInputs {
		fs = append(fs, Feature{g.name, g.lo, g.hi, "global"})
	}
	for _, group := range []string{"core", "hist", "class"} {
		for s := 0; s < slots; s++ {
			for _, f := range slotGroups[group] {
				lo := 0
				if f == "status" {
					lo = -1
				}
				fs = append(fs, Feature{f + strconv.Itoa(s), lo, 1, group})
			}
		}
	}
	// PRIVILEGED, for the information-value experiment only: the hidden kind of each objective, one-hot. A daemon can never supply these.
	for s := 0; s < slots; s++ {
		for k := 0; k < 5; k++ {
			fs = append(fs, Feature{"oracle" + strconv.Itoa(s) + "_" + strconv.Itoa(k), 0, 1, "oracle"})
		}
	}
	return fs
}()

// senses: which groups a controller of each sensory variant is given. Each variant extends the last.
var senses = map[string][]string{
	"core":   {"global", "core"},
	"hist":   {"global", "core", "hist"},
	"full":   {"global", "core", "hist", "class"},
	"oracle": {"global", "core", "hist", "class", "oracle"},
}

// Features returns the inputs of a sensory variant, in order, or nil for an unknown one.
func Features(sense string) []Feature {
	groups, ok := senses[sense]
	if !ok {
		return nil
	}
	var fs []Feature
	for _, f := range allFeatures {
		for _, g := range groups {
			if f.Group == g {
				fs = append(fs, f)
				break
			}
		}
	}
	return fs
}

// inputsOf is the number of inputs of a sensory variant (48 for "core"), or 0 for an unknown one.
func inputsOf(sense string) int { return len(Features(sense)) }

// paramCount is the number of weights a network stores: input, recurrent, bias, output (a stateless network trains without the recurrent ones).
func paramCount(inputs, hidden int, stateless bool) int {
	rec := hidden * hidden
	if stateless {
		rec = 0
	}
	return inputs*hidden + rec + hidden + hidden*Outputs + Outputs
}

// protocolSpecJSON is the exact text that is hashed: the JSON of
//
//	{"senseVersion":1,"actVersion":1,"sense":<sense>,"slots":3,"agents":2,"classes":4,"outputs":21,"ops":[[name,takesTarget,takesAgent] x 16],"features":[[name,lo,hi] x inputs]}
//
// with the keys in that order, no spaces, integers without a decimal point and booleans as true/false: byte for byte what JavaScript's JSON.stringify writes for the
// reference table. (A struct is used rather than a map so that the key order is the declared one.)
func protocolSpecJSON(sense string) (string, error) {
	type spec struct {
		SenseVersion int      `json:"senseVersion"`
		ActVersion   int      `json:"actVersion"`
		Sense        string   `json:"sense"`
		Slots        int      `json:"slots"`
		Agents       int      `json:"agents"`
		Classes      int      `json:"classes"`
		Outputs      int      `json:"outputs"`
		Ops          [][3]any `json:"ops"`
		Features     [][3]any `json:"features"`
	}
	s := spec{senseVersion, actVersion, sense, slots, agents, classes, Outputs, nil, nil}
	for _, o := range ops {
		s.Ops = append(s.Ops, [3]any{o.Name, o.Target, o.Agent})
	}
	for _, f := range Features(sense) {
		s.Features = append(s.Features, [3]any{f.Name, f.Lo, f.Hi})
	}
	b, err := json.Marshal(s)
	return string(b), err
}

// ProtocolHash is the SHA-256 (64 hex characters) of this daemon's protocol for a sensory variant; "" for an unknown variant.
func ProtocolHash(sense string) string {
	if _, ok := senses[sense]; !ok {
		return ""
	}
	text, err := protocolSpecJSON(sense)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

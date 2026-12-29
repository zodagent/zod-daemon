// Package observe keeps what the daemon can truthfully say about its own work, as numbers: how its recent tool calls came out, and how many routines are waiting for a free slot.
//
// It is the first piece of feeding the blind controller (the model pack, see modelpack/) from the daemon, and it is SHADOW-ONLY: nothing reads these numbers to decide or do
// anything; they are only shown, in the admin status. It records no tool name, no argument and no result: an outcome, a fixed reason when a call was refused, and how long it took.
// That is on purpose: what the controller sees is never logged or sent.
//
// These are raw counts, not the controller's inputs. Which of them is "failRate" or "lastInvalid" in the protocol (research/blind-controller/SENSORY_PROTOCOL.md in
// zodagent/zod-blind-controller) is a definition someone has to write down and test before a pack may be fed from them; none of that is done here.
package observe

import "sync"

// Outcome is how one tool call ended.
type Outcome string

const (
	OK      Outcome = "ok"      // the tool ran and answered
	Failed  Outcome = "error"   // the tool ran (or was tried) and reported an error
	Refused Outcome = "refused" // the daemon would not run it (see Why)
)

// Why is the reason for a refusal: a fixed label, never free text.
type Why string

const (
	WhyNone        Why = ""
	WhyPaused      Why = "paused"       // the daemon is paused
	WhyGroupOff    Why = "group-off"    // the tool's group (files, shell, computer...) is switched off
	WhyUnknownTool Why = "unknown-tool" // there is no such tool
)

// Window is how many of the latest calls the "recent" numbers look at.
const Window = 20

type entry struct {
	outcome Outcome
	why     Why
	ms      int64
}

// Log is safe for concurrent use and its zero value is ready; a nil *Log ignores everything, so code that holds one needs no checks.
type Log struct {
	mu                         sync.Mutex
	ring                       [Window]entry
	n                          int // calls in the ring (at most Window)
	next                       int // where the next call goes
	total, ok, failed, refused uint64
	consecutive                int // errors and refusals in a row at the end
	waiting, peakWaiting       int
}

// Snapshot is a copy of the numbers at one moment. It holds counts, a rate, milliseconds and two fixed labels, and nothing else.
type Snapshot struct {
	Total   uint64 `json:"total"`   // every call since the daemon started
	OK      uint64 `json:"ok"`      // of those, answered
	Errors  uint64 `json:"errors"`  // of those, failed
	Refused uint64 `json:"refused"` // of those, refused

	Recent            int     `json:"recent"`            // calls in the window (at most Window)
	RecentFailed      int     `json:"recentFailed"`      // of those, errors and refusals
	FailRate          float64 `json:"failRate"`          // RecentFailed / Recent; 0 when there is no call yet
	ConsecutiveFailed int     `json:"consecutiveFailed"` // errors and refusals in a row at the end
	Last              Outcome `json:"last"`              // the latest outcome; empty before any call
	LastWhy           Why     `json:"lastWhy"`           // its reason, when it was refused
	LastMs            int64   `json:"lastMs"`            // how long the latest call took

	Waiting     int `json:"waiting"`     // routines due and waiting for a free slot, now
	PeakWaiting int `json:"peakWaiting"` // the most that waited at once since the daemon started
}

// Record notes one finished call. why only means something for Refused.
func (l *Log) Record(o Outcome, why Why, ms int64) {
	if l == nil {
		return
	}
	if o != Refused {
		why = WhyNone
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ring[l.next] = entry{o, why, ms}
	l.next = (l.next + 1) % Window
	if l.n < Window {
		l.n++
	}
	l.total++
	switch o {
	case OK:
		l.ok++
		l.consecutive = 0
	case Refused:
		l.refused++
		l.consecutive++
	default:
		l.failed++
		l.consecutive++
	}
}

// Wait notes that a routine is waiting for a slot and returns the function that says it stopped waiting (it got the slot, or gave up). Calling it twice counts once.
func (l *Log) Wait() (done func()) {
	if l == nil {
		return func() {}
	}
	l.mu.Lock()
	l.waiting++
	l.peakWaiting = max(l.peakWaiting, l.waiting)
	l.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			l.waiting--
			l.mu.Unlock()
		})
	}
}

// Snapshot returns the numbers now.
func (l *Log) Snapshot() Snapshot {
	if l == nil {
		return Snapshot{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	s := Snapshot{
		Total: l.total, OK: l.ok, Errors: l.failed, Refused: l.refused,
		Recent: l.n, ConsecutiveFailed: l.consecutive,
		Waiting: l.waiting, PeakWaiting: l.peakWaiting,
	}
	for i := 0; i < l.n; i++ {
		if l.ring[i].outcome != OK {
			s.RecentFailed++
		}
	}
	if l.n > 0 {
		s.FailRate = float64(s.RecentFailed) / float64(l.n)
		last := l.ring[(l.next+Window-1)%Window]
		s.Last, s.LastWhy, s.LastMs = last.outcome, last.why, last.ms
	}
	return s
}

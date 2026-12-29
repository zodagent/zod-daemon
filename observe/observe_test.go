package observe

import (
	"reflect"
	"sync"
	"testing"
)

func TestEmptyLogIsZero(t *testing.T) {
	var l Log
	if s := l.Snapshot(); s != (Snapshot{}) {
		t.Fatalf("a log with no call is not all zero: %+v", s)
	}
}

func TestCountsAndFailRate(t *testing.T) {
	var l Log
	l.Record(OK, WhyNone, 5)
	l.Record(Failed, WhyNone, 7)
	l.Record(Refused, WhyPaused, 0)
	l.Record(OK, WhyNone, 9)
	s := l.Snapshot()
	if s.Total != 4 || s.OK != 2 || s.Errors != 1 || s.Refused != 1 {
		t.Fatalf("counts: %+v", s)
	}
	if s.Recent != 4 || s.RecentFailed != 2 || s.FailRate != 0.5 {
		t.Fatalf("recent: %+v", s)
	}
	if s.Last != OK || s.LastMs != 9 || s.LastWhy != WhyNone || s.ConsecutiveFailed != 0 {
		t.Fatalf("last: %+v", s)
	}
}

func TestConsecutiveFailuresCountRefusalsAndResetOnOK(t *testing.T) {
	var l Log
	l.Record(Failed, WhyNone, 1)
	l.Record(Refused, WhyGroupOff, 0)
	l.Record(Refused, WhyUnknownTool, 0)
	s := l.Snapshot()
	if s.ConsecutiveFailed != 3 || s.Last != Refused || s.LastWhy != WhyUnknownTool {
		t.Fatalf("three in a row, the last refused as an unknown tool: %+v", s)
	}
	l.Record(OK, WhyNone, 2)
	if s := l.Snapshot(); s.ConsecutiveFailed != 0 || s.Last != OK {
		t.Fatalf("an answer ends the run of failures: %+v", s)
	}
}

func TestAReasonOnlyMeansSomethingForARefusal(t *testing.T) {
	var l Log
	l.Record(Failed, WhyPaused, 1) // a stray reason on an error is dropped
	if s := l.Snapshot(); s.LastWhy != WhyNone {
		t.Fatalf("an error kept a refusal reason: %+v", s)
	}
}

func TestTheWindowSlidesButTheTotalsDoNot(t *testing.T) {
	var l Log
	for range 5 {
		l.Record(Failed, WhyNone, 1)
	}
	for range Window {
		l.Record(OK, WhyNone, 1)
	}
	s := l.Snapshot()
	if s.Recent != Window || s.RecentFailed != 0 || s.FailRate != 0 {
		t.Fatalf("the five old failures should have left the window: %+v", s)
	}
	if s.Total != Window+5 || s.Errors != 5 {
		t.Fatalf("the totals must keep them: %+v", s)
	}
	l.Record(Failed, WhyNone, 3)
	s = l.Snapshot()
	if s.RecentFailed != 1 || s.Last != Failed || s.LastMs != 3 || s.ConsecutiveFailed != 1 {
		t.Fatalf("the newest call must be the one reported last: %+v", s)
	}
}

func TestWaitingCountsAndPeaks(t *testing.T) {
	var l Log
	a := l.Wait()
	b := l.Wait()
	if s := l.Snapshot(); s.Waiting != 2 || s.PeakWaiting != 2 {
		t.Fatalf("two waiting: %+v", s)
	}
	a()
	a() // twice counts once
	if s := l.Snapshot(); s.Waiting != 1 || s.PeakWaiting != 2 {
		t.Fatalf("one left, the peak stays: %+v", s)
	}
	b()
	if s := l.Snapshot(); s.Waiting != 0 || s.PeakWaiting != 2 {
		t.Fatalf("none left: %+v", s)
	}
}

func TestANilLogIgnoresEverything(t *testing.T) {
	var l *Log
	l.Record(OK, WhyNone, 1)
	l.Wait()()
	if s := l.Snapshot(); s != (Snapshot{}) {
		t.Fatalf("a nil log is not empty: %+v", s)
	}
}

func TestSafeForConcurrentUse(t *testing.T) {
	var l Log
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 500 {
				o := OK
				if (g+i)%3 == 0 {
					o = Failed
				}
				l.Record(o, WhyNone, int64(i))
				done := l.Wait()
				_ = l.Snapshot()
				done()
			}
		}()
	}
	wg.Wait()
	s := l.Snapshot()
	if s.Total != 4000 || s.OK+s.Errors+s.Refused != s.Total || s.Waiting != 0 {
		t.Fatalf("after 4000 calls from 8 goroutines: %+v", s)
	}
}

// What the controller sees is never logged or sent: the snapshot has numbers and the two fixed labels, so there is nowhere for a tool name, an argument or a result to go.
func TestTheSnapshotHoldsNoFreeText(t *testing.T) {
	enum := map[reflect.Type]bool{reflect.TypeOf(Outcome("")): true, reflect.TypeOf(Why("")): true}
	ty := reflect.TypeOf(Snapshot{})
	for i := range ty.NumField() {
		f := ty.Field(i)
		switch f.Type.Kind() {
		case reflect.Uint64, reflect.Int, reflect.Int64, reflect.Float64:
		case reflect.String:
			if !enum[f.Type] {
				t.Errorf("%s is a free string", f.Name)
			}
		default:
			t.Errorf("%s has the kind %s, which can hold more than a number", f.Name, f.Type.Kind())
		}
	}
	e := reflect.TypeOf(entry{})
	for i := range e.NumField() {
		if f := e.Field(i); f.Type.Kind() == reflect.String && !enum[f.Type] {
			t.Errorf("a recorded call keeps a free string: %s", f.Name)
		}
	}
}

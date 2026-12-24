package main

import (
	"testing"

	. "github.com/coinrust/crex"
)

type fakeExchange struct {
	Exchange // the methods UpdateGrid does not call
	opened   int
	closed   int
}

func (f *fakeExchange) OpenShort(symbol string, t OrderType, price, size float64) (*Order, error) {
	f.opened++
	return &Order{AvgPrice: 1000, FilledAmount: size}, nil
}

func (f *fakeExchange) OpenLong(symbol string, t OrderType, price, size float64) (*Order, error) {
	f.closed++
	return &Order{AvgPrice: 1000, FilledAmount: size}, nil
}

type fakeMood bool

func (m *fakeMood) Paused() bool { return bool(*m) }

func book(price float64) *OrderBook {
	return &OrderBook{Asks: []Item{{Price: price, Amount: 1}}, Bids: []Item{{Price: price, Amount: 1}}}
}

func grid(direction float64, mood *fakeMood) *GridStrategy {
	s := &GridStrategy{Direction: direction, GridNum: 10, GridPointAmount: 1, GridPointDis: 20, GridCovDis: 50}
	if mood != nil {
		s.mood = mood
	}
	return s
}

func TestLevelDueWithoutMood(t *testing.T) {
	s := grid(1, nil)
	if !s.levelDue(1000, 1000) {
		t.Fatal("first level")
	}
	s.Grid = []Level{{Price: 1000}}
	if s.levelDue(1050, 1050) || !s.levelDue(1051, 1051) || s.ref() != 1000 {
		t.Fatal("up grid changed")
	}
	s.Direction = -1
	if s.levelDue(950, 950) || !s.levelDue(949, 949) || s.ref() != 1000 {
		t.Fatal("down grid changed")
	}
}

func TestPauseOpensNothingAndKeepsOldLevels(t *testing.T) {
	mood := fakeMood(true)
	s := grid(1, &mood)
	exchange := &fakeExchange{}
	s.Exchange = exchange
	s.UpdateGrid(book(1000))
	if exchange.opened != 0 || len(s.Grid) != 0 {
		t.Fatalf("opened %d levels while paused", exchange.opened)
	}

	s.Grid = []Level{{Price: 1000, HoldAmount: 1, CoverPrice: 950}}
	s.UpdateGrid(book(1400))
	if exchange.opened != 0 || len(s.Grid) != 1 {
		t.Fatalf("opened %d levels while paused", exchange.opened)
	}
	s.UpdateGrid(book(900)) // closing still works
	if exchange.closed != 1 || len(s.Grid) != 0 {
		t.Fatalf("closed %d", exchange.closed)
	}
}

func TestSkippedLevelsAreNotFilledIn(t *testing.T) {
	for _, direction := range []float64{1, -1} {
		at := func(move float64) float64 { return 1000 + direction*move }
		mood := fakeMood(true)
		s := grid(direction, &mood)
		s.Grid = []Level{{Price: 1000}}
		if s.levelDue(at(400), at(400)) {
			t.Fatal("level while paused")
		}
		mood = false
		if s.levelDue(at(400), at(400)) || s.levelDue(at(450), at(450)) {
			t.Fatalf("direction %v: filled a skipped level", direction)
		}
		if !s.levelDue(at(451), at(451)) || s.ref() != at(400) {
			t.Fatalf("direction %v: ref %v", direction, s.ref())
		}
		// Price comes back to the old level: the grid counts from it again.
		if s.levelDue(at(10), at(10)) || s.ref() != 1000 {
			t.Fatalf("direction %v: ref %v", direction, s.ref())
		}
	}
}

func TestPauseThatSkippedNothing(t *testing.T) {
	mood := fakeMood(true)
	s := grid(1, &mood)
	s.Grid = []Level{{Price: 1000}}
	s.levelDue(1100, 1100)
	mood = false
	s.levelDue(1000, 1000)
	if !s.levelDue(1051, 1051) || s.ref() != 1000 {
		t.Fatalf("ref %v", s.ref())
	}
}

func TestMoodOptions(t *testing.T) {
	s := &GridStrategy{}
	if err := s.SetSelf(s); err != nil {
		t.Fatal(err)
	}
	if err := s.OnInit(); err != nil || s.mood != nil {
		t.Fatalf("must be off by default: %v", err)
	}
	if err := s.SetOptions(map[string]interface{}{"mood_pause": true, "mood_coin": "ethereum"}); err != nil {
		t.Fatal(err)
	}
	if !s.MoodPause || s.MoodCoin != "ethereum" {
		t.Fatalf("options not read: %v %q", s.MoodPause, s.MoodCoin)
	}
	t.Setenv("ASSETFEED_API_KEY", "")
	if err := s.OnInit(); err == nil {
		t.Fatal("expected an error without a key")
	}
	t.Setenv("ASSETFEED_API_KEY", "test-key")
	if err := s.OnInit(); err != nil || s.mood == nil {
		t.Fatalf("not switched on: %v", err)
	}
}

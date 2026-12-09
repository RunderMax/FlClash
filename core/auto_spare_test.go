package core

import (
	"slices"
	"testing"
	"time"
)

// spareOf asks where a line on "main" goes, given each node's health and rate.
func spareOf(t *testing.T, health map[string]memberHealth, rates map[string]int64) []string {
	t.Helper()
	h := newFasterHarness(t, rates)
	useSlowRates(t, "main", "b1", "b2", "abroad")
	for node, state := range health {
		h.health[node] = state
	}
	picks, failing := nextPicks(h.members, "", "main", h.health, purityGood, speeds.slow)
	if !failing {
		t.Fatal("the line in use was not seen to fail")
	}
	return picks
}

var (
	timedOut  = memberHealth{badFor: leaveDeadAfter}
	crawling  = memberHealth{alive: true, slow: true, delay: 2000, badFor: leaveSlowAfter}
	answering = memberHealth{alive: true, delay: 236, okFor: time.Hour}
	lagging   = memberHealth{alive: true, slow: true, delay: 1500}
)

func TestADeadLineIsLeftForAStandInJustUnderTheSlowLine(t *testing.T) {
	picks := spareOf(t,
		map[string]memberHealth{"main": timedOut, "b1": answering, "b2": timedOut},
		map[string]int64{"main": 2800, "b1": slowRateGood - 600, "abroad": 9000 * kb})

	if !slices.Equal(picks, []string{"b1"}) {
		t.Errorf("picks = %v, want the stand-in that works over the line that does not", picks)
	}
}

func TestAStandInUpToTheMarkGoesBeforeAnyThatIsNot(t *testing.T) {
	picks := spareOf(t,
		map[string]memberHealth{"main": timedOut, "b1": answering, "b2": answering},
		map[string]int64{"b1": slowRateGood - 1, "b2": slowRateGood})

	if !slices.Equal(picks, []string{"b2"}) {
		t.Errorf("picks = %v, want only the one up to the mark while there is one", picks)
	}
}

func TestADeadLineTakesEvenALaggingStandInButAnsweringOnesFirst(t *testing.T) {
	picks := spareOf(t,
		map[string]memberHealth{"main": timedOut, "b1": lagging, "b2": answering},
		map[string]int64{"b1": 90 * kb, "b2": 40 * kb})

	if !slices.Equal(picks, []string{"b2", "b1"}) {
		t.Errorf("picks = %v, want the one that answers in time first", picks)
	}
}

func TestALaggingLineIsNotSwappedForAnotherLaggingOne(t *testing.T) {
	picks := spareOf(t,
		map[string]memberHealth{"main": crawling, "b1": lagging, "b2": timedOut}, nil)

	if len(picks) != 0 {
		t.Errorf("picks = %v, want no move between two lines that both lag", picks)
	}
}

func TestASlowLineIsLeftOnlyForOneTwiceAsFastAndFiftyKilobytesAhead(t *testing.T) {
	cases := map[string]struct {
		main, other int64
		want        []string
	}{
		"far ahead":                     {2800, 99 * kb, []string{"b1"}},
		"a byte short of twice":         {50 * kb, 100*kb - 1, nil},
		"just short of twice":           {50 * kb, 99 * kb, nil},
		"ten times, but only 27 KB up":  {3 * kb, 30 * kb, nil},
		"twice and exactly 50 KB ahead": {49 * kb, 99 * kb, []string{"b1"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			picks := spareOf(t,
				map[string]memberHealth{"main": answering, "b1": answering, "b2": timedOut},
				map[string]int64{"main": c.main, "b1": c.other})
			if !slices.Equal(picks, c.want) {
				t.Errorf("picks = %v, want %v", picks, c.want)
			}
		})
	}
}

func TestNoStandInIsTakenFromAnotherAddressOrBelowTheFloor(t *testing.T) {
	h := newFasterHarness(t, map[string]int64{"b1": 90 * kb, "abroad": 9000 * kb})
	useSlowRates(t, "main", "b1", "b2", "abroad")
	h.test.know("b1", "1.1.1.1", time.Hour, ipVerdict{Type: "hosting"})
	h.health["main"], h.health["b2"] = timedOut, timedOut

	picks, _ := nextPicks(h.members, "", "main", h.health, purityGood, speeds.slow)

	if len(picks) != 0 {
		t.Errorf("picks = %v, want a dead line kept over another address or a node under the floor", picks)
	}
}

func TestAGoodNodeIsSlowUnderAHundredKilobytes(t *testing.T) {
	if slowRateGood != 100*kb || slowRate != 500*kb {
		t.Errorf("slow lines are %d and %d, want 100 KB/s for good nodes and 500 KB/s otherwise", slowRateGood, slowRate)
	}
}

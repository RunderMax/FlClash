package core

import (
	"testing"
	"time"

	"github.com/metacubex/mihomo/constant"
)

const kb = 1000

// fasterHarness has the line on "main" with "b1" and "b2" as its stand-ins,
// all on one address and all steady for an hour.
type fasterHarness struct {
	test    *testPurity
	s       *steerer
	members []constant.Proxy
	health  map[string]memberHealth
	now     time.Time
}

func newFasterHarness(t *testing.T, rates map[string]int64) *fasterHarness {
	t.Helper()
	test := useTestPurity(t)
	for _, node := range []string{"main", "b1", "b2"} {
		test.know(node, "1.1.1.1", time.Hour, ipVerdict{Type: "residential"})
	}
	test.know("abroad", "9.9.9.9", time.Hour, ipVerdict{Type: "residential"})
	useSlowRates(t)
	useRates(t, rates)
	h := &fasterHarness{
		test:    test,
		s:       &steerer{ahead: map[string]time.Time{}, moved: map[string]time.Time{}, asked: map[string]time.Time{}},
		members: members(stubMember{name: "main"}, stubMember{name: "b1"}, stubMember{name: "b2"}, stubMember{name: "abroad"}),
		health:  map[string]memberHealth{},
		now:     time.Now(),
	}
	for _, node := range []string{"main", "b1", "b2", "abroad"} {
		h.health[node] = memberHealth{alive: true, delay: 300, okFor: time.Hour}
	}
	return h
}

func (h *fasterHarness) delay(node string, delay uint16) {
	state := h.health[node]
	state.delay = delay
	h.health[node] = state
}

// after moves the clock on and asks which line to move to.
func (h *fasterHarness) after(wait time.Duration) (string, []string) {
	h.now = h.now.Add(wait)
	return h.s.fasterLocked("g", h.members, "main", h.health, purityGood, h.now)
}

// rerate measures the nodes again at the harness's clock.
func (h *fasterHarness) rerate(rates map[string]int64) {
	for node, rate := range rates {
		speeds.rates[node] = speedReading{rate: rate, at: h.now}
	}
}

func TestAFasterLineIsTakenOnlyAfterItHasLedForTenMinutes(t *testing.T) {
	h := newFasterHarness(t, map[string]int64{"main": 1000 * kb, "b1": 1600 * kb})

	if pick, _ := h.after(0); pick != "" {
		t.Fatalf("moved to %q at first sight", pick)
	}
	if pick, _ := h.after(returnAfter - time.Minute); pick != "" {
		t.Fatalf("moved to %q before the lead had held", pick)
	}
	if pick, _ := h.after(time.Minute); pick != "b1" {
		t.Fatalf("picked %q, want the line that led for ten minutes", pick)
	}
}

func TestALeadMustBeHalfAgainAndTwoHundredKilobytes(t *testing.T) {
	cases := map[string]struct {
		main, other int64
		want        string
	}{
		"half again and far ahead":      {1000 * kb, 1500 * kb, "b1"},
		"under half again":              {1000 * kb, 1490 * kb, ""},
		"triple, but only 160 KB ahead": {80 * kb, 240 * kb, ""},
		"triple and 200 KB ahead":       {100 * kb, 300 * kb, "b1"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := newFasterHarness(t, map[string]int64{"main": c.main, "b1": c.other})
			useSlowRatesAt(t, 50*kb)
			h.after(0)
			if pick, _ := h.after(returnAfter); pick != c.want {
				t.Errorf("picked %q, want %q", pick, c.want)
			}
		})
	}
}

func useSlowRatesAt(t *testing.T, rate int64) {
	t.Helper()
	previous := slowRateOf
	slowRateOf = func(string) int64 { return rate }
	t.Cleanup(func() { slowRateOf = previous })
}

func TestALeadThatLapsesStartsItsTenMinutesAgain(t *testing.T) {
	h := newFasterHarness(t, map[string]int64{"main": 1000 * kb, "b1": 1600 * kb})
	h.after(0)
	h.after(returnAfter - time.Minute)
	h.rerate(map[string]int64{"b1": 1100 * kb})
	h.after(time.Minute)
	h.rerate(map[string]int64{"main": 1000 * kb, "b1": 1600 * kb})

	if pick, _ := h.after(time.Minute); pick != "" {
		t.Fatalf("moved to %q on a lead that had lapsed", pick)
	}
	if pick, _ := h.after(returnAfter); pick != "b1" {
		t.Errorf("picked %q, want the move once the new lead held", pick)
	}
}

func TestNoMoveForSpeedWithinHalfAnHourOfTheLast(t *testing.T) {
	h := newFasterHarness(t, map[string]int64{"main": 1000 * kb, "b1": 1600 * kb})
	h.s.moved["g"] = h.now
	h.after(0)

	if pick, confirm := h.after(moveEvery - time.Minute); pick != "" || len(confirm) != 0 {
		t.Fatalf("picked %q and measured %v within half an hour of the last move", pick, confirm)
	}
	h.rerate(map[string]int64{"main": 1000 * kb, "b1": 1600 * kb})
	if pick, _ := h.after(time.Minute); pick != "b1" {
		t.Errorf("picked %q, want the move once half an hour had passed", pick)
	}
}

func TestOldRatesAreMeasuredAgainBeforeAMove(t *testing.T) {
	h := newFasterHarness(t, map[string]int64{"main": 1000 * kb, "b1": 1600 * kb})
	h.after(0)

	pick, confirm := h.after(freshRate)
	if pick != "" || len(confirm) != 2 {
		t.Fatalf("picked %q and measured %v, want both rates taken again first", pick, confirm)
	}
	if pick, confirm := h.after(time.Minute); pick != "" || len(confirm) != 0 {
		t.Fatalf("picked %q and measured %v while the new rates were awaited", pick, confirm)
	}
	h.rerate(map[string]int64{"main": 1500 * kb, "b1": 1600 * kb})
	if pick, _ := h.after(time.Minute); pick != "" {
		t.Errorf("moved to %q though the fresh rates no longer set it apart", pick)
	}
}

func TestWithoutRatesALineLeadsByItsDelay(t *testing.T) {
	cases := map[string]struct {
		main, other uint16
		want        string
	}{
		"well under 60% and 150 ms less": {400, 200, "b1"},
		"just over 60%":                  {400, 245, ""},
		"a third, but only 100 ms less":  {150, 50, ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := newFasterHarness(t, map[string]int64{"main": 1000 * kb})
			h.delay("main", c.main)
			h.delay("b1", c.other)
			h.delay("b2", c.main)
			h.after(0)
			if pick, confirm := h.after(returnAfter); pick != c.want || len(confirm) != 0 {
				t.Errorf("picked %q measuring %v, want %q", pick, confirm, c.want)
			}
		})
	}
}

func TestOnlyASteadyLineOnTheSameAddressCanLead(t *testing.T) {
	h := newFasterHarness(t, map[string]int64{"main": 1000 * kb, "b1": 5000 * kb, "b2": 1600 * kb, "abroad": 9000 * kb})
	state := h.health["b1"]
	state.okFor = returnAfter - time.Minute
	h.health["b1"] = state
	h.after(0)

	if pick, _ := h.after(returnAfter); pick != "b2" {
		t.Errorf("picked %q, want the steady one on the same address, not one abroad or only just back", pick)
	}
}

func TestTheFastestOfSeveralLeadersIsTaken(t *testing.T) {
	h := newFasterHarness(t, map[string]int64{"main": 1000 * kb, "b1": 1600 * kb, "b2": 2400 * kb})
	h.after(0)

	if pick, _ := h.after(returnAfter); pick != "b2" {
		t.Errorf("picked %q, want the fastest", pick)
	}
}

func TestStandInsOnTheAddressInUseAreRatedOneARound(t *testing.T) {
	h := newFasterHarness(t, nil)
	speeds.record("b2", 10*kb)
	var asked []string
	for range 4 {
		h.now = h.now.Add(steerEvery)
		if node := h.s.backupDueLocked(h.members, "main", h.health, h.now); node != "" {
			asked = append(asked, node)
		}
	}
	if len(asked) != 1 || asked[0] != "b1" {
		t.Fatalf("rated %v, want only the stand-in on this address that is not held slow", asked)
	}

	h.now = h.now.Add(backupRateEvery)
	if node := h.s.backupDueLocked(h.members, "main", h.health, h.now); node != "b1" {
		t.Errorf("rated %q two hours on, want the stand-in again", node)
	}
}

func TestTwoStandInsAreNotRatedInTheSameRound(t *testing.T) {
	h := newFasterHarness(t, nil)

	first := h.s.backupDueLocked(h.members, "main", h.health, h.now)
	second := h.s.backupDueLocked(h.members, "main", h.health, h.now)
	h.now = h.now.Add(steerEvery)
	third := h.s.backupDueLocked(h.members, "main", h.health, h.now)

	if first != "b1" || second != "" || third != "b2" {
		t.Errorf("rated %q, %q, then %q; want one a round", first, second, third)
	}
}

// forget drops what is on record for a node, as on a first run, a node newly
// picked, or a record grown too old; its address is there to be looked up.
func (h *fasterHarness) forget(node string) {
	h.test.book.mu.Lock()
	delete(h.test.book.record.Nodes, node)
	h.test.book.mu.Unlock()
	h.test.mu.Lock()
	h.test.exits[node] = "1.1.1.1"
	h.test.mu.Unlock()
}

func TestAStandInNotYetLookedUpIsLookedUpAndThenRated(t *testing.T) {
	h := newFasterHarness(t, nil)
	h.forget("b1")
	h.forget("b2")
	state := h.health["b2"]
	state.alive = false
	h.health["b2"] = state

	h.now = h.now.Add(steerEvery)
	if node := h.s.backupDueLocked(h.members, "main", h.health, h.now); node != "" {
		t.Fatalf("rated %q before its address was known", node)
	}
	h.test.settle(t)
	if h.test.askedFor("b1") != 1 || purity.exitOf("b1") != "1.1.1.1" {
		t.Fatalf("the stand-in was looked up %d times and is at %q, want its address found while the main line works", h.test.askedFor("b1"), purity.exitOf("b1"))
	}
	if h.test.askedFor("b2") != 0 {
		t.Error("a stand-in that is down was looked up")
	}

	h.now = h.now.Add(steerEvery)
	if node := h.s.backupDueLocked(h.members, "main", h.health, h.now); node != "b1" {
		t.Errorf("rated %q once the address was known, want the stand-in", node)
	}
}

func TestAStandInNotYetLookedUpCanStillBecomeTheFasterLine(t *testing.T) {
	h := newFasterHarness(t, map[string]int64{"main": 1000 * kb, "b1": 1600 * kb})
	h.forget("b1")

	if pick, _ := h.after(0); pick != "" {
		t.Fatalf("moved to %q before its address was known", pick)
	}
	h.test.settle(t)
	if h.test.askedFor("b1") != 1 {
		t.Fatalf("the stand-in was looked up %d times, want once", h.test.askedFor("b1"))
	}
	h.after(0)

	if pick, _ := h.after(returnAfter); pick != "b1" {
		t.Errorf("picked %q, want the stand-in once it was known to share the address and had led", pick)
	}
}

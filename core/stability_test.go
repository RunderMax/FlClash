package core

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/metacubex/mihomo/constant"
)

// sampled gives a node one sample every 15 minutes ending now, a zero being
// a test that timed out.
func sampled(node string, delays ...uint16) {
	now := time.Now()
	var samples []pickSample
	for i, delay := range delays {
		at := now.Add(-time.Duration(len(delays)-1-i) * 15 * time.Minute)
		samples = append(samples, pickSample{Time: at.Unix(), Name: node, Delay: delay})
	}
	stability.add(samples)
}

func steady(delay uint16) []uint16 { return slices.Repeat([]uint16{delay}, 20) }

func TestANodeIsTieredByItsTimeoutsAndItsSwing(t *testing.T) {
	useTestPurity(t)
	sampled("steady", steady(200)...)
	sampled("few", 200, 200, 200)
	sampled("one timeout in twenty", append(steady(200)[1:], 0)...)
	sampled("three timeouts in twenty", append(steady(200)[3:], 0, 0, 0)...)
	sampled("swinging", 100, 400, 100, 400, 100, 400)
	sampled("wobbling", 200, 260, 200, 260, 200, 260)
	sampled("never up", 0, 0, 0, 0)

	want := map[string]stabilityTier{
		"steady": tierStable, "few": tierFair, "unseen": tierFair,
		"one timeout in twenty": tierFair, "three timeouts in twenty": tierUnstable,
		"swinging": tierUnstable, "wobbling": tierFair, "never up": tierUnstable,
	}
	for node, tier := range want {
		if got := stability.tierOf(node, time.Now()); got != tier {
			t.Errorf("tier of %q = %d, want %d", node, got, tier)
		}
	}
}

func TestOnlyTheLastSixHoursCount(t *testing.T) {
	useTestPurity(t)
	old := time.Now().Add(-stabilityWindow - time.Hour).Unix()
	var samples []pickSample
	for range 10 {
		samples = append(samples, pickSample{Time: old, Name: "node", Delay: 0})
	}
	stability.add(samples)
	sampled("node", steady(200)...)

	if got := stability.tierOf("node", time.Now()); got != tierStable {
		t.Errorf("tier = %d, want what the node did lately, not this morning", got)
	}
}

func TestTheRecordOnDiskIsReadBackOnAStart(t *testing.T) {
	useTestPurity(t)
	path := filepath.Join(t.TempDir(), pickHistoryFile)
	now := time.Now()
	var samples []pickSample
	for i := range 8 {
		samples = append(samples, pickSample{Time: now.Add(-time.Duration(i) * 15 * time.Minute).Unix(), Name: "node", Delay: 200})
	}
	if err := appendPickSamples(path, samples); err != nil {
		t.Fatal(err)
	}

	stability.load(path, now)

	if got := stability.tierOf("node", now); got != tierStable {
		t.Errorf("tier = %d, want the record kept from the last run", got)
	}
}

func TestTheSteadierNodeGoesBeforeTheFasterOne(t *testing.T) {
	useTestPurity(t)
	useRates(t, map[string]int64{"shaky": 5000 * kb, "steady": 800 * kb, "steady too": 1200 * kb})
	sampled("shaky", 100, 400, 100, 400, 100, 400)
	sampled("steady", steady(200)...)
	sampled("steady too", steady(200)...)
	nodes := []string{"shaky", "steady", "steady too"}

	slices.SortStableFunc(nodes, func(a, b string) int { return steadierFirst(a, b, nil) })

	if !slices.Equal(nodes, []string{"steady too", "steady", "shaky"}) {
		t.Errorf("order = %v, want the steady ones by speed and the shaky one last", nodes)
	}
}

// startHarness has four live nodes: "a" and "b" on one address, "c" on
// another, all good, and "dc" in a data centre.
func startHarness(t *testing.T) (*testPurity, []constant.Proxy, map[string]memberHealth) {
	t.Helper()
	test := useTestPurity(t)
	useRates(t, nil)
	test.know("a", "1.1.1.1", time.Hour, ipVerdict{Type: "residential"})
	test.know("b", "1.1.1.1", time.Hour, ipVerdict{Type: "residential"})
	test.know("c", "9.9.9.9", time.Hour, ipVerdict{Type: "residential"})
	test.know("dc", "5.5.5.5", time.Hour, ipVerdict{Type: "hosting"})
	health := map[string]memberHealth{}
	for _, node := range []string{"a", "b", "c", "dc"} {
		health[node] = memberHealth{alive: true, delay: 300}
	}
	group := members(stubMember{name: "a"}, stubMember{name: "b"}, stubMember{name: "c"}, stubMember{name: "dc"})
	return test, group, health
}

func TestALineStartsOnTheNodeItWasLastOn(t *testing.T) {
	_, group, health := startHarness(t)
	speeds.record("c", 9000*kb)

	picks := startPicks(group, health, purityGood, lastLine{Node: "b", Exit: "1.1.1.1"})

	if len(picks) == 0 || picks[0] != "b" {
		t.Errorf("picks = %v, want the node last in use while it still works", picks)
	}
}

func TestALineWhoseLastNodeIsDownStartsOnTheSameAddress(t *testing.T) {
	_, group, health := startHarness(t)
	speeds.record("c", 9000*kb)
	health["b"] = memberHealth{}

	picks := startPicks(group, health, purityGood, lastLine{Node: "b", Exit: "1.1.1.1"})

	if !slices.Equal(picks, []string{"a", "c"}) {
		t.Errorf("picks = %v, want the other node on the address last used, then the rest", picks)
	}
}

func TestALineWhoseLastAddressIsNoLongerCleanStartsElsewhere(t *testing.T) {
	test, group, health := startHarness(t)
	test.know("b", "1.1.1.1", time.Hour, ipVerdict{Type: "hosting"})

	picks := startPicks(group, health, purityGood, lastLine{Node: "b", Exit: "1.1.1.1"})

	if !slices.Equal(picks, []string{"c"}) {
		t.Errorf("picks = %v, want only a clean node, though it is on another address", picks)
	}
}

func TestSteerTakesUpTheLineRememberedFromTheLastRun(t *testing.T) {
	h := newSteerHarness(t, "main", "b1")
	h.knowAll(t, "residential", "main", "b1")
	lastLines.remember(slothPickGroup, "b1", "")

	h.steer()

	if got := h.line.Now(); got != "b1" {
		t.Fatalf("line on %q, want the node the last run ended on", got)
	}
	if got := lastLines.of(slothPickGroup); got.Node != "b1" || got.Exit == "" {
		t.Errorf("remembered %+v, want the node with the address it leaves by", got)
	}
}

func TestALineWaitsWhileItsLastNodeIsStillBeingLookedUp(t *testing.T) {
	test, group, health := startHarness(t)
	test.book.mu.Lock()
	delete(test.book.record.Nodes, "b")
	test.book.mu.Unlock()

	if picks := startPicks(group, health, purityGood, lastLine{Node: "b", Exit: "1.1.1.1"}); len(picks) != 0 {
		t.Errorf("picks = %v, want no other node taken before the last one is known", picks)
	}
}

func TestALineWithNothingRememberedStartsOnTheSteadiestGoodNode(t *testing.T) {
	_, group, health := startHarness(t)
	speeds.record("a", 9000*kb)
	sampled("a", 100, 400, 100, 400, 100, 400)
	sampled("c", steady(200)...)

	picks := startPicks(group, health, purityNormal, lastLine{})

	if !slices.Equal(picks, []string{"c", "b", "a", "dc"}) {
		t.Errorf("picks = %v, want good nodes by steadiness, then the data-centre one", picks)
	}
}

func TestTheLastLineIsKeptAcrossARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), lastLinesFile)
	book := &lastLineBook{path: func() string { return path }}
	book.remember(slothPickGroup, "b", "1.1.1.1")
	book.remember(slothPickGroup, "b", "")

	again := &lastLineBook{path: func() string { return path }}

	if got := again.of(slothPickGroup); got != (lastLine{Node: "b", Exit: "1.1.1.1"}) {
		t.Errorf("remembered %+v, want the node and the address it left by", got)
	}
	if _, err := os.Stat(path + ".tmp"); err == nil {
		t.Error("the half-written file was left behind")
	}
}

func TestNoMoveForSpeedToALessSteadyLine(t *testing.T) {
	h := newFasterHarness(t, map[string]int64{"main": 1000 * kb, "b1": 3000 * kb, "b2": 1600 * kb})
	sampled("main", steady(200)...)
	sampled("b1", 100, 400, 100, 400, 100, 400)
	sampled("b2", steady(200)...)
	h.after(0)

	if pick, _ := h.after(returnAfter); pick != "b2" {
		t.Errorf("picked %q, want the faster line that is as steady, not the fastest one that is not", pick)
	}
}

package core

import (
	"context"
	"fmt"
	"github.com/metacubex/mihomo/adapter/outboundgroup"
	"github.com/metacubex/mihomo/tunnel"
	"github.com/metacubex/mihomo/tunnel/statistic"
	"strings"

	"github.com/gofrs/uuid/v5"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/metacubex/mihomo/constant"
)

// Only what steering reads; anything else would panic on the nil embed.
type stubMember struct {
	constant.Proxy
	name  string
	kind  constant.AdapterType
	delay uint16
	dead  bool
}

func (m stubMember) Name() string                      { return m.name }
func (m stubMember) Type() constant.AdapterType        { return m.kind }
func (m stubMember) AliveForTestUrl(string) bool       { return !m.dead }
func (m stubMember) LastDelayForTestUrl(string) uint16 { return m.delay }

func members(list ...stubMember) []constant.Proxy {
	proxies := make([]constant.Proxy, len(list))
	for i, member := range list {
		proxies[i] = member
	}
	return proxies
}

// pickWith states the health the members' own fields imply: the one in use
// has been bad for downFor, and the rest have stayed up as steady says.
func pickWith(members []constant.Proxy, url, current string, downFor time.Duration, steady map[string]time.Duration, floor purityLevel) string {
	health := map[string]memberHealth{}
	for _, member := range members {
		state := memberHealth{alive: member.AliveForTestUrl(url), delay: member.LastDelayForTestUrl(url)}
		state.slow = state.alive && state.delay >= slowDelay
		if state.ok() {
			state.okFor = steady[member.Name()]
		} else if member.Name() == current {
			state.badFor = downFor
		}
		health[member.Name()] = state
	}
	return nextPick(members, url, current, health, floor, func(string) bool { return false })
}

func TestNextPickStartsOnTheFirstCleanLiveMember(t *testing.T) {
	test := useTestPurity(t)
	for node, kind := range map[string]string{"slow": "residential", "fast": "mobile", "dc": "hosting", "dead": "business"} {
		test.know(node, node+"-ip", time.Minute, ipVerdict{Type: kind})
	}
	group := members(
		stubMember{name: "slow", delay: 300},
		stubMember{name: "fast", delay: 100},
		stubMember{name: "dc", delay: 20},
		stubMember{name: "dead", delay: 10, dead: true},
	)

	if got := pickWith(group, "", "", 0, nil, purityGood); got != "slow" {
		t.Errorf("picked %q, want the first clean one, the main line", got)
	}
	if got := pickWith(members(stubMember{name: "dc"}), "", "", 0, nil, purityGood); got != "" {
		t.Errorf("picked %q, want the choice left to url-test", got)
	}
}

func TestNextPickKeepsTheOneInUseThroughABriefOutage(t *testing.T) {
	test := useTestPurity(t)
	test.know("a", "1.1.1.1", time.Minute, ipVerdict{Type: "residential"})
	test.know("b", "1.1.1.1", time.Minute, ipVerdict{Type: "residential"})

	slow := members(stubMember{name: "a", delay: 900}, stubMember{name: "b", delay: 10})
	if got := pickWith(slow, "", "a", 0, nil, purityGood); got != "a" {
		t.Errorf("picked %q, want the one in use kept however slow", got)
	}
	dead := members(stubMember{name: "a", dead: true}, stubMember{name: "b", delay: 10})
	if got := pickWith(dead, "", "a", leaveDeadAfter-time.Second, nil, purityGood); got != "a" {
		t.Errorf("picked %q, want no move on a brief outage", got)
	}
	if got := pickWith(dead, "", "a", leaveDeadAfter, nil, purityGood); got != "b" {
		t.Errorf("picked %q, want the move once it stayed dead", got)
	}
}

func TestNextPickMovesOnlyToTheSameAddress(t *testing.T) {
	test := useTestPurity(t)
	test.know("a", "1.1.1.1", time.Minute, ipVerdict{Type: "residential"})
	test.know("same", "1.1.1.1", time.Minute, ipVerdict{Type: "residential"})
	test.know("other", "2.2.2.2", time.Minute, ipVerdict{Type: "residential"})
	test.know("dc", "4.4.4.4", time.Minute, ipVerdict{Type: "hosting"})
	down := stubMember{name: "a", dead: true}

	all := members(down, stubMember{name: "other", delay: 5}, stubMember{name: "same", delay: 500})
	if got := pickWith(all, "", "a", leaveDeadAfter, nil, purityGood); got != "same" {
		t.Errorf("picked %q, want the member on the same address, however quick the rest", got)
	}
	if got := pickWith(members(down, stubMember{name: "other", delay: 5}), "", "a", time.Hour, nil, purityGood); got != "a" {
		t.Errorf("picked %q, want it to stay, dead as it is, with none on its address", got)
	}
	unclean := members(stubMember{name: "dc", delay: 1}, stubMember{name: "other", delay: 50})
	if got := pickWith(unclean, "", "dc", 0, nil, purityGood); got != "dc" {
		t.Errorf("picked %q, want an unclean member kept over a change of address", got)
	}
	unknown := members(stubMember{name: "new", dead: true}, stubMember{name: "same", delay: 5})
	if got := pickWith(unknown, "", "new", time.Hour, nil, purityGood); got != "new" {
		t.Errorf("picked %q, want no move from a node whose address is not known", got)
	}
}

func TestNextPickTakesTheQuickestStandIn(t *testing.T) {
	test := useTestPurity(t)
	for _, node := range []string{"main", "b1", "b2", "b3"} {
		test.know(node, "1.1.1.1", time.Minute, ipVerdict{Type: "residential"})
	}
	group := members(
		stubMember{name: "main", dead: true},
		stubMember{name: "b1", dead: true},
		stubMember{name: "b2", delay: 800},
		stubMember{name: "b3", delay: 10},
	)

	if got := pickWith(group, "", "main", leaveDeadAfter, nil, purityGood); got != "b3" {
		t.Errorf("picked %q, want the stand-in that answers soonest", got)
	}
	useRates(t, map[string]int64{"b2": 900 * 1000})
	if got := pickWith(group, "", "main", leaveDeadAfter, nil, purityGood); got != "b2" {
		t.Errorf("picked %q, want the one whose download is known over one only seen to answer", got)
	}
	useRates(t, map[string]int64{"b2": 900 * 1000, "b3": 2000 * 1000})
	if got := pickWith(group, "", "main", leaveDeadAfter, nil, purityGood); got != "b3" {
		t.Errorf("picked %q, want the faster download", got)
	}
}

// useRates gives the nodes fresh readings in a book of their own.
func useRates(t *testing.T, rates map[string]int64) {
	t.Helper()
	previous := speeds
	speeds = &speedBook{rates: map[string]speedReading{}}
	for node, rate := range rates {
		speeds.record(node, rate)
	}
	t.Cleanup(func() { speeds = previous })
}

func TestNextPickNeverLeavesAWorkingLineForAnEarlierOne(t *testing.T) {
	test := useTestPurity(t)
	for _, node := range []string{"main", "b1", "b2"} {
		test.know(node, "1.1.1.1", time.Minute, ipVerdict{Type: "residential"})
	}
	group := members(stubMember{name: "main"}, stubMember{name: "b1"}, stubMember{name: "b2"})
	long := map[string]time.Duration{"main": time.Hour, "b1": time.Hour}

	if got := pickWith(group, "", "b2", 0, long, purityGood); got != "b2" {
		t.Errorf("picked %q, want the working line kept, not a return to the main one", got)
	}
}

func TestAutoPickGroupsFindsTheHostsUrlTestGroups(t *testing.T) {
	proxies := map[string]constant.Proxy{
		slothPickGroup:                       stubMember{kind: constant.URLTest},
		appPickGroupPrefix + "com.example.a": stubMember{kind: constant.URLTest},
		appPickGroupPrefix + "com.example.b": stubMember{kind: constant.Selector},
		"Auto":                               stubMember{kind: constant.URLTest},
	}

	want := []string{slothPickGroup, appPickGroupPrefix + "com.example.a"}
	if got := autoPickGroups(proxies); !reflect.DeepEqual(got, want) {
		t.Errorf("groups = %v, want %v", got, want)
	}
}

func TestNextPickChecksAMemberNotYetKnown(t *testing.T) {
	test := useTestPurity(t)

	got := pickWith(members(stubMember{name: "x", delay: math.MaxUint16}), "", "", 0, nil, purityGood)

	if got != "" {
		t.Errorf("picked %q, want none", got)
	}
	test.settle(t)
	if test.askedFor("x") != 1 {
		t.Error("an unchecked member was not checked")
	}
}

func TestNextPickTakesNormalNodesWhereTheFloorAllows(t *testing.T) {
	test := useTestPurity(t)
	test.know("dc1", "1.1.1.1", time.Minute, ipVerdict{Type: "hosting"})
	test.know("dc2", "1.1.1.1", time.Minute, ipVerdict{Type: "hosting"})
	test.know("home", "3.3.3.3", time.Minute, ipVerdict{Type: "residential"})
	group := members(stubMember{name: "dc1"}, stubMember{name: "dc2"}, stubMember{name: "home"})

	if got := pickWith(group, "", "", 0, nil, purityNormal); got != "home" {
		t.Errorf("started on %q, want a good node ahead of the normal ones", got)
	}
	if got := pickWith(group[:2], "", "", 0, nil, purityNormal); got != "dc1" {
		t.Errorf("started on %q, want the first normal node with no good one", got)
	}
	if got := pickWith(group[:2], "", "", 0, nil, purityGood); got != "" {
		t.Errorf("started on %q, want none under a good floor", got)
	}
	if got := pickWith(group[:2], "", "dc1", 0, nil, purityNormal); got != "dc1" {
		t.Errorf("picked %q, want the normal node in use kept", got)
	}
	down := members(stubMember{name: "dc1", dead: true}, stubMember{name: "dc2"})
	if got := pickWith(down, "", "dc1", leaveDeadAfter, nil, purityNormal); got != "dc2" {
		t.Errorf("picked %q, want the normal stand-in", got)
	}
}

func TestSteerMovesTheLineAndLeavesTheUrlTestGroupOnIt(t *testing.T) {
	keepTunnel(t)
	home := t.TempDir()
	previous := constant.Path.HomeDir()
	constant.SetHomeDir(home)
	t.Cleanup(func() { constant.SetHomeDir(previous) })
	profile := `proxies:
  - {name: a, type: socks5, server: 127.0.0.1, port: 1080}
  - {name: b, type: socks5, server: 127.0.0.1, port: 1081}
proxy-groups:
  - {name: g, type: select, proxies: [a]}
rules:
  - MATCH,g
x-sloth-fastest: {name: Sloth Pick, type: url-test, proxies: [a, b]}
`
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(profile), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := loadSetupConfig(&SetupParams{})
	if err != nil {
		t.Fatalf("loadSetupConfig = %v", err)
	}
	tunnel.UpdateProxies(cfg.Proxies, cfg.Providers)
	test := useTestPurity(t)
	test.know("a", "1.1.1.1", time.Minute, ipVerdict{Type: "residential"})
	test.know("b", "1.1.1.1", time.Minute, ipVerdict{Type: "residential"})
	alive := map[string]bool{"a": true, "b": true}
	previousTest := testMembers
	testMembers = func(members []constant.Proxy, url string) {
		for _, member := range members {
			status := 204
			if !alive[member.Name()] {
				status = 500
			}
			server := probeServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
			_, _ = member.URLTest(context.Background(), server.URL, steerTestStatus("/generate_204"))
			_ = url
		}
	}
	t.Cleanup(func() { testMembers = previousTest })

	s := &steerer{poke: make(chan struct{}, 1), started: true}
	s.reset(cfg.Proxies)
	if !reflect.DeepEqual(s.groups, []string{slothPickGroup}) {
		t.Fatalf("groups = %v, want the picks group", s.groups)
	}
	line, members := lineMembers(slothPickGroup)
	if line == nil || len(members) != 2 {
		t.Fatalf("line = %v with %d members, want both nodes", line, len(members))
	}
	s.steer()
	if got := line.Now(); got != "a" {
		t.Errorf("line on %q, want the main line", got)
	}
	if got := finalNode(cfg.Proxies[slothPickGroup], &constant.Metadata{}).Name(); got != "a" {
		t.Errorf("the picks group leads to %q, want the line's node", got)
	}

	alive["a"] = false
	s.tested = map[string]time.Time{}
	s.steer()
	if members[0].AliveForTestUrl(urlTestURL(mustURLTest(t, cfg.Proxies[slothPickGroup]))) {
		t.Fatal("the main line still counts as up after a failed check")
	}
	if got := finalNode(cfg.Proxies[slothPickGroup], &constant.Metadata{}).Name(); got != "a" {
		t.Errorf("one failed check moved traffic to %q, want it kept on the main line", got)
	}
}

func mustURLTest(t *testing.T, proxy constant.Proxy) *outboundgroup.URLTest {
	t.Helper()
	group, ok := adapterAs[*outboundgroup.URLTest](proxy)
	if !ok {
		t.Fatal("not a url-test group")
	}
	return group
}

func TestNextPickLeavesANodeThatStaysSlowForOneOnTheSameAddress(t *testing.T) {
	test := useTestPurity(t)
	for _, node := range []string{"main", "b1", "b2"} {
		test.know(node, "1.1.1.1", time.Minute, ipVerdict{Type: "residential"})
	}
	test.know("other", "2.2.2.2", time.Minute, ipVerdict{Type: "residential"})
	group := members(
		stubMember{name: "main", dead: true},
		stubMember{name: "b1", delay: 120},
		stubMember{name: "b2", delay: 950},
	)

	if got := pickWith(group, "", "b2", leaveSlowAfter-time.Second, nil, purityGood); got != "b2" {
		t.Errorf("picked %q, want a node slow for a short while kept", got)
	}
	if got := pickWith(group, "", "b2", leaveSlowAfter, nil, purityGood); got != "b1" {
		t.Errorf("picked %q, want the stand-in just back, with no wait, the main line still down", got)
	}
	elsewhere := members(stubMember{name: "other", delay: 50}, stubMember{name: "b2", delay: 950})
	if got := pickWith(elsewhere, "", "b2", time.Hour, nil, purityGood); got != "b2" {
		t.Errorf("picked %q, want a slow node kept over a change of address", got)
	}
	laggards := members(stubMember{name: "b1", delay: 2000}, stubMember{name: "b2", delay: 950})
	if got := pickWith(laggards, "", "b2", time.Hour, nil, purityGood); got != "b2" {
		t.Errorf("picked %q, want no move to a node as slow", got)
	}
}

func TestNextPickLeavesANodeRatedSlowAndPassesOverOthersSo(t *testing.T) {
	test := useTestPurity(t)
	for _, node := range []string{"main", "b1", "b2"} {
		test.know(node, "1.1.1.1", time.Minute, ipVerdict{Type: "residential"})
	}
	group := members(stubMember{name: "main", delay: 100}, stubMember{name: "b1", delay: 100}, stubMember{name: "b2", delay: 100})
	health := map[string]memberHealth{
		"main": {alive: true, okFor: time.Hour},
		"b1":   {alive: true, okFor: time.Hour},
		"b2":   {alive: true, okFor: time.Hour},
	}
	rated := func(slow ...string) func(string) bool {
		return func(name string) bool { return slices.Contains(slow, name) }
	}

	if got := nextPick(group, "", "main", health, purityGood, rated("main")); got != "b1" {
		t.Errorf("picked %q, want the first stand-in once the main line downloads too slowly", got)
	}
	if got := nextPick(group, "", "main", health, purityGood, rated("main", "b1")); got != "b2" {
		t.Errorf("picked %q, want a stand-in rated slow passed over", got)
	}
	if got := nextPick(group, "", "main", health, purityGood, rated("main", "b1", "b2")); got != "main" {
		t.Errorf("picked %q, want the node kept when every other is as slow", got)
	}
}

func TestHealthTimesHowLongAMemberHasBeenBadOrGood(t *testing.T) {
	s := &steerer{bad: map[string]time.Time{}, up: map[string]time.Time{}}
	start := time.Unix(1000, 0)
	slow := members(stubMember{name: "a", delay: 950}, stubMember{name: "b", delay: 100}, stubMember{name: "c", dead: true})

	s.healthLocked("g", slow, "", start)
	health := s.healthLocked("g", slow, "", start.Add(time.Minute))

	if got := health["a"]; !got.alive || !got.slow || got.badFor != time.Minute {
		t.Errorf("a slow member = %+v, want it bad for a minute", got)
	}
	if got := health["b"]; !got.ok() || got.okFor != time.Minute {
		t.Errorf("a prompt member = %+v, want it good for a minute", got)
	}
	if got := health["c"]; got.alive || got.badFor != time.Minute {
		t.Errorf("a dead member = %+v, want it bad for a minute", got)
	}
	back := members(stubMember{name: "a", delay: 100})
	if got := s.healthLocked("g", back, "", start.Add(2*time.Minute))["a"]; !got.ok() || got.okFor != 0 {
		t.Errorf("a member just back = %+v, want its good time started anew", got)
	}
}

func TestTheNodeInUseIsRatedWhenTakenUpAndThenAtIntervals(t *testing.T) {
	s := &steerer{rated: map[string]ratedNode{}}
	start := time.Unix(1000, 0)

	if !s.rateDueLocked("g", "a", start, false) {
		t.Error("a node just taken up was not rated")
	}
	if s.rateDueLocked("g", "a", start.Add(autoSpeedEvery-time.Second), false) {
		t.Error("a node was rated again before its time")
	}
	if !s.rateDueLocked("g", "b", start.Add(time.Minute), false) {
		t.Error("the node moved to was not rated")
	}
	if !s.rateDueLocked("g", "b", start.Add(time.Minute+autoSpeedEvery), false) {
		t.Error("a node long in use was not rated again")
	}
	later := start.Add(time.Minute + autoSpeedEvery)
	if s.rateDueLocked("g", "b", later.Add(speedKeepAll-time.Second), true) {
		t.Error("a node was rated at the usual pace though every one on its address is slow")
	}
	if s.rateDueLocked("g", "", start, false) {
		t.Error("no node was rated")
	}
}

func useSlowRates(t *testing.T, good ...string) {
	t.Helper()
	previous := slowRateOf
	slowRateOf = func(node string) int64 {
		if slices.Contains(good, node) {
			return slowRateGood
		}
		return slowRate
	}
	t.Cleanup(func() { slowRateOf = previous })
}

func TestSpeedBookHoldsANodeSlowUntilItIsRatedAgain(t *testing.T) {
	useSlowRates(t, "home")
	long := time.Now().Add(-24 * time.Hour)
	book := &speedBook{rates: map[string]speedReading{
		"slow":  {rate: slowRate - 1, at: long},
		"quick": {rate: slowRate, at: long},
		"home":  {rate: slowRateGood, at: long},
		"crawl": {rate: slowRateGood - 1, at: long},
	}}
	slowRateOf = func(node string) int64 {
		if node == "home" || node == "crawl" {
			return slowRateGood
		}
		return slowRate
	}

	if !book.slow("slow") || book.slow("quick") || book.slow("unrated") {
		t.Errorf("slow = %v quick = %v unrated = %v, want a reading to stand however old", book.slow("slow"), book.slow("quick"), book.slow("unrated"))
	}
	if book.slow("home") || !book.slow("crawl") {
		t.Errorf("home = %v crawl = %v, want a good node held to the lower rate", book.slow("home"), book.slow("crawl"))
	}
}

func TestASlowNodeComesDueForRatingOnceAndStartsItsWaitAnew(t *testing.T) {
	useSlowRates(t)
	now := time.Unix(100000, 0)
	book := &speedBook{rates: map[string]speedReading{
		"slow":  {rate: 1, at: now.Add(-speedKeep)},
		"fresh": {rate: 1, at: now.Add(-speedKeep + time.Second)},
		"quick": {rate: slowRate, at: now.Add(-24 * time.Hour)},
	}}

	if !book.due("slow", speedKeep, now) {
		t.Error("a slow node that has waited was not due")
	}
	if book.due("slow", speedKeep, now.Add(time.Minute)) {
		t.Error("a node just taken for rating was due again")
	}
	if book.due("slow", speedKeepAll, now.Add(speedKeep)) {
		t.Error("a node was due at the usual wait though told to wait longer")
	}
	if book.due("fresh", speedKeep, now) || book.due("quick", speedKeep, now) || book.due("unrated", speedKeep, now) {
		t.Error("a node not yet waited out, not slow, or never rated was due")
	}
	if !book.slow("slow") {
		t.Error("a node taken for rating stopped counting as slow before its rating came in")
	}
}

func TestEverySlowLooksOnlyAtTheAddressInUse(t *testing.T) {
	useSlowRates(t)
	test := useTestPurity(t)
	for _, node := range []string{"a", "b"} {
		test.know(node, "1.1.1.1", time.Minute, ipVerdict{Type: "hosting"})
	}
	test.know("other", "2.2.2.2", time.Minute, ipVerdict{Type: "hosting"})
	previous := speeds
	t.Cleanup(func() { speeds = previous })
	group := members(stubMember{name: "a"}, stubMember{name: "b"}, stubMember{name: "other"})
	rated := func(rates map[string]int64) {
		speeds = &speedBook{rates: map[string]speedReading{}}
		for node, rate := range rates {
			speeds.rates[node] = speedReading{rate: rate, at: time.Now()}
		}
	}

	rated(map[string]int64{"a": 1, "b": 1})
	if !everySlow(group, "a") {
		t.Error("every node on the address is slow, a quick one elsewhere aside")
	}
	rated(map[string]int64{"a": 1})
	if everySlow(group, "a") {
		t.Error("a node on the address not yet rated counted as slow")
	}
	rated(map[string]int64{"b": 1})
	if everySlow(group, "a") {
		t.Error("the node in use is not slow")
	}
}

func TestAMoveIsMadeOnlyOnceTheNodeIsSeenToLeaveByTheSameAddress(t *testing.T) {
	test := useTestPurity(t)
	test.know("a", "1.1.1.1", time.Minute, ipVerdict{Type: "residential"})
	test.know("b", "1.1.1.1", time.Minute, ipVerdict{Type: "residential"})
	previous := lookupNodeExit
	t.Cleanup(func() { lookupNodeExit = previous })
	seen := ""
	lookupNodeExit = func(string) nodeExit { return nodeExit{ip: seen} }

	seen = "1.1.1.1"
	if !sameExitNow("a", "b") {
		t.Error("a node seen on the same address was refused")
	}
	seen = "9.9.9.9"
	if sameExitNow("a", "b") {
		t.Error("a node whose address has changed since its record was taken")
	}
	seen = ""
	if sameExitNow("a", "b") {
		t.Error("a node whose address could not be seen was taken")
	}
	if sameExitNow("unknown", "b") {
		t.Error("a move was made from a node of no known address")
	}
	if !sameExitNow("", "b") {
		t.Error("the first pick, with nothing in use, was refused")
	}
}

func TestPreparePutsARebuiltLineBackOnTheNodeInUse(t *testing.T) {
	keepTunnel(t)
	home := t.TempDir()
	previous := constant.Path.HomeDir()
	constant.SetHomeDir(home)
	t.Cleanup(func() { constant.SetHomeDir(previous) })
	profile := `proxies:
  - {name: a, type: socks5, server: 127.0.0.1, port: 1080}
  - {name: b, type: socks5, server: 127.0.0.1, port: 1081}
proxy-groups:
  - {name: g, type: select, proxies: [a]}
rules:
  - MATCH,g
` + fastestGroupKey + `: {name: Sloth Pick, type: url-test, proxies: [a, b]}
`
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(profile), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := loadSetupConfig(&SetupParams{})
	if err != nil {
		t.Fatalf("loadSetupConfig = %v", err)
	}
	line, ok := adapterAs[*outboundgroup.Selector](cfg.Proxies[lineOf(slothPickGroup)])
	if !ok || line.Now() != "a" {
		t.Fatalf("line = %v, want a fresh one on its first member", line)
	}

	s := &steerer{pinned: map[string]string{slothPickGroup: "b"}, lead: map[string]string{slothPickGroup: "a"}}
	s.prepare(cfg.Proxies)
	if got := line.Now(); got != "b" {
		t.Errorf("line on %q before it takes traffic, want the node in use", got)
	}

	s = &steerer{pinned: map[string]string{slothPickGroup: "b"}, lead: map[string]string{slothPickGroup: "b"}}
	_ = line.Set("a")
	s.prepare(cfg.Proxies)
	if got := line.Now(); got != "a" {
		t.Errorf("line on %q, want the new main line left to be taken up", got)
	}
}

// steerHarness loads a picks group of the given nodes, all up and all known
// good on one address, with checks and address lookups under the test's hand.
type steerHarness struct {
	s     *steerer
	line  *outboundgroup.Selector
	alive map[string]bool
	exits map[string]string
	test  *testPurity
}

func newSteerHarness(t *testing.T, nodes ...string) *steerHarness {
	t.Helper()
	keepTunnel(t)
	home := t.TempDir()
	previous := constant.Path.HomeDir()
	constant.SetHomeDir(home)
	t.Cleanup(func() { constant.SetHomeDir(previous) })
	var proxies strings.Builder
	for i, node := range nodes {
		fmt.Fprintf(&proxies, "  - {name: %s, type: socks5, server: 127.0.0.1, port: %d}\n", node, 1080+i)
	}
	profile := "proxies:\n" + proxies.String() + "proxy-groups:\n  - {name: g, type: select, proxies: [" + nodes[0] + "]}\nrules:\n  - MATCH,g\n" +
		fastestGroupKey + ": {name: Sloth Pick, type: url-test, proxies: [" + strings.Join(nodes, ", ") + "]}\n"
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(profile), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := loadSetupConfig(&SetupParams{})
	if err != nil {
		t.Fatalf("loadSetupConfig = %v", err)
	}
	tunnel.UpdateProxies(cfg.Proxies, cfg.Providers)
	h := &steerHarness{alive: map[string]bool{}, exits: map[string]string{}, test: useTestPurity(t)}
	for _, node := range nodes {
		h.alive[node], h.exits[node] = true, "1.1.1.1"
	}
	previousTest, previousCheck, previousExit, previousSpeeds := testMembers, memberCheck, lookupNodeExit, speeds
	previousSpawn := spawn
	spawn = func(func()) {}
	t.Cleanup(func() { spawn = previousSpawn })
	speeds = &speedBook{rates: map[string]speedReading{}}
	testMembers = func([]constant.Proxy, string) {}
	memberCheck = func(member constant.Proxy, _ string) (bool, uint16) {
		if !h.alive[member.Name()] {
			return false, math.MaxUint16
		}
		return true, 100
	}
	lookupNodeExit = func(node string) nodeExit { return nodeExit{ip: h.exits[node]} }
	t.Cleanup(func() {
		testMembers, memberCheck, lookupNodeExit, speeds = previousTest, previousCheck, previousExit, previousSpeeds
	})
	h.s = &steerer{poke: make(chan struct{}, 8), started: true}
	h.s.reset(cfg.Proxies)
	h.s.rated[slothPickGroup] = ratedNode{node: nodes[0], at: time.Now()}
	h.line, _ = lineMembers(slothPickGroup)
	return h
}

func (h *steerHarness) knowAll(t *testing.T, kind string, nodes ...string) {
	t.Helper()
	for _, node := range nodes {
		h.test.know(node, h.exits[node], time.Minute, ipVerdict{Type: kind})
	}
}

// steer runs one round with a fresh check of every member; the one in use,
// when down, has been so for long enough to be left.
func (h *steerHarness) steer() {
	h.s.mu.Lock()
	h.s.tested = map[string]time.Time{}
	for key := range h.s.bad {
		h.s.bad[key] = time.Now().Add(-time.Hour)
	}
	h.s.mu.Unlock()
	h.s.steer()
}

func TestSteerPassesOverAStandInWhoseAddressIsNoLongerTheSame(t *testing.T) {
	for name, seen := range map[string]string{"changed": "9.9.9.9", "not to be seen": ""} {
		t.Run(name, func(t *testing.T) {
			h := newSteerHarness(t, "main", "b1", "b2")
			h.knowAll(t, "residential", "main", "b1", "b2")
			h.steer()
			if got := h.line.Now(); got != "main" {
				t.Fatalf("line on %q, want the main line to start with", got)
			}

			h.alive["main"] = false
			h.exits["b1"] = seen
			h.steer()
			h.steer()

			if got := h.line.Now(); got != "b2" {
				t.Errorf("line on %q, want the second stand-in in the round the first was refused", got)
			}
			if seen != "" && purity.exitOf("b1") == "1.1.1.1" {
				t.Error("the first stand-in kept its old address on record")
			}
		})
	}
}

func TestSteerTakesNoNodeAsInUseBeforeAnyIsKnownClean(t *testing.T) {
	h := newSteerHarness(t, "dc", "home")
	h.exits["dc"], h.exits["home"] = "4.4.4.4", "1.1.1.1"

	h.steer()
	if pin, ok := h.s.pinned[slothPickGroup]; ok {
		t.Fatalf("%q taken as in use while no node is known clean", pin)
	}

	h.test.know("dc", "4.4.4.4", time.Minute, ipVerdict{Type: "hosting"})
	h.test.know("home", "1.1.1.1", time.Minute, ipVerdict{Type: "residential"})
	h.steer()
	if got := h.line.Now(); got != "home" {
		t.Errorf("line on %q, want the first clean node, not the first member held to its address", got)
	}
}

type lineTracker struct {
	statistic.Tracker
	info   *statistic.TrackerInfo
	closed bool
}

func (c *lineTracker) ID() string                   { return c.info.UUID.String() }
func (c *lineTracker) Info() *statistic.TrackerInfo { return c.info }
func (c *lineTracker) Close() error                 { c.closed = true; return nil }

func track(t *testing.T, metadata *constant.Metadata, chain ...string) *lineTracker {
	t.Helper()
	id, _ := uuid.NewV4()
	if metadata == nil {
		metadata = &constant.Metadata{}
	}
	tracker := &lineTracker{info: &statistic.TrackerInfo{UUID: id, Metadata: metadata, Chain: chain}}
	statistic.DefaultManager.Join(tracker)
	t.Cleanup(func() { statistic.DefaultManager.Leave(tracker) })
	return tracker
}

func TestSteerClosesWhatIsOpenOnAFailingNodeAndOnThatLineOnly(t *testing.T) {
	h := newSteerHarness(t, "main", "b1")
	h.knowAll(t, "residential", "main", "b1")
	h.steer()
	line := lineOf(slothPickGroup)
	own := track(t, nil, "main", line, slothPickGroup, "g")
	otherLine := track(t, nil, "main", lineOf(appPickGroupPrefix+"Muse"), appPickGroupPrefix+"Muse")
	direct := track(t, nil, "main", "g")
	otherNode := track(t, nil, "b1", line, slothPickGroup)

	h.alive["main"] = false
	h.steer()
	h.steer()

	if got := h.line.Now(); got != "b1" {
		t.Fatalf("line on %q, want the stand-in", got)
	}
	if !own.closed {
		t.Error("a connection left open on the failing node of this line")
	}
	if otherLine.closed || direct.closed || otherNode.closed {
		t.Errorf("closed beyond this line and that node: other line %v, picked by hand %v, other node %v", otherLine.closed, direct.closed, otherNode.closed)
	}
}

// settle makes every member steady, any lead long held, and the last move old.
func (h *steerHarness) settle() {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	long := time.Now().Add(-time.Hour)
	for key := range h.s.up {
		h.s.up[key] = long
	}
	for key := range h.s.ahead {
		h.s.ahead[key] = long
	}
	for key := range h.s.moved {
		h.s.moved[key] = long
	}
}

func TestSteerStaysOnAWorkingStandInWhenTheMainLineComesBack(t *testing.T) {
	h := newSteerHarness(t, "main", "b1")
	h.knowAll(t, "residential", "main", "b1")
	h.steer()
	h.alive["main"] = false
	h.steer()
	h.steer()
	if got := h.line.Now(); got != "b1" {
		t.Fatalf("line on %q, want the stand-in", got)
	}

	h.alive["main"] = true
	h.steer()
	h.settle()
	h.steer()

	if got := h.line.Now(); got != "b1" {
		t.Errorf("line on %q, want no return to a main line that is no faster", got)
	}
}

func TestSteerMovesToAFasterLineWithoutCuttingWhatIsOpen(t *testing.T) {
	h := newSteerHarness(t, "main", "b1")
	h.knowAll(t, "residential", "main", "b1")
	h.steer()
	h.settle()
	speeds.record("main", 1000*1000)
	speeds.record("b1", 3000*1000)
	open := track(t, nil, "main", lineOf(slothPickGroup), slothPickGroup)

	h.steer()
	if got := h.line.Now(); got != "main" {
		t.Fatalf("line on %q at the first sight of a faster one", got)
	}
	h.settle()
	h.steer()

	if got := h.line.Now(); got != "b1" {
		t.Fatalf("line on %q, want the faster one once its lead held", got)
	}
	if open.closed {
		t.Error("a connection on a working line was cut by the move to a faster one")
	}

	h.exits["main"] = "1.1.1.1"
	speeds.record("main", 9000*1000)
	speeds.record("b1", 3000*1000)
	h.steer()
	h.s.mu.Lock()
	for key := range h.s.ahead {
		h.s.ahead[key] = time.Now().Add(-time.Hour)
	}
	h.s.mu.Unlock()
	h.steer()
	if got := h.line.Now(); got != "b1" {
		t.Errorf("line on %q, want no second move within half an hour", got)
	}
}

func TestSteerNeverMovesForSpeedToAnotherAddress(t *testing.T) {
	h := newSteerHarness(t, "main", "b1")
	h.knowAll(t, "residential", "main", "b1")
	h.steer()
	h.settle()
	speeds.record("main", 1000*1000)
	speeds.record("b1", 3000*1000)
	h.steer()
	h.settle()
	h.exits["b1"] = "9.9.9.9"

	h.steer()

	if got := h.line.Now(); got != "main" {
		t.Errorf("line on %q, want no move to a node now seen on another address", got)
	}
	h.test.settle(t)
}

func TestAskingForARatingKeepsWhenTheLastOneWasTaken(t *testing.T) {
	useSlowRates(t)
	useRates(t, map[string]int64{"slow": 1000})
	taken := speeds.rates["slow"].at

	if !speeds.due("slow", 0, time.Now().Add(time.Hour)) {
		t.Fatal("a slow node was not due")
	}

	if reading, _ := speeds.reading("slow"); !reading.at.Equal(taken) {
		t.Error("asking again made an old reading look fresh")
	}
}

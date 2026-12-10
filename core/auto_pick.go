package core

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/metacubex/mihomo/adapter/outboundgroup"
	"github.com/metacubex/mihomo/common/utils"
	"github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/tunnel/statistic"
)

// The host names its picks groups so; a url-test one among them is steered to
// the fastest clean member, which url-test alone would not look for.
const (
	slothPickGroup     = "Sloth Pick"
	appPickGroupPrefix = "Sloth Pick · "
)

// The select group holding an automatic group's members.
const linePrefix = "Sloth Line"

func lineOf(group string) string {
	if rest, ok := strings.CutPrefix(group, slothPickGroup); ok {
		return linePrefix + rest
	}
	return linePrefix + " · " + group
}

var steerEvery = time.Minute

var spawn = func(work func()) { go work() }

const steerTestTimeout = 5 * time.Second

// One failed check is often the network, not the node.
const leaveDeadAfter = 2 * time.Minute

// A node that answers this late, check after check, is as good as down.
const (
	slowDelay      = 900
	leaveSlowAfter = 3 * time.Minute
)

const returnAfter = 10 * time.Minute

// How often a working line may be left for a faster one, and how far ahead
// that one must be: also 1.5 times the rate, or 60% of the delay.
const (
	moveEvery     = 30 * time.Minute
	fasterRateBy  = 200 * 1000
	fasterDelayBy = 150
	spareRateBy   = 50 * 1000
	freshRate     = 15 * time.Minute

	backupRateEvery = 2 * time.Hour
	backupRateRetry = 10 * time.Minute
)

type steerer struct {
	mu       sync.Mutex
	groups   []string
	pinned   map[string]string
	applied  map[string]bool
	bad      map[string]time.Time
	up       map[string]time.Time
	tested   map[string]time.Time
	rated    map[string]ratedNode
	ahead    map[string]time.Time
	moved    map[string]time.Time
	asked    map[string]time.Time
	backupAt time.Time
	gen      uint64
	started  bool
	poke     chan struct{}
}

var steering = &steerer{poke: make(chan struct{}, 1)}

func isPickGroup(name string) bool {
	return name == slothPickGroup || strings.HasPrefix(name, appPickGroupPrefix)
}

// A rebuilt line starts on its first member; each goes back on the node in
// use before the new groups take any traffic.
func (s *steerer) prepare(proxies map[string]constant.Proxy) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, pin := range s.pinned {
		if line, ok := adapterAs[*outboundgroup.Selector](proxies[lineOf(name)]); ok {
			_ = line.Set(pin)
		}
	}
}

func (s *steerer) reset(proxies map[string]constant.Proxy) {
	names := autoPickGroups(proxies)
	s.mu.Lock()
	pinned := map[string]string{}
	for _, name := range names {
		if pin, ok := s.pinned[name]; ok {
			pinned[name] = pin
		}
	}
	s.groups, s.pinned, s.applied = names, pinned, map[string]bool{}
	if s.bad == nil {
		s.bad, s.up, s.tested = map[string]time.Time{}, map[string]time.Time{}, map[string]time.Time{}
		s.rated = map[string]ratedNode{}
		s.ahead, s.moved, s.asked = map[string]time.Time{}, map[string]time.Time{}, map[string]time.Time{}
	}
	s.gen++
	start := len(names) > 0 && !s.started
	s.started = s.started || start
	s.mu.Unlock()
	if start {
		go s.run()
	}
	s.nudge()
}

// The address on record may be hours old, so it is looked up afresh.
func sameExitNow(current, target string) bool {
	if current == "" || target == "" {
		return true
	}
	exit := purity.exitOf(current)
	if exit == "" {
		return false
	}
	seen := lookupNodeExit(target).ip
	if seen != "" && seen != purity.exitOf(target) {
		purity.observe(target, seen)
	}
	return seen == exit
}

func lineMembers(group string) (*outboundgroup.Selector, []constant.Proxy) {
	line, ok := adapterAs[*outboundgroup.Selector](lookupProxy(lineOf(group)))
	if !ok {
		return nil, nil
	}
	return line, line.GetProxies(false)
}

func autoPickGroups(proxies map[string]constant.Proxy) []string {
	var names []string
	for name, proxy := range proxies {
		if isPickGroup(name) && proxy.Type() == constant.URLTest {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func (s *steerer) nudge() {
	select {
	case s.poke <- struct{}{}:
	default:
	}
}

func (s *steerer) run() {
	ticker := time.NewTicker(steerEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
		case <-s.poke:
		}
		s.steer()
	}
}

func (s *steerer) steer() {
	s.mu.Lock()
	names, gen := slices.Clone(s.groups), s.gen
	s.mu.Unlock()
	changed := false
	for _, name := range names {
		group, ok := adapterAs[*outboundgroup.URLTest](lookupProxy(name))
		line, members := lineMembers(name)
		if !ok || line == nil {
			continue
		}
		url := urlTestURL(group)
		s.mu.Lock()
		due := time.Since(s.tested[name]) >= steerEvery/2
		if due {
			s.tested[name] = time.Now()
		}
		s.mu.Unlock()
		if due {
			testMembers(members, url)
		}
		s.mu.Lock()
		pinned := s.pinned[name]
		if !slices.ContainsFunc(members, func(member constant.Proxy) bool { return member.Name() == pinned }) {
			pinned = ""
			delete(s.pinned, name)
		}
		applied := s.applied[name] && line.Now() == pinned
		now := time.Now()
		health := s.healthLocked(name, members, url, now)
		allSlow := everySlow(members, pinned)
		rate := s.rateDueLocked(name, pinned, now, allSlow)
		picks, failing := nextPicks(members, url, pinned, health, pickFloor(name), speeds.slow)
		if pinned == "" {
			picks = startPicks(members, health, pickFloor(name), lastLines.of(name))
		}
		var confirm []string
		backup := ""
		if !failing && applied {
			var faster string
			faster, confirm = s.fasterLocked(name, members, pinned, health, pickFloor(name), now)
			if faster != "" {
				picks = []string{faster}
			}
			backup = s.backupDueLocked(members, pinned, health, now)
		}
		s.mu.Unlock()
		if rate {
			spawn(func() { s.rateNode(pinned, url) })
		}
		for _, node := range confirm {
			spawn(func() { s.rateNode(node, url) })
		}
		if backup != "" {
			spawn(func() { s.rateBackup(backup, url) })
		}
		s.rerateSlow(members, pinned, url, allSlow, now)
		target := pinned
		for _, pick := range picks {
			if sameExitNow(pinned, pick) {
				target = pick
				break
			}
		}
		// Taken as in use unchecked, the first member would hold the line.
		if target == "" || (applied && target == pinned) {
			continue
		}
		s.mu.Lock()
		if s.gen != gen {
			s.mu.Unlock()
			return
		}
		selectMu.Lock()
		_ = line.Set(target)
		selectMu.Unlock()
		s.pinned[name] = target
		s.applied[name] = true
		lastLines.remember(name, target, purity.exitOf(target))
		if pinned != "" && target != pinned {
			s.moved[name] = now
			s.forgetAheadLocked(name)
		}
		s.mu.Unlock()
		// One left only for a faster node may finish where it is.
		if failing && pinned != "" && target != pinned {
			closeLineConnections(lineOf(name), pinned)
		}
		changed = true
	}
	if changed {
		refreshRoute()
	}
}

// The steerer checks the members itself: nothing else does while the url-test
// group holds only their line.
var testMembers = func(members []constant.Proxy, url string) {
	var wg sync.WaitGroup
	for _, member := range members {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), steerTestTimeout)
			defer cancel()
			_, _ = member.URLTest(ctx, url, steerTestStatus(url))
		}()
	}
	wg.Wait()
}

func steerTestStatus(url string) utils.IntRanges[uint16] {
	if strings.HasSuffix(url, "/generate_204") {
		return utils.IntRanges[uint16]{utils.NewRange[uint16](204, 204)}
	}
	return anyDelayTestStatus
}

type ratedNode struct {
	node string
	at   time.Time
}

func (s *steerer) rateDueLocked(group, current string, now time.Time, allSlow bool) bool {
	every := autoSpeedEvery
	if allSlow {
		every = speedKeepAll
	}
	last := s.rated[group]
	if current == "" || (last.node == current && now.Sub(last.at) < every) {
		return false
	}
	s.rated[group] = ratedNode{node: current, at: now}
	return true
}

func everySlow(members []constant.Proxy, current string) bool {
	exit := purity.exitOf(current)
	if current == "" || exit == "" || !speeds.slow(current) {
		return false
	}
	for _, member := range members {
		if purity.exitOf(member.Name()) == exit && !speeds.slow(member.Name()) {
			return false
		}
	}
	return true
}

func (s *steerer) rerateSlow(members []constant.Proxy, current, url string, allSlow bool, now time.Time) {
	keep := speedKeep
	if allSlow {
		keep = speedKeepAll
	}
	for _, member := range members {
		if name := member.Name(); name != current && speeds.due(name, keep, now) {
			spawn(func() { s.rateNode(name, url) })
		}
	}
}

// Other groups' and apps' connections through the node are not this line's.
func closeLineConnections(line, node string) {
	statistic.DefaultManager.Range(func(tracker statistic.Tracker) bool {
		chain := tracker.Info().Chain
		if len(chain) > 0 && chain[0] == node && slices.Contains(chain, line) {
			_ = tracker.Close()
		}
		return true
	})
}

func (s *steerer) rateNode(node, url string) {
	if rateForChoice(node, url) {
		s.nudge()
	}
}

var memberCheck = func(member constant.Proxy, url string) (alive bool, delay uint16) {
	return member.AliveForTestUrl(url), member.LastDelayForTestUrl(url)
}

// How a member fares at each check, and for how long without a change.
type memberHealth struct {
	alive  bool
	slow   bool
	delay  uint16
	badFor time.Duration
	okFor  time.Duration
}

func (h memberHealth) ok() bool { return h.alive && !h.slow }

func (s *steerer) healthLocked(group string, members []constant.Proxy, url string, now time.Time) map[string]memberHealth {
	health := make(map[string]memberHealth, len(members))
	for _, member := range members {
		key := group + "\x00" + member.Name()
		alive, delay := memberCheck(member, url)
		state := memberHealth{alive: alive, slow: alive && delay >= slowDelay, delay: delay}
		since, lapsed := s.up, s.bad
		if !state.ok() {
			since, lapsed = s.bad, s.up
		}
		delete(lapsed, key)
		if _, ok := since[key]; !ok {
			since[key] = now
		}
		if state.ok() {
			state.okFor = now.Sub(since[key])
		} else {
			state.badFor = now.Sub(since[key])
		}
		health[member.Name()] = state
	}
	return health
}

func nextPick(members []constant.Proxy, url, current string, health map[string]memberHealth, floor purityLevel, slowRated func(string) bool) string {
	if picks, _ := nextPicks(members, url, current, health, floor, slowRated); len(picks) > 0 {
		return picks[0]
	}
	return current
}

// The members to move to, best first; none means a stay.
func nextPicks(members []constant.Proxy, url, current string, health map[string]memberHealth, floor purityLevel, slowRated func(string) bool) (picks []string, failing bool) {
	at := slices.IndexFunc(members, func(member constant.Proxy) bool { return member.Name() == current })
	if at < 0 {
		if first := firstClean(members, url, floor); first != "" {
			picks = []string{first}
		}
		return picks, false
	}
	level := purity.levelOf(current)
	clean := level == purityUnknown || passes(level, floor)
	own := health[current]
	dead := !own.alive && own.badFor >= leaveDeadAfter
	broken := !clean || dead || own.badFor >= leaveSlowAfter
	failing = broken || slowRated(current)
	// Sites see the address, so no move ever changes it.
	exit := purity.exitOf(current)
	if exit == "" || !failing {
		return nil, failing
	}
	var spare []string
	for i, member := range members {
		name := member.Name()
		state := health[name]
		if i == at || !state.alive || !passes(purity.levelOf(name), floor) || purity.exitOf(name) != exit {
			continue
		}
		switch {
		case state.ok() && !slowRated(name):
			picks = append(picks, name)
		case broken && (state.ok() || dead || !clean), !broken && farFaster(name, current):
			spare = append(spare, name)
		}
	}
	// With none up to the mark, a line that works at all beats one that does not.
	if len(picks) == 0 {
		picks = spare
	}
	slices.SortStableFunc(picks, func(a, b string) int {
		if okA, okB := health[a].ok(), health[b].ok(); okA != okB {
			if okA {
				return -1
			}
			return 1
		}
		return steadierFirst(a, b, health)
	})
	return picks, failing
}

func farFaster(node, current string) bool {
	own, okOwn := speeds.reading(current)
	other, okOther := speeds.reading(node)
	return okOwn && okOther && other.rate >= own.rate*2 && other.rate-own.rate >= spareRateBy
}

// A rated node goes ahead of an unrated one, which goes by its delay.
func fasterFirst(a, b string, health map[string]memberHealth) int {
	ra, okA := speeds.reading(a)
	rb, okB := speeds.reading(b)
	switch {
	case okA && okB:
		return cmp.Compare(rb.rate, ra.rate)
	case okA != okB:
		if okA {
			return -1
		}
		return 1
	}
	return cmp.Compare(health[a].delay, health[b].delay)
}

func clearlyFaster(node, current string, health map[string]memberHealth) (faster, byRate bool) {
	own, okOwn := speeds.reading(current)
	other, okOther := speeds.reading(node)
	if okOwn && okOther {
		return other.rate*2 >= own.rate*3 && other.rate-own.rate >= fasterRateBy, true
	}
	mine, theirs := int(health[current].delay), int(health[node].delay)
	return health[current].alive && theirs > 0 && theirs*100 < mine*60 && mine-theirs >= fasterDelayBy, false
}

func (s *steerer) forgetAheadLocked(group string) {
	for key := range s.ahead {
		if strings.HasPrefix(key, group+"\x00") {
			delete(s.ahead, key)
		}
	}
}

// [confirm] names the nodes whose rates are too old to move on.
func (s *steerer) fasterLocked(group string, members []constant.Proxy, current string, health map[string]memberHealth, floor purityLevel, now time.Time) (pick string, confirm []string) {
	exit := purity.exitOf(current)
	if current == "" || exit == "" {
		return "", nil
	}
	var held []string
	rated := map[string]bool{}
	for _, member := range members {
		name := member.Name()
		key := group + "\x00" + name
		state := health[name]
		// Asking the level is what looks a node's address up; exitOf only reads it.
		fit := name != current && state.ok() && passes(purity.levelOf(name), floor) &&
			purity.exitOf(name) == exit && state.okFor >= returnAfter && !speeds.slow(name) &&
			stability.tierOf(name, now) <= stability.tierOf(current, now)
		faster, byRate := false, false
		if fit {
			faster, byRate = clearlyFaster(name, current, health)
		}
		if !faster {
			delete(s.ahead, key)
			continue
		}
		if _, ok := s.ahead[key]; !ok {
			s.ahead[key] = now
		}
		if now.Sub(s.ahead[key]) >= returnAfter {
			held, rated[name] = append(held, name), byRate
		}
	}
	if len(held) == 0 || now.Sub(s.moved[group]) < moveEvery {
		return "", nil
	}
	slices.SortStableFunc(held, func(a, b string) int { return steadierFirst(a, b, health) })
	pick = held[0]
	if !rated[pick] {
		return pick, nil
	}
	for _, node := range []string{current, pick} {
		if reading, _ := speeds.reading(node); now.Sub(reading.at) >= freshRate && now.Sub(s.asked[node]) >= backupRateRetry {
			s.asked[node] = now
			confirm = append(confirm, node)
		}
	}
	if len(confirm) > 0 || !s.freshLocked(now, current, pick) {
		return "", confirm
	}
	return pick, nil
}

func (s *steerer) freshLocked(now time.Time, nodes ...string) bool {
	for _, node := range nodes {
		if reading, _ := speeds.reading(node); now.Sub(reading.at) >= freshRate {
			return false
		}
	}
	return true
}

// One a round keeps the stand-ins from sharing the line while rated.
func (s *steerer) backupDueLocked(members []constant.Proxy, current string, health map[string]memberHealth, now time.Time) string {
	exit := purity.exitOf(current)
	if current == "" || exit == "" || now.Sub(s.backupAt) < steerEvery {
		return ""
	}
	due := ""
	for _, member := range members {
		name := member.Name()
		if name == current || !health[name].alive {
			continue
		}
		if purity.levelOf(name); speeds.slow(name) || purity.exitOf(name) != exit {
			continue
		}
		if now.Sub(s.asked[name]) >= backupRateEvery && (due == "" || s.asked[name].Before(s.asked[due])) {
			due = name
		}
	}
	if due != "" {
		s.asked[due], s.backupAt = now, now
	}
	return due
}

func (s *steerer) rateBackup(node, url string) {
	if rateForChoice(node, url) {
		s.nudge()
		return
	}
	s.mu.Lock()
	s.asked[node] = time.Now().Add(backupRateRetry - backupRateEvery)
	s.mu.Unlock()
}

// A group takes what its app's guard lets through, a good node ahead of the rest.
func pickFloor(group string) purityLevel {
	state := currentGuard.Load()
	if state == nil {
		return purityGood
	}
	if app, ok := strings.CutPrefix(group, appPickGroupPrefix); ok {
		if floor, guarded := state.floorOf(app); guarded {
			return floor
		}
		return purityGood
	}
	if state.all {
		return state.floor
	}
	return purityGood
}

func firstClean(members []constant.Proxy, url string, floor purityLevel) string {
	health := map[string]memberHealth{}
	for _, member := range members {
		alive, delay := memberCheck(member, url)
		health[member.Name()] = memberHealth{alive: alive, delay: delay}
	}
	if picks := startPicks(members, health, floor, lastLine{}); len(picks) > 0 {
		return picks[0]
	}
	return ""
}

// A line begins where it last was, else on the address it last left by.
func startPicks(members []constant.Proxy, health map[string]memberHealth, floor purityLevel, last lastLine) []string {
	var picks []string
	levels := map[string]purityLevel{}
	for _, member := range members {
		name := member.Name()
		level := purity.levelOf(name)
		if !health[name].alive {
			continue
		}
		// Its address is still being looked up; another must not take its place.
		if name == last.Node && level == purityUnknown {
			return nil
		}
		if level != purityUnknown && passes(level, floor) {
			picks, levels[name] = append(picks, name), level
		}
	}
	place := func(name string) int {
		switch {
		case name == last.Node:
			return 0
		case last.Exit != "" && purity.exitOf(name) == last.Exit:
			return 1
		case levels[name] == purityGood:
			return 2
		}
		return 3
	}
	slices.SortStableFunc(picks, func(a, b string) int {
		if byPlace := cmp.Compare(place(a), place(b)); byPlace != 0 {
			return byPlace
		}
		return steadierFirst(a, b, health)
	})
	return picks
}

func urlTestURL(group *outboundgroup.URLTest) string {
	var fields struct {
		TestUrl string `json:"testUrl"`
	}
	if buf, err := group.MarshalJSON(); err == nil && json.Unmarshal(buf, &fields) == nil && fields.TestUrl != "" {
		return fields.TestUrl
	}
	return defaultFastestURL
}

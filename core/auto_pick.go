package core

import (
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

const steerTestTimeout = 5 * time.Second

// One failed check is often the network, not the node.
const leaveDeadAfter = 2 * time.Minute

// A node that answers this late, check after check, is as good as down.
const (
	slowDelay      = 900
	leaveSlowAfter = 3 * time.Minute
)

// Each return cuts what is open, so a line only just back is not trusted yet.
const returnAfter = 10 * time.Minute

type steerer struct {
	mu      sync.Mutex
	groups  []string
	pinned  map[string]string
	applied map[string]bool
	bad     map[string]time.Time
	up      map[string]time.Time
	tested  map[string]time.Time
	rated   map[string]ratedNode
	lead    map[string]string
	gen     uint64
	started bool
	poke    chan struct{}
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
		line, ok := adapterAs[*outboundgroup.Selector](proxies[lineOf(name)])
		if !ok {
			continue
		}
		members := line.GetProxies(false)
		if len(members) == 0 || members[0].Name() != s.lead[name] {
			continue
		}
		_ = line.Set(pin)
	}
}

func (s *steerer) reset(proxies map[string]constant.Proxy) {
	names := autoPickGroups(proxies)
	s.mu.Lock()
	pinned, lead := map[string]string{}, map[string]string{}
	for _, name := range names {
		if _, members := lineMembers(name); len(members) > 0 {
			lead[name] = members[0].Name()
		}
		if pin, ok := s.pinned[name]; ok && lead[name] == s.lead[name] {
			pinned[name] = pin
		}
	}
	s.groups, s.pinned, s.lead, s.applied = names, pinned, lead, map[string]bool{}
	if s.bad == nil {
		s.bad, s.up, s.tested = map[string]time.Time{}, map[string]time.Time{}, map[string]time.Time{}
		s.rated = map[string]ratedNode{}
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
		s.mu.Unlock()
		if rate {
			go s.rateNode(pinned)
		}
		s.rerateSlow(members, pinned, allSlow, now)
		picks, failing := nextPicks(members, url, pinned, health, pickFloor(name), speeds.slow)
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
		s.mu.Unlock()
		// One left only to return to an earlier node may finish where it is.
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

func (s *steerer) rerateSlow(members []constant.Proxy, current string, allSlow bool, now time.Time) {
	keep := speedKeep
	if allSlow {
		keep = speedKeepAll
	}
	for _, member := range members {
		if name := member.Name(); name != current && speeds.due(name, keep, now) {
			go s.rateNode(name)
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

func (s *steerer) rateNode(node string) {
	if result := runSpeedTest(node, autoSpeedURL, autoSpeedDuration); result.Error == "" {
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
	badFor time.Duration
	okFor  time.Duration
}

func (h memberHealth) ok() bool { return h.alive && !h.slow }

func (s *steerer) healthLocked(group string, members []constant.Proxy, url string, now time.Time) map[string]memberHealth {
	health := make(map[string]memberHealth, len(members))
	for _, member := range members {
		key := group + "\x00" + member.Name()
		alive, delay := memberCheck(member, url)
		state := memberHealth{alive: alive, slow: alive && delay >= slowDelay}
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

// The user's order ranks the members, the main line first.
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
	failing = !clean || slowRated(current) ||
		(!own.alive && own.badFor >= leaveDeadAfter) || own.badFor >= leaveSlowAfter
	// Sites see the address, so no move ever changes it.
	exit := purity.exitOf(current)
	if exit == "" {
		return nil, failing
	}
	for i, member := range members {
		name := member.Name()
		if !failing && i >= at {
			break
		}
		if i == at || !health[name].ok() || slowRated(name) || !passes(purity.levelOf(name), floor) {
			continue
		}
		if purity.exitOf(name) != exit || (!failing && health[name].okFor < returnAfter) {
			continue
		}
		picks = append(picks, name)
	}
	return picks, failing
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
	for _, want := range []purityLevel{purityGood, purityNormal} {
		if name := firstAt(members, url, want); name != "" && passes(want, floor) {
			return name
		}
	}
	return ""
}

func firstAt(members []constant.Proxy, url string, level purityLevel) string {
	for _, member := range members {
		if alive, _ := memberCheck(member, url); alive && purity.levelOf(member.Name()) == level {
			return member.Name()
		}
	}
	return ""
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

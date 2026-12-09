package core

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/metacubex/mihomo/constant"
	"go.yaml.in/yaml/v3"
)

func TestPickHistoryAppendsAndPrunesOldSamples(t *testing.T) {
	path := filepath.Join(t.TempDir(), pickHistoryFile)
	now := time.Unix(1_800_000_000, 0)
	old := now.Add(-8 * 24 * time.Hour)

	if err := appendPickSamples(path, []pickSample{{Time: old.Unix(), Name: "a", Delay: 90}}); err != nil {
		t.Fatalf("append old = %v", err)
	}
	if err := appendPickSamples(path, []pickSample{
		{Time: now.Unix(), Name: "a", Delay: 120},
		{Time: now.Unix(), Name: "b", Delay: 0},
	}); err != nil {
		t.Fatalf("append = %v", err)
	}
	if err := prunePickHistory(path, now.Add(-pickHistoryKeep)); err != nil {
		t.Fatalf("prune = %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read = %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	want := []string{
		`{"t":1800000000,"n":"a","d":120}`,
		`{"t":1800000000,"n":"b","d":0}`,
	}
	if strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Errorf("history = %v, want %v", lines, want)
	}
}

func TestPruningAMissingHistoryIsNoError(t *testing.T) {
	if err := prunePickHistory(filepath.Join(t.TempDir(), "none.jsonl"), time.Now()); err != nil {
		t.Errorf("prune = %v", err)
	}
}

func TestLoadConfigWithBaseNamesTheGroupToRecord(t *testing.T) {
	path := writeBaseProfile(t, baseProfile)
	base, err := handleGetProfileBase(PathParams{Path: path})
	if err != nil {
		t.Fatalf("handleGetProfileBase = %v", err)
	}
	overlay := overlayOf(t, base, nil, map[string]any{
		fastestGroupKey: map[string]any{"name": "Picks", "type": "select", "proxies": []string{"a"}, "record": 180},
	})
	recordedPicksGroup, recordedPicksEvery = "", 0
	t.Cleanup(func() { recordedPicksGroup, recordedPicksEvery = "", 0 })

	if _, err := loadConfigWithBase(
		&SetupBase{Path: path, Overlay: overlay},
		filepath.Join(t.TempDir(), "config.yaml"),
	); err != nil {
		t.Fatalf("loadConfigWithBase = %v", err)
	}
	if recordedPicksGroup != "Picks" || recordedPicksEvery != 3*time.Hour {
		t.Errorf("recorded = %q every %v, want Picks every 3h", recordedPicksGroup, recordedPicksEvery)
	}
}

func TestARecordIsDueOnlyOnceItsIntervalHasPassed(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	r := &pickRecorder{group: "Picks", every: 3 * time.Hour, recorded: start}

	if got := r.due(start.Add(2 * time.Hour)); got != "" {
		t.Errorf("due after 2h = %q, want nothing", got)
	}
	if got := r.due(start.Add(3 * time.Hour)); got != "Picks" {
		t.Errorf("due after 3h = %q, want Picks", got)
	}
	if got := r.due(start.Add(3*time.Hour + time.Minute)); got != "" {
		t.Errorf("due right after a record = %q, want nothing", got)
	}
}

func TestTheLastSampleIsReadBackFromTheHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), pickHistoryFile)
	if err := appendPickSamples(path, []pickSample{{Time: 100, Name: "a"}, {Time: 300, Name: "b"}}); err != nil {
		t.Fatalf("append = %v", err)
	}
	if got := lastPickSample(path); got.Unix() != 300 {
		t.Errorf("last = %v, want 300", got.Unix())
	}
	if got := lastPickSample(filepath.Join(t.TempDir(), "none")); !got.IsZero() {
		t.Errorf("last of nothing = %v, want zero", got)
	}
}

func recordedNames(nodes []constant.Proxy) []string {
	names := make([]string, len(nodes))
	for i, node := range nodes {
		names[i] = node.Name()
	}
	return names
}

func TestAnAutomaticGroupIsRecordedByTheNodesInItsLine(t *testing.T) {
	a, b := namedProxy("a"), namedProxy("b")
	line := selectorOver(t, lineOf(slothPickGroup), a, b)
	proxies := map[string]constant.Proxy{
		"a": a, "b": b,
		lineOf(slothPickGroup): line,
		slothPickGroup:         selectorOver(t, slothPickGroup, line),
	}

	if got := recordedNames(recordedNodes(proxies, slothPickGroup)); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("recorded %v, want the nodes themselves, not the line that holds them", got)
	}
}

func TestAHandPickedGroupIsRecordedByItsOwnNodes(t *testing.T) {
	a, b := namedProxy("a"), namedProxy("b")
	proxies := map[string]constant.Proxy{"a": a, "b": b, slothPickGroup: selectorOver(t, slothPickGroup, a, b)}

	if got := recordedNames(recordedNodes(proxies, slothPickGroup)); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("recorded %v, want both nodes", got)
	}
}

func TestEachAppsOwnPicksAreRecordedOnceEach(t *testing.T) {
	a, b, c := namedProxy("a"), namedProxy("b"), namedProxy("c")
	muse, chat := appPickGroupPrefix+"Muse", appPickGroupPrefix+"Chat"
	museLine := selectorOver(t, lineOf(muse), b, c)
	proxies := map[string]constant.Proxy{
		"a": a, "b": b, "c": c,
		slothPickGroup: selectorOver(t, slothPickGroup, a, b),
		lineOf(muse):   museLine,
		muse:           selectorOver(t, muse, museLine),
		chat:           selectorOver(t, chat, a),
		"Other":        selectorOver(t, "Other", namedProxy("d")),
	}

	if got := recordedNames(recordedNodes(proxies, slothPickGroup)); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Errorf("recorded %v, want every picked node once and no other group's", got)
	}
}

func TestAppsOwnPicksAreRecordedWithNoPicksForTheRest(t *testing.T) {
	a := namedProxy("a")
	muse := appPickGroupPrefix + "Muse"
	proxies := map[string]constant.Proxy{"a": a, muse: selectorOver(t, muse, a)}

	if got := recordedNames(recordedNodes(proxies, slothPickGroup)); !slices.Equal(got, []string{"a"}) {
		t.Errorf("recorded %v, want the app's node", got)
	}
}

func TestAppRoutesAskForARecordWhenThePicksDoNot(t *testing.T) {
	recordedPicksGroup, recordedPicksEvery = "", 0
	t.Cleanup(func() { recordedPicksGroup, recordedPicksEvery = "", 0 })
	var root yaml.Node
	profile := "proxies: [{name: a, type: direct}]\nproxy-groups: []\n" +
		appRoutesKey + ": {routes: {com.muse: a}, record: 15}\n"
	if err := yaml.Unmarshal([]byte(profile), &root); err != nil {
		t.Fatal(err)
	}

	applyRoutes(root.Content[0], nil)

	if recordedPicksGroup != slothPickGroup || recordedPicksEvery != 15*time.Minute {
		t.Errorf("recorded = %q every %v, want the picks every 15m", recordedPicksGroup, recordedPicksEvery)
	}
}

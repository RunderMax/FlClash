package core

import (
	"net/http"
	"testing"
)

func failing(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusBadGateway)
}

func serving(size int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, size))
	}
}

// useSpeedSources points the automatic rating at local sources through
// "node-a", which answers the check or not as [answers] says.
func useSpeedSources(t *testing.T, answers bool, sources ...http.HandlerFunc) *int {
	t.Helper()
	withProbeProxies(t, "node-a")
	useSlowRates(t)
	urls, check, book := autoSpeedURLs, nodeAnswers, speeds
	asked := 0
	autoSpeedURLs = nil
	for _, source := range sources {
		handler := source
		server := probeServer(t, func(w http.ResponseWriter, r *http.Request) {
			asked++
			handler(w, r)
		})
		autoSpeedURLs = append(autoSpeedURLs, server.URL)
	}
	nodeAnswers = func(string, string) bool { return answers }
	speeds = &speedBook{rates: map[string]speedReading{}}
	t.Cleanup(func() { autoSpeedURLs, nodeAnswers, speeds = urls, check, book })
	return &asked
}

func TestADownloadThatFailsOnEverySourceCountsAsSlow(t *testing.T) {
	asked := useSpeedSources(t, true, failing, failing)

	if !rateForChoice("node-a", "") {
		t.Fatal("the failure was not taken as a reading")
	}
	if *asked != 2 {
		t.Errorf("asked %d sources, want both", *asked)
	}
	if !speeds.slow("node-a") {
		t.Error("a node no download gets through is not held slow")
	}
}

func TestOneSourceDownDoesNotCountAgainstTheNode(t *testing.T) {
	useSpeedSources(t, true, failing, serving(2<<20))

	if !rateForChoice("node-a", "") {
		t.Fatal("the second source's reading was not taken")
	}
	if reading := speeds.rates["node-a"]; reading.rate <= 0 || speeds.slow("node-a") {
		t.Errorf("reading = %+v, want the second source's rate", reading)
	}
}

func TestAWorkingFirstSourceIsTheOnlyOneAsked(t *testing.T) {
	asked := useSpeedSources(t, true, serving(2<<20), serving(2<<20))

	rateForChoice("node-a", "")

	if *asked != 1 {
		t.Errorf("asked %d sources, want one", *asked)
	}
}

func TestANodeThatNoLongerAnswersIsLeftToTheDeadRule(t *testing.T) {
	useSpeedSources(t, false, failing, failing)

	if rateForChoice("node-a", "") {
		t.Error("a dead node or a network that is down was read as a speed")
	}
	if _, rated := speeds.rates["node-a"]; rated {
		t.Error("a reading was kept for a node that does not answer")
	}
}

func TestAMeteredNetworkIsNeverReadAsSlow(t *testing.T) {
	asked := useSpeedSources(t, true, failing, failing)
	free := onFreeNetwork
	onFreeNetwork = func() bool { return false }
	t.Cleanup(func() { onFreeNetwork = free })

	if rateForChoice("node-a", "") || *asked != 0 || len(speeds.rates) != 0 {
		t.Errorf("asked %d sources and kept %v on a metered network", *asked, speeds.rates)
	}
}

func TestABusySpeedSlotIsNeverReadAsSlow(t *testing.T) {
	asked := useSpeedSources(t, true, failing, failing)
	previous := speedSlot
	speedSlot = make(slots, 1)
	speedSlot <- struct{}{}
	t.Cleanup(func() { speedSlot = previous })

	if rateForChoice("node-a", "") || *asked != 0 || len(speeds.rates) != 0 {
		t.Errorf("asked %d sources and kept %v while another test ran", *asked, speeds.rates)
	}
}

func TestAnAutomaticTestStopsAtItsByteCap(t *testing.T) {
	withProbeProxies(t, "node-a")
	server := probeServer(t, serving(4<<20))

	result, tried := runSpeedTest("node-a", server.URL, autoSpeedDuration, 1<<20)

	if !tried || result.Error != "" || result.Bytes != 1<<20 {
		t.Errorf("result = %+v, want it to stop at the cap", result)
	}
}

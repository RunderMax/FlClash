package core

import (
	"context"
	"io"
	"sync"
	"time"

	"github.com/metacubex/http"
	"github.com/metacubex/mihomo/component/ca"
	"github.com/metacubex/mihomo/constant"
)

const (
	defaultSpeedURL   = "https://speed.cloudflare.com/__down?bytes=25000000"
	speedTestDuration = 8 * time.Second
	speedTestDial     = 10 * time.Second
	// The first bytes ride TCP slow start and say little of the rate.
	speedTestWarmUp = 256 * 1024
	// A phone on mobile data would pay for every test.
	speedErrorMetered = "metered"

	// The automatic choice rates the node in use and leaves one under slowRate.
	autoSpeedDuration = 4 * time.Second
	autoSpeedBytes    = 8 * 1000 * 1000
	autoSpeedEvery    = 30 * time.Minute
	slowRate          = 500 * 1000
	slowRateGood      = 150 * 1000

	speedKeep    = time.Hour
	speedKeepAll = 2 * time.Hour
)

var autoSpeedURLs = []string{
	"https://speed.cloudflare.com/__down?bytes=8000000",
	"https://cachefly.cachefly.net/10mb.test",
}

type SpeedParams struct {
	ProxyName string `json:"proxy-name"`
	Url       string `json:"url"`
}

type SpeedResult struct {
	BytesPerSecond int64  `json:"bytes-per-second"`
	Bytes          int64  `json:"bytes"`
	Error          string `json:"error,omitempty"`
}

var speedSlot = make(slots, 1)

// handleSpeedTest downloads through one node, one node at a time: two at
// once would share the line and both read low.
func handleSpeedTest(params *SpeedParams) *SpeedResult {
	url := params.Url
	if url == "" {
		url = defaultSpeedURL
	}
	result, _ := runSpeedTest(params.ProxyName, url, speedTestDuration, 0)
	return result
}

// What a node last downloaded at, for the automatic choice to leave a slow one.
type speedBook struct {
	mu    sync.Mutex
	rates map[string]speedReading
}

type speedReading struct {
	rate  int64
	at    time.Time
	asked time.Time
}

var speeds = &speedBook{rates: map[string]speedReading{}}

func (b *speedBook) record(node string, rate int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.rates[node] = speedReading{rate: rate, at: time.Now()}
}

func (b *speedBook) reading(node string) (speedReading, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	reading, ok := b.rates[node]
	return reading, ok
}

// A reading stands until the node is rated again, not until it grows old.
func (b *speedBook) slow(node string) bool {
	reading, ok := b.reading(node)
	return ok && reading.rate < slowRateOf(node)
}

func (b *speedBook) due(node string, keep time.Duration, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	reading, ok := b.rates[node]
	if !ok || reading.rate >= slowRateOf(node) || now.Sub(reading.at) < keep || now.Sub(reading.asked) < keep {
		return false
	}
	reading.asked = now
	b.rates[node] = reading
	return true
}

var slowRateOf = func(node string) int64 {
	if purity.levelOf(node) == purityGood {
		return slowRateGood
	}
	return slowRate
}

// A node that no longer answers is the dead-node rule's, not a speed of zero.
func rateForChoice(node, checkURL string) bool {
	for _, url := range autoSpeedURLs {
		result, tried := runSpeedTest(node, url, autoSpeedDuration, autoSpeedBytes)
		if result.Error == "" {
			return true
		}
		if !tried {
			return false
		}
	}
	if !nodeAnswers(node, checkURL) {
		return false
	}
	speeds.record(node, 0)
	return true
}

var nodeAnswers = func(node, url string) bool {
	proxy := lookupProxy(node)
	if proxy == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), steerTestTimeout)
	defer cancel()
	_, err := proxy.URLTest(ctx, url, steerTestStatus(url))
	return err == nil
}

// [tried] is false when no download was attempted, which says nothing of the node.
func runSpeedTest(name, url string, limit time.Duration, maxBytes int64) (result *SpeedResult, tried bool) {
	if !onFreeNetwork() {
		return &SpeedResult{Error: speedErrorMetered}, false
	}
	proxy := lookupProxy(name)
	if proxy == nil {
		return &SpeedResult{Error: probeErrorFailed}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), speedTestDial+limit)
	defer cancel()
	if !speedSlot.acquireWithin(ctx, 5*time.Minute) {
		return &SpeedResult{Error: probeErrorTimeout}, false
	}
	defer speedSlot.release()
	return downloadThrough(ctx, proxy, name, url, limit, maxBytes), true
}

func downloadThrough(ctx context.Context, proxy constant.Proxy, name, url string, limit time.Duration, maxBytes int64) *SpeedResult {
	tlsConfig, err := ca.GetTLSConfig(ca.Option{})
	if err != nil {
		return &SpeedResult{Error: probeErrorFailed}
	}
	dialer := &probeDialer{proxy: proxy}
	transport := &http.Transport{
		DialContext:         dialer.dial,
		TLSClientConfig:     tlsConfig,
		TLSHandshakeTimeout: speedTestDial,
	}
	defer transport.CloseIdleConnections()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return &SpeedResult{Error: probeErrorFailed}
	}
	request.Header.Set("User-Agent", browserUserAgent)
	response, err := (&http.Client{Transport: transport}).Do(request)
	if err != nil {
		return &SpeedResult{Error: probeErrorKind(err)}
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return &SpeedResult{Error: probeErrorFailed}
	}
	var body io.Reader = response.Body
	if maxBytes > 0 {
		body = io.LimitReader(body, maxBytes)
	}
	total, rate := measureDownload(body, limit, time.Now)
	if rate <= 0 {
		return &SpeedResult{Bytes: total, Error: probeErrorFailed}
	}
	speeds.record(name, rate)
	return &SpeedResult{Bytes: total, BytesPerSecond: rate}
}

// measureDownload reads for [limit] and rates what came after the warm-up.
func measureDownload(body io.Reader, limit time.Duration, now func() time.Time) (total, rate int64) {
	buffer := make([]byte, 64*1024)
	start := now()
	var warmAt time.Time
	var warmBytes int64
	for {
		n, err := body.Read(buffer)
		total += int64(n)
		at := now()
		if warmAt.IsZero() && total >= speedTestWarmUp {
			warmAt, warmBytes = at, total
		}
		if err != nil || at.Sub(start) >= limit {
			from, counted := start, total
			if !warmAt.IsZero() && at.Sub(warmAt) >= time.Second {
				from, counted = warmAt, total-warmBytes
			}
			elapsed := at.Sub(from)
			if elapsed <= 0 {
				return total, 0
			}
			return total, int64(float64(counted) / elapsed.Seconds())
		}
	}
}

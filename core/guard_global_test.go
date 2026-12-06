package core

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/metacubex/mihomo/config"
	"github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/rules/common"
	"github.com/metacubex/mihomo/tunnel"
)

func useGlobalOver(t *testing.T, state *guardState, node string) *config.Config {
	t.Helper()
	useGuardedTunnel(t, state)
	proxies := tunnel.Proxies()
	proxies["GLOBAL"] = selectorOver(t, "GLOBAL", proxies[node])
	proxies["REJECT"] = namedProxy("REJECT")
	proxies[guardOutbound] = namedProxy(guardOutbound)
	tunnel.UpdateProxies(proxies, nil)
	general := &config.General{}
	general.Mode = tunnel.Rule
	cfg := &config.Config{
		General:    general,
		Controller: &config.Controller{},
		Rules:      guardedRules([]constant.Rule{common.NewMatch("clean")}),
		SubRules:   map[string][]constant.Rule{"sub": guardedRules([]constant.Rule{common.NewMatch("dirty")})},
	}
	withCurrentConfig(t, cfg)
	tunnel.UpdateRules(cfg.Rules, cfg.SubRules, nil)
	return cfg
}

func switchMode(t *testing.T, mode tunnel.TunnelMode) {
	t.Helper()
	if err := updateConfig(&UpdateParams{Mode: &mode}); err != nil {
		t.Fatalf("updateConfig(%s) = %v", mode, err)
	}
}

// firstRoute is where the tunnel's rules send a connection before it dials.
func firstRoute(t *testing.T) string {
	t.Helper()
	for _, rule := range tunnel.Rules() {
		if matched, name := rule.Match(&constant.Metadata{}, constant.RuleMatchHelper{}); matched {
			return name
		}
	}
	t.Fatal("no rule matched")
	return ""
}

func TestGlobalUnderTheGuardIsStoppedBeforeItDials(t *testing.T) {
	cases := map[string]string{"dirty": guardOutbound, "unknown": guardOutbound, "clean": "GLOBAL"}
	for node, want := range cases {
		t.Run(node, func(t *testing.T) {
			useGlobalOver(t, &guardState{all: true}, node)

			switchMode(t, tunnel.Global)

			if tunnel.Mode() != tunnel.Rule {
				t.Fatalf("tunnel mode = %s, want the rules to be met", tunnel.Mode())
			}
			if got := firstRoute(t); got != want {
				t.Errorf("route = %s, want %s", got, want)
			}
			if currentConfig.General.Mode != tunnel.Global {
				t.Errorf("config mode = %s, want the mode the user chose", currentConfig.General.Mode)
			}
		})
	}
}

func TestGlobalUnderTheGuardNeverFallsThroughToDirect(t *testing.T) {
	useGlobalOver(t, &guardState{all: true}, "clean")

	switchMode(t, tunnel.Global)

	rules := tunnel.Rules()
	last := rules[len(rules)-1]
	if last.RuleType() != constant.MATCH || last.Adapter() != "REJECT" {
		t.Errorf("last rule = %s,%s, want a reject behind GLOBAL for UDP it cannot carry", last.RuleType(), last.Adapter())
	}
}

func TestLeavingGlobalBringsTheProfileRulesBack(t *testing.T) {
	cfg := useGlobalOver(t, &guardState{all: true}, "dirty")
	for _, mode := range []tunnel.TunnelMode{tunnel.Rule, tunnel.Direct} {
		switchMode(t, tunnel.Global)

		switchMode(t, mode)

		if tunnel.Mode() != mode {
			t.Errorf("tunnel mode = %s, want %s", tunnel.Mode(), mode)
		}
		if !reflect.DeepEqual(tunnel.Rules(), cfg.Rules) {
			t.Errorf("rules after %s = %v, want the profile's own", mode, tunnel.Rules())
		}
	}
	if got := firstRoute(t); got != "clean" {
		t.Errorf("route = %s, want the profile's", got)
	}
}

func TestGlobalWithoutTheGuardStaysGlobal(t *testing.T) {
	cfg := useGlobalOver(t, nil, "dirty")

	switchMode(t, tunnel.Global)

	if tunnel.Mode() != tunnel.Global {
		t.Errorf("tunnel mode = %s, want global", tunnel.Mode())
	}
	if !reflect.DeepEqual(tunnel.Rules(), cfg.Rules) {
		t.Error("the profile's rules were replaced with no guard on")
	}
}

func TestGlobalGuardsAnAppByItsOwnFloor(t *testing.T) {
	state := &guardState{floor: purityGood, apps: map[string]purityLevel{"com.guarded": purityGood}}
	useGlobalOver(t, state, "dirty")
	switchMode(t, tunnel.Global)

	for app, want := range map[string]string{"com.guarded": guardOutbound, "com.free": "GLOBAL"} {
		_, got := tunnel.Rules()[0].Match(&constant.Metadata{Process: app}, constant.RuleMatchHelper{})
		if got != want {
			t.Errorf("route of %s = %s, want %s", app, got, want)
		}
	}
}

func TestApplyHandsTheCoreGlobalAlreadyGuarded(t *testing.T) {
	cfg := useGlobalOver(t, &guardState{all: true}, "dirty")
	cfg.General.Mode = tunnel.Global
	rules := cfg.Rules

	applyRouted(cfg, func(applied *config.Config) {
		if applied.General.Mode != tunnel.Rule || applied.Rules[0].Adapter() != "GLOBAL" || len(applied.SubRules) != 0 {
			t.Errorf("applied mode %s with rules %v, want one guarded rule to GLOBAL", applied.General.Mode, applied.Rules)
		}
	})

	if cfg.General.Mode != tunnel.Global || !reflect.DeepEqual(cfg.Rules, rules) || len(cfg.SubRules) != 1 {
		t.Error("the config lost the mode or the rules the profile brought")
	}
}

func TestApplyingAGlobalProfileUnderTheGuardMeetsTheRules(t *testing.T) {
	keepTunnel(t)
	useTestPurity(t)
	home := t.TempDir()
	previousHome := constant.Path.HomeDir()
	constant.SetHomeDir(home)
	previousGuard := currentGuard.Load()
	t.Cleanup(func() {
		constant.SetHomeDir(previousHome)
		currentGuard.Store(previousGuard)
		loadedGuard = guardRequest{}
	})
	withCurrentConfig(t, nil)
	profile := `mode: global
proxies:
  - {name: a, type: socks5, server: 127.0.0.1, port: 1080}
rules:
  - MATCH,DIRECT
x-sloth-guard: {all: true}
`
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(profile), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := applyConfig(&SetupParams{}); err != nil {
		t.Fatalf("applyConfig = %v", err)
	}

	if tunnel.Mode() != tunnel.Rule || tunnel.Rules()[0].Adapter() != "GLOBAL" {
		t.Fatalf("tunnel runs %s over %v, want one guarded rule to GLOBAL", tunnel.Mode(), tunnel.Rules())
	}
	if currentConfig.General.Mode != tunnel.Global || currentConfig.Rules[0].Adapter() != "DIRECT" {
		t.Error("the config lost the mode or the rules the profile brought")
	}
	switchMode(t, tunnel.Rule)
	if got := firstRoute(t); got != "DIRECT" {
		t.Errorf("route in rule mode = %s, want the profile's", got)
	}
}

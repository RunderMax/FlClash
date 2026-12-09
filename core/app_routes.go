package core

import (
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/metacubex/mihomo/component/process"
	"github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/tunnel/statistic"
	"go.yaml.in/yaml/v3"
)

const appRoutesKey = "x-sloth-app-routes"

// Android package names and Windows and macOS executable names, all of which
// a PROCESS-NAME rule matches; a comma would end the rule's payload early.
var appPackagePattern = regexp.MustCompile(`^[^\s,@][^,\x00-\x1f]*[^\s,]$`)

// A site is a service routed by name rather than by one executable: "@" and
// the name, with the categories, domains, programs and proxy users that make
// it up.
var siteKeyPattern = regexp.MustCompile(`^@[A-Za-z0-9_][A-Za-z0-9_ .\-]*$`)

var (
	geositePattern = regexp.MustCompile(`^[a-z0-9!@_\-]+$`)
	domainPattern  = regexp.MustCompile(`^[a-z0-9]([a-z0-9\-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9\-]*[a-z0-9])?)+$`)
	// IN-USER reads a "/" in its payload as a list of users.
	inUserPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.\-]*$`)
)

func routeKey(key string) bool {
	return appPackagePattern.MatchString(key) || siteKeyPattern.MatchString(key)
}

func siteRule(matcher string) (string, bool) {
	kind, payload, ok := strings.Cut(matcher, ",")
	if !ok {
		return "", false
	}
	switch kind {
	case "GEOSITE":
		ok = geositePattern.MatchString(payload)
	case "DOMAIN-SUFFIX":
		ok = domainPattern.MatchString(payload)
	case "PROCESS-NAME":
		ok = appPackagePattern.MatchString(payload)
	case "IN-USER":
		ok = inUserPattern.MatchString(payload)
	default:
		ok = false
	}
	return matcher, ok
}

var builtInTargets = map[string]bool{
	"DIRECT":      true,
	"REJECT":      true,
	"REJECT-DROP": true,
	"PASS":        true,
	"COMPATIBLE":  true,
	"GLOBAL":      true,
}

// A route to a name the profile lost is dropped: mihomo refuses the whole
// config over one rule it cannot resolve.
func applyAppRoutes(root *yaml.Node) {
	loadedFolders = readAppFolders(root)
	applyRoutes(root, loadedFolders)
}

func applyRoutes(root *yaml.Node, folders appFolders) {
	request := resolveAlias(deleteMappingValue(root, appRoutesKey))
	if request == nil || request.Kind != yaml.MappingNode {
		return
	}
	routes := resolveAlias(mappingValue(request, "routes"))
	if routes == nil || routes.Kind != yaml.MappingNode {
		return
	}
	// Apps' own picks are recorded even with no picks for the rest.
	var record int
	if node := resolveAlias(mappingValue(request, "record")); node != nil && node.Decode(&record) == nil &&
		record > 0 && recordedPicksGroup == "" {
		recordedPicksGroup, recordedPicksEvery = slothPickGroup, time.Duration(record)*time.Minute
	}
	nodes := namesOf(resolveAlias(mappingValue(root, "proxies")))
	known := namesOf(resolveAlias(mappingValue(root, "proxy-groups")))
	for name := range nodes {
		known[name] = true
	}
	addAppPickGroups(root, resolveAlias(mappingValue(request, "picks")), routes, nodes, known)
	var sites map[string][]string
	if node := resolveAlias(mappingValue(request, "sites")); node != nil && node.Decode(&sites) != nil {
		sites = nil
	}
	var added []*yaml.Node
	rule := func(value string) {
		added = append(added, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value})
	}
	targets := map[string]string{}
	for i := 0; i+1 < len(routes.Content); i += 2 {
		app, target := scalarOf(routes.Content[i]), scalarOf(routes.Content[i+1])
		if !routable(target, known) {
			continue
		}
		if appPackagePattern.MatchString(app) {
			rule("PROCESS-NAME," + app + "," + target)
			targets[app] = target
			continue
		}
		if !siteKeyPattern.MatchString(app) {
			continue
		}
		for _, matcher := range sites[app] {
			if value, ok := siteRule(matcher); ok {
				rule(value + "," + target)
			}
		}
	}
	// After every name, so a program routed by itself keeps its own route.
	for _, folder := range folders {
		if target, ok := targets[folder.app]; ok {
			rule(folder.rule() + "," + target)
		}
	}
	if len(added) == 0 {
		return
	}
	var existing []*yaml.Node
	if rules := resolveAlias(mappingValue(root, "rules")); rules != nil && !isNull(rules) {
		if rules.Kind != yaml.SequenceNode {
			return
		}
		existing = rules.Content
	}
	at, _ := strconv.Atoi(scalarOf(mappingValue(request, "at")))
	at = min(max(at, 0), len(existing))
	content := make([]*yaml.Node, 0, len(existing)+len(added))
	content = append(content, existing[:at]...)
	content = append(content, added...)
	content = append(content, existing[at:]...)
	setMappingValue(root, "rules", &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: content})
}

type appPickSpec struct {
	Proxies []string `yaml:"proxies"`
	Auto    bool     `yaml:"auto"`
}

// An app routed to its own picks gets a hidden group of the ones the profile
// still has.
func addAppPickGroups(root, picks, routes *yaml.Node, nodes, known map[string]bool) {
	if picks == nil || picks.Kind != yaml.MappingNode {
		return
	}
	groups := resolveAlias(mappingValue(root, "proxy-groups"))
	var content []*yaml.Node
	if groups != nil && !isNull(groups) {
		if groups.Kind != yaml.SequenceNode {
			return
		}
		content = append(content, groups.Content...)
	}
	targets := map[string]string{}
	for i := 0; i+1 < len(routes.Content); i += 2 {
		targets[scalarOf(routes.Content[i])] = scalarOf(routes.Content[i+1])
	}
	added := 0
	for i := 0; i+1 < len(picks.Content); i += 2 {
		app := scalarOf(picks.Content[i])
		name := appPickGroupPrefix + app
		var spec appPickSpec
		if !routeKey(app) || targets[app] != name || known[name] ||
			resolveAlias(picks.Content[i+1]).Decode(&spec) != nil {
			continue
		}
		var members []string
		for _, member := range spec.Proxies {
			if nodes[member] && !slices.Contains(members, member) {
				members = append(members, member)
			}
		}
		if len(members) == 0 || known[lineOf(name)] {
			continue
		}
		nodes, err := appPickGroupNodes(name, members, spec.Auto)
		if err != nil {
			continue
		}
		content = append(content, nodes...)
		known[name] = true
		added++
	}
	if added > 0 {
		setMappingValue(root, "proxy-groups", &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: content})
	}
}

func appPickGroupNodes(name string, members []string, auto bool) ([]*yaml.Node, error) {
	group := map[string]any{"name": name, "type": "select", "proxies": members, "hidden": true}
	var nodes []*yaml.Node
	if auto {
		line, err := lineNode(name, members)
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, line)
		group["type"] = "url-test"
		group["proxies"] = []string{lineOf(name)}
		group["url"] = defaultFastestURL
		group["interval"] = defaultFastestInterval
		group["tolerance"] = defaultFastestTolerance
	}
	var node yaml.Node
	err := node.Encode(group)
	return append(nodes, &node), err
}

// mihomo trims each rule field, so a padded name would not resolve.
func routable(target string, known map[string]bool) bool {
	if target == "" || strings.Contains(target, ",") || strings.TrimSpace(target) != target {
		return false
	}
	return known[target] || builtInTargets[target]
}

var appliedAppRoutes map[string]string

// A connection keeps the way it was opened on, and apps hold theirs open for
// minutes, so an app whose route changed has its connections closed.
func reapplyAppRoutes(rules []constant.Rule) {
	routes := appRoutesOf(rules)
	changed := changedApps(appliedAppRoutes, routes)
	appliedAppRoutes = routes
	if len(changed) > 0 {
		go closeAppConnections(changed)
	}
}

// Marks a route by proxy user, which no app's name can be taken for.
const inUserRoute = "\x00user:"

func appRoutesOf(rules []constant.Rule) map[string]string {
	routes := map[string]string{}
	for _, rule := range rules {
		key := rule.Payload()
		switch rule.RuleType() {
		case constant.ProcessName:
		case constant.InUser:
			key = inUserRoute + key
		default:
			continue
		}
		if _, seen := routes[key]; !seen {
			routes[key] = rule.Adapter()
		}
	}
	return routes
}

func changedApps(before, after map[string]string) map[string]bool {
	changed := map[string]bool{}
	for app, target := range before {
		if after[app] != target {
			changed[app] = true
		}
	}
	for app, target := range after {
		if before[app] != target {
			changed[app] = true
		}
	}
	return changed
}

func closeAppConnections(apps map[string]bool) {
	statistic.DefaultManager.Range(func(c statistic.Tracker) bool {
		metadata := c.Info().Metadata
		if apps[appOf(metadata)] || (metadata != nil && metadata.InUser != "" && apps[inUserRoute+metadata.InUser]) {
			_ = c.Close()
		}
		return true
	})
}

// A connection opened while no rule asked for its app was never looked up.
func appOf(metadata *constant.Metadata) string {
	if metadata == nil {
		return ""
	}
	if metadata.Process != "" {
		return routedApp(metadata.Process, metadata.ProcessPath)
	}
	lookup := *metadata
	if name, _ := process.FindPackageName(&lookup); name != "" {
		return routedApp(name, lookup.ProcessPath)
	}
	_, path, err := findProcessName(metadata.NetWork.String(), metadata.SrcIP, int(metadata.SrcPort))
	if err != nil || path == "" {
		return ""
	}
	return routedApp(filepath.Base(path), path)
}

var findProcessName = process.FindProcessName

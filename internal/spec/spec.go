// Package spec is the target inventory: what a fabric is, in data.
//
// The validation is the point: the
// inventory is checked before any host is touched, with the same messages,
// because a target that names a vendor with no template silently collects a
// switch with no captures. This package pins that rule.
package spec

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/artifact"
)

// HostsSchema is the payload suffix of config/hosts.json.
const HostsSchema = "fade-fabric.hosts.v1"

// Transports and Roles are the closed sets a target may name.
var (
	Transports = []string{"local", "ssh-sh", "nos-cli", "netconf", "rest"}
	Roles      = []string{"gpu-node", "cpu-node", "vtep", "switch", "route-reflector", "grandmaster", "storage"}

	// Placeholders are the template holes the control plane fills.
	Placeholders = []string{"<vni>", "<vrf>", "<if>", "<peer>", "<vrf_table>"}
)

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// Error is the inventory is not usable. Fail loudly, before touching any host.
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

// Target is one reachable fabric member.
type Target struct {
	Name      string
	Host      string
	Transport string
	User      string
	Port      int
	Keyfile   string
	Jump      string
	Roles     []string
	Groups    []string
	Vendor    string
	Fabric    string
	Expect    map[string]any
}

// SSHDestination is `user@host` when a user is named, the host otherwise.
func (t Target) SSHDestination() string {
	if t.User != "" {
		return t.User + "@" + t.Host
	}
	return t.Host
}

// NeedsVendorTemplate is true when the target names a vendor, which is a join
// key into config/nos_templates.json.
func (t Target) NeedsVendorTemplate() bool { return t.Vendor != "" }

// Fills is the substitution map for vendor command placeholders.
func (t Target) Fills(subs map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range subs {
		if v != "" {
			out[k] = v
		}
	}
	vrf := ""
	if v, ok := t.Expect["vrf"]; ok {
		vrf = anyString(v)
	}
	if _, seen := out["<vrf>"]; !seen {
		out["<vrf>"] = vrf
	}
	return out
}

// HasRole reports role membership.
func (t Target) HasRole(role string) bool {
	for _, r := range t.Roles {
		if r == role {
			return true
		}
	}
	return false
}

// ToDict is the run.json view: the same keys, in the same shape, as Python's.
func (t Target) ToDict() map[string]any {
	return map[string]any{
		"name":      t.Name,
		"host":      t.Host,
		"transport": t.Transport,
		"port":      t.Port,
		"user":      nilIfEmpty(t.User),
		"jump":      nilIfEmpty(t.Jump),
		"roles":     stringsToAny(t.Roles),
		"groups":    stringsToAny(t.Groups),
		"vendor":    nilIfEmpty(t.Vendor),
		"fabric":    t.Fabric,
		"expect":    t.Expect,
	}
}

func (t Target) validate() error {
	if !nameRE.MatchString(t.Name) {
		return &Error{fmt.Sprintf("target %q must be [a-z0-9._-]", t.Name)}
	}
	if !contains(Transports, t.Transport) {
		return &Error{fmt.Sprintf("%s: transport %q not in %v", t.Name, t.Transport, Transports)}
	}
	if t.Host == "" {
		return &Error{t.Name + ": host is required"}
	}
	if (t.Transport == "nos-cli" || t.Transport == "netconf" || t.Transport == "rest") && t.Vendor == "" {
		return &Error{fmt.Sprintf("%s: transport %s needs a vendor", t.Name, t.Transport)}
	}
	for _, role := range t.Roles {
		if !contains(Roles, role) {
			return &Error{fmt.Sprintf("%s: role %q not in %v", t.Name, role, Roles)}
		}
	}
	return nil
}

// LoadTargets reads hosts.json into {name: Target}, validating as it goes.
func LoadTargets(path string) (map[string]Target, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, &Error{fmt.Sprintf("%s: %v", path, err)}
	}
	doc, err := artifact.Decode(raw)
	if err != nil {
		return nil, &Error{fmt.Sprintf("%s: %v", path, err)}
	}
	var entries []any
	switch v := doc.(type) {
	case map[string]any:
		if schema, _ := v["schema"].(string); schema != HostsSchema {
			return nil, &Error{fmt.Sprintf("%s: schema must be %q", path, HostsSchema)}
		}
		list, _ := v["targets"].([]any)
		entries = list
	case []any: // a bare list is accepted for hand-written inventories
		entries = v
	default:
		return nil, &Error{path + ": expected an object or a list of targets"}
	}
	targets := map[string]Target{}
	for _, entry := range entries {
		row, ok := entry.(map[string]any)
		if !ok {
			return nil, &Error{path + ": a target entry is not an object"}
		}
		t, err := targetFromEntry(row)
		if err != nil {
			return nil, err
		}
		if _, dup := targets[t.Name]; dup {
			return nil, &Error{fmt.Sprintf("%s: duplicate target name %q", path, t.Name)}
		}
		targets[t.Name] = t
	}
	if len(targets) == 0 {
		return nil, &Error{path + ": no targets"}
	}
	return targets, nil
}

var knownKeys = []string{
	"name", "host", "transport", "user", "port", "keyfile", "jump",
	"roles", "groups", "vendor", "fabric", "expect",
}

func targetFromEntry(entry map[string]any) (Target, error) {
	var unknown []string
	for k := range entry {
		found := false
		for _, known := range knownKeys {
			if k == known {
				found = true
				break
			}
		}
		if !found {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return Target{}, &Error{fmt.Sprintf("target %q: unknown keys %v", anyString(entry["name"]), unknown)}
	}
	port := 22
	if raw, ok := entry["port"]; ok {
		n, err := strconv.Atoi(anyString(raw))
		if err != nil {
			return Target{}, &Error{fmt.Sprintf("target %q: port %v is not an int", anyString(entry["name"]), raw)}
		}
		port = n
	}
	t := Target{
		Name:      anyString(entry["name"]),
		Host:      anyString(entry["host"]),
		Transport: stringOr(entry["transport"], "ssh-sh"),
		User:      anyString(entry["user"]),
		Port:      port,
		Keyfile:   anyString(entry["keyfile"]),
		Jump:      anyString(entry["jump"]),
		Roles:     stringsFrom(entry["roles"]),
		Groups:    stringsFrom(entry["groups"]),
		Vendor:    anyString(entry["vendor"]),
		Fabric:    stringOr(entry["fabric"], "default"),
		Expect:    map[string]any{},
	}
	if expect, ok := entry["expect"].(map[string]any); ok {
		t.Expect = expect
	}
	if t.Expect == nil {
		t.Expect = map[string]any{}
	}
	return t, t.validate()
}

// Select picks targets by name, `group:<g>`, `role:<r>`, `fabric:<f>`,
// `*`/`all`, or a comma list. The result is sorted by name and deduplicated.
func Select(targets map[string]Target, sel string) ([]Target, error) {
	sel = strings.TrimSpace(sel)
	if sel == "" || sel == "*" || sel == "all" {
		out := make([]Target, 0, len(targets))
		for _, t := range targets {
			out = append(out, t)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
		return out, nil
	}
	seen := map[string]Target{}
	var order []string
	for _, token := range strings.Split(sel, ",") {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		matched := false
		for _, t := range targets {
			kind, arg, prefixed := strings.Cut(token, ":")
			hit := false
			switch {
			case prefixed && kind == "group":
				hit = contains(t.Groups, arg)
			case prefixed && kind == "role":
				hit = t.HasRole(arg)
			case prefixed && kind == "fabric":
				hit = t.Fabric == arg
			default:
				hit = t.Name == token
			}
			if hit {
				matched = true
				if _, fresh := seen[t.Name]; !fresh {
					order = append(order, t.Name)
				}
				seen[t.Name] = t
			}
		}
		if !matched {
			return nil, &Error{fmt.Sprintf("no target, group, role or fabric matches %q", token)}
		}
	}
	sort.Strings(order)
	out := make([]Target, 0, len(order))
	for _, name := range order {
		out = append(out, seen[name])
	}
	return out, nil
}

// FillTemplate substitutes `<vni>`-style placeholders. An unfilled placeholder
// is a bug: it is refused, never shipped to a switch.
func FillTemplate(cmd string, subs map[string]string) (string, error) {
	out := cmd
	for k, v := range subs {
		out = strings.ReplaceAll(out, k, v)
	}
	for _, hole := range Placeholders {
		if strings.Contains(out, hole) {
			return "", &Error{fmt.Sprintf("template %q leaves %s unfilled: add it to the target's expect", cmd, hole)}
		}
	}
	return out, nil
}

// LoadTemplates reads config/nos_templates.json and returns the `vendors` map.
func LoadTemplates(path string) (map[string]any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, &Error{fmt.Sprintf("%s: %v", path, err)}
	}
	doc, err := artifact.Decode(raw)
	if err != nil {
		return nil, &Error{fmt.Sprintf("%s: %v", path, err)}
	}
	root, ok := doc.(map[string]any)
	if !ok {
		return nil, &Error{path + ": expected an object"}
	}
	vendors, ok := root["vendors"].(map[string]any)
	if !ok {
		return nil, &Error{path + ": no `vendors` map"}
	}
	return vendors, nil
}

// TemplateCommands is the per-vendor command set, keyed by canonical name.
func TemplateCommands(vendors map[string]any, vendor string) (map[string]map[string]any, error) {
	entry, ok := vendors[vendor].(map[string]any)
	if !ok {
		return nil, &Error{fmt.Sprintf("no template for vendor %q; add it to config/nos_templates.json", vendor)}
	}
	commands, ok := entry["commands"].(map[string]any)
	if !ok {
		return nil, &Error{fmt.Sprintf("vendor %q has no `commands`", vendor)}
	}
	out := map[string]map[string]any{}
	for key, spec := range commands {
		row, ok := spec.(map[string]any)
		if !ok {
			return nil, &Error{fmt.Sprintf("vendor %q command %q is not an object", vendor, key)}
		}
		out[key] = row
	}
	return out, nil
}

// PagerStyle returns ("suffix"|"prefix"|"none", text). A `|`-suffix is the only
// pager form that survives a fresh exec channel; a command form is best effort.
func PagerStyle(vendors map[string]any, vendor string) (string, string) {
	entry, ok := vendors[vendor].(map[string]any)
	if !ok {
		return "none", ""
	}
	pager, ok := entry["pager"].(map[string]any)
	if !ok {
		return "none", ""
	}
	text := anyString(pager["text"])
	mode := anyString(pager["style"])
	switch mode {
	case "suffix", "prefix":
		return mode, text
	case "none", "":
		return "none", ""
	default:
		return "prefix", text
	}
}

// VendorUnavailable is what a NOS box cannot produce, recorded so a report says
// so instead of showing an empty cell.
func VendorUnavailable(vendors map[string]any, vendor string) []string {
	entry, _ := vendors[vendor].(map[string]any)
	list, _ := entry["unavailable"].([]any)
	out := make([]string, 0, len(list))
	for _, item := range list {
		out = append(out, anyString(item))
	}
	return out
}

// VendorDetect is the version/serial detection command set.
func VendorDetect(vendors map[string]any, vendor string) map[string]any {
	entry, _ := vendors[vendor].(map[string]any)
	detect, _ := entry["detect"].(map[string]any)
	if detect == nil {
		return map[string]any{}
	}
	return detect
}

func contains(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func stringsFrom(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, item := range list {
		out = append(out, anyString(item))
	}
	return out
}

func stringsToAny(list []string) []any {
	out := make([]any, 0, len(list))
	for _, item := range list {
		out = append(out, item)
	}
	return out
}

func anyString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case bool:
		if t {
			return "true"
		}
		return "false"
	default:
		return fmt.Sprint(t)
	}
}

func stringOr(v any, def string) string {
	s := anyString(v)
	if s == "" {
		return def
	}
	return s
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

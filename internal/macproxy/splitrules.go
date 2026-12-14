package macproxy

import "strings"

// splitRules — доменные правила сплита TUN-режима (те же зоны/домены, что в PAC).
// Совпадение: имя равно зоне/домену либо заканчивается на "."+зона/домен.
type splitRules struct {
	zones   []string
	domains []string
}

func newSplitRules(cfg *Config) *splitRules {
	return &splitRules{
		zones:   splitList(cfg.RuZones),
		domains: splitList(cfg.DirectDomains),
	}
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.ToLower(strings.TrimSpace(p))
		p = strings.TrimPrefix(p, ".")
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// isDirect — имя резолвится и открывается напрямую?
// Однометочные имена (localhost, router) и .local — всегда напрямую.
func (r *splitRules) isDirect(qname string) bool {
	qname = strings.ToLower(strings.TrimSuffix(qname, "."))
	if qname == "" {
		return false
	}
	if !strings.Contains(qname, ".") || strings.HasSuffix(qname, ".local") {
		return true
	}
	for _, z := range r.zones {
		if qname == z || strings.HasSuffix(qname, "."+z) {
			return true
		}
	}
	for _, d := range r.domains {
		if qname == d || strings.HasSuffix(qname, "."+d) {
			return true
		}
	}
	return false
}

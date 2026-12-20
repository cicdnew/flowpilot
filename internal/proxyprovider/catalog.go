package proxyprovider

import "strings"

var allPresets = func() []ProviderPreset {
	list := make([]ProviderPreset, 0, 140)
	list = append(list, freeAndFeaturedPresets()...)
	list = append(list, residentialAndRisingPresets()...)
	list = append(list, datacenterMobileAndAPIPresets()...)
	return list
}()

var presetsByID = func() map[string]ProviderPreset {
	m := make(map[string]ProviderPreset, len(allPresets))
	for _, p := range allPresets {
		m[p.ID] = p
	}
	return m
}()

// AllPresets returns a copy of the full built-in proxy provider catalog (120+ providers).
func AllPresets() []ProviderPreset {
	out := make([]ProviderPreset, len(allPresets))
	copy(out, allPresets)
	return out
}

// PresetCount returns the number of built-in provider presets.
func PresetCount() int {
	return len(allPresets)
}

// LookupPreset finds a provider preset by ID.
func LookupPreset(id string) *ProviderPreset {
	p, ok := presetsByID[strings.TrimSpace(id)]
	if !ok {
		return nil
	}
	cp := p
	return &cp
}

// FilterPresets filters the built-in catalog by search query, category, tier, or setup mode.
func FilterPresets(query, category, tier, setupMode string) []ProviderPreset {
	q := strings.ToLower(strings.TrimSpace(query))
	cat := strings.ToLower(strings.TrimSpace(category))
	tr := strings.ToLower(strings.TrimSpace(tier))
	sm := strings.ToLower(strings.TrimSpace(setupMode))

	out := make([]ProviderPreset, 0, len(allPresets))
	for _, p := range allPresets {
		if cat != "" && cat != "all" && !strings.EqualFold(p.Category, cat) {
			continue
		}
		if tr != "" && tr != "all" && !strings.EqualFold(p.Tier, tr) {
			continue
		}
		if sm != "" && sm != "all" && !strings.EqualFold(string(p.SetupMode), sm) {
			continue
		}
		if q != "" {
			haystack := strings.ToLower(p.ID + " " + p.Name + " " + p.Website + " " + p.Category + " " + p.Highlights + " " + strings.Join(p.ProxyTypes, " "))
			if !strings.Contains(haystack, q) {
				continue
			}
		}
		out = append(out, p)
	}
	return out
}

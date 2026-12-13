// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package version

// UpdateSource is a GitHub repository checked for DogeGo releases.
// Disable sources by setting Enabled false when consolidating to one canonical repo.
type UpdateSource struct {
	Owner   string
	Repo    string
	Enabled bool
}

// DefaultUpdateSources lists GitHub repos checked for DogeGo releases.
// Canonical source is dogego-org/dogego only.
var DefaultUpdateSources = []UpdateSource{
	{Owner: "dogego-org", Repo: "dogego", Enabled: true},
}

const preferredUpdateOwner = "dogego-org"

// PreferredCatalogURL is the extension catalog on dogego-org/dogego.
const PreferredCatalogURL = "https://raw.githubusercontent.com/dogego-org/dogego/main/core/extensions/catalog/catalog.json"

func enabledUpdateSources() []UpdateSource {
	out := make([]UpdateSource, 0, len(DefaultUpdateSources))
	for _, s := range DefaultUpdateSources {
		if s.Enabled && s.Owner != "" && s.Repo != "" {
			out = append(out, s)
		}
	}
	return out
}

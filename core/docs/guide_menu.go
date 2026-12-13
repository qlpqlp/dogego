// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package docs

// GuideMenuLink is one document entry in the public docs menu.
type GuideMenuLink struct {
	Label string `json:"label"`
	Path  string `json:"path"`
}

// GuideMenuSection groups documents under a heading with a Material icon.
type GuideMenuSection struct {
	ID    string          `json:"id"`
	Title string          `json:"title"`
	Icon  string          `json:"icon"`
	Body  string          `json:"body"`
	Links []GuideMenuLink `json:"links"`
}

// GuideDefaultPath is the document opened when the Docs menu loads.
const GuideDefaultPath = "docs/DOCUMENTATION.md"

// GuideMenu returns the grouped documentation menu shared by dogego.org/guide/
// and the in-app Docs tab. It mirrors the `sections` array in
// docs/scripts/sync-guide-md.js (website build); TestGuideMenuMatchesWebsite
// keeps the two in step. Every path resolves through ReadMarkdown.
func GuideMenu() []GuideMenuSection {
	return []GuideMenuSection{
		{
			ID:    "start",
			Title: "Start here",
			Icon:  "rocket_launch",
			Body:  "Pick a path: first run, operator runbook, JSON-RPC, or foundations.",
			Links: []GuideMenuLink{
				{Label: "Documentation index", Path: "docs/DOCUMENTATION.md"},
				{Label: "Standalone node quickstart", Path: "docs/STANDALONE_NODE_QUICKSTART.md"},
				{Label: "Install & packaging", Path: "docs/PACKAGING.md"},
				{Label: "Web UI", Path: "docs/WEB_UI.md"},
				{Label: "Operator config", Path: "docs/OPERATOR.md"},
			},
		},
		{
			ID:    "foundations",
			Title: "Bitcoin white paper",
			Icon:  "history_edu",
			Body:  "Satoshi Nakamoto (2008). The peer-to-peer cash design behind Bitcoin and Dogecoin.",
			Links: []GuideMenuLink{
				{Label: "Bitcoin white paper (full text)", Path: "docs/BITCOIN_WHITEPAPER.md"},
				{Label: "Chain parameters", Path: "docs/CHAIN_PARAMETERS.md"},
				{Label: "Architecture", Path: "docs/ARCHITECTURE.md"},
			},
		},
		{
			ID:    "operate",
			Title: "Run a node",
			Icon:  "dns",
			Body:  "Mainnet and reboot testnet: IBD, recovery, mining, indexes, dual-run.",
			Links: []GuideMenuLink{
				{Label: "Core operator runbook", Path: "docs/CORE_OPERATOR_RUNBOOK.md"},
				{Label: "Mainnet + testnet operational", Path: "docs/MAINNET_TESTNET_OPERATIONAL.md"},
				{Label: "Security", Path: "docs/SECURITY.md"},
				{Label: "Beta release notes", Path: "docs/BETA_RELEASE.md"},
			},
		},
		{
			ID:    "integrate",
			Title: "Integrate & RPC",
			Icon:  "hub",
			Body:  "JSON-RPC, Console tutorial, wallet, and OpenRPC-style workflows.",
			Links: []GuideMenuLink{
				{Label: "Integration", Path: "docs/INTEGRATION.md"},
				{Label: "RPC reference", Path: "docs/RPC.md"},
				{Label: "RPC console tutorial", Path: "docs/RPC_CONSOLE_TUTORIAL.md"},
				{Label: "Wallet", Path: "docs/WALLET.md"},
				{Label: "Family Mode", Path: "docs/FAMILY_MODE.md"},
				{Label: "Write a Check", Path: "docs/WRITE_A_CHECK.md"},
				{Label: "Multisig", Path: "docs/MULTISIG.md"},
				{Label: "Reports", Path: "docs/REPORTS.md"},
			},
		},
		{
			ID:    "extensions",
			Title: "Extensions",
			Icon:  "extension",
			Body:  "Official catalog packages: ZK L2, Doginals, RadioDoge, DogeOS, BBPoW, plus authoring guides.",
			Links: []GuideMenuLink{
				{Label: "Extensions overview", Path: "docs/EXTENSIONS.md"},
				{Label: "Catalog README", Path: "extensions/catalog/README.md"},
				{Label: "ZK L2 user guide", Path: "extensions/catalog/zkl2/docs/USER_GUIDE.md"},
				{Label: "ZK L2 protocol", Path: "extensions/catalog/zkl2/docs/PROTOCOL.md"},
				{Label: "Doginals user guide", Path: "extensions/catalog/doginals/docs/USER_GUIDE.md"},
				{Label: "Doginals protocol", Path: "extensions/catalog/doginals/docs/PROTOCOL.md"},
				{Label: "RadioDoge user guide", Path: "extensions/catalog/radiodoge/docs/USER_GUIDE.md"},
				{Label: "DogeOS user guide", Path: "extensions/catalog/dogeos/docs/USER_GUIDE.md"},
				{Label: "DogeOS examples", Path: "extensions/catalog/dogeos/docs/EXAMPLES.md"},
				{Label: "BBPoW user guide", Path: "extensions/catalog/bbpow/docs/USER_GUIDE.md"},
				{Label: "BBPoW protocol", Path: "extensions/catalog/bbpow/docs/PROTOCOL.md"},
				{Label: "BBPoW plain English", Path: "extensions/catalog/bbpow/docs/PLAIN_ENGLISH.md"},
				{Label: "Authoring", Path: "extensions/catalog/AUTHORING.md"},
				{Label: "Building packages", Path: "extensions/catalog/BUILDING.md"},
				{Label: "Hello world", Path: "extensions/catalog/HELLO_WORLD.md"},
			},
		},
		{
			ID:    "dips",
			Title: "DIPs",
			Icon:  "account_tree",
			Body:  "Dogecoin Improvement Proposals tracked in DogeGo.",
			Links: []GuideMenuLink{
				{Label: "DIPs index", Path: "DIPs/README.md"},
				{Label: "Intentional differences", Path: "docs/INTENTIONAL_DIFFERENCES.md"},
				{Label: "Core parity gaps", Path: "docs/CORE_PARITY_GAPS.md"},
			},
		},
		{
			ID:    "develop",
			Title: "Develop DogeGo",
			Icon:  "code",
			Body:  "Repo map, protocol lock, contributing, and roadmap.",
			Links: []GuideMenuLink{
				{Label: "Credits", Path: "docs/CREDITS.md"},
				{Label: "Developer guide", Path: "docs/DEVELOPER_GUIDE.md"},
				{Label: "Third-party dependencies", Path: "docs/DEPENDENCIES.md"},
				{Label: "Roadmap", Path: "ROADMAP.md"},
				{Label: "Contributing", Path: "docs/CONTRIBUTING.md"},
				{Label: "Overview", Path: "docs/OVERVIEW.md"},
			},
		},
	}
}

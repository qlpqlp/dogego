/*
 * Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
 *
 * SPDX-License-Identifier: MIT
 * See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.
 */
/*
 * Puts a topic icon and a question-mark help button on every section title.
 * Help text is English here and mirrored in locales/en.json under sectionHelp
 * so a later translation can replace it. Hover uses the shared tooltip.
 * Click opens the same popover as Settings field help.
 */
(function (global) {
  const META = {
    "pages.overview.title": ["home", "Home for this node. Chain height, sync, peers, mempool, and whether the wallet is ready to spend."],
    "pages.overview.kpiTitle": ["monitor_heart", "Four live gauges: header tip, how much of the chain is stored, local mining, and mempool size."],
    "overview.chainTip.label": ["vertical_align_top", "Highest block height on the header chain this node has validated."],
    "overview.sync.label": ["sync", "Share of the header chain that already has a stored block. When a wallet is on, its history-scan progress is shown here too."],
    "overview.mining.label": ["hardware", "Local solo-miner speed and blocks this node has found, when mining is turned on."],
    "overview.mempool.label": ["pending_actions", "Transactions sitting in memory, waiting for a miner to include them."],
    "Network pulse": ["insights", "Recent chain activity: transactions per day, and which miners found the blocks."],
    "Transactions per day": ["show_chart", "Confirmed transactions per day over the window you pick (30 or 90 days)."],
    "Who found the blocks": ["groups", "Share of recent blocks by the coinbase address that mined them, from blocks stored on this node."],
    "pages.overview.activityTitle": ["timeline", "Live charts for sync, peers, and the mempool on this computer."],
    "pages.overview.syncChart": ["sync", "Three bars: headers downloaded, block bodies stored, and UTXO connect (spend checks replayed from genesis)."],
    "pages.overview.peersChart": ["hub", "Outbound peers this node dialed, and inbound peers that connected to it."],
    "pages.overview.mempoolChart": ["pending_actions", "How many transactions are in the mempool, and how many bytes they use."],
    "pages.overview.mempoolDist": ["bar_chart", "Mempool transactions grouped by size, so you can see if the pool is full of small or large txs."],
    "pages.overview.ibdPhaseTitle": ["downloading", "Which stage of first-time sync is running: headers, block bodies, or chainstate connect."],
    "What am I syncing?": ["school", "Plain explanation of headers, blocks, and UTXO, and why those bars move at different speeds."],
    "What is the node doing?": ["info", "The job in progress right now: headers, blocks, or connecting the chain."],
    "Blockchain sync": ["sync", "Header height, stored blocks, and connected chainstate, with a time estimate from the recent rate."],
    "Debug JSON": ["data_object", "Raw status numbers behind the charts, for when a figure looks wrong."],
    "pages.overview.p2pTitle": ["hub", "How this node reaches the Dogecoin network: port, peers, and the optional relay."],
    "Session peer": ["person", "A peer this screen is using as the reference for the session, when one is pinned."],
    "dgr.adminTitle": ["vpn_lock", "Optional QUIC relay so a node behind CGNAT can take inbound peers without a public port."],
    "pages.features.coreCompareTitle": ["compare_arrows", "Side-by-side check against Dogecoin Core. It runs when a Core RPC address is set under Settings, Advanced."],
    "pages.overview.operatorCertTitle": ["verified", "Live pass or fail for the operator checks in this build: wallet, compact blocks, mining template, and the rest."],
    "pages.overview.ovResumeTitle": ["restart_alt", "Whether stored blocks and the chainstate checkpoint still agree after the last restart."],
    "JSON-RPC": ["terminal", "Whether the JSON-RPC port is open and which methods this build accepts."],
    "Data directory": ["folder", "Folder on disk for this network: blocks, chainstate, logs, and the wallet."],
    "Hashrate (estimate)": ["speed", "Network hashrate estimated from the latest difficulty and Dogecoin's one-minute block target."],
    "Block interval": ["schedule", "Typical time between recent blocks. Dogecoin aims for about one minute."],
    "Best block hash": ["tag", "Hash of the current header tip. A peer with another hash at the same height is on a different branch."],
    "Mempool": ["pending_actions", "Transactions this node has accepted and has not yet seen confirmed in a block."],
    "Mining payouts (24h, local scan)": ["toll", "Coinbase payouts in blocks this node stored during the last day."],
    "pages.send.title": ["send", "Create a Dogecoin transaction from this wallet. Nothing is broadcast until you confirm."],
    "pages.send.newPayment": ["send", "Recipient, amount, network fee speed, and an optional label. Review the confirm dialog before it is signed."],
    "pages.send.feeTitle": ["toll", "Fee added to this transaction. A higher fee is more likely to be mined in the next blocks."],
    "pages.send.coinControl": ["account_balance_wallet", "Choose which coins to spend. Leave it closed and the wallet picks them."],
    "pages.send.advancedPq": ["security", "Optional post-quantum commitment on this transaction. Dogecoin consensus rules stay the same."],
    "pages.checks.title": ["receipt_long", "Write a Dogecoin check that the recipient cashes with the details you give them."],
    "pages.checks.newTitle": ["add_card", "Amount, recipient, and the secret they need to cash this check."],
    "pages.checks.listTitle": ["receipt", "Checks this wallet has written, and which ones are still open."],
    "pages.family.title": ["family_restroom", "Let people you add spend from this wallet, each with a limit you set."],
    "pages.family.newTitle": ["person_add", "Add a family member, their address, and how much they may spend."],
    "pages.family.listTitle": ["groups", "Members already on this wallet and the limits you gave them."],
    "pages.reports.title": ["summarize", "Income and spending from this wallet's history, for your own records."],
    "pages.multisig.title": ["group", "Addresses that need more than one signature before the coins can move."],
    "pages.multisig.newTitle": ["group_add", "Create a multisig address and choose how many signatures are required."],
    "pages.multisig.listTitle": ["account_balance", "Multisig addresses this wallet can sign for."],
    "pages.receive.title": ["call_received", "Addresses and import tools for receiving DOGE into this wallet."],
    "pages.receive.yourAddress": ["account_balance_wallet", "Share this address to receive DOGE. After a payment is seen, including one still waiting to be mined, the QR switches to the next derived address. A Dogecoin address hides its public key until that coin is spent, so the next payment lands on a key that is not yet on the chain. That narrows what a future quantum computer could attack. Coins already sent here stay in this wallet."],
    "pages.receive.importWif": ["vpn_key", "Add a private key in WIF form so its coins show up in this wallet."],
    "pages.receive.mnemonicTitle": ["key", "Restore from a recovery phrase, or import a BIP38 encrypted key."],
    "pages.receive.walletDatTitle": ["folder_open", "Read a Dogecoin Core wallet.dat and bring its keys into this wallet."],
    "pages.receive.walletJsonTitle": ["description", "Open a DogeGo wallet.json from another data folder and use it here."],
    "pages.receive.signMessage": ["draw", "Sign a text message so someone can prove this wallet controls the address."],
    "pages.receive.verifyMessage": ["verified", "Check that a message was signed by the owner of an address."],
    "pages.receive.addressBook": ["list", "Names you saved for addresses, so Send and Receive can show a label."],
    "pages.receive.tabBackup": ["shield", "Save a copy of this wallet so you can restore it on another machine."],
    "pages.history.title": ["receipt_long", "Transactions this wallet has sent and received, newest first."],
    "pages.mempool.title": ["pending_actions", "Transactions waiting to be mined, plus tools to test and broadcast one."],
    "Mempool Synchronizing": ["hourglass_top", "This view waits until the node has enough chain data to list pending transactions."],
    "Transaction size distribution": ["bar_chart", "Pending transactions grouped by size."],
    "Pending transactions": ["list", "Each transaction currently in the mempool, with its fee and size."],
    "Config min relay": ["tune", "Lowest fee rate this node will accept, from its configuration."],
    "Incremental": ["add", "Extra fee rate required to replace a transaction already in the mempool."],
    "Package & standardness": ["rule", "Size and shape limits applied before this node relays a transaction."],
    "Block template": ["view_module", "Preview of the block this node would mine next from the current mempool."],
    "Broadcast & test": ["cell_tower", "Check a raw transaction, or send it to peers from this node."],
    "pages.docs.title": ["menu_book", "Guides for running the node, the wallet, and JSON-RPC."],
    "pages.features.title": ["fact_check", "What this build implements, and the live checks you can run on this node."],
    "pages.features.coreProbesTitle": ["health_and_safety", "One-click health checks on this running node. A Core compare is included when a Core RPC address is set."],
    "pages.features.legendTitle": ["legend_toggle", "What the status chips mean: live, partial, and planned."],
    "pages.features.coreProbeApisTitle": ["api", "HTTP paths for the same checks, so a script on this machine can call them."],
    "pages.features.coreMaintTitle": ["build", "Runs verifychain plus index and block-filter checks. Heavy while chainstate is still replaying."],
    "pages.features.coreResumeTitle": ["restart_alt", "Checks that stored blocks and the chainstate checkpoint match after a restart."],
    "pages.features.coreIbdConvergeTitle": ["cloud_download", "Snapshot of header download, block download, and chainstate connect."],
    "pages.features.coreAddrmanTitle": ["contacts", "Snapshot of the address book this node uses to find new peers."],
    "pages.features.coreAutostartTitle": ["power_settings_new", "Whether this node is set to start when you log in to the computer."],
    "Reboot testnet founder probe": ["science", "Checks the reboot-testnet founder setup. It applies to that test network."],
    "pages.features.coreRunnerTitle": ["engineering", "Whether this machine has what the dogego-live certification runner expects."],
    "Workflow 10 preflight (dogego-live)": ["checklist", "Preflight for the long dogego-live workflow. It does not start mining."],
    "pages.features.coreWalletTitle": ["account_balance_wallet", "Checks the built-in wallet: lock state, addresses, and the calls the wallet screens use."],
    "pages.features.corePqTitle": ["security", "Checks the post-quantum commitment format. It is a wallet feature. Consensus rules stay the same."],
    "pages.features.coreReindexTitle": ["manage_search", "Reports whether the transaction index or block-filter index needs a rebuild. It does not start one."],
    "pages.features.coreBip152Title": ["compress", "Compact-block relay (BIP152): which peers are sending high-bandwidth compact blocks."],
    "pages.features.coreMiningTitle": ["hardware", "Whether getblocktemplate and AuxPoW templates are ready for a miner."],
    "pages.features.coreE2eTitle": ["route", "A bundle of the operator checks, from chain tip through wallet and mining templates."],
    "pages.mempool.parityTitle": ["rule", "Sample transactions checked against this node's mempool policy."],
    "pages.mempool.statefulTitle": ["account_tree", "Mempool rules that depend on earlier transactions still in memory."],
    "pages.features.certTitle": ["military_tech", "Certification groups A, B, D, and E: offline gates and what this running node can check."],
    "pages.features.certLiveTitle": ["verified_user", "Checks this node can run itself, without a separate test script."],
    "pages.features.certScriptTitle": ["terminal", "Optional PowerShell soaks. The node runs without them."],
    "pages.features.roadmapTitle": ["map", "Items marked for a later release."],
    "pages.features.coreFieldEvidenceTitle": ["inventory", "Whether this data folder has the files a mainnet field check expects."],
    "pages.features.gapsTitle": ["inventory_2", "Self-checks for this node's own block storage."],
    "pages.features.rpcTitle": ["terminal", "JSON-RPC methods this build accepts, with a short purpose for each."],
    "pages.blockstep.title": ["pets", "Step through blocks already stored here, from the timeline down to one transaction."],
    "pages.explorer.title": ["search", "Look up a block, transaction, or address in data this node has stored."],
    "Block Explorer Indexing": ["hourglass_top", "The explorer is building its local index. Search fills in as that index catches up."],
    "Post-quantum commitments": ["security", "Find post-quantum commitment outputs this node has indexed."],
    "Header": ["view_headline", "Fetch one block header by height or hash from this node."],
    "Block": ["view_module", "Fetch one full block this node has stored."],
    "Transaction": ["receipt", "Fetch one transaction by id, once the transaction index has it."],
    "Decode hex": ["code", "Decode raw transaction or block hex on this node. It is not broadcast."],
    "pages.analytics.title": ["insights", "Charts from this node's chain data: peers, forks, reorgs, and disk use."],
    "Block tip": ["flag", "Height of the best header. During download it can sit ahead of stored blocks."],
    "Block sync": ["sync", "Stored block bodies compared with the header tip, as a percent."],
    "Stored blocks": ["inventory", "How many full blocks are on disk in this data folder."],
    "Network": ["hub", "Which Dogecoin network this process is on, and how many peers are connected."],
    "Chain disk": ["storage", "Disk used by headers, blocks, and indexes for this network."],
    "Hashrate": ["speed", "Estimated hashrate of the Dogecoin network, from recent difficulty."],
    "24h minted (scan)": ["toll", "Coins minted in blocks this node stored over the last day."],
    "Chain metrics": ["insights", "Longer charts: fees, block time, hashrate, size, volume, and miners."],
    "Transactions": ["receipt_long", "Confirmed transactions per day on the chain this node has stored."],
    "Fees per day": ["payments", "Total transaction fees confirmed per day."],
    "Time between blocks": ["schedule", "How long recent blocks took, next to the one-minute target."],
    "Network hashrate": ["speed", "Hashrate of the whole network, estimated from difficulty."],
    "Average block size": ["straighten", "Mean size of recent blocks stored on this node."],
    "Volume moved per day": ["swap_vert", "Sum of transaction outputs confirmed per day."],
    "Transfers by size": ["bar_chart", "Confirmed transfers grouped by amount."],
    "Latest blocks": ["view_list", "Newest blocks stored here, with age and miner."],
    "Node timeline": ["timeline", "This computer's own samples over time: disk, mempool, and sync. It is local history."],
    "Chain data on disk": ["storage", "How the data-folder size changed on this computer."],
    "Mempool size": ["pending_actions", "Mempool byte size sampled on this node."],
    "Recent block size": ["straighten", "Size of blocks this node recently stored."],
    "Miner distribution": ["donut_large", "Which miners found the blocks in the chart window."],
    "Header timing": ["schedule", "Time between headers this node accepted."],
    "pages.analytics.peersTitle": ["hub", "Peers connected right now, with height, address, and traffic."],
    "pages.analytics.addedTitle": ["person_add", "Peers you added with addnode. They stay in the config until you remove them."],
    "pages.analytics.ibdRecoveryTitle": ["healing", "Blocks fetched again after a stall, a timeout, or a bad peer."],
    "pages.analytics.peerDirTitle": ["public", "Addresses learned from the network, including peers this node is not connected to yet."],
    "Top addresses by unspent DOGE": ["leaderboard", "Largest unspent balances in the UTXO set loaded on this node."],
    "Indexer & local catalog": ["storage", "Sidecar database for charts. It is separate from the consensus chainstate."],
    "Forks & deployments": ["call_split", "Dogecoin protocol changes, whether peers agree on the tip, and reorgs this node recorded."],
    "Local tip": ["flag", "This node's header height and tip hash, the reference for the peer comparison."],
    "Peers aligned": ["handshake", "Connected peers whose tip hash matches this node."],
    "Tip diverged": ["warning", "Peers at the same height with a different tip hash: a competing branch, or a stale view."],
    "Peers ahead": ["trending_up", "Peers whose header height is higher than this node's."],
    "pages.analytics.forkHistoryTitle": ["history", "Each consensus change this node enforces, in height order, and whether the chain is already past that height."],
    "Peer tip divergence": ["alt_route", "Each peer's tip compared with this node. Diverged means the same height and a different hash."],
    "Soft-fork deployments": ["rule", "Buried and BIP9 soft forks at this tip, from getdeploymentinfo."],
    "Recent reorg events": ["history", "Fork elections recorded while analytics was on. Detail lists the blocks that were replaced."],
    "pages.analytics.reorgTitle": ["call_split", "Reorgs saved for this network: depth, miners, and the hour they happened."],
    "Total reorgs": ["tag", "How many reorgs are stored in this network's analytics database."],
    "Max depth": ["vertical_align_bottom", "The deepest recorded reorg, in blocks."],
    "AuxPoW involved": ["hub", "How many recorded reorgs included a merge-mined (AuxPoW) block."],
    "Last reorg": ["update", "When the newest recorded reorg happened."],
    "Depth by event": ["bar_chart", "How many blocks each recorded reorg removed."],
    "By hour (UTC)": ["schedule", "Which hours of the day the recorded reorgs fell in."],
    "Miners on displaced tips": ["person_off", "Coinbase addresses that lost blocks in recorded reorgs. A correlation hint from the coinbase output."],
    "pages.console.title": ["terminal", "Run JSON-RPC on this node and read the live log. Calls stay on this machine."],
    "pages.console.activityLog": ["article", "Recent log lines held in memory. Auto-scroll follows new lines."],
    "pages.console.coreProbesTitle": ["health_and_safety", "Read-only health checks on this node. Each button prints JSON in the RPC box. All probes and Maintenance also run verifychain and getindexinfo, which are heavy while chainstate is still replaying."],
    "pages.console.tutorialTitle": ["menu_book", "How to use the RPC form, plus the full tutorial and the HTML method list."],
    "pages.console.cookbookTitle": ["menu_book", "Every JSON-RPC method in this build. Use in Console fills the form. Copy curl or CLI for a script."],
    "pages.console.rpc": ["terminal", "Call one JSON-RPC method on this node. The form talks to the process directly, so HTTP RPC login is not required here."],
    "pages.extensions.title": ["extension", "Optional packages. Install, enable, and open one for its own screen. Wallet use is limited to allowed RPC calls."],
    "settings.extensionsCatalogSources": ["link", "Where this node looks for extension packages: a GitHub folder or a catalog.json URL."],
    "pages.extensions.devManual": ["code", "How to build and package an extension for DogeGo."],
    "settings.title": ["settings", "Options saved in dogecoinconf.json. Many apply the next time the node starts."],
    "settings.servicesTitle": ["toggle_on", "Start or stop pieces of this running process without editing the config file."],
    "settings.generalTitle": ["folder", "Data folder, network, and the optional fixed seed peer."],
    "settings.seedPeerSummary": ["person_pin", "One peer to dial on every start. Leave it empty to use normal peer discovery."],
    "settings.walletTitle": ["account_balance_wallet", "Turn the built-in wallet on, encrypt it, and choose post-quantum send options."],
    "settings.walletBuiltInTitle": ["account_balance_wallet", "Store keys in this data folder and use Send, Receive, and History."],
    "settings.walletEncryptTitle": ["lock", "Encrypt the wallet file. Spending then asks for the passphrase."],
    "settings.walletBackupTitle": ["backup", "Copy the wallet file, or restore one you saved earlier."],
    "settings.walletPqTitle": ["security", "Attach post-quantum commitments to transactions you send. Consensus rules stay the same."],
    "settings.walletHistoryTitle": ["manage_search", "Rescan blocks so the wallet finds its coins. The balance updates when that scan finishes."],
    "settings.syncTitle": ["sync", "How this full node stores blocks, indexes, and the analytics sidecar."],
    "settings.syncOptionsGroup": ["cloud_download", "Block download and storage, including compression of stored bodies."],
    "settings.txIndexMaint": ["manage_search", "Rebuild the transaction index from blocks already on disk. Lookup by txid uses that index."],
    "settings.filterIndexMaint": ["filter_alt", "Rebuild BIP158 block filters from stored blocks, so a wallet can skip blocks with no transactions for it."],
    "settings.syncAnalyticsGroup": ["insights", "Record local charts (reorgs, peer samples) in dogego_analytics.db."],
    "settings.miningGroup": ["hardware", "Solo mining on this node: payout address and, on Windows, the OpenCL GPU miner."],
    "settings.p2pTitle": ["hub", "Listen port, peer limits, and how this node advertises itself."],
    "Pair with another PC on your LAN": ["devices", "Connect to another DogeGo on your local network by its address."],
    "settings.dgrTitle": ["vpn_lock", "Relay settings for a node behind CGNAT that cannot take a direct inbound port."],
    "P2P identity (user-agent)": ["badge", "The name this node sends to peers in its version message."],
    "settings.interfaceTitle": ["palette", "Language, theme, which menu entries show, and the dashboard PIN."],
    "settings.interfaceDisplayGroup": ["palette", "Theme, density, and which sidebar entries are visible."],
    "settings.securityChecklistTitle": ["checklist", "Host and wallet habits worth checking before you leave this node running."],
    "settings.securityTitle": ["pin", "A 6-digit PIN for opening the dashboard. It is separate from the wallet passphrase."],
    "settings.dashboardBindsGroup": ["link", "Address and port the dashboard listens on."],
    "settings.localTlsTitle": ["lock", "Serve the dashboard over HTTPS on this computer, with a certificate kept on this machine."],
    "settings.developerGroup": ["code", "Extra logging and debug switches for people working on the node."],
    "settings.updatesTitle": ["system_update", "Check GitHub for a newer DogeGo release and install it from this screen."],
    "settings.toolsTitle": ["build", "Operator actions from the dashboard, such as rebuilding an index."],
    "settings.advancedTitle": ["tune", "Mempool policy, relay fees, and the RPC username and password."],
    "settings.mempoolGroup": ["pending_actions", "How large the mempool may grow, and the minimum fee to accept a transaction."],
    "settings.packageLimits": ["inventory", "Caps on ancestor and descendant packages, matching Core's limit options."],
    "settings.standardness": ["rule", "Relay policy for script type and transaction shape."],
    "settings.rpcAuthGroup": ["key", "Turn on the HTTP JSON-RPC port and set the username and password clients must send."],
    "settings.coreParityTitle": ["compare_arrows", "Optional address of a Dogecoin Core RPC. Only the compare probes use it."],
    "field.signerCmd.label": ["usb", "Command for an external hardware signer. The keys stay on the device."],
    "settings.zmqTitle": ["notifications", "ZeroMQ sockets that publish new blocks and transactions, in the same shape Core uses."],
    "CI runner (dogego-live)": ["engineering", "Paths and flags for the dogego-live certification runner on this machine."],
    "modals.transaction": ["receipt", "Inputs, outputs, and confirmations for one transaction on this node."],
    "modals.unlockWallet": ["lock_open", "Enter the wallet passphrase so this session can sign. The dashboard PIN is a different secret."],
    "Confirm": ["help", "Confirm or cancel the action in this dialog."],
    "Saving": ["save", "The node is writing your change. Wait until this closes."],
    "settings.restartModalTitle": ["restart_alt", "Restart the DogeGo process so config changes load. The chain resumes from the last saved chainstate."],
    "Dashboard PIN": ["pin", "Enter the 6-digit PIN to open the dashboard."],
    "pages.receive.abNewTitle": ["add_card", "A new receive address. Copy it, and save a label in the address book if you want one."],
    "Confirm send": ["send", "Last look at recipient, amount, and fee before the wallet signs and broadcasts."]
  };

  const ICON_RULES = [
    [/probe|cert|parity|milestone/, "health_and_safety"],
    [/wallet|receive|address/, "account_balance_wallet"],
    [/send|payment|fee/, "payments"],
    [/peer|p2p|network/, "hub"],
    [/mempool|transaction/, "pending_actions"],
    [/fork|reorg/, "call_split"],
    [/min(e|ing)|hashrate/, "hardware"],
    [/sync|ibd|block/, "sync"],
    [/disk|index|catalog/, "storage"],
    [/log|console|rpc/, "terminal"],
    [/setting|config|path/, "settings"],
    [/security|pin|backup/, "shield"],
    [/update/, "system_update"],
    [/family|member/, "groups"],
    [/check/, "receipt_long"],
    [/multisig/, "group"],
    [/doc|tutorial|guide/, "menu_book"],
    [/search|explorer/, "search"],
    [/chart|timeline|metric/, "insights"]
  ];

  function slug(title) {
    const words = String(title || "").match(/[A-Za-z0-9]+/g) || ["item"];
    return words[0].toLowerCase() + words.slice(1).map(function (w) {
      return w.charAt(0).toUpperCase() + w.slice(1).toLowerCase();
    }).join("");
  }

  function clean(s) {
    return String(s || "").replace(/\s+/g, " ").trim();
  }

  function plainTitle(el) {
    const clone = el.cloneNode(true);
    clone.querySelectorAll(".material-icons-round, .help-btn, .section-head-icon").forEach(function (n) { n.remove(); });
    return clean(clone.textContent);
  }

  function i18nKeyOf(el) {
    const own = el.getAttribute("data-i18n");
    if (own) return own;
    const child = el.querySelector("[data-i18n]");
    return child ? child.getAttribute("data-i18n") : "";
  }

  function lookup(el) {
    const key = i18nKeyOf(el);
    const title = plainTitle(el);
    const row = (key && META[key]) || META[title] || null;
    return { key: key, title: title, row: row };
  }

  function storageKey(info) {
    if (info.key) return "sectionHelp." + info.key;
    return "sectionHelp.titles." + slug(info.title);
  }

  function translated(info, fallback) {
    const i18n = global.DogeGoI18n;
    if (!i18n || !i18n.t) return fallback;
    const path = storageKey(info);
    const val = i18n.t(path);
    if (!val || val === path) return fallback;
    return val;
  }

  function inferHelp(el) {
    if (el.closest(".page-hero-text")) {
      const p = el.parentElement && el.parentElement.querySelector(":scope > p");
      const t = clean(p && p.textContent);
      if (t.length > 12) return t;
    }
    const next = el.nextElementSibling;
    if (next && next.matches("p.label, p.field-hint, p.indexing-placeholder-desc, p.send-confirm-lead")) {
      const t = clean(next.textContent);
      if (t.length > 8) return t;
    }
    const parent = el.parentElement;
    if (parent && parent.classList.contains("an-card-head-row")) {
      const sib = parent.nextElementSibling;
      if (sib && (sib.matches("p") || sib.classList.contains("label") || sib.classList.contains("field-hint"))) {
        const t = clean(sib.textContent);
        if (t.length > 12) return t;
      }
    }
    if (el.tagName === "SUMMARY" && parent) {
      const p = parent.querySelector(":scope > p.field-hint, :scope > p.label, :scope > .ui-disclosure-body > p.field-hint, :scope > .ui-disclosure-body > p.label");
      const t = clean(p && p.textContent);
      if (t.length > 12) return t;
    }
    if (parent) {
      const p = Array.prototype.find.call(parent.children, function (c) {
        return c.matches && c.matches("p.label, p.field-hint");
      });
      const t = clean(p && p.textContent);
      if (t.length > 8 && t.length < 420) return t;
    }
    const feat = el.closest(".feat-row, article");
    if (feat) {
      const p = feat.querySelector("p");
      if (p && !el.contains(p)) {
        const t = clean(p.textContent);
        if (t.length > 12 && t.length < 420) return t;
      }
    }
    return "";
  }

  function iconName(info) {
    if (info.row && info.row[0]) return info.row[0];
    const s = info.title.toLowerCase();
    for (let i = 0; i < ICON_RULES.length; i++) {
      if (ICON_RULES[i][0].test(s)) return ICON_RULES[i][1];
    }
    return "info";
  }

  function helpText(el, info) {
    const fallback = (info.row && info.row[1]) || inferHelp(el);
    if (!fallback) return "";
    return translated(info, fallback);
  }

  function hasTopicIcon(el) {
    if (el.closest(".page-hero") && el.tagName === "H1") return true;
    // Headers like .send-confirm-head carry their icon as a sibling just before the title.
    const prev = el.previousElementSibling;
    if (prev && prev.classList.contains("material-icons-round") && !prev.classList.contains("disclosure-chevron")) return true;
    return !!el.querySelector(".material-icons-round:not(.disclosure-chevron)");
  }

  function labelEl(el) {
    const kids = el.children;
    for (let i = 0; i < kids.length; i++) {
      const k = kids[i];
      if (k.classList.contains("material-icons-round")) continue;
      if (k.classList.contains("help-btn")) continue;
      if (k.classList.contains("section-head-icon")) continue;
      if (clean(k.textContent)) return k;
    }
    return null;
  }

  function ensureLabel(el) {
    let label = labelEl(el);
    if (label) {
      label.classList.add("section-head-label");
      return label;
    }
    const span = document.createElement("span");
    span.className = "section-head-label";
    const own = el.getAttribute("data-i18n");
    if (own) {
      span.setAttribute("data-i18n", own);
      span.textContent = clean(el.textContent);
      el.removeAttribute("data-i18n");
      el.textContent = "";
      el.appendChild(span);
      return span;
    }
    const nodes = Array.prototype.slice.call(el.childNodes);
    nodes.forEach(function (n) {
      if (n.nodeType === 3 && clean(n.textContent)) span.appendChild(n);
    });
    if (!clean(span.textContent)) return null;
    el.appendChild(span);
    return span;
  }

  function decorateOne(el) {
    if (!el || el.nodeType !== 1 || el.dataset.sectionDecorated === "1") return;
    if (el.classList.contains("visually-hidden") || el.classList.contains("boot-overlay-title")) return;
    if (el.closest(".boot-overlay, .visually-hidden")) return;
    // Catalog cards and the extension page title already show the package icon and description.
    if (el.classList.contains("ext-card-title") || el.classList.contains("ext-detail-title")) {
      el.dataset.sectionDecorated = "1";
      return;
    }
    const info = lookup(el);
    if (!info.title || info.title.length < 2) return;
    const text = helpText(el, info);
    el.dataset.sectionDecorated = "1";
    el.classList.add("section-head");
    const label = ensureLabel(el);
    if (!label) return;
    if (!hasTopicIcon(el)) {
      const icon = document.createElement("span");
      icon.className = "material-icons-round section-head-icon";
      icon.setAttribute("aria-hidden", "true");
      icon.textContent = iconName(info);
      label.before(icon);
    }
    if (el.querySelector(".help-btn")) return;
    if (!text) return;
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "help-btn section-help-btn";
    btn.setAttribute("aria-label", "Help");
    btn.dataset.sectionKey = storageKey(info);
    btn.setAttribute("data-i18n-help", storageKey(info));
    btn.setAttribute("data-help", text);
    btn.textContent = "?";
    label.after(btn);
  }

  function decorateTree(node) {
    if (!node || node.nodeType !== 1) return;
    if (/^(H1|H2|H3|SUMMARY)$/.test(node.tagName)) decorateOne(node);
    if (node.querySelectorAll) node.querySelectorAll("h1, h2, h3, summary").forEach(decorateOne);
  }

  function refreshTips() {
    document.querySelectorAll(".section-help-btn").forEach(function (btn) {
      const path = btn.getAttribute("data-i18n-help");
      const i18n = global.DogeGoI18n;
      let text = btn.getAttribute("data-help") || "";
      if (i18n && i18n.t && path) {
        const val = i18n.t(path);
        if (val && val !== path) text = val;
      }
      if (!text) return;
      btn.setAttribute("data-help", text);
    });
  }

  function start() {
    decorateTree(document.body);
    const obs = new MutationObserver(function (records) {
      records.forEach(function (rec) {
        rec.addedNodes.forEach(function (n) { decorateTree(n); });
      });
    });
    obs.observe(document.body, { childList: true, subtree: true });
    document.addEventListener("dogego:locale", refreshTips);
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", start);
  } else {
    start();
  }
})(window);

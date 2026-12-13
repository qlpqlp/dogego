// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dogego/analytics"
	"dogego/applog"
	"dogego/chain"
	"dogego/clock"
	"dogego/config"
	"dogego/consensus"
	"dogego/diskspace"
	"dogego/extensions"
	"dogego/httptls"
	"dogego/mempool"
	"dogego/mempressure"
	"dogego/node/dgr"
	"dogego/p2p"
	"dogego/pow"
	"dogego/rpc"
	"dogego/signer"
	"dogego/store"
	"dogego/ui"
	"dogego/version"
	"dogego/wallet"
	"dogego/wire"
	"dogego/zmqnotify"
	"runtime/debug"
)

func isNetTimeout(err error) bool {
	if err == nil {
		return false
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	return errors.Is(err, os.ErrDeadlineExceeded)
}

// Config controls the experimental node process.
type Config struct {
	Network chain.Network
	DataDir string
	// Peer is host:port to dial. If empty, discovers peers via Core DNS hostnames then pnSeed6_* fixed seeds.
	Peer    string
	RPCAddr string // e.g. 127.0.0.1:22555 (mainnet) / 127.0.0.1:44555 (testnet) - empty disables RPC
	// UAComment is optional metadata appended like Core's -uacomment; full sub-version is always /DogeGo:1.14.9(...)/.
	UAComment string

	// WebUIAddr is the dashboard listen address (e.g. 127.0.0.1:2013). Empty disables the web UI.
	WebUIAddr string
	// WebUINoBrowser skips opening the default system browser when the web UI starts.
	WebUINoBrowser bool

	// EnableWallet loads wallet.json under the per-network chain directory.
	EnableWallet bool
	// Mine enables in-process background solo mining (testnet and mainnet).
	Mine bool
	// MiningAddress is an optional P2PKH payout for generate / solo mining.
	// A valid address for this network is the coinbase payout. Empty or invalid
	// falls back to the wallet receive address.
	MiningAddress string
	// GpuMiner prefers in-process GPU (OpenCL) when available.
	GpuMiner bool
	// GpuMinerPath deprecated; ignored.
	GpuMinerPath string
	// GpuMinerArgs deprecated; ignored.
	GpuMinerArgs string
	// GpuMinerDevice is "gpu" or "cpu" for the in-process hasher preference.
	GpuMinerDevice string
	// ConfSavePath is where dogecoinconf.json is read/written from the web Settings page.
	ConfSavePath string
	// EffectiveFile is the merged config shown in Settings (GET /api/config).
	EffectiveFile config.File
	// Stop requests graceful shutdown (same as Ctrl+C).
	Stop func()
	// Restart spawns a replacement node after a short delay then stops this process.
	Restart func() error
	// ApplyUpdate launches a verified update binary, replaces the install path, then stops this process.
	ApplyUpdate func(newExePath string) error
	// WaitParentPID waits for a prior process to exit before acquiring the datadir lock (web restart).
	WaitParentPID int
	// RawBlockBackfill is resolved post-genesis full-block fetch depth (0 = genesis only). Ignored when FullNode is false.
	RawBlockBackfill int
	// FullNode enables downloading and storing raw block payloads (false = SPV / headers-only mode).
	FullNode bool
	// NodeMode is "full" or "spv" for the web dashboard (must match FullNode semantics).
	NodeMode string
	// AllowUnverifiedMempool skips coinbase/script mempool admission (local testing only; not full-node safe).
	AllowUnverifiedMempool bool
	// FullRBF enables mempoolfullrbf-style replacement of non-signaling conflicts (default false).
	FullRBF bool
	// Standard is mempool relay standardness (dust, OP_RETURN, bare multisig).
	Standard consensus.StandardPolicy
	// MempoolLimits configures maxtxfee and package count/size limits.
	MempoolLimits consensus.MempoolRelayLimits
	// BlockMaxWeight is the GBT / mining weight limit (0 = consensus default).
	BlockMaxWeight int
	// NoTxIndex disables indexes/tx and a smaller default tip raw-block batch (full node only).
	NoTxIndex bool
	// BlockStorageOpts selects bundled blk*.dat and/or zstd compression for raw blocks.
	BlockStorageOpts store.BlockStorageOpts
	// TxIndexEmbedTx when false uses offset-only tx index entries (smaller disk).
	TxIndexEmbedTx bool
	// RpcUser / RpcPassword enable HTTP Basic auth on JSON-RPC when RpcUser is non-empty (from config file).
	RpcUser     string
	RpcPassword string
	// RpcCookie writes chaindatadir/.cookie on each start and enables HTTP Basic with those credentials (Core-style).
	RpcCookie bool
	// RpcAllowIP is extra JSON-RPC client allowlist (Core -rpcallowip); loopback always allowed.
	RpcAllowIP []string
	// RpcWhitelist restricts JSON-RPC methods when non-empty.
	RpcWhitelist []string
	// RpclimitPerMin / RpcAuthMaxFail optional JSON-RPC rate limits (see rpc/rpclimit.go).
	RpclimitPerMin int
	RpcAuthMaxFail int
	// P2PConnectivity is classic, cgnat, or both (see ParseP2PMode).
	P2PConnectivity string
	// Firewall is auto|always|never (OS firewall rules for P2P; see netfw package).
	Firewall string
	// Upnp is auto|enable|disable (UPnP/NAT-PMP port mapping; Core -upnp).
	Upnp string
	// ZmqPub* are Core -zmqpub* bind addresses (empty = disabled).
	ZmqPubHashBlock string
	ZmqPubHashTx    string
	ZmqPubRawTx     string
	ZmqPubRawBlock  string
	MaxOutbound     int
	MaxInbound      int
	// BlockSyncWorkers is parallel block-download TCP sessions (0 = derive from MaxOutbound).
	BlockSyncWorkers int
	// MaxOrphanTx caps the P2P orphan pool (0 = default 100).
	MaxOrphanTx int
	// MaxMempoolMB / MempoolExpiryHours configure mempool byte cap and max age (Core -maxmempool / -mempoolexpiry).
	MaxMempoolMB       int
	MempoolExpiryHours int
	// PersistMempool auto load/save dogego_mempool.json (Core -persistmempool).
	PersistMempool bool
	// ReindexChainstate wipes the chainstate at startup and replays stored blocks from
	// genesis (Core -reindex-chainstate). The reindex-chainstate request file under the
	// network datadir has the same effect for launches without CLI flags.
	ReindexChainstate bool
	// AlertNotify runs a shell command when chain warnings change after sync (Core -alertnotify).
	AlertNotify string
	// AssumeValid is Core -assumevalid block hash hex (empty = network default; "0" = verify all scripts).
	AssumeValid string
	// CheckpointsEnabled enforces Core mapCheckpoints header hashes during sync (Core -checkpoints).
	CheckpointsEnabled bool
	// MaxTipAge is Core -maxtipage in seconds (0 = default 86400).
	MaxTipAge int
	// RpcTLS / WebUITLS optional PEM paths for native TLS (both cert and key required per listener).
	RpcTLS           httptls.Pair
	WebUITLS         httptls.Pair
	localTLSMaterial *httptls.LocalMaterial
	// DogeGoRelayCGNAT configures integrated QUIC reachability relay (NODE_DOGEGO_RELAY_CGNAT).
	DogeGoRelayCGNAT config.DogeGoRelayCGNAT
	// CoreRPCAddr / CoreRPCUser / CoreRPCPassword for Core dumpwallet fallback (dogego_importwalletdat).
	CoreRPCAddr     string
	CoreRPCUser     string
	CoreRPCPassword string
	// SignerCmd runs an HWI-compatible external signer for PSBT (enumeratesigners, walletprocesspsbt).
	SignerCmd string
	// UpdateChecker optional shared release checker (tray + web UI). When nil, one is created for the datadir.
	UpdateChecker *version.UpdateChecker
	// OnWebUIReady runs once after the dashboard HTTP listener is up (dual-peer spawn, etc.).
	OnWebUIReady func()
}

// Run uses one outbound TCP peer (MVP). Dogecoin Core maintains several outbound (+ inbound)
// connections for redundancy and parallel block download; adding that requires a peer manager and
// one read loop per socket. Header sync and tip-window full blocks can overlap on this single link.
func Run(ctx context.Context, cfg Config) error {
	fmt.Fprintln(os.Stderr, version.Banner())
	nodeStart := time.Now()
	if cfg.DataDir == "" {
		return fmt.Errorf("node: -datadir is required")
	}
	p, err := chain.ParamsFor(cfg.Network)
	if err != nil {
		return err
	}
	// p.Port stays the network default (22556 / 44556) so DNS seeds and host-only
	// addnode still dial the Dogecoin port. A custom "port" is only what we listen
	// on, advertise, and forward.
	listenPort := p.Port
	if port := cfg.EffectiveFile.EffectiveP2PPort(); port > 0 && port <= 65535 {
		listenPort = port
	}
	if !cfg.EffectiveFile.DNSSeedLookupEnabled() {
		p = chain.WithoutDNSSeeds(p)
	} else if len(cfg.EffectiveFile.DNSSeeds) > 0 {
		p = chain.WithDNSSeeds(p, cfg.EffectiveFile.DNSSeeds)
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return err
	}
	baseDataAbs := cfg.DataDir
	if a, err := filepath.Abs(cfg.DataDir); err == nil {
		baseDataAbs = a
	}
	if err := resolveNodeTLS(&cfg, baseDataAbs); err != nil {
		return fmt.Errorf("node: %w", err)
	}
	if err := cfg.RpcTLS.Validate(); err != nil {
		return fmt.Errorf("node: %w", err)
	}
	if err := cfg.WebUITLS.Validate(); err != nil {
		return fmt.Errorf("node: %w", err)
	}
	analyticsOn := cfg.FullNode && cfg.EffectiveFile.EmbeddedAnalyticsEnabled()
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		return err
	}
	chainRoot, migrated, err := PrepareChainDataDir(cfg.DataDir, cfg.Network, g80)
	if err != nil {
		return err
	}
	if migrated {
		fmt.Fprintf(os.Stderr, "DogeGo: chain data now under %s (per-network layout, like Core)\n", chainRoot)
	}
	if baseDataAbs == "" {
		baseDataAbs = cfg.DataDir
		if a, err := filepath.Abs(cfg.DataDir); err == nil {
			baseDataAbs = a
		}
	}
	chainDataAbs := chainRoot
	if a, err := filepath.Abs(chainRoot); err == nil {
		chainDataAbs = a
	}
	if n := rpc.SweepGeneratedImportDumps(chainDataAbs); n > 0 {
		fmt.Fprintf(os.Stderr, "DogeGo: removed %d leftover wallet import dump(s)\n", n)
	}
	procLock, err := store.AcquireProcessLock(chainDataAbs)
	if err != nil {
		// Web UI restart: parent may still be releasing the lock for a moment.
		if cfg.WaitParentPID > 0 {
			// The parent can still be flushing chainstate. Wait out the same
			// budget the replacement used, instead of giving up after 15s.
			deadline := time.Now().Add(RestartReplacementWait)
			for time.Now().Before(deadline) {
				time.Sleep(200 * time.Millisecond)
				procLock, err = store.AcquireProcessLock(chainDataAbs)
				if err == nil {
					break
				}
			}
		}
	}
	if err != nil {
		return fmt.Errorf("%w - only one dogego node per network datadir; stop the other process first", err)
	}
	defer procLock.Release()
	updateChecker := cfg.UpdateChecker
	if updateChecker == nil {
		updateChecker = version.NewUpdateChecker(baseDataAbs)
	}
	updateChecker.Start(ctx)
	updateChecker.PrintNotice(os.Stderr)
	learnedAddrsPath := filepath.Join(chainRoot, "learned_addrs.json")
	bootstrapAddrBook, _ := LoadAddrBook(learnedAddrsPath)
	netSlug := "testnet"
	if cfg.Network == chain.MainnetDogecoin {
		netSlug = "mainnet"
	}
	jpath := filepath.Join(chainRoot, "headers.bin")
	needsUncleanRepair := HasUncleanShutdown(chainRoot)
	clearUncleanOnExit := false
	// Registered first so it runs last (after timed flushes). Only clears when this run marked unclean at ready.
	defer func() {
		if clearUncleanOnExit {
			ClearUncleanShutdown(chainRoot)
		}
	}()
	// Header journal / raw stores open AFTER the web UI listens so conf→browser is not blocked
	// by local chain data load (headers.bin, blk*.dat probe, indexes).
	var j *store.HeaderJournal
	lateUI := &ui.LateRefs{}
	pool := mempool.New(5000)
	pool.SetPolicy(cfg.MaxMempoolMB, cfg.MempoolExpiryHours)
	pool.SetIncrementalRelayFeePerKB(consensus.IncrementalRelayFeePerKB())
	pool.SetTipHeightFn(func() int64 {
		if j == nil {
			return -1
		}
		h, err := j.TipHeight()
		if err != nil {
			return -1
		}
		return h
	})
	maxOrphan := cfg.MaxOrphanTx
	if maxOrphan <= 0 {
		maxOrphan = mempool.DefaultMaxOrphans
	}
	orphans := mempool.NewOrphanPool(maxOrphan)
	peerFeeFilters := NewFeeFilterSet()
	go func() {
		poolTick := time.NewTicker(10 * time.Minute)
		orphanTick := time.NewTicker(mempool.OrphanTxExpireInterval * time.Second)
		confirmTick := time.NewTicker(10 * time.Second)
		defer poolTick.Stop()
		defer orphanTick.Stop()
		defer confirmTick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-poolTick.C:
				if n := pool.PruneExpired(); n > 0 {
					applog.Line("mempool", fmt.Sprintf("expired %d mempool transaction(s)", n))
				}
			case <-orphanTick.C:
				if n := orphans.PruneExpired(); n > 0 {
					applog.Line("mempool", fmt.Sprintf("expired %d orphan transaction(s)", n))
				}
			case <-confirmTick.C:
				bs := mempoolSweepStore.Load()
				if n := dropMempoolTxsAlreadyInChain(bs, pool, orphans); n > 0 {
					applog.Line("mempool", fmt.Sprintf("removed %d mempool/orphan tx(s) already mined or spent on chain", n))
				}
			}
		}
	}()
	banMgr := rpc.LoadFileBanManager(filepath.Join(chainRoot, "banlist.json"))
	policyBanLifted := banMgr.DropBansMatchingReason(policyBanReasonSubstrings())
	SetPeerDownloadBanHooks(banMgr, nil)
	misbehavior := NewMisbehaviorTracker(banMgr)
	misbehaviorPath := filepath.Join(chainRoot, "misbehavior_scores.json")
	LoadMisbehaviorScores(misbehavior, misbehaviorPath)
	misbehavior.ForgetHosts(policyBanLifted)
	saturatedScores := misbehavior.DropSaturatedScores()
	if len(policyBanLifted) > 0 || saturatedScores > 0 {
		_ = SaveMisbehaviorScores(misbehavior, misbehaviorPath)
	}
	misbehavior.SetPersistPath(misbehaviorPath)
	defer func() { _ = SaveMisbehaviorScores(misbehavior, misbehaviorPath) }()
	// The in-memory ring feeds /api/logs (cap 5000). At a live tip the node logs
	// several lines per second, so 1200 entries covered about two minutes and a
	// hibernate/resume incident was gone before anyone could read it.
	activity := applog.New(activityRingEntries)
	applog.Register(activity)
	defer applog.Register(nil)
	if len(policyBanLifted) > 0 {
		applog.Line("net", fmt.Sprintf("lifted %d mempool-policy peer ban(s); txn conflicts are not misbehavior", len(policyBanLifted)))
	}
	if saturatedScores > 0 {
		applog.Line("net", fmt.Sprintf("cleared %d saturated misbehavior score(s) left by relay rejects", saturatedScores))
	}
	debugPath := strings.TrimSpace(cfg.EffectiveFile.DebugLogFile)
	if debugPath != "" && !filepath.IsAbs(debugPath) {
		debugPath = filepath.Join(chainRoot, debugPath)
	} else if debugPath == "" {
		// Core writes <datadir>/debug.log unconditionally; -debug only adds
		// categories. DogeGo used to open the file only with -debug, so a sync
		// problem after sleep or a crash left no durable trace. Info lines
		// (the same ones the dashboard Console shows) now always reach disk,
		// rotated at 100 MiB with one .1 backup. Debug/Trace still need -debug.
		debugPath = filepath.Join(chainRoot, "debug.log")
	}
	if err := applog.Configure(cfg.EffectiveFile.DebugLevel, cfg.EffectiveFile.Debug, debugPath, cfg.EffectiveFile.PrintToConsole); err != nil {
		fmt.Fprintf(os.Stderr, "debug log: %v\n", err)
	}
	defer applog.RegisterFile(nil)
	if p := applog.FilePath(); p != "" {
		applog.Line("config", "detailed debug log: "+p+" (level="+applog.GetLevel().String()+")")
	}
	var rbStore *store.RawBlockStore
	var txIx *store.TxIndex
	var addrIx *store.AddrIndex
	var filterIx *store.BlockFilterIndex
	// Chain stores + wallet open after ui.Start (see below) so the dashboard opens first.
	localServices := chain.EffectiveP2PServices(p, false, cfg.DogeGoRelayCGNAT.AdvertiseServiceBit(), cfg.FullNode)
	var dgrMgr *dgr.Manager
	var dgrAdvertiseP2P string
	var disk *wallet.Disk
	var spvBloom *SPVBloomClient
	peerSlot := "Starting"
	if cfg.Peer != "" {
		peerSlot = "Connecting"
	}
	subVer := chain.BuildSubVersion(cfg.EffectiveFile.EffectiveUAComment())
	p2pSettings, err := ParseP2PMode(cfg.P2PConnectivity, cfg.MaxOutbound, cfg.MaxInbound)
	if err != nil {
		return err
	}
	// Firewall rules can prompt UAC / netsh and delay the dashboard. Do it after UI opens.
	rpcPort := rpc.ListenPort(cfg.RPCAddr)
	rpcRemote := false
	if rpc.BindsBeyondLoopback(cfg.RPCAddr) {
		if allow, err := rpc.ParseRPCAllowList(cfg.RpcAllowIP); err == nil && allow.AllowsRemoteClients() {
			rpcRemote = true
		}
	}
	dgrUDP := 0
	// Open UDP early whenever DGR is enabled so both-mode can auto-promote to
	// operator when classic inbound appears (custom listen port included).
	if cfg.DogeGoRelayCGNAT.Enabled || cfg.DogeGoRelayCGNAT.RoleInbound() {
		dgrUDP = cfg.DogeGoRelayCGNAT.EffectiveRelayPort()
	}
	go ensureOSFirewall(cfg.Firewall, p2pSettings.Listen, listenPort, rpcPort, rpcRemote, dgrUDP)
	// Open analytics after the web UI listens - Pebble open can delay the browser.
	var analyticsStore *analytics.SharedStore
	runtimeSvc := NewRuntimeServices(RuntimeServicesConfig{
		Parent:   ctx,
		Pool:     pool,
		FullNode: cfg.FullNode,
		AnalyticsCfg: func() analytics.SidecarConfig {
			var rawCounter analytics.RawBlockBinCounter
			if rbStore != nil {
				rawCounter = rbStore
			}
			var sharedDB *analytics.DB
			if analyticsStore != nil {
				sharedDB = analyticsStore.Writer()
			}
			return analytics.SidecarConfig{
				ChainRoot:      chainDataAbs,
				NetworkSlug:    netSlug,
				GenesisHashHex: pow.BlockHashHex(g80[:]),
				Journal:        j,
				RawBlocks:      rawCounter,
				DB:             sharedDB,
				SampleMetrics: func() analytics.LiveMetrics {
					m := analytics.LiveMetrics{}
					if pool != nil {
						m.MempoolTxs = pool.Count()
						m.MempoolBytes = int64(pool.TotalBytes())
					}
					hB, tB, utxoB := analytics.ChainHeaderIndexBytes(chainDataAbs)
					rB := int64(0)
					if rbStore != nil {
						if cheap, err := rbStore.BytesOnDisk(); err == nil {
							rB = cheap
						}
					} else {
						if n, err := store.SumBundledBlkDatBytes(filepath.Join(chainDataAbs, "rawblocks")); err == nil {
							rB = n
						}
					}
					m.HeadersBytes, m.RawBlocksBytes, m.TxIndexBytes = hB, rB, tB
					m.ChainDataBytes = hB + rB + tB + utxoB
					if rbStore != nil && j != nil {
						if tip, err := j.TipHeight(); err == nil && tip >= 0 {
							if h80, err := j.ReadHeaderAt(tip); err == nil {
								if payload, err := rbStore.Get(pow.BlockHashLE(h80)); err == nil {
									m.MaxRecentBlockBytes = int64(len(payload))
								}
							}
						}
					}
					return m
				},
				Log:  applog.Line,
				Tick: 25 * time.Second,
			}
		},
	})
	runtimeSvc.SetRPCConfigured(cfg.RPCAddr != "")
	var earlyRPC *rpc.EarlyServer
	var nodeRPCAuth *rpc.RPCAuth
	if cfg.RPCAddr != "" {
		nodeRPCAuth = buildNodeRPCAuth(cfg, chainDataAbs)
		es, err := rpc.StartEarlyListen(cfg.RPCAddr, cfg.RpcTLS, nodeRPCAuth, func(err error) {
			runtimeSvc.SetRPCListening(false)
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				applog.Line("rpc", "JSON-RPC stopped: "+err.Error())
			}
		})
		if err != nil {
			applog.Line("rpc", "JSON-RPC listen: "+err.Error())
		} else {
			earlyRPC = es
			runtimeSvc.SetRPCListening(true)
			if cfg.RpcTLS.Enabled() {
				applog.Line("rpc", "JSON-RPC listening with TLS on "+cfg.RPCAddr+" (warming up)")
			} else {
				applog.Line("rpc", "JSON-RPC listening on "+cfg.RPCAddr+" (warming up)")
			}
		}
	}
	var conn net.Conn
	var connectedAddr string
	var mw *MsgWriter
	var soloMode bool
	var headerCatchUpPending atomic.Bool
	headerAttachCh := make(chan headerSyncPeer, 1)
	headerRecoverKickCh := make(chan struct{}, 1)
	var soloMiningOn atomic.Bool
	var coinbasePay atomic.Value // miningPayout
	var coinbasePayLogged atomic.Bool
	go publishTrayActivity(ctx, &soloMiningOn)
	soloMineKick := make(chan struct{}, 1)
	var miningRT *SoloMiningRuntime
	var p2pNetCtr *netByteCounter
	var peerFromHandshake *wire.DecodedVersion
	var peerMgr *PeerMgr
	var walletSendBridge *ui.WalletSendBridge
	var walletTxsBridge *ui.WalletTxsBridge
	var rawFill progressiveRawState
	registerActiveRawSync(&rawFill)
	var blockStore *BlockStoreCtx
	var utxoCache *store.UtxoCache
	processRAMMB, ramExplicit, ramPeers := effectiveProcessRAMMB(cfg.EffectiveFile.ProcessRAMMB, baseDataAbs)
	if cfg.FullNode {
		if cfg.Stop != nil {
			stopFn := cfg.Stop
			diskspace.SetStop(func() { go stopFn() })
		}
		diskspace.Start(chainRoot, func(paused bool) {
			rawFill.mu.Lock()
			rawFill.diskPressurePaused = paused
			rawFill.mu.Unlock()
		})
		ramMB := processRAMMB
		ramBytes := int64(ramMB) * 1024 * 1024
		// Pin the governor ceiling before any poll can raise SetMemoryLimit to CapPercent of RAM.
		mempressure.SetConfiguredCapBytes(ramBytes)
		debug.SetMemoryLimit(ramBytes)
		startSharedMemoryBudget(baseDataAbs, netSlug, ramBytes)
		if note := cgroupMemoryNote(); note != "" {
			applog.Line("mem", note)
		}
		if ramExplicit && ramPeers >= 2 {
			if tot := systemTotalMemoryMB(); tot > 0 && int64(ramMB)*int64(ramPeers) > tot {
				applog.Line("mem", fmt.Sprintf("dual-run: each process_ram_mb ceiling is %d MB (%d processes can exceed %d MB host RAM). Lower process_ram_mb if the machine struggles.", ramMB, ramPeers, tot))
			}
		}
		if ramExplicit && cfg.EffectiveFile.ProcessRAMMB > ramMB {
			applog.Line("mem", fmt.Sprintf("process_ram_mb %d MB is above the memory budget; using %d MB", cfg.EffectiveFile.ProcessRAMMB, ramMB))
		}
		if ramExplicit {
			applog.Line("mem", fmt.Sprintf("process RAM cap %d MB (process_ram_mb set in Settings; honoured as a hard ceiling for the Go heap)", ramMB))
		} else if ramPeers >= 2 {
			applog.Line("mem", fmt.Sprintf("process RAM auto cap %d MB (dual-run shares one host budget across %d processes; set process_ram_mb to choose another per-process ceiling)", ramMB, ramPeers))
		} else {
			autoPct := config.AutoProcessRAMPercent
			if tot := systemTotalMemoryMB(); tot > 0 && tot <= int64(config.SmallHostRAMMB) {
				autoPct = config.SmallHostProcessRAMPercent
			}
			applog.Line("mem", fmt.Sprintf("process RAM auto cap %d MB (%d%% of %d MB memory budget; set process_ram_mb in Settings to choose another ceiling)", ramMB, autoPct, systemTotalMemoryMB()))
		}
		startHeapLimitGuard(ctx, ramBytes, ramExplicit, func() *store.UtxoCache {
			if blockStore != nil {
				return blockStore.Utxo
			}
			return utxoCache
		})
		// The chainstate working set (Core -dbcache) is the one budget that must fit
		// under the process cap; size it now so the Pebble chainstate opens with it.
		SetUtxoChainstateBudgetMB(config.EffectiveDBCacheMBWithProcessRAM(cfg.EffectiveFile.DBCacheMB, systemFreeMemoryMB(), ramMB))
		// Start early so poll keeps SetMemoryLimit at the configured ceiling; hooks attach after stores open.
		mempressure.Start(mempressure.Hooks{
			SetLevel: func(level int) {
				rawFill.mu.Lock()
				rawFill.ramPressureLevel = level
				rawFill.mu.Unlock()
			},
		})
	}
	var bodyReplay bodyReplayTracker
	var assistRegistry *AssistPeerRegistry
	var blockPeerScorer *BlockPeerScorer
	var assistCandidates *BlockAssistCandidates
	var discoveryFeed *PeerDiscoveryFeed
	var discoveredPeers []string
	var onChainTruncatedAfter func(int64)
	var uiContiguous atomic.Int64
	uiContiguous.Store(-1)
	var syncCheckpointFloor atomic.Int64
	syncCheckpointFloor.Store(-1)
	// Seed UI coverage from checkpoint before BlockStoreCtx exists so the dashboard never
	// flashes 0 bodies while UTXO/snapshot load runs (SoftSeed attaches the same tip later).
	if cp, err := store.LoadRawBlockSyncCheckpoint(chainRoot); err == nil && cp.ContiguousRawHeight >= 0 {
		uiContiguous.Store(cp.ContiguousRawHeight)
		syncCheckpointFloor.Store(cp.ContiguousRawHeight)
	}
	contiguousForUI := func() int64 {
		if blockStore != nil {
			// Cache-only: EffectiveContiguousForIBD probes HasStoredBody and used to stall
			// getblockchaininfo / getmininginfo / SyncSnapshot for tens of seconds while
			// locators.jnl loaded. IBD workers still call EffectiveContiguousForIBD.
			if h := blockStore.EffectiveContiguousCached(syncCheckpointFloor.Load()); h >= 0 {
				return h
			}
		}
		if v := uiContiguous.Load(); v >= 0 {
			return v
		}
		return -1
	}
	chainWorkCache := NewChainWorkCache()
	// Warm after headers open (deferred below with lateUI).
	var primaryCmpctHBFrom, primaryCmpctHBTo bool
	chainRPC := "test"
	if cfg.Network == chain.MainnetDogecoin {
		chainRPC = "main"
	}
	var chainRPCPaths *rpc.DataPaths
	var extMgr *extensions.Manager
	medianPeerOffset := func() int32 {
		if peerMgr != nil {
			return peerMgr.MedianTimeOffset()
		}
		if peerFromHandshake != nil {
			return wire.TimeOffsetSeconds(peerFromHandshake, time.Now().Unix())
		}
		return 0
	}
	ibdSnapshotPaths := func() *rpc.DataPaths {
		return mergeChainWorkIntoIBDPaths(
			mergeContiguousHeightIntoIBDPaths(
				mergeUtxoIntoIBDPaths(
					snapshotIBDPaths(chainRPCPaths, chain.EffectiveMaxTipAge(cfg.MaxTipAge), medianPeerOffset),
					utxoCache,
				),
				contiguousForUI,
			),
			j,
			chainWorkCache,
		)
	}
	var cachedIBD rpc.ChainIBDSnapshot
	var cachedIBDAt int64
	var cachedIBDMu sync.Mutex
	coreIBDSnap := func() rpc.ChainIBDSnapshot {
		if j == nil {
			return rpc.ChainIBDSnapshot{}
		}
		now := time.Now().UnixNano()
		cachedIBDMu.Lock()
		defer cachedIBDMu.Unlock()
		if cachedIBDAt > 0 && now-cachedIBDAt < int64(500*time.Millisecond) {
			return cachedIBD
		}
		cachedIBD = ChainIBDSnapshot(j, chainRPC, rbStore, ibdSnapshotPaths())
		cachedIBDAt = now
		return cachedIBD
	}
	headerSyncDiagFn := func() map[string]interface{} {
		if j == nil {
			return map[string]interface{}{"warming_up": true}
		}
		tip, ok := j.DiskTip()
		if !ok {
			return nil
		}
		paths := ibdSnapshotPaths()
		chainActive := int64(-1)
		if blockStore != nil {
			chainActive = ChainActiveHeight(j, rbStore, utxoCache, blockStore.ContiguousRawHeight)
		}
		out := rpc.HeaderSyncDiagnostics(j, tip, chainActive, paths)
		if out == nil {
			out = map[string]interface{}{}
		}
		rpc.MergeUtxoOperatorSummary(out, paths, chainActive)
		return out
	}
	var recoverHeaderJournalUI func() (HeaderJournalRecoveryResult, error)
	var afterHeaderJournalRewind func(HeaderJournalRecoveryResult)
	var uiRPCInvoke func(string, []json.RawMessage) map[string]interface{}
	if cfg.WebUIAddr != "" {
		walletSendBridge = &ui.WalletSendBridge{}
		walletTxsBridge = &ui.WalletTxsBridge{}
		chainDisplay := "testnet"
		if cfg.Network == chain.MainnetDogecoin {
			chainDisplay = "mainnet"
		}
		p2pSnap := func() map[string]any {
			if j == nil {
				return map[string]any{
					"wired":                true,
					"peer_dialing":         true,
					"warming_up":           true,
					"connections_total":    0,
					"connections_outbound": 0,
				}
			}
			tipH, _ := j.DiskTip()
			if tipH < 0 {
				tipH, _, _ = j.SyncTipFromDisk()
			}
			cont := contiguousForUI()
			// Dashboard P2P snap must stay under LiveFeed's ~5s overlay timeout.
			// ChainActiveHeight walks connect/UTXO state and regularly hung the overlay,
			// leaving /api/live on a dialing stub while /api/peers (longer wait) looked fine.
			chainActive := cont
			if utxoCache != nil {
				if uh := utxoCache.TipHeight(); uh >= 0 {
					chainActive = uh
				}
			}
			extras := P2PExtrasFromNode(assistRegistry, blockPeerScorer, chainActive, cont, rawFill.syncWorkerCount(), dedicatedHeaderRunning(), DedicatedHeaderPeerAddr())
			ibdProg := rawFill.snapshotForUI()
			enrichIBDProgressSnapshotLight(ibdProg, j, blockStore)
			appendIBDHoleDiagnostics(ibdProg, blockStore, &rawFill)
			if sum := rawFill.IBDIncidentsSummary(); len(sum) > 0 {
				ibdProg["ibd_incidents"] = sum
			}
			extras.IBDProgress = IBDProgressWithDiscoveryFeed(ibdProg, assistCandidates, discoveryFeed)
			ibdSnap := coreIBDSnap()
			mergeCoreIBDIntoProgress(extras.IBDProgress, ibdSnap)
			out := BuildP2PUISnapshot(p2pSettings, peerMgr, connectedAddr, peerSlot, extras)
			if dir := GlobalPeerDirectory(); dir != nil {
				if extras != nil && extras.Assist != nil {
					for _, s := range extras.Assist.Snapshot() {
						dir.Observe(s.Addr, 0, 0, "", "assist", true, 0, "")
					}
				}
				if connectedAddr != "" {
					startH := int32(0)
					ua := ""
					svc := uint64(0)
					if peerFromHandshake != nil {
						startH = peerFromHandshake.StartHeight
						ua = peerFromHandshake.UserAgent
						svc = peerFromHandshake.Services
					}
					dir.Observe(connectedAddr, svc, startH, ua, "primary", true, 0, "")
				}
			}
			dialing := false
			if v, ok := out["peer_dialing"].(bool); ok {
				dialing = v
			}
			out["chain_active_height"] = ibdSnap.Blocks
			out["initialblockdownload"] = ibdSnap.IBD
			out["verification_progress"] = ibdSnap.VerificationProgress
			out["peer_addr"] = connectedAddr
			out["local_protocol_version"] = p.ProtocolVersion
			out["local_user_agent"] = subVer
			out["local_services_hex"] = rpc.FormatServicesHex(localServices)
			if dgrMgr != nil {
				dgrSnap := dgrMgr.MetricsSnapshot()
				if cfg.DogeGoRelayCGNAT.RoleInbound() {
					if ext, ok := out["upnp_external"].(string); ok && ext != "" {
						dgrMgr.SetAdvertiseHost(ext, cfg.DogeGoRelayCGNAT.EffectiveRelayPort())
						if host, _, err := net.SplitHostPort(ext); err == nil && host != "" {
							dgrAdvertiseP2P = net.JoinHostPort(host, fmt.Sprintf("%d", listenPort))
						} else {
							dgrAdvertiseP2P = net.JoinHostPort(strings.TrimSpace(ext), fmt.Sprintf("%d", listenPort))
						}
						dgrSnap = dgrMgr.MetricsSnapshot()
					}
				}
				out["dogego_relay_cgnat"] = dgrSnap
				if v, ok := dgrSnap["using_relay"].(bool); ok {
					out["using_relay"] = v
					if v {
						out["active_relay"] = dgrSnap["active_relay"]
					}
				}
			} else if cfg.DogeGoRelayCGNAT.Enabled {
				out["dogego_relay_cgnat"] = map[string]any{"enabled": true, "starting": true}
			}
			if p2pNetCtr != nil {
				out["tcp_bytes_recv"] = p2pNetCtr.Recv()
				out["tcp_bytes_sent"] = p2pNetCtr.Sent()
			}
			if peerFromHandshake != nil {
				out["peer_protocol_version"] = peerFromHandshake.ProtocolVersion
				out["peer_user_agent"] = peerFromHandshake.UserAgent
				out["peer_services_hex"] = rpc.FormatServicesHex(peerFromHandshake.Services)
			}
			peerStart := BestAdvertisedPeerHeight(peerFromHandshake, peerMgr, blockStore)
			if peerStart > 0 {
				out["peer_start_height"] = peerStart
			}
			headerCatchUp := headerCatchUpPending.Load()
			bodyIBDPaused := blockStore != nil && ShouldPauseHeaderCatchUpForBodyIBD(blockStore, peerStart)
			if bodyIBDPaused {
				headerCatchUp = false
			}
			out["header_catch_up_pending"] = headerCatchUp
			out["dogego_body_ibd_header_paused"] = bodyIBDPaused
			out["block_assist_active"] = BlockAssistWorkersActive()
			if hint := headerSyncRecoveryHintStr(); hint != "" {
				out["dogego_header_sync_recovery"] = hint
			}
			connTotal, connOut := 0, 0
			if v, ok := out["connections_total"].(int); ok {
				connTotal = v
			}
			if v, ok := out["connections_outbound"].(int); ok {
				connOut = v
			}
			assistN := 0
			if v, ok := out["block_assist_connections"].(int); ok {
				assistN = v
			}
			lowestMissing := int64(-1)
			inFlightBatches := 0
			bpm := 0.0
			contigBPM := 0.0
			if prog := extras.IBDProgress; prog != nil {
				if v, ok := prog["lowest_missing_height"].(int64); ok {
					lowestMissing = v
				}
				if v, ok := prog["in_flight_batches"].(int); ok {
					inFlightBatches = v
				}
				if v, ok := prog["blocks_per_minute"].(float64); ok {
					bpm = v
				}
				if v, ok := prog["contiguous_blocks_per_minute"].(float64); ok {
					contigBPM = v
				}
			}
			recHint := ""
			if h, ok := out["dogego_header_sync_recovery"].(string); ok {
				recHint = h
			}
			connectBPM := 0.0
			connectLag := int64(0)
			if blockStore != nil && utxoCache != nil {
				connectLag = ConnectCatchUpLag(blockStore, utxoCache)
				connectBPM = IBDConnectBlocksPerMinute()
			}
			headerAge := int64(0)
			if j != nil && tipH >= 0 {
				t := headerTipBlockTimeUnix(j, tipH)
				nowU := time.Now().Unix()
				if t > 0 && nowU > t {
					headerAge = nowU - t
				}
			}
			out["dogego_sync_activity"] = BuildSyncActivitySnapshot(SyncActivityInput{
				HeaderTip:                 tipH,
				PeerStartHeight:           peerStart,
				HeaderCatchUpPending:      headerCatchUp,
				BodyIBDHeaderPaused:       bodyIBDPaused,
				HeaderRecoveryRunning:     headerRecoveryRunning(),
				DedicatedHeaderRunning:    dedicatedHeaderRunning(),
				PrimaryPeer:               connectedAddr,
				PeerDialing:               dialing,
				ConnectionsTotal:          connTotal,
				ConnectionsOutbound:       connOut,
				BlockAssistActive:         BlockAssistWorkersActive(),
				BlockAssistConnections:    assistN,
				ContiguousBodies:          cont,
				ChainActiveHeight:         chainActive,
				ConnectLag:                connectLag,
				ConnectBlocksPerMinute:    connectBPM,
				ContiguousBlocksPerMinute: contigBPM,
				LowestMissing:             lowestMissing,
				InFlightBatches:           inFlightBatches,
				BlocksPerMinute:           bpm,
				HeaderRecoveryHint:        recHint,
				HeaderTipAgeSec:           headerAge,
			})
			annotateCmpctHBCounts(out, peerMgr, primaryCmpctHBTo, primaryCmpctHBFrom)
			return out
		}
		var (
			p2pUICacheMu  sync.Mutex
			p2pUICached   map[string]any
			p2pUICachedAt time.Time
		)
		p2pSnapForDashboard := func() map[string]any {
			p2pUICacheMu.Lock()
			if time.Since(p2pUICachedAt) < 750*time.Millisecond && p2pUICached != nil {
				s := cloneStringAnyMap(p2pUICached)
				p2pUICacheMu.Unlock()
				return s
			}
			p2pUICacheMu.Unlock()
			s := p2pSnap()
			p2pUICacheMu.Lock()
			p2pUICached = cloneStringAnyMap(s)
			p2pUICachedAt = time.Now()
			p2pUICacheMu.Unlock()
			return s
		}
		runtimeSvc.SetP2PStatus(p2pSnapForDashboard)
		if peerSlot == "Starting" || peerSlot == "Connecting" {
			if cfg.Peer == "" {
				peerSlot = "Connecting"
			} else {
				peerSlot = cfg.Peer
			}
		}
		u, err := ui.Start(ctx, ui.StartConfig{
			ListenAddr:   cfg.WebUIAddr,
			TLS:          cfg.WebUITLS,
			GenesisHash:  pow.BlockHashHex(g80[:]),
			ChainDisplay: chainDisplay,
			Network:      netSlug,
			NodeMode:     cfg.NodeMode,
			PeerLabel:    &peerSlot,
			RPCAddr:      cfg.RPCAddr,
			RPCSnapshot: func() (listening, dispatchReady bool) {
				return runtimeSvc.RPCListening(), runtimeSvc.RPCDispatchReady()
			},
			Journal:        j,
			Late:           lateUI,
			RawBlocks:      rbStore,
			StorageSummary: nativeStorageSummary(chainRoot, func() *store.RawBlockStore { return rbStore }, func() *store.TxIndex { return txIx }, contiguousForUI),
			TxIndex:        txIx,
			AddrIndex:      addrIx,
			Pool:           pool,
			OpenBrowser:    cfg.WebUIAddr != "" && !cfg.WebUINoBrowser,
			Wallet:         disk,
			WalletScanning: WalletIsScanning,
			MineRequested:  cfg.Mine,
			MiningActive:   &soloMiningOn,
			MiningPayout: func() (string, string) {
				pay := loadCoinbasePay(&coinbasePay)
				return pay.Addr, pay.Source
			},
			MemoryBudget: func() ui.MemoryBudgetInfo {
				total := systemTotalMemoryMB()
				eff := processRAMMB
				auto := config.AutoProcessRAMMB(total)
				if !ramExplicit && ramPeers >= 2 {
					auto = eff
				}
				info := ui.MemoryBudgetInfo{
					TotalRAMMB:            total,
					AutoProcessRAMMB:      auto,
					EffectiveProcessRAMMB: eff,
					ProcessRAMExplicit:    cfg.EffectiveFile.ProcessRAMMB > 0,
					EffectiveDBCacheMB:    config.EffectiveDBCacheMBWithProcessRAM(cfg.EffectiveFile.DBCacheMB, systemFreeMemoryMB(), eff),
					// Smallest cap that still leaves the minimum dbcache room under the reserve.
					MinRecommendedProcessRAMMB: config.MinAutoDBCacheMB + config.ProcessRAMBudgetReserveMB,
				}
				if bs := blockStore; bs != nil {
					if bs.DbCacheMB > 0 {
						info.EffectiveDBCacheMB = bs.DbCacheMB
					}
					if u := bs.Utxo; u != nil {
						info.ChainstateDiskBacked = u.DiskBacked()
						info.UtxoWorkingSetMB = u.ApproxMemoryBytes() >> 20
					}
				}
				return info
			},
			ConfSavePath:             cfg.ConfSavePath,
			EffectiveFile:            cfg.EffectiveFile,
			Stop:                     cfg.Stop,
			Restart:                  cfg.Restart,
			ApplyUpdate:              cfg.ApplyUpdate,
			BaseDataDir:              baseDataAbs,
			ChainDataDir:             chainDataAbs,
			ActivityLog:              activity,
			PubkeyHashAddrID:         p.PubkeyHashAddrID,
			EmbeddedAnalyticsSidecar: analyticsOn,
			AnalyticsRead: func() (*analytics.SideDetail, error) {
				if analyticsStore != nil {
					return analyticsStore.ReadDetail()
				}
				return analytics.ReadSideDetail(filepath.Join(chainDataAbs, "dogego_analytics.db"))
			},
			Services:    runtimeSvc,
			WalletSend:  walletSendBridge,
			WalletTxs:   walletTxsBridge,
			P2PSnapshot: p2pSnapForDashboard,
			PeerSessionCounts: func() (inbound, outbound, total int) {
				extras := &P2PUIExtras{
					Assist:                 assistRegistry,
					DedicatedHeaderRunning: dedicatedHeaderRunning(),
					DedicatedHeaderAddr:    DedicatedHeaderPeerAddr(),
				}
				c := computeSyncPeerCounts(peerMgr, connectedAddr, extras)
				return c.connectionsInbound, c.connectionsOutbound, c.connectionsTotal
			},
			DGRSnapshot: func() map[string]any {
				if dgrMgr != nil {
					return dgrMgr.MetricsSnapshot()
				}
				if cfg.DogeGoRelayCGNAT.Enabled {
					return map[string]any{"enabled": true, "starting": true}
				}
				return map[string]any{"enabled": false}
			},
			ContiguousRawHeight: contiguousForUI,
			SyncSnapshot: func() rpc.SyncSnapshot {
				return BuildLiveSyncSnapshot(j, blockStore, utxoCache, disk, contiguousForUI)
			},
			IBDIncidents: func() []map[string]interface{} {
				incs := rawFill.IBDIncidentsSnapshot()
				if len(incs) == 0 {
					return nil
				}
				out := make([]map[string]interface{}, 0, len(incs))
				for i := len(incs) - 1; i >= 0; i-- {
					inc := incs[i]
					out = append(out, map[string]interface{}{
						"height":      inc.Height,
						"hash":        inc.HashHex,
						"state":       inc.State,
						"peer":        inc.Peer,
						"opened_at":   inc.OpenedAt,
						"updated_at":  inc.UpdatedAt,
						"fix_action":  inc.FixAction,
						"filled_at":   inc.FilledAt,
						"duration_ms": inc.DurationMs,
					})
				}
				return out
			},
			PeerDirectory: func() map[string]interface{} {
				if d := GlobalPeerDirectory(); d != nil {
					return d.Snapshot()
				}
				return map[string]interface{}{"peers": []interface{}{}, "stats": map[string]interface{}{}}
			},
			ChainIBDSync:   coreIBDSnap,
			HeaderSyncDiag: headerSyncDiagFn,
			RecoverHeaderJournal: func() (int64, int64, bool, error) {
				if recoverHeaderJournalUI == nil {
					return 0, 0, false, fmt.Errorf("header recovery not ready yet")
				}
				res, err := recoverHeaderJournalUI()
				return res.TipBefore, res.TipAfter, res.Rewound, err
			},
			RPCInvoke: func(method string, params []json.RawMessage) map[string]interface{} {
				if uiRPCInvoke == nil {
					if method == "getpeerinfo" {
						return map[string]interface{}{
							"jsonrpc": "1.0",
							"id":      1,
							"result":  []interface{}{},
						}
					}
					return map[string]interface{}{
						"jsonrpc": "1.0",
						"id":      1,
						"error":   map[string]interface{}{"code": -1, "message": "RPC not ready yet"},
					}
				}
				return uiRPCInvoke(method, params)
			},
			Extensions:       extMgr,
			ExtensionManager: func() *extensions.Manager { return extMgr },
			BlockStats:       BlockStatsIndexer,
			UtxoCache:        func() *store.UtxoCache { return utxoCache },
			OrphanCount: func() int {
				if orphans != nil {
					return orphans.Count()
				}
				return 0
			},
			OrphanTxIDs: func() []string {
				if orphans != nil {
					return orphans.SnapshotIDs(120)
				}
				return nil
			},
			OrphanTxSizes: func() map[string]int {
				if orphans != nil {
					return orphans.SerializedSizes(120)
				}
				return nil
			},
			OrphanRaw: func(txid string) ([]byte, bool) {
				if orphans != nil {
					return orphans.GetRaw(txid)
				}
				return nil, false
			},
			PeerFeeFilterMax: peerFeeFilters.Max,
			UpdateChecker:    updateChecker,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "web UI: %v\n", err)
		} else if u != "" {
			fmt.Fprintf(os.Stderr, "web UI: %s (opens in browser; sync continues in background)\n", u)
			if cfg.OnWebUIReady != nil {
				go cfg.OnWebUIReady()
			}
			// Begin peer discovery while chain stores / UTXO load continue so the dashboard
			// shows "Connecting to peers" and addrbook feed data before full P2P startup.
			if discoveryFeed == nil {
				discoveryFeed = NewPeerDiscoveryFeed(p2p.ImmediateSeedAddresses(p))
			} else {
				for _, a := range p2p.ImmediateSeedAddresses(p) {
					discoveryFeed.Note(a)
				}
			}
			go func() {
				applog.Line("net", "starting early peer discovery (fixed seeds now; DNS in background)")
				addrs := p2p.DiscoverAddresses(ctx, p, func(msg string) { applog.Line("net", msg) })
				discoveredPeers = addrs
				for _, a := range addrs {
					discoveryFeed.Note(a)
				}
			}()
		}
	}
	// Load local chain data only after the dashboard is listening/opened.
	{
		oj, oerr := store.OpenHeaderChain(chainRoot, g80[:])
		if oerr != nil {
			return oerr
		}
		j = oj
		lateUI.Journal.Store(j)
		chainWorkCache.Warm(j)
		h0, herr := j.ReadHeaderAt(0)
		if herr != nil {
			return fmt.Errorf("headers journal: read genesis: %w", herr)
		}
		if !bytes.Equal(h0, g80[:]) {
			return fmt.Errorf("%s: headers.bin genesis does not match this build's %s genesis (height 0 bytes differ). "+
				"Peers will send headers that fail with 'bad prev'. Delete %q and restart, or use a -datadir that matches -network",
				netSlug, netSlug, jpath)
		}
	}
	if cfg.FullNode {
		blockOpts := cfg.BlockStorageOpts
		if blockOpts.Layout == "" {
			blockOpts = store.DefaultBlockStorageOpts()
		}
		rawDir := filepath.Join(chainRoot, "rawblocks")
		if from, to, up := store.BlockStorageUpgrade(blockOpts, rawDir); up {
			applog.Line("block", fmt.Sprintf("block storage upgrade %s/zstd=%v → %s/zstd=%v (legacy per-file bodies stay readable under rawblocks/legacy/; new blocks append bundled)",
				from.Layout, from.Zstd, to.Layout, to.Zstd))
		}
		if rb, rerr := store.OpenRawBlockStoreWithOpts(chainRoot, blockOpts); rerr != nil {
			fmt.Fprintf(os.Stderr, "raw blocks dir: %v\n", rerr)
		} else {
			rbStore = rb
			lateUI.RawBlocks.Store(rbStore)
			// Defer locator preload until after SoftSeed + early RPC. Loading locators.jnl
			// (~100MiB → multi-GB map) concurrently with the UTXO snapshot starved startup
			// and made the Web UI show 0 bodies for minutes.
			go func(raw *store.RawBlockStore) {
				raw.ReconcileCountCacheFromDisk()
				raw.RefreshPayloadBytes()
			}(rbStore)
		}
		if !cfg.NoTxIndex {
			if ix, ierr := store.OpenTxIndexWithOpts(chainRoot, cfg.TxIndexEmbedTx); ierr != nil {
				fmt.Fprintf(os.Stderr, "tx index dir: %v\n", ierr)
			} else {
				txIx = ix
			}
		}
		var addrIxLocal *store.AddrIndex
		if txIx != nil {
			lateUI.TxIndex.Store(txIx)
			if ax, aerr := store.OpenAddrIndex(chainRoot); aerr != nil {
				fmt.Fprintf(os.Stderr, "addr index dir: %v\n", aerr)
			} else {
				addrIxLocal = ax
				addrIx = ax
				lateUI.AddrIndex.Store(addrIx)
			}
			if fx, ferr := store.OpenBlockFilterIndex(chainRoot); ferr != nil {
				fmt.Fprintf(os.Stderr, "block filter index: %v\n", ferr)
			} else {
				filterIx = fx
			}
		}
		if rbStore != nil {
			rbStore.EnableTxIndexing(txIx, txIx != nil)
			if addrIxLocal != nil && txIx != nil {
				addrIxLocal.SetResolver(txIx, rbStore)
				rbStore.EnableAddrIndexing(addrIxLocal, true)
			}
		}
	}
	localServices = chain.EffectiveP2PServices(p, filterIx != nil, cfg.DogeGoRelayCGNAT.AdvertiseServiceBit(), cfg.FullNode)
	if cfg.EnableWallet {
		wpath := filepath.Join(chainRoot, "wallet.json")
		disk, err = wallet.LoadOrCreate(wpath, p.PubkeyHashAddrID)
		if err != nil {
			return fmt.Errorf("wallet: %w", err)
		}
		lateUI.Wallet.Store(disk)
		defer disk.Close()
		if cfg.Network == chain.MainnetDogecoin && !disk.IsEncrypted() {
			applog.Line("wallet", "SECURITY: mainnet wallet.json is not encrypted; run encryptwallet before storing funds")
		}
		if cfg.EffectiveFile.UACommentUseNodeTipEnabled() && !disk.NodeTipEnabled() {
			if _, err := disk.EnableNodeTip(); err != nil {
				applog.Line("wallet", "node tip: "+err.Error())
			}
		}
		runWalletAutoLock(ctx, disk)
	}
	if cfg.FullNode {
		walletAddr := ""
		if disk != nil {
			walletAddr = disk.Address()
		}
		pay, warn := resolveMiningPayout(p, cfg.MiningAddress, walletAddr)
		coinbasePay.Store(pay)
		noteMiningPayout(&coinbasePayLogged, pay, warn, cfg.Mine)
		miningAddrEarly := pay.Addr
		preferGPU := cfg.GpuMiner && config.NormalizeGpuMinerDevice(cfg.GpuMinerDevice) != "cpu"
		miningRT = NewSoloMiningRuntime(SoloMiningRuntimeConfig{
			Parent:        ctx,
			Active:        &soloMiningOn,
			Kick:          soloMineKick,
			MineRequested: func() bool { return cfg.Mine },
			PayoutAddress: miningAddrEarly,
			PayoutSource:  pay.Source,
			RestartNote:   "Enable mining in Settings → Mining to persist after restart. Start/stop here applies to this run only.",
			Eligible: func() (bool, string) {
				if cfg.NodeMode != "full" && !cfg.FullNode {
					return false, "full node required for background mining"
				}
				if loadCoinbasePay(&coinbasePay).Addr == "" {
					return false, "enable wallet or set miningaddress in config"
				}
				detail := "in-process solo mining (legacy or AuxPoW)"
				if preferGPU {
					detail += "; GPU preferred when OpenCL is available"
				}
				return true, detail
			},
		})
		if miningAddrEarly != "" {
			miningRT.Configure(SoloMinerOpts{MiningAddr: miningAddrEarly, PayoutSource: pay.Source, PreferGPU: preferGPU})
		}
		runtimeSvc.SetMining(miningRT)
	}
	if !cfg.FullNode && disk != nil {
		spvBloom = NewSPVBloomClient(disk, p, j)
		if spvBloom.Active() {
			applog.Line("spv", "BIP37 wallet bloom filter ready (filtered-block sync against NODE_BLOOM peers)")
		}
	}
	if analyticsOn && analyticsStore == nil {
		var aerr error
		analyticsStore, aerr = analytics.OpenShared(filepath.Join(chainDataAbs, "dogego_analytics.db"))
		if aerr != nil {
			applog.Line("indexer", "analytics shared store: "+aerr.Error())
		} else if analyticsStore != nil {
			defer func() { _ = analyticsStore.Close() }()
		}
	}
	var auxJ *store.HeaderAuxJournal
	auxPath := filepath.Join(chainRoot, "headers_aux.bin")
	if hcount, err := j.Count(); err == nil {
		if auxJ, err = store.OpenHeaderAuxJournal(auxPath, hcount); err != nil {
			fmt.Fprintf(os.Stderr, "header aux journal: %v - rebuilding aligned index (backup: headers_aux.bin.corrupt)\n", err)
			fmt.Fprintf(os.Stderr, "rebuilding headers_aux.bin for %d header(s)…\n", hcount)
			if auxJ, err = store.RecoverHeaderAuxJournal(auxPath, hcount); err != nil {
				fmt.Fprintf(os.Stderr, "header aux rebuild: %v\n", err)
			} else {
				applog.Line("headers", fmt.Sprintf("rebuilt headers_aux.bin for %d header(s); will backfill auxpow from raw blocks when available", hcount))
			}
		}
		if auxJ != nil {
			defer auxJ.FlushOffsetIndex()
			store.SetBootStatus(store.BootStatus{
				Stage:  "startup",
				Detail: "Validating header chain…",
			})
			if tip, err := j.TipHeight(); err == nil {
				if act := consensus.AuxpowActivationHeight(p.Net); act > 0 && tip >= act {
					if err := consensus.ValidateStoredHeaders(j, auxJ, p, act, act, time.Now().Unix()); err != nil {
						applog.Line("headers", fmt.Sprintf("headers_aux.bin invalid at activation height %d (%v) - rebuilding aux index", act, err))
						if auxJ, err = store.RecoverHeaderAuxJournal(auxPath, hcount); err != nil {
							fmt.Fprintf(os.Stderr, "header aux rebuild: %v\n", err)
						} else {
							applog.Line("headers", "rebuilt headers_aux.bin after activation-height auxpow check failed")
						}
					}
				}
			}
		}
	}
	store.SetBootStatus(store.BootStatus{
		Stage:  "startup",
		Detail: "Initializing network and chainstate…",
	})
	if cfg.Mine && p.IsRebootTestnet() {
		applog.Line("mining", "reboot testnet mining active (scrypt PoW; background loop every 15s)")
	}
	addedNodes := NewAddedNodeStore()
	LoadAddedNodesFromConfig(addedNodes, cfg.EffectiveFile.AddedNodes, int(p.Port))
	if n := len(addedNodes.List()); n > 0 {
		applog.Line("net", fmt.Sprintf("addnode: %d persistent peer(s) from config", n))
	}
	dgrMgr = bootDGR(ctx, cfg, p2pSettings.Mode, netSlug, listenPort, p, addedNodes, &dgrAdvertiseP2P, func() []dgr.P2PRelayPeer {
		if peerMgr == nil {
			return nil
		}
		return peerMgr.RelayCGNATPeers()
	}, &peerMgr, chainRoot, &cfg.EffectiveFile, func(operator bool) {
		base := localServices &^ chain.ServiceDogeGoRelayCGNAT
		if operator {
			base |= chain.ServiceDogeGoRelayCGNAT
		}
		localServices = base
		if peerMgr != nil {
			peerMgr.SetLocalServices(base)
		}
		if operator {
			applog.Line("dgr", "advertising NODE_DOGEGO_RELAY_CGNAT on new P2P handshakes")
		} else {
			applog.Line("dgr", "stopped advertising NODE_DOGEGO_RELAY_CGNAT until inbound returns")
		}
	})
	if dgrMgr != nil {
		defer dgrMgr.Close()
		defer ClearDGRTunnelDial()
	}
	var primaryDGRTunneled bool
	var lastSentFeeFilter uint64
	lastFeeFilterPoll := time.Now()
	lastSoloAttachTry := time.Now()
	lastAlertNotifyPoll := time.Now()
	var alertNotifySt alertNotifyState
	var primaryCmpctPending *cmpctPending
	var primaryLastSend, primaryLastRecv, primaryLastBlock, primaryLastTx time.Time
	var primaryPing peerPingTracker
	var primaryExclude PrimaryExclude
	var lastPrimaryRedial time.Time
	var primaryRedialStreak int
	lastTxIndexRepairPoll := time.Now()
	lastHeaderTopUp := time.Time{}
	lastConnectGapPoll := time.Time{}
	lastLiveLoopAt := time.Now() // refreshed immediately before the live P2P loop (startup probe is not hibernate)
	lastIBDProgressLog := time.Now()
	lastAssistCandRefresh := time.Now()
	lastGetAddrPoll := time.Now()
	lastIBDStallRecover := time.Time{}
	lastIBDThroughputBoost := time.Time{}
	lastBodyIBDPump := time.Time{}
	lastHeaderCatchUpResumeKick := time.Time{}
	var bodyIBDHeaderWasPaused bool
	lastHeaderDiscoveryPoll := time.Time{}
	lastAuxBackfillPoll := time.Now()
	lastAutoRecoverPoll := time.Now()
	var utxoQuarantinedOnStartup bool
	// When bodies still lag headers, defer the UTXO snapshot load so outbound
	// peers / getheaders / body getdata start immediately (MemeBlocks-style).
	deferUtxoSnapshot := false
	var deferredUtxoCh chan struct {
		cache       *store.UtxoCache
		quarantined bool
	}
	if cfg.FullNode && j != nil {
		if tip, err := j.TipHeight(); err == nil && tip >= 0 {
			contig := int64(-1)
			if cp, err := store.LoadRawBlockSyncCheckpoint(chainRoot); err == nil {
				contig = cp.ContiguousRawHeight
			}
			// Defer when bodies lag headers (IBD) OR when headers were rewound below
			// stored bodies (contig > tip). Loading a multi-GB UTXO snapshot first left
			// the node at 0 peers while tip sat at the auxpow boundary after a bad rewind.
			if contig < 0 || contig != tip || tip >= 50_000 {
				deferUtxoSnapshot = true
			}
		}
	}
	utxoSnapPath := ""
	if cfg.FullNode && rbStore != nil && txIx != nil {
		utxoSnapPath = store.UtxoSnapshotPath(chainRoot)
		if armReindexChainstate(cfg.ReindexChainstate, chainRoot) {
			applog.Line("utxo", "reindex-chainstate requested: chainstate will be rebuilt from stored blocks")
		}
		if deferUtxoSnapshot {
			utxoCache = store.NewUtxoCache()
			SetUtxoSnapshotLoadPending(true)
			applog.Line("utxo", "headers/bodies still lagging: deferring UTXO snapshot load so peer download starts first")
		} else {
			var err error
			utxoCache, utxoQuarantinedOnStartup, err = LoadUtxoSnapshotAtStartup(utxoSnapPath, chainRoot, j, rbStore, p.Net)
			if err != nil {
				fmt.Fprintf(os.Stderr, "utxo snapshot load: %v\n", err)
				utxoCache = store.NewUtxoCache()
			} else if utxoCache != nil && utxoCache.TipHeight() >= 0 {
				durable := durableUtxoTipHeight(utxoCache)
				InitIBDUtxoSnapshotFromTip(durable)
				ClampChainActiveManifestToDurableTip(nil, utxoCache, chainRoot)
				applog.Line("utxo", fmt.Sprintf("loaded snapshot through height %d (%d outputs, durable tip %d)", utxoCache.TipHeight(), utxoCache.Count(), durable))
				if m, err := store.LoadChainActiveManifest(chainRoot); err == nil && m != nil && m.UtxoTipHeight == durable {
					applog.Line("utxo", fmt.Sprintf("chain connect checkpoint restored (bodies through %d)", m.ContiguousRawHeight))
				}
			} else if utxoQuarantinedOnStartup {
				applog.Line("utxo", "starting with empty UTXO cache; replay connect from stored bodies")
			}
		}
	}
	tipWait := rpc.NewTipWaiter()
	// saveUtxoNow flushes the chainstate on demand (no connect stop, no close).
	saveUtxoNow := func() {
		if utxoCache == nil || utxoCache.TipHeight() < 0 {
			return
		}
		if err := PersistUtxoSnapshotIfAligned(blockStore, utxoCache, store.UtxoSnapshotPath(chainRoot), "requested"); err != nil {
			applog.Line("utxo", "requested snapshot save: "+err.Error())
		}
	}
	if utxoCache != nil {
		// The chainstate flush starts the moment shutdown begins (ctx cancel), in
		// parallel with the other defers and under its own budget, instead of being
		// the last 12 s step of a 25 s force-exit window. blockStore is assigned
		// later in Run; the runner reads the pointer when it fires.
		flushRunner := newChainstateShutdownFlush(func() *BlockStoreCtx { return blockStore }, utxoCache, chainRoot)
		go func() {
			<-ctx.Done()
			flushRunner.run()
		}()
		defer func() {
			// Run returning without ctx cancellation (error path) also flushes.
			go flushRunner.run()
			if !flushRunner.wait(ChainstateShutdownFlushBudget) {
				applog.Line("utxo", "shutdown chainstate flush still running after "+ChainstateShutdownFlushBudget.String()+"; interrupted flush is replayed on next start")
				return
			}
			if !utxoCache.DiskBacked() {
				return
			}
			if !RunWithTimeout(ShutdownFlushBudget, func() {
				if err := utxoCache.Close(); err != nil {
					applog.Line("utxo", "chainstate close: "+err.Error())
				} else {
					applog.Line("utxo", "chainstate flushed and closed")
				}
			}) {
				applog.Line("utxo", "chainstate close timed out after "+ShutdownFlushBudget.String()+"; interrupted flush is replayed on next start")
			}
		}()
	}
	// Tx / address / filter indexes share one Pebble database. Deferred before the raw
	// store flush (defers run last-in-first-out) so it closes after the final Put-path
	// index batches were written.
	defer func() {
		if !RunWithTimeout(ShutdownFlushBudget, func() {
			if err := store.CloseIndexDBs(); err != nil {
				applog.Line("index", "index db close: "+err.Error())
			}
		}) {
			applog.Line("index", "index db close timed out after "+ShutdownFlushBudget.String())
		}
	}()
	if rbStore != nil {
		defer func() {
			if !RunWithTimeout(ShutdownFlushBudget, func() {
				if err := rbStore.Flush(); err != nil {
					applog.Line("block", "raw block write-behind flush: "+err.Error())
				}
			}) {
				applog.Line("block", "raw block write-behind flush timed out after "+ShutdownFlushBudget.String())
			}
		}()
	}
	feeHistoryPath := filepath.Join(chainDataAbs, "fee_history.json")
	feeEstimatesDatPath := filepath.Join(chainDataAbs, "fee_estimates.dat")
	feeHistory := consensus.NewFeeHistory(0)
	if loaded, err := consensus.LoadFeeHistoryFile(feeHistoryPath, 0); err != nil {
		applog.Line("mempool", "fee_history load: "+err.Error())
	} else if loaded != nil {
		feeHistory = loaded
		applog.Line("mempool", fmt.Sprintf("loaded fee history (%d blocks)", feeHistory.BlockCount()))
	}
	if best, stats, err := consensus.ReadCoreFeeEstimatesDat(feeEstimatesDatPath); err != nil {
		applog.Line("mempool", "fee_estimates.dat load: "+err.Error())
	} else if stats != nil {
		feeHistory.ApplyCoreConfirmStats(best, stats)
		applog.Line("mempool", "loaded fee_estimates.dat (Core TxConfirmStats)")
	}
	if utxoCache != nil && utxoCache.TipHeight() >= 0 {
		connected := utxoCache.TipHeight()
		feeHistory.CatchUpBlockHeights(connected)
		if n := feeHistory.ApplyLoadedPendingTracks(connected); n > 0 {
			applog.Line("mempool", fmt.Sprintf("restored %d fee-estimator pending track(s) from fee_history.json", n))
		}
	}
	var feeSaveMu sync.Mutex
	persistFeeHistory := func() {
		feeSaveMu.Lock()
		defer feeSaveMu.Unlock()
		if err := feeHistory.SaveFile(feeHistoryPath); err != nil {
			applog.Line("mempool", "fee_history save: "+err.Error())
		}
		if err := feeHistory.SaveCoreFeeEstimatesDat(feeEstimatesDatPath); err != nil {
			applog.Line("mempool", "fee_estimates.dat save: "+err.Error())
		}
	}
	saveFeeHistory := func() {
		// Core flushes fee_estimates.dat on a disk cadence, not per historical IBD block.
		// AfterPut used to NotifyBlockHeight+save on every stored height (6 lanes, same .tmp).
		if blockStore != nil && BodiesBehindHeaders(blockStore) {
			return
		}
		persistFeeHistory()
	}
	defer func() {
		if !RunWithTimeout(ShutdownFlushBudget, persistFeeHistory) {
			applog.Line("mempool", "fee_history save timed out after "+ShutdownFlushBudget.String())
		}
	}()
	blockStore = NewBlockStoreCtx(j, auxJ, p, rbStore, txIx, utxoCache)
	mempoolSweepStore.Store(blockStore)
	blockStore.Mempool = pool
	SetAdvertisedHeightSink(blockStore)
	blockStore.ChainWork = chainWorkCache
	blockStore.NetworkSlug = netSlug
	if cfg.FullNode {
		baselineDB := config.EffectiveDBCacheMBWithProcessRAM(cfg.EffectiveFile.DBCacheMB, systemFreeMemoryMB(), processRAMMB)
		var reclaimCache *store.UtxoCache
		var reclaimDiskBacked bool
		mempressure.UpdateHooks(mempressure.Hooks{
			SetLevel: func(level int) {
				rawFill.mu.Lock()
				rawFill.ramPressureLevel = level
				rawFill.mu.Unlock()
			},
			SetDBCacheMB: func(mb int) {
				if utxoCache != nil {
					utxoCache.SetBudgetBytes(int64(mb) << 20)
				}
			},
			BaselineDBCacheMB: baselineDB,
			SetWriteBehindMaxBytes: func(n int64) {
				if rbStore != nil {
					rbStore.SetWriteBehindMaxBytes(n)
				}
			},
			FlushWorkingSet: func() {
				// Debounce: hard pressure polls every 5s. 15s is enough to spill
				// dirty coins so GC can reclaim; 60s let PrivateUsage climb to
				// 10 GiB on 8 GiB hosts and froze RPC.
				u := utxoCache
				if blockStore != nil && blockStore.Utxo != nil {
					u = blockStore.Utxo
				}
				// A small working set has nothing to give back; flushing it every
				// 15 s only added fsyncs while hard came from fixed caches.
				if u == nil || u.ApproxMemoryBytes() < hardFlushMinWorkingSet {
					return
				}
				rawFill.mu.Lock()
				if !rawFill.hardFlushAt.IsZero() && time.Since(rawFill.hardFlushAt) < 15*time.Second {
					rawFill.mu.Unlock()
					return
				}
				rawFill.hardFlushAt = time.Now()
				rawFill.mu.Unlock()
				flushUtxoSingleFlight(u)
			},
			Stats: func() mempressure.LiveStats {
				u := utxoCache
				bs := blockStore
				if bs != nil && bs.Utxo != nil {
					u = bs.Utxo
				}
				st := memoryLiveStats(bs, &rawFill, rbStore)
				if u != nil {
					st.UTXOWorkingSetBytes = u.ApproxMemoryBytes()
					st.PebbleCacheBytes = u.PebbleBlockCacheBytes()
				}
				return st
			},
			TrimWorkingSet: func() {
				u := utxoCache
				if blockStore != nil && blockStore.Utxo != nil {
					u = blockStore.Utxo
				}
				if u != nil {
					u.TrimCleanWorkingSet()
				}
			},
			CatchUpNeeds: func() mempressure.CatchUpNeeds {
				return catchUpNeedsForMempressure(blockStore, cfg.NoTxIndex)
			},
			ReclaimableBytes: func() int64 {
				u := utxoCache
				if blockStore != nil && blockStore.Utxo != nil {
					u = blockStore.Utxo
				}
				// Only the governor poll calls this, one call at a time. DiskBacked
				// takes the cache lock, so ask until it is true and then remember:
				// a poll must not wait behind a long ConnectBlock.
				if u != reclaimCache || !reclaimDiskBacked {
					reclaimCache, reclaimDiskBacked = u, u != nil && u.DiskBacked()
				}
				return reclaimableMemoryBytes(u, reclaimDiskBacked, rbStore)
			},
		})
	}
	if cfg.FullNode && rbStore != nil {
		// Block statistics (pools, fees, tx/day) only read stored bodies; arm it as
		// soon as the store exists so the dashboard has data without waiting for
		// the primary peer session to settle.
		bsCtx := blockStore
		startBlockStatsIndexer(ctx, chainDataAbs, j, rbStore, p, func() bool {
			return rawFill.hasDownloadInFlight() || ShouldFreezeSecondaryWorkDuringBodyIBD(bsCtx)
		})
	}
	if deferUtxoSnapshot && utxoSnapPath != "" {
		deferredUtxoCh = make(chan struct {
			cache       *store.UtxoCache
			quarantined bool
		}, 1)
		go func(path string) {
			loaded, quarantined, err := LoadUtxoSnapshotAtStartup(path, chainRoot, j, rbStore, p.Net)
			if err != nil {
				fmt.Fprintf(os.Stderr, "utxo snapshot load (deferred): %v\n", err)
				applog.Line("utxo", "deferred chainstate open failed ("+err.Error()+"); opening empty disk chainstate so ConnectBlock cannot retain the full UTXO set in RAM")
				if fallback, q2, oerr := store.OpenUtxoCache(chainRoot, utxoChainstateBudgetBytes.Load()); oerr == nil {
					loaded, quarantined = fallback, true
					_ = q2
				} else {
					fmt.Fprintf(os.Stderr, "utxo chainstate fallback open: %v\n", oerr)
					deferredUtxoCh <- struct {
						cache       *store.UtxoCache
						quarantined bool
					}{cache: blockStore.Utxo}
					return
				}
			}
			if loaded == nil {
				if fallback, q2, oerr := store.OpenUtxoCache(chainRoot, utxoChainstateBudgetBytes.Load()); oerr == nil {
					loaded, quarantined = fallback, q2
				} else {
					deferredUtxoCh <- struct {
						cache       *store.UtxoCache
						quarantined bool
					}{cache: blockStore.Utxo}
					return
				}
			}
			// Keep one stable cache pointer. RPC, wallet, mempool, shutdown, and
			// connect hooks may already hold the startup cache; swapping pointers
			// here made the loaded snapshot invisible to some consumers.
			if blockStore.Utxo != nil && loaded != blockStore.Utxo {
				blockStore.Utxo.AdoptStateFrom(loaded)
				loaded = blockStore.Utxo
			} else {
				blockStore.Utxo = loaded
			}
			if loaded.TipHeight() >= 0 {
				durable := durableUtxoTipHeight(loaded)
				InitIBDUtxoSnapshotFromTip(durable)
				ClampChainActiveManifestToDurableTip(blockStore, loaded, chainRoot)
				applog.Line("utxo", fmt.Sprintf("deferred snapshot loaded through height %d (%d outputs, durable tip %d)", loaded.TipHeight(), loaded.Count(), durable))
			}
			deferredUtxoCh <- struct {
				cache       *store.UtxoCache
				quarantined bool
			}{cache: loaded, quarantined: quarantined}
		}(utxoSnapPath)
	}
	if analyticsStore != nil {
		blockStore.Analytics = analyticsStore.Writer()
	}
	if rbStore != nil {
		rbStore.SetDeferIndexing(func() bool {
			return ShouldDeferTxIndexOnPut(blockStore)
		})
	}
	// Soft-seed BEFORE early RPC/UI and before any HasStoredBody (locator load). Otherwise
	// ContiguousRawHeight / RPC polls can race SoftSeed on contiguousMu and freeze startup.
	contigSeed := int64(-1)
	if rbStore != nil && blockStore != nil {
		if cp, err := store.LoadRawBlockSyncCheckpoint(chainRoot); err == nil && cp.ContiguousRawHeight >= 0 {
			contigSeed = cp.ContiguousRawHeight
		}
		if contigSeed >= 0 {
			got, _ := blockStore.RecoverContiguousFromCheckpoint(contigSeed)
			if got >= 0 {
				uiContiguous.Store(got)
				applog.Line("block", fmt.Sprintf("resuming contiguous coverage from checkpoint height %d (disk verify in background)", got))
			}
		}
		needFullVerify := needsUncleanRepair || contigSeed < 0
		go func(seed int64, full bool) {
			if seed >= 0 && blockStore != nil {
				got, repaired := blockStore.RepairContiguousCheckpointTip(seed)
				if repaired && got >= 0 && got != seed {
					seed = got
					uiContiguous.Store(got)
					if cp, err := store.LoadRawBlockSyncCheckpoint(chainRoot); err == nil {
						cp.ContiguousRawHeight = got
						if cp.NextProbeHeight <= got {
							cp.NextProbeHeight = got + 1
						}
						if err := store.SaveRawBlockSyncCheckpoint(chainRoot, cp); err != nil {
							applog.Line("block", "checkpoint rewrite after walk-back: "+err.Error())
						} else {
							applog.Line("block", fmt.Sprintf("rewrote rawblocks_sync.json contiguous=%d after auto-repair", got))
						}
					}
				}
			}
			var tip int64
			if full {
				applog.Line("block", "verifying bundled contiguous tip in background (P2P continues)")
				tip = store.ReconcileBundledContiguousTipSeeded(j, rbStore, cfg.Network, seed)
			} else {
				applog.Line("block", "light contiguous tip check in background (skip full rescan)")
				tip = store.LightVerifyBundledContiguousTip(j, rbStore, cfg.Network, seed)
			}
			if tip < 0 {
				if p, err := rbStore.ProbeBundledContiguousTip(); err == nil {
					tip = p
				} else {
					applog.Line("block", "bundled contiguous probe: "+err.Error())
					return
				}
			}
			if tip < 0 {
				return
			}
			// Never reconcile the body checkpoint down to a LightVerify under-count while
			// the prior checkpoint tip still has bodies ABOVE the header tip (header rewind).
			if cp, err := store.LoadRawBlockSyncCheckpoint(chainRoot); err == nil && cp.ContiguousRawHeight > tip {
				journalTip := int64(-1)
				if j != nil {
					journalTip, _ = j.TipHeight()
				}
				if journalTip >= 0 && cp.ContiguousRawHeight > journalTip && store.ContiguousTipSpotOK(j, rbStore, cfg.Network, cp.ContiguousRawHeight) {
					applog.Line("block", fmt.Sprintf("background verify kept rawblocks_sync contiguous %d above header tip %d (disk probe %d under-counted; tip body still present)", cp.ContiguousRawHeight, journalTip, tip))
					tip = cp.ContiguousRawHeight
				}
			}
			if fixed, err := store.ReconcileRawBlockSyncCheckpoint(chainRoot, tip); err != nil {
				applog.Line("block", "reconcile rawblocks_sync: "+err.Error())
			} else if fixed {
				applog.Line("block", fmt.Sprintf("reconciled rawblocks_sync.json to disk body tip %d", tip))
			}
			// Do not SoftSeed-raise rawblocks_sync.json here. Only TrySeed / Repair /
			// SyncCheckpointToContiguous (real contiguous advances) may move the floor.
			// LightVerify tip with tip±1 bodies present still skipped mid-chain holes
			// (live: raised SoftSeed tip into the checkpoint → behind=false, getdata idle).
			prev := blockStore.ContiguousRawHeight()
			journalTip := int64(-1)
			if j != nil {
				journalTip, _ = j.TipHeight()
			}
			// Refuse false rewinds only when the prior cache is ABOVE the header tip
			// (bodies still on disk after a header rewind). ContiguousTipSpotOK only
			// checks tip/tip-1, so keeping prev<=journalTip hid holes under SoftSeed
			// (live: cont SoftSeeded to 387336 while rawblocks_sync stayed ~383336).
			if tip >= 0 && prev >= 0 && tip < prev && journalTip >= 0 && prev > journalTip &&
				store.ContiguousTipSpotOK(j, rbStore, cfg.Network, prev) {
				applog.Line("block", fmt.Sprintf("background verify kept contiguous %d above header tip %d (disk probe %d under-counted; body tip still present)", prev, journalTip, tip))
				tip = prev
			}
			blockStore.clampContiguousToDiskTip(tip)
			// LightVerify only spot-checks tip±1. Never raise SoftSeed/TrustedFloor above
			// the persisted checkpoint floor here - tip bodies can exist while mid-chain
			// holes remain (live: SoftSeed+TrySeed stamped TrustedFloor=tip → behind=false).
			floor := syncCheckpointFloor.Load()
			if floor < 0 {
				if cp, err := store.LoadRawBlockSyncCheckpoint(chainRoot); err == nil {
					floor = cp.ContiguousRawHeight
				}
			}
			if tip > prev {
				raiseTo := tip
				if floor >= 0 && raiseTo > floor {
					applog.Line("block", fmt.Sprintf("background verify skipped SoftSeed/TrustedFloor raise to %d (above checkpoint floor %d; tip±1 only)", tip, floor))
					raiseTo = floor
				}
				if raiseTo > prev {
					if blockStore.TrySeedContiguousFromCheckpoint(raiseTo) {
						blockStore.NoteTrustedContiguousFloor(raiseTo)
						uiContiguous.Store(raiseTo)
						applog.Line("block", fmt.Sprintf("background verify raised contiguous coverage to %d", raiseTo))
					} else {
						blockStore.SoftSeedContiguousFromCheckpoint(raiseTo)
						uiContiguous.Store(raiseTo)
						applog.Line("block", fmt.Sprintf("background verify soft-seeded contiguous %d (trusted floor unchanged until Repair)", raiseTo))
					}
				}
			} else if tip >= 0 && prev >= 0 && tip < prev {
				uiContiguous.Store(tip)
				applog.Line("block", fmt.Sprintf("background verify rewound contiguous coverage %d -> %d", prev, tip))
			} else {
				// Confirm path: only stamp TrustedFloor at tip when it is not above the
				// checkpoint floor (same tip±1 hole risk as SoftSeed).
				if tip >= 0 && (floor < 0 || tip <= floor) && store.ContiguousTipSpotOK(j, rbStore, cfg.Network, tip) {
					blockStore.NoteTrustedContiguousFloor(tip)
				}
				applog.Line("block", fmt.Sprintf("background verify confirmed contiguous coverage through %d", tip))
			}
		}(contigSeed, needFullVerify)
		rbStore.PreloadLocatorsAsync()
	}
	earlyChainName := "testnet"
	if cfg.Network == chain.MainnetDogecoin {
		earlyChainName = "main"
	}
	ensureExtensionManager(cfg, &extMgr, chainDataAbs, j, rbStore, txIx, utxoCache)
	activateEarlyChainRPC(earlyChainRPCEnv{
		Ctx: ctx, Cfg: cfg, RuntimeSvc: runtimeSvc, EarlyRPC: earlyRPC, ChainRPCPaths: &chainRPCPaths,
		UIRPCInvoke: &uiRPCInvoke, ExtMgr: extMgr, ChainName: earlyChainName, J: j, AuxJ: auxJ, Pool: pool,
		RbStore: rbStore, TxIx: txIx, FilterIx: filterIx, UtxoCache: utxoCache, BlockStore: blockStore,
		TipWait: tipWait, RawFill: &rawFill, FeeHistory: feeHistory, ChainWorkCache: chainWorkCache,
		ChainRoot: chainRoot, BaseDataAbs: baseDataAbs, ChainDataAbs: chainDataAbs, AnalyticsOn: analyticsOn,
		BanMgr: banMgr, Orphans: orphans, PeerFeeFilters: peerFeeFilters, ContiguousForUI: contiguousForUI,
		HeaderCatchUpPending: func() bool { return headerCatchUpPending.Load() },
		SaveUtxoShutdown:     saveUtxoNow,
		Disk:                 disk, WIFVer: p.PrivKeyWIFVersion, PKHVer: p.PubkeyHashAddrID, SHVer: p.ScriptHashAddrID,
	})
	if cfg.FullNode && rbStore != nil {
		// HasStoredBody(0) loads locators.jnl (~100MiB+) via sync.Once. Soft-seed already set
		// coverage; do not stall the main goroutine (P2P dial) waiting on that load.
		runGenesis := func() {
			if err := EnsureLocalGenesis(blockStore); err != nil {
				applog.Line("block", "local genesis (chainparams): "+err.Error())
			} else if !NeedsGenesisBlock(blockStore) {
				applog.Line("block", "genesis raw block ready (Core-style chainparams)")
			}
		}
		if contigSeed >= 0 {
			go runGenesis()
		} else {
			runGenesis()
		}
	}
	deferStartupRawPurge := cfg.FullNode && rbStore != nil && blockStore != nil && BodiesBehindHeaders(blockStore)
	runStartupRawBodyPurge := func() {
		if n, err := blockStore.PurgeInadequateRawBodies(); err != nil {
			applog.Line("block", "purge inadequate raw blocks: "+err.Error())
		} else if n > 0 {
			applog.Line("block", fmt.Sprintf("removed %d unreadable raw block file(s) (stub/undersized/corrupt); re-downloading", n))
		}
	}
	if utxoCache != nil && utxoCache.TipHeight() >= 0 {
		tip := utxoCache.TipHeight()
		cont := blockStore.ContiguousRawHeight()
		if tip > cont+1 {
			from := cont
			if from < 0 {
				from = 0
			}
			purgeReplay := func() {
				// Only the snapshot-vs-body gap. ThroughHeight(tip) walks [0, tip]
				// (~6.4M heights) and froze P2P dial for 10+ minutes on a 51-block
				// near-tip gap (live: 0 peers, boot stuck on Opening chainstate).
				if n, err := blockStore.purgeInadequateRawBodiesInRange(from, tip); err != nil {
					applog.Line("block", "purge snapshot replay bodies: "+err.Error())
				} else if n > 0 {
					applog.Line("block", fmt.Sprintf("removed %d unreadable body file(s) in %d-%d", n, from, tip))
				}
				applog.Line("utxo", fmt.Sprintf("snapshot at height %d; gap bodies %d-%d checked before connect advances", tip, from, tip))
			}
			// The old tip-cont>512 test was inverted: a small gap still scanned 0..tip
			// on the main goroutine. Always background when more than a handful of heights.
			if tip-from > 64 {
				go purgeReplay()
			} else {
				purgeReplay()
			}
		} else if deferStartupRawPurge || cont >= 100_000 {
			// Near-tip / caught-up nodes: never stall P2P dial on a full-chain purge scan.
			go runStartupRawBodyPurge()
		} else {
			runStartupRawBodyPurge()
		}
	} else if deferStartupRawPurge || (blockStore != nil && blockStore.ContiguousRawHeight() >= 100_000) {
		// Deferred UTXO (empty cache) used to fall through to a synchronous full-chain
		// purge and freeze dial for minutes (live: tip 371336 after rewind, 0 peers).
		go runStartupRawBodyPurge()
	} else {
		runStartupRawBodyPurge()
	}
	if cfg.FullNode && rbStore != nil {
		runGenesisAfterPurge := func() {
			if err := EnsureLocalGenesis(blockStore); err != nil {
				applog.Line("block", "local genesis after purge: "+err.Error())
			}
			ReconcileGenesisWithContiguous(blockStore)
		}
		if contigSeed >= 0 {
			go runGenesisAfterPurge()
		} else {
			runGenesisAfterPurge()
		}
	}
	if rbStore != nil {
		var refreshed int64
		refreshContig := func() int64 {
			if blockStore.utxoAheadOfStoredBodies() {
				return blockStore.RampReplayContiguousFromDisk()
			}
			return blockStore.RefreshContiguousTip()
		}
		if contigSeed >= 0 {
			// Soft-seed already set coverage; RefreshContiguousTip/extend loads locators.jnl under
			// contiguousMu and would stall P2P dial. Background only.
			go func() {
				tip := refreshContig()
				if tip >= 0 {
					uiContiguous.Store(tip)
					applog.Line("block", fmt.Sprintf("contiguous raw bodies through height %d", tip))
				}
			}()
			refreshed = blockStore.ContiguousRawHeight()
			if refreshed >= 0 {
				applog.Line("block", fmt.Sprintf("contiguous raw bodies through height %d (soft-seed; disk extend in background)", refreshed))
			}
		} else {
			// No checkpoint: still do not stall first getheaders on a locators.jnl walk.
			go func() {
				tip := refreshContig()
				if tip >= 0 {
					uiContiguous.Store(tip)
					applog.Line("block", fmt.Sprintf("contiguous raw bodies through height %d", tip))
				}
			}()
			refreshed = blockStore.ContiguousRawHeight()
			if refreshed >= 0 {
				applog.Line("block", fmt.Sprintf("contiguous raw bodies through height %d (scan continues in background)", refreshed))
			} else {
				applog.Line("block", "contiguous raw scan running in background so first getheaders is not delayed")
			}
		}
		if utxoCache != nil && blockStore.utxoAheadOfStoredBodies() {
			applog.Line("utxo", fmt.Sprintf("body replay active: UTXO through %d, contiguous %d - keep node running until bodies catch up",
				utxoCache.TipHeight(), blockStore.ContiguousRawHeight()))
			bodyReplay.seedWasAhead()
		}
	}
	if rewound, err := maybeRewindCompressedHeaderPeriod(j, auxJ, p, blockStore); err != nil {
		if rewound {
			applog.Line("headers", err.Error())
		} else {
			applog.Line("headers", "compressed-period rewind: "+err.Error())
		}
	}
	// After a bad header truncate, rebuild tip from stored bodies before dialing peers
	// (live: tip 371336 while rawblocks_sync still covered 6.38M).
	go func() {
		idleRounds := 0
		for {
			n, err := MaybeExtendHeadersFromStoredBodies(j, auxJ, p, blockStore, chainRoot)
			if err != nil {
				applog.Line("headers", "headers-from-bodies: "+err.Error())
				idleRounds++
			} else if n == 0 {
				idleRounds++
			} else {
				idleRounds = 0
				headerCatchUpPending.Store(true)
			}
			if idleRounds == 1 {
				headerCatchUpPending.Store(true)
			}
			if idleRounds >= 3 {
				return
			}
			if n == 0 {
				time.Sleep(5 * time.Second)
			}
		}
	}()
	if reset, err := MaybeResetCriticallyStaleHeadersAtStartup(j, auxJ, p, blockStore); err != nil {
		applog.Line("headers", "critically stale header reset: "+err.Error())
	} else if reset {
		rawFill.ResetAfterChainTruncate(blockStore)
		headerCatchUpPending.Store(true)
	}
	if reset, err := MaybeResetStuckAncientHeaderChain(j, auxJ, p, blockStore, 0); err != nil {
		applog.Line("headers", "stuck ancient header reset: "+err.Error())
	} else if reset {
		rawFill.ResetAfterChainTruncate(blockStore)
		headerCatchUpPending.Store(true)
	}
	if tip, err := j.TipHeight(); err == nil && isPostAuxEraStallTipMainnet(p.Net, tip) && shouldContinueHeaderCatchUpDuringIBD(j, 0) {
		if !ShouldPauseHeaderCatchUpForBodyIBD(blockStore, 0) {
			maybeNotePostAuxEraHeaderStall(p.Net, tip)
			headerCatchUpPending.Store(true)
		}
	}
	if ArmHeaderCatchUpIfJournalBehind(j, blockStore, &headerCatchUpPending) {
		applog.Line("headers", "startup: header tip is stale or behind stored bodies - getheaders will fire on the first peers")
	}
	reconcileHeaderCatchUpPending(blockStore, &headerCatchUpPending, &rawFill)
	bodyIBDHeaderWasPaused = blockStore != nil && ShouldPauseHeaderCatchUpForBodyIBD(blockStore, 0)
	if cfg.FullNode && rbStore != nil && blockStore != nil {
		if fixed, err := store.ReconcileRawBlockSyncCheckpoint(chainRoot, blockStore.ContiguousRawHeight()); err != nil {
			applog.Line("block", "rawblocks_sync startup reconcile: "+err.Error())
		} else if fixed {
			applog.Line("block", "rawblocks_sync startup reconcile: clamped stale checkpoint to contiguous frontier")
		}
		rawFill.initProgressiveRawAtStartup(chainRoot, blockStore, EffectiveBlockSyncWorkersOpt(cfg.MaxOutbound, cfg.BlockSyncWorkers, cfg.EffectiveFile.IBDOptimizeEnabled())+1)
		// Persist only the verified floor. SoftSeed ContiguousRawHeight can sit at the
		// header tip; SyncCheckpointToContiguous of that SoftSeed previously rewrote
		// rawblocks_sync.json and froze IBD on the next restart.
		floor := syncCheckpointFloor.Load()
		if floor < 0 {
			if cp, err := store.LoadRawBlockSyncCheckpoint(chainRoot); err == nil {
				floor = cp.ContiguousRawHeight
			}
		}
		eff := blockStore.EffectiveContiguousForIBD(floor)
		if eff >= 0 {
			rawFill.SyncCheckpointToContiguous(eff)
			blockStore.NoteTrustedContiguousFloor(eff)
			syncCheckpointFloor.Store(eff)
		}
		blockStore.SetBodyDownloadRealign(func(missing int64) {
			rawFill.realignProbeToConnectFrontier(blockStore, missing)
		})
		if gap := ConnectBodyGapHeight(blockStore); gap >= 0 {
			rawFill.realignProbeToConnectFrontier(blockStore, gap)
		}
	}
	autoFilterRepair := autoRecoverFilterRepairFn(j, chainRoot, filterIx, txIx, rbStore)
	if needsUncleanRepair {
		applog.Line("recovery", "previous run did not shut down cleanly; repairing in background (node stays usable)")
	}
	go func() {
		if rewound, err := autoRecoverSweep(chainRoot, j, auxJ, p, blockStore, autoFilterRepair); err != nil {
			applog.Line("recovery", "startup repair: "+err.Error())
		} else if rewound {
			rawFill.ResetAfterChainTruncate(blockStore)
			headerCatchUpPending.Store(true)
		}
	}()
	// Mark while running so a crash or force-kill leaves a marker for next-start repair.
	MarkUncleanShutdown(chainRoot)
	RegisterIntentionalStopClearDir(chainRoot)
	clearUncleanOnExit = true
	blockStore.FeeHistory = feeHistory
	blockStore.FeeHistoryPath = feeHistoryPath
	blockStore.FeeEstimatesDatPath = feeEstimatesDatPath
	assumeNet := "mainnet"
	if cfg.Network == chain.RebootTestnet {
		assumeNet = "testnet"
	}
	consensus.SetHeaderCheckpointsEnabled(cfg.CheckpointsEnabled)
	assumeValid := consensus.NewAssumeValid(assumeNet, cfg.AssumeValid)
	if th, _ := j.TipHeight(); th >= 0 {
		assumeValid.SetHeaderTip(th)
	}
	// The default assume-valid block has a known height. Pinning it is one
	// header read. Walking every header from genesis left script checks on for
	// the whole walk (live: chainActive crawled near height 6,200,124 while
	// 6.4M headers were hashed), and every new tip block started another walk.
	consensus.SetGlobalAssumeValid(assumeValid)
	if assumeValid.PinKnownHeight(j) {
		applog.Line("consensus", fmt.Sprintf("assumevalid through height %d (%s…) - skipping script checks on buried blocks (Core -assumevalid)", assumeValid.Height(), assumeValid.HashHex()[:12]))
	}
	go func(journal *store.HeaderJournal, av *consensus.AssumeValid) {
		if av.Resolved() {
			return
		}
		if err := av.Resolve(journal); err != nil {
			if th, _ := journal.TipHeight(); th >= 0 && av.HashHex() != "" {
				applog.Line("consensus", fmt.Sprintf("assumevalid: target not in header chain yet (local tip %d); verifying all scripts until headers reach assume-valid height", th))
			} else {
				applog.Line("consensus", "assumevalid: "+err.Error())
			}
			return
		}
		if av.Resolved() {
			applog.Line("consensus", fmt.Sprintf("assumevalid through height %d (%s…) - skipping script checks on buried blocks; sigop cost is still counted (Core -assumevalid)", av.Height(), av.HashHex()[:12]))
			return
		}
		if av.HashHex() != "" {
			applog.Line("consensus", "assumevalid block not in header chain yet; verifying all scripts until it appears")
		}
	}(j, assumeValid)
	if blockStore != nil {
		blockStore.AssumeValid = assumeValid
		blockStore.IBDOptimize = cfg.EffectiveFile.IBDOptimizeEnabled()
		processRAM := processRAMMB
		blockStore.DbCacheMB = config.EffectiveDBCacheMBWithProcessRAM(cfg.EffectiveFile.DBCacheMB, systemFreeMemoryMB(), processRAM)
		if blockStore.Utxo != nil && blockStore.DbCacheMB > 0 {
			blockStore.Utxo.SetBudgetBytes(int64(blockStore.DbCacheMB) << 20)
		}
		if blockStore.IBDOptimize {
			applog.Line("consensus", fmt.Sprintf("ibd_optimize: on (headers-first body priority, assumevalid script skip when resolved, dbcache≈%d MB, process_ram=%d MB)", blockStore.DbCacheMB, processRAM))
		} else if blockStore.DbCacheMB > 0 {
			applog.Line("consensus", fmt.Sprintf("dbcache: %d MB (UTXO flush budget; process_ram=%d MB)", blockStore.DbCacheMB, processRAM))
		}
	}
	// Start ConnectBlock only after assumevalid and cache policy are fully installed.
	// The worker now runs during body download, so launching it earlier would race
	// global consensus-policy initialization.
	if deferUtxoSnapshot {
		SetUtxoSnapshotLoadPending(true)
		// Empty cache must not ConnectBlock from genesis while the real snapshot loads.
		applog.Line("utxo", "connect catch-up waits for deferred utxo.cache load")
		ch := deferredUtxoCh
		go func() {
			u := utxoCache
			q := false
			if ch != nil {
				res := <-ch
				if res.cache != nil {
					u = res.cache
					q = res.quarantined
				}
			}
			SetUtxoSnapshotLoadPending(false)
			store.MarkBootReady()
			startIBDConnectWorkers(ctx, blockStore, u, q)
			if cfg.PersistMempool {
				reloadPersistedMempool(pool, chainDataAbs, u, txIx, rbStore, j, cfg.Network, cfg.Standard, cfg.MempoolLimits, cfg.FullRBF, feeHistory)
				pruneMempoolAgainstUnconnectedBodies(blockStore, pool)
				seedWalletBroadcasts(pool, disk, u)
			}
		}()
	} else {
		store.MarkBootReady()
		startIBDConnectWorkers(ctx, blockStore, utxoCache, utxoQuarantinedOnStartup)
		if cfg.PersistMempool {
			reloadPersistedMempool(pool, chainDataAbs, utxoCache, txIx, rbStore, j, cfg.Network, cfg.Standard, cfg.MempoolLimits, cfg.FullRBF, feeHistory)
			pruneMempoolAgainstUnconnectedBodies(blockStore, pool)
			seedWalletBroadcasts(pool, disk, utxoCache)
		}
	}
	if cfg.PersistMempool {
		RegisterMempoolPersist(func() {
			blobs := pool.RawBlobs()
			path := mempool.PersistPath(chainDataAbs)
			if err := mempool.SavePersisted(path, blobs, pool.ExportFeeDeltas()); err != nil {
				applog.Line("mempool", "persist save: "+err.Error())
				return
			}
			applog.Line("mempool", fmt.Sprintf("saved %d mempool tx(s) on shutdown", len(blobs)))
		})
	}
	defer func() {
		if !cfg.PersistMempool {
			return
		}
		ok := RunWithTimeout(ShutdownFlushBudget, func() {
			persistMempoolOnStop()
		})
		if !ok {
			applog.Line("mempool", "persist save timed out after "+ShutdownFlushBudget.String())
		}
	}()
	pool.SetOnRemove(func(displayTxid string) {
		tip := int64(-1)
		if j != nil {
			if h, err := j.TipHeight(); err == nil {
				tip = h
			}
		}
		if feeHistory.RecordMempoolLeftWithoutConfirm(displayTxid, tip) {
			saveFeeHistory()
		}
	})
	trackInboundMempoolFee := func(raw []byte) {
		if feeHistory == nil || j == nil {
			return
		}
		tx, err := wire.DeserializeTx(raw)
		if err != nil {
			return
		}
		adm := consensus.NewMempoolAdmissionWithUtxo(pool, pool, utxoCache, txIx, rbStore, j, cfg.Network)
		tip, err := j.TipHeight()
		if err != nil || tip < 0 {
			return
		}
		consensus.TrackMempoolTxFee(feeHistory, tx, raw, adm.View, tip)
	}
	var chainPolicy *store.ChainPolicy
	if policy, err := store.LoadChainPolicy(chainDataAbs); err != nil {
		applog.Line("chain", "chain_policy load: "+err.Error())
	} else {
		chainPolicy = policy
		blockStore.Policy = chainPolicy
	}
	NotifyRPCTip(j, rbStore, utxoCache, tipWait)
	var zmqHub *zmqnotify.Hub
	zmqCfg := zmqnotify.Config{
		PubHashBlock: cfg.ZmqPubHashBlock,
		PubHashTx:    cfg.ZmqPubHashTx,
		PubRawBlock:  cfg.ZmqPubRawBlock,
		PubRawTx:     cfg.ZmqPubRawTx,
	}
	if zmqCfg.Enabled() {
		hub, err := zmqnotify.Start(ctx, zmqCfg)
		if err != nil {
			applog.Line("zmq", "startup: "+err.Error())
		} else {
			zmqHub = hub
			defer zmqHub.Stop()
			pool.SetOnAdd(func(raw []byte) {
				rpc.NotifyGBTWake()
				zmqHub.NotifyTx(raw)
			})
		}
	} else {
		pool.SetOnAdd(func(raw []byte) { rpc.NotifyGBTWake() })
	}
	var tipBFCoord *tipBackfillCoordinator
	var mpSync mempoolSyncState
	var lastInvTxQuietLog time.Time
	var utxoIBD *utxoIBDSync
	var lastFilterContiguous int64 = -1
	var lastTxIndexContiguous int64 = -1
	blockPeerScorePath := filepath.Join(chainRoot, "block_peer_scores.json")
	if cfg.FullNode {
		assistRegistry = NewAssistPeerRegistry()
		blockPeerScorer = NewBlockPeerScorer()
		if err := blockPeerScorer.LoadFromFile(blockPeerScorePath); err != nil {
			applog.Line("block", "block_peer_scores load: "+err.Error())
		}
		go blockPeerScorer.RunSaveLoop(ctx, blockPeerScorePath)
		peerDir := NewPeerDirectory(chainRoot)
		SetGlobalPeerDirectory(peerDir)
		SetIBDAssistDiagnostics(func() *BlockAssistCandidates { return assistCandidates }, assistRegistry)
		tipH, _ := j.TipHeight()
		// Filter/tx catch-up workers start from height 0 (last* stay -1) and yield to getdata.
		if auxJ != nil && rbStore != nil {
			go func() {
				cont := int64(-1)
				if blockStore != nil {
					cont = blockStore.ContiguousRawHeight()
				}
				from, through, skip := store.AuxBackfillRangeForTip(tipH, cont)
				if skip {
					applog.Line("headers", "aux backfill deferred until block bodies catch headers")
					return
				}
				n, err := store.BackfillAuxRange(j, auxJ, rbStore, from, through)
				if err != nil {
					applog.Line("headers", "aux backfill: "+err.Error())
				} else if n > 0 {
					applog.Line("headers", fmt.Sprintf("aux backfill: %d header auxpow record(s) from block store (%d..%d)", n, from, through))
				}
			}()
		}
		if cfg.RawBlockBackfill > 0 {
			cont0 := blockStore.ContiguousRawHeight()
			tipBFCoord = newTipBackfillCoordinator(cfg.RawBlockBackfill, ShouldDeferTipBackfill(tipH, cont0))
		}
		if utxoCache != nil {
			utxoIBD = newUtxoIBDSync(chainRoot)
		}
		blockStore.SetOnTipChanged(func(h int64) {
			rawFill.OnTipChanged(h)
			if assumeValid != nil {
				assumeValid.SetHeaderTip(h)
				if assumeValid.TryResolve(j) {
					applog.Line("consensus", fmt.Sprintf("assumevalid through height %d (%s…) - script skip enabled on buried blocks", assumeValid.Height(), assumeValid.HashHex()[:12]))
				}
			}
			NotifyRPCTip(j, rbStore, utxoCache, tipWait)
		})
		var (
			pendingDisconnectedMu sync.Mutex
			pendingDisconnected   [][]byte
		)
		blockStore.SetOnChainTruncating(func(keepThrough int64) {
			rawFill.ResetInFlightForHeaderRewind()
			// Capture non-coinbase txs from bodies that will be pruned (Core DisconnectTipBlock).
			tipH, err := j.TipHeight()
			if err != nil || tipH <= keepThrough || rbStore == nil {
				pendingDisconnectedMu.Lock()
				pendingDisconnected = nil
				pendingDisconnectedMu.Unlock()
				return
			}
			raws := CollectDisconnectedTxRaws(j, rbStore, keepThrough, tipH)
			pendingDisconnectedMu.Lock()
			pendingDisconnected = raws
			pendingDisconnectedMu.Unlock()
		})
		blockStore.SetOnChainTruncated(func(keepThrough int64) {
			consensus.ClearMedianTimePastCache()
			rpc.ResetIBDExitLatch()
			mpSync.reset()
			uiContiguous.Store(-1)
			rawFill.ResetAfterChainTruncate(blockStore)
			if onChainTruncatedAfter != nil {
				onChainTruncatedAfter(keepThrough)
			}
			if assumeValid != nil {
				avH := assumeValid.Height()
				if avH < 0 || avH > keepThrough {
					assumeValid.ClearResolution()
					if assumeValid.TryResolve(j) {
						applog.Line("consensus", fmt.Sprintf("assumevalid re-resolved through height %d after chain rewind", assumeValid.Height()))
					}
				}
			}
			if ch := blockStore.ContiguousRawHeight(); ch >= 0 {
				uiContiguous.Store(ch)
			}
			// After UTXO rebuild inside TruncateChainToHeight, re-admit disconnected txs.
			pendingDisconnectedMu.Lock()
			raws := pendingDisconnected
			pendingDisconnected = nil
			pendingDisconnectedMu.Unlock()
			if pool == nil || len(raws) == 0 {
				return
			}
			admit := func(raw []byte) error {
				return AdmitInboundTx(raw, "reorg", nil, nil, pool, orphans, utxoCache, txIx, rbStore, j, cfg.Network, peerFeeFilters.Max(), cfg.FullRBF, cfg.Standard, cfg.MempoolLimits)
			}
			ResurrectDisconnectedMempoolTxs(pool, orphans, raws, admit)
		})
		blockStore.SetOnChainActiveAdvance(func(h int64) {
			NotifyRPCTip(j, rbStore, utxoCache, tipWait)
			if zmqHub != nil {
				zmqHub.NotifyBlockAt(j, rbStore, h)
			}
			if extMgr != nil {
				extMgr.NotifyBlockConnected(h)
			}
		})
		blockStore.SetOnContiguousAdvance(func(cont int64) {
			uiContiguous.Store(cont)
			if assumeValid != nil && assumeValid.TryResolve(j) {
				applog.Line("consensus", fmt.Sprintf("assumevalid through height %d (%s…) - script skip enabled on buried blocks", assumeValid.Height(), assumeValid.HashHex()[:12]))
			}
			floor := syncCheckpointFloor.Load()
			if floor >= 0 && cont < floor {
				// Coverage moved back to a real hole. Keep rawblocks_sync.json and the
				// trusted floor on that hole so the next poll does not SoftSeed forward
				// over it (live: checkpoint 6260964, download frontier 3574073).
				rawFill.SyncCheckpointToContiguous(cont)
				syncCheckpointFloor.Store(cont)
				blockStore.SetTrustedContiguousFloor(cont)
				if floor-cont > int64(blockDownloadWindow) {
					applog.Line("block", fmt.Sprintf("contiguous coverage rewound %d → %d; checkpoint follows the download hole", floor, cont))
				}
			} else if shouldPersistSyncCheckpoint(cont, blockStore) {
				rawFill.SyncCheckpointToContiguous(cont)
				blockStore.NoteTrustedContiguousFloor(cont)
				syncCheckpointFloor.Store(cont)
			}
			bodyReplay.noteContiguousAdvance(blockStore, utxoCache, cont, chainRoot, rawFill.SyncCheckpointToContiguous, func(bs *BlockStoreCtx, utxo *store.UtxoCache, c int64) {
				onBodyReplayComplete(bs, utxo, c, &rawFill)
			})
			if utxoIBD != nil {
				utxoIBD.onContiguousAdvance(blockStore, utxoCache)
			}
			if filterIx != nil && txIx != nil {
				onContiguousAdvanceIndexFilters(blockStore, &lastFilterContiguous, cont, j, rbStore, filterIx, txIx)
			}
			NotifyRPCTip(j, rbStore, utxoCache, tipWait)
		})
	}
	go func() {
		if uiContiguous.Load() >= 0 {
			return
		}
		uiContiguous.Store(blockStore.ContiguousRawHeight())
	}()
	if rbStore != nil {
		rbStore.SetBlockPutSideband(&store.BlockPutSideband{
			Journal: j,
			Aux:     auxJ,
			Network: cfg.Network,
			ContiguousHeight: func() int64 {
				if blockStore == nil {
					return -1
				}
				return blockStore.ContiguousRawHeight()
			},
			Pool: pool,
			ShouldLookupHeight: func() bool {
				// During download-first IBD we stage raw blocks without wanting to
				// do per-block hash->height scans on the journal. Height lookups
				// are only needed once we're ordering/connect/UTXO work.
				return blockStore == nil || !BodiesBehindHeaders(blockStore)
			},
			CollectMempoolConfirmed: func(blockRaw []byte, blockHeight int64) []store.MempoolConfirmFeeSample {
				if blockStore != nil && BodiesBehindHeaders(blockStore) {
					return nil
				}
				if len(blockRaw) < 80 {
					return nil
				}
				adm := consensus.NewMempoolAdmissionWithUtxo(pool, pool, utxoCache, txIx, rbStore, j, cfg.Network)
				raw := consensus.CollectMempoolConfirmedSamplesRaw(blockRaw, pool, adm.View, blockHeight)
				out := make([]store.MempoolConfirmFeeSample, len(raw))
				for i, s := range raw {
					out[i] = store.MempoolConfirmFeeSample{
						TxID: s.TxID, FeeratePerKB: s.FeeratePerKB, BlocksWaited: s.BlocksWaited,
					}
				}
				return out
			},
			RecordMempoolConfirmed: func(blockHeight int64, samples []store.MempoolConfirmFeeSample) {
				if blockStore != nil && BodiesBehindHeaders(blockStore) {
					return
				}
				if blockHeight >= 0 {
					feeHistory.NotifyBlockHeight(blockHeight)
				}
				if len(samples) > 0 {
					conv := make([]consensus.MempoolConfirmSample, len(samples))
					for i, s := range samples {
						conv[i] = consensus.MempoolConfirmSample{
							TxID: s.TxID, FeeratePerKB: s.FeeratePerKB, BlocksWaited: s.BlocksWaited,
						}
					}
					feeHistory.RecordMempoolConfirmedSamples(conv)
				}
				saveFeeHistory()
			},
			AfterBlockStored: func(blockRaw []byte) {
				if len(blockRaw) < 80 {
					return
				}
				if blockStore != nil && BodiesBehindHeaders(blockStore) {
					return
				}
				adm := consensus.NewMempoolAdmissionWithUtxo(pool, pool, utxoCache, txIx, rbStore, j, cfg.Network)
				adm.MinRelayFeePerKB = consensus.EffectiveMinRelayFeePerKB(0, pool.MinRelayFeePerKB())
				adm.FullRBF = cfg.FullRBF
				adm.Standard = cfg.Standard
				cfg.MempoolLimits.Apply(&adm)
				consensus.PromoteOrphansForBlockRaw(blockRaw, pool, orphans, adm)
			},
			IndexBlockFilter: func(hashLE [32]byte, blockRaw []byte) error {
				return blockFilterIndexOnPut(blockStore, j, filterIx, rbStore, txIx, hashLE, blockRaw)
			},
		})
	}
	if !cfg.FullNode {
		if spvBloom != nil && spvBloom.Active() {
			applog.Line("ui", "SPV mode: headers + BIP37 filtered blocks (wallet bloom); raw block store disabled")
		} else {
			applog.Line("ui", "SPV (headers-only) mode: raw block store disabled; enable wallet for BIP37 bloom sync")
		}
	}
	if p.Net == chain.MainnetDogecoin {
		if err := consensus.VerifyLegacySubsidyRNG(); err != nil {
			fmt.Fprintf(os.Stderr, "consensus: %v (binary does not match Core legacy subsidy; rebuild from current DogeGo source)\n", err)
			os.Exit(1)
		}
	}
	applog.Line("ui", "DogeGo node process up; initializing P2P and dashboard")
	ibdOptimize := cfg.EffectiveFile.IBDOptimizeEnabled()
	blockSyncWorkers := func() int {
		return EffectiveBlockSyncWorkersOpt(cfg.MaxOutbound, cfg.BlockSyncWorkers, ibdOptimize)
	}
	deferAnalyticsForIBD := analyticsOn && analyticsStore != nil && ibdOptimize &&
		blockStore != nil && BodiesBehindHeaders(blockStore)
	if !analyticsOn {
		applog.Line("indexer", "embedded analytics sidecar disabled in config (use dogego indexer for manual scans)")
	} else if analyticsStore == nil {
		applog.Line("indexer", "embedded analytics sidecar skipped (could not open dogego_analytics.db)")
	} else if deferAnalyticsForIBD {
		applog.Line("indexer", "embedded analytics sidecar deferred until IBD completes (ibd_optimize)")
		go func() {
			ticker := time.NewTicker(15 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if blockStore == nil || !BodiesBehindHeaders(blockStore) {
						if err := runtimeSvc.StartAnalytics(); err != nil {
							applog.Line("indexer", "embedded analytics sidecar (post-IBD): "+err.Error())
						} else {
							applog.Line("indexer", "embedded analytics sidecar started after IBD")
						}
						return
					}
				}
			}
		}()
	} else if err := runtimeSvc.StartAnalytics(); err != nil {
		applog.Line("indexer", "embedded analytics sidecar: "+err.Error())
	}
	// Live-updating label for the dashboard (shown before and after P2P connect).
	peerLabel := cfg.Peer
	if peerLabel == "" {
		peerLabel = "Connecting"
	}
	peerSlot = peerLabel
	d := net.Dialer{Timeout: 15 * time.Second}
	blockAssistLaunch := func() BlockAssistLaunchParams {
		return BlockAssistLaunchParams{
			Ctx: ctx, Dialer: d, Candidates: assistCandidates, PrimaryExcl: &primaryExclude,
			Params: p, UserAgent: subVer, LocalServices: localServices,
			BlockStore: blockStore, Raw: &rawFill,
			Workers: blockSyncWorkers(),
			Scorer:  blockPeerScorer, AssistReg: assistRegistry,
			AddrBook: activeAddrBook(peerMgr, bootstrapAddrBook),
		}
	}

	if discoveryFeed == nil {
		discoveryFeed = NewPeerDiscoveryFeed(p2p.ImmediateSeedAddresses(p))
	} else {
		for _, a := range p2p.ImmediateSeedAddresses(p) {
			discoveryFeed.Note(a)
		}
	}
	refreshPeerDiscovery := func() []string {
		applog.Line("net", "refreshing peer discovery (DNS seeds + fixed seeds)")
		discoveredPeers = p2p.DiscoverAddresses(ctx, p, func(msg string) { applog.Line("net", msg) })
		if discoveryFeed == nil {
			discoveryFeed = NewPeerDiscoveryFeed(discoveredPeers)
		} else {
			for _, a := range discoveredPeers {
				discoveryFeed.Note(a)
			}
		}
		return discoveredPeers
	}
	ensureAssistPool := func() {
		if assistCandidates != nil {
			return
		}
		assistCandidates = seedBlockAssistCandidates(ctx, p, blockStore, blockPeerScorer, discoveryFeed, discoveredPeers)
	}
	armPreP2PBlockAssist := func() {
		if !cfg.FullNode || rbStore == nil || blockStore == nil || !BodiesBehindHeaders(blockStore) {
			return
		}
		ensureAssistPool()
		MaybeEnsureBlockAssistWorkers(blockAssistLaunch())
		go func() {
			refreshPeerDiscovery()
			if assistCandidates == nil {
				ensureAssistPool()
			} else {
				RefreshBlockAssistPool(assistCandidates, DiscoverySnapshot(discoveryFeed, discoveredPeers), peerMgr, blockPeerScorer, blockStore, addedNodes.List())
			}
			MaybeEnsureBlockAssistWorkers(blockAssistLaunch())
		}()
		applog.Line("block", "pre-P2P block-assist armed (getdata as soon as headers lead stored bodies)")
	}
	armPreP2PBlockAssist()
	if cfg.FullNode && blockStore != nil {
		StartIBDThroughputGovernor(IBDThroughputGovernorParams{
			Ctx:              ctx,
			BlockStore:       blockStore,
			Raw:              &rawFill,
			PeerMgr:          peerMgr,
			Assist:           &assistCandidates,
			Feed:             discoveryFeed,
			Discovered:       &discoveredPeers,
			Scorer:           blockPeerScorer,
			Added:            func() []string { return addedNodes.List() },
			Launch:           blockAssistLaunch,
			RefreshDiscovery: refreshPeerDiscovery,
			EnsureAssist:     ensureAssistPool,
			PrimaryMW:        func() *MsgWriter { return mw },
		})
	}
	headerSyncViaDiscovery := cfg.Peer == ""
	if cfg.Peer != "" {
		discoveryFeed.Note(cfg.Peer)
		connectedAddr = cfg.Peer
		applog.Line("net", "dialing configured peer "+cfg.Peer)
		RecordOutboundDialTry(bootstrapAddrBook, cfg.Peer)
		c, viaDGR, err := DialP2POutbound(ctx, d, cfg.Peer)
		if err != nil {
			RecordOutboundHandshakeResult(bootstrapAddrBook, cfg.Peer, err)
			applog.Line("net", fmt.Sprintf("configured peer %s unreachable (%v); falling back to DNS/fixed seeds", cfg.Peer, err))
			headerSyncViaDiscovery = true
			connectedAddr = ""
			peerSlot = "Connecting"
		} else {
			primaryDGRTunneled = viaDGR
			if viaDGR {
				applog.Line("dgr", "primary sync peer "+cfg.Peer+" via DGR tunnel")
			}
			p2pNetCtr = newNetByteCounter()
			conn = &countingConn{Conn: c, ctr: p2pNetCtr}
			applog.Line("net", "TCP connected to "+cfg.Peer+", completing handshake")
			peerSlot = cfg.Peer + " · handshake"
			if blockStore != nil {
				SetAdvertisedVersionStartHeight(int64(blockStore.AdvertisedVersionHeight()))
			}
			dv, err := Handshake(ctx, conn, p, subVer, localServices)
			if err != nil {
				RecordOutboundHandshakeResult(bootstrapAddrBook, cfg.Peer, err)
				_ = conn.Close()
				conn = nil
				applog.Line("net", fmt.Sprintf("configured peer %s handshake failed (%v); falling back to DNS/fixed seeds", cfg.Peer, err))
				headerSyncViaDiscovery = true
				connectedAddr = ""
				peerSlot = "Connecting"
			} else {
				RecordOutboundPeerHandshake(bootstrapAddrBook, blockPeerScorer, cfg.Peer, dv, nil)
				MaybeSaveAddrBookIfDirty(learnedAddrsPath, bootstrapAddrBook)
				peerFromHandshake = dv
				blockStore.SetNetworkTimeSource(nil, peerFromHandshake)
				applog.Line("net", "handshake complete with "+connectedAddr)
				peerSlot = connectedAddr
				mw = NewMsgWriter(conn, p.Magic)
				mw.PeerAddr = connectedAddr
				AttachWriterMsgStats(mw)
				maybeNegotiateExtensions(conn, p.Magic, connectedAddr, extMgr, mw)
				if peerMgr != nil {
					if peerMgr.OfferPrimaryCmpctHB(mw, &primaryCmpctHBTo) {
						// BIP152 announce=true asks this peer to send us cmpctblock instead of inv.
						primaryCmpctHBFrom = true
						if blockStore != nil {
							blockStore.SetPrimaryCmpctHBTo(primaryCmpctHBTo)
						}
					}
				}
				if peerMgr == nil && blockStore != nil {
					WireSoloPrimaryBlockPeerStats(blockStore, connectedAddr, func() { primaryLastBlock = time.Now() })
				}
				MaybePushSPVBloom(spvBloom, mw, peerFromHandshake)
				if cfg.FullNode && rbStore != nil {
					primaryExclude.Set(connectedAddr)
					if assistCandidates == nil {
						assistCandidates = seedBlockAssistCandidates(ctx, p, blockStore, blockPeerScorer, discoveryFeed, discoveredPeers)
					}
					MaybeEnsureBlockAssistWorkers(blockAssistLaunch())
				}
				applog.Line("headers", "starting headers-first sync (getheaders); block bodies download in parallel as soon as headers lead stored blocks")
				peerStart := int32(0)
				if peerFromHandshake != nil {
					peerStart = peerFromHandshake.StartHeight
				}
				if err := DownloadHeaders(ctx, mw, p, j, auxJ, peerFeeFilters, blockStore, cfg.RawBlockBackfill, &rawFill, peerStart, discoveryFeed, false, blockPeerScorer, activeAddrBook(peerMgr, bootstrapAddrBook)); err != nil {
					if IsHeaderRewindRetryErr(err) {
						applog.Line("headers", err.Error())
						headerSyncViaDiscovery = true
						if conn != nil {
							_ = conn.Close()
							conn = nil
						}
						mw = nil
						connectedAddr = ""
						peerFromHandshake = nil
						peerSlot = "Connecting"
					} else if recoverableHeaderPeerErr(err) {
						noteHeaderSyncPeerFailure(blockPeerScorer, activeAddrBook(peerMgr, bootstrapAddrBook), connectedAddr, err)
						applog.Line("headers", fmt.Sprintf("configured peer %s dropped during header sync (%v); falling back to DNS/fixed seeds", cfg.Peer, err))
						if conn != nil {
							_ = conn.Close()
							conn = nil
						}
						mw = nil
						connectedAddr = ""
						peerFromHandshake = nil
						peerSlot = "Connecting"
						headerSyncViaDiscovery = true
					} else {
						return fmt.Errorf("headers: %w", err)
					}
				}
			}
		}
	}
	if headerSyncViaDiscovery {
		immediate := p2p.ImmediateSeedAddresses(p)
		for _, a := range immediate {
			discoveryFeed.Note(a)
		}
		startupPeers := p2p.MergeHostPorts(discoveredPeers, DiscoverySnapshot(discoveryFeed, nil), immediate)
		if len(startupPeers) == 0 {
			applog.Line("net", "peer discovery (no fixed seeds yet; waiting on DNS)")
			discoveredPeers = p2p.DiscoverAddresses(ctx, p, func(msg string) { applog.Line("net", msg) })
			startupPeers = discoveredPeers
			for _, a := range discoveredPeers {
				discoveryFeed.Note(a)
			}
		} else {
			applog.Line("net", fmt.Sprintf("peer discovery: %d immediate seed(s) for first getheaders (DNS continues in background)", len(startupPeers)))
			go func() {
				more := p2p.DiscoverAddresses(ctx, p, func(msg string) { applog.Line("net", msg) })
				if len(more) == 0 {
					return
				}
				discoveredPeers = p2p.MergeHostPorts(discoveredPeers, more)
				for _, a := range more {
					discoveryFeed.Note(a)
				}
			}()
		}
		peers := HeaderSyncProbeCandidates(startupPeers, blockPeerScorer, addedNodes.List())
		if len(peers) == 0 {
			if canEnterSoloMode(p, j) {
				soloMode = true
				logSoloMode("no peer candidates (empty DNS/fixed seed list for this network)", nil, miningPayoutPhrase(loadCoinbasePay(&coinbasePay).Addr, loadCoinbasePay(&coinbasePay).Source))
			} else if HasLocalHeaderChain(j) {
				headerCatchUpPending.Store(true)
				setHeaderSyncRecoveryHint("Peer discovery returned no candidates; retrying header sync in background while block download continues.")
				applog.Line("headers", "no peer candidates from DNS/fixed seeds - local headers on disk; node stays up and retries in background")
			} else {
				return fmt.Errorf("peer discovery: no candidates (DNS returned nothing and fixed seed list empty - check network name and connectivity)")
			}
		} else if !soloMode {
			probed, probeErr := probeHeaderSyncPeers(ctx, d, peers, p, subVer, localServices, headerSyncPeerProbeMax, blockPeerScorer, bootstrapAddrBook)
			MaybeSaveAddrBookIfDirty(learnedAddrsPath, bootstrapAddrBook)
			if probeErr != nil {
				if canEnterSoloMode(p, j) {
					soloMode = true
					logSoloMode("no peer handshakes succeeded", probeErr, miningPayoutPhrase(loadCoinbasePay(&coinbasePay).Addr, loadCoinbasePay(&coinbasePay).Source))
				} else if HasLocalHeaderChain(j) && shouldAutoRecoverHeaderSync(probeErr) {
					headerCatchUpPending.Store(true)
					noteHeaderSyncFailure(probeErr)
					applog.Line("headers", fmt.Sprintf("peer probe failed (%v); local headers on disk - node stays up and retries in background", probeErr))
				} else {
					return fmt.Errorf("peer discovery: %w", probeErr)
				}
			}
			if !soloMode {
				if cfg.FullNode && rbStore != nil {
					rawFill.PrepareAtStartup(blockStore)
				}
				if ShouldStartInlineHeaderSyncFromProbe(len(probed), headerCatchUpPending.Load()) {
					if headerCatchUpPending.Load() {
						applog.Line("headers", "header catch-up pending - sending getheaders on first probed peer immediately")
					}
					var lastHeaderErr error
					if j != nil {
						j.ReconcileCountCacheFromDisk()
					}
					headerPeer := probed[0]
					if cfg.FullNode && rbStore != nil {
						primaryExclude.Set(headerPeer.addr)
						if assistCandidates == nil {
							assistCandidates = seedBlockAssistCandidates(ctx, p, blockStore, blockPeerScorer, discoveryFeed, discoveredPeers)
							StartBlockAssistWorkers(ctx, d, assistCandidates, &primaryExclude, p, subVer, localServices, blockStore, &rawFill, blockSyncWorkers(), blockPeerScorer, assistRegistry, activeAddrBook(peerMgr, bootstrapAddrBook))
						}
					}
					bestPeerH := maxProbedPeerStartHeight(probed)
					if bestPeerH < headerPeer.startHeight() {
						bestPeerH = headerPeer.startHeight()
					}
					if ShouldPauseHeaderCatchUpForBodyIBD(blockStore, bestPeerH) &&
						!ShouldRunDedicatedHeaderDespiteBodyPause(blockStore, bestPeerH) {
						reconcileHeaderCatchUpPending(blockStore, &headerCatchUpPending, &rawFill)
						applog.Line("headers", "forward block IBD owns pipeline - dedicated header sync deferred until bodies catch up")
					} else {
						if ShouldPauseHeaderCatchUpForBodyIBD(blockStore, bestPeerH) {
							applog.Line("headers", "body IBD active but local headers trail network - keeping dedicated header peer")
						}
						dedicatedEnv := DedicatedHeaderSyncEnv{
							Ctx: ctx, Params: p, Journal: j, Aux: auxJ, FeeFilters: peerFeeFilters,
							BlockStore: blockStore, RawBackfill: cfg.RawBlockBackfill, RawFill: &rawFill,
							DiscoveryFeed: discoveryFeed, Scorer: blockPeerScorer, AddrBook: activeAddrBook(peerMgr, bootstrapAddrBook),
							OnYieldOrDone: func() {
								netH := BestAdvertisedPeerHeight(peerFromHandshake, peerMgr, blockStore)
								if ShouldPauseHeaderCatchUpForBodyIBD(blockStore, netH) &&
									!ShouldRunDedicatedHeaderDespiteBodyPause(blockStore, netH) {
									reconcileHeaderCatchUpPending(blockStore, &headerCatchUpPending, &rawFill)
									headerCatchUpPending.Store(false)
									return
								}
								headerCatchUpPending.Store(true)
								select {
								case headerRecoverKickCh <- struct{}{}:
								default:
								}
							},
							OnCaughtUp: func() {
								netH := BestAdvertisedPeerHeight(peerFromHandshake, peerMgr, blockStore)
								if headersBehindPeerTip(j, netH) || HeaderTipStaleNow(j) {
									headerCatchUpPending.Store(true)
									select {
									case headerRecoverKickCh <- struct{}{}:
									default:
									}
									return
								}
								headerCatchUpPending.Store(false)
								clearHeaderSyncRecoveryHint()
							},
						}
						if StartDedicatedHeaderSync(dedicatedEnv, headerPeer) {
							headerCatchUpPending.Store(true)
							setHeaderSyncRecoveryHint("Headers download on a dedicated peer; primary link used for block bodies (Core-style IBD).")
						} else {
							headerCatchUpPending.Store(true)
							applog.Line("headers", "dedicated header sync deferred or already active")
						}
					}
					var primaryPeer headerSyncPeer
					hasPrimary := false
					wantBlocks := blockFetchWantHeight(blockStore)
					primaryPeer, hasPrimary = pickBlockPrimaryPeer(probed, headerPeer.addr, wantBlocks)
					if !hasPrimary {
						dialPeers := HeaderSyncProbeCandidates(DiscoverySnapshot(discoveryFeed, discoveredPeers), blockPeerScorer, addedNodes.List())
						extra, err := dialExtraHeaderSyncPeer(ctx, d, dialPeers, p, subVer, localServices, headerPeer.addr, blockPeerScorer, bootstrapAddrBook, wantBlocks)
						MaybeSaveAddrBookIfDirty(learnedAddrsPath, bootstrapAddrBook)
						if err == nil {
							primaryPeer = extra
							hasPrimary = true
						} else {
							lastHeaderErr = err
							applog.Line("headers", fmt.Sprintf("no separate primary peer yet (%v); block-assist continues headers on %s", err, headerPeer.addr))
						}
					}
					assistSkip := headerAssistSkipSet(headerPeer.addr)
					if hasPrimary {
						assistSkip[primaryPeer.addr] = struct{}{}
					}
					// Seed network height from the probe before gating assist - dedicated
					// NotePeerStartHeight runs async and left NetworkHeaderHeight=0 so
					// shouldParallelHeaderAssist treated bodies-lag as "near tip".
					if blockStore != nil {
						for _, sp := range probed {
							if h := sp.startHeight(); h > 0 {
								blockStore.NotePeerStartHeight(h)
							}
						}
					}
					_, headerAssistKeep := StartParallelHeaderAssist(ctx, probed, assistSkip, p, j, auxJ, blockStore, &rawFill, discoveryFeed, blockPeerScorer, activeAddrBook(peerMgr, bootstrapAddrBook))
					if hasPrimary {
						conn = primaryPeer.conn
						connectedAddr = primaryPeer.addr
						mw = primaryPeer.mw
						p2pNetCtr = primaryPeer.ctr
						peerFromHandshake = primaryPeer.dv
						peerSlot = primaryPeer.addr
						blockStore.SetNetworkTimeSource(nil, primaryPeer.dv)
						if cfg.FullNode && rbStore != nil && NeedsGenesisBlock(blockStore) {
							if err := SyncGenesisRawBlock(ctx, mw, p, blockStore); err != nil {
								applog.Line("block", "genesis fetch on primary: "+err.Error())
							}
						}
						clearHeaderSyncRecoveryHint()
						for _, sp := range probed {
							if sp.addr == headerPeer.addr || sp.addr == primaryPeer.addr {
								continue
							}
							if _, keep := headerAssistKeep[sp.addr]; keep {
								continue
							}
							closeHeaderSyncPeer(sp)
						}
						applog.Line("net", fmt.Sprintf("using outbound peer %s for primary block fetch (headers on %s; want height %d)", primaryPeer.addr, headerPeer.addr, wantBlocks))
						MaybePushSPVBloom(spvBloom, mw, peerFromHandshake)
					} else {
						for i := 1; i < len(probed); i++ {
							if _, keep := headerAssistKeep[probed[i].addr]; keep {
								continue
							}
							closeHeaderSyncPeer(probed[i])
						}
						applog.Line("headers", "entering main loop without primary - block-assist active; headers on dedicated peer")
					}
					if lastHeaderErr != nil && shouldAutoRecoverHeaderSync(lastHeaderErr) {
						noteHeaderSyncFailure(lastHeaderErr)
					}
				} // first probed peer starts getheaders immediately
			}
		}
	}
	if soloMode {
		peerSlot = "solo (reboot testnet founder - no peers connected)"
		connectedAddr = ""
		if cfg.FullNode && rbStore != nil {
			rawFill.PrepareAtStartup(blockStore)
		}
	}
	defer func() {
		if conn != nil {
			_ = conn.Close()
		}
	}()

	if soloMode {
		applog.Line("net", "solo founder mode: mining locally; P2P listen/outbound active when configured (reboot testnet)")
	} else {
		applog.Line("net", fmt.Sprintf("P2P mode %q: %s (max %d outbound, max %d inbound listen)", p2pSettings.Mode, p2pSettings.Description, p2pSettings.MaxOutbound, p2pSettings.MaxInbound))
	}

	if p2pSettings.MaxOutbound > 1 || p2pSettings.Listen {
		peerMgr = NewPeerMgr(p2pSettings, p, subVer, d)
		peerMgr.SetListenPort(listenPort)
		SetLivePeerMgr(peerMgr)
		if !UtxoSnapshotLoadPending() {
			store.MarkBootReady()
		}
		peerMgr.SetAddrStorePath(learnedAddrsPath)
		if bootstrapAddrBook != nil {
			peerMgr.SetAddrBook(bootstrapAddrBook)
			if !cfg.FullNode {
				bootstrapAddrBook.SetPreferBloomPeers(true)
			}
		}
		peerMgr.SetBanChecker(banMgr.IsBanned)
		SetPeerDownloadBanHooks(banMgr, peerMgr)
		if blockPeerScorer != nil {
			peerMgr.SetBlockPeerScorer(blockPeerScorer)
		}
		if discoveryFeed != nil {
			peerMgr.SetDiscoveryFeed(discoveryFeed)
		}
		peerMgr.SetPreferredPeers(addedNodes.List())
		addedNodes.SeedPeerMgr(peerMgr)
		defer func() {
			_ = RunWithTimeout(ShutdownFlushBudget, peerMgr.SaveLearnedAddrsNow)
		}()
		if !soloMode && conn != nil && mw != nil {
			peerMgr.RegisterPrimary(connectedAddr, conn, mw, p2pNetCtr, peerFromHandshake)
		}
		misbehavior.SetPeerMgr(peerMgr)
		blockStore.SetNetworkTimeSource(peerMgr, peerFromHandshake)
		if blockStore != nil {
			ann := BlockAnnounceEnv{PeerMgr: peerMgr, PrimaryCmpctHBTo: primaryCmpctHBTo}
			if !soloMode && mw != nil {
				ann.Primary = mw
			}
			blockStore.SetBlockAnnounce(ann)
			WirePeerMgrBlockCallbacks(blockStore, peerMgr, j, p)
		}
		peerMgr.SetLocalServices(localServices)
		peerMgr.SetRelayEnv(func() RelayEnv {
			env := PeerMgrRelayEnv(cfg.Network, cfg, j, auxJ, chainPolicy, blockStore, pool, orphans, txIx, rbStore, filterIx, peerFeeFilters, tipWait, &rawFill, misbehavior)
			if dgrMgr != nil {
				env.DGRFanIn = func(cmd string, pl []byte) {
					FanInViaDGR(dgrMgr, cmd, pl)
				}
			}
			return env
		}())
		addedNodes.SeedPeerMgr(peerMgr)
		exclude := connectedAddr
		if soloMode {
			exclude = ""
		}
		peerMgr.Start(ctx, discoveredPeers, exclude)
		if ext := strings.TrimSpace(cfg.EffectiveFile.ExternalIP); ext != "" {
			peerMgr.SetManualExternalIP(ext, listenPort)
		}
		peerMgr.DiscoverLocalInterfaces()
		stopPortMap := StartPortMapping(ctx, cfg.Upnp, p2pSettings.Listen, listenPort, peerMgr)
		defer stopPortMap()
		if soloMode {
			applog.Line("net", fmt.Sprintf("solo: multi-peer P2P started (listen=%v, max outbound %d) - peers can connect on port %d", p2pSettings.Listen, p2pSettings.MaxOutbound, listenPort))
		}
	}
	go func() {
		<-ctx.Done()
		applog.Line("net", "shutdown: closing P2P connections to unblock graceful stop")
		if peerMgr != nil {
			peerMgr.CloseAllConnections()
		}
		if conn != nil {
			_ = conn.Close()
		}
	}()
	var startHeaderBackgroundRecovery func() bool
	startHeaderBackgroundRecovery = func() bool {
		return StartHeaderSyncBackgroundRecoveryOnce(HeaderSyncRecoveryEnv{
			Ctx: ctx, Dialer: d, Params: p, SubVer: subVer, LocalServices: localServices,
			Journal: j, Aux: auxJ, BlockStore: blockStore, FeeFilters: peerFeeFilters,
			RawBackfill: cfg.RawBlockBackfill, RawFill: &rawFill, DiscoveryFeed: discoveryFeed,
			Discovered: discoveredPeers, Scorer: blockPeerScorer, AddrBook: activeAddrBook(peerMgr, bootstrapAddrBook),
			AddedNodes: addedNodes.List(), RefreshDiscovery: refreshPeerDiscovery,
			OnSuccess: func(peer headerSyncPeer) {
				select {
				case headerAttachCh <- peer:
				default:
					closeHeaderSyncPeer(peer)
				}
			},
			OnLiveTip: func() {
				headerCatchUpPending.Store(false)
				clearHeaderSyncRecoveryHint()
			},
			OnExhausted: func(lastErr error) {
				if lastErr == nil || !headerCatchUpPending.Load() || !shouldAutoRecoverHeaderSync(lastErr) {
					return
				}
				applog.Line("headers", "background header sync scheduling retry in 30s")
				time.AfterFunc(30*time.Second, func() {
					if headerCatchUpPending.Load() {
						startHeaderBackgroundRecovery()
					}
				})
			},
		})
	}
	kickHeaderSyncRecovery := func(force bool) bool {
		peerH := BestAdvertisedPeerHeight(peerFromHandshake, peerMgr, blockStore)
		if blockStore != nil && shouldDeferHeaderRecoveryForBodyIBD(blockStore) {
			// Suppress the 48-dial recovery storm during deep body IBD. Clear pending
			// only when headers are known caught to a plausible network tip - never when
			// peer height is still unknown (that left mid-sync journals without catch-up).
			tipH := int64(-1)
			if j != nil {
				tipH, _ = j.TipHeight()
			}
			if peerH > 0 && plausiblePeerStartHeight(peerH, tipH) && tipH >= 0 &&
				int64(peerH) <= tipH+headerCatchUpPeerLead && !HeaderTipStaleNow(j) {
				reconcileHeaderCatchUpPending(blockStore, &headerCatchUpPending, &rawFill)
				headerCatchUpPending.Store(false)
				clearHeaderSyncRecoveryHint()
			}
			return false
		}
		if blockStore != nil && ShouldPauseHeaderCatchUpForBodyIBD(blockStore, peerH) {
			if !ShouldRunDedicatedHeaderDespiteBodyPause(blockStore, peerH) {
				reconcileHeaderCatchUpPending(blockStore, &headerCatchUpPending, &rawFill)
				headerCatchUpPending.Store(false)
				return false
			}
			// Local tip still trails network: allow headers-only recovery alongside body IBD.
		}
		if !force && ShouldDeferBackgroundHeaderSync() {
			return false
		}
		if !force {
			last := headerSyncLastFailure()
			if !headerCatchUpPending.Load() && (last == nil || !shouldAutoRecoverHeaderSync(last)) {
				return false
			}
		}
		headerCatchUpPending.Store(true)
		if force {
			setHeaderSyncRecoveryHint("Header journal rewound; header sync retrying in background while block download continues.")
		} else if last := headerSyncLastFailure(); last != nil {
			noteHeaderSyncFailure(last)
		}
		if !startHeaderBackgroundRecovery() {
			NoteHeaderRecoveryKickSuppressed()
			syncActivity.mu.Lock()
			now := time.Now()
			shouldLog := time.Since(syncActivity.lastRecoveryKickLog) >= 2*time.Minute
			suppressed := syncActivity.recoveryKickSuppressed
			lastForce := syncActivity.lastRecoveryForceLog
			// Arm the force clock on the first "already running" streak without canceling a live
			// probe. Force only after shouldForceHeaderRecoveryRestart (suppressed≥2 and 2m armed).
			if suppressed >= 2 && lastForce.IsZero() {
				syncActivity.lastRecoveryForceLog = now
				lastForce = now
			}
			shouldForceRestart := shouldForceHeaderRecoveryRestart(suppressed, lastForce, now)
			// Already holding syncActivity.mu. RecentHeaderSyncProgress locks it
			// again and deadlocks the node (headers and getdata freeze together).
			if shouldForceRestartWedgedHeaderRecovery(force, true, headerSyncMadeProgressLocked(now, headerSyncStallEarlyIBD)) {
				shouldForceRestart = true
			}
			if shouldLog {
				syncActivity.lastRecoveryKickLog = now
			}
			if shouldForceRestart {
				syncActivity.lastRecoveryForceLog = now
			}
			syncActivity.mu.Unlock()
			if shouldLog {
				applog.Line("headers", "background header sync already running (watchdog will retry when the current pass finishes)")
			}
			if shouldForceRestart {
				applog.Line("headers", "background header sync appears stuck; forcing restart and peer reprobe (Core-style rotation)")
				ClearHeaderRecoveryRuntime()
				RestartHeaderSyncBackgroundRecoverySoon(func() bool {
					if !headerCatchUpPending.Load() {
						return true
					}
					return startHeaderBackgroundRecovery()
				})
			}
		}
		select {
		case headerRecoverKickCh <- struct{}{}:
		default:
		}
		return true
	}
	afterHeaderJournalRewind = func(res HeaderJournalRecoveryResult) {
		if !res.Rewound {
			return
		}
		if kickHeaderSyncRecovery(true) {
			applog.Line("headers", fmt.Sprintf("header journal rewound %d → %d; background header sync and block-assist restarted", res.TipBefore, res.TipAfter))
		}
	}
	onChainTruncatedAfter = func(keepThrough int64) {
		_ = keepThrough
		if kickHeaderSyncRecovery(true) {
			applog.Line("headers", "chain truncated - background header sync and block-assist restarted")
		}
		if cfg.FullNode && rbStore != nil && blockStore != nil {
			if assistCandidates == nil {
				assistCandidates = seedBlockAssistCandidates(ctx, p, blockStore, blockPeerScorer, discoveryFeed, discoveredPeers)
			}
			EnsureBlockAssistWorkers(blockAssistLaunch())
		}
	}
	maybeKickPostAuxEraHeaderRecovery(p.Net, j, kickHeaderSyncRecovery)
	StartHeaderAdvanceWatchdog(ctx, p.Net, j, func() int32 {
		return BestAdvertisedPeerHeight(peerFromHandshake, peerMgr, blockStore)
	}, func(j *store.HeaderJournal, peerH int32) bool {
		return ShouldRunHeaderAdvanceWatchdog(j, blockStore, peerH)
	}, func() {
		peerH := BestAdvertisedPeerHeight(peerFromHandshake, peerMgr, blockStore)
		tipBefore, _ := j.TipHeight()
		if reset, _ := MaybeResetStuckAncientHeaderChain(j, auxJ, p, blockStore, peerH); reset {
			tipAfter, _ := j.TipHeight()
			afterHeaderJournalRewind(HeaderJournalRecoveryResult{
				Rewound: true, TipBefore: tipBefore, TipAfter: tipAfter,
			})
			return
		}
		kickHeaderSyncRecovery(true)
		if peerMgr != nil && j != nil {
			if sent := peerMgr.RequestHeadersTopUpFromRelays(p, j, maxRelayHeaderTopUpPeers); sent > 0 {
				applog.Line("headers", fmt.Sprintf("header advance watchdog: getheaders on %d live relay(s)", sent))
			}
		}
	})
	if headerCatchUpPending.Load() {
		if cfg.FullNode && rbStore != nil && blockStore != nil {
			rawFill.PrepareAtStartup(blockStore)
			if assistCandidates == nil {
				assistCandidates = seedBlockAssistCandidates(ctx, p, blockStore, blockPeerScorer, discoveryFeed, discoveredPeers)
			}
			EnsureBlockAssistWorkers(blockAssistLaunch())
			if dedicatedHeaderRunning() {
				applog.Line("block", "header catch-up on dedicated peer - block-assist downloading bodies in parallel (Core-style IBD)")
			} else {
				kickHeaderSyncRecovery(false)
				applog.Line("block", "header catch-up pending - block-assist active; background header sync when dedicated peer unavailable")
			}
		} else if !dedicatedHeaderRunning() {
			kickHeaderSyncRecovery(false)
		}
	} else if !soloMode && cfg.FullNode && blockStore != nil && mw != nil {
		blockStore.SetBlockAnnounce(BlockAnnounceEnv{Primary: mw})
		if peerMgr == nil {
			WireSoloPrimaryBlockPeerStats(blockStore, connectedAddr, func() { primaryLastBlock = time.Now() })
		}
	}
	if !soloMode && !headerCatchUpPending.Load() && cfg.FullNode && BodiesBehindHeaders(blockStore) && mw != nil {
		RequestGetAddrFromPeers(mw, peerMgr)
	}

	tipH, _ := j.TipHeight()
	NotifyRPCTip(j, rbStore, utxoCache, tipWait)
	if headerCatchUpPending.Load() {
		if dedicatedHeaderRunning() {
			applog.Line("headers", fmt.Sprintf("header IBD on dedicated peer; local tip height %d", tipH))
		} else if headerRecoveryRunning() {
			applog.Line("headers", fmt.Sprintf("header catch-up pending; local tip height %d (background header sync active)", tipH))
		} else {
			applog.Line("headers", fmt.Sprintf("header catch-up pending; local tip height %d", tipH))
		}
	} else {
		applog.Line("headers", fmt.Sprintf("header sync finished; tip height %d", tipH))
	}
	p2pStableSince := time.Now()
	chainName := "testnet"
	if cfg.Network == chain.MainnetDogecoin {
		chainName = "main"
	}
	if dgrMgr != nil {
		dgrMgr.SetP2PBridge(NewDGRBridge(&DGRBridgeEnv{
			Ctx:                    ctx,
			Params:                 p,
			Network:                cfg.Network,
			MW:                     &mw,
			PeerMgr:                &peerMgr,
			Pool:                   pool,
			Orphans:                orphans,
			TxIndex:                txIx,
			RawBlocks:              rbStore,
			Journal:                j,
			Aux:                    auxJ,
			BlockStore:             blockStore,
			Misbehavior:            misbehavior,
			AllowUnverifiedMempool: cfg.AllowUnverifiedMempool,
			FullRBF:                cfg.FullRBF,
			Standard:               cfg.Standard,
			MempoolLimits:          cfg.MempoolLimits,
			PeerFeeFilters:         peerFeeFilters,
			ConnectedAddr:          &connectedAddr,
		}))
	}
	var txKeep *txBroadcastKeeper
	relayLocalTx := func(raw []byte) error {
		var utxo consensus.UtxoOutpointSource
		if blockStore != nil {
			utxo = blockStore.Utxo
		}
		var err error
		if mw != nil {
			err = RelayTxToPeerWithUtxo(mw, raw, peerFeeFilters.For(connectedAddr), pool, utxo, txIx, rbStore)
		}
		if dgrMgr != nil && dgrMgr.UsingRelay() {
			PublishTxViaDGR(dgrMgr, raw)
		}
		if peerMgr != nil {
			peerMgr.BroadcastTx(raw, "", pool, utxo, txIx, rbStore)
		}
		if soloMiningOn.Load() {
			select {
			case soloMineKick <- struct{}{}:
			default:
			}
		}
		return err
	}
	// Wallet sends return once the tx is in the mempool (Core sendrawtransaction).
	// Peer writes can block for a long time behind a slow peer's writer lock, so
	// they run off the RPC/UI request; txKeep keeps re-announcing until fetched.
	walletRelayQ := make(chan []byte, 256)
	runWalletRelay := func(raw []byte) {
		if err := relayLocalTx(raw); err != nil {
			applog.Line("mempool", "wallet tx relay: "+err.Error())
		}
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case raw := <-walletRelayQ:
				runWalletRelay(raw)
			}
		}
	}()
	makeWalletRelay := func() func([]byte) error {
		return func(raw []byte) error {
			if txKeep != nil {
				txKeep.NoteLocal(raw)
			}
			cp := append([]byte(nil), raw...)
			select {
			case walletRelayQ <- cp:
			default:
				go runWalletRelay(cp)
			}
			return nil
		}
	}
	var announceMempoolOnce sync.Once
	announceLocalMempool := func(relay func([]byte) error) {
		announceMempoolOnce.Do(func() {
			go func() {
				if pool == nil {
					return
				}
				deadline := time.Now().Add(3 * time.Minute)
				for time.Now().Before(deadline) {
					peers := 0
					if peerMgr != nil {
						peers += peerMgr.SessionCount()
					}
					if mw != nil {
						peers++
					}
					blobs := pool.RawBlobs()
					if peers > 0 && len(blobs) > 0 {
						for _, raw := range blobs {
							_ = relay(raw)
						}
						applog.Line("mempool", fmt.Sprintf("announced %d local mempool tx(s) to peers", len(blobs)))
						return
					}
					time.Sleep(2 * time.Second)
				}
			}()
		})
	}
	wireWalletAPIBridge := func(paths *rpc.DataPaths) {
		if disk == nil || paths == nil {
			return
		}
		cn := chainName
		if walletTxsBridge != nil {
			walletTxsBridge.Set(func() []interface{} {
				return rpc.WalletListTransactions(cn, paths, j, rbStore, pool, txIx)
			})
			walletTxsBridge.SetPage(func(offset, limit int, q, kind string) ui.WalletTxPageResult {
				page := rpc.WalletListTransactionsPage(cn, paths, j, rbStore, pool, txIx, offset, limit, q, kind)
				return ui.WalletTxPageResult{
					Total:  page.Total,
					Offset: page.Offset,
					Limit:  page.Limit,
					Items:  page.Items,
				}
			})
		}
		if walletSendBridge == nil {
			return
		}
		relay := makeWalletRelay()
		allow := cfg.AllowUnverifiedMempool
		net := cfg.Network
		walletSendBridge.Set(func(dest string, amount float64, fundOpts map[string]interface{}) (string, int, string) {
			return rpc.WalletSendDOGE(cn, paths, j, pool, txIx, rbStore, dest, amount, relay, allow, net, fundOpts)
		})
		walletSendBridge.SetDetailed(func(dest string, amount float64, fundOpts map[string]interface{}) (ui.WalletSendDetailed, int, string) {
			txid, hexStr, status, berr, code, msg := rpc.WalletSendDOGEDetailed(cn, paths, j, pool, txIx, rbStore, dest, amount, relay, allow, net, fundOpts)
			if code != 0 {
				return ui.WalletSendDetailed{}, code, msg
			}
			return ui.WalletSendDetailed{
				Txid:           txid,
				Hex:            hexStr,
				Status:         status,
				BroadcastError: berr,
				PQNote:         msg,
			}, 0, ""
		})
		announceLocalMempool(relayLocalTx)
	}
	{
		peers := func() []string {
			if peerMgr != nil {
				return peerMgr.txRelayPeerAddrs()
			}
			if mw != nil {
				return []string{connectedAddr}
			}
			return nil
		}
		txKeep = newTxBroadcastKeeper(pool, relayLocalTx, peers, func() {
			if peerMgr != nil {
				peerMgr.nudgeOutbound(ctx)
			}
		})
		if peerMgr != nil {
			peerMgr.SetTxBroadcast(txKeep)
		}
		setWalletBroadcastKeep(txKeep)
		go txKeep.Run(ctx)
		var utxoCacheForSeed *store.UtxoCache
		if blockStore != nil {
			utxoCacheForSeed = blockStore.Utxo
		}
		seedWalletBroadcasts(pool, disk, utxoCacheForSeed)
	}
	// Full node always wires chain RPC paths (web Console, header recovery, wallet) even when HTTP RPC listen is disabled.
	if chainRPCPathsNeeded(cfg) {
		walletAddr := ""
		if disk != nil {
			walletAddr = disk.Address()
		}
		pay, warn := resolveMiningPayout(p, cfg.MiningAddress, walletAddr)
		coinbasePay.Store(pay)
		noteMiningPayout(&coinbasePayLogged, pay, warn, cfg.Mine)
		miningAddr := pay.Addr
		ensureExtensionManager(cfg, &extMgr, chainDataAbs, j, rbStore, txIx, utxoCache)
		if extMgr != nil {
			extMgr.SetP2PBroadcast(func(cmd string, payload []byte, excludePeer, protocolID string) {
				if peerMgr == nil || extMgr == nil {
					return
				}
				peerMgr.BroadcastCmdFiltered(cmd, payload, excludePeer, func(addr string) bool {
					for _, p := range extMgr.PeerEnabledProtocols(addr) {
						if p == protocolID {
							return true
						}
					}
					return false
				})
			})
			if peerMgr != nil {
				peerMgr.SetExtensionManager(extMgr)
			}
		}
		paths := &rpc.DataPaths{
			BaseDataDir:  baseDataAbs,
			ChainDataDir: chainDataAbs,
			ChainName:    chainName,
			MaxTipAgeSec: chain.EffectiveMaxTipAge(cfg.MaxTipAge),
			HeaderAux:    auxJ,
			Utxo:         utxoCache,
			SyncUtxo: func() error {
				if blockStore != nil {
					return blockStore.SyncUtxoCacheBounded(rpcSyncUtxoMaxBlocks)
				}
				return nil
			},
			SyncUtxoBounded: func(maxBlocks int) error {
				if blockStore != nil {
					return blockStore.SyncUtxoCacheBounded(maxBlocks)
				}
				return nil
			},
			UtxoConnectInFlight:      UtxoConnectInFlight,
			FilterIndexThrough:       FilterIndexThrough,
			TxIndexThrough:           TxIndexThrough,
			TipWaiter:                tipWait,
			MiningAddress:            miningAddr,
			EmbeddedAnalyticsSidecar: analyticsOn,
			FeeFilter:                peerFeeFilters.Load,
			OrphanCount: func() int {
				if orphans == nil {
					return 0
				}
				return orphans.Count()
			},
			MaxMempoolEntries:  pool.MaxMempoolLimitBytes(),
			MempoolExpiryHours: func() int { return pool.ExpiryHours() },
			FullRBF:            func() bool { return cfg.FullRBF },
			Standard: func() consensus.StandardPolicy {
				return cfg.Standard
			},
			MempoolLimits: func() consensus.MempoolRelayLimits {
				return cfg.MempoolLimits
			},
			MempoolMinRelayFee: func() uint64 {
				return pool.MinRelayFeePerKB()
			},
			MempoolFeeEstimate: func(nblocks int) uint64 {
				adm := consensus.NewMempoolAdmissionWithUtxo(pool, pool, utxoCache, txIx, rbStore, j, cfg.Network)
				return consensus.EstimateMempoolFeePerKB(pool.RawBlobs(), adm.View, nblocks)
			},
			MempoolFeeEstimateConservative: func(nblocks int) uint64 {
				_ = nblocks
				adm := consensus.NewMempoolAdmissionWithUtxo(pool, pool, utxoCache, txIx, rbStore, j, cfg.Network)
				return consensus.EstimateMempoolFeePerKBConservative(pool.RawBlobs(), adm.View)
			},
			MempoolFeeEstimateEconomical: func(nblocks int) uint64 {
				adm := consensus.NewMempoolAdmissionWithUtxo(pool, pool, utxoCache, txIx, rbStore, j, cfg.Network)
				return consensus.EstimateMempoolFeePerKBEconomical(pool.RawBlobs(), adm.View, nblocks)
			},
			ConfirmedFeeEstimate: func(nblocks int) uint64 {
				return feeHistory.EstimatePerKBEconomical(nblocks)
			},
			ConfirmedFeeEstimateConservative: func(nblocks int) uint64 {
				return feeHistory.EstimatePerKBConservative(nblocks)
			},
			FeeBucketEstimates: func() map[string]float64 {
				return feeHistory.BucketEstimatesDOGE()
			},
			FeeBucketMarketStats: func() map[string]map[string]interface{} {
				return feeHistory.BucketMarketStats()
			},
			MempoolConfirmBucketStats: func() map[string]map[string]interface{} {
				return feeHistory.MempoolConfirmBucketStats()
			},
			MempoolLeftBucketStats: func() map[string]map[string]interface{} {
				return feeHistory.MempoolLeftBucketStats()
			},
			FeeConfirmStatsBucketMarket: func() map[string]map[string]interface{} {
				return feeHistory.ConfirmStatsBucketMarket()
			},
			FeeHistory:          feeHistory,
			ContiguousRawHeight: contiguousForUI,
			SyncSnapshot: func() rpc.SyncSnapshot {
				return BuildLiveSyncSnapshot(j, blockStore, utxoCache, disk, contiguousForUI)
			},
			UtxoBodiesAligned: func() bool {
				return BodiesAlignedForUtxoSnapshot(blockStore, utxoCache)
			},
			CumulativeChainWork: func(through int64) (*big.Int, bool) {
				return chainWorkCache.LookupThrough(j, through)
			},
			ChainWorkCacheReady:    chainWorkCache.Ready,
			HeaderSyncRecoveryHint: headerSyncRecoveryHintStr,
			HeaderCatchUpPending:   func() bool { return headerCatchUpPending.Load() },
			AdvertisedPeerHeight: func() int32 {
				if blockStore != nil {
					return blockStore.NetworkHeaderHeight()
				}
				return 0
			},
			BlockAssistWorkersActive: BlockAssistWorkersActive,
			HeaderTipHeight: func() int64 {
				return ChainActiveHeight(j, rbStore, utxoCache, contiguousForUI)
			},
			OrphanPool:       orphans,
			MaxOrphanEntries: orphans.MaxEntries(),
			RPCWhitelist:     rpc.ParseRPCWhitelist(cfg.RpcWhitelist),
			BlockMaxWeight:   cfg.BlockMaxWeight,
			Uptime:           func() int64 { return int64(time.Since(nodeStart).Seconds()) },
			BanManager:       banMgr,
			BlockFilterIndex: filterIx,
			StorageSummary: nativeStorageSummary(chainRoot, func() *store.RawBlockStore { return rbStore }, func() *store.TxIndex { return txIx }, func() int64 {
				if blockStore != nil {
					return blockStore.ContiguousRawHeight()
				}
				return -1
			}),
			ZmqNotifications: func() []map[string]interface{} {
				if zmqHub == nil {
					return nil
				}
				return zmqCfg.ActiveNotifications()
			},
			Extensions: extMgr,
		}
		chainRPCPaths = paths
		paths.CoreRPCAddr = strings.TrimSpace(cfg.CoreRPCAddr)
		paths.CoreRPCUser = strings.TrimSpace(cfg.CoreRPCUser)
		paths.CoreRPCPassword = cfg.CoreRPCPassword
		paths.SignerCommand = signer.ParseCommandLine(cfg.SignerCmd)
		if disk != nil {
			wifVer := p.PrivKeyWIFVersion
			wireWalletHD(paths, disk, wifVer, p.PubkeyHashAddrID, p.ScriptHashAddrID)
			wireWalletEncryption(paths, disk)
			wireWalletRescan(paths, disk, j, rbStore, p.PubkeyHashAddrID, p.ScriptHashAddrID, filterIx)
			wireWalletLiveIndex(blockStore, paths, disk, j, rbStore, txIx, pool, p.PubkeyHashAddrID, p.ScriptHashAddrID)
			wireWalletUtxoCacheOnAdvance(blockStore, paths, disk)
			StartWalletCatchUpLoop(ctx, paths, j, rbStore, disk)
			wireWalletUtxoCacheWarm(ctx, paths, disk, p.PubkeyHashAddrID, p.ScriptHashAddrID)
			paths.WalletWIF = func() string {
				w, err := disk.WIFExport(wifVer)
				if err != nil {
					return ""
				}
				return w
			}
			paths.WalletWIFs = func() []string {
				w, err := disk.AllWIFs(wifVer)
				if err != nil {
					return nil
				}
				return w
			}
			paths.WalletP2PKHScript = func() []byte { return disk.P2PKHScript() }
			addrVer := p.PubkeyHashAddrID
			paths.WalletImportPrivKey = func(wif string) error {
				return disk.ImportPrivKey(wif, wifVer, addrVer)
			}
			paths.WalletBeginKeyImport = func() { disk.BeginKeyImport() }
			paths.WalletEndKeyImport = func() error { return disk.EndKeyImport() }
			paths.WalletImportSpendKey = func(wif string) error {
				return disk.ImportSpendPrivKey(wif, wifVer, addrVer)
			}
			paths.WalletImportWatch = func(script []byte) error { return disk.AddWatchScript(script) }
			paths.WalletSetWatchRedeem = func(spk, redeem []byte) error { return disk.SetWatchRedeem(spk, redeem) }
			paths.WalletWatchRedeemScript = func(spk []byte) []byte { return disk.WatchRedeemScript(spk) }
			paths.WalletWatchScripts = func() [][]byte { return disk.WatchScripts() }
			paths.WalletIsWatchAddress = func(addr string) bool {
				return disk.IsWatchAddress(addr, addrVer, p.ScriptHashAddrID)
			}
			paths.WalletPath = func() string { return disk.Path() }
			paths.WalletPayTxFee = func() float64 { return disk.PayTxFee() }
			paths.WalletSetPayTxFee = func(f float64) error { return disk.SetPayTxFee(f) }
			paths.WalletListLocked = func() []wallet.LockedOutpoint { return disk.ListLockedOutpoints() }
			paths.WalletSetLocked = func(unlock bool, outs []wallet.LockedOutpoint) error {
				return disk.SetLockedOutpoints(unlock, outs)
			}
			paths.WalletIsLockedOutpoint = func(txid string, vout uint32) bool {
				return disk.IsLockedOutpoint(txid, vout)
			}
			paths.WalletGetLabel = func(addr string) string { return disk.Label(addr) }
			paths.WalletSetLabel = func(addr, label string) error { return disk.SetLabel(addr, label) }
			paths.WalletListLabels = func() []string { return disk.ListLabels() }
			paths.WalletRecordTxReplacement = func(oldTxid, newTxid string) error {
				return disk.RecordTxReplacement(oldTxid, newTxid)
			}
			paths.WalletConflictsForTx = func(txid string) []string { return disk.ConflictsForTx(txid) }
			paths.WalletAbandonTx = func(txid, category, addr string, amountKoinu int64) error {
				return disk.AbandonTx(wallet.AbandonedTx{
					TxID: txid, Category: category, Address: addr, AmountKoinu: amountKoinu,
				})
			}
			paths.WalletListAbandoned = func() []wallet.AbandonedTx { return disk.ListAbandoned() }
			paths.WalletIsAbandoned = func(txid string) bool { return disk.IsAbandoned(txid) }
			paths.WalletRemoveAbandoned = func(txid string) bool { return disk.RemoveAbandoned(txid) }
			paths.WalletRemoveReplacementsForTx = func(txid string) error { return disk.RemoveReplacementsForTx(txid) }
			wireWalletPrunedImports(paths, disk)
		}
		if cfg.FullNode {
			paths.RawSyncProgress = func() map[string]interface{} {
				// Non-blocking snap + light enrich: the full gap scan / NeedsGenesisBlock
				// path froze getblockchaininfo under IBD (locators.jnl + 2048-height walk).
				snap := rawFill.snapshotForUI()
				enrichIBDProgressSnapshotLight(snap, j, blockStore)
				enrichAssistDiagnosticsAuto(snap)
				if tip, err := j.TipHeight(); err == nil && tip >= 0 {
					snap["headers_tip"] = tip
				}
				return snap
			}
			paths.RelayBlock = func(payload []byte) error {
				if len(payload) < 80 {
					return nil
				}
				if dgrMgr != nil && dgrMgr.UsingRelay() {
					PublishViaDGR(dgrMgr, "block", payload)
				}
				if blockStore != nil {
					blockStore.AnnounceConnectedBlock(payload)
					return nil
				}
				if mw != nil {
					return RelayBlockToPeer(mw, payload)
				}
				if peerMgr != nil {
					peerMgr.BroadcastCmd("block", payload, "")
				}
				return nil
			}
			if txIx != nil {
				paths.ConnectSubmittedBlock = func(payload []byte, height int64) error {
					return blockStore.tryConnectBlockPayloadRaw(payload, height)
				}
			}
		}
		paths.InvalidateBlock = func(hash string) error {
			if err := InvalidateBlock(j, auxJ, chainPolicy, blockStore, hash); err != nil {
				return err
			}
			NotifyRPCTip(j, rbStore, utxoCache, tipWait)
			return nil
		}
		paths.ReconsiderBlock = func(hash string) error {
			return ReconsiderBlock(chainPolicy, hash)
		}
		recoverHeaderJournalUI = func() (HeaderJournalRecoveryResult, error) {
			res, err := RecoverHeaderJournal(j, auxJ, p, blockStore)
			if err == nil {
				afterHeaderJournalRewind(res)
				return res, nil
			}
			if strings.Contains(err.Error(), "no header journal change") && kickHeaderSyncRecovery(false) {
				return res, nil
			}
			return res, err
		}
		paths.RestartHeaderSyncIfStuck = func() bool {
			return kickHeaderSyncRecovery(false)
		}
		paths.RecoverHeaderJournal = func() (int64, int64, bool, error) {
			res, err := recoverHeaderJournalUI()
			return res.TipBefore, res.TipAfter, res.Rewound, err
		}
		paths.TruncateToHeight = func(height int64) error {
			return TruncateChainToHeight(j, auxJ, blockStore, height)
		}
		paths.MarkPreciousBlock = func(hash string) error {
			return MarkPreciousBlock(j, chainPolicy, hash)
		}
		var p2pNetworkActive atomic.Bool
		p2pNetworkActive.Store(true)
		paths.NetworkActive = func() bool { return p2pNetworkActive.Load() }
		paths.SetNetworkActive = func(active bool) (bool, error) {
			p2pNetworkActive.Store(active)
			if !active && peerMgr != nil {
				peerMgr.DisconnectAllRelays()
			}
			return p2pNetworkActive.Load(), nil
		}
		paths.SetMaxConnections = func(max int) error {
			if peerMgr != nil {
				if err := peerMgr.SetMaxConnections(max); err != nil {
					return err
				}
				cfg.EffectiveFile.MaxOutbound = max
				if err := PersistMaxOutbound(cfg.ConfSavePath, &cfg.EffectiveFile, max); err != nil {
					applog.Line("config", "setmaxconnections save: "+err.Error())
				}
				return nil
			}
			if max < 8 {
				return fmt.Errorf("maxconnectioncount must be at least 8")
			}
			p2pSettings.MaxOutbound = max
			if max > 32 {
				p2pSettings.MaxOutbound = 32
			}
			cfg.EffectiveFile.MaxOutbound = p2pSettings.MaxOutbound
			if err := PersistMaxOutbound(cfg.ConfSavePath, &cfg.EffectiveFile, p2pSettings.MaxOutbound); err != nil {
				applog.Line("config", "setmaxconnections save: "+err.Error())
			}
			return nil
		}
		paths.P2PStats = func() map[string]any {
			cont := int64(-1)
			chainActive := int64(-1)
			if blockStore != nil {
				cont = blockStore.ContiguousRawHeight()
				chainActive = cont
				if utxoCache != nil {
					if uh := utxoCache.TipHeight(); uh >= 0 {
						chainActive = uh
					}
				}
			}
			extras := P2PExtrasFromNode(assistRegistry, blockPeerScorer, chainActive, cont, rawFill.syncWorkerCount(), dedicatedHeaderRunning(), DedicatedHeaderPeerAddr())
			ibdProg := rawFill.snapshotForUI()
			enrichIBDProgressSnapshotLight(ibdProg, j, blockStore)
			appendIBDHoleDiagnostics(ibdProg, blockStore, &rawFill)
			if sum := rawFill.IBDIncidentsSummary(); len(sum) > 0 {
				ibdProg["ibd_incidents"] = sum
			}
			extras.IBDProgress = IBDProgressWithDiscoveryFeed(ibdProg, assistCandidates, discoveryFeed)
			ibdSnap := coreIBDSnap()
			mergeCoreIBDIntoProgress(extras.IBDProgress, ibdSnap)
			out := BuildP2PUISnapshot(p2pSettings, peerMgr, connectedAddr, peerSlot, extras)
			out["chain_active_height"] = ibdSnap.Blocks
			out["initialblockdownload"] = ibdSnap.IBD
			out["verification_progress"] = ibdSnap.VerificationProgress
			return out
		}
		paths.MedianPeerTimeOffset = func() int32 {
			if peerMgr != nil {
				return peerMgr.MedianTimeOffset()
			}
			if peerFromHandshake != nil {
				return wire.TimeOffsetSeconds(peerFromHandshake, time.Now().Unix())
			}
			return 0
		}
		paths.AddNode = func(node, command string) error {
			norm, err := NormalizeNodeAddr(node, int(p.Port))
			if err != nil {
				return err
			}
			switch command {
			case "add":
				addedNodes.Add(norm)
				if peerMgr != nil {
					peerMgr.NoteAddr(norm)
					peerMgr.SetPreferredPeers(addedNodes.List())
				}
				if err := PersistAddedNodes(cfg.ConfSavePath, &cfg.EffectiveFile, addedNodes); err != nil {
					applog.Line("config", "addnode save: "+err.Error())
				}
				// Apply on the fly: dial now when multi-peer P2P is up (Core addnode add is preferred for later slots).
				if peerMgr != nil {
					connected := connectedAddr != "" && addnodeMatchesSession(norm, connectedAddr)
					if !connected {
						connected = peerMgr.HasSession(norm) || len(peerMgr.ConnectedAddressesForAddedNode(norm)) > 0
					}
					if !connected {
						go func(addr string) {
							if err := peerMgr.DialOnce(ctx, addr); err != nil && !errors.Is(err, ErrConnectedToSelf) {
								applog.Line("net", "addnode dial "+addr+": "+err.Error())
							}
						}(norm)
					}
				}
				return nil
			case "remove":
				addedNodes.Remove(norm)
				if peerMgr != nil {
					peerMgr.SetPreferredPeers(addedNodes.List())
					// Drop matching non-primary sessions so remove applies without restart.
					for _, row := range peerMgr.ConnectedAddressesForAddedNode(norm) {
						m, ok := row.(map[string]interface{})
						if !ok {
							continue
						}
						addr, _ := m["address"].(string)
						if addr == "" {
							continue
						}
						if err := peerMgr.DisconnectPeer(addr); err != nil {
							applog.Line("net", "addnode remove disconnect "+addr+": "+err.Error())
						}
					}
				}
				if err := PersistAddedNodes(cfg.ConfSavePath, &cfg.EffectiveFile, addedNodes); err != nil {
					applog.Line("config", "addnode save: "+err.Error())
				}
				return nil
			case "onetry":
				if peerMgr != nil {
					return peerMgr.DialOnce(ctx, norm)
				}
				return fmt.Errorf("onetry requires multi-peer P2P (set p2p_connectivity to cgnat or both)")
			default:
				return fmt.Errorf("unknown addnode command")
			}
		}
		paths.BanDisconnect = func() {
			if peerMgr != nil {
				peerMgr.DisconnectBanned(banMgr.IsBanned)
			}
		}
		paths.AddedNodes = func() []string { return addedNodes.List() }
		paths.NodeAddresses = func(count int, network string) []map[string]interface{} {
			if peerMgr != nil {
				return peerMgr.NodeAddressRows(count, network)
			}
			return nil
		}
		paths.AddrManInfo = func() map[string]interface{} {
			if peerMgr != nil {
				return peerMgr.AddrManInfo()
			}
			return map[string]interface{}{
				"all": map[string]interface{}{"total": 0, "new": 0, "tried": 0},
			}
		}
		paths.IsPeerConnected = func(addr string) bool {
			if addr == "" {
				return false
			}
			if connectedAddr != "" && addnodeMatchesSession(addr, connectedAddr) {
				return true
			}
			if peerMgr != nil {
				return peerMgr.HasSession(addr) || len(peerMgr.ConnectedAddressesForAddedNode(addr)) > 0
			}
			return false
		}
		paths.PeerAddresses = func(added string) []interface{} {
			if added == "" {
				return nil
			}
			if connectedAddr != "" && addnodeMatchesSession(added, connectedAddr) {
				return []interface{}{
					map[string]interface{}{
						"address":   connectedAddr,
						"connected": "outbound",
					},
				}
			}
			if peerMgr != nil {
				return peerMgr.ConnectedAddressesForAddedNode(added)
			}
			return nil
		}
		paths.DisconnectNode = func(addr string) error {
			norm, err := NormalizeNodeAddr(addr, int(p.Port))
			if err != nil {
				return err
			}
			if peerMgr != nil {
				return peerMgr.DisconnectPeer(norm)
			}
			return fmt.Errorf("disconnectnode requires multi-peer P2P (set p2p_connectivity to cgnat or both)")
		}
		paths.NetRecv = func() int64 {
			var r int64
			if peerMgr != nil {
				r, _ = peerMgr.TotalNetBytes()
			} else if p2pNetCtr != nil {
				r = int64(p2pNetCtr.Recv())
			}
			if assistRegistry != nil {
				ar, _ := assistRegistry.NetBytes()
				r += ar
			}
			return r
		}
		paths.NetSent = func() int64 {
			var s int64
			if peerMgr != nil {
				_, s = peerMgr.TotalNetBytes()
			} else if p2pNetCtr != nil {
				s = int64(p2pNetCtr.Sent())
			}
			if assistRegistry != nil {
				_, as := assistRegistry.NetBytes()
				s += as
			}
			return s
		}
		if cfg.Stop != nil {
			stopFn := cfg.Stop
			paths.Shutdown = func() {
				// Flush happens in Run defers with timeouts; do not block cancel on disk I/O here.
				applog.NoteShutdown("RPC stop")
				stopFn()
			}
		}
		paths.LocalP2P = func() (int32, string, uint64) {
			return p.ProtocolVersion, subVer, localServices
		}
		paths.ConnectionCount = func() int {
			if paths.NetworkActive != nil && !paths.NetworkActive() {
				return 0
			}
			if peerMgr != nil {
				return peerMgr.SessionCount()
			}
			if mw != nil {
				return 1
			}
			return 0
		}
		paths.ConnectionBreakdown = func() (int, int) {
			if paths.NetworkActive != nil && !paths.NetworkActive() {
				return 0, 0
			}
			if peerMgr == nil {
				if mw != nil {
					return 0, 1
				}
				return 0, 0
			}
			total, in, _ := peerMgr.ConnectionBreakdown()
			return in, total - in
		}
		paths.LocalAddresses = func() []map[string]interface{} {
			if peerMgr == nil {
				return nil
			}
			return peerMgr.LocalAddressRows()
		}
		paths.PingPeers = func() {
			if peerMgr != nil {
				peerMgr.PingAll()
				return
			}
			if mw != nil {
				primaryPing.forcePing(mw)
			}
		}
		paths.PeerInfo = func() []map[string]interface{} {
			pctx := &PeerInfoContext{
				Scorer:      blockPeerScorer,
				Assist:      assistRegistry,
				AddedNodes:  addedNodes,
				RawFill:     &rawFill,
				PrimaryAddr: connectedAddr,
				IBDLanes:    rawFill.syncWorkerCount(),
				Misbehavior: misbehavior,
			}
			if blockStore != nil {
				pctx.SyncedBlocks = ChainActiveHeight(j, rbStore, utxoCache, blockStore.ContiguousRawHeight)
			}
			if peerMgr != nil {
				return peerMgr.PeerInfoMaps(j, p, pctx)
			}
			tipH, _ := j.TipHeight()
			syncedBlocks := int64(tipH)
			if pctx.SyncedBlocks >= 0 {
				syncedBlocks = pctx.SyncedBlocks
			}
			now := time.Now().Unix()
			var recv, sent int64
			if p2pNetCtr != nil {
				recv = int64(p2pNetCtr.Recv())
				sent = int64(p2pNetCtr.Sent())
			}
			proto := p.ProtocolVersion
			sub := subVer
			svHex := rpc.FormatServicesHex(localServices)
			startH := int64(0)
			note := "single outbound TCP; set p2p_connectivity=both or cgnat for multi-peer relay"
			if peerFromHandshake != nil {
				proto = peerFromHandshake.ProtocolVersion
				sub = peerFromHandshake.UserAgent
				svHex = rpc.FormatServicesHex(peerFromHandshake.Services)
				startH = int64(peerFromHandshake.StartHeight)
			}
			timeOff := int32(0)
			if peerFromHandshake != nil {
				timeOff = wire.TimeOffsetSeconds(peerFromHandshake, now)
			}
			row := BuildSoloPrimaryPeerInfoRow(SoloPrimaryPeerInfoOpts{
				Addr: connectedAddr, Conn: conn, ConnTime: p2pStableSince,
				ProtocolVersion: proto, SubVer: sub, ServicesHex: svHex, StartHeight: startH,
				TipH: tipH, SyncedBlocks: syncedBlocks, Sent: sent, Recv: recv, TimeOffset: timeOff,
				Ping: &primaryPing, LastSend: primaryLastSend, LastRecv: primaryLastRecv,
				LastBlock: primaryLastBlock, LastTx: primaryLastTx,
				FeeFilterKoinu: peerFeeFilters.For(connectedAddr), CmpctHBFrom: primaryCmpctHBFrom, CmpctHBTo: primaryCmpctHBTo,
				RelayTxes: relayTxesFromVersion(peerFromHandshake), MsgWriter: mw,
				Misbehavior: misbehavior, Ctx: pctx, Note: note, DGRTunneled: primaryDGRTunneled,
			})
			rows := []map[string]interface{}{row}
			return append(rows, assistPeerInfoRows(pctx, p, j, rows)...)
		}
		wireWalletAPIBridge(paths)
		wireExtensionWalletRPC(extMgr, chainName, j, pool, paths, rbStore, txIx, makeWalletRelay(), cfg.AllowUnverifiedMempool)
		addr := strings.TrimSpace(miningAddr)
		preferGPU := cfg.GpuMiner && config.NormalizeGpuMinerDevice(cfg.GpuMinerDevice) != "cpu"
		if miningRT == nil && cfg.FullNode {
			miningRT = NewSoloMiningRuntime(SoloMiningRuntimeConfig{
				Parent:        ctx,
				Active:        &soloMiningOn,
				Kick:          soloMineKick,
				MineRequested: func() bool { return cfg.Mine },
				PayoutAddress: addr,
				PayoutSource:  pay.Source,
				RestartNote:   "Enable mining in Settings → Mining to persist after restart. Start/stop here applies to this run only.",
				Eligible: func() (bool, string) {
					if cfg.NodeMode != "full" && !cfg.FullNode {
						return false, "full node required for background mining"
					}
					if loadCoinbasePay(&coinbasePay).Addr == "" {
						return false, "enable wallet or set miningaddress in config"
					}
					detail := "in-process solo mining (legacy or AuxPoW)"
					if preferGPU {
						detail += "; GPU preferred when OpenCL is available"
					}
					return true, detail
				},
			})
			runtimeSvc.SetMining(miningRT)
		}
		if miningRT != nil {
			miningRT.Configure(SoloMinerOpts{
				ChainName: chainName, Journal: j, Aux: auxJ, Raw: rbStore, Paths: paths,
				Pool: pool, TxIndex: txIx,
				MiningAddr: addr, PayoutSource: pay.Source, BlockStore: blockStore, TipWait: tipWait,
				PreferGPU:     preferGPU,
				HeaderCatchUp: func() bool { return headerCatchUpPending.Load() },
				FounderSolo:   func() bool { return soloMode },
			})
			if cfg.Mine {
				if addr == "" {
					fmt.Fprintln(os.Stderr, "DogeGo: mining: enable the wallet or set miningaddress in dogecoinconf.json")
				} else if err := miningRT.Start(); err != nil && !soloMiningOn.Load() {
					fmt.Fprintln(os.Stderr, "DogeGo: mining: "+err.Error())
				}
			}
			go func() {
				tick := time.NewTicker(2 * time.Second)
				defer tick.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-tick.C:
						miningRT.ReconcileTipGate()
					}
				}
			}()
		}
		paths.RPCTLSEnabled = cfg.RpcTLS.Enabled()
		relayForUI := makeWalletRelay()
		uiRPCInvoke = func(method string, params []json.RawMessage) map[string]interface{} {
			return rpc.Dispatch(chainName, j, pool, paths, rbStore, txIx, relayForUI, cfg.AllowUnverifiedMempool, method, params, json.RawMessage(`1`))
		}
		if cfg.RPCAddr == "" {
			applog.Line("rpc", "JSON-RPC listen disabled; web Console and wallet RPC still available in-process")
		} else if earlyRPC != nil {
			relay := makeWalletRelay()
			earlyRPC.Activate(rpc.HandlerCore(chainName, j, pool, paths, rbStore, txIx, relay, cfg.AllowUnverifiedMempool))
			runtimeSvc.SetRPCDispatchReady(true)
			applog.Line("rpc", "JSON-RPC dispatch ready on "+cfg.RPCAddr)
		} else if nodeRPCAuth != nil {
			go func() {
				applog.Line("rpc", "starting JSON-RPC on "+cfg.RPCAddr)
				runtimeSvc.SetRPCListening(true)
				runtimeSvc.SetRPCDispatchReady(true)
				defer runtimeSvc.SetRPCListening(false)
				relay := makeWalletRelay()
				if cfg.RpcTLS.Enabled() {
					applog.Line("rpc", "JSON-RPC listening with TLS on "+cfg.RPCAddr)
				}
				if err := rpc.Serve(cfg.RPCAddr, cfg.RpcTLS, chainName, j, pool, paths, rbStore, txIx, relay, cfg.AllowUnverifiedMempool, nodeRPCAuth); err != nil && !errors.Is(err, http.ErrServerClosed) {
					applog.Line("rpc", "JSON-RPC stopped: "+err.Error())
				}
			}()
		}
	} else if disk != nil && (walletSendBridge != nil || walletTxsBridge != nil) {
		paths := &rpc.DataPaths{Utxo: utxoCache, ChainName: chainName}
		wifVer := p.PrivKeyWIFVersion
		wireWalletHD(paths, disk, wifVer, p.PubkeyHashAddrID, p.ScriptHashAddrID)
		wireWalletEncryption(paths, disk)
		wireWalletRescan(paths, disk, j, rbStore, p.PubkeyHashAddrID, p.ScriptHashAddrID, filterIx)
		wireWalletLiveIndex(blockStore, paths, disk, j, rbStore, txIx, pool, p.PubkeyHashAddrID, p.ScriptHashAddrID)
		wireWalletUtxoCacheOnAdvance(blockStore, paths, disk)
		StartWalletCatchUpLoop(ctx, paths, j, rbStore, disk)
		wireWalletUtxoCacheWarm(ctx, paths, disk, p.PubkeyHashAddrID, p.ScriptHashAddrID)
		paths.WalletWIF = func() string {
			w, err := disk.WIFExport(wifVer)
			if err != nil {
				return ""
			}
			return w
		}
		paths.WalletWIFs = func() []string {
			w, err := disk.AllWIFs(wifVer)
			if err != nil {
				return nil
			}
			return w
		}
		paths.WalletP2PKHScript = func() []byte { return disk.P2PKHScript() }
		addrVer := p.PubkeyHashAddrID
		paths.WalletImportPrivKey = func(wif string) error {
			return disk.ImportPrivKey(wif, wifVer, addrVer)
		}
		paths.WalletBeginKeyImport = func() { disk.BeginKeyImport() }
		paths.WalletEndKeyImport = func() error { return disk.EndKeyImport() }
		paths.WalletImportSpendKey = func(wif string) error {
			return disk.ImportSpendPrivKey(wif, wifVer, addrVer)
		}
		paths.WalletImportWatch = func(script []byte) error { return disk.AddWatchScript(script) }
		paths.WalletSetWatchRedeem = func(spk, redeem []byte) error { return disk.SetWatchRedeem(spk, redeem) }
		paths.WalletWatchRedeemScript = func(spk []byte) []byte { return disk.WatchRedeemScript(spk) }
		paths.WalletWatchScripts = func() [][]byte { return disk.WatchScripts() }
		paths.WalletIsWatchAddress = func(addr string) bool {
			return disk.IsWatchAddress(addr, addrVer, p.ScriptHashAddrID)
		}
		paths.WalletPath = func() string { return disk.Path() }
		paths.WalletPayTxFee = func() float64 { return disk.PayTxFee() }
		paths.WalletSetPayTxFee = func(f float64) error { return disk.SetPayTxFee(f) }
		paths.WalletListLocked = func() []wallet.LockedOutpoint { return disk.ListLockedOutpoints() }
		paths.WalletSetLocked = func(unlock bool, outs []wallet.LockedOutpoint) error {
			return disk.SetLockedOutpoints(unlock, outs)
		}
		paths.WalletIsLockedOutpoint = func(txid string, vout uint32) bool {
			return disk.IsLockedOutpoint(txid, vout)
		}
		paths.WalletGetLabel = func(addr string) string { return disk.Label(addr) }
		paths.WalletSetLabel = func(addr, label string) error { return disk.SetLabel(addr, label) }
		paths.WalletListLabels = func() []string { return disk.ListLabels() }
		wireWalletPrunedImports(paths, disk)
		wireWalletAPIBridge(paths)
		wireExtensionWalletRPC(extMgr, chainName, j, pool, paths, rbStore, txIx, makeWalletRelay(), cfg.AllowUnverifiedMempool)
	}
	if rbStore != nil {
		// Core-style: do not block P2P/RPC wiring on a long startup body/UTXO catch-up pass.
		go func() {
			if err := EnsureLocalGenesis(blockStore); err != nil {
				applog.Line("block", "genesis (chainparams): "+err.Error())
			}
			if NeedsGenesisBlock(blockStore) && mw != nil {
				applog.Line("block", "genesis still missing after chainparams - trying getdata fallback")
				if err := SyncGenesisRawBlock(ctx, mw, p, blockStore); err != nil {
					applog.Line("block", "genesis getdata fallback: "+err.Error())
				}
			}
			if !NeedsGenesisBlock(blockStore) {
				applog.Line("block", "genesis raw block stored")
			}
			cont := blockStore.ContiguousRawHeight()
			tipBF := cfg.RawBlockBackfill
			if ShouldDeferTipBackfill(tipH, cont) {
				applog.Line("block", fmt.Sprintf("deferring tip backfill (headers tip %d, contiguous raw through %d); forward sync first", tipH, cont))
				tipBF = 0
			}
			if tipBF > 0 && mw != nil {
				applog.Line("block", fmt.Sprintf("tip-aligned raw block backfill (max %d heights)", tipBF))
				SyncRecentRawBlocks(ctx, mw, p, blockStore, tipBF)
				if tipBFCoord != nil {
					tipBFCoord.noteStartupRan()
				}
			} else if tipBFCoord != nil {
				applog.Line("block", "tip backfill will run when forward sync is within 512 blocks of header tip")
			}
			applog.Line("block", "startup raw block fetch pass finished")
			blockStore.FlushDeferredConnect()
			if utxoStartupConnectNeeded(blockStore, utxoCache) {
				if err := blockStore.SyncUtxoCache(); err != nil {
					applog.Line("utxo", "startup sync: "+err.Error())
				} else if utxoCache != nil && utxoCache.TipHeight() >= 0 {
					applog.Line("utxo", fmt.Sprintf("UTXO cache through height %d (%d outputs)", utxoCache.TipHeight(), utxoCache.Count()))
				}
			} else if utxoCache != nil && utxoCache.TipHeight() >= 0 {
				applog.Line("utxo", fmt.Sprintf("startup connect skipped: chainActive through %d matches contiguous bodies", utxoCache.TipHeight()))
			}
			if utxoCache != nil && utxoCache.TipHeight() >= 0 {
				if err := PersistUtxoSnapshotIfAligned(blockStore, utxoCache, store.UtxoSnapshotPath(chainRoot), "startup"); err != nil {
					applog.Line("utxo", "snapshot save: "+err.Error())
				}
			}
		}()
	}

	if !soloMode && mw != nil {
		mpSync.maybeRequest(ctx, mw, p, blockStore, &rawFill, peerMgr, pool, orphans)
		if err := MaybeBroadcastFeeFilter(mw, pool, &lastSentFeeFilter); err != nil {
			applog.Line("net", "feefilter send: "+err.Error())
		}
		if peerMgr != nil {
			peerMgr.BroadcastFeeFilter(pool)
		}
	}

	pausePrimaryForRecovery := func(lastErr error) {
		headerCatchUpPending.Store(true)
		noteHeaderSyncFailure(lastErr)
		if peerMgr != nil && connectedAddr != "" {
			peerMgr.DropPrimary(connectedAddr)
		}
		if conn != nil {
			_ = conn.Close()
			conn = nil
		}
		mw = nil
		connectedAddr = ""
		peerSlot = "(header catch-up; block-assist active)"
		primaryRedialStreak = 0
		rawFill.ReleaseLaneInFlight(0)
		refreshPeerDiscovery()
		if cfg.FullNode && rbStore != nil && blockStore != nil {
			if assistCandidates == nil {
				assistCandidates = seedBlockAssistCandidates(ctx, p, blockStore, blockPeerScorer, discoveryFeed, discoveredPeers)
			} else {
				RefreshBlockAssistPool(assistCandidates, DiscoverySnapshot(discoveryFeed, discoveredPeers), peerMgr, blockPeerScorer, blockStore, addedNodes.List())
			}
		}
		startHeaderBackgroundRecovery()
		if cfg.FullNode && rbStore != nil && blockStore != nil {
			EnsureBlockAssistWorkers(blockAssistLaunch())
		}
		applog.Line("net", fmt.Sprintf("primary session paused (%v); node and block-assist keep running - headers retry in background", lastErr))
	}

	if cfg.FullNode && rbStore != nil && blockStore != nil {
		downloadBusy := func() bool {
			return secondaryIndexDownloadBusy(blockStore, rawFill.hasDownloadInFlight)
		}
		var walletThrough func() int64
		if disk != nil {
			w := disk
			walletThrough = func() int64 { return w.MaxScannedBlockHeight() }
		}
		if filterIx != nil && txIx != nil {
			startBlockFilterCatchUpWorker(ctx, blockStore, j, rbStore, filterIx, txIx, &lastFilterContiguous, downloadBusy, walletThrough)
		}
		if txIx != nil {
			startTxIndexCatchUpWorker(ctx, blockStore, j, rbStore, &lastTxIndexContiguous, downloadBusy, walletThrough)
			applog.Line("index", "background tx/filter index catch-up armed (yields to block download and wallet history)")
		}
	}

	// Probe/DNS/UTXO can take minutes after lastLiveLoopAt was first stamped. That gap is
	// not OS sleep; treating it as hibernate canceled dedicated getheaders (live: 2s after
	// "empty headers; polling again").
	lastLiveLoopAt = time.Now()
	startSleepWatch()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		select {
		case peer := <-headerAttachCh:
			netH := BestAdvertisedPeerHeight(peer.dv, peerMgr, blockStore)
			if !headersBehindPeerTip(j, netH) && !HeaderTipStaleNow(j) {
				headerCatchUpPending.Store(false)
				clearHeaderSyncRecoveryHint()
			}
			conn = peer.conn
			mw = peer.mw
			p2pNetCtr = peer.ctr
			connectedAddr = peer.addr
			peerFromHandshake = peer.dv
			peerSlot = peer.addr
			p2pStableSince = time.Now()
			if peerMgr != nil {
				peerMgr.RegisterPrimary(connectedAddr, conn, mw, p2pNetCtr, peerFromHandshake)
				if blockStore != nil {
					blockStore.SetBlockAnnounce(BlockAnnounceEnv{Primary: mw, PeerMgr: peerMgr, PrimaryCmpctHBTo: primaryCmpctHBTo})
				}
			} else if blockStore != nil {
				blockStore.SetBlockAnnounce(BlockAnnounceEnv{Primary: mw})
			}
			blockStore.SetNetworkTimeSource(peerMgr, peerFromHandshake)
			if cfg.FullNode && rbStore != nil {
				primaryExclude.Set(connectedAddr)
				if assistCandidates == nil {
					assistCandidates = seedBlockAssistCandidates(ctx, p, blockStore, blockPeerScorer, discoveryFeed, discoveredPeers)
					StartBlockAssistWorkers(ctx, d, assistCandidates, &primaryExclude, p, subVer, localServices, blockStore, &rawFill, blockSyncWorkers(), blockPeerScorer, assistRegistry, addrBookFromPeerMgr(peerMgr))
				}
				if NeedsGenesisBlock(blockStore) {
					_ = SyncGenesisRawBlock(ctx, mw, p, blockStore)
				}
			}
			NotifyRPCTip(j, rbStore, utxoCache, tipWait)
			MaybePushSPVBloom(spvBloom, mw, peerFromHandshake)
			applog.Line("headers", "background header sync completed - primary peer attached")
			if cfg.FullNode && rbStore != nil && blockStore != nil {
				if assistCandidates != nil {
					RefreshBlockAssistPool(assistCandidates, DiscoverySnapshot(discoveryFeed, discoveredPeers), peerMgr, blockPeerScorer, blockStore, addedNodes.List())
				}
				EnsureBlockAssistWorkers(blockAssistLaunch())
				if BodiesBehindHeaders(blockStore) {
					RequestGetAddrFromPeers(mw, peerMgr)
				}
			}
			if j != nil && !dedicatedHeaderRunning() && (blockStore == nil || !ShouldPauseHeaderCatchUpForBodyIBD(blockStore, BestAdvertisedPeerHeight(peerFromHandshake, peerMgr, blockStore))) {
				if n, herr := TopUpHeadersRound(ctx, mw, p, j, auxJ, blockStore, &rawFill, discoveryFeed); herr != nil {
					applog.Line("headers", "post-attach header top-up: "+herr.Error())
				} else if n > 0 {
					NotifyRPCTip(j, rbStore, utxoCache, tipWait)
				}
				if peerMgr != nil {
					if sent := peerMgr.RequestHeadersTopUpFromRelays(p, j, maxRelayHeaderTopUpPeers); sent > 0 {
						applog.Line("headers", fmt.Sprintf("post-attach relay header top-up from %d peer(s)", sent))
					}
				}
				blockStore.maybeBackfillAuxAfterHeaderAdvance()
			}
			mpSync.maybeRequest(ctx, mw, p, blockStore, &rawFill, peerMgr, pool, orphans)
			_ = MaybeBroadcastFeeFilter(mw, pool, &lastSentFeeFilter)
			if peerMgr != nil {
				peerMgr.BroadcastFeeFilter(pool)
			}
		case <-headerRecoverKickCh:
			if headerCatchUpPending.Load() && (blockStore == nil || !ShouldPauseHeaderCatchUpForBodyIBD(blockStore, BestAdvertisedPeerHeight(peerFromHandshake, peerMgr, blockStore))) {
				kickHeaderSyncRecovery(false)
			}
			if cfg.FullNode && rbStore != nil && blockStore != nil {
				if assistCandidates == nil {
					assistCandidates = seedBlockAssistCandidates(ctx, p, blockStore, blockPeerScorer, discoveryFeed, discoveredPeers)
				}
				rawFill.PrepareAtStartup(blockStore)
				EnsureBlockAssistWorkers(blockAssistLaunch())
			}
		default:
		}
		if soloMode {
			if cfg.FullNode && blockStore != nil && time.Since(lastAutoRecoverPoll) >= 15*time.Minute {
				lastAutoRecoverPoll = time.Now()
				if rewound, _ := autoRecoverSweep(chainRoot, j, auxJ, p, blockStore, autoFilterRepair); rewound {
					rawFill.ResetAfterChainTruncate(blockStore)
					headerCatchUpPending.Store(true)
					kickHeaderSyncRecovery(true)
				}
			}
			if cfg.FullNode && blockStore != nil && time.Since(lastTxIndexRepairPoll) >= 15*time.Minute {
				lastTxIndexRepairPoll = time.Now()
				if periodicTxIndexRepairRunning.CompareAndSwap(false, true) {
					go func() {
						defer periodicTxIndexRepairRunning.Store(false)
						maybeRepairTxIndex(chainRoot, blockStore, txIndexRepairMinRawBlocks)
						maybeUpgradeLegacyTxIndex(chainRoot, blockStore, txIndexLegacyUpgradeBatch)
					}()
				}
				if autoFilterRepair != nil && (blockStore.Utxo == nil || ConnectCatchUpLag(blockStore, blockStore.Utxo) <= 512) {
					autoFilterRepair()
				}
			}
			if strings.TrimSpace(cfg.AlertNotify) != "" && j != nil && time.Since(lastAlertNotifyPoll) >= 5*time.Minute {
				lastAlertNotifyPoll = time.Now()
				pollChainAlertNotify(cfg.AlertNotify, false, j, cfg.Network, &alertNotifySt)
			}
			if time.Since(lastSoloAttachTry) >= soloPeerAttachInterval {
				lastSoloAttachTry = time.Now()
				peer, err := TryPromoteSoloPrimary(SoloAttachOpts{
					Ctx: ctx, Dialer: d, Params: p, UserAgent: subVer, LocalServices: localServices,
					Journal: j, Aux: auxJ, BlockStore: blockStore, FeeFilters: peerFeeFilters, RawFill: &rawFill,
					DiscoveryFeed: discoveryFeed, Discovered: discoveredPeers, Scorer: blockPeerScorer,
					AddedNodes: addedNodes, RawBackfill: cfg.RawBlockBackfill,
				})
				if err != nil {
					applog.Line("net", "solo peer attach: "+err.Error())
				} else if peer != nil {
					soloMode = false
					conn = peer.conn
					mw = peer.mw
					p2pNetCtr = peer.ctr
					connectedAddr = peer.addr
					peerFromHandshake = peer.dv
					peerSlot = peer.addr
					p2pStableSince = time.Now()
					if peerMgr != nil {
						peerMgr.RegisterPrimary(connectedAddr, conn, mw, p2pNetCtr, peerFromHandshake)
						if blockStore != nil {
							blockStore.SetBlockAnnounce(BlockAnnounceEnv{Primary: mw, PeerMgr: peerMgr, PrimaryCmpctHBTo: primaryCmpctHBTo})
						}
					}
					if rbStore != nil && mw != nil && NeedsGenesisBlock(blockStore) {
						_ = SyncGenesisRawBlock(ctx, mw, p, blockStore)
					}
					mpSync.maybeRequest(ctx, mw, p, blockStore, &rawFill, peerMgr, pool, orphans)
					_ = MaybeBroadcastFeeFilter(mw, pool, &lastSentFeeFilter)
					if peerMgr != nil {
						peerMgr.BroadcastFeeFilter(pool)
					}
					NotifyRPCTip(j, rbStore, utxoCache, tipWait)
					MaybePushSPVBloom(spvBloom, mw, peerFromHandshake)
					applog.Line("net", "left solo founder mode: connected to "+connectedAddr)
				}
			}
			if cfg.FullNode && blockStore != nil && rawFill.bodiesDownloadActive(blockStore) {
				maybeEnsureBlockAssistDuringNoPrimary(ctx, p, blockStore, &rawFill, &assistCandidates, &lastAssistCandRefresh, discoveryFeed, discoveredPeers, peerMgr, blockPeerScorer, addedNodes.List(), blockAssistLaunch, refreshPeerDiscovery)
				MaybeRecoverIBDStall(nil, peerMgr, &rawFill, blockStore, assistCandidates, discoveryFeed, discoveredPeers, blockPeerScorer, addedNodes.List(), &lastIBDStallRecover, blockAssistLaunch, refreshPeerDiscovery, ensureAssistPool)
			}
			if cfg.FullNode && j != nil && blockStore != nil {
				soloPeerStart := BestAdvertisedPeerHeight(peerFromHandshake, peerMgr, blockStore)
				MaybeResumeHeaderCatchUpAfterBodyIBD(j, blockStore, soloPeerStart, &bodyIBDHeaderWasPaused, &headerCatchUpPending, &lastHeaderCatchUpResumeKick, kickHeaderSyncRecovery)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
			}
			continue
		}
		if blockStore != nil {
			reconcileHeaderCatchUpPending(blockStore, &headerCatchUpPending, &rawFill)
		}
		// Arm header chase before the no-primary continue. A stale tip with mw == nil
		// never reached ShouldChaseNetworkHeaderTip, so getheaders stayed off while
		// handshake heights still matched the local tip.
		{
			peerStartH := BestAdvertisedPeerHeight(peerFromHandshake, peerMgr, blockStore)
			nowUnix := clock.UnixNow()
			if releaseHeaderCatchUpWhenLive(j, blockStore, peerStartH, nowUnix) {
				if headerCatchUpPending.Swap(false) {
					clearHeaderSyncRecoveryHint()
				}
			} else if ShouldChaseNetworkHeaderTip(j, peerStartH, nowUnix) {
				headerCatchUpPending.Store(true)
			}
			if cfg.FullNode && j != nil && blockStore != nil {
				MaybeResumeHeaderCatchUpAfterBodyIBD(j, blockStore, peerStartH, &bodyIBDHeaderWasPaused, &headerCatchUpPending, &lastHeaderCatchUpResumeKick, kickHeaderSyncRecovery)
				if HeaderFetchUnattended(headerCatchUpPending.Load(), dedicatedHeaderRunning(), headerRecoveryRunning(), false) {
					tipH, _ := j.TipHeight()
					if ShouldChaseNetworkHeaderTip(j, peerStartH, nowUnix) ||
						(peerStartH > 0 && tipH >= 0 && int64(peerStartH) > tipH+1024) ||
						headerCatchUpPending.Load() {
						kickHeaderSyncRecovery(true)
					}
				}
			}
		}
		if mw == nil {
			netH := BestAdvertisedPeerHeight(peerFromHandshake, peerMgr, blockStore)
			if headerCatchUpPending.Load() && (blockStore == nil || !ShouldPauseHeaderCatchUpForBodyIBD(blockStore, netH)) && peerMgr != nil && j != nil && time.Since(lastHeaderTopUp) >= HeaderTipFollowPollInterval() {
				lastHeaderTopUp = time.Now()
				if sent := peerMgr.RequestHeadersTopUpFromRelays(p, j, maxRelayHeaderTopUpPeers); sent > 0 {
					applog.Line("headers", fmt.Sprintf("header catch-up: relay header top-up from %d peer(s) (no primary)", sent))
				}
			}
			if headerCatchUpPending.Load() && (blockStore == nil || !ShouldPauseHeaderCatchUpForBodyIBD(blockStore, netH)) && time.Since(lastHeaderDiscoveryPoll) >= 5*time.Minute {
				lastHeaderDiscoveryPoll = time.Now()
				refreshPeerDiscovery()
				ensureAssistPool()
				if assistCandidates != nil {
					RefreshBlockAssistPool(assistCandidates, DiscoverySnapshot(discoveryFeed, discoveredPeers), peerMgr, blockPeerScorer, blockStore, addedNodes.List())
				}
				if cfg.FullNode && rbStore != nil && blockStore != nil {
					EnsureBlockAssistWorkers(blockAssistLaunch())
				}
				kickHeaderSyncRecovery(false)
			}
			if cfg.FullNode && rawFill.bodiesDownloadActive(blockStore) {
				maybeEnsureBlockAssistDuringNoPrimary(ctx, p, blockStore, &rawFill, &assistCandidates, &lastAssistCandRefresh, discoveryFeed, discoveredPeers, peerMgr, blockPeerScorer, addedNodes.List(), blockAssistLaunch, refreshPeerDiscovery)
			}
			if cfg.FullNode && blockStore != nil && rawFill.bodiesDownloadActive(blockStore) {
				MaybeRecoverIBDStall(nil, peerMgr, &rawFill, blockStore, assistCandidates, discoveryFeed, discoveredPeers, blockPeerScorer, addedNodes.List(), &lastIBDStallRecover, blockAssistLaunch, refreshPeerDiscovery, ensureAssistPool)
			}
			if time.Since(lastPrimaryRedial) >= 15*time.Second {
				lastPrimaryRedial = time.Now()
				disc := DiscoverySnapshot(discoveryFeed, discoveredPeers)
				if blockPeerScorer != nil && len(disc) > 0 {
					disc = blockPeerScorer.MergeDiscoveryCandidates(disc, blockFetchWantHeight(blockStore))
				}
				res, rerr := RedialPrimary(PrimaryRedialOpts{
					Ctx: ctx, Dialer: d, Params: p, UserAgent: subVer, LocalServices: localServices,
					FixedPeer: cfg.Peer, Discovered: disc, ExcludeAddr: connectedAddr,
					Scorer: blockPeerScorer, PeerMgr: peerMgr,
					AddrBook:        activeAddrBook(peerMgr, bootstrapAddrBook),
					WantBlockHeight: blockFetchWantHeight(blockStore),
				})
				if rerr == nil {
					primaryRedialStreak = 0
					rawFill.ReleaseLaneInFlight(0)
					if conn != nil {
						_ = conn.Close()
					}
					conn = res.Conn
					mw = res.MW
					p2pNetCtr = res.Ctr
					peerFromHandshake = res.DV
					connectedAddr = res.Addr
					peerSlot = res.Addr
					primaryExclude.Set(res.Addr)
					maybeNegotiateExtensions(conn, p.Magic, connectedAddr, extMgr, mw)
					MaybePushSPVBloom(spvBloom, mw, peerFromHandshake)
					if assistCandidates != nil {
						RefreshBlockAssistPool(assistCandidates, disc, peerMgr, blockPeerScorer, blockStore, addedNodes.List())
					}
					if cfg.FullNode && rbStore != nil {
						EnsureBlockAssistWorkers(blockAssistLaunch())
						if NeedsGenesisBlock(blockStore) {
							_ = SyncGenesisRawBlock(ctx, mw, p, blockStore)
						}
					}
					primaryPing = peerPingTracker{}
					if peerMgr != nil {
						peerMgr.ReplacePrimary("", res.Addr, res.Conn, res.MW, res.Ctr, res.DV)
					}
					if blockStore != nil {
						blockStore.SetBlockAnnounce(BlockAnnounceEnv{Primary: mw, PeerMgr: peerMgr, PrimaryCmpctHBTo: primaryCmpctHBTo})
						if peerMgr == nil {
							WireSoloPrimaryBlockPeerStats(blockStore, connectedAddr, func() { primaryLastBlock = time.Now() })
						}
					}
					applog.Line("net", fmt.Sprintf("primary session established with %s", res.Addr))
					continue
				}
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
			}
			continue
		}
		if time.Since(lastFeeFilterPoll) >= 10*time.Minute {
			lastFeeFilterPoll = time.Now()
			if err := MaybeBroadcastFeeFilter(mw, pool, &lastSentFeeFilter); err != nil {
				applog.Line("net", "feefilter periodic: "+err.Error())
			}
			if peerMgr != nil {
				peerMgr.BroadcastFeeFilter(pool)
			}
		}
		if strings.TrimSpace(cfg.AlertNotify) != "" && j != nil && time.Since(lastAlertNotifyPoll) >= 5*time.Minute {
			lastAlertNotifyPoll = time.Now()
			skipIBD := cfg.FullNode && rawFill.useShortReadDeadline()
			pollChainAlertNotify(cfg.AlertNotify, skipIBD, j, cfg.Network, &alertNotifySt)
		}
		if cfg.FullNode && txIx != nil && time.Since(lastTxIndexRepairPoll) >= 15*time.Minute {
			lastTxIndexRepairPoll = time.Now()
			// Off the read loop: a repair pass can read many stored bodies.
			if periodicTxIndexRepairRunning.CompareAndSwap(false, true) {
				go func() {
					defer periodicTxIndexRepairRunning.Store(false)
					maybeRepairTxIndex(chainRoot, blockStore, txIndexRepairMinRawBlocks)
					maybeUpgradeLegacyTxIndex(chainRoot, blockStore, txIndexLegacyUpgradeBatch)
				}()
			}
		}
		if cfg.FullNode && blockStore != nil && time.Since(lastAutoRecoverPoll) >= 15*time.Minute {
			lastAutoRecoverPoll = time.Now()
			if rewound, _ := autoRecoverSweep(chainRoot, j, auxJ, p, blockStore, autoFilterRepair); rewound {
				rawFill.ResetAfterChainTruncate(blockStore)
				headerCatchUpPending.Store(true)
				kickHeaderSyncRecovery(true)
			}
		}
		if cfg.FullNode && rawFill.useShortReadDeadline() && time.Since(lastIBDProgressLog) >= 3*time.Minute {
			lastIBDProgressLog = time.Now()
			rawFill.MaybeLogIBDProgress(j, blockStore)
		}
		if cfg.FullNode && auxJ != nil && rbStore != nil && !rawFill.useShortReadDeadline() && time.Since(lastAuxBackfillPoll) >= 15*time.Minute {
			lastAuxBackfillPoll = time.Now()
			tipH, _ := j.TipHeight()
			cont := int64(-1)
			if blockStore != nil {
				cont = blockStore.ContiguousRawHeight()
			}
			from, through, skip := store.AuxBackfillRangeForTip(tipH, cont)
			if !skip {
				if n, err := store.BackfillAuxRange(j, auxJ, rbStore, from, through); err != nil {
					applog.Line("headers", "aux backfill: "+err.Error())
				} else if n > 0 {
					applog.Line("headers", fmt.Sprintf("aux backfill: %d header auxpow record(s) from raw blocks (%d..%d)", n, from, through))
				}
			}
		}
		if cfg.FullNode && blockStore != nil && rawFill.bodiesDownloadActive(blockStore) {
			MaybePumpBodyIBDDownload(ctx, mw, p, blockStore, &rawFill, blockPeerScorer, addrBookFromPeerMgr(peerMgr), &lastBodyIBDPump)
			MaybeEnsureBlockAssistWorkers(blockAssistLaunch())
		}
		if cfg.FullNode && blockStore != nil && rawFill.bodiesDownloadActive(blockStore) {
			MaybeRequestGetAddrDuringIBD(mw, peerMgr, true, &lastGetAddrPoll)
			MaybeBoostIBDThroughput(mw, peerMgr, &rawFill, blockStore, assistCandidates, discoveryFeed, discoveredPeers, blockPeerScorer, addedNodes.List(), &lastIBDThroughputBoost, &lastAssistCandRefresh, blockAssistLaunch, refreshPeerDiscovery)
			MaybeRecoverIBDStall(mw, peerMgr, &rawFill, blockStore, assistCandidates, discoveryFeed, discoveredPeers, blockPeerScorer, addedNodes.List(), &lastIBDStallRecover, blockAssistLaunch, refreshPeerDiscovery, ensureAssistPool)
		}
		if cfg.FullNode && rawFill.useShortReadDeadline() && assistCandidates == nil {
			assistCandidates = seedBlockAssistCandidates(ctx, p, blockStore, blockPeerScorer, discoveryFeed, discoveredPeers)
		}
		if cfg.FullNode && assistCandidates != nil && rawFill.useShortReadDeadline() && time.Since(lastAssistCandRefresh) >= blockAssistCandidatesRefreshInterval {
			lastAssistCandRefresh = time.Now()
			before := assistCandidates.Len()
			RefreshBlockAssistPool(assistCandidates, DiscoverySnapshot(discoveryFeed, discoveredPeers), peerMgr, blockPeerScorer, blockStore, addedNodes.List())
			if after := assistCandidates.Len(); after != before {
				applog.Line("block", fmt.Sprintf("block-assist peer pool refreshed (%d → %d candidates)", before, after))
				if before == 0 && after > 0 {
					EnsureBlockAssistWorkers(blockAssistLaunch())
				}
			}
		}
		nowLoop := time.Now()
		slept, ok := consumeSleepJump()
		if !ok {
			if gap := nowLoop.Sub(lastLiveLoopAt); gap >= p2pLoopSlowLog {
				applog.Line("net", fmt.Sprintf("p2p loop iteration took %s (process stayed awake; not treated as sleep)", gap.Truncate(time.Second)))
			}
		}
		if ok {
			applog.Line("net", fmt.Sprintf("wall clock jumped %s (sleep/hibernate); dropping silent peers and chasing header tip", slept.Truncate(time.Second)))
			headerCatchUpPending.Store(true)
			if watchdogLeaveDedicatedTipFollow(dedicatedHeaderRunning(), 0, recentDedicatedEmptyHeadersPoll(headerAdvanceWatchInterval)) {
				applog.Line("headers", "sleep-resume: dedicated still empty-polling; leaving the session up")
			} else {
				InterruptDedicatedHeaderSync()
			}
			// Every getdata claim predates the jump. The sockets they were written
			// to are gone on the remote side, so nothing will answer them; drop the
			// claims now instead of waiting for per-height expiry plus the stall
			// timer while the mesh is rebuilt (live: bodies ~660 behind for 15+ min
			// after an 11 h hibernate while headers were at the tip within seconds).
			if cfg.FullNode {
				if n := rawFill.resetBodyDownloadAfterResume(); n > 0 {
					applog.Line("block", fmt.Sprintf("sleep resume: released %d in-flight block claim(s) from before the jump", n))
				}
				// Let stall recovery and the throughput boost run on the next tick
				// instead of honoring intervals measured before the jump.
				lastIBDStallRecover = time.Time{}
				lastIBDThroughputBoost = time.Time{}
				resetIBDStallRecoverClock()
				connectBudgetReset()
				mpSync.onSleepResume(blockStore, pool, orphans)
			}
			if peerMgr != nil {
				if n := peerMgr.DisconnectSilentPeersAfterResume(silentPeerAfterResume); n > 0 {
					applog.Line("net", fmt.Sprintf("dropped %d silent peer(s) after resume", n))
				}
				if j != nil {
					if sent := peerMgr.RequestHeadersTopUpFromRelays(p, j, maxRelayHeaderTopUpPeers); sent > 0 {
						applog.Line("headers", fmt.Sprintf("sleep resume: getheaders on %d live relay(s)", sent))
					}
				}
				// One tryDialMore fills at most outboundDialParallel slots; the
				// maintainer would add the rest 12 to 40 s later. Burst the redial
				// so the body race has a full mesh right away.
				peerMgr.redialBurstAfterResume(ctx)
				peerMgr.probeFeeler(ctx)
			}
			lastHeaderTopUp = time.Time{}
			kickHeaderSyncRecovery(true)
			setHeaderSyncRecoveryHint(sleepResumeHint)
			if mw != nil && !primaryLastRecv.IsZero() && nowLoop.Sub(primaryLastRecv) > silentPeerAfterResume {
				pausePrimaryForRecovery(fmt.Errorf("primary silent after sleep/hibernate"))
				continue
			}
			if mw != nil {
				primaryPing.forcePing(mw)
			}
		}
		lastLiveLoopAt = nowLoop
		headerTopUpInterval := HeaderTipFollowPollInterval()
		peerStartH := BestAdvertisedPeerHeight(peerFromHandshake, peerMgr, blockStore)
		// Wall clock, not peer-adjusted GetTime: after sleep the mesh nTime can match a stale tip.
		nowUnix := clock.UnixNow()
		// Handshake nStartingHeight is a snapshot; also chase when header nTime is stale
		// (sleep/hibernate, dead mesh that still advertises our local height).
		// Pending and recovery were armed above, including when this link has no primary.
		tipFollowBehind := ShouldChaseNetworkHeaderTip(j, peerStartH, nowUnix)
		if cfg.FullNode && j != nil && mw != nil && time.Since(lastHeaderTopUp) >= headerTopUpInterval {
			if ShouldPollHeadersOnLivePeer(dedicatedHeaderRunning()) {
				lastHeaderTopUp = time.Now()
				if err := PollLivePeerGetHeaders(mw, j, p); err != nil {
					applog.Line("headers", "header tip-follow getheaders: "+err.Error())
					if isNetTimeout(err) || isPermanentFetchErr(err) {
						pausePrimaryForRecovery(err)
						continue
					}
				}
			}
		}
		if primaryPing.pingTimedOutUnanswered(primaryLastRecv) {
			applog.Line("net", "primary ping timed out; rotating peer")
			pausePrimaryForRecovery(fmt.Errorf("primary ping timed out"))
			continue
		}
		readTO := 120 * time.Second
		// Steady-state used to block in ReadMessage for 120s whenever handshake
		// heights still matched the local tip. A primary the remote had already
		// closed never woke that read, so getheaders and recovery stayed off
		// until the 10 minute stale window. Wake often enough to notice a dead
		// socket and to ask for the next block.
		steadyTipFollow := cfg.FullNode && !rawFill.bodiesDownloadActive(blockStore)
		if rbStore != nil && cfg.FullNode && rawFill.bodiesDownloadActive(blockStore) {
			// Interleave block-body catch-up with inbound P2P. A 4s read sleep
			// hid the next header and the next getdata while bodies were behind.
			readTO = headerTipFollowReadIdle
			if peerMgr != nil {
				peerMgr.MaybePingPrimary(mw)
			} else {
				_ = primaryPing.maybePing(mw)
			}
		} else if steadyTipFollow || tipFollowBehind || headerTopUpInterval <= headerTopUpNearTip {
			// Quiet links must not sleep 120s between tip-follow getheaders polls.
			if steadyTipFollow && !tipFollowBehind {
				readTO = 2 * time.Second
			} else {
				readTO = headerTipFollowReadIdle
			}
			if peerMgr != nil {
				peerMgr.MaybePingPrimary(mw)
			} else {
				_ = primaryPing.maybePing(mw)
			}
		}
		// A quiet timeout is not enough: inv and ping keep the socket busy while
		// connect is stuck on a body below the coverage tip. Ask on a short poll.
		// The fetch itself waits 8s before repeating the same height.
		if cfg.FullNode && rbStore != nil && blockStore != nil && mw != nil && time.Since(lastConnectGapPoll) >= 2*time.Second {
			lastConnectGapPoll = time.Now()
			rawFill.fetchConnectGapBelowCoverage(blockStore, mw, peerMgr)
		}
		_ = mw.Conn().SetReadDeadline(time.Now().Add(readTO))
		cmd, pl, err := mw.ReadMessage()
		if err == nil {
			applog.Tracef("netmsg", "recv cmd=%s bytes=%d peer=%s", cmd, len(pl), connectedAddr)
		}
		if err != nil {
			if isNetTimeout(err) && rbStore != nil && cfg.FullNode {
				wantH := blockFetchWantHeight(blockStore)
				stallDisconnect := false
				if NeedsGenesisBlock(blockStore) {
					if gerr := SyncGenesisRawBlock(ctx, mw, p, blockStore); gerr != nil && !IsBenignShutdownErr(gerr) {
						applog.Line("block", "genesis fetch on idle primary: "+gerr.Error())
						if shouldRedialPrimaryForAncientFetch(gerr, 0) && connectedAddr != "" {
							penalizeBlockPeer(blockPeerScorer, addrBookFromPeerMgr(peerMgr), connectedAddr, true)
							err = gerr
							stallDisconnect = true
							applog.Line("block", fmt.Sprintf("primary %s cannot serve genesis - rotating to archival peer", connectedAddr))
						}
					}
				}
				var n int
				var ferr error
				if rawFill.bodiesDownloadActive(blockStore) {
					// Do not block this read loop inside getdata. btcd handles blocks
					// on the peer's message loop; a batch read here froze headers and
					// held the only in-flight claim until it aged out.
					n = rawFill.fetchMissingHeaderBlocks(blockStore, mw, peerMgr)
				}
				if gapN := rawFill.fetchConnectGapBelowCoverage(blockStore, mw, peerMgr); gapN > 0 {
					n += gapN
				}
				if errors.Is(ferr, ErrBlockDownloadStall) || errors.Is(ferr, ErrBlockDownloadTimeout) {
					rawFill.ReleaseLaneInFlight(0)
					err = ferr
					stallDisconnect = true
				} else if ferr != nil {
					if !IsBenignShutdownErr(ferr) {
						applog.Line("block", "progressive raw fetch: "+ferr.Error())
						if connectedAddr != "" {
							if shouldRotatePeerForStubBlock(ferr) {
								penalizeStubBlockPeer(blockPeerScorer, addrBookFromPeerMgr(peerMgr), connectedAddr)
							} else if strings.Contains(ferr.Error(), "bad magic") {
								penalizeWrongNetworkPeer(blockPeerScorer, addrBookFromPeerMgr(peerMgr), connectedAddr, ferr)
							} else {
								penalizeBlockPeer(blockPeerScorer, addrBookFromPeerMgr(peerMgr), connectedAddr, sessionFailureHardFromFetchErr(ferr))
							}
							if shouldRedialPrimaryForAncientFetch(ferr, wantH) || shouldRotatePeerForForwardIBDFetch(ferr, wantH) || shouldRotatePeerForStubBlock(ferr) {
								err = ferr
								stallDisconnect = true
								if shouldRotatePeerForStubBlock(ferr) {
									applog.Line("block", fmt.Sprintf("primary %s sent undersized block stub - rotating peer", connectedAddr))
								} else {
									applog.Line("block", fmt.Sprintf("primary %s cannot serve height %d - rotating to archival peer", connectedAddr, wantH))
								}
							}
						}
					}
				} else if n > 0 && blockPeerScorer != nil && connectedAddr != "" {
					blockPeerScorer.NoteBlocksDelivered(connectedAddr, n)
				}
				if !stallDisconnect {
					if tipBFCoord != nil {
						tipBFCoord.maybeRunDeferred(ctx, mw, p, blockStore)
					}
					if !rawFill.useShortReadDeadline() {
						if !ShouldDeferConnectForHeaderCatchUp(blockStore) {
							blockStore.FlushDeferredConnect()
							if err := blockStore.SyncUtxoCacheIfIdle(); err != nil {
								applog.Line("utxo", "post-IBD sync: "+err.Error())
							}
						}
						mpSync.maybeRequest(ctx, mw, p, blockStore, &rawFill, peerMgr, pool, orphans)
					}
					continue
				}
			}
			if recoverablePrimarySessionErr(err) {
				if primaryRedialStreak >= maxPrimaryRedialStreak {
					applog.Line("net", fmt.Sprintf("primary redial streak %d; pausing primary and retrying headers in background", primaryRedialStreak))
					pausePrimaryForRecovery(err)
					continue
				}
				if gap := primaryRedialMinInterval - time.Since(lastPrimaryRedial); gap > 0 {
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-time.After(gap):
					}
				}
				lastPrimaryRedial = time.Now()
				primaryRedialStreak++
				applog.Line("net", fmt.Sprintf("primary session lost (%v); attempting redial", err))
				disc := DiscoverySnapshot(discoveryFeed, discoveredPeers)
				if blockPeerScorer != nil && len(disc) > 0 {
					disc = blockPeerScorer.MergeDiscoveryCandidates(disc, blockFetchWantHeight(blockStore))
				}
				res, rerr := RedialPrimary(PrimaryRedialOpts{
					Ctx: ctx, Dialer: d, Params: p, UserAgent: subVer, LocalServices: localServices,
					FixedPeer: cfg.Peer, Discovered: disc, ExcludeAddr: connectedAddr,
					Scorer: blockPeerScorer, PeerMgr: peerMgr,
					AddrBook:        activeAddrBook(peerMgr, bootstrapAddrBook),
					WantBlockHeight: blockFetchWantHeight(blockStore),
				})
				if rerr == nil {
					primaryRedialStreak = 0
					rawFill.ReleaseLaneInFlight(0)
					if blockPeerScorer != nil && connectedAddr != "" {
						blockPeerScorer.NoteSessionFailure(connectedAddr, false)
					}
					oldPrimary := connectedAddr
					_ = conn.Close()
					conn = res.Conn
					mw = res.MW
					p2pNetCtr = res.Ctr
					peerFromHandshake = res.DV
					connectedAddr = res.Addr
					peerSlot = res.Addr
					primaryExclude.Set(res.Addr)
					maybeNegotiateExtensions(conn, p.Magic, connectedAddr, extMgr, mw)
					MaybePushSPVBloom(spvBloom, mw, peerFromHandshake)
					if assistCandidates != nil {
						RefreshBlockAssistPool(assistCandidates, disc, peerMgr, blockPeerScorer, blockStore, addedNodes.List())
					}
					if cfg.FullNode && rbStore != nil {
						EnsureBlockAssistWorkers(blockAssistLaunch())
						if NeedsGenesisBlock(blockStore) {
							_ = SyncGenesisRawBlock(ctx, mw, p, blockStore)
						}
					}
					primaryPing = peerPingTracker{}
					if peerMgr != nil {
						peerMgr.ReplacePrimary(oldPrimary, res.Addr, res.Conn, res.MW, res.Ctr, res.DV)
					}
					if blockStore != nil {
						blockStore.SetBlockAnnounce(BlockAnnounceEnv{Primary: mw, PeerMgr: peerMgr, PrimaryCmpctHBTo: primaryCmpctHBTo})
						if peerMgr == nil {
							WireSoloPrimaryBlockPeerStats(blockStore, connectedAddr, func() { primaryLastBlock = time.Now() })
						}
					}
					if err := MaybeBroadcastFeeFilter(mw, pool, &lastSentFeeFilter); err != nil {
						applog.Line("net", "feefilter after primary redial: "+err.Error())
					}
					if j != nil {
						if n, herr := TopUpHeadersRound(ctx, mw, p, j, auxJ, blockStore, &rawFill, discoveryFeed); herr != nil {
							applog.Line("headers", "post-redial header top-up: "+herr.Error())
						} else if n > 0 {
							NotifyRPCTip(j, rbStore, utxoCache, tipWait)
						}
					}
					continue
				}
				applog.Line("net", "primary redial failed: "+rerr.Error())
				if shouldAutoRecoverHeaderSync(err) || shouldAutoRecoverHeaderSync(rerr) {
					pausePrimaryForRecovery(err)
					continue
				}
			}
			if shouldAutoRecoverHeaderSync(err) {
				pausePrimaryForRecovery(err)
				continue
			}
			return err
		}
		// Isolate primary message dispatch: a panic on one peer must drop/ban that
		// peer, not kill the whole node (relay sessions already recover this way).
		var primaryFatal error
		primaryPanicked := false
		func() {
			defer func() {
				if r := recover(); r != nil {
					primaryPanicked = true
					recoverPeerPanicValue(r, "primary session", connectedAddr, misbehavior, func() {
						if conn != nil {
							_ = conn.Close()
						}
					})
				}
			}()
			if peerMgr != nil && connectedAddr != "" {
				peerMgr.NotePeerRecv(connectedAddr)
				peerMgr.NotePeerMsg(connectedAddr, cmd, len(pl))
			} else if connectedAddr != "" {
				primaryLastRecv = time.Now()
				noteWriterRecv(mw, cmd, len(pl))
			}
			switch cmd {
			default:
				if extMgr != nil && handleExtensionP2P(extMgr, connectedAddr, cmd, pl, extensionSendFunc(mw, p.Magic)) {
					return
				}
			case "ping":
				if err := replyPing(mw, pl); err != nil {
					primaryFatal = err
					return
				}
			case "pong":
				if peerMgr != nil && connectedAddr != "" {
					peerMgr.NotePeerPong(connectedAddr, pl)
				} else {
					primaryPing.notePong(pl)
				}
			case "tx":
				if spvBloom != nil && spvBloom.Active() {
					if err := spvBloom.HandleMatchedTx(pl); err != nil {
						applog.Line("spv", "matched tx ingest: "+err.Error())
					}
					if !cfg.FullNode {
						break
					}
				}
				if cfg.AllowUnverifiedMempool {
					if err := pool.Add(pl); err != nil {
						applog.Line("mempool", "P2P tx not stored: "+err.Error())
					} else {
						applog.Line("mempool", fmt.Sprintf("P2P tx accepted unverified (%d bytes)", len(pl)))
					}
					break
				}
				if ShouldDropUnsolicitedTxDuringIBD(blockStore) {
					break
				}
				if err := AdmitInboundTx(pl, connectedAddr, mw, misbehavior, pool, orphans, utxoCache, txIx, rbStore, j, cfg.Network, 0, cfg.FullRBF, cfg.Standard, cfg.MempoolLimits); err != nil {
					if errors.Is(err, ErrWitnessTxRejected) {
						break
					}
					if errors.Is(err, consensus.ErrOrphanTx) {
						applog.Line("mempool", fmt.Sprintf("P2P tx orphan stored (%d bytes, pending parents)", len(pl)))
					} else {
						HandleInboundTxAdmissionFailure(pl, connectedAddr, mw, misbehavior, err)
						applog.Line("mempool", "P2P tx rejected: "+err.Error())
					}
					break
				}
				_ = MaybeBroadcastFeeFilter(mw, pool, &lastSentFeeFilter)
				trackInboundMempoolFee(pl)
				if peerMgr != nil {
					peerMgr.NotePeerTx(connectedAddr)
				} else {
					primaryLastTx = time.Now()
				}
				applog.Line("mempool", fmt.Sprintf("P2P tx accepted (%d bytes)", len(pl)))
				FanInViaDGR(dgrMgr, "tx", pl)
			case "inv":
				if !cfg.FullNode && spvBloom != nil && spvBloom.Active() {
					if entries, err := wire.DecodeInvPayload(pl); err == nil {
						if err := spvBloom.RequestFilteredBlocks(mw, entries); err != nil {
							applog.Line("spv", "filtered getdata: "+err.Error())
						}
					}
				} else if cfg.FullNode && j != nil {
					// Core: unknown block inv → getheaders on this peer and the rest of the mesh,
					// and getdata for the body window from several peers, even during body IBD.
					followInvTip(peerMgr, mw, j, p, blockStore, &rawFill, pl)
					HandleInvBlockFetch(ctx, mw, p, blockStore, pl)
				} else {
					HandleInvBlockFetch(ctx, mw, p, blockStore, pl)
				}
				if !cfg.AllowUnverifiedMempool {
					deepIBDQuiet := ShouldSuppressInvTxFetchDuringIBD(blockStore)
					if deepIBDQuiet {
						if time.Since(lastInvTxQuietLog) >= 2*time.Minute {
							lastInvTxQuietLog = time.Now()
							applog.Line("mempool", "deep IBD: suppressing inv tx fetch/getdata until block bodies catch up (Core-style priority)")
						}
					} else {
						HandleInvTxFetch(ctx, mw, p, pool, orphans, txIx, rbStore, j, 0, TxInvMempoolCtx{
							Network:                cfg.Network,
							AllowUnverifiedMempool: cfg.AllowUnverifiedMempool,
							FullRBF:                cfg.FullRBF,
							Standard:               cfg.Standard,
							MempoolLimits:          cfg.MempoolLimits,
						}, connectedAddr, misbehavior, peerMgr, pl)
					}
				}
				FanInViaDGR(dgrMgr, "inv", pl)
			case "block":
				if blockStore != nil && rawFill.acceptBelowCoverageBlock(mw, p, blockStore, pl) {
					RelayStoredBlock(blockStore, pl, connectedAddr)
					FanInViaDGR(dgrMgr, "block", pl)
					break
				}
				if blockStore != nil {
					HandleBroadcastBlock(mw, blockStore, connectedAddr, misbehavior, pl)
					RelayStoredBlock(blockStore, pl, connectedAddr)
					if blockStoredForFanIn(blockStore.Raw, pl) {
						FanInViaDGR(dgrMgr, "block", pl)
					}
				}
			case "merkleblock":
				if spvBloom != nil && spvBloom.Active() {
					if _, err := spvBloom.HandleMerkleBlock(pl); err != nil {
						applog.Line("spv", "merkleblock: "+err.Error())
						if connectedAddr != "" {
							misbehavior.Note(connectedAddr, misbehaviorReject, "bad-merkleblock")
						}
					}
				}
			case "addr":
				addrs, err := wire.DecodeAddrPayload(pl)
				if err != nil {
					applog.Line("net", "addr decode: "+err.Error())
					break
				}
				if len(addrs) == 0 {
					break
				}
				if discoveryFeed != nil {
					discoveryFeed.NoteFromAddrPayload(pl)
				}
				if peerMgr != nil {
					peerMgr.NoteAddrsFromPeer(connectedAddr, addrs)
				}
				const sample = 4
				var parts []string
				for i := 0; i < len(addrs) && i < sample; i++ {
					hp := addrs[i].HostPort()
					if hp != "" {
						parts = append(parts, hp)
					}
				}
				msg := fmt.Sprintf("addr: %d peer(s)", len(addrs))
				if len(parts) > 0 {
					msg += " e.g. " + parts[0]
					for i := 1; i < len(parts); i++ {
						msg += ", " + parts[i]
					}
					if len(addrs) > sample {
						msg += ", …"
					}
				}
				applog.Line("net", msg)
			case "reject":
				rj, err := wire.DecodeRejectPayload(pl)
				if err != nil {
					applog.Line("net", "reject (malformed): "+err.Error())
					break
				}
				applog.Line("net", "reject: "+rj.String())
			case "feefilter":
				fee, err := wire.DecodeFeeFilterPayload(pl)
				if err != nil {
					applog.Line("net", "feefilter (malformed): "+err.Error())
					break
				}
				peerFeeFilters.Set(connectedAddr, fee)
				applog.Line("net", fmt.Sprintf("feefilter from %s: %d koinu/kB (aggregate max %d)", connectedAddr, fee, peerFeeFilters.Max()))
			case "headers":
				if cfg.FullNode && ShouldDropInboundHeaders(blockStore, BestAdvertisedPeerHeight(peerFromHandshake, peerMgr, blockStore)) {
					applog.Line("headers", "inbound headers ignored during forward block catch-up (bodies lag header tip)")
					break
				}
				n, partial, err := ApplyHeadersMessage(j, auxJ, p, pl, blockStore.NetworkTimeUnix(), blockStore)
				if err != nil {
					if strings.Contains(err.Error(), "fork deferred (marginal chain work") {
						applog.Line("headers", "inbound headers: "+err.Error())
						break
					}
					if IsOrphanHeaderAnnouncement(err) {
						applog.Line("headers", "inbound sendheaders does not connect; asking peer for path to announced tip")
						MaybeContinueGetHeadersAfterInbound(mw, j, p, pl, n, partial, err)
						break
					}
					applog.Line("headers", "inbound headers rejected: "+err.Error())
					retryTopUp, pausePrimary, misbehave := InboundHeadersErrorPolicy(err)
					if retryTopUp {
						applog.Line("headers", err.Error())
						if blockStore != nil {
							MaybeResetContiguousAfterHeaderRewind(blockStore)
						}
						if herr := PollLivePeerGetHeaders(mw, j, p); herr != nil {
							applog.Line("headers", "post-rewind header top-up: "+herr.Error())
						}
						break
					}
					if pausePrimary {
						pausePrimaryForRecovery(err)
						break
					}
					if misbehave && connectedAddr != "" {
						misbehavior.Note(connectedAddr, misbehaviorInvalidHeaders, err.Error())
					}
					break
				}
				if n == 0 {
					MaybeContinueGetHeadersAfterInbound(mw, j, p, pl, n, partial, nil)
					if cfg.FullNode && rbStore != nil {
						known := int64(-1)
						if peerMgr != nil {
							known = peerMgr.PeerKnownHeight(connectedAddr)
						}
						if known > 0 && blockFetchWantHeight(blockStore) > known && !nearTipBodies(blockStore) {
							rawFill.releaseLaneHeightsAbove(0, known)
						} else {
							rawFill.askBodiesNow(blockStore, peerMgr, mw, 0, known)
						}
					}
					break
				}
				tip, _ := j.TipHeight()
				if peerMgr != nil && connectedAddr != "" {
					tipHash := ""
					if tip >= 0 {
						if h80, err := j.ReadHeaderAt(tip); err == nil {
							tipHash = pow.BlockHashHex(h80)
						}
					}
					peerMgr.NotePeerHeaders(connectedAddr, tip, tipHash)
				}
				applog.Line("headers", fmt.Sprintf("inbound %d header(s) (sendheaders path), tip height %d", n, tip))
				FanInViaDGR(dgrMgr, "headers", pl)
				rawFill.OnTipChanged(tip)
				NotifyRPCTip(j, rbStore, utxoCache, tipWait)
				if rbStore != nil && cfg.FullNode && partial && n > 0 {
					applog.Line("headers", "partial inbound batch - likely at chain tip")
				}
				if n >= 2000 && !partial {
					MaybeContinueGetHeadersAfterInbound(mw, j, p, pl, n, partial, nil)
				}
				if cfg.FullNode && rbStore != nil {
					known := int64(-1)
					if peerMgr != nil {
						known = peerMgr.PeerKnownHeight(connectedAddr)
					}
					rawFill.askBodiesNow(blockStore, peerMgr, mw, 0, known)
				}
			case "getaddr":
				if peerMgr != nil {
					body, err := wire.EncodeAddrPayload(peerMgr.AddrSampleForGetAddr(25))
					if err == nil && len(body) > 0 {
						_ = mw.Write("addr", body)
					}
				}
			case "sendcmpct":
				if announce, weAnnounce, err := NegotiateSendCmpct(peerMgr, nil, mw, pl, &primaryCmpctHBTo); err != nil {
					applog.Line("net", "sendcmpct: "+err.Error())
				} else {
					if announce {
						primaryCmpctHBFrom = true
					}
					if weAnnounce && blockStore != nil {
						blockStore.SetPrimaryCmpctHBTo(primaryCmpctHBTo)
					}
				}
			case "getdata":
				serve := GetDataServeEnv{Raw: rbStore, Pool: pool, TxIx: txIx}
				if peerMgr != nil {
					serve.Bloom = peerMgr.PeerBloom(connectedAddr)
					serve.OnTxServed = func(txid string) { peerMgr.NoteLocalTxServed(txid) }
				} else if txKeep != nil {
					serve.OnTxServed = func(txid string) { txKeep.NoteFetched(txid) }
				}
				if serve.Raw != nil || serve.Pool != nil || serve.TxIx != nil {
					if err := HandleInboundGetData(ctx, mw, serve, pl); err != nil {
						applog.Line("net", "getdata serve: "+err.Error())
					}
				}
			case "filterload":
				if err := HandleFilterLoad(peerMgr, connectedAddr, pl, misbehavior); err != nil {
					applog.Line("net", "filterload: "+err.Error())
				}
			case "filteradd":
				if err := HandleFilterAdd(peerMgr, connectedAddr, pl, misbehavior); err != nil {
					applog.Line("net", "filteradd: "+err.Error())
				}
			case "filterclear":
				HandleFilterClear(peerMgr, connectedAddr)
			case "getheaders":
				if j != nil {
					if err := HandleInboundGetHeaders(ctx, mw, GetHeadersServeEnv{Journal: j, Aux: auxJ, BlockStore: blockStore}, pl); err != nil {
						applog.Line("headers", "getheaders serve: "+err.Error())
					}
				}
			case "sendheaders":
				// Peer preference only. Echoing it looped forever between two DogeGo nodes.
			case "getcfilters":
				if err := HandleInboundGetCFilters(mw, j, rbStore, txIx, filterIx, pl); err != nil {
					applog.Line("net", "getcfilters: "+err.Error())
				}
			case "getcfheaders":
				if err := HandleInboundGetCFHeaders(mw, j, rbStore, txIx, filterIx, pl); err != nil {
					applog.Line("net", "getcfheaders: "+err.Error())
				}
			case "getcfcheckpt":
				if err := HandleInboundGetCFCheckpt(mw, j, rbStore, txIx, filterIx, pl); err != nil {
					applog.Line("net", "getcfcheckpt: "+err.Error())
				}
			case "cmpctblock":
				if blockStore != nil {
					plink := &peerLink{addr: connectedAddr, cmpctHBFrom: true, cmpctPending: primaryCmpctPending}
					cmpctEnv := CmpctServeEnv{Raw: rbStore, Pool: pool, Block: blockStore}
					HandleInboundCmpctBlock(mw, cmpctEnv, plink, pl)
					primaryCmpctPending = plink.cmpctPending
				}
			case "getblocktxn":
				if err := HandleInboundGetBlockTxn(mw, rbStore, pl); err != nil {
					applog.Line("net", "getblocktxn serve: "+err.Error())
				}
			case "blocktxn":
				if blockStore != nil {
					plink := &peerLink{addr: connectedAddr, cmpctPending: primaryCmpctPending}
					cmpctEnv := CmpctServeEnv{Raw: rbStore, Pool: pool, Block: blockStore}
					HandleInboundBlockTxn(mw, cmpctEnv, plink, pl)
					primaryCmpctPending = plink.cmpctPending
				}
			}
		}()
		if primaryPanicked {
			if peerMgr != nil && connectedAddr != "" {
				peerMgr.DropPrimary(connectedAddr)
			}
			conn = nil
			mw = nil
			connectedAddr = ""
			peerSlot = "(primary dropped after peer panic)"
			rawFill.ReleaseLaneInFlight(0)
			continue
		}
		if primaryFatal != nil {
			return primaryFatal
		}
	}
}

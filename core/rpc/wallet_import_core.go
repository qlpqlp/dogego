// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dogego/chain"
	"dogego/store"
	"dogego/wallet/bdb"
	"dogego/wallet/corewallet"
)

func isBerkeleyWalletDat(path string) bool {
	return bdb.IsBDBFile(path)
}

func isTextWalletDump(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 512)
	n, _ := f.Read(buf)
	if n == 0 {
		return false
	}
	s := string(buf[:n])
	if strings.HasPrefix(strings.TrimSpace(s), "#") {
		return true
	}
	comma := strings.IndexByte(s, ',')
	return comma > 0 && (strings.Contains(s, "label=") || strings.Count(s[:comma], " ") >= 1)
}

func writeNativeWalletDump(chainName, srcPath, chainDataDir, passphrase string) (dumpPath string, keyCount int, hd *corewallet.CoreHDSeed, err error) {
	net, err := chain.ParseNetwork(chainName)
	if err != nil {
		return "", 0, nil, err
	}
	p, err := chain.ParamsFor(net)
	if err != nil {
		return "", 0, nil, err
	}
	ex, err := corewallet.ExtractDumpLinesWithPassphrase(srcPath, p.PrivKeyWIFVersion, passphrase)
	if err != nil {
		return "", 0, nil, err
	}
	dumpPath = filepath.Join(chainDataDir, "dogego_native_import_"+time.Now().Format("20060102_150405")+".dump")
	if err := os.WriteFile(dumpPath, []byte(strings.Join(ex.Lines, "\n")+"\n"), 0o600); err != nil {
		return "", 0, nil, err
	}
	if seed, ok := ex.HDSeed(); ok {
		hd = &seed
	}
	return dumpPath, ex.KeyCount, hd, nil
}

// SweepGeneratedImportDumps removes dogego_native_import_*.dump and
// dogego_core_import_*.dump left behind when a process died inside
// dogego_importwalletdat. Operator-supplied dump files are not matched.
func SweepGeneratedImportDumps(dir string) int {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return 0
	}
	matches, err := filepath.Glob(filepath.Join(dir, "dogego_*_import_*.dump"))
	if err != nil || len(matches) == 0 {
		return 0
	}
	n := 0
	for _, p := range matches {
		base := filepath.Base(p)
		if !strings.HasPrefix(base, "dogego_native_import_") && !strings.HasPrefix(base, "dogego_core_import_") {
			continue
		}
		if err := os.Remove(p); err == nil {
			n++
		}
	}
	return n
}

// importCoreHDSeed adds the wallet.dat HD seed after its keys, so addresses
// Core derived after the file was saved are tracked with a 100-key lookahead.
func importCoreHDSeed(paths *DataPaths, hd *corewallet.CoreHDSeed, out map[string]interface{}) {
	if hd == nil || paths == nil || paths.WalletImportCoreHDSeed == nil {
		return
	}
	root, matched, err := paths.WalletImportCoreHDSeed(*hd)
	if err != nil {
		out["hd_seed_error"] = err.Error()
		return
	}
	out["hd_seed_imported"] = true
	out["hd_seed_address"] = root
	out["hd_seed_keys_matched"] = matched
	out["hd_external_counter"] = hd.ExtIssued
	if hd.Split {
		out["hd_internal_counter"] = hd.IntIssued
	}
}

// nativeWalletDatPoolPrep probes Core pool metadata and replays matched HD receive
// pubkeys before dump import. Keys are added; the HD seed is left in place.
func nativeWalletDatPoolPrep(chainName string, paths *DataPaths, walletDatPath string) (*corewallet.ProbeResult, bool, int) {
	probe, err := probeWalletDat(chainName, walletDatPath)
	if err != nil || probe == nil {
		return nil, false, 0
	}
	replayed, stored := replayCorePoolEntries(paths, probe.PoolEntries)
	return probe, replayed, stored
}

func replayCorePoolEntries(paths *DataPaths, entries []corewallet.PoolEntry) (bool, int) {
	if paths == nil || paths.WalletReplayCorePool == nil || len(entries) == 0 {
		return false, 0
	}
	res, err := paths.WalletReplayCorePool(entries)
	if err != nil {
		return false, 0
	}
	return res.IndicesReplayed, res.CoreIndicesStored
}

// execImportWalletDat imports keys from a Core wallet via native BDB read, Core dumpwallet, or a text dump file.
// Params: filename string, optional options object { "via_core_rpc": true, "native_bdb": true, "passphrase": "…" }.
func execImportWalletDat(chainName string, paths *DataPaths, j HeaderJournal, raw *store.RawBlockStore, params []json.RawMessage) (interface{}, int, string) {
	if len(params) < 1 || len(params) > 2 {
		return nil, -32602, "Wrong number of arguments"
	}
	var filename string
	if err := json.Unmarshal(params[0], &filename); err != nil {
		return nil, -8, "dogego_importwalletdat: filename must be a string"
	}
	filename = strings.TrimSpace(filename)
	if filename == "" {
		return nil, -8, "dogego_importwalletdat: invalid filename"
	}
	validated, err := ValidateFilePath(dataPathRoots(paths), filename, true)
	if err != nil {
		return nil, -8, "dogego_importwalletdat: " + err.Error()
	}
	filename = validated
	var generatedDump string
	defer func() {
		if generatedDump != "" && generatedDump != filename {
			_ = os.Remove(generatedDump)
		}
	}()
	viaCore := false
	nativeOnly := false
	passphrase := ""
	rescan := true
	if len(params) > 1 && strings.TrimSpace(string(params[1])) != "null" {
		var opts struct {
			ViaCoreRPC bool   `json:"via_core_rpc"`
			NativeBDB  bool   `json:"native_bdb"`
			Passphrase string `json:"passphrase"`
			Rescan     *bool  `json:"rescan"`
		}
		if err := json.Unmarshal(params[1], &opts); err != nil {
			return nil, -8, "dogego_importwalletdat: options must be a JSON object"
		}
		viaCore = opts.ViaCoreRPC
		nativeOnly = opts.NativeBDB
		passphrase = opts.Passphrase
		if opts.Rescan != nil {
			rescan = *opts.Rescan
		}
	}
	if paths == nil || paths.WalletImportSpendKey == nil {
		return nil, -1, "dogego_importwalletdat: wallet is not available"
	}

	importPath := filename
	usedCore := false
	usedNative := false
	var nativeKeys int
	var nativeHD *corewallet.CoreHDSeed
	var nativePoolProbe *corewallet.ProbeResult
	var poolIndicesReplayed bool
	var poolCoreIndicesStored int

	if isBerkeleyWalletDat(filename) {
		if paths.ChainDataDir == "" {
			return nil, -1, "dogego_importwalletdat: chain data directory not configured"
		}
		if viaCore {
			if _, _, _, ok := coreRPCFromPaths(paths); !ok {
				return nil, -1, "dogego_importwalletdat: core_rpc_addr not configured"
			}
			dumpPath := filepath.Join(paths.ChainDataDir, "dogego_core_import_"+time.Now().Format("20060102_150405")+".dump")
			generatedDump = dumpPath
			if code, msg := coreDumpWallet(paths, chainName, dumpPath); code != 0 {
				return nil, code, "dogego_importwalletdat: Core dumpwallet failed: " + msg
			}
			importPath = dumpPath
			usedCore = true
		} else if nativeOnly {
			nativePoolProbe, poolIndicesReplayed, poolCoreIndicesStored = nativeWalletDatPoolPrep(chainName, paths, filename)
			dumpPath, nKeys, hd, err := writeNativeWalletDump(chainName, filename, paths.ChainDataDir, passphrase)
			if err != nil {
				return nil, -8, "dogego_importwalletdat: " + err.Error()
			}
			generatedDump = dumpPath
			importPath = dumpPath
			usedNative = true
			nativeKeys = nKeys
			nativeHD = hd
		} else if dumpPath, nKeys, hd, err := writeNativeWalletDump(chainName, filename, paths.ChainDataDir, passphrase); err == nil {
			generatedDump = dumpPath
			nativePoolProbe, poolIndicesReplayed, poolCoreIndicesStored = nativeWalletDatPoolPrep(chainName, paths, filename)
			importPath = dumpPath
			usedNative = true
			nativeKeys = nKeys
			nativeHD = hd
		} else if _, _, _, ok := coreRPCFromPaths(paths); ok {
			dumpPath := filepath.Join(paths.ChainDataDir, "dogego_core_import_"+time.Now().Format("20060102_150405")+".dump")
			generatedDump = dumpPath
			if code, msg := coreDumpWallet(paths, chainName, dumpPath); code != 0 {
				return nil, code, "dogego_importwalletdat: Core dumpwallet failed: " + msg
			}
			importPath = dumpPath
			usedCore = true
		} else {
			return nil, -8, "dogego_importwalletdat: native BDB read failed (" + err.Error() + ") - set core_rpc_addr and pass {\"via_core_rpc\":true}"
		}
	} else if !isTextWalletDump(filename) {
		return nil, -8, "dogego_importwalletdat: file is not a dumpwallet text dump - use importwallet for text dumps or pass a Core wallet.dat"
	}

	pathJ, err := json.Marshal(importPath)
	if err != nil {
		return nil, -1, err.Error()
	}
	res, code, msg := importWalletFile(chainName, paths, j, raw, []json.RawMessage{pathJ}, rescan)
	if code != 0 {
		if !strings.HasPrefix(msg, "dogego_importwalletdat:") && !strings.HasPrefix(msg, "importwallet:") {
			msg = "dogego_importwalletdat: " + msg
		}
		return res, code, msg
	}
	out := map[string]interface{}{"imported_from": importPath}
	if usedCore {
		out["via_core_rpc"] = true
		if filename != importPath {
			out["source"] = filename
		}
	}
	if usedNative {
		out["via_native_bdb"] = true
		out["keys_imported"] = nativeKeys
		importCoreHDSeed(paths, nativeHD, out)
		if filename != importPath {
			out["source"] = filename
		}
		probe := nativePoolProbe
		if probe == nil {
			probe, _ = probeWalletDat(chainName, filename)
		}
		if probe != nil {
			corewallet.ApplyPoolProbeFields(out, probe)
			if !poolIndicesReplayed {
				replayed, stored := replayCorePoolEntries(paths, probe.PoolEntries)
				if replayed {
					poolIndicesReplayed = true
				}
				if stored > poolCoreIndicesStored {
					poolCoreIndicesStored = stored
				}
			}
			if poolIndicesReplayed {
				out["pool_indices_replayed"] = true
			}
			if poolCoreIndicesStored > 0 {
				out["pool_core_indices_stored"] = poolCoreIndicesStored
			}
			if size := corewallet.SuggestedKeypoolRefillSize(probe.PoolKeysUnmatched); size > 0 {
				walletKeypoolRefillForPoolProbe(paths, probe)
				out["keypool_refill_size"] = size
			}
		}
	}
	return out, 0, ""
}

func probeWalletDat(chainName, path string) (*corewallet.ProbeResult, error) {
	net, err := chain.ParseNetwork(chainName)
	if err != nil {
		return nil, err
	}
	p, err := chain.ParamsFor(net)
	if err != nil {
		return nil, err
	}
	return corewallet.ProbeWalletDat(path, p.PrivKeyWIFVersion)
}

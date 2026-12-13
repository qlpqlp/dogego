// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package dogevm

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"dogego/extensions/catalog/dogevm/bridge"
	"dogego/extensions/catalog/dogevm/dogetx"
	"dogego/extensions/catalog/dogevm/metalapi"
	"dogego/extensions/catalog/dogevm/vmwallet"
	"github.com/btcsuite/btcd/wire"
)

const ExtensionID = "dogego.dogevm"

// Service owns config, Metal API client, VM wallet store, and RPC helpers.
type Service struct {
	dataDir string
	host    Host
	store   *configStore
	wallet  *vmwallet.Store

	mu       sync.Mutex
	info     *metalapi.Info
	lastStat *metalapi.Status
	stopCh   chan struct{}
	wg       sync.WaitGroup
}

func NewService(dataDir string, host Host) (*Service, error) {
	dataDir = strings.TrimSpace(dataDir)
	ws, err := vmwallet.NewStore(dataDir)
	if err != nil {
		return nil, err
	}
	return &Service{
		dataDir: dataDir,
		host:    host,
		store:   loadConfig(dataDir),
		wallet:  ws,
	}, nil
}

func (s *Service) Start() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopCh != nil {
		return
	}
	s.stopCh = make(chan struct{})
	s.wg.Add(1)
	go s.pollLoop(s.stopCh)
	s.log("dogevm: started (api=" + s.store.Get().APIBaseURL + ")")
}

func (s *Service) Stop() {
	s.mu.Lock()
	ch := s.stopCh
	s.stopCh = nil
	s.mu.Unlock()
	if ch != nil {
		close(ch)
		s.wg.Wait()
	}
	if s.wallet != nil {
		s.wallet.Lock()
	}
	s.log("dogevm: stopped")
}

func (s *Service) log(line string) {
	if s.host != nil {
		s.host.Log(line)
	}
}

func (s *Service) Client() *metalapi.Client {
	return metalapi.New(s.store.Get().APIBaseURL)
}

func (s *Service) Config() Config { return s.store.Get() }

func (s *Service) SetConfig(patch map[string]interface{}) (Config, error) {
	cfg := s.store.Get()
	if v, ok := patch["api_base_url"].(string); ok {
		cfg.APIBaseURL = strings.TrimSpace(v)
	}
	if v, ok := asInt(patch["poll_seconds"]); ok {
		cfg.PollSeconds = v
	}
	if v, ok := patch["metrics_enabled"].(bool); ok {
		cfg.MetricsEnabled = v
	}
	if err := s.store.Set(cfg); err != nil {
		return cfg, err
	}
	return s.store.Get(), nil
}

func (s *Service) ensureInfo(ctx context.Context) (*metalapi.Info, error) {
	s.mu.Lock()
	cached := s.info
	s.mu.Unlock()
	if cached != nil && cached.ChainID != "" {
		return cached, nil
	}
	info, err := s.Client().Info(ctx)
	if err != nil {
		return nil, err
	}
	if info.ChainID != "" && info.ChainID != vmwallet.ExpectedChainID {
		return nil, fmt.Errorf("unexpected chainID %q (want %s)", info.ChainID, vmwallet.ExpectedChainID)
	}
	if info.DogecoinVMNetwork != "" && info.DogecoinVMNetwork != vmwallet.ExpectedDogecoinVMNet {
		return nil, fmt.Errorf("unexpected dogecoinvmNetwork %q", info.DogecoinVMNetwork)
	}
	s.mu.Lock()
	s.info = info
	s.mu.Unlock()
	return info, nil
}

func (s *Service) refreshStatus(ctx context.Context) (*metalapi.Status, error) {
	st, err := s.Client().Status(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.lastStat = st
	s.mu.Unlock()
	return st, nil
}

// Status probes metaldoge /api/status (and caches info).
func (s *Service) Status(ctx context.Context) (*metalapi.Status, error) {
	_, _ = s.ensureInfo(ctx)
	return s.refreshStatus(ctx)
}

func (s *Service) pollLoop(stop <-chan struct{}) {
	defer s.wg.Done()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	_, _ = s.ensureInfo(ctx)
	_, _ = s.refreshStatus(ctx)
	cancel()
	for {
		cfg := s.store.Get()
		sec := cfg.PollSeconds
		if sec < 5 {
			sec = 5
		}
		t := time.NewTimer(time.Duration(sec) * time.Second)
		select {
		case <-stop:
			t.Stop()
			return
		case <-t.C:
		}
		if !cfg.MetricsEnabled {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		_, err := s.refreshStatus(ctx)
		cancel()
		if err != nil {
			s.log("dogevm: status " + err.Error())
		}
	}
}

func (s *Service) Snapshot() map[string]interface{} {
	cfg := s.store.Get()
	addr, created, exists, unlocked, _ := s.wallet.PublicInfo()
	s.mu.Lock()
	info := s.info
	st := s.lastStat
	s.mu.Unlock()
	out := map[string]interface{}{
		"extension":         ExtensionID,
		"config":            cfg,
		"api_base":          cfg.APIBaseURL,
		"docs":              "https://metaldoge.com/developers",
		"homepage":          "https://metaldoge.com",
		"not_dogecoin_l1":   true,
		"dogecoinvm":        true,
		"expected_chain_id": vmwallet.ExpectedChainID,
		"wallet_exists":     exists,
		"wallet_unlocked":   unlocked,
		"wallet_address":    addr,
		"wallet_created":    created,
		"dip21_schemes":     []string{SchemeDogecoin, SchemeDogecoinVM},
		"http_api_base":     HTTPAPIBase + "/v1",
		"recorded_unix":     time.Now().Unix(),
	}
	if info != nil {
		out["info"] = info
	}
	if st != nil {
		out["status"] = st
		out["vm_height"] = st.DogecoinVMHeight
		out["doge_height"] = st.DogecoinHeight
		out["finality_ms"] = st.Finality.MedianMs
	}
	s.attachLiveViews(out, addr)
	out["ui"] = BuildUI(out)
	return out
}

func (s *Service) attachLiveViews(out map[string]interface{}, addr string) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if addr != "" {
		if vm, err := s.Client().Address(ctx, addr); err == nil && vm != nil {
			out["vm_confirmed"] = vm.Confirmed
			out["vm_pending"] = vm.Pending
			out["vm_history"] = historyRows(vm.History, "DogecoinVM")
		}
		if doge, err := s.Client().DogeAddress(ctx, addr); err == nil && doge != nil {
			out["doge_confirmed"] = doge.Confirmed
			out["doge_pending"] = doge.Pending
			out["doge_history"] = historyRows(doge.History, "Dogecoin")
		}
	}
	if act, err := s.Client().Activity(ctx); err == nil {
		out["bridge_rows"] = bridgeRows(act)
	}
}

func historyRows(items []metalapi.HistoryItem, chainName string) []map[string]interface{} {
	rows := make([]map[string]interface{}, 0, len(items))
	for _, it := range items {
		dir := "In"
		if strings.HasPrefix(strings.TrimSpace(it.Net), "-") {
			dir = "Out"
		}
		when := ""
		if it.Time > 0 {
			when = time.Unix(it.Time, 0).UTC().Format("2006-01-02 15:04 UTC")
		}
		rows = append(rows, map[string]interface{}{
			"chain":         chainName,
			"direction":     dir,
			"when":          when,
			"txid":          it.TxID,
			"confirmations": it.Confirmations,
			"net":           it.Net,
		})
	}
	return rows
}

func bridgeRows(items []metalapi.ActivityItem) []map[string]interface{} {
	rows := make([]map[string]interface{}, 0, len(items))
	for _, it := range items {
		when := ""
		if it.Time > 0 {
			when = time.Unix(it.Time, 0).UTC().Format("2006-01-02 15:04 UTC")
		}
		rows = append(rows, map[string]interface{}{
			"type":       it.Type,
			"status":     it.Status,
			"when":       when,
			"amount":     it.Amount,
			"to":         it.To,
			"dogecoinvm": it.DogecoinVMTxID,
			"dogecoin":   it.DogecoinTxID,
		})
	}
	return rows
}

const linkedAddressBookLabel = "DogeVM (DogecoinVM) (dogego.dogevm)"

// LinkFromDogeGo asks DogeGo to unlock the node wallet, create one new address,
// label it in the address book, and import only that key into this extension.
// The WIF is not returned to the dashboard.
func (s *Service) LinkFromDogeGo(passphrase string) (map[string]interface{}, error) {
	passphrase = strings.TrimSpace(passphrase)
	if passphrase == "" {
		return nil, fmt.Errorf("DogeGo wallet passphrase required")
	}
	if s.host == nil {
		return nil, fmt.Errorf("host wallet unavailable")
	}
	if s.wallet.Exists() {
		return nil, fmt.Errorf("DogecoinVM wallet already exists. It keeps the address that was created for it")
	}
	addr, wif, err := s.host.ProvisionNewAddress(passphrase, linkedAddressBookLabel)
	if err != nil {
		return nil, err
	}
	sess, err := s.wallet.ImportWIF(strings.TrimSpace(wif), passphrase)
	wif = ""
	if err != nil {
		return nil, err
	}
	cfg := s.store.Get()
	cfg.LinkedAddress = sess.Address
	_ = s.store.Set(cfg)
	if sess.Address != "" && sess.Address != addr {
		addr = sess.Address
	}
	return map[string]interface{}{
		"summary": "Created " + addr + " in the DogeGo address book as \"" + linkedAddressBookLabel + "\". Only this new key is stored in DogecoinVM. The private key is not shown here.",
		"address": addr,
		"label":   linkedAddressBookLabel,
		"linked":  true,
	}, nil
}

// DogeGoAddresses lists L1 addresses from the host wallet (for matching a shared D address).
// Extensions cannot dumpprivkey; import the same WIF into this extension to share identity.
func (s *Service) DogeGoAddresses() (map[string]interface{}, error) {
	if s.host == nil {
		return nil, fmt.Errorf("host wallet_rpc unavailable")
	}
	raw, err := s.host.CallWalletRPC("listaddressgroupings", nil)
	if err != nil {
		return nil, err
	}
	return map[string]interface{}{
		"groupings": raw,
		"summary":   "Address book only. DogecoinVM does not export existing keys. Use Link from DogeGo to create one new address.",
		"note":      "Existing wallet keys stay in DogeGo. Link from DogeGo creates one new address, labels it for this extension, and stores only that key here.",
	}, nil
}

func (s *Service) CreateWallet(passphrase string) (map[string]interface{}, error) {
	passphrase = strings.TrimSpace(passphrase)
	if passphrase == "" {
		return nil, fmt.Errorf("passphrase required")
	}
	sess, err := s.wallet.Create(passphrase)
	if err != nil {
		return nil, err
	}
	cfg := s.store.Get()
	cfg.LinkedAddress = sess.Address
	_ = s.store.Set(cfg)
	return map[string]interface{}{
		"address":  sess.Address,
		"created":  true,
		"uri_recv": mustURI(SchemeDogecoinVM, sess.Address, "", "", ""),
	}, nil
}

func (s *Service) ImportWIF(wif, passphrase string) (map[string]interface{}, error) {
	passphrase = strings.TrimSpace(passphrase)
	if passphrase == "" {
		return nil, fmt.Errorf("passphrase required")
	}
	if s.wallet.Exists() {
		return nil, fmt.Errorf("wallet already exists. Remove it first if you intend to replace it")
	}
	sess, err := s.wallet.ImportWIF(strings.TrimSpace(wif), passphrase)
	if err != nil {
		return nil, err
	}
	cfg := s.store.Get()
	cfg.LinkedAddress = sess.Address
	_ = s.store.Set(cfg)
	return map[string]interface{}{
		"address":  sess.Address,
		"imported": true,
		"uri_recv": mustURI(SchemeDogecoinVM, sess.Address, "", "", ""),
	}, nil
}

func (s *Service) Unlock(passphrase string) (map[string]interface{}, error) {
	sess, err := s.wallet.Unlock(passphrase)
	if err != nil {
		return nil, err
	}
	return map[string]interface{}{
		"summary":  "DogecoinVM session unlocked for " + sess.Address + ".",
		"address":  sess.Address,
		"unlocked": true,
	}, nil
}

func (s *Service) Lock() map[string]interface{} {
	s.wallet.Lock()
	return map[string]interface{}{"summary": "DogecoinVM session locked.", "unlocked": false}
}

func (s *Service) Balances(ctx context.Context) (map[string]interface{}, error) {
	addr, _, exists, unlocked, err := s.wallet.PublicInfo()
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("no DogecoinVM wallet. Use link from DogeGo first")
	}
	if !unlocked {
		return nil, fmt.Errorf("wallet locked. Unlock first")
	}
	c := s.Client()
	_ = c.DogeWatch(ctx, addr)
	vmView, err := c.Address(ctx, addr)
	if err != nil {
		return nil, err
	}
	dogeView, err := c.DogeAddress(ctx, addr)
	if err != nil {
		return nil, err
	}
	vmSpend, _ := dogetx.SpendableKoinu(vmView.UTXOs, 1)
	dogeSpend, _ := dogetx.SpendableKoinu(dogeView.UTXOs, 1)
	return map[string]interface{}{
		"summary": "DogecoinVM " + dogetx.FormatDOGE(vmSpend) + " DOGE spendable. Dogecoin " + dogetx.FormatDOGE(dogeSpend) + " DOGE spendable. Address " + addr + ".",
		"address": addr,
		"chains": map[string]interface{}{
			"dogecoinvm": map[string]interface{}{
				"confirmed": vmView.Confirmed,
				"pending":   vmView.Pending,
				"spendable": dogetx.FormatDOGE(vmSpend),
			},
			"dogecoin": map[string]interface{}{
				"confirmed": dogeView.Confirmed,
				"pending":   dogeView.Pending,
				"spendable": dogetx.FormatDOGE(dogeSpend),
			},
		},
		"recv_uri_vm":   mustURI(SchemeDogecoinVM, addr, "", "", ""),
		"recv_uri_doge": mustURI(SchemeDogecoin, addr, "", "", ""),
	}, nil
}

func (s *Service) DepositAddress(ctx context.Context) (map[string]interface{}, error) {
	sess, err := s.wallet.Session()
	if err != nil {
		return nil, err
	}
	info, err := s.ensureInfo(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := s.Client().DepositAddress(ctx, sess.Address)
	if err != nil {
		return nil, err
	}
	if err := bridge.VerifyDepositAddress(info, sess.Address, resp.DepositAddress, resp.RedeemScript); err != nil {
		return nil, err
	}
	return map[string]interface{}{
		"depositAddress": resp.DepositAddress,
		"creditTo":       resp.CreditTo,
		"verified":       true,
		"chain":          "dogecoin",
		"deposit_uri":    mustURI(SchemeDogecoin, resp.DepositAddress, "", "", ""),
		"summary":        "Send Dogecoin only to " + resp.DepositAddress + ". That credits " + resp.CreditTo + " on DogecoinVM after confirmations.",
		"education": []string{
			"Send DOGE on Dogecoin mainnet (via DogeGo) to this deposit address only.",
			"After enough Dogecoin confirmations, DogecoinVM is credited minus vmFee.",
			"DOGE sent to your normal D address stays on Dogecoin. It does not bridge.",
		},
		"limits": map[string]string{
			"minDeposit": info.MinDeposit,
			"maxDeposit": info.MaxDeposit,
			"vmFee":      info.VMFee,
		},
	}, nil
}

// Deposit pays the verified P2SH via DogeGo wallet_rpc sendtoaddress (L1).
func (s *Service) Deposit(ctx context.Context, amountDOGE string, preview bool) (map[string]interface{}, error) {
	dep, err := s.DepositAddress(ctx)
	if err != nil {
		return nil, err
	}
	depositAddr, _ := dep["depositAddress"].(string)
	amount, err := dogetx.ParseDOGE(amountDOGE)
	if err != nil {
		return nil, err
	}
	info, err := s.ensureInfo(ctx)
	if err != nil {
		return nil, err
	}
	if minDep, err := dogetx.ParseDOGE(info.MinDeposit); err == nil && amount < minDep {
		return nil, fmt.Errorf("amount below minDeposit (%s DOGE)", info.MinDeposit)
	}
	amtStr := dogetx.FormatDOGE(amount)
	if preview {
		return map[string]interface{}{
			"preview":        true,
			"depositAddress": depositAddr,
			"amount":         amtStr,
			"creditTo":       dep["creditTo"],
			"note":           "Would call DogeGo sendtoaddress when preview=false (wallet must be unlocked).",
		}, nil
	}
	if s.host == nil {
		return nil, fmt.Errorf("host wallet_rpc unavailable")
	}
	f, err := strconv.ParseFloat(amtStr, 64)
	if err != nil {
		return nil, err
	}
	addrJSON, _ := json.Marshal(depositAddr)
	amtJSON, _ := json.Marshal(f)
	txidRaw, err := s.host.CallWalletRPC("sendtoaddress", []json.RawMessage{addrJSON, amtJSON})
	if err != nil {
		return nil, fmt.Errorf("sendtoaddress (unlock DogeGo wallet first): %w", err)
	}
	txid := fmt.Sprint(txidRaw)
	return map[string]interface{}{
		"summary":        "Sent " + amtStr + " DOGE from DogeGo. Dogecoin transaction " + txid + ". DogecoinVM will credit this address after confirmations.",
		"txid":           txid,
		"depositAddress": depositAddr,
		"creditTo":       dep["creditTo"],
		"amount":         amtStr,
	}, nil
}

func (s *Service) VMSend(ctx context.Context, to, amountDOGE string, preview bool) (map[string]interface{}, error) {
	return s.signAndBroadcast(ctx, "dogecoinvm", to, amountDOGE, nil, preview, nil)
}

func (s *Service) Withdraw(ctx context.Context, to, amountDOGE string, preview bool) (map[string]interface{}, error) {
	sess, err := s.wallet.Session()
	if err != nil {
		return nil, err
	}
	to = strings.TrimSpace(to)
	if to == "" {
		to = sess.Address
	}
	info, err := s.ensureInfo(ctx)
	if err != nil {
		return nil, err
	}
	amount, err := dogetx.ParseDOGE(amountDOGE)
	if err != nil {
		return nil, err
	}
	if minOut, err := dogetx.ParseDOGE(info.MinPegOut); err == nil && amount < minOut {
		return nil, fmt.Errorf("amount below minPegOut (%s DOGE)", info.MinPegOut)
	}
	tag, err := bridge.DVMOTag(to)
	if err != nil {
		return nil, err
	}
	opRet, err := bridge.OPReturnScript(tag)
	if err != nil {
		return nil, err
	}
	extra := &wire.TxOut{Value: 0, PkScript: opRet}
	notes := []string{
		"Bridge withdraw: pays reserve on DogecoinVM with DVMO payout tag.",
		"L1 credit is amount minus dogeFee (" + info.DogeFee + " DOGE).",
	}
	out, err := s.signAndBroadcast(ctx, "dogecoinvm", info.ReserveAddress, amountDOGE, extra, preview, notes)
	if err != nil {
		return nil, err
	}
	out["peg_out_to"] = to
	out["doge_fee"] = info.DogeFee
	if preview {
		out["summary"] = "Preview only. Withdraw of " + amountDOGE + " DOGE would pay " + to + " on Dogecoin, minus the bridge fee (" + info.DogeFee + " DOGE)."
	} else if txid, _ := out["txid"].(string); txid != "" {
		out["summary"] = "Withdraw started. DogecoinVM transaction " + txid + ". Dogecoin will pay " + to + " after the bridge confirms, minus " + info.DogeFee + " DOGE."
	}
	return out, nil
}

func (s *Service) signAndBroadcast(ctx context.Context, chain, to, amountDOGE string, extra *wire.TxOut, preview bool, notes []string) (map[string]interface{}, error) {
	sess, err := s.wallet.Session()
	if err != nil {
		return nil, err
	}
	amount, err := dogetx.ParseDOGE(amountDOGE)
	if err != nil {
		return nil, err
	}
	if _, err := s.ensureInfo(ctx); err != nil {
		return nil, err
	}
	c := s.Client()
	var view *metalapi.AddressView
	if chain == "dogecoinvm" {
		view, err = c.Address(ctx, sess.Address)
	} else {
		_ = c.DogeWatch(ctx, sess.Address)
		view, err = c.DogeAddress(ctx, sess.Address)
	}
	if err != nil {
		return nil, err
	}
	utxos, err := dogetx.UTXOsFromView(view)
	if err != nil {
		return nil, err
	}
	utxos, err = dogetx.EnrichVerified(func(txid string) (string, error) {
		return c.RawTx(ctx, chain, txid)
	}, utxos)
	if err != nil {
		return nil, err
	}
	if notes == nil {
		notes = []string{"Signed locally in dogego.dogevm. Keys never leave this machine."}
	}
	built, err := dogetx.BuildPayment(sess.PrivateKey, sess.Address, utxos, to, amount, extra, notes, chain)
	if err != nil {
		return nil, err
	}
	if preview {
		return map[string]interface{}{
			"summary": "Preview only. Nothing was sent. " + amountDOGE + " DOGE on " + chain + " would go to " + to + ".",
			"preview": built.Preview,
			"txid":    built.TxID,
		}, nil
	}
	txid, err := c.Broadcast(ctx, chain, built.Hex)
	if err != nil {
		return nil, err
	}
	return map[string]interface{}{
		"summary": "Sent " + amountDOGE + " DOGE on " + chain + ". Transaction " + txid + ".",
		"txid":    txid,
		"preview": built.Preview,
		"chain":   chain,
	}, nil
}

func (s *Service) Confirm(ctx context.Context, flow, chain, txid string) (map[string]interface{}, error) {
	flow = strings.ToLower(strings.TrimSpace(flow))
	txid = strings.TrimSpace(txid)
	c := s.Client()
	switch flow {
	case "deposit":
		addr, _, _, unlocked, _ := s.wallet.PublicInfo()
		if !unlocked {
			return nil, fmt.Errorf("wallet locked")
		}
		list, err := c.Deposits(ctx, addr)
		if err != nil {
			return nil, err
		}
		for _, d := range list {
			if d.TxID == txid {
				return map[string]interface{}{
					"flow": "deposit", "txid": txid, "deposit": d,
					"confirmed": d.Confirmations >= d.Required,
					"available": d.Status == "credited" || d.CreditTxID != "",
				}, nil
			}
		}
		return map[string]interface{}{"flow": "deposit", "txid": txid, "confirmed": false, "available": false}, nil
	case "withdraw":
		po, err := c.PegOut(ctx, txid)
		if err != nil {
			return nil, err
		}
		return map[string]interface{}{
			"flow": "withdraw", "txid": txid, "pegout": po,
			"confirmed": po.Status == "paid" || po.PaymentTxID != "",
			"available": po.Status == "paid",
		}, nil
	default:
		chain = strings.ToLower(strings.TrimSpace(chain))
		if chain == "" {
			chain = "dogecoinvm"
		}
		var tv *metalapi.TxView
		var err error
		if chain == "dogecoin" {
			tv, err = c.DogeTx(ctx, txid)
		} else {
			tv, err = c.Tx(ctx, txid)
		}
		if err != nil {
			return nil, err
		}
		return map[string]interface{}{
			"flow": "send", "chain": chain, "txid": txid, "tx": tv,
			"confirmed": tv.Confirmations >= 1,
			"available": tv.Confirmations >= 1,
		}, nil
	}
}

func mustURI(scheme, addr, amount, label, message string) string {
	u, err := MakePaymentURI(scheme, addr, amount, label, message)
	if err != nil {
		return scheme + ":" + addr
	}
	return u
}

func asInt(v interface{}) (int, bool) {
	switch t := v.(type) {
	case float64:
		return int(t), true
	case int:
		return t, true
	case int64:
		return int(t), true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(t))
		return n, err == nil
	default:
		return 0, false
	}
}

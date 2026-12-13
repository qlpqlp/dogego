// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

// dogevm-ext connects DogeGo to DogecoinVM (Metalicus) via metaldoge.com.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"dogego/extensions/catalog/dogevm"
)

const maxLineBytes = 4 << 20

type rpcReq struct {
	ID       uint64          `json:"id"`
	HostCall uint64          `json:"host_call"`
	HostResp uint64          `json:"host_resp"`
	Method   string          `json:"method"`
	Params   json.RawMessage `json:"params"`
}

var (
	svc      *dogevm.Service
	host     *remoteHost
	rpcCh    = make(chan rpcReq, 8)
	hostWait sync.Map
)

func main() {
	go readStdinLoop()
	for req := range rpcCh {
		handle(req)
	}
}

func readStdinLoop() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), maxLineBytes)
	for sc.Scan() {
		line := []byte(strings.TrimSpace(sc.Text()))
		if len(line) == 0 {
			continue
		}
		var req rpcReq
		if err := json.Unmarshal(line, &req); err != nil {
			writeErr(0, "bad json")
			continue
		}
		if req.HostResp != 0 {
			if ch, ok := hostWait.Load(req.HostResp); ok {
				if c, ok := ch.(chan []byte); ok {
					c <- append([]byte(nil), line...)
				}
			}
			continue
		}
		if req.HostCall != 0 {
			continue
		}
		rpcCh <- req
	}
	close(rpcCh)
}

func handle(req rpcReq) {
	switch req.Method {
	case "dogego_on_enable":
		dataDir := strings.TrimSpace(os.Getenv("DOGEGO_DATA_DIR"))
		if meta := firstObject(req.Params); meta != nil {
			if d, ok := meta["data_dir"].(string); ok && d != "" {
				dataDir = d
			}
		}
		host = newRemoteHost(dataDir)
		var err error
		svc, err = dogevm.NewService(dataDir, host)
		if err != nil {
			writeErr(req.ID, err.Error())
			return
		}
		svc.Start()
		writeOK(req.ID, map[string]string{"status": "ready"})
	case "dogego_on_disable":
		if svc != nil {
			svc.Stop()
			svc = nil
		}
		writeOK(req.ID, map[string]string{"status": "bye"})
	case "info", "ui_status":
		needSvc(req, func() { writeOK(req.ID, svc.Snapshot()) })
	case "status":
		needSvc(req, func() {
			st, err := svc.Status(context.Background())
			if err != nil {
				writeErr(req.ID, err.Error())
				return
			}
			writeOK(req.ID, st)
		})
	case "getconfig":
		needSvc(req, func() { writeOK(req.ID, svc.Config()) })
	case "setconfig":
		needSvc(req, func() {
			cfg, err := svc.SetConfig(paramObject(req.Params))
			if err != nil {
				writeErr(req.ID, err.Error())
				return
			}
			on := "off"
			if cfg.MetricsEnabled {
				on = "on"
			}
			writeOK(req.ID, map[string]interface{}{
				"summary": "Saved. API " + cfg.APIBaseURL + ". Dashboard refresh every " + fmt.Sprintf("%d", cfg.PollSeconds) + "s (" + on + ").",
				"config":  cfg,
			})
		})
	case "linkfromdogego":
		needSvc(req, func() {
			out, err := svc.LinkFromDogeGo(strField(paramObject(req.Params), "passphrase"))
			if err != nil {
				writeErr(req.ID, err.Error())
				return
			}
			writeOK(req.ID, out)
		})
	case "createwallet":
		needSvc(req, func() {
			p := paramObject(req.Params)
			out, err := svc.CreateWallet(strField(p, "passphrase"))
			if err != nil {
				writeErr(req.ID, err.Error())
				return
			}
			writeOK(req.ID, out)
		})
	case "importwif":
		needSvc(req, func() {
			p := paramObject(req.Params)
			out, err := svc.ImportWIF(strField(p, "wif"), strField(p, "passphrase"))
			if err != nil {
				writeErr(req.ID, err.Error())
				return
			}
			writeOK(req.ID, out)
		})
	case "unlock":
		needSvc(req, func() {
			out, err := svc.Unlock(strField(paramObject(req.Params), "passphrase"))
			if err != nil {
				writeErr(req.ID, err.Error())
				return
			}
			writeOK(req.ID, out)
		})
	case "lock":
		needSvc(req, func() { writeOK(req.ID, svc.Lock()) })
	case "balances":
		needSvc(req, func() {
			out, err := svc.Balances(context.Background())
			if err != nil {
				writeErr(req.ID, err.Error())
				return
			}
			writeOK(req.ID, out)
		})
	case "dogegoaddresses":
		needSvc(req, func() {
			out, err := svc.DogeGoAddresses()
			if err != nil {
				writeErr(req.ID, err.Error())
				return
			}
			writeOK(req.ID, out)
		})
	case "depositaddress":
		needSvc(req, func() {
			out, err := svc.DepositAddress(context.Background())
			if err != nil {
				writeErr(req.ID, err.Error())
				return
			}
			writeOK(req.ID, out)
		})
	case "deposit":
		needSvc(req, func() {
			p := paramObject(req.Params)
			preview, _ := p["preview"].(bool)
			out, err := svc.Deposit(context.Background(), strField(p, "amount"), preview)
			if err != nil {
				writeErr(req.ID, err.Error())
				return
			}
			writeOK(req.ID, out)
		})
	case "withdraw":
		needSvc(req, func() {
			p := paramObject(req.Params)
			preview, _ := p["preview"].(bool)
			out, err := svc.Withdraw(context.Background(), strField(p, "to"), strField(p, "amount"), preview)
			if err != nil {
				writeErr(req.ID, err.Error())
				return
			}
			writeOK(req.ID, out)
		})
	case "vmsend":
		needSvc(req, func() {
			p := paramObject(req.Params)
			preview, _ := p["preview"].(bool)
			out, err := svc.VMSend(context.Background(), strField(p, "to"), strField(p, "amount"), preview)
			if err != nil {
				writeErr(req.ID, err.Error())
				return
			}
			writeOK(req.ID, out)
		})
	case "confirm":
		needSvc(req, func() {
			p := paramObject(req.Params)
			out, err := svc.Confirm(context.Background(), strField(p, "flow"), strField(p, "chain"), strField(p, "txid"))
			if err != nil {
				writeErr(req.ID, err.Error())
				return
			}
			writeOK(req.ID, out)
		})
	case "makepaymenturi":
		needSvc(req, func() {
			p := paramObject(req.Params)
			scheme := strField(p, "scheme")
			if scheme == "" {
				scheme = dogevm.SchemeDogecoinVM
			}
			uri, err := dogevm.MakePaymentURI(scheme, strField(p, "address"), strField(p, "amount"), strField(p, "label"), strField(p, "message"))
			if err != nil {
				writeErr(req.ID, err.Error())
				return
			}
			writeOK(req.ID, map[string]interface{}{"summary": uri, "uri": uri, "scheme": scheme})
		})
	case "parsepaymenturi":
		needSvc(req, func() {
			got, err := dogevm.ParsePaymentURI(strField(paramObject(req.Params), "uri"))
			if err != nil {
				writeErr(req.ID, err.Error())
				return
			}
			writeOK(req.ID, got)
		})
	case "httphandle":
		needSvc(req, func() {
			var params []json.RawMessage
			if len(req.Params) > 0 {
				if err := json.Unmarshal(req.Params, &params); err != nil {
					params = []json.RawMessage{req.Params}
				}
			}
			out, err := svc.HandleHTTP(params)
			if err != nil {
				writeErr(req.ID, err.Error())
				return
			}
			writeOK(req.ID, out)
		})
	default:
		writeErr(req.ID, "unknown method "+req.Method)
	}
}

func needSvc(req rpcReq, fn func()) {
	if svc == nil {
		writeErr(req.ID, "extension not enabled")
		return
	}
	fn()
}

func writeOK(id uint64, result interface{}) {
	raw, _ := json.Marshal(map[string]interface{}{"id": id, "result": result})
	fmt.Println(string(raw))
}

func writeErr(id uint64, msg string) {
	raw, _ := json.Marshal(map[string]interface{}{"id": id, "error": msg})
	fmt.Println(string(raw))
}

type remoteHost struct {
	dataDir  string
	nextHost atomic.Uint64
}

func newRemoteHost(dataDir string) *remoteHost {
	return &remoteHost{dataDir: strings.TrimSpace(dataDir)}
}

func (h *remoteHost) Log(line string) {
	_, _ = h.hostCall("log", line)
}

func (h *remoteHost) ProvisionNewAddress(passphrase, label string) (string, string, error) {
	out, err := h.hostCall("provision_new_address", passphrase, label)
	if err != nil {
		return "", "", err
	}
	m, _ := out.(map[string]interface{})
	if m == nil {
		return "", "", fmt.Errorf("provision returned no address")
	}
	addr, _ := m["address"].(string)
	wif, _ := m["wif"].(string)
	if strings.TrimSpace(addr) == "" || strings.TrimSpace(wif) == "" {
		return "", "", fmt.Errorf("provision returned no address")
	}
	return addr, wif, nil
}

func (h *remoteHost) CallWalletRPC(method string, params []json.RawMessage) (interface{}, error) {
	args := []interface{}{method}
	for _, p := range params {
		var v interface{}
		if json.Unmarshal(p, &v) == nil {
			args = append(args, v)
		} else {
			args = append(args, json.RawMessage(p))
		}
	}
	return h.hostCall("wallet_call", args...)
}

func (h *remoteHost) hostCall(method string, params ...interface{}) (interface{}, error) {
	id := h.nextHost.Add(1)
	ch := make(chan []byte, 1)
	hostWait.Store(id, ch)
	defer hostWait.Delete(id)
	req := map[string]interface{}{"host_call": id, "method": method, "params": params}
	raw, _ := json.Marshal(req)
	fmt.Println(string(raw))
	line := <-ch
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  string          `json:"error"`
	}
	if err := json.Unmarshal(line, &resp); err != nil {
		return nil, err
	}
	if resp.Error != "" {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	if len(resp.Result) == 0 {
		return nil, nil
	}
	var out interface{}
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		return string(resp.Result), nil
	}
	return out, nil
}

func firstObject(params json.RawMessage) map[string]interface{} {
	if len(params) == 0 {
		return nil
	}
	var m map[string]interface{}
	if json.Unmarshal(params, &m) == nil {
		return m
	}
	var arr []json.RawMessage
	if json.Unmarshal(params, &arr) == nil && len(arr) > 0 {
		_ = json.Unmarshal(arr[0], &m)
		return m
	}
	return nil
}

func paramObject(params json.RawMessage) map[string]interface{} {
	if m := firstObject(params); m != nil {
		return m
	}
	return map[string]interface{}{}
}

func strField(m map[string]interface{}, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

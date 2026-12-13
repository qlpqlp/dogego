// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"dogego/chain"
	"dogego/netfw"
	"dogego/netfw/cgnat"
)

type setupPreflightRequest struct {
	Network         string `json:"network"`
	NodeMode        string `json:"node_mode"`
	P2PConnectivity string `json:"p2p_connectivity"`
	Port            int    `json:"port"`
	DGRRelayPort    int    `json:"dgr_relay_port"`
	Firewall        string `json:"firewall"`
	UPnP            string `json:"upnp"`
	WebUI           string `json:"webui"`
	RPC             string `json:"rpc"`
	SetupOrigin     string `json:"setup_origin"`
}

type setupPreflightCheck struct {
	ID       string   `json:"id"`
	Status   string   `json:"status"` // ok | warn | err
	Title    string   `json:"title"`
	Message  string   `json:"message"`
	Fix      string   `json:"fix,omitempty"`
	Commands []string `json:"commands,omitempty"`
	// Steps is a numbered how-to for the operator (router port forward); rendered
	// as a list, unlike Commands which are shell lines to copy.
	Steps []string `json:"steps,omitempty"`
}

type setupPreflightResponse struct {
	OK          bool                  `json:"ok"`
	LikelyCGNAT bool                  `json:"likely_cgnat"`
	Checks      []setupPreflightCheck `json:"checks"`
}

func registerSetupPreflight(mux *http.ServeMux) {
	mux.HandleFunc("/api/setup/preflight", handleSetupPreflight)
}

func handleSetupPreflight(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req setupPreflightRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	resp := buildSetupPreflight(r.Context(), req)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(resp)
}

func buildSetupPreflight(ctx context.Context, req setupPreflightRequest) setupPreflightResponse {
	var checks []setupPreflightCheck
	p2pPort := p2pPortForSetupNetwork(req.Network)
	if req.Port > 0 && req.Port <= 65535 {
		p2pPort = req.Port
	}
	inbound := p2pInboundForConnectivity(req.P2PConnectivity)
	fwMode := netfw.ParseMode(req.Firewall)

	checks = append(checks, portBindCheck("webui", req.WebUI, "Web dashboard", req.SetupOrigin))
	if strings.TrimSpace(req.RPC) != "" {
		checks = append(checks, portBindCheck("rpc", req.RPC, "JSON-RPC", ""))
	}
	checks = append(checks, p2pPortConflictCheck(p2pPort, req.WebUI))
	if req.DGRRelayPort > 0 && req.DGRRelayPort <= 65535 && req.DGRRelayPort != 24433 {
		checks = append(checks, setupPreflightCheck{
			ID: "dgr_port", Status: "ok", Title: "DGR QUIC port " + strconv.Itoa(req.DGRRelayPort),
			Message: "Custom DogeGo relay UDP port " + strconv.Itoa(req.DGRRelayPort) + ". Forward this UDP port on the router if you run an inbound relay (operator).",
		})
	}

	if fwMode != netfw.ModeNever {
		checks = append(checks, firewallPreflightCheck(p2pPort, inbound, fwMode))
	} else {
		checks = append(checks, setupPreflightCheck{
			ID:      "firewall",
			Status:  "warn",
			Title:   "OS firewall",
			Message: "Firewall rules are disabled in config (never). Peers may be blocked by Windows/macOS/Linux unless you manage rules yourself.",
			Fix:     "Set firewall to auto or always in the next step, or add manual allow rules for DogeGo and P2P port " + strconv.Itoa(p2pPort) + ".",
		})
	}

	probe := cgnat.Probe(ctx, req.P2PConnectivity, req.UPnP, p2pPort)
	likely := probe.Likely
	checks = append(checks, inboundReachabilityCheck(probe, req.P2PConnectivity, p2pPort, inbound, lanIPv4()))
	checks = append(checks, dgrWizardPreflightCheck(req.P2PConnectivity, likely))

	ok := true
	for _, c := range checks {
		if c.Status == "err" {
			ok = false
			break
		}
	}
	return setupPreflightResponse{OK: ok, LikelyCGNAT: likely, Checks: checks}
}

func p2pPortForSetupNetwork(network string) int {
	net, err := chain.ParseNetwork(strings.TrimSpace(network))
	if err != nil {
		return 22556
	}
	p, err := chain.ParamsFor(net)
	if err != nil {
		return 22556
	}
	return p.Port
}

func p2pInboundForConnectivity(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "cgnat":
		return false
	case "classic":
		return true
	default:
		return true
	}
}

func splitHostPort(addr string, defaultPort int) (host string, port int) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "127.0.0.1", defaultPort
	}
	if strings.HasPrefix(addr, ":") {
		if p, err := strconv.Atoi(strings.TrimPrefix(addr, ":")); err == nil && p > 0 {
			return "", p
		}
		return "", defaultPort
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		if p, e := strconv.Atoi(addr); e == nil && p > 0 {
			return "127.0.0.1", p
		}
		return "127.0.0.1", defaultPort
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p <= 0 {
		p = defaultPort
	}
	return host, p
}

func portBindCheck(id, addr, label, setupOrigin string) setupPreflightCheck {
	host, port := splitHostPort(addr, 0)
	if port <= 0 {
		return setupPreflightCheck{
			ID: id, Status: "warn", Title: label,
			Message: "No listen port configured.",
		}
	}
	if portMatchesSetupOrigin(port, setupOrigin) {
		return setupPreflightCheck{
			ID: id, Status: "ok", Title: label,
			Message: "This setup wizard is already open on port " + strconv.Itoa(port) + " - the dashboard will use the same port when the node starts.",
		}
	}
	if dogegoDashboardReachable(host, port) {
		return setupPreflightCheck{
			ID: id, Status: "ok", Title: label,
			Message: "DogeGo dashboard is already running on port " + strconv.Itoa(port) + ".",
		}
	}
	ln, err := net.Listen("tcp", bindProbeAddr(host, port))
	if err != nil {
		msg := err.Error()
		fix := "Choose a different port or stop the program already using " + strconv.Itoa(port) + "."
		status := "warn"
		if strings.Contains(strings.ToLower(msg), "permission") {
			status = "err"
			fix = "Binding to ports below 1024 may need administrator rights. Use a port of 1024 or higher (e.g. 2013 for web UI)."
		}
		return setupPreflightCheck{
			ID: id, Status: status, Title: label + " port " + strconv.Itoa(port),
			Message: label + " cannot bind to " + net.JoinHostPort(host, strconv.Itoa(port)) + ": " + msg,
			Fix:     fix,
		}
	}
	_ = ln.Close()
	return setupPreflightCheck{
		ID: id, Status: "ok", Title: label,
		Message: "Port " + strconv.Itoa(port) + " is free on this machine.",
	}
}

func p2pPortConflictCheck(p2pPort int, webUI string) setupPreflightCheck {
	host, webPort := splitHostPort(webUI, 2013)
	if dogegoDashboardReachable(host, webPort) {
		return setupPreflightCheck{
			ID: "p2p_port", Status: "ok",
			Title:   "P2P port " + strconv.Itoa(p2pPort),
			Message: "DogeGo is already running - P2P port " + strconv.Itoa(p2pPort) + " is in use by this node.",
		}
	}
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(p2pPort))
	if err != nil {
		return setupPreflightCheck{
			ID: "p2p_port", Status: "err",
			Title:   "P2P port " + strconv.Itoa(p2pPort),
			Message: "Port " + strconv.Itoa(p2pPort) + " is already in use. Dogecoin Core or another node may be running.",
			Fix:     "Stop Dogecoin Core (or any other node on port " + strconv.Itoa(p2pPort) + ") before starting DogeGo. Two nodes cannot share the same P2P port.",
		}
	}
	_ = ln.Close()
	return setupPreflightCheck{
		ID: "p2p_port", Status: "ok",
		Title:   "P2P port " + strconv.Itoa(p2pPort),
		Message: "P2P port is free - DogeGo can listen when configured for inbound peers.",
	}
}

func firewallPreflightCheck(p2pPort int, inbound bool, mode netfw.Mode) setupPreflightCheck {
	exe, _ := os.Executable()
	cfg := netfw.DefaultConfig(p2pPort, inbound, true, mode)
	if exe != "" {
		cfg.ExePath = exe
	}
	if netfw.Present(cfg) {
		return setupPreflightCheck{
			ID: "firewall", Status: "ok", Title: "OS firewall",
			Message: "Firewall rules for DogeGo P2P are already present on this system.",
		}
	}
	cmds := netfw.ManualCommands(cfg)
	c := setupPreflightCheck{
		ID: "firewall", Status: "warn", Title: "OS firewall",
		Message:  "DogeGo will try to add firewall rules on start. If you dismiss the Administrator prompt (or run as a service), peers may fail with \"connection aborted by the software on your host machine\".",
		Fix:      "Allow the UAC/admin prompt on first start, or run these commands in an elevated shell:",
		Commands: cmds,
	}
	if mode == netfw.ModeAlways {
		c.Message = "Firewall mode is always - rules must exist before P2P works reliably."
	}
	return c
}

// lanIPv4 is the LAN address other devices (and the router's port-forward rule)
// see for this machine. Uses the routing table only; no packet is sent.
func lanIPv4() string {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err != nil {
		return ""
	}
	defer conn.Close()
	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || addr.IP == nil {
		return ""
	}
	if ip4 := addr.IP.To4(); ip4 != nil {
		return ip4.String()
	}
	return ""
}

// portForwardSteps is the manual router recipe for TCP p2pPort to this machine.
func portForwardSteps(p2pPort int, lanIP string) []string {
	port := strconv.Itoa(p2pPort)
	target := "this computer's LAN IP"
	if lanIP != "" {
		target = lanIP
	}
	return []string{
		"1. Open your router's admin page (usually http://192.168.1.1 or http://192.168.0.1) and sign in.",
		"2. Find Port Forwarding (also called NAT, Virtual Server or Applications & Gaming).",
		"3. Add a rule: protocol TCP, external port " + port + ", internal port " + port + ", internal IP " + target + ".",
		"4. Give this computer a fixed LAN IP (static or DHCP reservation) so the rule keeps pointing at it.",
		"5. Save, then press Re-run above. After the node starts, the Peers page shows inbound connections once other nodes reach you.",
	}
}

// p2pRelayAlreadyOn reports modes whose wizard defaults already turn the DogeGo
// relay on. The closed-port check must not tell the operator to switch to CGNAT.
func p2pRelayAlreadyOn(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "both", "cgnat":
		return true
	default:
		return false
	}
}

// inboundReachabilityCheck tells the operator whether other nodes will be able to
// connect in on the P2P port, and exactly what to do when they will not.
func inboundReachabilityCheck(probe cgnat.Result, p2pMode string, p2pPort int, inbound bool, lanIP string) setupPreflightCheck {
	port := strconv.Itoa(p2pPort)
	relayOn := p2pRelayAlreadyOn(p2pMode)
	switch probe.Reason {
	case cgnat.ReasonModeCGNAT:
		return setupPreflightCheck{
			ID: "cgnat", Status: "ok", Title: "CGNAT workaround enabled",
			Message: "Outbound-only P2P plus the DogeGo relay over QUIC - no inbound port forward is needed. Sync uses several outbound peers and block-assist, and your node still relays blocks and transactions.",
			Fix:     "If you later move to a connection with a public IP, switch P2P connectivity back to both and re-run these checks.",
		}
	case cgnat.ReasonUPnPDisabled:
		fix := "Forward TCP " + port + " manually (steps below), set UPnP to auto and re-run, or select the CGNAT workaround if your ISP uses carrier-grade NAT (Starlink, mobile 4G/5G, many fiber providers)."
		if relayOn {
			fix = "Forward TCP " + port + " manually (steps below), or set UPnP to auto and re-run. The DogeGo relay is already enabled for this P2P mode, so you do not need to switch to the CGNAT option."
		}
		return setupPreflightCheck{
			ID: "cgnat", Status: "warn", Title: "Inbound TCP " + port + " not verified",
			Message: "Inbound listening is on but UPnP/NAT-PMP is off, so DogeGo could not ask the router to open TCP " + port + " or test whether other nodes can reach this machine. Without a port forward you will only have outbound peers.",
			Fix:     fix,
			Steps:   portForwardSteps(p2pPort, lanIP),
		}
	case cgnat.ReasonNoGateway:
		msg := "No UPnP or NAT-PMP gateway answered, so the router did not open TCP " + port + " automatically. Other nodes can only connect in if you forward the port yourself. If your router's WAN address starts with 100.64 to 100.127, or your ISP is Starlink, mobile or a shared fiber line, you are behind CGNAT and port forwarding will not work: select the CGNAT workaround instead."
		fix := "To accept inbound peers, forward TCP " + port + " on your router (steps below). Behind CGNAT, set P2P connectivity to the CGNAT workaround (p2p_connectivity = cgnat)."
		if relayOn {
			msg = "No UPnP or NAT-PMP gateway answered, so the router did not open TCP " + port + " automatically. Other nodes can only connect in if you forward the port yourself."
			fix = "To accept inbound peers, forward TCP " + port + " on your router (steps below). The DogeGo relay is already enabled for this P2P mode, so you do not need to switch to the CGNAT option."
		}
		return setupPreflightCheck{
			ID: "cgnat", Status: "warn", Title: "Inbound TCP " + port + " is probably closed",
			Message: msg,
			Fix:     fix,
			Steps:   portForwardSteps(p2pPort, lanIP),
		}
	case cgnat.ReasonSharedAddress:
		fix := "Select the CGNAT workaround for P2P connectivity. DogeGo then runs outbound-only and uses the DogeGo relay over QUIC so your node still syncs fast and contributes to the network. Alternatively ask your ISP for a public IPv4 address."
		if relayOn {
			fix = "The DogeGo relay is already enabled for this P2P mode, so this node will use the outbound QUIC relay. You do not need to switch to the CGNAT option. Alternatively ask your ISP for a public IPv4 address."
		}
		return setupPreflightCheck{
			ID: "cgnat", Status: "warn", Title: "Behind carrier-grade NAT (CGNAT)",
			Message: "The router accepted a UPnP mapping, but its WAN address " + probe.ExternalIP.String() + " is RFC 6598 shared space used by carrier-grade NAT. Connections from the internet cannot reach you, and a manual port forward on your router will not help.",
			Fix:     fix,
		}
	case cgnat.ReasonPrivateWAN:
		fix := "Forward TCP " + port + " on the upstream device to this router (or put the ISP modem in bridge mode), then on this router to " + fallbackLAN(lanIP) + ". If the upstream device is not yours (Starlink, mobile, building fiber), select the CGNAT workaround instead."
		if relayOn {
			fix = "Forward TCP " + port + " on the upstream device to this router (or put the ISP modem in bridge mode), then on this router to " + fallbackLAN(lanIP) + ". The DogeGo relay is already enabled for this P2P mode, so you do not need to switch to the CGNAT option."
		}
		return setupPreflightCheck{
			ID: "cgnat", Status: "warn", Title: "Double NAT detected",
			Message: "The router accepted a UPnP mapping, but its WAN address " + probe.ExternalIP.String() + " is a private LAN address, so another router or ISP modem sits in front of it. Inbound TCP " + port + " will not reach this machine until both devices forward it.",
			Fix:     fix,
			Steps:   portForwardSteps(p2pPort, lanIP),
		}
	case cgnat.ReasonPublic:
		method := probe.Method
		if method == "" {
			method = "UPnP"
		}
		return setupPreflightCheck{
			ID: "cgnat", Status: "ok", Title: "Inbound TCP " + port + " reachable",
			Message: method + " mapped TCP " + port + " to this machine and the router reports public address " + probe.ExternalIP.String() + ". Other Dogecoin nodes should be able to connect in once the node is running.",
			Fix:     "If the Peers page shows zero inbound connections after a while, check that the OS firewall allows DogeGo and that your ISP does not block the port.",
		}
	}
	if !inbound {
		return setupPreflightCheck{
			ID: "cgnat", Status: "ok", Title: "Network mode",
			Message: "This mode does not listen for inbound peers, so no port forward or CGNAT workaround is needed.",
		}
	}
	return setupPreflightCheck{
		ID: "cgnat", Status: "ok", Title: "Network mode",
		Message: "P2P connectivity looks appropriate for automatic peer discovery.",
	}
}

func fallbackLAN(lanIP string) string {
	if lanIP == "" {
		return "this computer's LAN IP"
	}
	return lanIP
}

func dgrWizardPreflightCheck(p2pMode string, likelyCGNAT bool) setupPreflightCheck {
	mode := strings.ToLower(strings.TrimSpace(p2pMode))
	if mode != "both" && mode != "classic" && mode != "cgnat" {
		return setupPreflightCheck{
			ID: "dgr", Status: "ok", Title: "DogeGo relay (CGNAT)",
			Message: "DGR auto-config applies when P2P mode is both, classic, or cgnat.",
		}
	}
	if mode == "cgnat" {
		likelyCGNAT = true
	}
	if likelyCGNAT {
		return setupPreflightCheck{
			ID: "dgr", Status: "ok", Title: "DogeGo relay (auto)",
			Message: "CGNAT likely - wizard will enable outbound QUIC relay and skip public inbound relay (rdogego).",
			Fix:     "After connect, copy server_cert_sha256 from GET /api/dgr on your relay into relay_tls_pins (Settings > P2P) for pinned TLS trust.",
		}
	}
	return setupPreflightCheck{
		ID: "dgr", Status: "ok", Title: "DogeGo relay (auto)",
		Message: "Public IP likely - wizard will enable inbound rdogego relay (NODE_DOGEGO_RELAY_CGNAT) on UDP 24433.",
		Fix:     "Forward UDP 24433 on your router if you want other CGNAT nodes to reach this relay.",
	}
}

func bindProbeAddr(host string, port int) string {
	host = strings.TrimSpace(host)
	if host == "" || host == "0.0.0.0" {
		return ":" + strconv.Itoa(port)
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func portMatchesSetupOrigin(port int, origin string) bool {
	origin = strings.TrimSpace(origin)
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	h := u.Hostname()
	p := u.Port()
	if p == "" {
		switch strings.ToLower(u.Scheme) {
		case "https":
			p = "443"
		default:
			p = "80"
		}
	}
	op, err := strconv.Atoi(p)
	if err != nil {
		return false
	}
	return op == port && (h == "127.0.0.1" || h == "localhost" || h == "::1" || h == "")
}

func dogegoDashboardReachable(host string, port int) bool {
	if port <= 0 {
		return false
	}
	hosts := probeHosts(host)
	seen := make(map[string]struct{}, len(hosts))
	client := &http.Client{Timeout: 2 * time.Second}
	for _, h := range hosts {
		if h == "" {
			continue
		}
		if _, dup := seen[h]; dup {
			continue
		}
		seen[h] = struct{}{}
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet,
			"http://"+net.JoinHostPort(h, strconv.Itoa(port))+"/api/capabilities", nil)
		if err != nil {
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		ok := func() bool {
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return false
			}
			var m map[string]any
			if json.NewDecoder(resp.Body).Decode(&m) != nil {
				return false
			}
			_, has := m["rpc_methods"]
			return has
		}()
		if ok {
			return true
		}
	}
	return false
}

func probeHosts(host string) []string {
	host = strings.TrimSpace(host)
	switch host {
	case "", "0.0.0.0":
		return []string{"127.0.0.1", "localhost"}
	case "127.0.0.1", "localhost", "::1":
		return []string{host}
	default:
		return []string{host, "127.0.0.1"}
	}
}

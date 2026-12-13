// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package upnp

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/huin/goupnp/dcps/internetgateway1"
	"github.com/huin/goupnp/dcps/internetgateway2"
	natpmp "github.com/jackpal/go-nat-pmp"
)

const (
	leaseSeconds    = 3600
	mapDescription  = "DogeGo P2P"
	discoverTimeout = 8 * time.Second
)

// Result is the outcome of a port-mapping attempt.
type Result struct {
	OK         bool
	ExternalIP net.IP
	Port       int
	Method     string // "upnp-igd2", "upnp-igd1", "nat-pmp"
	Err        error

	igd2      *internetgateway2.WANIPConnection2
	igd1      *internetgateway1.WANIPConnection1
	ppp2      *internetgateway2.WANPPPConnection1
	ppp1      *internetgateway1.WANPPPConnection1
	natClient *natpmp.Client
}

type mappingState struct {
	method       string
	externalPort uint16
	internalPort uint16
	igd2         *internetgateway2.WANIPConnection2
	igd1         *internetgateway1.WANIPConnection1
	ppp2         *internetgateway2.WANPPPConnection1
	ppp1         *internetgateway1.WANPPPConnection1
	natClient    *natpmp.Client
}

var (
	stateMu sync.Mutex
	active  *mappingState
)

// Map attempts UPnP IGD2, then IGD1, then NAT-PMP. Replaces any prior mapping.
func Map(ctx context.Context, port int) Result {
	if port <= 0 || port > 65535 {
		return Result{Err: fmt.Errorf("upnp: invalid port %d", port)}
	}
	// A failed rediscovery must not delete a mapping that is already on the router.
	localIP, err := localIPv4()
	if err != nil {
		return Result{Err: err}
	}
	internal := localIP.String()
	p := uint16(port)

	attempts := []func(context.Context) Result{
		func(c context.Context) Result { return tryNATPMCP(c, p) },
		func(c context.Context) Result { return tryIGD2(c, internal, p) },
		func(c context.Context) Result { return tryPPP2(c, internal, p) },
		func(c context.Context) Result { return tryIGD1(c, internal, p) },
		func(c context.Context) Result { return tryPPP1(c, internal, p) },
	}
	var errs []string
	var learned net.IP
	for _, attempt := range attempts {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err().Error())
			break
		}
		actx, cancel := context.WithTimeout(ctx, discoverTimeout)
		res := attempt(actx)
		cancel()
		if res.OK {
			remember(res)
			return res
		}
		if publicIPv4(res.ExternalIP) {
			learned = res.ExternalIP
		}
		if res.Err != nil {
			errs = append(errs, res.Err.Error())
		}
	}
	if publicIPv4(learned) {
		return Result{OK: true, ExternalIP: learned, Port: int(p), Method: "gateway"}
	}
	if len(errs) == 0 {
		errs = append(errs, "upnp: no IGD or NAT-PMP gateway found")
	}
	return Result{Err: fmt.Errorf("%s", strings.Join(errs, " | "))}
}

func publicIPv4(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	if ip4.IsUnspecified() || ip4.IsLoopback() || ip4.IsMulticast() || ip4.IsLinkLocalUnicast() {
		return false
	}
	if ip4.IsPrivate() {
		return false
	}
	if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
		return false
	}
	return true
}

func remember(res Result) {
	stateMu.Lock()
	defer stateMu.Unlock()
	active = &mappingState{
		method:       res.Method,
		externalPort: uint16(res.Port),
		internalPort: uint16(res.Port),
		igd2:         res.igd2,
		igd1:         res.igd1,
		ppp2:         res.ppp2,
		ppp1:         res.ppp1,
		natClient:    res.natClient,
	}
}

// UnmapPort removes a mapping for port, if that is the active lease.
func UnmapPort(port int) {
	stateMu.Lock()
	st := active
	if st != nil && port > 0 && int(st.externalPort) != port && int(st.internalPort) != port {
		stateMu.Unlock()
		return
	}
	active = nil
	stateMu.Unlock()
	unmapState(st)
}

// Unmap removes the last successful mapping, if any.
func Unmap() {
	stateMu.Lock()
	st := active
	active = nil
	stateMu.Unlock()
	unmapState(st)
}

func unmapState(st *mappingState) {
	if st == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	switch st.method {
	case "upnp-igd2":
		if st.igd2 != nil {
			_ = st.igd2.DeletePortMappingCtx(ctx, "", st.externalPort, "TCP")
		}
	case "upnp-igd1":
		if st.igd1 != nil {
			_ = st.igd1.DeletePortMappingCtx(ctx, "", st.externalPort, "TCP")
		}
	case "upnp-ppp2":
		if st.ppp2 != nil {
			_ = st.ppp2.DeletePortMappingCtx(ctx, "", st.externalPort, "TCP")
		}
	case "upnp-ppp1":
		if st.ppp1 != nil {
			_ = st.ppp1.DeletePortMappingCtx(ctx, "", st.externalPort, "TCP")
		}
	case "nat-pmp":
		if st.natClient != nil {
			_, _ = st.natClient.AddPortMapping("tcp", int(st.internalPort), int(st.externalPort), 0)
		}
	}
}

func tryIGD2(ctx context.Context, internal string, port uint16) Result {
	clients, _, err := internetgateway2.NewWANIPConnection2ClientsCtx(ctx)
	if err != nil {
		return Result{Err: err}
	}
	var learned net.IP
	for _, c := range clients {
		extStr, err := c.GetExternalIPAddressCtx(ctx)
		if err != nil {
			continue
		}
		extIP := net.ParseIP(extStr)
		if extIP == nil {
			continue
		}
		if publicIPv4(extIP) {
			learned = extIP
		}
		if err := c.AddPortMappingCtx(ctx, "", port, "TCP", port, internal, true, mapDescription, leaseSeconds); err != nil {
			continue
		}
		return Result{OK: true, ExternalIP: extIP, Port: int(port), Method: "upnp-igd2", igd2: c}
	}
	if publicIPv4(learned) {
		return Result{OK: false, ExternalIP: learned, Port: int(port), Method: "gateway", Err: fmt.Errorf("upnp-igd2: map failed")}
	}
	return Result{Err: fmt.Errorf("upnp-igd2: no suitable gateway")}
}

func tryIGD1(ctx context.Context, internal string, port uint16) Result {
	clients, _, err := internetgateway1.NewWANIPConnection1ClientsCtx(ctx)
	if err != nil {
		return Result{Err: err}
	}
	for _, c := range clients {
		extStr, err := c.GetExternalIPAddressCtx(ctx)
		if err != nil {
			continue
		}
		extIP := net.ParseIP(extStr)
		if extIP == nil {
			continue
		}
		if err := c.AddPortMappingCtx(ctx, "", port, "TCP", port, internal, true, mapDescription, leaseSeconds); err != nil {
			continue
		}
		return Result{OK: true, ExternalIP: extIP, Port: int(port), Method: "upnp-igd1", igd1: c}
	}
	return Result{Err: fmt.Errorf("upnp-igd1: no suitable gateway")}
}

func tryPPP2(ctx context.Context, internal string, port uint16) Result {
	clients, _, err := internetgateway2.NewWANPPPConnection1ClientsCtx(ctx)
	if err != nil {
		return Result{Err: err}
	}
	for _, c := range clients {
		extStr, err := c.GetExternalIPAddressCtx(ctx)
		if err != nil {
			continue
		}
		extIP := net.ParseIP(extStr)
		if extIP == nil {
			continue
		}
		if err := c.AddPortMappingCtx(ctx, "", port, "TCP", port, internal, true, mapDescription, leaseSeconds); err != nil {
			continue
		}
		return Result{OK: true, ExternalIP: extIP, Port: int(port), Method: "upnp-ppp2", ppp2: c}
	}
	return Result{Err: fmt.Errorf("upnp-ppp2: no suitable gateway")}
}

func tryPPP1(ctx context.Context, internal string, port uint16) Result {
	clients, _, err := internetgateway1.NewWANPPPConnection1ClientsCtx(ctx)
	if err != nil {
		return Result{Err: err}
	}
	for _, c := range clients {
		extStr, err := c.GetExternalIPAddressCtx(ctx)
		if err != nil {
			continue
		}
		extIP := net.ParseIP(extStr)
		if extIP == nil {
			continue
		}
		if err := c.AddPortMappingCtx(ctx, "", port, "TCP", port, internal, true, mapDescription, leaseSeconds); err != nil {
			continue
		}
		return Result{OK: true, ExternalIP: extIP, Port: int(port), Method: "upnp-ppp1", ppp1: c}
	}
	return Result{Err: fmt.Errorf("upnp-ppp1: no suitable gateway")}
}

func tryNATPMCP(ctx context.Context, port uint16) Result {
	localIP, err := localIPv4()
	if err != nil {
		return Result{Err: err}
	}
	gws := guessGateways(localIP)
	if len(gws) == 0 {
		return Result{Err: fmt.Errorf("nat-pmp: no gateway guess")}
	}
	var errs []string
	var learned net.IP
	for _, gw := range gws {
		if ctx.Err() != nil {
			return Result{Err: ctx.Err(), ExternalIP: learned, Port: int(port), Method: "gateway"}
		}
		res := natpmpOnGateway(ctx, gw, port)
		if res.OK {
			return res
		}
		if publicIPv4(res.ExternalIP) {
			learned = res.ExternalIP
		}
		if res.Err != nil {
			errs = append(errs, res.Err.Error())
		}
	}
	if publicIPv4(learned) {
		return Result{OK: false, ExternalIP: learned, Port: int(port), Method: "gateway", Err: fmt.Errorf("%s", strings.Join(errs, " | "))}
	}
	if len(errs) == 0 {
		return Result{Err: fmt.Errorf("nat-pmp: no gateway guess")}
	}
	return Result{Err: fmt.Errorf("%s", strings.Join(errs, " | "))}
}

func natpmpOnGateway(ctx context.Context, gw net.IP, port uint16) Result {
	client := natpmp.NewClientWithTimeout(gw, discoverTimeout)
	type extRes struct {
		r   *natpmp.GetExternalAddressResult
		err error
	}
	ch := make(chan extRes, 1)
	go func() {
		r, err := client.GetExternalAddress()
		ch <- extRes{r, err}
	}()
	var ext *natpmp.GetExternalAddressResult
	select {
	case <-ctx.Done():
		return Result{Err: ctx.Err()}
	case out := <-ch:
		if out.err != nil {
			return Result{Err: fmt.Errorf("nat-pmp %s: %w", gw, out.err)}
		}
		ext = out.r
	}
	extIP := net.IP(ext.ExternalIPAddress[:])
	if _, err := client.AddPortMapping("tcp", int(port), int(port), leaseSeconds); err != nil {
		return Result{OK: false, ExternalIP: extIP, Port: int(port), Method: "gateway", Err: fmt.Errorf("nat-pmp: map: %w", err)}
	}
	return Result{OK: true, ExternalIP: extIP, Port: int(port), Method: "nat-pmp", natClient: client}
}

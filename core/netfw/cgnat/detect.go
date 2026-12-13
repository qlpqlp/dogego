// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package cgnat

import (
	"context"
	"net"
	"strings"
	"time"

	"dogego/netfw/upnp"
)

// Reason codes for Result.Reason.
const (
	// ReasonModeCGNAT: the operator already selected the CGNAT workaround.
	ReasonModeCGNAT = "mode_cgnat"
	// ReasonNoInbound: P2P mode does not listen, nothing to probe.
	ReasonNoInbound = "no_inbound"
	// ReasonUPnPDisabled: inbound wanted but UPnP/NAT-PMP is turned off, so the
	// router cannot be asked and reachability is unknown.
	ReasonUPnPDisabled = "upnp_disabled"
	// ReasonNoGateway: no UPnP IGD or NAT-PMP gateway answered.
	ReasonNoGateway = "no_gateway"
	// ReasonSharedAddress: the gateway mapped the port but its WAN address is
	// RFC 6598 shared space (100.64.0.0/10), the classic carrier-grade NAT sign.
	ReasonSharedAddress = "shared_address"
	// ReasonPrivateWAN: the gateway WAN address is private or link-local, which
	// means another NAT sits in front of it (ISP router, double NAT).
	ReasonPrivateWAN = "private_wan"
	// ReasonPublic: the gateway mapped the port and reports a public WAN address.
	ReasonPublic = "public"
)

// Result is what Probe learned about inbound reachability.
type Result struct {
	// Likely is the carrier-grade NAT verdict the wizard acts on.
	Likely bool
	// Probed is true when a UPnP/NAT-PMP mapping attempt actually ran.
	Probed bool
	// UPnPOK is true when the gateway accepted a mapping for the P2P port.
	UPnPOK bool
	// Method is the mapping method that worked (upnp-igd2, upnp-igd1, nat-pmp).
	Method string
	// ExternalIP is the WAN address the gateway reported (nil when unknown).
	ExternalIP net.IP
	// Reason is one of the Reason* codes above.
	Reason string
	// Err is the probe error when no gateway answered.
	Err error
}

// Likely reports whether this machine is probably behind carrier-grade NAT (CGNAT / Starlink / mobile).
// Used by the setup wizard to auto-configure DogeGo relay CGNAT roles.
func Likely(ctx context.Context, p2pMode, upnpMode string, p2pPort int) bool {
	return Probe(ctx, p2pMode, upnpMode, p2pPort).Likely
}

// Probe runs the CGNAT heuristic once and returns the details behind the verdict
// so the wizard can tell the operator what it saw and what to do about it.
func Probe(ctx context.Context, p2pMode, upnpMode string, p2pPort int) Result {
	mode := strings.ToLower(strings.TrimSpace(p2pMode))
	if mode == "cgnat" {
		return Result{Likely: true, Reason: ReasonModeCGNAT}
	}
	if mode != "both" && mode != "classic" {
		return Result{Likely: false, Reason: ReasonNoInbound}
	}
	up := strings.ToLower(strings.TrimSpace(upnpMode))
	if up == "disable" || up == "disabled" || up == "0" || up == "false" {
		return Result{Likely: true, Reason: ReasonUPnPDisabled}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	res := upnp.Map(probeCtx, p2pPort)
	defer upnp.UnmapPort(p2pPort)
	out := Result{Probed: true, UPnPOK: res.OK, Method: res.Method, ExternalIP: res.ExternalIP, Err: res.Err}
	if !res.OK && res.ExternalIP == nil {
		out.Likely = true
		out.Reason = ReasonNoGateway
		return out
	}
	out.Likely = externalIPLikelyCGNAT(res.ExternalIP)
	switch {
	case !out.Likely:
		out.Reason = ReasonPublic
	case isSharedAddressSpace(res.ExternalIP):
		out.Reason = ReasonSharedAddress
	default:
		out.Reason = ReasonPrivateWAN
	}
	return out
}

// ExternalIPLikelyCGNAT reports whether a gateway WAN address means inbound
// connections from the internet cannot reach this machine.
func ExternalIPLikelyCGNAT(ip net.IP) bool {
	return externalIPLikelyCGNAT(ip)
}

func externalIPLikelyCGNAT(ip net.IP) bool {
	if len(ip) == 0 || ip.IsLoopback() {
		return true
	}
	ip4 := ip.To4()
	if ip4 == nil {
		return ip.IsPrivate() || ip.IsLinkLocalUnicast()
	}
	if isSharedAddressSpace(ip4) {
		return true // RFC6598 shared address space (common CGNAT)
	}
	return ip4.IsPrivate() || ip4.IsLinkLocalUnicast()
}

// isSharedAddressSpace is RFC 6598 100.64.0.0/10.
func isSharedAddressSpace(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	return ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127
}

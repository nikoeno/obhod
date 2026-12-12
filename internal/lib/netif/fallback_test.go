package netif

import (
	"context"
	"net/netip"
	"testing"
)

func TestPickFallbackPrefersGateway(t *testing.T) {
	mk := func(name string, addr string) Interface {
		return Interface{Name: name, Addrs: []netip.Prefix{netip.MustParsePrefix(addr)}}
	}
	gw := netip.MustParseAddr("192.168.1.1")
	details := func(_ context.Context, ifc *Interface) {
		if ifc.Name == "Wi-Fi" {
			ifc.Gateway = gw
		}
	}
	tun := mk("splitter", "10.0.0.2/30")
	tun.Virtual = true
	all := []Interface{tun, mk("vEthernet (WSL)", "172.20.0.1/20"), mk("Wi-Fi", "192.168.1.5/24")}
	got, err := pickFallback(context.Background(), all, details)
	if err != nil || got.Name != "Wi-Fi" || got.Gateway != gw {
		t.Fatalf("got %+v, %v; want Wi-Fi with its gateway", got, err)
	}
	// No interface has a gateway: the first physical candidate.
	got, err = pickFallback(context.Background(), all[:2], func(context.Context, *Interface) {})
	if err != nil || got.Name != "vEthernet (WSL)" {
		t.Fatalf("got %+v, %v; want the first physical interface", got, err)
	}
	if _, err = pickFallback(context.Background(), all[:1], details); err != ErrNoUplink {
		t.Fatalf("err = %v, want ErrNoUplink", err)
	}
}

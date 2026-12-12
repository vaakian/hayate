package netenv

import (
	"context"
	"errors"
	"net/netip"
	"testing"
)

const netstatClash = `Routing tables

Internet:
Destination        Gateway            Flags               Netif Expire
default            192.168.3.1        UGScg                 en0
default            192.168.3.1        UGScIg                en1
default            link#37            UCSIg              utun10
1                  198.18.0.1         UGSc             utun1024
2/7                198.18.0.1         UGSc             utun1024
128.0/1            198.18.0.1         UGSc             utun1024
`

const routeClash = `   route to: 1.1.1.1
destination: 1.0.0.0
       mask: 255.0.0.0
    gateway: 198.18.0.1
  interface: utun1024
      flags: <UP,GATEWAY,DONE,STATIC,PRCLONING>
`

const routeDefault = `   route to: default
destination: default
       mask: default
    gateway: 192.168.3.1
  interface: en0
`

const scutilProxy = `<dictionary> {
  ExceptionsList : <array> {
    0 : localhost
  }
  HTTPEnable : 1
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7890
  HTTPSProxy : 127.0.0.1
  SOCKSEnable : 0
  SOCKSPort : 7891
  SOCKSProxy : 127.0.0.1
}
`

func TestParseRouteGet(t *testing.T) {
	iface, gw := parseRouteGet(routeClash)
	if iface != "utun1024" || gw != netip.MustParseAddr("198.18.0.1") {
		t.Fatalf("got %s %s", iface, gw)
	}
}

func TestParseScutilProxy(t *testing.T) {
	p := parseScutilProxy(scutilProxy)
	want := Proxy{HTTP: "127.0.0.1:7890", HTTPS: "127.0.0.1:7890"}
	if p != want {
		t.Fatalf("got %+v", p)
	}
	path, ok := p.Path()
	if !ok || path.Proxy != "http://127.0.0.1:7890" {
		t.Fatalf("path %+v", path)
	}
	if parseScutilProxy("<dictionary> {\n}\n").Any() {
		t.Fatal("empty proxy reported on")
	}
}

func TestParseNetstatDefaultsSkipsSplitRoutes(t *testing.T) {
	ifaces, gws := parseNetstatDefaults(netstatClash)
	if len(ifaces) != 3 || ifaces[0] != "en0" || ifaces[2] != "utun10" {
		t.Fatalf("ifaces %v", ifaces)
	}
	if gws["en1"] != netip.MustParseAddr("192.168.3.1") {
		t.Fatalf("gws %v", gws)
	}
}

func fakeDetector(outputs map[string]string, fake bool) *Detector {
	return &Detector{
		Run: func(_ context.Context, name string, args ...string) (string, error) {
			key := name
			for _, a := range args {
				key += " " + a
			}
			if out, ok := outputs[key]; ok {
				return out, nil
			}
			return "", errors.New("no output for " + key)
		},
		Ifaces: func() ([]Iface, error) {
			return []Iface{
				{Name: "en0", Index: 11, IPv4: []netip.Addr{netip.MustParseAddr("192.168.3.3")}},
				{Name: "en1", Index: 12, IPv4: []netip.Addr{netip.MustParseAddr("192.168.3.52")}},
				{Name: "utun10", Index: 37, Tunnel: true, IPv4: []netip.Addr{netip.MustParseAddr("100.101.1.2")}},
				{Name: "utun1024", Index: 50, Tunnel: true, IPv4: []netip.Addr{netip.MustParseAddr("198.18.0.1")}},
				{Name: "bridge100", Index: 40, IPv4: []netip.Addr{netip.MustParseAddr("192.168.64.1")}},
			}, nil
		},
		Lookup: func(context.Context, string) ([]netip.Addr, error) {
			if fake {
				return []netip.Addr{netip.MustParseAddr("198.18.0.42")}, nil
			}
			return []netip.Addr{netip.MustParseAddr("17.253.144.10")}, nil
		},
	}
}

func TestDetectClashTUN(t *testing.T) {
	d := fakeDetector(map[string]string{
		"/sbin/route -n get 1.1.1.1":    routeClash,
		"/usr/sbin/netstat -rn -f inet": netstatClash,
		"/usr/sbin/scutil --proxy":      "<dictionary> {\n}\n",
		"/sbin/route -n get default":    routeDefault,
	}, true)
	e, err := d.Detect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if e.Physical != "en0" || e.Effective != "utun1024" || !e.Captured() {
		t.Fatalf("env %s", e.Summary())
	}
	if e.VPN != VPNClash || !e.FakeIP {
		t.Fatalf("vpn %q fake %v", e.VPN, e.FakeIP)
	}
	if len(e.Overlays) != 1 || e.Overlays[0] != "utun10" {
		t.Fatalf("overlays %v", e.Overlays)
	}
	c := e.Candidates()
	ids := []string{}
	for _, p := range c {
		ids = append(ids, p.ID())
	}
	want := []string{"bound:en0", "bound:en1", "default"}
	if len(ids) != len(want) {
		t.Fatalf("candidates %v", ids)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("candidates %v", ids)
		}
	}
	if c[0].DNS[0] != netip.MustParseAddrPort("192.168.3.1:53") {
		t.Fatalf("dns %v", c[0].DNS)
	}
}

func TestDetectPlain(t *testing.T) {
	d := fakeDetector(map[string]string{
		"/sbin/route -n get 1.1.1.1":    routeDefault,
		"/usr/sbin/netstat -rn -f inet": "default 192.168.3.1 UGScg en0\n",
		"/usr/sbin/scutil --proxy":      scutilProxy,
	}, false)
	e, _ := d.Detect(context.Background())
	if e.Captured() || e.VPN != VPNNone || e.FakeIP {
		t.Fatalf("env %s", e.Summary())
	}
	ids := []string{}
	for _, p := range e.Candidates() {
		ids = append(ids, p.ID())
	}
	if len(ids) != 3 || ids[2] != "proxy:http://127.0.0.1:7890" {
		t.Fatalf("candidates %v", ids)
	}
}

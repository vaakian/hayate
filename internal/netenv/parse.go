package netenv

import (
	"bufio"
	"net"
	"net/netip"
	"strings"
)

// parseRouteGet reads the interface and gateway from `route -n get <dst>`.
func parseRouteGet(out string) (iface string, gw netip.Addr) {
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "interface":
			iface = v
		case "gateway":
			// IPv6 gateways may carry a zone: fe80::1%en0.
			if a, err := netip.ParseAddr(v); err == nil {
				gw = a
			}
		}
	}
	return
}

// parseScutilProxy reads the enabled proxies from `scutil --proxy`.
func parseScutilProxy(out string) Proxy {
	kv := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), " : ")
		if ok {
			kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	get := func(prefix string) string {
		if kv[prefix+"Enable"] != "1" || kv[prefix+"Proxy"] == "" || kv[prefix+"Port"] == "" {
			return ""
		}
		return net.JoinHostPort(kv[prefix+"Proxy"], kv[prefix+"Port"])
	}
	return Proxy{HTTP: get("HTTP"), HTTPS: get("HTTPS"), SOCKS: get("SOCKS")}
}

// parseNetstatDefaults reads the interfaces of the IPv4 default routes from
// `netstat -rn -f inet`, in the table's order, and their gateways. Tunnels'
// split routes (0/1, 128/1, or Clash's 1, 2/7 … 128/1) are not defaults.
func parseNetstatDefaults(out string) (ifaces []string, gws map[string]netip.Addr) {
	gws = map[string]netip.Addr{}
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 4 || f[0] != "default" {
			continue
		}
		// Destination Gateway Flags Netif [Expire]. Scoped defaults (flag
		// I) of secondary services are ways out too.
		iface := f[3]
		if _, seen := gws[iface]; seen {
			continue
		}
		gw, _ := netip.ParseAddr(f[1])
		gws[iface] = gw
		ifaces = append(ifaces, iface)
	}
	return
}

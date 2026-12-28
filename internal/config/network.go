package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// ListenAddress is empty for an outbound-only configuration.
func (c *Config) ListenAddress() string {
	if c.Address != "" {
		return c.Address
	}
	return c.Listen
}

func legacyAddress(value string) netip.Addr {
	ap, err := netip.ParseAddrPort(value)
	a := ap.Addr()
	if err != nil || ap.Port() < 1024 || !a.Is4() || !(a.IsPrivate() || a.IsLoopback()) {
		return netip.Addr{}
	}
	return a
}

func unicast(a netip.Addr) bool {
	return a.Zone() == "" && !a.Is4In6() && (a.IsGlobalUnicast() || a.IsLoopback())
}

func (c *Config) validateListener() (netip.Addr, error) {
	if c.ListenAddress() == "" {
		if c.Share != "" {
			return netip.Addr{}, errors.New("设置 share 时必须指定 listen")
		}
		return netip.Addr{}, nil
	}
	if !filepath.IsAbs(c.Share) {
		return netip.Addr{}, errors.New("请为 share 指定独立共享目录的绝对路径")
	}
	if c.Address != "" {
		a := legacyAddress(c.Address)
		if !a.IsValid() || c.Listen != "" {
			return netip.Addr{}, errors.New("旧版 address 仅支持私网或回环 IPv4 和 1024 以上端口，不能与 listen 共用")
		}
		return a, nil
	}
	ap, err := netip.ParseAddrPort(c.Listen)
	if err != nil || ap.Port() < 1024 || !unicast(ap.Addr()) {
		return netip.Addr{}, errors.New("listen 需要明确的单播 IP 地址和 1024 至 65535 的端口")
	}
	return ap.Addr(), nil
}

func (c *Config) validatePeer(p Peer, listen netip.Addr) error {
	if c.Address != "" {
		if p.FallbackAddresses != nil {
			return errors.New("旧版 address 固定本机接口，不能指定 fallback_addresses")
		}
		if !legacyAddress(p.Address).IsValid() || p.Host == "" || p.Client == "" || p.Sources != nil {
			return errors.New("旧版配对需要私网或回环 IPv4 地址、1024 以上端口和双向公钥，不能指定 sources")
		}
		return nil
	}
	if p.Host == "" && p.Client == "" {
		return errors.New("至少需要一个方向的公钥")
	}
	if (p.Address == "") != (p.Host == "") || (p.Address != "" && !destination(p.Address)) {
		return errors.New("出站需要 address（IP 或 DNS 主机名及端口）和 host_key")
	}
	if err := p.validateFallbacks(); err != nil {
		return err
	}
	if p.Client == "" && p.Sources == nil {
		return nil
	}
	if !listen.IsValid() || p.Client == "" || len(p.Sources) == 0 {
		return errors.New("入站需要 listen、client_key 和非空 sources")
	}
	for i, value := range p.Sources {
		prefix := sourcePrefix(value)
		if !prefix.IsValid() || prefix.Addr().BitLen() != listen.BitLen() {
			return fmt.Errorf("sources[%d] 需要与 listen 地址族相同的单播 IP 或对齐的非 /0 CIDR", i)
		}
	}
	return nil
}

var dnsLabel = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

// Destination names are resolved at dial time. A malformed numeric address
// must not fall back to DNS, and a valid IP must pass the unicast check.
func destination(value string) bool {
	if ap, err := netip.ParseAddrPort(value); err == nil {
		return ap.Port() != 0 && unicast(ap.Addr())
	}
	host, port, err := net.SplitHostPort(value)
	if err != nil || strings.HasPrefix(value, "[") {
		return false
	}
	n, err := strconv.ParseUint(port, 10, 16)
	host = strings.TrimSuffix(host, ".")
	if err != nil || n == 0 || len(host) > 253 {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	last := host[strings.LastIndexByte(host, '.')+1:]
	return strings.Trim(last, "0123456789") != ""
}

func (p Peer) validateFallbacks() error {
	if p.FallbackAddresses == nil {
		return nil
	}
	if p.Address == "" || len(p.FallbackAddresses) < 1 || len(p.FallbackAddresses) > 3 {
		return errors.New("有出站地址时可设置 1 至 3 个 fallback_addresses")
	}
	seen := map[string]bool{destinationID(p.Address): true}
	for i, value := range p.FallbackAddresses {
		if !destination(value) {
			return fmt.Errorf("fallback_addresses[%d] 需要 IP 或 DNS 主机名及端口", i)
		}
		id := destinationID(value)
		if seen[id] {
			return fmt.Errorf("fallback_addresses[%d] 与已有地址重复", i)
		}
		seen[id] = true
	}
	return nil
}

// Compare validated destinations without resolving them or changing how the
// dialer interprets their original spelling.
func destinationID(value string) string {
	if ap, err := netip.ParseAddrPort(value); err == nil {
		return ap.String()
	}
	host, port, _ := net.SplitHostPort(value)
	return strings.ToLower(strings.TrimSuffix(host, ".")) + ":" + strings.TrimLeft(port, "0")
}

func sourcePrefix(value string) netip.Prefix {
	if a, err := netip.ParseAddr(value); err == nil && unicast(a) {
		return netip.PrefixFrom(a, a.BitLen())
	}
	p, err := netip.ParsePrefix(value)
	if err != nil || p.Bits() == 0 || p != p.Masked() || !unicast(p.Addr()) {
		return netip.Prefix{}
	}
	return p
}

// SourcePrefixes returns the validated inbound policy. Never derive a new
// peer's authorization from its DNS name or dial address.
func (c *Config) SourcePrefixes(peer Peer) []netip.Prefix {
	if c.Address != "" {
		a := legacyAddress(peer.Address)
		return []netip.Prefix{netip.PrefixFrom(a, a.BitLen())}
	}
	var prefixes []netip.Prefix
	for _, value := range peer.Sources {
		prefixes = append(prefixes, sourcePrefix(value))
	}
	return prefixes
}

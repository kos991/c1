package mosdns

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	DefaultBinaryPath      = "/usr/local/bin/mosdns"
	DefaultConfigDir       = "/etc/honk"
	DefaultDataDir         = "/var/lib/honk"
	DefaultSystemdDir      = "/etc/systemd/system"
	DefaultServiceName     = "honk-mosdns"
	DefaultHonkServiceName = "honk-core"

	DefaultCNPort                = 5353
	DefaultRemotePort            = 5354
	DefaultAPIAddr               = "127.0.0.1:9099"
	DefaultCacheSizeCN           = 65536
	DefaultCacheSizeRemote       = 131072
	DefaultLazyCacheTTL          = 86400
	DefaultDumpInterval          = 300
	DefaultBootstrapDNS          = "223.5.5.5"
	DefaultWarmupTarget          = "127.0.0.1:53"
	DefaultCNFallbackThresholdMs = 150
	DefaultCNIPURL               = "https://raw.githubusercontent.com/jacyl4/chnroute/main/IPchnroute"
	DefaultCNIPChecksumURL       = "https://raw.githubusercontent.com/jacyl4/chnroute/main/IPchnroute.sha256sum"

	mosdnsYAMLFilename   = "mosdns.yaml"
	engineStateFilename  = "mosdns-engine.json"
	daeRoutingFilename   = "30-routing.dae"
	daeDNSFilename       = "40-dns.dae"
	daeDNSBackupFilename = "40-dns.dae.pre-mosdns"
	cacheCNFilename      = "cache_cn.dump"
	cacheRemoteFilename  = "cache_remote.dump"
	cnIPFilename         = "cn_ip.txt"
)

// ErrInvalidConfig is returned when mosdns configuration values fail validation.
var ErrInvalidConfig = errors.New("invalid mosdns configuration")

// ErrBinaryNotFound is returned when the mosdns binary is missing and cannot be extracted.
var ErrBinaryNotFound = errors.New("mosdns binary not found")

// Config holds persisted mosdns v5 engine settings.
type Config struct {
	CNPort                int      `json:"cn_port"`
	RemotePort            int      `json:"remote_port"`
	APIAddr               string   `json:"api_addr"`
	CacheSizeCN           int      `json:"cache_size_cn"`
	CacheSizeRemote       int      `json:"cache_size_remote"`
	LazyCacheTTL          int      `json:"lazy_cache_ttl"`
	CNIPGuard             *bool    `json:"cn_ip_guard,omitempty"`
	CNFallbackThresholdMs int      `json:"cn_fallback_threshold_ms,omitempty"`
	CNIPAutoUpdate        *bool    `json:"cn_ip_auto_update,omitempty"`
	CNIPURL               string   `json:"cn_ip_url,omitempty"`
	CNIPChecksumURL       string   `json:"cn_ip_checksum_url,omitempty"`
	CNUpstreams           []string `json:"cn_upstreams"`
	RemoteUpstreams       []string `json:"remote_upstreams"`
	WarmupPacks           []string `json:"warmup_packs"`
	CustomWarmupDomains   []string `json:"custom_warmup_domains"`
}

// CNIPGuardEnabled reports whether the CN IP anti-pollution guard is enabled.
// It defaults to true when CNIPGuard is nil.
func (c Config) CNIPGuardEnabled() bool {
	return c.CNIPGuard == nil || *c.CNIPGuard
}

// CNIPAutoUpdateEnabled reports whether automatic CN IP list updates are enabled.
// It defaults to true when CNIPAutoUpdate is nil.
func (c Config) CNIPAutoUpdateEnabled() bool {
	return c.CNIPAutoUpdate == nil || *c.CNIPAutoUpdate
}

// EffectiveCNIPURL returns the configured CN IP list URL or DefaultCNIPURL.
func (c Config) EffectiveCNIPURL() string {
	if u := strings.TrimSpace(c.CNIPURL); u != "" {
		return u
	}
	return DefaultCNIPURL
}

// EffectiveCNIPChecksumURL returns the configured CN IP checksum URL or DefaultCNIPChecksumURL.
func (c Config) EffectiveCNIPChecksumURL() string {
	if u := strings.TrimSpace(c.CNIPChecksumURL); u != "" {
		return u
	}
	return DefaultCNIPChecksumURL
}

// DefaultConfig returns production default mosdns engine settings.
func DefaultConfig() Config {
	return Config{
		CNPort:                DefaultCNPort,
		RemotePort:            DefaultRemotePort,
		APIAddr:               DefaultAPIAddr,
		CacheSizeCN:           DefaultCacheSizeCN,
		CacheSizeRemote:       DefaultCacheSizeRemote,
		LazyCacheTTL:          DefaultLazyCacheTTL,
		CNFallbackThresholdMs: DefaultCNFallbackThresholdMs,
		CNUpstreams: []string{
			"223.5.5.5",
			"119.29.29.29",
		},
		RemoteUpstreams: []string{
			"https://1.1.1.1/dns-query",
			"https://8.8.8.8/dns-query",
		},
		WarmupPacks: []string{
			"youtube",
			"google",
			"ai",
			"github",
		},
		CustomWarmupDomains: []string{},
	}
}

// Clone returns a deep copy of Config.
func (c Config) Clone() Config {
	out := c
	if c.CNIPGuard != nil {
		v := *c.CNIPGuard
		out.CNIPGuard = &v
	}
	if c.CNIPAutoUpdate != nil {
		v := *c.CNIPAutoUpdate
		out.CNIPAutoUpdate = &v
	}
	out.CNUpstreams = cloneStrings(c.CNUpstreams)
	out.RemoteUpstreams = cloneStrings(c.RemoteUpstreams)
	out.WarmupPacks = cloneStrings(c.WarmupPacks)
	out.CustomWarmupDomains = cloneStrings(c.CustomWarmupDomains)
	return out
}

func cloneStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

// MergeConfig overlays non-zero / non-nil fields of override onto base.
func MergeConfig(base, override Config) Config {
	out := base.Clone()
	if override.CNPort != 0 {
		out.CNPort = override.CNPort
	}
	if override.RemotePort != 0 {
		out.RemotePort = override.RemotePort
	}
	if strings.TrimSpace(override.APIAddr) != "" {
		out.APIAddr = strings.TrimSpace(override.APIAddr)
	}
	if override.CacheSizeCN != 0 {
		out.CacheSizeCN = override.CacheSizeCN
	}
	if override.CacheSizeRemote != 0 {
		out.CacheSizeRemote = override.CacheSizeRemote
	}
	if override.LazyCacheTTL != 0 {
		out.LazyCacheTTL = override.LazyCacheTTL
	}
	if override.CNIPGuard != nil {
		v := *override.CNIPGuard
		out.CNIPGuard = &v
	}
	if override.CNFallbackThresholdMs != 0 {
		out.CNFallbackThresholdMs = override.CNFallbackThresholdMs
	}
	if override.CNIPAutoUpdate != nil {
		v := *override.CNIPAutoUpdate
		out.CNIPAutoUpdate = &v
	}
	if strings.TrimSpace(override.CNIPURL) != "" {
		out.CNIPURL = strings.TrimSpace(override.CNIPURL)
	}
	if strings.TrimSpace(override.CNIPChecksumURL) != "" {
		out.CNIPChecksumURL = strings.TrimSpace(override.CNIPChecksumURL)
	}
	if override.CNUpstreams != nil {
		out.CNUpstreams = cloneStrings(override.CNUpstreams)
	}
	if override.RemoteUpstreams != nil {
		out.RemoteUpstreams = cloneStrings(override.RemoteUpstreams)
	}
	if override.WarmupPacks != nil {
		out.WarmupPacks = cloneStrings(override.WarmupPacks)
	}
	if override.CustomWarmupDomains != nil {
		out.CustomWarmupDomains = cloneStrings(override.CustomWarmupDomains)
	}
	return out
}

// NormalizeAndValidate fills missing defaults where safe, normalizes upstreams
// and domain lists, and validates all fields.
func (c Config) NormalizeAndValidate() (Config, error) {
	def := DefaultConfig()
	out := c.Clone()

	if out.CNPort == 0 {
		out.CNPort = def.CNPort
	}
	if out.RemotePort == 0 {
		out.RemotePort = def.RemotePort
	}
	if out.CNPort < 1 || out.CNPort > 65535 {
		return out, fmt.Errorf("%w: cn_port %d must be between 1 and 65535", ErrInvalidConfig, out.CNPort)
	}
	if out.RemotePort < 1 || out.RemotePort > 65535 {
		return out, fmt.Errorf("%w: remote_port %d must be between 1 and 65535", ErrInvalidConfig, out.RemotePort)
	}
	if out.CNPort == out.RemotePort {
		return out, fmt.Errorf("%w: cn_port and remote_port must differ (%d)", ErrInvalidConfig, out.CNPort)
	}

	out.APIAddr = strings.TrimSpace(out.APIAddr)
	if out.APIAddr == "" {
		out.APIAddr = def.APIAddr
	}
	host, portStr, err := net.SplitHostPort(out.APIAddr)
	if err != nil || strings.TrimSpace(host) == "" {
		return out, fmt.Errorf("%w: invalid api_addr %q (expected host:port)", ErrInvalidConfig, out.APIAddr)
	}
	apiPort, err := strconv.Atoi(portStr)
	if err != nil || apiPort < 1 || apiPort > 65535 {
		return out, fmt.Errorf("%w: invalid api_addr port %q", ErrInvalidConfig, out.APIAddr)
	}

	if out.CacheSizeCN == 0 {
		out.CacheSizeCN = def.CacheSizeCN
	}
	if out.CacheSizeRemote == 0 {
		out.CacheSizeRemote = def.CacheSizeRemote
	}
	if out.CacheSizeCN < 64 || out.CacheSizeCN > 1048576 {
		return out, fmt.Errorf("%w: cache_size_cn %d must be between 64 and 1048576", ErrInvalidConfig, out.CacheSizeCN)
	}
	if out.CacheSizeRemote < 64 || out.CacheSizeRemote > 1048576 {
		return out, fmt.Errorf("%w: cache_size_remote %d must be between 64 and 1048576", ErrInvalidConfig, out.CacheSizeRemote)
	}
	if out.LazyCacheTTL < 0 || out.LazyCacheTTL > 604800 {
		return out, fmt.Errorf("%w: lazy_cache_ttl %d must be between 0 and 604800", ErrInvalidConfig, out.LazyCacheTTL)
	}
	if out.CNFallbackThresholdMs == 0 {
		out.CNFallbackThresholdMs = DefaultCNFallbackThresholdMs
	}
	if out.CNFallbackThresholdMs < 30 || out.CNFallbackThresholdMs > 3000 {
		return out, fmt.Errorf("%w: cn_fallback_threshold_ms %d must be between 30 and 3000", ErrInvalidConfig, out.CNFallbackThresholdMs)
	}

	out.CNIPURL = strings.TrimSpace(out.CNIPURL)
	if out.CNIPURL != "" && !isHTTPURL(out.CNIPURL) {
		return out, fmt.Errorf("%w: cn_ip_url %q must start with http:// or https://", ErrInvalidConfig, out.CNIPURL)
	}
	out.CNIPChecksumURL = strings.TrimSpace(out.CNIPChecksumURL)
	if out.CNIPChecksumURL != "" && !isHTTPURL(out.CNIPChecksumURL) {
		return out, fmt.Errorf("%w: cn_ip_checksum_url %q must start with http:// or https://", ErrInvalidConfig, out.CNIPChecksumURL)
	}

	out.CNUpstreams = sanitizeUpstreams(out.CNUpstreams)
	out.RemoteUpstreams = sanitizeUpstreams(out.RemoteUpstreams)
	if len(out.CNUpstreams) == 0 {
		return out, fmt.Errorf("%w: cn_upstreams must contain at least one upstream", ErrInvalidConfig)
	}
	if len(out.RemoteUpstreams) == 0 {
		return out, fmt.Errorf("%w: remote_upstreams must contain at least one upstream", ErrInvalidConfig)
	}

	out.WarmupPacks = sanitizePackIDs(out.WarmupPacks)
	for _, id := range out.WarmupPacks {
		if _, ok := builtinWarmupPackMap[id]; !ok {
			return out, fmt.Errorf("%w: unknown warmup pack %q", ErrInvalidConfig, id)
		}
	}
	out.CustomWarmupDomains = sanitizeDomains(out.CustomWarmupDomains)

	return out, nil
}

func isHTTPURL(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

// NormalizeUpstream strips any trailing dae outbound suffix ("-> direct", "-> Proxy"),
// quotes, whitespace, and dae-only schemes ("tcp+udp://", "udp://").
func NormalizeUpstream(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if idx := strings.Index(s, "->"); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	s = strings.Trim(s, `"'`)
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}

	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "tcp+udp://"):
		s = s[len("tcp+udp://"):]
	case strings.HasPrefix(lower, "udp://"):
		s = s[len("udp://"):]
	case strings.HasPrefix(lower, "http3://"):
		s = "h3://" + s[len("http3://"):]
	}

	return strings.TrimSpace(s)
}

func sanitizeUpstreams(raw []string) []string {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		u := NormalizeUpstream(item)
		if u == "" {
			continue
		}
		if _, dup := seen[u]; dup {
			continue
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	return out
}

func sanitizePackIDs(raw []string) []string {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		id := strings.ToLower(strings.TrimSpace(item))
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func sanitizeDomains(raw []string) []string {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		d := normalizeDomain(item)
		if d == "" {
			continue
		}
		if _, dup := seen[d]; dup {
			continue
		}
		seen[d] = struct{}{}
		out = append(out, d)
	}
	return out
}

func normalizeDomain(raw string) string {
	d := strings.ToLower(strings.TrimSpace(raw))
	d = strings.Trim(d, `"'`)
	d = strings.TrimSuffix(d, ".")
	return strings.TrimSpace(d)
}

// needsBootstrap returns true for any DoH/DoT/DoQ/H3 upstream or any upstream
// containing a hostname rather than a bare IP address, preventing mosdns from
// falling back to /etc/resolv.conf and causing a resolution loop.
func needsBootstrap(addr string) bool {
	s := strings.TrimSpace(addr)
	lower := strings.ToLower(s)
	for _, prefix := range []string{"https://", "tls://", "quic://", "h3://"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}

	// Strip optional scheme like tcp:// or udp://
	rest := s
	if idx := strings.Index(rest, "://"); idx >= 0 {
		rest = rest[idx+3:]
	}
	// Strip path if any
	if idx := strings.IndexByte(rest, '/'); idx >= 0 {
		rest = rest[:idx]
	}

	host := rest
	if h, _, err := net.SplitHostPort(rest); err == nil {
		host = h
	} else {
		host = strings.TrimPrefix(strings.TrimSuffix(rest, "]"), "[")
	}

	return net.ParseIP(host) == nil
}

// RenderYAML renders a valid mosdns v5.3.4 YAML configuration.
func RenderYAML(cfg Config, cacheDir string) string {
	def := DefaultConfig()
	if cfg.CNPort <= 0 {
		cfg.CNPort = def.CNPort
	}
	if cfg.RemotePort <= 0 {
		cfg.RemotePort = def.RemotePort
	}
	if strings.TrimSpace(cfg.APIAddr) == "" {
		cfg.APIAddr = def.APIAddr
	}
	if cfg.CacheSizeCN <= 0 {
		cfg.CacheSizeCN = def.CacheSizeCN
	}
	if cfg.CacheSizeRemote <= 0 {
		cfg.CacheSizeRemote = def.CacheSizeRemote
	}
	if cfg.LazyCacheTTL < 0 {
		cfg.LazyCacheTTL = def.LazyCacheTTL
	}

	cnUpstreams := sanitizeUpstreams(cfg.CNUpstreams)
	if len(cnUpstreams) == 0 {
		cnUpstreams = def.CNUpstreams
	}
	remoteUpstreams := sanitizeUpstreams(cfg.RemoteUpstreams)
	if len(remoteUpstreams) == 0 {
		remoteUpstreams = def.RemoteUpstreams
	}

	rawCacheDir := strings.TrimSpace(cacheDir)
	if rawCacheDir == "" {
		rawCacheDir = filepath.Join(DefaultDataDir, "mosdns")
	}
	cdir := filepath.ToSlash(rawCacheDir)
	cnDump := path.Join(cdir, cacheCNFilename)
	remoteDump := path.Join(cdir, cacheRemoteFilename)
	cnIPPath := path.Join(cdir, cnIPFilename)

	cnGuardActive := false
	if cfg.CNIPGuardEnabled() {
		if info, err := os.Stat(filepath.Join(rawCacheDir, cnIPFilename)); err == nil && !info.IsDir() && info.Size() > 0 {
			cnGuardActive = true
		}
	}

	threshold := cfg.CNFallbackThresholdMs
	if threshold <= 0 {
		threshold = DefaultCNFallbackThresholdMs
	}

	cnConcurrent := forwardConcurrent(len(cnUpstreams))
	remoteConcurrent := forwardConcurrent(len(remoteUpstreams))

	var sb strings.Builder
	sb.WriteString("log:\n")
	sb.WriteString("  level: warn\n")
	sb.WriteString("api:\n")
	fmt.Fprintf(&sb, "  http: %s\n", strconv.Quote(strings.TrimSpace(cfg.APIAddr)))
	sb.WriteString("plugins:\n")

	// cache_cn
	sb.WriteString("  - tag: cache_cn\n")
	sb.WriteString("    type: cache\n")
	sb.WriteString("    args:\n")
	fmt.Fprintf(&sb, "      size: %d\n", cfg.CacheSizeCN)
	fmt.Fprintf(&sb, "      lazy_cache_ttl: %d\n", cfg.LazyCacheTTL)
	fmt.Fprintf(&sb, "      dump_file: %s\n", cnDump)
	fmt.Fprintf(&sb, "      dump_interval: %d\n", DefaultDumpInterval)

	// cache_remote
	sb.WriteString("  - tag: cache_remote\n")
	sb.WriteString("    type: cache\n")
	sb.WriteString("    args:\n")
	fmt.Fprintf(&sb, "      size: %d\n", cfg.CacheSizeRemote)
	fmt.Fprintf(&sb, "      lazy_cache_ttl: %d\n", cfg.LazyCacheTTL)
	fmt.Fprintf(&sb, "      dump_file: %s\n", remoteDump)
	fmt.Fprintf(&sb, "      dump_interval: %d\n", DefaultDumpInterval)

	// forward_cn
	writeForwardPlugin(&sb, "forward_cn", cnConcurrent, cnUpstreams)

	// forward_remote
	writeForwardPlugin(&sb, "forward_remote", remoteConcurrent, remoteUpstreams)

	if cnGuardActive {
		// cn_ip: China IP list + private/reserved IPv4 CIDRs for anti-pollution verification
		sb.WriteString("  - tag: cn_ip\n")
		sb.WriteString("    type: ip_set\n")
		sb.WriteString("    args:\n")
		sb.WriteString("      files:\n")
		fmt.Fprintf(&sb, "        - %s\n", strconv.Quote(cnIPPath))
		sb.WriteString("      ips:\n")
		for _, cidr := range []string{
			"10.0.0.0/8",
			"100.64.0.0/10",
			"127.0.0.0/8",
			"169.254.0.0/16",
			"172.16.0.0/12",
			"192.168.0.0/16",
		} {
			fmt.Fprintf(&sb, "        - %s\n", strconv.Quote(cidr))
		}

		// query_cn_verified: accept CN response only when resp_ip matches cn_ip; otherwise drop_resp
		sb.WriteString("  - tag: query_cn_verified\n")
		sb.WriteString("    type: sequence\n")
		sb.WriteString("    args:\n")
		sb.WriteString("      - exec: $forward_cn\n")
		sb.WriteString("      - matches: resp_ip $cn_ip\n")
		sb.WriteString("        exec: accept\n")
		sb.WriteString("      - exec: drop_resp\n")

		// fallback_cn: fall back to forward_remote when CN response is polluted or exceeds threshold
		sb.WriteString("  - tag: fallback_cn\n")
		sb.WriteString("    type: fallback\n")
		sb.WriteString("    args:\n")
		sb.WriteString("      primary: query_cn_verified\n")
		sb.WriteString("      secondary: forward_remote\n")
		fmt.Fprintf(&sb, "      threshold: %d\n", threshold)
		sb.WriteString("      always_standby: false\n")
	}

	// seq_cn
	sb.WriteString("  - tag: seq_cn\n")
	sb.WriteString("    type: sequence\n")
	sb.WriteString("    args:\n")
	sb.WriteString("      - exec: $cache_cn\n")
	sb.WriteString("      - matches: has_resp\n")
	sb.WriteString("        exec: accept\n")
	if cnGuardActive {
		sb.WriteString("      - exec: $fallback_cn\n")
	} else {
		sb.WriteString("      - exec: $forward_cn\n")
	}

	// seq_remote
	sb.WriteString("  - tag: seq_remote\n")
	sb.WriteString("    type: sequence\n")
	sb.WriteString("    args:\n")
	sb.WriteString("      - exec: $cache_remote\n")
	sb.WriteString("      - matches: has_resp\n")
	sb.WriteString("        exec: accept\n")
	sb.WriteString("      - exec: $forward_remote\n")

	// servers
	cnListen := fmt.Sprintf("127.0.0.1:%d", cfg.CNPort)
	remoteListen := fmt.Sprintf("127.0.0.1:%d", cfg.RemotePort)

	writeServerPlugin(&sb, "udp_cn", "udp_server", "seq_cn", cnListen)
	writeServerPlugin(&sb, "tcp_cn", "tcp_server", "seq_cn", cnListen)
	writeServerPlugin(&sb, "udp_remote", "udp_server", "seq_remote", remoteListen)
	writeServerPlugin(&sb, "tcp_remote", "tcp_server", "seq_remote", remoteListen)

	return sb.String()
}

func forwardConcurrent(n int) int {
	if n < 1 {
		return 1
	}
	if n > 3 {
		return 3
	}
	return n
}

func writeForwardPlugin(sb *strings.Builder, tag string, concurrent int, upstreams []string) {
	fmt.Fprintf(sb, "  - tag: %s\n", tag)
	sb.WriteString("    type: forward\n")
	sb.WriteString("    args:\n")
	fmt.Fprintf(sb, "      concurrent: %d\n", concurrent)
	sb.WriteString("      upstreams:\n")
	for _, u := range upstreams {
		fmt.Fprintf(sb, "        - addr: %s\n", strconv.Quote(u))
		if needsBootstrap(u) {
			fmt.Fprintf(sb, "          bootstrap: %s\n", strconv.Quote(DefaultBootstrapDNS))
		}
		if strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "h3://") {
			sb.WriteString("          idle_timeout: 600\n")
		}
	}
}

func writeServerPlugin(sb *strings.Builder, tag, pluginType, entry, listen string) {
	fmt.Fprintf(sb, "  - tag: %s\n", tag)
	fmt.Fprintf(sb, "    type: %s\n", pluginType)
	sb.WriteString("    args:\n")
	fmt.Fprintf(sb, "      entry: %s\n", entry)
	fmt.Fprintf(sb, "      listen: %s\n", strconv.Quote(listen))
}

// RenderSystemdUnit renders the systemd service unit for honk-mosdns.
func RenderSystemdUnit(binaryPath, yamlPath, cacheDir string) string {
	return fmt.Sprintf(`[Unit]
Description=honk mosdns v5 local DNS cache engine
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=%s start -c %s -d %s
Restart=on-failure
RestartSec=3s
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
`, filepath.ToSlash(binaryPath), filepath.ToSlash(yamlPath), filepath.ToSlash(cacheDir))
}

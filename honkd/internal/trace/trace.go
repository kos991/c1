package trace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"honkd/internal/auth"
	"honkd/internal/doctor"
)

const (
	DefaultNextTraceBin = "/var/lib/honk/tools/nexttrace"
	DefaultTraceSlots   = 2
	DefaultTraceTimeout = 75 * time.Second
	DefaultNaliTimeout  = 25 * time.Second
	MaxHopsLimit        = 30
	DefaultMaxHops      = 15
	GeoCacheTTL         = 6 * time.Hour
	DNSCacheTTL         = 10 * time.Minute
	SubCacheTTL         = 10 * time.Minute
	maxSubReadBytes     = 8 * 1024 * 1024
)

var (
	traceModes = map[string][]string{
		"icmp": {"-4"},
		"tcp":  {"-4", "-T"},
		"udp":  {"-4", "-U"},
	}
	allowedPorts = map[int]bool{
		53:    true,
		80:    true,
		443:   true,
		8080:  true,
		8443:  true,
		20086: true,
	}
	lanIfConfigRe = regexp.MustCompile(`(?m)^\s*lan_interface\s*:\s*['"]?([A-Za-z0-9_.:-]+)['"]?`)
)

// CmdResult holds the output of an external command invocation.
type CmdResult struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
	TimedOut bool
	Err      error
}

// CommandRunner executes a command with optional stdin under ctx.
type CommandRunner func(ctx context.Context, name string, args []string, stdin []byte) CmdResult

// IPv4Resolver resolves a hostname to an IPv4 address string.
type IPv4Resolver func(ctx context.Context, host string) (string, error)

// Config configures the built-in trace & geo handler.
type Config struct {
	Upstream     string
	ConfigDir    string
	LanInterface string
	NextTraceBin string
	Verifier     *auth.Verifier
	HTTPClient   *http.Client
	TraceSlots   int
	TraceTimeout time.Duration
	RunCommand   CommandRunner
	ResolveIPv4  IPv4Resolver
	FileExists   func(string) bool
}

type geoCacheEntry struct {
	ts   time.Time
	data GeoInfo
}

type dnsCacheEntry struct {
	ts time.Time
	ip string
}

type subCacheKey struct {
	url string
	ua  string
}

type subCacheEntry struct {
	ts    time.Time
	hosts map[string]string
}

// Handler serves /sys/trace/* endpoints.
type Handler struct {
	cfg          Config
	client       *http.Client
	subClient    *http.Client
	slots        chan struct{}
	traceTimeout time.Duration
	runCmd       CommandRunner
	resolveIPv4  IPv4Resolver
	fileExists   func(string) bool

	geoMu    sync.Mutex
	geoCache map[string]geoCacheEntry
	dnsCache map[string]dnsCacheEntry

	subMu    sync.Mutex
	subCache map[subCacheKey]subCacheEntry
}

// New creates a new trace Handler.
func New(cfg Config) *Handler {
	cfg.Upstream = strings.TrimRight(strings.TrimSpace(cfg.Upstream), "/")
	if strings.TrimSpace(cfg.ConfigDir) == "" {
		cfg.ConfigDir = "/etc/honk"
	}
	if strings.TrimSpace(cfg.NextTraceBin) == "" {
		cfg.NextTraceBin = DefaultNextTraceBin
	}
	if cfg.Verifier == nil {
		cfg.Verifier = auth.NewVerifier(cfg.Upstream, 10*time.Second)
	}
	slots := cfg.TraceSlots
	if slots <= 0 {
		slots = DefaultTraceSlots
	}
	traceTimeout := cfg.TraceTimeout
	if traceTimeout <= 0 {
		traceTimeout = DefaultTraceTimeout
	}

	apiClient := cfg.HTTPClient
	if apiClient == nil {
		apiClient = &http.Client{Timeout: 8 * time.Second}
	}
	subClient := cfg.HTTPClient
	if subClient == nil {
		subClient = &http.Client{Timeout: 12 * time.Second}
	}

	runCmd := cfg.RunCommand
	if runCmd == nil {
		runCmd = defaultCommandRunner
	}
	resolveFn := cfg.ResolveIPv4
	if resolveFn == nil {
		resolveFn = defaultIPv4Resolver
	}
	existsFn := cfg.FileExists
	if existsFn == nil {
		existsFn = func(p string) bool {
			_, err := os.Stat(p)
			return err == nil
		}
	}

	return &Handler{
		cfg:          cfg,
		client:       apiClient,
		subClient:    subClient,
		slots:        make(chan struct{}, slots),
		traceTimeout: traceTimeout,
		runCmd:       runCmd,
		resolveIPv4:  resolveFn,
		fileExists:   existsFn,
		geoCache:     make(map[string]geoCacheEntry),
		dnsCache:     make(map[string]dnsCacheEntry),
		subCache:     make(map[subCacheKey]subCacheEntry),
	}
}

// Register mounts /sys/trace/* routes onto mux.
func (h *Handler) Register(mux *http.ServeMux) {
	protect := h.cfg.Verifier.Middleware

	mux.HandleFunc("/sys/trace/healthz", h.handleHealthz)
	mux.Handle("/sys/trace/devices", protect(http.HandlerFunc(h.handleDevices)))
	mux.Handle("/sys/trace/geo", protect(http.HandlerFunc(h.handleGeo)))
	mux.Handle("/sys/trace/target", protect(http.HandlerFunc(h.handleTarget)))
	mux.Handle("/sys/trace/run", protect(http.HandlerFunc(h.handleRun)))
}

func defaultCommandRunner(ctx context.Context, name string, args []string, stdin []byte) CmdResult {
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	res := CmdResult{
		Stdout: stdout.Bytes(),
		Stderr: stderr.Bytes(),
		Err:    err,
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		res.TimedOut = true
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		} else {
			res.ExitCode = -1
		}
	}
	return res
}

func defaultIPv4Resolver(ctx context.Context, host string) (string, error) {
	addrs, err := net.DefaultResolver.LookupIP(ctx, "ip4", host)
	if err != nil {
		return "", err
	}
	for _, a := range addrs {
		if v4 := a.To4(); v4 != nil {
			return v4.String(), nil
		}
	}
	return "", errors.New("no ipv4 address found")
}

func (h *Handler) nexttracePath() string {
	if h.fileExists(h.cfg.NextTraceBin) {
		return h.cfg.NextTraceBin
	}
	if h.cfg.NextTraceBin == DefaultNextTraceBin && h.fileExists("/usr/local/bin/nexttrace") {
		return "/usr/local/bin/nexttrace"
	}
	return h.cfg.NextTraceBin
}

func (h *Handler) hasNextTrace() bool {
	if h.fileExists(h.cfg.NextTraceBin) {
		return true
	}
	if h.cfg.NextTraceBin == DefaultNextTraceBin && h.fileExists("/usr/local/bin/nexttrace") {
		return true
	}
	return false
}

func (h *Handler) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"nexttrace": h.hasNextTrace(),
	})
}

// Device represents a LAN neighbor IP/MAC entry.
type Device struct {
	IP  string `json:"ip"`
	MAC string `json:"mac"`
}

func (h *Handler) resolveLanInterface() string {
	if iface := strings.TrimSpace(h.cfg.LanInterface); iface != "" {
		return iface
	}
	// Check <ConfigDir>/config.dae for configured lan_interface before probing host interfaces.
	if h.cfg.ConfigDir != "" {
		if data, err := os.ReadFile(filepath.Join(h.cfg.ConfigDir, "config.dae")); err == nil {
			if m := lanIfConfigRe.FindStringSubmatch(string(data)); m != nil {
				iface := strings.TrimSpace(m[1])
				if iface != "" && iface != "lo" {
					return iface
				}
			}
		}
	}
	if detected := strings.TrimSpace(doctor.DetectPrimaryLANInterface()); detected != "" && detected != "eth0" {
		return detected
	}
	return ""
}

// ListDevices queries `ip -json neigh show` on the configured/auto-detected LAN interface,
// falling back to all non-loopback interfaces if unspecified or if dev lookup fails.
func (h *Handler) ListDevices(ctx context.Context) ([]Device, error) {
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	iface := h.resolveLanInterface()
	var res CmdResult
	if iface != "" {
		res = h.runCmd(qctx, "ip", []string{"-json", "neigh", "show", "dev", iface}, nil)
		if res.Err != nil || res.ExitCode != 0 {
			// Fall back to all non-loopback interfaces if the specific interface lookup fails.
			res = h.runCmd(qctx, "ip", []string{"-json", "neigh", "show"}, nil)
		}
	} else {
		res = h.runCmd(qctx, "ip", []string{"-json", "neigh", "show"}, nil)
	}

	if res.ExitCode != 0 || res.Err != nil {
		if len(bytes.TrimSpace(res.Stdout)) == 0 {
			if res.Err != nil {
				return nil, res.Err
			}
			return []Device{}, nil
		}
	}

	raw := bytes.TrimSpace(res.Stdout)
	if len(raw) == 0 {
		return []Device{}, nil
	}

	var entries []struct {
		Dst    string `json:"dst"`
		LLAddr string `json:"lladdr"`
		Dev    string `json:"dev"`
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, err
	}

	devices := make([]Device, 0, len(entries))
	for _, entry := range entries {
		if strings.EqualFold(entry.Dev, "lo") {
			continue
		}
		if entry.Dst != "" && entry.LLAddr != "" && strings.Contains(entry.LLAddr, ":") && strings.Contains(entry.Dst, ".") {
			devices = append(devices, Device{
				IP:  entry.Dst,
				MAC: strings.ToLower(entry.LLAddr),
			})
		}
	}
	return devices, nil
}

func (h *Handler) handleDevices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	devices, err := h.ListDevices(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": devices})
}

func (h *Handler) handleGeo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	token := auth.ExtractToken(r)
	ref := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("refresh")))
	forceRefresh := ref == "1" || ref == "true" || ref == "yes"

	res, err := h.NodesGeo(r.Context(), token, forceRefresh)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "geo_lookup_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": res})
}

func (h *Handler) handleTarget(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	token := auth.ExtractToken(r)
	nodeID := r.URL.Query().Get("node_id")

	target, err := h.NodeTarget(r.Context(), token, nodeID)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "target_lookup_failed"})
		return
	}
	var out any
	if target != "" {
		out = target
	}
	writeJSON(w, http.StatusOK, map[string]any{"target": out})
}

type validationError struct {
	code string
}

func (e *validationError) Error() string { return e.code }

var errTraceTimeout = errors.New("trace_timeout")

func (h *Handler) handleRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	q := r.URL.Query()
	target := strings.TrimSpace(q.Get("target"))
	mode := strings.TrimSpace(q.Get("mode"))
	if mode == "" {
		mode = "icmp"
	}
	portRaw := strings.TrimSpace(q.Get("port"))
	hopsRaw := strings.TrimSpace(q.Get("hops"))

	if !ValidTarget(target) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_target"})
		return
	}
	if _, ok := traceModes[mode]; !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_mode"})
		return
	}

	var port *int
	if mode == "tcp" || mode == "udp" {
		if !isASCIIAllDigits(portRaw) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "port_required"})
			return
		}
		p, err := strconv.Atoi(portRaw)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "port_required"})
			return
		}
		port = &p
	}

	maxHops := DefaultMaxHops
	if hopsRaw != "" {
		if parsed, err := strconv.Atoi(hopsRaw); err == nil {
			if parsed < 1 {
				parsed = 1
			} else if parsed > MaxHopsLimit {
				parsed = MaxHopsLimit
			}
			maxHops = parsed
		}
	}

	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "trace_busy"})
		return
	}

	res, err := h.RunTrace(r.Context(), target, mode, port, maxHops)
	if err != nil {
		var ve *validationError
		if errors.As(err, &ve) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": ve.code})
			return
		}
		if errors.Is(err, errTraceTimeout) {
			writeJSON(w, http.StatusGatewayTimeout, map[string]any{"error": "trace_timeout"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "trace_failed"})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func isASCIIAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// RunTrace executes nexttrace with strict validation and timeout.
func (h *Handler) RunTrace(ctx context.Context, target, mode string, port *int, maxHops int) (*TraceResult, error) {
	modeFlags, ok := traceModes[mode]
	if !ValidTarget(target) || !ok || maxHops < 1 || maxHops > MaxHopsLimit {
		return nil, &validationError{code: "invalid_trace_options"}
	}

	args := append([]string{}, modeFlags...)
	if mode == "tcp" || mode == "udp" {
		if port == nil || !allowedPorts[*port] {
			return nil, &validationError{code: "port not allowed"}
		}
		args = append(args, "-p", strconv.Itoa(*port))
	}
	args = append(args, "-m", strconv.Itoa(maxHops), "-q", "1", "--raw", "--show-ips", target)

	tctx, cancel := context.WithTimeout(ctx, h.traceTimeout)
	defer cancel()

	res := h.runCmd(tctx, h.nexttracePath(), args, nil)
	if res.TimedOut || errors.Is(tctx.Err(), context.DeadlineExceeded) {
		return nil, errTraceTimeout
	}

	raw := string(res.Stdout)
	if strings.TrimSpace(raw) == "" {
		msg := strings.TrimSpace(string(res.Stderr))
		if len(msg) > 400 {
			msg = msg[:400]
		}
		if msg == "" {
			msg = "empty output"
		}
		return nil, errors.New(msg)
	}

	hops, mapURL := ParseRaw(raw)
	if len(hops) == 0 {
		return nil, errors.New("no hops parsed")
	}

	reached := false
	for _, hop := range hops {
		if hop.IP != nil && *hop.IP == target {
			reached = true
			break
		}
	}

	lastHop := hops[len(hops)-1].Hop
	reason := "unknown"
	switch {
	case reached:
		reason = "destination_reached"
	case res.ExitCode != 0:
		reason = "process_failed"
	case lastHop >= maxHops:
		reason = "max_hops"
	}

	var portOut *int
	if port != nil {
		p := *port
		portOut = &p
	}

	return &TraceResult{
		Target: target,
		Mode:   mode,
		Port:   portOut,
		Hops:   hops,
		Stop:   StopInfo{Hop: lastHop, Reason: reason},
		Map:    mapURL,
	}, nil
}

// ResolveIPv4 returns an IPv4 address for host with a 10-minute in-memory cache.
func (h *Handler) ResolveIPv4(ctx context.Context, host string) string {
	if host == "" {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil && !strings.Contains(host, ":") {
			return v4.String()
		}
		return ""
	}

	now := time.Now()
	h.geoMu.Lock()
	if cached, ok := h.dnsCache[host]; ok && now.Sub(cached.ts) < DNSCacheTTL {
		h.geoMu.Unlock()
		return cached.ip
	}
	h.geoMu.Unlock()

	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ip, err := h.resolveIPv4(rctx, host)
	if err != nil || ip == "" {
		return ""
	}

	h.geoMu.Lock()
	h.dnsCache[host] = dnsCacheEntry{ts: now, ip: ip}
	h.geoMu.Unlock()
	return ip
}

func (h *Handler) runNaliBatch(ctx context.Context, ips []string) map[string]GeoInfo {
	if len(ips) == 0 {
		return map[string]GeoInfo{}
	}
	nctx, cancel := context.WithTimeout(ctx, DefaultNaliTimeout)
	defer cancel()

	payload := []byte(strings.Join(ips, "\n") + "\n")
	res := h.runCmd(nctx, h.nexttracePath(), []string{"--nali", "--no-color", "-g", "cn"}, payload)

	parsed := make(map[string]GeoInfo, len(ips))
	for _, line := range strings.Split(string(res.Stdout), "\n") {
		ip, info := ParseNaliLine(line)
		if ip != "" && info != nil {
			parsed[ip] = *info
		}
	}
	return parsed
}

// BatchLookupGeo resolves IP geolocation via `nexttrace --nali --no-color -g cn`
// with a 6-hour cache and individual retry for up to 8 dropped IPs.
func (h *Handler) BatchLookupGeo(ctx context.Context, ips []string, forceRefresh bool) map[string]GeoInfo {
	now := time.Now()
	result := make(map[string]GeoInfo, len(ips))
	var missing []string
	seenMissing := make(map[string]bool)

	h.geoMu.Lock()
	for _, ip := range ips {
		if ip == "" {
			continue
		}
		if !forceRefresh {
			if cached, ok := h.geoCache[ip]; ok && now.Sub(cached.ts) < GeoCacheTTL {
				result[ip] = cached.data
				continue
			}
		}
		if !seenMissing[ip] {
			seenMissing[ip] = true
			missing = append(missing, ip)
		}
	}
	h.geoMu.Unlock()

	if len(missing) > 0 {
		parsed := h.runNaliBatch(ctx, missing)
		var stillMissing []string
		for _, ip := range missing {
			if _, ok := parsed[ip]; !ok {
				stillMissing = append(stillMissing, ip)
			}
		}
		if len(stillMissing) > 8 {
			stillMissing = stillMissing[:8]
		}
		for _, ip := range stillMissing {
			single := h.runNaliBatch(ctx, []string{ip})
			if info, ok := single[ip]; ok {
				parsed[ip] = info
			}
		}

		h.geoMu.Lock()
		for ip, info := range parsed {
			h.geoCache[ip] = geoCacheEntry{ts: now, data: info}
			result[ip] = info
		}
		h.geoMu.Unlock()
	}

	return result
}

type honkNode struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	Address  string `json:"address"`
	Server   string `json:"server"`
	Host     string `json:"host"`
}

func (h *Handler) fetchHonkNodes(ctx context.Context, token string) ([]honkNode, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.cfg.Upstream+"/api/v1/nodes", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	resp, err := h.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("upstream /api/v1/nodes returned %d", resp.StatusCode)
	}

	var payload struct {
		Nodes []honkNode `json:"nodes"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	return payload.Nodes, nil
}

func (h *Handler) fetchSubscriptionHosts(ctx context.Context, subURL, ua string, forceRefresh bool) map[string]string {
	key := subCacheKey{url: subURL, ua: ua}
	now := time.Now()
	var cachedHosts map[string]string

	h.subMu.Lock()
	if cached, ok := h.subCache[key]; ok {
		cachedHosts = cached.hosts
		if !forceRefresh && now.Sub(cached.ts) < SubCacheTTL {
			h.subMu.Unlock()
			return cachedHosts
		}
	}
	h.subMu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, subURL, nil)
	if err != nil {
		return cachedHosts
	}
	if ua == "" {
		ua = "mihomo/1.19.9"
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "*/*")

	resp, err := h.subClient.Do(req)
	if err != nil {
		return cachedHosts
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSubReadBytes))
	if err != nil {
		return cachedHosts
	}
	parsed := ParseSubscriptionBody(string(raw))

	h.subMu.Lock()
	h.subCache[key] = subCacheEntry{ts: time.Now(), hosts: parsed}
	h.subMu.Unlock()
	return parsed
}

// FetchConfigNodeHosts fetches `/api/v1/config` from upstream, parses inline `node`
// and `subscription` blocks, fetches subscriptions, and merges hosts (inline wins).
func (h *Handler) FetchConfigNodeHosts(ctx context.Context, token string, forceRefresh bool) map[string]string {
	hosts := make(map[string]string)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.cfg.Upstream+"/api/v1/config", nil)
	if err != nil {
		return hosts
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	resp, err := h.client.Do(req)
	if err != nil {
		return hosts
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return hosts
	}

	var cfg struct {
		Sources []struct {
			Content string `json:"content"`
		} `json:"sources"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&cfg); err != nil {
		return hosts
	}

	contents := make([]string, 0, len(cfg.Sources))
	for _, src := range cfg.Sources {
		contents = append(contents, src.Content)
	}
	inlineHosts, subSpecs := ParseConfigSources(contents)

	for _, spec := range subSpecs {
		subHosts := h.fetchSubscriptionHosts(ctx, spec.URL, spec.UA, forceRefresh)
		for k, v := range subHosts {
			hosts[k] = v
		}
	}
	// Inline nodes take precedence over subscription nodes on name collision.
	for k, v := range inlineHosts {
		hosts[k] = v
	}
	return hosts
}

func resolveNodeHost(node honkNode, configHosts map[string]string) string {
	for _, v := range []string{node.Address, node.Server, node.Host} {
		if ValidTarget(v) {
			return v
		}
	}
	if configHosts != nil {
		if host, ok := configHosts[node.Name]; ok && host != "" {
			return host
		}
		if trimmed := strings.TrimSpace(node.Name); trimmed != "" {
			if host, ok := configHosts[trimmed]; ok && host != "" {
				return host
			}
		}
	}
	return ""
}

// NodeTarget resolves the target hostname/IP for a specific node_id.
func (h *Handler) NodeTarget(ctx context.Context, token, nodeID string) (string, error) {
	configHosts := h.FetchConfigNodeHosts(ctx, token, false)
	nodes, err := h.fetchHonkNodes(ctx, token)
	if err != nil {
		return "", err
	}
	for _, node := range nodes {
		if node.ID != nodeID {
			continue
		}
		if host := resolveNodeHost(node, configHosts); host != "" {
			return host, nil
		}
	}
	return "", nil
}

// NodesGeo resolves geolocation metadata for all non-direct/non-block honk-core nodes.
func (h *Handler) NodesGeo(ctx context.Context, token string, forceRefresh bool) (map[string]NodeGeoItem, error) {
	nodes, err := h.fetchHonkNodes(ctx, token)
	if err != nil {
		return nil, err
	}
	configHosts := h.FetchConfigNodeHosts(ctx, token, forceRefresh)

	type entry struct {
		id   string
		name string
		host string
		ip   string
	}
	var entries []entry
	var ips []string

	for _, node := range nodes {
		proto := strings.ToLower(node.Protocol)
		if proto == "direct" || proto == "block" {
			continue
		}
		host := resolveNodeHost(node, configHosts)
		if node.ID == "" || host == "" {
			continue
		}
		ip := h.ResolveIPv4(ctx, host)
		entries = append(entries, entry{id: node.ID, name: node.Name, host: host, ip: ip})
		if ip != "" {
			ips = append(ips, ip)
		}
	}

	geoByIP := h.BatchLookupGeo(ctx, ips, forceRefresh)
	out := make(map[string]NodeGeoItem, len(entries))
	for _, e := range entries {
		if e.ip == "" {
			continue
		}
		if info, ok := geoByIP[e.ip]; ok {
			out[e.id] = NodeGeoItem{
				GeoInfo: info,
				Name:    e.name,
				Host:    e.host,
			}
		}
	}
	return out, nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

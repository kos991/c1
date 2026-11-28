package mosdns

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"honkd/internal/bundle"
	"honkd/internal/service"
)

// Runner executes a command and returns combined stdout/stderr output.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// ServiceController controls a systemd service unit (satisfied by *service.Manager).
type ServiceController interface {
	Do(ctx context.Context, action string) (service.ActionResult, error)
}

// CacheFileInfo describes one mosdns persistent cache dump file on disk.
type CacheFileInfo struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	Exists     bool   `json:"exists"`
	SizeBytes  int64  `json:"size_bytes"`
	ModifiedAt string `json:"modified_at,omitempty"`
}

// Status reports the full runtime and configuration state of the mosdns backend engine.
type Status struct {
	Enabled        bool            `json:"enabled"`
	Installed      bool            `json:"installed"`
	BinaryPath     string          `json:"binary_path"`
	Version        string          `json:"version,omitempty"`
	ServiceActive  bool            `json:"service_active"`
	ServiceState   string          `json:"service_state"`
	HonkLinked     bool            `json:"honk_linked"`
	Config         Config          `json:"config"`
	CNIP           CNIPStatus      `json:"cn_ip"`
	CacheFiles     []CacheFileInfo `json:"cache_files"`
	AvailablePacks []WarmupPack    `json:"available_packs"`
}

// FormatText returns a concise human-readable summary of mosdns engine status.
func (s Status) FormatText() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "mosdns DNS Engine Status\n")
	sb.WriteString(strings.Repeat("-", 48) + "\n")
	fmt.Fprintf(&sb, "Enabled:        %v\n", s.Enabled)
	fmt.Fprintf(&sb, "Installed:      %v (%s)\n", s.Installed, s.BinaryPath)
	if s.Version != "" {
		fmt.Fprintf(&sb, "Version:        %s\n", s.Version)
	}
	fmt.Fprintf(&sb, "Service:        %s (active=%v)\n", s.ServiceState, s.ServiceActive)
	fmt.Fprintf(&sb, "Honk Linked:    %v\n", s.HonkLinked)
	fmt.Fprintf(&sb, "Listen Ports:   CN=127.0.0.1:%d, Remote=127.0.0.1:%d\n", s.Config.CNPort, s.Config.RemotePort)
	fmt.Fprintf(&sb, "API Address:    %s\n", s.Config.APIAddr)
	fmt.Fprintf(&sb, "CN Upstreams:   %s\n", strings.Join(s.Config.CNUpstreams, ", "))
	fmt.Fprintf(&sb, "Remote Upstr.:  %s\n", strings.Join(s.Config.RemoteUpstreams, ", "))
	if s.CNIP.Exists {
		fmt.Fprintf(&sb, "CN IP List:     %d entries (%d bytes, guard_active=%v, updated %s)\n",
			s.CNIP.EntryCount, s.CNIP.SizeBytes, s.CNIP.GuardActive, s.CNIP.ModifiedAt)
	} else {
		fmt.Fprintf(&sb, "CN IP List:     not downloaded (guard_active=%v)\n", s.CNIP.GuardActive)
	}
	for _, cf := range s.CacheFiles {
		if cf.Exists {
			fmt.Fprintf(&sb, "Cache File:     %s (%d bytes, updated %s)\n", cf.Name, cf.SizeBytes, cf.ModifiedAt)
		} else {
			fmt.Fprintf(&sb, "Cache File:     %s (not created yet)\n", cf.Name)
		}
	}
	return sb.String()
}

// ManagerOptions configures a mosdns lifecycle Manager.
type ManagerOptions struct {
	ConfigDir       string
	DataDir         string
	BinaryPath      string
	SystemdDir      string
	ServiceName     string
	HonkServiceName string
	WarmupTarget    string
	WarmupTimeout   time.Duration
	HonkServiceMgr  ServiceController
	HTTPClient      *http.Client
	Runner          Runner
	LookPath        func(string) (string, error)
	BundleExtractor func(bundle.ExtractOptions) ([]bundle.ExtractStep, error)
}

// Manager manages mosdns v5 installation, configuration, systemd lifecycle,
// 40-dns.dae integration/rollback, cache flushing, and cache warmup.
type Manager struct {
	mu               sync.Mutex
	configDir        string
	dataDir          string
	binaryPath       string
	systemdDir       string
	serviceUnit      string
	honkServiceName  string
	warmupTarget     string
	warmupTimeout    time.Duration
	honkServiceMgr   ServiceController
	httpClient       *http.Client
	customHTTPClient bool
	run              Runner
	lookPath         func(string) (string, error)
	bundleExtractor  func(bundle.ExtractOptions) ([]bundle.ExtractStep, error)
}

// NewManager creates a Manager with production defaults filled in for omitted options.
func NewManager(opts ManagerOptions) *Manager {
	cfgDir := strings.TrimSpace(opts.ConfigDir)
	if cfgDir == "" {
		cfgDir = DefaultConfigDir
	}
	dataDir := strings.TrimSpace(opts.DataDir)
	if dataDir == "" {
		dataDir = DefaultDataDir
	}
	binPath := strings.TrimSpace(opts.BinaryPath)
	if binPath == "" {
		binPath = DefaultBinaryPath
	}
	systemdDir := strings.TrimSpace(opts.SystemdDir)
	if systemdDir == "" {
		systemdDir = DefaultSystemdDir
	}
	svcName := strings.TrimSpace(opts.ServiceName)
	if svcName == "" {
		svcName = DefaultServiceName
	}
	honkSvcName := strings.TrimSpace(opts.HonkServiceName)
	if honkSvcName == "" {
		honkSvcName = DefaultHonkServiceName
	}
	warmupTarget := strings.TrimSpace(opts.WarmupTarget)
	if warmupTarget == "" {
		warmupTarget = DefaultWarmupTarget
	}
	warmupTimeout := opts.WarmupTimeout
	if warmupTimeout <= 0 {
		warmupTimeout = warmupQueryTimout
	}

	honkMgr := opts.HonkServiceMgr
	if honkMgr == nil {
		honkMgr = service.NewManager(honkSvcName)
	}
	httpClient := opts.HTTPClient
	customHTTPClient := httpClient != nil
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 5 * time.Second}
	}
	runner := opts.Runner
	if runner == nil {
		runner = defaultRunner
	}
	lookPath := opts.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}

	return &Manager{
		configDir:        cfgDir,
		dataDir:          dataDir,
		binaryPath:       binPath,
		systemdDir:       systemdDir,
		serviceUnit:      service.NormalizeUnit(svcName),
		honkServiceName:  honkSvcName,
		warmupTarget:     warmupTarget,
		warmupTimeout:    warmupTimeout,
		honkServiceMgr:   honkMgr,
		httpClient:       httpClient,
		customHTTPClient: customHTTPClient,
		run:              runner,
		lookPath:         lookPath,
		bundleExtractor:  opts.BundleExtractor,
	}
}

func (m *Manager) yamlPath() string {
	return filepath.Join(m.configDir, mosdnsYAMLFilename)
}

func (m *Manager) statePath() string {
	return filepath.Join(m.configDir, engineStateFilename)
}

func (m *Manager) cacheDir() string {
	return filepath.Join(m.dataDir, "mosdns")
}

func (m *Manager) routingDAEPath() string {
	return filepath.Join(m.configDir, "config.d", daeRoutingFilename)
}

func (m *Manager) daeDNSPath() string {
	return filepath.Join(m.configDir, "config.d", daeDNSFilename)
}

func (m *Manager) daeBackupPath() string {
	return filepath.Join(m.configDir, "config.d", daeDNSBackupFilename)
}

func (m *Manager) unitPath() string {
	return filepath.Join(m.systemdDir, m.serviceUnit)
}

// IsHonkLinked reports whether 40-dns.dae currently points to mosdns.
func (m *Manager) IsHonkLinked() bool {
	raw, err := os.ReadFile(m.daeDNSPath())
	if err != nil {
		return false
	}
	return IsLinkedContent(string(raw))
}

// LoadConfig returns the persisted mosdns Config if present, otherwise initializes
// defaults seeded with upstreams extracted from existing 40-dns.dae.
func (m *Manager) LoadConfig() Config {
	if raw, err := os.ReadFile(m.statePath()); err == nil {
		var cfg Config
		if err := json.Unmarshal(raw, &cfg); err == nil {
			if norm, verr := cfg.NormalizeAndValidate(); verr == nil {
				return norm
			}
			// Merge over defaults if partially populated on disk.
			merged := MergeConfig(DefaultConfig(), cfg)
			if norm, verr := merged.NormalizeAndValidate(); verr == nil {
				return norm
			}
		}
	}
	return m.initDefaultConfigFromDAE()
}

func (m *Manager) initDefaultConfigFromDAE() Config {
	cfg := DefaultConfig()
	daeContent := m.readOriginalDAEContent()
	if daeContent != "" {
		cn, remote := ParseDAEUpstreams(daeContent)
		if len(cn) > 0 {
			cfg.CNUpstreams = cn
		}
		if len(remote) > 0 {
			cfg.RemoteUpstreams = remote
		}
	}
	return cfg
}

func (m *Manager) readOriginalDAEContent() string {
	if raw, err := os.ReadFile(m.daeBackupPath()); err == nil && len(raw) > 0 {
		return string(raw)
	}
	if raw, err := os.ReadFile(m.daeDNSPath()); err == nil && len(raw) > 0 {
		s := string(raw)
		if !IsLinkedContent(s) {
			return s
		}
	}
	return ""
}

func (m *Manager) saveConfig(cfg Config) error {
	if err := os.MkdirAll(filepath.Dir(m.statePath()), 0o755); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal mosdns config: %w", err)
	}
	data = append(data, '\n')
	return writeFileAtomic(m.statePath(), data, 0o644)
}

func (m *Manager) binaryInstalled() bool {
	info, err := os.Stat(m.binaryPath)
	return err == nil && !info.IsDir()
}

func (m *Manager) binaryVersion(ctx context.Context) string {
	if !m.binaryInstalled() {
		return ""
	}
	vctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	out, err := m.run(vctx, m.binaryPath, "version")
	if err != nil && len(out) == 0 {
		return ""
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return ""
}

func (m *Manager) queryServiceState(ctx context.Context) (active bool, state string) {
	if _, err := m.lookPath("systemctl"); err != nil {
		return false, "unavailable"
	}
	sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	out, _ := m.run(sctx, "systemctl", "show", m.serviceUnit, "--property=ActiveState", "--no-pager")
	state = "unknown"
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && k == "ActiveState" && strings.TrimSpace(v) != "" {
			state = strings.TrimSpace(v)
			active = (state == "active")
		}
	}
	return active, state
}

func (m *Manager) cacheFiles() []CacheFileInfo {
	dir := m.cacheDir()
	names := []string{cacheCNFilename, cacheRemoteFilename}
	out := make([]CacheFileInfo, 0, len(names))
	for _, name := range names {
		p := filepath.Join(dir, name)
		cf := CacheFileInfo{
			Name: name,
			Path: p,
		}
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			cf.Exists = true
			cf.SizeBytes = info.Size()
			cf.ModifiedAt = info.ModTime().UTC().Format(time.RFC3339)
		}
		out = append(out, cf)
	}
	return out
}

// Status returns the current status of the mosdns DNS engine.
func (m *Manager) Status(ctx context.Context) Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.statusLocked(ctx)
}

func (m *Manager) statusLocked(ctx context.Context) Status {
	installed := m.binaryInstalled()
	version := ""
	if installed {
		version = m.binaryVersion(ctx)
	}
	active, state := m.queryServiceState(ctx)
	linked := m.IsHonkLinked()
	cfg := m.LoadConfig()

	return Status{
		Enabled:        active && linked,
		Installed:      installed,
		BinaryPath:     m.binaryPath,
		Version:        version,
		ServiceActive:  active,
		ServiceState:   state,
		HonkLinked:     linked,
		Config:         cfg,
		CNIP:           m.cnIPStatus(cfg),
		CacheFiles:     m.cacheFiles(),
		AvailablePacks: AvailableWarmupPacks(),
	}
}

func (m *Manager) ensureBinary() error {
	if m.binaryInstalled() {
		return nil
	}

	opts := bundle.ExtractOptions{
		ConfigDir: m.configDir,
		DataDir:   m.dataDir,
		BinDir:    filepath.Dir(m.binaryPath),
	}

	var extractErr error
	if m.bundleExtractor != nil {
		_, extractErr = m.bundleExtractor(opts)
	} else if bundle.Embedded() {
		_, extractErr = bundle.ExtractAsset("mosdns", opts)
	}

	if m.binaryInstalled() {
		return nil
	}
	if extractErr != nil {
		return fmt.Errorf("%w at %s (extract failed: %v)", ErrBinaryNotFound, m.binaryPath, extractErr)
	}
	return fmt.Errorf("%w at %s", ErrBinaryNotFound, m.binaryPath)
}

func (m *Manager) runSystemctl(ctx context.Context, args ...string) (string, error) {
	if _, err := m.lookPath("systemctl"); err != nil {
		return "", service.ErrSystemctlUnavailable
	}
	sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	out, err := m.run(sctx, "systemctl", args...)
	text := strings.TrimSpace(string(out))
	if err != nil {
		if text != "" {
			return text, fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, text)
		}
		return text, fmt.Errorf("systemctl %s: %w", strings.Join(args, " "), err)
	}
	return text, nil
}

func (m *Manager) reloadHonkCore(ctx context.Context) error {
	if m.honkServiceMgr == nil {
		return nil
	}
	if _, err := m.honkServiceMgr.Do(ctx, "reload"); err == nil {
		return nil
	}
	if _, err := m.honkServiceMgr.Do(ctx, "restart"); err != nil {
		return fmt.Errorf("reload/restart %s failed: %w", m.honkServiceName, err)
	}
	return nil
}

func validateNonNegativeOverride(c Config) error {
	if c.CNPort < 0 {
		return fmt.Errorf("%w: cn_port must be positive", ErrInvalidConfig)
	}
	if c.RemotePort < 0 {
		return fmt.Errorf("%w: remote_port must be positive", ErrInvalidConfig)
	}
	if c.CacheSizeCN < 0 {
		return fmt.Errorf("%w: cache_size_cn must be positive", ErrInvalidConfig)
	}
	if c.CacheSizeRemote < 0 {
		return fmt.Errorf("%w: cache_size_remote must be positive", ErrInvalidConfig)
	}
	if c.LazyCacheTTL < 0 {
		return fmt.Errorf("%w: lazy_cache_ttl must be non-negative", ErrInvalidConfig)
	}
	return nil
}

// Enable installs/extracts mosdns if needed, generates mosdns.yaml and the
// honk-mosdns systemd unit, starts mosdns, backs up and rewrites 40-dns.dae,
// injects the mosdns bypass rule into 30-routing.dae (if present), and reloads
// honk-core.
func (m *Manager) Enable(ctx context.Context, override *Config) (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// 1. Ensure mosdns binary exists (extract from embedded bundle if needed).
	if err := m.ensureBinary(); err != nil {
		return m.statusLocked(ctx), err
	}

	// 2. Load existing config or seed defaults from 40-dns.dae, merge override, validate & save.
	cfg := m.LoadConfig()
	if override != nil {
		if err := validateNonNegativeOverride(*override); err != nil {
			return m.statusLocked(ctx), err
		}
		cfg = MergeConfig(cfg, *override)
	}
	cfg, err := cfg.NormalizeAndValidate()
	if err != nil {
		return m.statusLocked(ctx), err
	}
	if err := m.saveConfig(cfg); err != nil {
		return m.statusLocked(ctx), err
	}

	// 3. Ensure cache dir exists and write mosdns.yaml.
	if err := os.MkdirAll(m.cacheDir(), 0o755); err != nil {
		return m.statusLocked(ctx), fmt.Errorf("create mosdns cache dir: %w", err)
	}
	yamlContent := RenderYAML(cfg, m.cacheDir())
	if err := writeFileAtomic(m.yamlPath(), []byte(yamlContent), 0o644); err != nil {
		return m.statusLocked(ctx), fmt.Errorf("write mosdns.yaml: %w", err)
	}

	// 4. Write systemd unit, daemon-reload, and start/restart honk-mosdns.
	if err := os.MkdirAll(m.systemdDir, 0o755); err != nil {
		return m.statusLocked(ctx), fmt.Errorf("create systemd dir: %w", err)
	}
	unitContent := RenderSystemdUnit(m.binaryPath, m.yamlPath(), m.cacheDir())
	if err := writeFileAtomic(m.unitPath(), []byte(unitContent), 0o644); err != nil {
		return m.statusLocked(ctx), fmt.Errorf("write systemd unit: %w", err)
	}
	if _, err := m.runSystemctl(ctx, "daemon-reload"); err != nil {
		return m.statusLocked(ctx), err
	}
	wasActive, _ := m.queryServiceState(ctx)
	if wasActive {
		if _, err := m.runSystemctl(ctx, "enable", m.serviceUnit); err != nil {
			return m.statusLocked(ctx), err
		}
		if _, err := m.runSystemctl(ctx, "restart", m.serviceUnit); err != nil {
			return m.statusLocked(ctx), err
		}
	} else {
		if _, err := m.runSystemctl(ctx, "enable", "--now", m.serviceUnit); err != nil {
			return m.statusLocked(ctx), err
		}
	}

	daePath := m.daeDNSPath()
	backupPath := m.daeBackupPath()
	var (
		origExisted   bool
		origBytes     []byte
		daeMode       = os.FileMode(0o600)
		backupCreated bool
		daeWritten    bool
		bypassWritten bool
	)

	rollback := func() {
		if bypassWritten {
			_ = m.removeRoutingBypass()
		}
		if daeWritten {
			if origExisted {
				_ = writeFileAtomic(daePath, origBytes, daeMode)
			} else {
				_ = os.Remove(daePath)
			}
		}
		if backupCreated {
			_ = os.Remove(backupPath)
		}
		if !wasActive {
			_, _ = m.runSystemctl(ctx, "disable", "--now", m.serviceUnit)
		}
	}

	// 5. Backup 40-dns.dae -> 40-dns.dae.pre-mosdns if backup doesn't exist and not already linked.
	var readErr error
	origBytes, readErr = os.ReadFile(daePath)
	origContent := ""
	if readErr == nil {
		origExisted = true
		origContent = string(origBytes)
		if info, serr := os.Stat(daePath); serr == nil {
			daeMode = info.Mode().Perm()
		}
		if _, berr := os.Stat(backupPath); os.IsNotExist(berr) && !IsLinkedContent(origContent) {
			if err := writeFileAtomic(backupPath, origBytes, daeMode); err != nil {
				rollback()
				return m.statusLocked(ctx), fmt.Errorf("backup 40-dns.dae: %w", err)
			}
			backupCreated = true
		}
	} else if !os.IsNotExist(readErr) {
		rollback()
		return m.statusLocked(ctx), fmt.Errorf("read 40-dns.dae: %w", readErr)
	}

	// 6. Rewrite 40-dns.dae to point to mosdns_cn / mosdns_remote.
	if err := os.MkdirAll(filepath.Dir(daePath), 0o755); err != nil {
		rollback()
		return m.statusLocked(ctx), fmt.Errorf("create config.d dir: %w", err)
	}
	rewritten := RewriteDAEForMosdns(origContent, cfg.CNPort, cfg.RemotePort)
	if err := writeFileAtomic(daePath, []byte(rewritten), daeMode); err != nil {
		rollback()
		return m.statusLocked(ctx), fmt.Errorf("write 40-dns.dae: %w", err)
	}
	daeWritten = true

	// 7. Inject mosdns loop-prevention bypass rule into 30-routing.dae if present.
	if err := m.ensureRoutingBypass(); err != nil {
		rollback()
		return m.statusLocked(ctx), err
	}
	bypassWritten = true

	// 8. Reload/restart honk-core.
	if err := m.reloadHonkCore(ctx); err != nil {
		rollback()
		return m.statusLocked(ctx), err
	}

	return m.statusLocked(ctx), nil
}

// Disable restores 40-dns.dae from backup (if present), stops and disables
// honk-mosdns, removes the managed mosdns bypass rule from 30-routing.dae
// (if present), and reloads honk-core.
func (m *Manager) Disable(ctx context.Context) (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// 1. Restore 40-dns.dae.pre-mosdns -> 40-dns.dae if backup exists.
	backupPath := m.daeBackupPath()
	daePath := m.daeDNSPath()
	if backupBytes, err := os.ReadFile(backupPath); err == nil {
		mode := os.FileMode(0o600)
		if info, serr := os.Stat(backupPath); serr == nil {
			mode = info.Mode().Perm()
		}
		if err := os.MkdirAll(filepath.Dir(daePath), 0o755); err != nil {
			return m.statusLocked(ctx), fmt.Errorf("create config.d dir: %w", err)
		}
		if err := writeFileAtomic(daePath, backupBytes, mode); err != nil {
			return m.statusLocked(ctx), fmt.Errorf("restore 40-dns.dae: %w", err)
		}
		if err := os.Remove(backupPath); err != nil && !os.IsNotExist(err) {
			return m.statusLocked(ctx), fmt.Errorf("remove 40-dns.dae backup: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return m.statusLocked(ctx), fmt.Errorf("read 40-dns.dae backup: %w", err)
	}

	// 2. Stop & disable honk-mosdns.
	if out, err := m.runSystemctl(ctx, "disable", "--now", m.serviceUnit); err != nil {
		lout := strings.ToLower(out + " " + err.Error())
		if !strings.Contains(lout, "does not exist") &&
			!strings.Contains(lout, "not loaded") &&
			!strings.Contains(lout, "not-found") {
			return m.statusLocked(ctx), err
		}
	}

	// 3. Remove managed mosdns bypass rule from 30-routing.dae if present.
	if err := m.removeRoutingBypass(); err != nil {
		return m.statusLocked(ctx), err
	}

	// 4. Reload/restart honk-core.
	if err := m.reloadHonkCore(ctx); err != nil {
		return m.statusLocked(ctx), err
	}

	return m.statusLocked(ctx), nil
}

func (m *Manager) ensureRoutingBypass() error {
	routingPath := m.routingDAEPath()
	raw, err := os.ReadFile(routingPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read 30-routing.dae: %w", err)
	}
	updated, changed := EnsureRoutingBypassForMosdns(string(raw))
	if !changed {
		return nil
	}
	mode := os.FileMode(0o600)
	if info, serr := os.Stat(routingPath); serr == nil {
		mode = info.Mode().Perm()
	}
	if err := writeFileAtomic(routingPath, []byte(updated), mode); err != nil {
		return fmt.Errorf("write 30-routing.dae: %w", err)
	}
	return nil
}

func (m *Manager) removeRoutingBypass() error {
	routingPath := m.routingDAEPath()
	raw, err := os.ReadFile(routingPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read 30-routing.dae: %w", err)
	}
	updated, changed := RemoveRoutingBypassForMosdns(string(raw))
	if !changed {
		return nil
	}
	mode := os.FileMode(0o600)
	if info, serr := os.Stat(routingPath); serr == nil {
		mode = info.Mode().Perm()
	}
	if err := writeFileAtomic(routingPath, []byte(updated), mode); err != nil {
		return fmt.Errorf("write 30-routing.dae: %w", err)
	}
	return nil
}

// UpdateConfig validates and persists new mosdns settings, regenerates mosdns.yaml,
// restarts honk-mosdns if active, and updates 40-dns.dae + reloads honk-core if linked
// and listen ports changed.
func (m *Manager) UpdateConfig(ctx context.Context, incoming Config) (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := validateNonNegativeOverride(incoming); err != nil {
		return m.statusLocked(ctx), err
	}

	prev := m.LoadConfig()
	merged := MergeConfig(prev, incoming)
	cfg, err := merged.NormalizeAndValidate()
	if err != nil {
		return m.statusLocked(ctx), err
	}

	if err := m.saveConfig(cfg); err != nil {
		return m.statusLocked(ctx), err
	}

	if err := os.MkdirAll(m.cacheDir(), 0o755); err != nil {
		return m.statusLocked(ctx), fmt.Errorf("create mosdns cache dir: %w", err)
	}
	yamlContent := RenderYAML(cfg, m.cacheDir())
	if err := writeFileAtomic(m.yamlPath(), []byte(yamlContent), 0o644); err != nil {
		return m.statusLocked(ctx), fmt.Errorf("write mosdns.yaml: %w", err)
	}

	if active, _ := m.queryServiceState(ctx); active {
		if _, err := m.runSystemctl(ctx, "restart", m.serviceUnit); err != nil {
			return m.statusLocked(ctx), err
		}
	}

	portsChanged := prev.CNPort != cfg.CNPort || prev.RemotePort != cfg.RemotePort
	if m.IsHonkLinked() && portsChanged {
		daePath := m.daeDNSPath()
		raw, err := os.ReadFile(daePath)
		if err != nil {
			return m.statusLocked(ctx), fmt.Errorf("read 40-dns.dae: %w", err)
		}
		mode := os.FileMode(0o600)
		if info, serr := os.Stat(daePath); serr == nil {
			mode = info.Mode().Perm()
		}
		rewritten := RewriteDAEForMosdns(string(raw), cfg.CNPort, cfg.RemotePort)
		if err := writeFileAtomic(daePath, []byte(rewritten), mode); err != nil {
			return m.statusLocked(ctx), fmt.Errorf("update 40-dns.dae ports: %w", err)
		}
		if err := m.reloadHonkCore(ctx); err != nil {
			return m.statusLocked(ctx), err
		}
	}

	return m.statusLocked(ctx), nil
}

// FlushCache flushes both cache_cn and cache_remote via the mosdns HTTP API.
func (m *Manager) FlushCache(ctx context.Context) ([]string, error) {
	cfg := m.LoadConfig()
	apiAddr := strings.TrimSpace(cfg.APIAddr)
	if apiAddr == "" {
		apiAddr = DefaultAPIAddr
	}
	baseURL := "http://" + strings.TrimPrefix(strings.TrimPrefix(apiAddr, "http://"), "https://")
	baseURL = strings.TrimRight(baseURL, "/")

	plugins := []string{"cache_cn", "cache_remote"}
	var flushed []string
	var errs []string

	for _, tag := range plugins {
		url := fmt.Sprintf("%s/plugins/%s/flush", baseURL, tag)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", tag, err))
			continue
		}
		resp, err := m.httpClient.Do(req)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", tag, err))
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			msg := strings.TrimSpace(string(body))
			if msg != "" {
				errs = append(errs, fmt.Sprintf("%s: HTTP %d (%s)", tag, resp.StatusCode, msg))
			} else {
				errs = append(errs, fmt.Sprintf("%s: HTTP %d", tag, resp.StatusCode))
			}
			continue
		}
		flushed = append(flushed, tag)
	}

	if len(errs) > 0 {
		return flushed, errors.New(strings.Join(errs, "; "))
	}
	return flushed, nil
}

// Warmup pre-warms DNS cache entries by sending raw UDP A-record queries to the
// local DNS endpoint (default 127.0.0.1:53). When both packs and customDomains are
// empty, the configured WarmupPacks and CustomWarmupDomains are used.
func (m *Manager) Warmup(ctx context.Context, packs []string, customDomains []string) (WarmupResult, error) {
	if len(packs) == 0 && len(customDomains) == 0 {
		cfg := m.LoadConfig()
		packs = cfg.WarmupPacks
		customDomains = cfg.CustomWarmupDomains
	}
	return runWarmup(ctx, m.warmupTarget, packs, customDomains, m.warmupTimeout)
}

func writeFileAtomic(dst string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".mosdns-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func defaultRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return buf.Bytes(), err
}

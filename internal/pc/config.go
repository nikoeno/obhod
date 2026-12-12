package pc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/nikoejento/obhod/internal/lib/analyzer"
	"github.com/nikoejento/obhod/internal/lib/checker"
	"github.com/nikoejento/obhod/internal/lib/route"
	"github.com/nikoejento/obhod/internal/pc/autodesync"
	"github.com/nikoejento/obhod/internal/pc/desync"
	"github.com/nikoejento/obhod/internal/pc/monitor"
	"github.com/nikoejento/obhod/internal/pc/procman"
	"github.com/nikoejento/obhod/internal/pc/singbox"
	"github.com/nikoejento/obhod/internal/pc/status"
)

// PathsConfig overrides the standard directories.
type PathsConfig struct {
	// Root puts every directory under one folder (portable mode, tests).
	// Empty means the per-user standard locations.
	Root string `yaml:"root"`
}

// SecretsConfig names the files in Paths.Secrets that hold sing-box outbounds.
// Their content is never logged and never part of app.yaml.
type SecretsConfig struct {
	Tunnel string `yaml:"tunnel"` // required; a sing-box outbound as JSON; default "tunnel.json"
	Proxy  string `yaml:"proxy"`  // optional second outbound (SOCKS/HTTP) as JSON
}

// LogConfig configures the app log.
type LogConfig struct {
	Level     string `yaml:"level"`       // debug | info | warn | error; default info
	File      string `yaml:"file"`        // file name inside Paths.Logs; default "splitter.log"
	MaxSizeMB int    `yaml:"max_size_mb"` // rotate at this size; default 10
	MaxFiles  int    `yaml:"max_files"`   // rotated files to keep; default 3
}

// Config is the content of app.yaml. Keys of the child sections are the
// snake_case names from their struct tags; the checker's sections have no
// tags, so their keys are the lowercase Go field names (for example
// checker.schedule.failthreshold).
type Config struct {
	Paths    PathsConfig     `yaml:"paths"`
	Secrets  SecretsConfig   `yaml:"secrets"`
	Analyzer analyzer.Config `yaml:"analyzer"`
	Checker  checker.Config  `yaml:"checker"`
	SingBox  singbox.Config  `yaml:"singbox"`
	Desync   desync.Config   `yaml:"desync"`
	// DesyncAuto tunes the automatic preset search (desync.preset: auto).
	DesyncAuto autodesync.Config `yaml:"desync_auto"`
	Procman    procman.Config    `yaml:"procman"`
	Monitor    monitor.Config    `yaml:"monitor"`
	Status     status.Config     `yaml:"status"`
	Log        LogConfig         `yaml:"log"`
	// Subscriptions is the timing of the subscription refresh (subscriptions.go).
	Subscriptions SubscriptionsConfig `yaml:"subscriptions"`
}

// SubscriptionsConfig is the timing of the subscription refresh. Zero fields
// take the defaults (DefaultSubscriptionsConfig).
type SubscriptionsConfig struct {
	// DefaultInterval is used when the provider sends no profile-update-interval;
	// it also caps the failure backoff. Default 24h.
	DefaultInterval time.Duration `yaml:"default_interval"`
	// MinInterval is the lower clamp of every interval and the first backoff step. Default 1h.
	MinInterval time.Duration `yaml:"min_interval"`
	// FetchTimeout bounds one whole fetch, redirects and body included. Default 30s.
	FetchTimeout time.Duration `yaml:"fetch_timeout"`
	// StartupDelay is [min, max]: the random delay of the first scheduled fetch after start. Default [1m, 5m].
	StartupDelay [2]time.Duration `yaml:"startup_delay"`
}

// maxSubInterval is the fixed upper clamp of a refresh interval.
const maxSubInterval = 168 * time.Hour

// DefaultSubscriptionsConfig returns the built-in subscription timing.
func DefaultSubscriptionsConfig() SubscriptionsConfig {
	return SubscriptionsConfig{
		DefaultInterval: 24 * time.Hour,
		MinInterval:     time.Hour,
		FetchTimeout:    30 * time.Second,
		StartupDelay:    [2]time.Duration{time.Minute, 5 * time.Minute},
	}
}

// WithDefaults fills the zero fields.
func (c SubscriptionsConfig) WithDefaults() SubscriptionsConfig {
	d := DefaultSubscriptionsConfig()
	if c.DefaultInterval == 0 {
		c.DefaultInterval = d.DefaultInterval
	}
	if c.MinInterval == 0 {
		c.MinInterval = d.MinInterval
	}
	if c.FetchTimeout == 0 {
		c.FetchTimeout = d.FetchTimeout
	}
	if c.StartupDelay == ([2]time.Duration{}) {
		c.StartupDelay = d.StartupDelay
	}
	return c
}

// Validate checks the bounds of the contract (after the defaults are filled).
func (c SubscriptionsConfig) Validate() error {
	c = c.WithDefaults()
	var errs []error
	if c.MinInterval <= 0 || c.MinInterval > c.DefaultInterval || c.DefaultInterval > maxSubInterval {
		errs = append(errs, fmt.Errorf("subscriptions: need 0 < min_interval <= default_interval <= 168h, got min_interval %v, default_interval %v", c.MinInterval, c.DefaultInterval))
	}
	if c.FetchTimeout < time.Second || c.FetchTimeout > 2*time.Minute {
		errs = append(errs, fmt.Errorf("subscriptions: fetch_timeout must be between 1s and 2m, got %v", c.FetchTimeout))
	}
	if sd := c.StartupDelay; sd[0] < 0 || sd[0] > sd[1] || sd[1] > time.Hour {
		errs = append(errs, fmt.Errorf("subscriptions: need 0 <= startup_delay[0] <= startup_delay[1] <= 1h, got [%v, %v]", sd[0], sd[1]))
	}
	return errors.Join(errs...)
}

// DefaultConfig returns the configuration used for keys that app.yaml omits.
func DefaultConfig() Config {
	c := Config{
		Secrets:       SecretsConfig{Tunnel: "tunnel.json"},
		Analyzer:      analyzer.DefaultConfig(),
		DesyncAuto:    autodesync.DefaultConfig(),
		SingBox:       singbox.Config{BlockQUIC: true},
		Log:           LogConfig{Level: "info", File: "splitter.log", MaxSizeMB: 10, MaxFiles: 3},
		Subscriptions: DefaultSubscriptionsConfig(),
	}
	c.SingBox.DNS.DirectDoH = c.Analyzer.DoH[0]
	return c
}

// LoadConfig reads app.yaml over DefaultConfig. Unknown keys are an error. A
// relative list path is resolved against the directory of the file.
func LoadConfig(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("config: %w", err)
	}
	cfg, err := ParseConfig(bytes.NewReader(data))
	if err != nil {
		return Config{}, fmt.Errorf("config %s: %w", path, err)
	}
	dir := filepath.Dir(path)
	for _, l := range []*[]string{&cfg.Checker.Lists.Candidates, &cfg.Checker.Lists.Proxy, &cfg.Checker.Lists.Block} {
		for i, f := range *l {
			if !filepath.IsAbs(f) {
				(*l)[i] = filepath.Join(dir, f)
			}
		}
	}
	return cfg, nil
}

// ParseConfig decodes and validates a YAML document over DefaultConfig.
func ParseConfig(r io.Reader) (Config, error) {
	cfg := DefaultConfig()
	dec := yaml.NewDecoder(r)
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, err
	}
	if cfg.SingBox.DNS.DirectDoH == "" && len(cfg.Analyzer.DoH) > 0 {
		cfg.SingBox.DNS.DirectDoH = cfg.Analyzer.DoH[0]
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate checks the cross-module rules.
func (c Config) Validate() error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	if err := c.Analyzer.Validate(); err != nil {
		add("analyzer: %w", err)
	}
	if !plainFileName(c.Secrets.Tunnel) {
		add("secrets.tunnel: must be a plain file name inside the secrets directory, got %q", c.Secrets.Tunnel)
	}
	if c.Secrets.Proxy != "" && !plainFileName(c.Secrets.Proxy) {
		add("secrets.proxy: must be a plain file name inside the secrets directory, got %q", c.Secrets.Proxy)
	}
	if c.Checker.Netwatch.Salt != "" {
		add("checker.netwatch.salt: generated by the app, remove it")
	}
	// sing-box's final route is tunnel (see G6 in PLAN.md); the checker's default for
	// unknown candidates must agree, or a domain would change route with the first probe.
	if u := c.Checker.UnknownDefault; u != "" && u != route.Tunnel {
		add("checker.unknowndefault: must be %q until the sing-box final route is configurable, got %q", route.Tunnel, u)
	}
	if e := c.Desync.Engine; e != "" && e != desync.WinWS && e != desync.NFQWS {
		add("desync.engine: unknown engine %q", e)
	}
	if _, ok := parseLevel(c.Log.Level); !ok {
		add("log.level: must be debug, info, warn or error, got %q", c.Log.Level)
	}
	if !plainFileName(c.Log.File) {
		add("log.file: must be a plain file name inside the logs directory, got %q", c.Log.File)
	}
	if c.Log.MaxSizeMB < 1 || c.Log.MaxFiles < 1 {
		add("log: max_size_mb and max_files must be at least 1")
	}
	if c.SingBox.DNS.DirectDoH == "" {
		add("singbox.dns.direct_doh: required")
	} else if err := checkSingBox(c.SingBox); err != nil {
		// singbox.dns.direct_doh defaults to analyzer.doh[0], which must then be an IP URL too.
		add("singbox: %w", err)
	}
	dc := c.Desync
	if dc.Preset == desync.PresetAuto {
		// auto is resolved by this module to a catalogue id before a plan is built; like a named preset it
		// refuses the custom strategy and ports. Everything else is checked as for the default preset.
		if len(dc.Strategy) > 0 || len(dc.Ports) > 0 {
			add("desync: preset auto refuses strategy and ports (they belong to preset custom)")
		}
		dc.Preset = ""
		dc.Strategy, dc.Ports = nil, nil
	}
	if err := dc.Check(); err != nil {
		add("desync: %w", err)
	}
	if err := c.DesyncAuto.Validate(); err != nil {
		add("%w", err)
	}
	if err := c.Checker.Validate(); err != nil {
		add("%w", err)
	}
	if err := c.Subscriptions.Validate(); err != nil {
		add("%w", err)
	}
	if _, err := status.New(c.Status, nopSource{}, nil); err != nil {
		add("status: %w", err)
	}
	return errors.Join(errs...)
}

// checkSingBox renders a config for an empty table with a stand-in outbound,
// so the sing-box fields (TUN address, FakeIP range, Clash API, DoH server)
// fail when the config is loaded, not at connect time.
func checkSingBox(c singbox.Config) error {
	c.ClashSecret = "validate"
	_, err := singbox.Generate(c, singbox.Outbounds{Tunnel: json.RawMessage(`{"type":"direct"}`)}, route.Table{})
	return err
}

type nopSource struct{}

func (nopSource) Snapshot() status.Snapshot { return status.Snapshot{} }

func plainFileName(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, `/\:`)
}

func parseLevel(s string) (slog.Level, bool) {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug, true
	case "info", "":
		return slog.LevelInfo, true
	case "warn":
		return slog.LevelWarn, true
	case "error":
		return slog.LevelError, true
	}
	return 0, false
}

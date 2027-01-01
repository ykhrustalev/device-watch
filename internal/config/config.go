package config

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
)

type DeviceConfig struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Labels      map[string]string `json:"labels,omitempty"`
	Owner       string            `json:"owner,omitempty"`
	OwnerLabels map[string]string `json:"owner_labels,omitempty"`
	Device      string            `json:"device,omitempty"`
	MAC         string            `json:"mac,omitempty"`
	IP          string            `json:"ip,omitempty"`
	TailscaleIP string            `json:"tailscale_ip,omitempty"`
	Supporting  bool              `json:"supporting,omitempty"`
}

type Config struct {
	Listen           string         `json:"listen"`
	DBPath           string         `json:"db_path"`
	Interface        string         `json:"interface"`
	PollIntervalSec  int            `json:"poll_interval_sec"`
	SweepIntervalSec int            `json:"sweep_interval_sec"`
	OfflineThreshold int            `json:"offline_threshold"`
	Timezone         string         `json:"timezone"`
	TailscaleBin     string         `json:"tailscale_bin,omitempty"`
	Devices          []DeviceConfig `json:"devices"`

	Location *time.Location `json:"-"`
}

func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if err := cfg.ApplyDefaultsAndValidate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (c *Config) ApplyDefaultsAndValidate() error {
	if c.Listen == "" {
		c.Listen = "127.0.0.1:8076"
	}
	if c.DBPath == "" {
		c.DBPath = "device-watch.db"
	}
	if c.PollIntervalSec <= 0 {
		c.PollIntervalSec = 30
	}
	if c.SweepIntervalSec <= 0 {
		c.SweepIntervalSec = 120
	}
	if c.OfflineThreshold <= 0 {
		c.OfflineThreshold = 2
	}
	if c.Timezone == "" {
		c.Timezone = "UTC"
	}
	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		return fmt.Errorf("invalid timezone %q: %w", c.Timezone, err)
	}
	c.Location = loc

	if len(c.Devices) == 0 {
		return fmt.Errorf("config must define at least one device")
	}

	seen := make(map[string]bool, len(c.Devices))
	for i := range c.Devices {
		d := &c.Devices[i]
		d.ID = strings.TrimSpace(d.ID)
		d.Name = strings.TrimSpace(d.Name)
		if d.ID == "" {
			return fmt.Errorf("device[%d]: id is required", i)
		}
		if seen[d.ID] {
			return fmt.Errorf("duplicate device id %q", d.ID)
		}
		seen[d.ID] = true
		if d.Name == "" {
			d.Name = d.ID
		}
		d.Labels = normalizeLabelMap(d.Labels)
		d.Owner = strings.TrimSpace(d.Owner)
		d.OwnerLabels = normalizeLabelMap(d.OwnerLabels)
		if d.MAC != "" {
			hw, err := net.ParseMAC(strings.TrimSpace(d.MAC))
			if err != nil {
				return fmt.Errorf("device %q: invalid mac %q: %w", d.ID, d.MAC, err)
			}
			d.MAC = strings.ToLower(hw.String())
		}
		if d.IP != "" {
			ip := net.ParseIP(strings.TrimSpace(d.IP)).To4()
			if ip == nil {
				return fmt.Errorf("device %q: invalid ipv4 %q", d.ID, d.IP)
			}
			d.IP = ip.String()
		}
		if d.TailscaleIP != "" {
			ip := net.ParseIP(strings.TrimSpace(d.TailscaleIP))
			if ip == nil {
				return fmt.Errorf("device %q: invalid tailscale_ip %q", d.ID, d.TailscaleIP)
			}
			d.TailscaleIP = ip.String()
		}
		if d.MAC == "" && d.IP == "" && d.TailscaleIP == "" {
			return fmt.Errorf("device %q: must set at least one of mac, ip, or tailscale_ip", d.ID)
		}
	}
	return nil
}

func normalizeLabelMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	clean := make(map[string]string, len(in))
	for k, v := range in {
		kl := strings.ToLower(strings.TrimSpace(k))
		vt := strings.TrimSpace(v)
		if kl != "" && vt != "" {
			clean[kl] = vt
		}
	}
	if len(clean) == 0 {
		return nil
	}
	return clean
}

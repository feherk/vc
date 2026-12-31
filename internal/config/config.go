package config

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type PanelConfig struct {
	Mode     int    `json:"mode"`
	SortMode int    `json:"sort_mode"`
	Path     string `json:"path,omitempty"`
}

type ServerConfig struct {
	Name     string `json:"name"`
	Protocol string `json:"protocol"` // "sftp", "ftp", "ftps"
	Host     string `json:"host"`
	Port     int    `json:"port,omitempty"` // 0 = default (22/21)
	User     string `json:"user"`
	Password string `json:"password,omitempty"`
	// KeyPath may list several keys separated by commas (e.g. one per
	// security key); the app then asks which one to use when connecting.
	KeyPath string `json:"key_path,omitempty"`
	// SystemSSH connects via the system ssh binary (~/.ssh/config, agent,
	// security keys). Also used automatically when the key is unusable directly.
	SystemSSH bool `json:"system_ssh,omitempty"`
	// Via is an intermediate ssh host (name, user@host or ~/.ssh/config
	// alias). The system ssh logs in there (with Key Path, if given) and runs
	// the SFTP session to Host from that machine, with that machine's keys.
	// For servers the local key cannot reach, e.g. old sshd without
	// security-key support.
	Via string `json:"via,omitempty"`
}

type Config struct {
	LeftPanel        PanelConfig       `json:"left_panel"`
	RightPanel       PanelConfig       `json:"right_panel"`
	ActivePanel      int               `json:"active_panel"`
	Servers          []ServerConfig    `json:"servers,omitempty"`
	QuickPaths       map[string]string `json:"quick_paths,omitempty"`
	CopyPreserveMode bool              `json:"copy_preserve_mode"`
	// LastKey is the key of the last successful SFTP connection; the key
	// picker of servers with several keys preselects it.
	LastKey string `json:"last_key,omitempty"`
}

// IsSeparator returns true if this server entry is a visual separator.
func (s ServerConfig) IsSeparator() bool {
	return s.Protocol == "separator"
}

func configPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "vc", "config.json")
}

func Load() *Config {
	c := &Config{}
	data, err := os.ReadFile(configPath())
	if err != nil {
		return c
	}
	json.Unmarshal(data, c)
	return c
}

func Save(c *Config) {
	p := configPath()
	os.MkdirAll(filepath.Dir(p), 0755)
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return
	}
	// Use 0600 if any server has a password
	perm := os.FileMode(0644)
	for _, s := range c.Servers {
		if s.Password != "" {
			perm = 0600
			break
		}
	}
	os.WriteFile(p, data, perm)
}

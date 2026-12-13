package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
)

// Paths is every place assh keeps something on this machine.
type Paths struct {
	Root    string // ~/.assh
	DB      string // ~/.assh/assh.db
	Key     string // ~/.assh/key
	Token   string // ~/.assh/token
	Plugins string // ~/.assh/plugins
	Logs    string // ~/.assh/logs
}

// Default returns the local-first data directory. ASSH_HOME overrides it,
// which is what tests and the `--home` flag use.
func Default() Paths {
	root := os.Getenv("ASSH_HOME")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			home = "."
		}
		root = filepath.Join(home, ".assh")
	}
	return Paths{
		Root:    root,
		DB:      filepath.Join(root, "assh.db"),
		Key:     filepath.Join(root, "key"),
		Token:   filepath.Join(root, "token"),
		Plugins: filepath.Join(root, "plugins"),
		Logs:    filepath.Join(root, "logs"),
	}
}

// Ensure creates the local directory tree with owner-only permissions.
func (p Paths) Ensure() error {
	for _, d := range []string{p.Root, p.Plugins, p.Logs} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// CLIConfig is what the command line reads to find a running server.
type CLIConfig struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

// CLIPath is $XDG_CONFIG_HOME/assh/cli.json (or the platform equivalent).
func CLIPath() string {
	if v := os.Getenv("ASSH_CLI_CONFIG"); v != "" {
		return v
	}
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			home = "."
		}
		if runtime.GOOS == "darwin" {
			base = filepath.Join(home, "Library", "Application Support")
		} else {
			base = filepath.Join(home, ".config")
		}
	}
	return filepath.Join(base, "assh", "cli.json")
}

func LoadCLI() (CLIConfig, error) {
	var c CLIConfig
	b, err := os.ReadFile(CLIPath())
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(b, &c)
}

func SaveCLI(c CLIConfig) error {
	p := CLIPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o600)
}

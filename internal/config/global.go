package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

type GlobalConfig struct {
	AuthToken string `json:"auth_token"`

	// LogBufferBytes is the per-instance ring buffer cap for captured PTY
	// output. 0 means "use adaptive sizing" (clamp(available/16, 16MB, 256MB)).
	// When set, the value is clamped to [16MB, 256MB].
	LogBufferBytes int64 `json:"log_buffer_bytes,omitempty"`
}

func (c *GlobalConfig) Copy() *GlobalConfig {
	if c == nil {
		return &GlobalConfig{}
	}
	return &GlobalConfig{AuthToken: c.AuthToken}
}

var configPath = defaultConfigPath

func SetPathForTest(pathFunc func() (string, error)) func() {
	old := configPath
	configPath = pathFunc
	return func() { configPath = old }
}

func defaultConfigPath() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "myworktree", "auth.json"), nil
}

func Load() (*GlobalConfig, error) {
	path, err := configPath()
	if err != nil {
		return &GlobalConfig{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &GlobalConfig{}, nil
		}
		return &GlobalConfig{}, fmt.Errorf("config: failed to read auth.json: %w", err)
	}
	var cfg GlobalConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return &GlobalConfig{}, fmt.Errorf("config: failed to parse auth.json: %w", err)
	}
	return &cfg, nil
}

func lockGlobalConfig() (func(), error) {
	path, err := configPath()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(path+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		_ = lock.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
		_ = lock.Close()
	}, nil
}

// ResolveGlobalAuthToken returns the global token, creating it when empty.
// Initialization is serialized across processes and reloads after locking.
func ResolveGlobalAuthToken(generate func() (string, error)) (*GlobalConfig, string, error) {
	if generate == nil {
		return nil, "", errors.New("config: token generator is required")
	}
	unlock, err := lockGlobalConfig()
	if err != nil {
		return nil, "", err
	}
	defer unlock()

	cfg, err := Load()
	if err != nil {
		return nil, "", err
	}
	token := cfg.AuthToken
	if token == "" {
		token, err = generate()
		if err != nil {
			return nil, "", err
		}
		cfg.AuthToken = token
		if err := Save(cfg); err != nil {
			return nil, "", err
		}
	}
	return cfg, token, nil
}

func Save(cfg *GlobalConfig) error {
	if cfg == nil {
		cfg = &GlobalConfig{}
	}
	path, err := configPath()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

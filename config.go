package main

import (
	"fmt"
	"os"
	"strings"

	"gopkg.in/ini.v1"
)

type Config struct {
	RunMode        string
	ServerPort     string
	ServerBasePath string
	ClientBaseURL  string
	ChunkSize      int64
	StoragePath    string
}

func DefaultConfig() *Config {
	return &Config{
		RunMode:        "",
		ServerPort:     "8080",
		ServerBasePath: "/filechunkupload",
		ClientBaseURL:  "http://localhost:8080",
		ChunkSize:      1024 * 1024,
		StoragePath:    "./storage",
	}
}

func LoadConfig(filePath string) (*Config, error) {
	config := DefaultConfig()

	if _, err := os.Stat(filePath); os.IsNotExist(err) {
		return config, nil
	}

	cfg, err := ini.Load(filePath)
	if err != nil {
		return nil, err
	}

	if section, err := cfg.GetSection("app"); err == nil {
		if val, err := section.GetKey("run_mode"); err == nil {
			config.RunMode = val.String()
		}
	}

	if section, err := cfg.GetSection("server"); err == nil {
		if val, err := section.GetKey("port"); err == nil {
			config.ServerPort = val.String()
		}
		if val, err := section.GetKey("base_path"); err == nil {
			config.ServerBasePath = val.String()
		}
	}

	if section, err := cfg.GetSection("client"); err == nil {
		if val, err := section.GetKey("base_url"); err == nil {
			config.ClientBaseURL = val.String()
		}
	}

	if section, err := cfg.GetSection("chunk"); err == nil {
		if val, err := section.GetKey("size"); err == nil {
			size, err := val.Int64()
			if err != nil {
				return nil, fmt.Errorf("invalid chunk.size: %w", err)
			}
			config.ChunkSize = size
		}
	}

	if section, err := cfg.GetSection("storage"); err == nil {
		if val, err := section.GetKey("path"); err == nil {
			config.StoragePath = val.String()
		}
	}

	if err := config.Validate(); err != nil {
		return nil, err
	}

	return config, nil
}

func (c *Config) Validate() error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	maxInt := int64(int(^uint(0) >> 1))
	if c.ChunkSize <= 0 || c.ChunkSize > maxInt {
		return fmt.Errorf("chunk size must be between 1 and %d bytes", maxInt)
	}
	if c.StoragePath == "" {
		return fmt.Errorf("storage path must not be empty")
	}
	if !strings.HasPrefix(c.ServerBasePath, "/") ||
		strings.ContainsAny(c.ServerBasePath, "?#") ||
		strings.Contains(c.ServerBasePath, "..") {
		return fmt.Errorf("server base path must be an absolute URL path without query or traversal segments")
	}
	return nil
}

func (c *Config) InitStorage() error {
	return os.MkdirAll(c.StoragePath, 0755)
}

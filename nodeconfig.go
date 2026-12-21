package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/michalswi/recon/utils"
	"gopkg.in/yaml.v3"
)

const maxNodeConfigBytes = 64 << 10

// NodeConfig is the optional YAML file loaded with -config. Name and
// Description identify the node (e.g. to a master); Config holds runtime
// settings. Every Config field is optional and is overridden by the matching
// flag or environment variable.
type NodeConfig struct {
	Name        string         `yaml:"name"`
	Description string         `yaml:"description"`
	Config      NodeConfigBody `yaml:"config"`
}

type NodeConfigBody struct {
	APIAddress string `yaml:"api_address"`
	OllamaURL  string `yaml:"ollama_url"`
	Model      string `yaml:"model"`
	// Prompt is a built-in base prompt name (with or without ".txt") or a
	// file path; a relative path is resolved against the config file's directory.
	Prompt string `yaml:"prompt"`
	// CriticPrompt adds acceptance criteria to the built-in critic prompt; same
	// forms as Prompt. It never replaces the built-in critic rules or JSON contract.
	CriticPrompt string `yaml:"critic_prompt"`
}

func loadNodeConfig(path string) (*NodeConfig, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxNodeConfigBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxNodeConfigBytes {
		return nil, fmt.Errorf("config file is larger than %d KiB", maxNodeConfigBytes>>10)
	}

	var cfg NodeConfig
	decoder := yaml.NewDecoder(strings.NewReader(string(data)))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return nil, errors.New("config must contain exactly one YAML document")
	}
	cfg.Name = strings.TrimSpace(cfg.Name)
	cfg.Description = strings.TrimSpace(cfg.Description)
	cfg.Config.APIAddress = strings.TrimSpace(cfg.Config.APIAddress)
	cfg.Config.OllamaURL = strings.TrimSpace(cfg.Config.OllamaURL)
	cfg.Config.Model = strings.TrimSpace(cfg.Config.Model)
	cfg.Config.Prompt = strings.TrimSpace(cfg.Config.Prompt)
	cfg.Config.CriticPrompt = strings.TrimSpace(cfg.Config.CriticPrompt)
	return &cfg, nil
}

// apply sets the process settings that are not already provided by an
// environment variable, so precedence is flag > environment > YAML > default.
// The API address is not applied here; the caller combines it with the flag.
func (c *NodeConfig) apply(configPath string) error {
	if c.Config.OllamaURL != "" && utils.GetEnv("OLLAMA_URL", "") == "" {
		ollamaURL = c.Config.OllamaURL
	}
	if c.Config.Model != "" && utils.GetEnv("OLLAMA_MODEL", "") == "" {
		modelName = c.Config.Model
	}
	if c.Config.Prompt != "" && strings.TrimSpace(utils.GetEnv("SYSTEM_PROMPT", "")) == "" {
		prompt, name, err := resolveConfigPrompt(c.Config.Prompt, filepath.Dir(configPath))
		if err != nil {
			return err
		}
		systemPrompt, systemPromptName = prompt, name
	}
	if c.Config.CriticPrompt != "" {
		text, err := loadCriticExtra(c.Config.CriticPrompt, filepath.Dir(configPath))
		if err != nil {
			return fmt.Errorf("critic_prompt: %w", err)
		}
		agentCriticExtra = text
	}
	return nil
}

func resolveConfigPrompt(value, baseDir string) (string, string, error) {
	// "prompts/<name>.txt" also selects the built-in prompt, so the same value works from any directory.
	builtin := strings.TrimPrefix(filepath.ToSlash(value), "prompts/")
	if !strings.Contains(builtin, "/") && !strings.HasPrefix(builtin, "_") {
		if !strings.HasSuffix(builtin, ".txt") {
			builtin += ".txt"
		}
		if data, err := embeddedPrompts.ReadFile("prompts/" + builtin); err == nil {
			return string(data), builtin, nil
		}
	}
	candidates := []string{value}
	if !filepath.IsAbs(value) {
		candidates = []string{filepath.Join(baseDir, value), value}
	}
	var lastErr error
	for _, path := range candidates {
		data, err := os.ReadFile(path)
		if err == nil {
			return string(data), filepath.Base(path), nil
		}
		lastErr = err
	}
	return "", "", fmt.Errorf("prompt %q is neither a built-in prompt nor a readable file: %w", value, lastErr)
}

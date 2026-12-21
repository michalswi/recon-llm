package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeNodeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "node.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func restoreNodeGlobals(t *testing.T) {
	t.Helper()
	url, model, prompt, name := ollamaURL, modelName, systemPrompt, systemPromptName
	t.Cleanup(func() { ollamaURL, modelName, systemPrompt, systemPromptName = url, model, prompt, name })
}

func TestLoadNodeConfigRejectsUnknownFieldsAndMultipleDocuments(t *testing.T) {
	if _, err := loadNodeConfig(writeNodeConfig(t, "name: a\nconfig:\n  modle: x\n")); err == nil {
		t.Fatal("expected unknown field error")
	}
	if _, err := loadNodeConfig(writeNodeConfig(t, "name: a\n---\nname: b\n")); err == nil {
		t.Fatal("expected multiple document error")
	}
	if _, err := loadNodeConfig(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatal("expected missing file error")
	}
}

func TestNodeConfigApplyHonorsEnvironmentPrecedence(t *testing.T) {
	restoreNodeGlobals(t)
	path := writeNodeConfig(t, "name: recon-net\ndescription: d\nconfig:\n  api_address: 127.0.0.1:8080\n  model: from-yaml\n  ollama_url: http://yaml/api/chat\n  prompt: prompts/local_network_recon.txt\n")
	cfg, err := loadNodeConfig(path)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("OLLAMA_URL", "")
	t.Setenv("OLLAMA_MODEL", "from-env")
	modelName = "from-env" // package vars are initialized from the environment at startup
	t.Setenv("SYSTEM_PROMPT", "")
	if err := cfg.apply(path); err != nil {
		t.Fatal(err)
	}
	if modelName != "from-env" {
		t.Fatalf("model = %q, want environment value", modelName)
	}
	if ollamaURL != "http://yaml/api/chat" {
		t.Fatalf("ollamaURL = %q, want YAML value", ollamaURL)
	}
	if systemPromptName != "local_network_recon.txt" || !strings.Contains(systemPrompt, "\n") {
		t.Fatalf("prompt not loaded from built-in: %q", systemPromptName)
	}
}

func TestResolveConfigPrompt(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "mine.txt"), []byte("custom prompt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if prompt, name, err := resolveConfigPrompt("pentester", dir); err != nil || name != "pentester.txt" || prompt == "" {
		t.Fatalf("built-in without extension: name=%q err=%v", name, err)
	}
	if prompt, name, err := resolveConfigPrompt("mine.txt", dir); err != nil || name != "mine.txt" || prompt != "custom prompt" {
		t.Fatalf("relative file: name=%q prompt=%q err=%v", name, prompt, err)
	}
	if _, _, err := resolveConfigPrompt("_agent", dir); err == nil {
		t.Fatal("internal prompts must not be selectable")
	}
	if _, _, err := resolveConfigPrompt("nope", dir); err == nil {
		t.Fatal("expected error for unknown prompt")
	}
}

func TestCriticSystemPromptAppendsOperatorCriteria(t *testing.T) {
	base := criticSystemPrompt("_critic_agent.txt", "")
	if !strings.Contains(base, "independent critic") || strings.Contains(base, "ADDITIONAL ACCEPTANCE CRITERIA") {
		t.Fatalf("unexpected default critic prompt: %q", base)
	}
	extended := criticSystemPrompt("_critic_agent.txt", "Every claim must cite command output.")
	if !strings.HasPrefix(extended, base) || !strings.HasSuffix(extended, "Every claim must cite command output.") {
		t.Fatalf("extra criteria must be appended after the built-in prompt: %q", extended)
	}
}

func TestCriticPromptFromYAMLAndEnvOverride(t *testing.T) {
	restoreNodeGlobals(t)
	originalAgent, originalMaster := agentCriticExtra, masterCriticExtra
	t.Cleanup(func() { agentCriticExtra, masterCriticExtra = originalAgent, originalMaster })

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "critic.txt"), []byte("From YAML.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "env.txt"), []byte("From env."), 0o600); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(dir, "node.yaml")
	if err := os.WriteFile(configPath, []byte("config:\n  critic_prompt: critic.txt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadNodeConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("RECON_CRITIC_PROMPT", "")
	t.Setenv("RECON_MASTER_CRITIC_PROMPT", "")
	if err := cfg.apply(configPath); err != nil {
		t.Fatal(err)
	}
	if agentCriticExtra != "From YAML." {
		t.Fatalf("agentCriticExtra = %q", agentCriticExtra)
	}

	t.Setenv("RECON_CRITIC_PROMPT", filepath.Join(dir, "env.txt"))
	t.Setenv("RECON_MASTER_CRITIC_PROMPT", filepath.Join(dir, "env.txt"))
	if err := loadCriticPromptsFromEnv(); err != nil {
		t.Fatal(err)
	}
	if agentCriticExtra != "From env." || masterCriticExtra != "From env." {
		t.Fatalf("env should override: agent=%q master=%q", agentCriticExtra, masterCriticExtra)
	}

	t.Setenv("RECON_CRITIC_PROMPT", filepath.Join(dir, "missing.txt"))
	if err := loadCriticPromptsFromEnv(); err == nil {
		t.Fatal("expected error for a missing critic prompt")
	}
}

func TestLoadCriticExtraRejectsOversizedAndEmpty(t *testing.T) {
	dir := t.TempDir()
	big := filepath.Join(dir, "big.txt")
	if err := os.WriteFile(big, []byte(strings.Repeat("x", maxCriticExtraBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty.txt")
	if err := os.WriteFile(empty, []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadCriticExtra(big, dir); err == nil {
		t.Fatal("expected size error")
	}
	if _, err := loadCriticExtra(empty, dir); err == nil {
		t.Fatal("expected empty error")
	}
}

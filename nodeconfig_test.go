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

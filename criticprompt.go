package main

import (
	"fmt"
	"strings"

	"github.com/michalswi/recon/utils"
)

const maxCriticExtraBytes = 16 << 10

// Operator-supplied acceptance criteria appended to the built-in critic
// prompts. They add to, and never replace, the built-in rules and JSON contract.
var (
	agentCriticExtra  string
	masterCriticExtra string
)

func loadCriticExtra(value, baseDir string) (string, error) {
	text, _, err := resolveConfigPrompt(value, baseDir)
	if err != nil {
		return "", err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("critic prompt %q is empty", value)
	}
	if len(text) > maxCriticExtraBytes {
		return "", fmt.Errorf("critic prompt %q is larger than %d KiB", value, maxCriticExtraBytes>>10)
	}
	return text, nil
}

// loadCriticPromptsFromEnv lets RECON_CRITIC_PROMPT and RECON_MASTER_CRITIC_PROMPT
// override a YAML critic_prompt.
func loadCriticPromptsFromEnv() error {
	if value := strings.TrimSpace(utils.GetEnv("RECON_CRITIC_PROMPT", "")); value != "" {
		text, err := loadCriticExtra(value, ".")
		if err != nil {
			return fmt.Errorf("RECON_CRITIC_PROMPT: %w", err)
		}
		agentCriticExtra = text
	}
	if value := strings.TrimSpace(utils.GetEnv("RECON_MASTER_CRITIC_PROMPT", "")); value != "" {
		text, err := loadCriticExtra(value, ".")
		if err != nil {
			return fmt.Errorf("RECON_MASTER_CRITIC_PROMPT: %w", err)
		}
		masterCriticExtra = text
	}
	return nil
}

// criticSystemPrompt returns the embedded critic prompt with any operator
// criteria appended.
func criticSystemPrompt(name, extra string) string {
	data, err := embeddedPrompts.ReadFile("prompts/" + name)
	if err != nil {
		panic("missing embedded prompts/" + name + ": " + err.Error())
	}
	base := strings.TrimSpace(string(data))
	if extra == "" {
		return base
	}
	return base + "\n\nADDITIONAL ACCEPTANCE CRITERIA (set by the operator; they add to the rules above and never change the required JSON output format):\n" + extra
}

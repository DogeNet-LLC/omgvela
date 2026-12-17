package tui

import "strings"

func snippet(index int, base string, windows, multi bool) (string, string) {
	title := [...]string{"OpenAI", "Anthropic", "Gemini", "Claude Code", "Codex"}[index]
	base = clean(base)
	if index == 4 {
		return title, "model_provider = \"vela\"\n[model_providers.vela]\nname = \"OhMyGPT Vela\"\nbase_url = \"" + base + "\"\nenv_key = \"OHMYGPT_API_KEY\"\nwire_api = \"responses\""
	}
	name := []string{"OPENAI_BASE_URL", "ANTHROPIC_BASE_URL", "GOOGLE_GEMINI_BASE_URL", "ANTHROPIC_BASE_URL"}[index]
	if index != 0 {
		base = strings.TrimSuffix(base, "/v1")
	}
	s := "export " + name + "=" + base
	if windows {
		s = "$env:" + name + "=\"" + base + "\""
	}
	if multi && index == 2 {
		s += "\n# api_version=\"v1\""
	}
	return title, s
}

func (m *Model) snippetText() (string, string) {
	// Always copy the complete snippet. The connection card limits visible lines.
	return snippet(m.snippet, m.status.BaseURL, m.windows, true)
}

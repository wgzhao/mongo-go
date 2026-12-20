package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"
)

func TestGuidesDocumentationLinksAndStructure(t *testing.T) {
	root := filepath.Join("..", "..")
	guideNames := []string{
		"slow-query.md",
		"watch.md",
		"init-automation.md",
		"connect.md",
		"sql-migration.md",
		"repl-efficiency.md",
		"shell-completion.md",
		"safety-and-auth.md",
	}
	languages := []struct {
		dir       string
		sections  []string
		counter   string
		readme    string
		indexLink string
	}{
		{
			dir: "en",
			sections: []string{
				"## Applicable Scenarios",
				"## Prerequisites",
				"## Copyable Commands",
				"## Expected Output (Redacted)",
				"## Parameters & Defaults",
				"## Common Errors & Troubleshooting",
				"## Related Commands & Help",
			},
			counter:   "../zh/",
			readme:    "README.md",
			indexLink: "docs/guides/en/",
		},
		{
			dir: "zh",
			sections: []string{
				"## 适用场景",
				"## 前置条件",
				"## 可复制命令",
				"## 预期效果（脱敏示例）",
				"## 参数/默认值要点",
				"## 常见错误与排查",
				"## 相关命令与帮助入口",
			},
			counter:   "../en/",
			readme:    "README_zh.md",
			indexLink: "docs/guides/zh/",
		},
	}

	linkRe := regexp.MustCompile(`\]\(([^)]+)\)`)
	checkLinks := func(file, text string) {
		t.Helper()
		base := filepath.Dir(file)
		for _, m := range linkRe.FindAllStringSubmatch(text, -1) {
			link := m[1]
			if strings.HasPrefix(link, "http://") || strings.HasPrefix(link, "https://") || strings.HasPrefix(link, "mailto:") || strings.HasPrefix(link, "#") {
				continue
			}
			target := strings.SplitN(link, "#", 2)[0]
			if target == "" {
				continue
			}
			if !strings.HasPrefix(target, "/") {
				target = filepath.Join(base, target)
			}
			if _, err := os.Stat(target); err != nil {
				t.Fatalf("%s: broken relative link %q -> %s: %v", file, link, target, err)
			}
		}
	}

	for _, lang := range languages {
		readmeText, err := os.ReadFile(filepath.Join(root, lang.readme))
		if err != nil {
			t.Fatalf("read %s: %v", lang.readme, err)
		}
		checkLinks(filepath.Join(root, lang.readme), string(readmeText))
		for _, name := range guideNames {
			if !strings.Contains(string(readmeText), lang.indexLink+name) {
				t.Fatalf("%s index missing link %s%s", lang.readme, lang.indexLink, name)
			}
			path := filepath.Join(root, "docs", "guides", lang.dir, name)
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read guide %s: %v", path, err)
			}
			text := string(b)
			if !strings.HasPrefix(text, "# ") {
				t.Fatalf("%s must start with a level-1 title", path)
			}
			if !strings.Contains(text, lang.counter+name) {
				t.Fatalf("%s missing language counterpart link %s%s", path, lang.counter, name)
			}
			for _, section := range lang.sections {
				if !strings.Contains(text, section) {
					t.Fatalf("%s missing section %q", path, section)
				}
			}
			checkLinks(path, text)
			// Every fenced code block must carry a language tag.
			inFence := false
			for i, line := range strings.Split(text, "\n") {
				line = strings.TrimRight(line, "\r")
				if strings.HasPrefix(line, "```") {
					if !inFence {
						if strings.TrimSpace(strings.TrimPrefix(line, "```")) == "" {
							t.Fatalf("%s:%d code fence missing language tag", path, i+1)
						}
						inFence = true
					} else {
						inFence = false
					}
				}
			}
			if inFence {
				t.Fatalf("%s has an unclosed code fence", path)
			}
			for i, r := range text {
				if r == '\n' || r == '\r' {
					continue
				}
				if unicode.IsControl(r) {
					t.Fatalf("%s contains control character %U at byte %d", path, r, i)
				}
			}
		}
	}

	// Existing bilingual docs must also keep their relative links intact.
	for _, rel := range []string{
		"docs/sql-support.md",
		"docs/mongosh-compat.md",
		"CONTRIBUTING.md",
		"CHANGELOG.md",
	} {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		checkLinks(filepath.Join(root, rel), string(b))
	}

	// Key behavioral defaults must stay documented consistently.
	checks := map[string][]string{
		"docs/guides/en/repl-efficiency.md":  {"less -SR", "30s", "200ms", "20", "1000", "~/.mongo-go_history", "1 MiB", "MONGO_GO_HISTORY", "--no-history"},
		"docs/guides/zh/repl-efficiency.md":  {"less -SR", "30s", "200ms", "20", "1000", "~/.mongo-go_history", "1 MiB", "MONGO_GO_HISTORY", "--no-history"},
		"docs/guides/en/connect.md":          {"tls=false", "--readonly", "***", "connection switched/closed"},
		"docs/guides/zh/connect.md":          {"tls=false", "--readonly", "***", "connection switched/closed"},
		"docs/guides/en/init-automation.md":  {"--shell", "--eval", "--readonly", "--no-history", "semicolon"},
		"docs/guides/zh/init-automation.md":  {"--shell", "--eval", "--readonly", "--no-history", "分号"},
		"docs/guides/en/shell-completion.md": {"compinit", "fpath", "~/.config/fish/completions/mongo-go.fish", "bash-completion", "--nodb"},
		"docs/guides/zh/shell-completion.md": {"compinit", "fpath", "~/.config/fish/completions/mongo-go.fish", "bash-completion", "--nodb"},
		"docs/guides/en/safety-and-auth.md":  {"WriteGuard", "--readonly", "--dry-run", "--save-profile", "MONGO_GO_PASSWORD", "0/1/2/3/4"},
		"docs/guides/zh/safety-and-auth.md":  {"WriteGuard", "--readonly", "--dry-run", "--save-profile", "MONGO_GO_PASSWORD", "0/1/2/3/4"},
	}
	for rel, wants := range checks {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		for _, want := range wants {
			if !strings.Contains(string(b), want) {
				t.Fatalf("%s missing required detail %q", rel, want)
			}
		}
	}

	changelog, err := os.ReadFile(filepath.Join(root, "CHANGELOG.md"))
	if err != nil {
		t.Fatalf("read CHANGELOG.md: %v", err)
	}
	unreleased := string(changelog)
	if idx := strings.Index(unreleased, "## [Unreleased]"); idx >= 0 {
		unreleased = unreleased[idx:]
		if next := strings.Index(unreleased, "\n## ["); next > 0 {
			unreleased = unreleased[:next]
		}
	}
	if !strings.Contains(unreleased, "docs/guides/en/") || !strings.Contains(unreleased, "docs/guides/zh/") {
		t.Fatal("CHANGELOG [Unreleased] must mention the bilingual task guides")
	}
	for i, r := range string(changelog) {
		if r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) {
			t.Fatalf("CHANGELOG.md contains control character %U at byte %d", r, i)
		}
	}
}

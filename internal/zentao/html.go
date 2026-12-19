package zentao

import (
	"html"
	"regexp"
	"strings"

	sdk "github.com/NexusCube-Technology/nexuswork-plugin-sdk-go"
)

var (
	reScriptStyle = regexp.MustCompile(`(?is)<(script|style)[^>]*>.*?</(script|style)>`)
	reCodeBlock   = regexp.MustCompile(`(?is)<pre[^>]*>(.*?)</pre>`)
	reInlineCode  = regexp.MustCompile(`(?is)<code[^>]*>(.*?)</code>`)
	reStrong      = regexp.MustCompile(`(?is)<(strong|b)[^>]*>(.*?)</(strong|b)>`)
	reEm          = regexp.MustCompile(`(?is)<(em|i)[^>]*>(.*?)</(em|i)>`)
	reHeading     = regexp.MustCompile(`(?is)<h([1-6])[^>]*>(.*?)</h[1-6]>`)
	reAnchor      = regexp.MustCompile(`(?is)<a[^>]*href=["']([^"']+)["'][^>]*>(.*?)</a>`)
	reImg         = regexp.MustCompile(`(?is)<img[^>]*src=["']([^"']+)["'][^>]*>`)
	reListItem    = regexp.MustCompile(`(?is)<li[^>]*>(.*?)</li>`)
	reBreak       = regexp.MustCompile(`(?is)<br\s*/?>`)
	reBlockEnd    = regexp.MustCompile(`(?is)</(p|div|ul|ol|tr|table|blockquote|section|article)>`)
	reAnyTag      = regexp.MustCompile(`(?s)<[^>]+>`)
	reMultiBlank  = regexp.MustCompile(`\n{3,}`)
)

// HTMLToMarkdown 将禅道富文本 HTML（需求描述、验收标准、Bug 复现步骤）清洗并脱敏为可读 Markdown
func HTMLToMarkdown(rawHTML string, baseURL string) string {
	s := strings.TrimSpace(rawHTML)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")

	// 移除潜在脚本与样式块
	s = reScriptStyle.ReplaceAllString(s, "")

	// 代码块与行内代码
	s = reCodeBlock.ReplaceAllStringFunc(s, func(m string) string {
		sub := reCodeBlock.FindStringSubmatch(m)
		if len(sub) < 2 {
			return ""
		}
		inner := strings.TrimSpace(html.UnescapeString(reAnyTag.ReplaceAllString(sub[1], "")))
		return "\n```\n" + inner + "\n```\n"
	})
	s = reInlineCode.ReplaceAllString(s, "`$1`")

	// 标题
	s = reHeading.ReplaceAllStringFunc(s, func(m string) string {
		sub := reHeading.FindStringSubmatch(m)
		if len(sub) < 3 {
			return m
		}
		level := int(sub[1][0] - '0')
		if level < 1 || level > 6 {
			level = 3
		}
		return "\n" + strings.Repeat("#", level) + " " + strings.TrimSpace(sub[2]) + "\n"
	})

	// 链接与图片
	cleanBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	s = reAnchor.ReplaceAllStringFunc(s, func(m string) string {
		sub := reAnchor.FindStringSubmatch(m)
		if len(sub) < 3 {
			return m
		}
		href := resolveZenTaoURL(cleanBase, strings.TrimSpace(sub[1]))
		label := strings.TrimSpace(reAnyTag.ReplaceAllString(sub[2], ""))
		if label == "" {
			return href
		}
		return "[" + label + "](" + href + ")"
	})
	s = reImg.ReplaceAllStringFunc(s, func(m string) string {
		sub := reImg.FindStringSubmatch(m)
		if len(sub) < 2 {
			return "[图片]"
		}
		src := resolveZenTaoURL(cleanBase, strings.TrimSpace(sub[1]))
		if src == "" {
			return "[图片]"
		}
		return "![附件图片](" + src + ")"
	})

	// 粗体、斜体、列表、换行
	s = reStrong.ReplaceAllString(s, "**$2**")
	s = reEm.ReplaceAllString(s, "*$2*")
	s = reListItem.ReplaceAllString(s, "\n- $1")
	s = reBreak.ReplaceAllString(s, "\n")
	s = reBlockEnd.ReplaceAllString(s, "\n")

	// 剥离剩余 HTML 标签并反转义实体
	s = reAnyTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\u00a0", " ")

	lines := strings.Split(s, "\n")
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		cleaned = append(cleaned, trimmed)
	}
	out := strings.TrimSpace(strings.Join(cleaned, "\n"))
	out = reMultiBlank.ReplaceAllString(out, "\n\n")
	return sdk.MaskSensitiveText(out)
}

func resolveZenTaoURL(baseURL, target string) string {
	if target == "" {
		return ""
	}
	lower := strings.ToLower(target)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "data:") {
		return target
	}
	if baseURL == "" {
		return target
	}
	if strings.HasPrefix(target, "/") {
		return baseURL + target
	}
	return baseURL + "/" + target
}
